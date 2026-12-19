#include "bf_msf_adapter.h"

static void buf_cat(char *buf, size_t cap, size_t *io, const char *s) {
    while (*s && *io + 1u < cap) buf[(*io)++] = *s++;
    if (cap > 0u) buf[*io] = '\0';
}

static void buf_u64(char *buf, size_t cap, size_t *io, uint64_t v) {
    char tmp[24]; int i = 23; tmp[i] = '\0';
    if (v == 0u) tmp[--i] = '0';
    while (v > 0u) { tmp[--i] = (char)('0' + (v % 10u)); v /= 10u; }
    buf_cat(buf, cap, io, &tmp[i]);
}

static void buf_i32(char *buf, size_t cap, size_t *io, int32_t v) {
    if (v < 0) { buf_cat(buf, cap, io, "-"); buf_u64(buf, cap, io, (uint64_t)(-(int64_t)v)); }
    else buf_u64(buf, cap, io, (uint64_t)v);
}

static bool is_nonzero_digits(const char *s, size_t n) {
    if (!s || n == 0u || n > 20u || s[0] < '1' || s[0] > '9') return false;
    for (size_t i = 1u; i < n; ++i) {
        if (s[i] < '0' || s[i] > '9') return false;
    }
    return true;
}

bool bf_adapter_read_uin(const BfMsfPlatform *plat, const BfAdapterCompatCfg *cfg,
                         const BfMsfInstance *inst, char *out, size_t cap) {
    if (out && cap > 0u) out[0] = '\0';
    if (!plat || !plat->read_safe || !cfg || !inst) return false;
    uint32_t u_off = 0u;
    if (inst->kind == BF_MSF_CORE) u_off = cfg->uin_offset;
    else if (inst->kind == BF_MSF_LEGACY) u_off = cfg->legacy_uin_offset;
    if (u_off == 0u) return false;
    if (inst->primary_this < 0x1000u || inst->primary_this > UINTPTR_MAX - u_off) return false;
    const BfStlOps *ops = bf_stl_ops_get(cfg->stl_abi);
    if (!ops || !ops->read_string) return false;
    BfBytesView bv = { 0u, 0u };
    if (!ops->read_string(plat, inst->primary_this + u_off, 20u, &bv)) return false;
    if (bv.len == 0u || bv.len > 20u || bv.ptr < 0x1000u) return false;
    char tmp[24];
    if (!plat->read_safe(plat->ctx, bv.ptr, tmp, bv.len)) return false;
    if (!is_nonzero_digits(tmp, bv.len)) return false;
    if (out && cap > bv.len) {
        bf_memcpy(out, tmp, bv.len);
        out[bv.len] = '\0';
    }
    return true;
}

static uint32_t std_function_callable_offset(BfStlAbiKind kind) {
    BfStlAbiKind k = (kind == BF_STL_UNKNOWN) ? bf_stl_ops_default()->kind : kind;
    if (k == BF_STL_MSVC) return 0x38u;      /* _Mystorage._Ptrs[7] */
    if (k == BF_STL_LIBSTDCXX) return 0x10u; /* _M_manager */
    return 0x20u;                            /* libc++ __f_ */
}

