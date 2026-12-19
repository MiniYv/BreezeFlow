#include "bf_msf_adapter.h"
#include "ams1_frame.h"

extern int  bf_adapter_format_diag(const BfAdapterRuntime *rt, char *buf, size_t cap, size_t *out_len);
extern bool bf_adapter_check_instance(const BfMsfPlatform *plat, const BfAdapterCompatCfg *cfg,
                                      bool conflict, const BfMsfInstance *inst,
                                      int32_t *out_reason_code, const char **out_reason_str);
extern bool bf_mpsc_try_push_ex(struct BfMpscRing *r, uint16_t op, uint64_t req_id, uint64_t seq, int32_t status,
                                const uint8_t *cmd, uint32_t cmd_len, const uint8_t *body, uint32_t body_len);

/* Zero-heap-coupling fu2::abi_400<capacity=16> callback bridge */
#define BF_FU2_CTX_MAGIC 0x42464D5346553231ULL

struct BfFu2Vtable;
typedef void (*BfFu2ManageFn)(struct BfFu2Vtable *dst_vt, uint32_t op,
                              void *src_storage, size_t src_cap,
                              void *dst_storage, size_t dst_cap);
typedef void (*BfFu2InvokeFn)(void *storage, size_t cap,
                              int32_t result, const void *err_str, const void *body_vec);

typedef struct BfFu2Vtable {
    BfFu2ManageFn manage;
    BfFu2InvokeFn invoke;
} BfFu2Vtable;

typedef struct BfFu2Fn16 {
    _Alignas(16) uint8_t storage[16];
    BfFu2Vtable          vt;
} BfFu2Fn16;

typedef struct BfLibcxxStringView {
    uint64_t w[3];
} BfLibcxxStringView;

typedef struct BfStdVecView {
    uint64_t begin;
    uint64_t end;
    uint64_t cap_end;
} BfStdVecView;

typedef void (*BfSendSsoV2Fu2Fn)(uintptr_t target_this,
                                 const BfLibcxxStringView *cmd,
                                 const BfStdVecView *body,
                                 BfFu2Fn16 *cb);

typedef struct BfFu2CbCtx {
    uint64_t             magic;
    uint32_t             refs;
    uint32_t             invoked;
    uint32_t             expect_reply;
    BfStlAbiKind         stl_abi;
    uint64_t             request_id;
    const BfMsfPlatform *plat;
    BfAdapterRuntime    *rt;
    uint32_t             cmd_len;
    char                 cmd[BF_MSF_MAX_CMD_LEN + 1u];
} BfFu2CbCtx;

static uint32_t g_fu2_active_calls = 0u;

uint32_t bf_fu2_get_active_calls(void) {
    return BF_ATOMIC_LOAD_U32(&g_fu2_active_calls);
}

void bf_fu2_wait_active_drain(const BfMsfPlatform *plat, uint32_t max_ms) {
    uint32_t waited = 0u;
    while (BF_ATOMIC_LOAD_U32(&g_fu2_active_calls) > 0u && waited < max_ms) {
        if (plat && plat->sleep_ms) { plat->sleep_ms(plat->ctx, 5u); waited += 5u; }
        else break;
    }
}

static BfFu2CbCtx *fu2_load_ctx(const void *storage, size_t cap) {
    if (!storage || cap < sizeof(BfFu2CbCtx *)) return NULL;
    BfFu2CbCtx *ctx = NULL;
    bf_memcpy(&ctx, storage, sizeof(ctx));
    return ctx;
}

static void fu2_store_ctx(void *storage, size_t cap, BfFu2CbCtx *ctx) {
    if (!storage || cap < sizeof(BfFu2CbCtx *)) return;
    bf_memcpy(storage, &ctx, sizeof(ctx));
}

static void fu2_release_ctx(BfFu2CbCtx *ctx) {
    if (!ctx || ctx->magic != BF_FU2_CTX_MAGIC) return;
    uint32_t prev = __atomic_fetch_sub(&ctx->refs, 1u, __ATOMIC_SEQ_CST);
    if (prev == 1u) {
        BfAdapterRuntime *rt = ctx->rt;
        const BfMsfPlatform *plat = ctx->plat;
        ctx->magic = 0u;
        if (plat && plat->free) plat->free(plat->ctx, ctx);
        if (rt) (void)__atomic_fetch_sub(&rt->v2_inflight_cbs, 1u, __ATOMIC_SEQ_CST);
    }
}