bool bf_adapter_check_instance(const BfMsfPlatform *plat, const BfAdapterCompatCfg *cfg,
                               bool conflict, const BfMsfInstance *inst,
                               int32_t *out_reason_code, const char **out_reason_str) {
    if (!plat || !plat->read_safe || !cfg || !inst) {
        if (out_reason_code) *out_reason_code = BF_ERR_NOT_READY;
        if (out_reason_str) *out_reason_str = "not_initialized";
        return false;
    }
    if (conflict) {
        if (out_reason_code) *out_reason_code = BF_ERR_INVALID_ARG;
        if (out_reason_str) *out_reason_str = "msf_kind_conflict";
        return false;
    }
    if (inst->kind == BF_MSF_UNKNOWN || inst->primary_this < 0x1000u) {
        if (out_reason_code) *out_reason_code = BF_ERR_NOT_READY;
        if (out_reason_str) *out_reason_str = "singleton_not_found";
        return false;
    }

    uintptr_t vp0 = 0u;
    if (!plat->read_safe(plat->ctx, inst->primary_this, &vp0, sizeof(vp0)) || vp0 != inst->primary_vtable) {
        if (out_reason_code) *out_reason_code = BF_ERR_INVALID_ARG;
        if (out_reason_str) *out_reason_str = "primary_vtable_mismatch";
        return false;
    }

    if (inst->kind == BF_MSF_LEGACY) {
        if (inst->api_offset == 0u) {
            if (inst->api_this != inst->primary_this) {
                if (out_reason_code) *out_reason_code = BF_ERR_INVALID_ARG;
                if (out_reason_str) *out_reason_str = "legacy_this_offset_invalid";
                return false;
            }
        } else {
            uintptr_t lvp1 = 0u;
            if (inst->api_vtable == 0u || inst->primary_this > UINTPTR_MAX - inst->api_offset ||
                inst->api_this != inst->primary_this + inst->api_offset) {
                if (out_reason_code) *out_reason_code = BF_ERR_INVALID_ARG;
                if (out_reason_str) *out_reason_str = "legacy_this_offset_invalid";
                return false;
            }
            if (!plat->read_safe(plat->ctx, inst->api_this, &lvp1, sizeof(lvp1)) || lvp1 != inst->api_vtable) {
                if (out_reason_code) *out_reason_code = BF_ERR_INVALID_ARG;
                if (out_reason_str) *out_reason_str = "legacy_api_vtable_mismatch";
                return false;
            }
        }
        if (cfg->messenger_offset > 0u) {
            uintptr_t msg = 0u;
            if (inst->primary_this > UINTPTR_MAX - cfg->messenger_offset ||
                !plat->read_safe(plat->ctx, inst->primary_this + cfg->messenger_offset, &msg, sizeof(msg)) ||
                msg == 0u) {
                if (out_reason_code) *out_reason_code = BF_ERR_NOT_READY;
                if (out_reason_str) *out_reason_str = "messenger_null";
                return false;
            }
        }
        if (cfg->legacy_uin_offset > 0u && !bf_adapter_read_uin(plat, cfg, inst, NULL, 0u)) {
            if (out_reason_code) *out_reason_code = BF_ERR_NOT_READY;
            if (out_reason_str) *out_reason_str = "uin_empty";
            return false;
        }
        if (out_reason_code) *out_reason_code = BF_OK;
        if (out_reason_str) *out_reason_str = "ready";
        return true;
    }

    if (inst->api_vtable == 0u ||
        (inst->api_offset == 0u && inst->api_vtable != inst->primary_vtable) ||
        inst->primary_this > UINTPTR_MAX - inst->api_offset ||
        inst->api_this != inst->primary_this + inst->api_offset) {
        if (out_reason_code) *out_reason_code = BF_ERR_INVALID_ARG;
        if (out_reason_str) *out_reason_str = "core_api_offset_invalid";
        return false;
    }
    uintptr_t vp1 = 0u;
    if (!plat->read_safe(plat->ctx, inst->api_this, &vp1, sizeof(vp1)) || vp1 != inst->api_vtable) {
        if (out_reason_code) *out_reason_code = BF_ERR_INVALID_ARG;
        if (out_reason_str) *out_reason_str = "core_api_vtable_mismatch";
        return false;
    }
    uint32_t s_off = inst->sign_cb_offset ? inst->sign_cb_offset : cfg->sign_cb_offset;
    if (s_off == 0u || inst->primary_this > UINTPTR_MAX - s_off) {
        if (out_reason_code) *out_reason_code = BF_ERR_NOT_READY;
        if (out_reason_str) *out_reason_str = "sign_cb_offset_unset";
        return false;
    }
    uint32_t inner = cfg->sign_cb_is_std_function ? std_function_callable_offset(cfg->stl_abi) : 0u;
    if (s_off > UINT32_MAX - inner || inst->primary_this > UINTPTR_MAX - (s_off + inner)) {
        if (out_reason_code) *out_reason_code = BF_ERR_NOT_READY;
        if (out_reason_str) *out_reason_str = "sign_cb_overflow";
        return false;
    }
    uintptr_t cb = 0u;
    if (!plat->read_safe(plat->ctx, inst->primary_this + s_off + inner, &cb, sizeof(cb)) || cb == 0u) {
        if (out_reason_code) *out_reason_code = BF_ERR_NOT_READY;
        if (out_reason_str) *out_reason_str = "sign_callback_null";
        return false;
    }
    if (cfg->uin_offset > 0u && !bf_adapter_read_uin(plat, cfg, inst, NULL, 0u)) {
        if (out_reason_code) *out_reason_code = BF_ERR_NOT_READY;
        if (out_reason_str) *out_reason_str = "uin_empty";
        return false;
    }
    if (out_reason_code) *out_reason_code = BF_OK;
    if (out_reason_str) *out_reason_str = "ready";
    return true;
}