static void bf_fu2_empty_invoke(void *storage, size_t cap, int32_t result, const void *err_str, const void *body_vec) {
    (void)storage; (void)cap; (void)result; (void)err_str; (void)body_vec;
}

static void bf_fu2_empty_manage(BfFu2Vtable *dst_vt, uint32_t op,
                                void *src_storage, size_t src_cap,
                                void *dst_storage, size_t dst_cap) {
    (void)src_storage; (void)src_cap; (void)dst_cap;
    if (op < 2u) {
        if (dst_vt) { dst_vt->manage = bf_fu2_empty_manage; dst_vt->invoke = bf_fu2_empty_invoke; }
        return;
    }
    if (op == 2u || op == 3u) return;
    if (dst_storage) {
        uint64_t is_empty = 1u;
        bf_memcpy(dst_storage, &is_empty, sizeof(is_empty));
    }
}

static void bf_fu2_invoke(void *storage, size_t cap, int32_t result, const void *err_str, const void *body_vec) {
    (void)__atomic_fetch_add(&g_fu2_active_calls, 1u, __ATOMIC_SEQ_CST);
    BfFu2CbCtx *ctx = fu2_load_ctx(storage, cap);
    if (!ctx || ctx->magic != BF_FU2_CTX_MAGIC) goto out;
    uint32_t expected = 0u;
    if (!BF_ATOMIC_CAS_U32(&ctx->invoked, &expected, 1u)) goto out;

    uint64_t seq = bf_recv_tls_mark_v2_reply();
    if (!ctx->expect_reply || !ctx->rt || !ctx->plat || !ctx->plat->read_safe) goto out;
    BfAdapterRuntime *rt = ctx->rt;
    if (BF_ATOMIC_LOAD_U32(&rt->shutdown_flag) != 0u ||
        BF_ATOMIC_LOAD_U32(&rt->conflict_detected) != 0u || !rt->ring) goto out;

    const BfStlOps *stl = bf_stl_ops_get(ctx->stl_abi);
    bool pushed = false;
    if (result == 0) {
        BfBytesView bv = { 0u, 0u };
        if (body_vec && (uintptr_t)body_vec >= 0x1000u &&
            stl->read_vector(ctx->plat, (uintptr_t)body_vec, BF_MSF_MAX_BODY_LEN, &bv) &&
            bf_recv_probe_pages_readable(ctx->plat, bv.ptr, bv.len)) {
            const uint8_t *bp = (bv.len > 0u) ? (const uint8_t *)bv.ptr : NULL;
            pushed = bf_mpsc_try_push_ex(rt->ring, (uint16_t)BF_OP_SEND_REPLY, ctx->request_id, seq, 0,
                                         (const uint8_t *)ctx->cmd, ctx->cmd_len, bp, (uint32_t)bv.len);
        } else {
            static const char bad_msg[] = "invalid_response_vector";
            pushed = bf_mpsc_try_push_ex(rt->ring, (uint16_t)BF_OP_SEND_REPLY, ctx->request_id, seq, BF_ERR_PROTOCOL,
                                         (const uint8_t *)ctx->cmd, ctx->cmd_len,
                                         (const uint8_t *)bad_msg, (uint32_t)(sizeof(bad_msg) - 1u));
        }
    } else {
        uint8_t ebuf[512];
        size_t elen = 0u;
        BfBytesView ev = { 0u, 0u };
        if (err_str && (uintptr_t)err_str >= 0x1000u &&
            stl->read_string(ctx->plat, (uintptr_t)err_str, sizeof(ebuf) - 1u, &ev) && ev.len > 0u) {
            if (ctx->plat->read_safe(ctx->plat->ctx, ev.ptr, ebuf, ev.len)) elen = ev.len;
        }
        pushed = bf_mpsc_try_push_ex(rt->ring, (uint16_t)BF_OP_SEND_REPLY, ctx->request_id, seq, result,
                                     (const uint8_t *)ctx->cmd, ctx->cmd_len,
                                     elen > 0u ? ebuf : NULL, (uint32_t)elen);
    }
    if (pushed) {
        BF_ATOMIC_ADD_U64(&rt->rx_packets_ok, 1u);
        if (rt->recv_wake_cb) rt->recv_wake_cb(rt->recv_wake_ctx);
    }
out:
    (void)__atomic_fetch_sub(&g_fu2_active_calls, 1u, __ATOMIC_SEQ_CST);
}

static void bf_fu2_manage(BfFu2Vtable *dst_vt, uint32_t op,
                          void *src_storage, size_t src_cap,
                          void *dst_storage, size_t dst_cap) {
    if (op == 0u) { /* move */
        BfFu2CbCtx *ctx = fu2_load_ctx(src_storage, src_cap);
        if (src_storage == dst_storage && dst_cap >= sizeof(BfFu2CbCtx *)) {
            if (dst_vt) { dst_vt->manage = bf_fu2_manage; dst_vt->invoke = bf_fu2_invoke; }
            return;
        }
        fu2_store_ctx(src_storage, src_cap, NULL);
        if (dst_storage && dst_cap >= sizeof(BfFu2CbCtx *)) {
            fu2_store_ctx(dst_storage, dst_cap, ctx);
            if (dst_vt) { dst_vt->manage = bf_fu2_manage; dst_vt->invoke = bf_fu2_invoke; }
        } else {
            if (dst_vt) { dst_vt->manage = bf_fu2_empty_manage; dst_vt->invoke = bf_fu2_empty_invoke; }
            fu2_release_ctx(ctx);
        }
        return;
    }
    if (op == 1u) { /* copy */
        BfFu2CbCtx *ctx = fu2_load_ctx(src_storage, src_cap);
        if (dst_storage && dst_cap >= sizeof(BfFu2CbCtx *)) {
            if (ctx && ctx->magic == BF_FU2_CTX_MAGIC) (void)__atomic_fetch_add(&ctx->refs, 1u, __ATOMIC_SEQ_CST);
            fu2_store_ctx(dst_storage, dst_cap, ctx);
            if (dst_vt) { dst_vt->manage = bf_fu2_manage; dst_vt->invoke = bf_fu2_invoke; }
        } else if (dst_vt) {
            dst_vt->manage = bf_fu2_empty_manage; dst_vt->invoke = bf_fu2_empty_invoke;
        }
        return;
    }
    if (op == 2u || op == 3u) { /* destroy_and_reset / destroy */
        BfFu2CbCtx *ctx = fu2_load_ctx(src_storage, src_cap);
        fu2_store_ctx(src_storage, src_cap, NULL);
        if (op == 2u && dst_vt) {
            dst_vt->manage = bf_fu2_empty_manage;
            dst_vt->invoke = bf_fu2_empty_invoke;
        }
        fu2_release_ctx(ctx);
        return;
    }
    /* op >= 4: is_empty (caller may pass dst_vt=NULL, src_storage=NULL) */
    if (dst_storage) {
        uint64_t is_empty = 0u;
        bf_memcpy(dst_storage, &is_empty, sizeof(is_empty));
    }
}