bool bf_adapter_is_ready(const BfAdapterRuntime *rt, int32_t *out_reason_code, const char **out_reason_str) {
    if (!rt) {
        if (out_reason_code) *out_reason_code = BF_ERR_NOT_READY;
        if (out_reason_str) *out_reason_str = "not_initialized";
        return false;
    }
    return bf_adapter_check_instance(rt->plat, &rt->cfg,
                                     BF_ATOMIC_LOAD_U32(&rt->conflict_detected) != 0u,
                                     &rt->inst, out_reason_code, out_reason_str);
}

int bf_adapter_format_diag(const BfAdapterRuntime *rt, char *buf, size_t cap, size_t *out_len) {
    if (!buf || cap < 32u) return BF_ERR_INVALID_ARG;
    size_t io = 0;
    const char *kind_s = "unknown";
    if (rt) {
        BfMsfKind k = (BfMsfKind)BF_ATOMIC_LOAD_U32(&rt->active_kind);
        if (k == BF_MSF_LEGACY) kind_s = "legacy";
        else if (k == BF_MSF_CORE) kind_s = "core";
    }
    int32_t rcode = 0;
    const char *rstr = "none";
    bool ready = rt ? bf_adapter_is_ready(rt, &rcode, &rstr) : false;
    buf_cat(buf, cap, &io, "{\"kind\":\""); buf_cat(buf, cap, &io, kind_s);
    buf_cat(buf, cap, &io, "\",\"ready\":"); buf_cat(buf, cap, &io, ready ? "true" : "false");
    buf_cat(buf, cap, &io, ",\"reason\":\""); buf_cat(buf, cap, &io, rstr);
    buf_cat(buf, cap, &io, "\",\"api_offset\":"); buf_u64(buf, cap, &io, rt ? rt->inst.api_offset : 0u);
    buf_cat(buf, cap, &io, ",\"core_send_slot\":"); buf_i32(buf, cap, &io, rt ? rt->syms.core_send_vt_slot : -1);
    buf_cat(buf, cap, &io, ",\"abi_verified\":"); buf_cat(buf, cap, &io, (rt && rt->cfg.abi_verified_for_send) ? "true" : "false");
    buf_cat(buf, cap, &io, ",\"conflict\":"); buf_cat(buf, cap, &io, (rt && BF_ATOMIC_LOAD_U32(&rt->conflict_detected)) ? "true" : "false");
    buf_cat(buf, cap, &io, ",\"hooks\":"); buf_u64(buf, cap, &io, (rt && rt->hooks_installed) ? 1u : 0u);
    buf_cat(buf, cap, &io, ",\"rx_ok\":"); buf_u64(buf, cap, &io, rt ? BF_ATOMIC_LOAD_U64(&rt->rx_packets_ok) : 0u);
    buf_cat(buf, cap, &io, ",\"rx_bad\":"); buf_u64(buf, cap, &io, rt ? BF_ATOMIC_LOAD_U64(&rt->rx_packets_bad) : 0u);
    buf_cat(buf, cap, &io, ",\"wrapper_size\":"); buf_u64(buf, cap, &io, rt ? (uint64_t)rt->syms.wrapper.image_size : 0u);
    buf_cat(buf, cap, &io, "}");
    if (out_len) *out_len = io;
    return BF_OK;
}

static int legacy_probe_symbols(const BfModuleRange *wrapper, const void *compat_cfg, void *ctx) {
    BfAdapterRuntime *rt = (BfAdapterRuntime *)ctx;
    if (!rt) return BF_ERR_INVALID_ARG;
    const BfAdapterCompatCfg *cfg = compat_cfg ? (const BfAdapterCompatCfg *)compat_cfg : &rt->cfg;
    return bf_discovery_probe_all(rt->plat, rt->inspect, wrapper, cfg, &rt->syms);
}