int bf_send_v2_fu2_call(BfAdapterRuntime *rt, uintptr_t target_this, uintptr_t send_fn,
                        const BfSsoSendReq *req, uint64_t *out_seq) {
    if (!rt || !rt->plat || !rt->plat->alloc || !rt->plat->free || !req || !out_seq) return BF_ERR_INVALID_ARG;
    if (target_this < 0x1000u || send_fn < 0x1000u || !req->cmd || req->cmd_len == 0u ||
        req->cmd_len > BF_MSF_MAX_CMD_LEN || req->body_len > BF_MSF_MAX_BODY_LEN) {
        return BF_ERR_INVALID_ARG;
    }
    if (req->body_len > 0u && !req->body) return BF_ERR_INVALID_ARG;
    BfStlAbiKind abi = (rt->cfg.stl_abi == BF_STL_UNKNOWN) ? bf_stl_ops_default()->kind : rt->cfg.stl_abi;
    if (abi != BF_STL_LIBCXX) {
        rt->last_reason = "v2_fu2_requires_libcxx";
        return BF_ERR_INVALID_ARG;
    }
    if (BF_ATOMIC_LOAD_U32(&rt->shutdown_flag) != 0u) return BF_ERR_DETACHING;

    BfFu2CbCtx *ctx = (BfFu2CbCtx *)rt->plat->alloc(rt->plat->ctx, sizeof(BfFu2CbCtx));
    if (!ctx) return BF_ERR_NO_MEM;
    bf_memzero(ctx, sizeof(*ctx));
    ctx->magic = BF_FU2_CTX_MAGIC;
    ctx->refs = 1u;
    ctx->expect_reply = ((req->flags & BF_MSF_FLAG_NO_REPLY) == 0u) ? 1u : 0u;
    ctx->stl_abi = abi;
    ctx->request_id = req->request_id;
    ctx->plat = rt->plat;
    ctx->rt = rt;
    ctx->cmd_len = req->cmd_len;
    bf_memcpy(ctx->cmd, req->cmd, req->cmd_len);
    ctx->cmd[req->cmd_len] = '\0';
    (void)__atomic_fetch_add(&rt->v2_inflight_cbs, 1u, __ATOMIC_SEQ_CST);

    char cmd_buf[BF_MSF_MAX_CMD_LEN + 1u];
    bf_memcpy(cmd_buf, req->cmd, req->cmd_len);
    cmd_buf[req->cmd_len] = '\0';

    BfLibcxxStringView cmd_str;
    bf_memzero(&cmd_str, sizeof(cmd_str));
    if (req->cmd_len <= 22u) {
        uint8_t *raw = (uint8_t *)&cmd_str;
        raw[0] = (uint8_t)(req->cmd_len << 1);
        bf_memcpy(raw + 1, cmd_buf, req->cmd_len + 1u);
    } else {
        uint64_t cap = ((uint64_t)req->cmd_len + 16ULL) & ~15ULL;
        if (cap < 32ULL) cap = 32ULL;
        cmd_str.w[0] = cap | 1ULL;
        cmd_str.w[1] = (uint64_t)req->cmd_len;
        cmd_str.w[2] = (uint64_t)(uintptr_t)cmd_buf;
    }

    BfStdVecView body_vec;
    if (req->body_len > 0u) {
        uint64_t beg = (uint64_t)(uintptr_t)req->body;
        body_vec.begin = beg;
        body_vec.end = beg + (uint64_t)req->body_len;
        body_vec.cap_end = body_vec.end;
    } else {
        body_vec.begin = 0u;
        body_vec.end = 0u;
        body_vec.cap_end = 0u;
    }

    BfFu2Fn16 cb;
    bf_memzero(&cb, sizeof(cb));
    fu2_store_ctx(cb.storage, sizeof(cb.storage), ctx);
    cb.vt.manage = bf_fu2_manage;
    cb.vt.invoke = bf_fu2_invoke;

    *out_seq = 0u; /* async seq, correlated via BF_MSF_FLAG_SEQ_PENDING + request_id */
    BfSendSsoV2Fu2Fn fn = (BfSendSsoV2Fu2Fn)send_fn;
    fn(target_this, &cmd_str, &body_vec, &cb);
#ifndef _WIN32
    /* SysV ABI is caller-destroy; MSVC x64 ABI is callee-destroy (must not double-destroy). */
    if (cb.vt.manage) {
        cb.vt.manage(&cb.vt, 3u, cb.storage, sizeof(cb.storage), NULL, 0u);
    }
#endif
    return BF_OK;
}

static int core_probe_symbols(const BfModuleRange *wrapper, const void *compat_cfg, void *ctx) {
    BfAdapterRuntime *rt = (BfAdapterRuntime *)ctx;
    if (!rt) return BF_ERR_INVALID_ARG;
    const BfAdapterCompatCfg *cfg = compat_cfg ? (const BfAdapterCompatCfg *)compat_cfg : &rt->cfg;
    return bf_discovery_probe_all(rt->plat, rt->inspect, wrapper, cfg, &rt->syms);
}

static int core_discover_instance(const BfModuleRange *wrapper, void *ctx, BfMsfInstance *out) {
    BfAdapterRuntime *rt = (BfAdapterRuntime *)ctx;
    if (!rt || !out) return BF_ERR_INVALID_ARG;
    BfMsfKind k = BF_MSF_UNKNOWN;
    uintptr_t p = 0u;
    int rc = bf_discovery_scan_singleton(rt->plat, wrapper, &rt->syms, &k, &p);
    if (rc != BF_OK) return rc;
    if (k != BF_MSF_CORE) return BF_ERR_NOT_FOUND;
    rc = bf_discovery_classify_this(rt, p);
    if (rc == BF_OK) *out = rt->inst;
    return rc;
}