static int legacy_discover_instance(const BfModuleRange *wrapper, void *ctx, BfMsfInstance *out) {
    BfAdapterRuntime *rt = (BfAdapterRuntime *)ctx;
    if (!rt || !out) return BF_ERR_INVALID_ARG;
    BfMsfKind k = BF_MSF_UNKNOWN;
    uintptr_t p = 0u;
    int rc = bf_discovery_scan_singleton(rt->plat, wrapper, &rt->syms, &k, &p);
    if (rc != BF_OK) return rc;
    if (k != BF_MSF_LEGACY) return BF_ERR_NOT_FOUND;
    rc = bf_discovery_classify_this(rt, p);
    if (rc == BF_OK) *out = rt->inst;
    return rc;
}

static bool legacy_is_ready(const BfMsfInstance *inst, int32_t *out_reason_code) {
    if (!inst || inst->kind != BF_MSF_LEGACY || inst->primary_this < 0x1000u) {
        if (out_reason_code) *out_reason_code = BF_ERR_NOT_READY;
        return false;
    }
    BfAdapterRuntime *rt = bf_recv_get_active_runtime();
    if (rt && rt->inst.primary_this == inst->primary_this) return bf_adapter_is_ready(rt, out_reason_code, NULL);
    if (out_reason_code) *out_reason_code = BF_OK;
    return true;
}

static int legacy_send_sso(const BfMsfInstance *inst, void *ctx, const BfSsoSendReq *req, uint64_t *out_seq) {
    BfAdapterRuntime *rt = (BfAdapterRuntime *)ctx;
    if (!rt || !inst || !req || !out_seq) return BF_ERR_INVALID_ARG;
    if (inst->kind != BF_MSF_LEGACY) return BF_ERR_INVALID_ARG;
    if (BF_ATOMIC_LOAD_U32(&rt->conflict_detected) != 0u) return BF_ERR_INVALID_ARG;

    int vrc = bf_msf_dispatch_validate(rt->plat, bf_msf_ops_legacy(), inst);
    if (vrc != BF_OK) return vrc;
    if (!rt->cfg.abi_verified_for_send) {
        rt->last_reason = "abi_call_proto_unverified";
        return BF_ERR_NOT_READY;
    }
    if (rt->syms.legacy_send_fn < 0x1000u) {
        rt->last_reason = "legacy_send_fn_unavailable";
        return BF_ERR_NOT_READY;
    }
    BfSendAbiKind sabi = (rt->cfg.legacy_send_abi != BF_SEND_ABI_NONE) ? rt->cfg.legacy_send_abi : rt->cfg.send_abi;
    if (sabi != BF_SEND_ABI_LEGACY_V1 && sabi != BF_SEND_ABI_LEGACY_V2_FU2) {
        rt->last_reason = "legacy_send_fn_unavailable";
        return BF_ERR_NOT_READY;
    }
    int32_t rc_r = 0; const char *rs = NULL;
    if (rt->inst.primary_this == inst->primary_this && !bf_adapter_is_ready(rt, &rc_r, &rs)) {
        rt->last_reason = rs;
        return rc_r;
    }
    if (sabi == BF_SEND_ABI_LEGACY_V2_FU2) {
        return bf_send_v2_fu2_call(rt, inst->api_this, rt->syms.legacy_send_fn, req, out_seq);
    }
    BfSendLegacyV1Fn fn = (BfSendLegacyV1Fn)rt->syms.legacy_send_fn;
    return fn(inst->api_this, req->cmd, req->cmd_len, req->body, req->body_len, out_seq);
}

static int legacy_install_recv(void *ctx) {
    BfAdapterRuntime *rt = (BfAdapterRuntime *)ctx;
    return rt ? bf_recv_install_hook(rt, rt->syms.legacy_recv_fn, false) : BF_ERR_INVALID_ARG;
}

static int legacy_uninstall_recv(void *ctx, uint32_t timeout_ms) {
    BfAdapterRuntime *rt = (BfAdapterRuntime *)ctx;
    return bf_recv_uninstall_hook(rt, timeout_ms, NULL);
}

static int legacy_dump_diag(const void *ctx, char *buf, size_t cap, size_t *out_len) {
    return bf_adapter_format_diag((const BfAdapterRuntime *)ctx, buf, cap, out_len);
}

static const BfMsfOps g_ops_legacy = {
    BF_MSF_LEGACY,
    "legacy",
    legacy_probe_symbols,
    legacy_discover_instance,
    legacy_is_ready,
    legacy_send_sso,
    legacy_install_recv,
    legacy_uninstall_recv,
    legacy_dump_diag
};

const BfMsfOps *bf_msf_ops_legacy(void) { return &g_ops_legacy; }