static bool core_is_ready(const BfMsfInstance *inst, int32_t *out_reason_code) {
    if (!inst || inst->kind != BF_MSF_CORE || inst->primary_this < 0x1000u ||
        inst->api_vtable == 0u ||
        (inst->api_offset == 0u && inst->api_vtable != inst->primary_vtable) ||
        inst->primary_this > UINTPTR_MAX - inst->api_offset ||
        inst->api_this != inst->primary_this + inst->api_offset ||
        inst->sign_cb_offset == 0u) {
        if (out_reason_code) *out_reason_code = BF_ERR_NOT_READY;
        return false;
    }
    BfAdapterRuntime *rt = bf_recv_get_active_runtime();
    if (rt && rt->inst.primary_this == inst->primary_this) return bf_adapter_is_ready(rt, out_reason_code, NULL);
    if (out_reason_code) *out_reason_code = BF_OK;
    return true;
}

static int core_send_sso(const BfMsfInstance *inst, void *ctx, const BfSsoSendReq *req, uint64_t *out_seq) {
    BfAdapterRuntime *rt = (BfAdapterRuntime *)ctx;
    if (!rt || !inst || !req || !out_seq) return BF_ERR_INVALID_ARG;
    if (inst->kind != BF_MSF_CORE) return BF_ERR_INVALID_ARG;
    if (BF_ATOMIC_LOAD_U32(&rt->conflict_detected) != 0u) return BF_ERR_INVALID_ARG;

    if (!rt->cfg.sign_cb_is_std_function) {
        int vrc = bf_msf_dispatch_validate(rt->plat, bf_msf_ops_core(), inst);
        if (vrc != BF_OK) {
            if (vrc == BF_ERR_NOT_READY) rt->last_reason = "sign_callback_null";
            return vrc;
        }
    } else {
        int32_t rc_r = 0; const char *rs = NULL;
        if (!bf_adapter_check_instance(rt->plat, &rt->cfg, false, inst, &rc_r, &rs)) {
            rt->last_reason = rs;
            return rc_r;
        }
    }

    if (!rt->cfg.abi_verified_for_send) {
        rt->last_reason = "abi_call_proto_unverified";
        return BF_ERR_NOT_READY;
    }
    if (rt->syms.core_send_fn < 0x1000u) {
        rt->last_reason = "core_send_fn_unavailable";
        return BF_ERR_NOT_READY;
    }
    if (rt->cfg.send_abi == BF_SEND_ABI_CORE_V2_FU2) {
        return bf_send_v2_fu2_call(rt, inst->api_this, rt->syms.core_send_fn, req, out_seq);
    }
    if (rt->cfg.send_abi != BF_SEND_ABI_CORE_V1) {
        rt->last_reason = "core_send_fn_unavailable";
        return BF_ERR_NOT_READY;
    }
    BfSendCoreV1Fn fn = (BfSendCoreV1Fn)rt->syms.core_send_fn;
    return fn(inst->api_this, req->cmd, req->cmd_len, req->body, req->body_len, out_seq);
}

static int core_install_recv(void *ctx) {
    BfAdapterRuntime *rt = (BfAdapterRuntime *)ctx;
    return rt ? bf_recv_install_hook(rt, rt->syms.core_recv_fn, true) : BF_ERR_INVALID_ARG;
}

static int core_uninstall_recv(void *ctx, uint32_t timeout_ms) {
    BfAdapterRuntime *rt = (BfAdapterRuntime *)ctx;
    return bf_recv_uninstall_hook(rt, timeout_ms, NULL);
}

static int core_dump_diag(const void *ctx, char *buf, size_t cap, size_t *out_len) {
    return bf_adapter_format_diag((const BfAdapterRuntime *)ctx, buf, cap, out_len);
}

static const BfMsfOps g_ops_core = {
    BF_MSF_CORE,
    "core",
    core_probe_symbols,
    core_discover_instance,
    core_is_ready,
    core_send_sso,
    core_install_recv,
    core_uninstall_recv,
    core_dump_diag
};

const BfMsfOps *bf_msf_ops_core(void) { return &g_ops_core; }
