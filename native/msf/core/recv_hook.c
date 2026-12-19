#include "bf_msf_adapter.h"
#include "ams1_frame.h"

extern bool bf_pending_take(struct BfPendingTable *t, const char *cmd, uint32_t cmd_len,
                            uint64_t seq, uint64_t now_ms, uint64_t *out_req_id);
extern bool bf_mpsc_try_push(struct BfMpscRing *r, uint16_t op, uint64_t req_id, uint64_t seq,
                             const uint8_t *cmd, uint32_t cmd_len, const uint8_t *body, uint32_t body_len);

static uint64_t g_active_rt = 0u;

void bf_recv_set_active_runtime(BfAdapterRuntime *rt) {
    __atomic_store_n(&g_active_rt, (uint64_t)(uintptr_t)rt, __ATOMIC_SEQ_CST);
}

BfAdapterRuntime *bf_recv_get_active_runtime(void) {
    return (BfAdapterRuntime *)(uintptr_t)__atomic_load_n(&g_active_rt, __ATOMIC_SEQ_CST);
}

#ifndef _WIN32
static _Thread_local struct {
    uint32_t depth;
    uint32_t cb_fired;
    uint64_t seq;
} g_recv_tls;
#else
/* Zero-CRT /nodefaultlib TLS replacement: static 64-slot atomic TID table (no _tls_index). */
extern __declspec(dllimport) unsigned long __stdcall GetCurrentThreadId(void);
#define BF_WIN_TLS_SLOTS 64u
typedef struct BfRecvTlsSlot {
    uint32_t tid;
    uint32_t depth;
    uint32_t cb_fired;
    uint64_t seq;
} BfRecvTlsSlot;
static BfRecvTlsSlot g_win_recv_tls[BF_WIN_TLS_SLOTS];

static BfRecvTlsSlot *win_tls_find(uint32_t tid) {
    if (tid == 0u) return NULL;
    uint32_t start = (tid * 2654435761u) & (BF_WIN_TLS_SLOTS - 1u);
    for (uint32_t i = 0u; i < BF_WIN_TLS_SLOTS; ++i) {
        BfRecvTlsSlot *s = &g_win_recv_tls[(start + i) & (BF_WIN_TLS_SLOTS - 1u)];
        if (BF_ATOMIC_LOAD_U32(&s->tid) == tid) return s;
    }
    return NULL;
}

static BfRecvTlsSlot *win_tls_acquire(uint32_t tid) {
    if (tid == 0u) return NULL;
    BfRecvTlsSlot *existing = win_tls_find(tid);
    if (existing) return existing;
    uint32_t start = (tid * 2654435761u) & (BF_WIN_TLS_SLOTS - 1u);
    for (uint32_t i = 0u; i < BF_WIN_TLS_SLOTS; ++i) {
        BfRecvTlsSlot *s = &g_win_recv_tls[(start + i) & (BF_WIN_TLS_SLOTS - 1u)];
        uint32_t z = 0u;
        if (BF_ATOMIC_CAS_U32(&s->tid, &z, tid)) {
            s->depth = 0u;
            s->cb_fired = 0u;
            s->seq = 0u;
            return s;
        }
    }
    return NULL;
}
#endif

uint64_t bf_recv_tls_mark_v2_reply(void) {
#ifndef _WIN32
    if (g_recv_tls.depth > 0u) {
        g_recv_tls.cb_fired = 1u;
        return g_recv_tls.seq;
    }
#else
    BfRecvTlsSlot *s = win_tls_find((uint32_t)GetCurrentThreadId());
    if (s && s->depth > 0u) {
        s->cb_fired = 1u;
        return s->seq;
    }
#endif
    return 0u;
}

bool bf_recv_probe_pages_readable(const BfMsfPlatform *plat, uintptr_t ptr, size_t len) {
    if (len == 0u) return true;
    if (!plat || !plat->read_safe || ptr < 0x1000u || ptr > UINTPTR_MAX - len) return false;
    uint8_t b = 0;
    if (!plat->read_safe(plat->ctx, ptr, &b, 1u)) return false;
    for (size_t off = 4096u; off < len; off += 4096u) {
        if (!plat->read_safe(plat->ctx, ptr + off, &b, 1u)) return false;
    }
    return plat->read_safe(plat->ctx, ptr + len - 1u, &b, 1u);
}

static void apply_prefix_strip(const BfMsfPlatform *plat, BfRecvPrefixMode mode, BfDecodedPacket *pkt) {
    pkt->prefix_stripped = false;
    if (mode == BF_PREFIX_NONE || pkt->body_len < 4u || pkt->body_ptr < 0x1000u) return;
    uint8_t hdr[4];
    if (!plat->read_safe(plat->ctx, pkt->body_ptr, hdr, 4u)) return;
    uint32_t be = ((uint32_t)hdr[0] << 24) | ((uint32_t)hdr[1] << 16) | ((uint32_t)hdr[2] << 8) | hdr[3];
    uint32_t le = ((uint32_t)hdr[3] << 24) | ((uint32_t)hdr[2] << 16) | ((uint32_t)hdr[1] << 8) | hdr[0];
    bool strip = false;
    if (mode == BF_PREFIX_AUTO_BE) strip = (be == pkt->body_len || be == pkt->body_len - 4u);
    else if (mode == BF_PREFIX_BE_INCL) strip = (be == pkt->body_len);
    else if (mode == BF_PREFIX_BE_EXCL) strip = (be == pkt->body_len - 4u);
    else if (mode == BF_PREFIX_LE_INCL) strip = (le == pkt->body_len);
    else if (mode == BF_PREFIX_LE_EXCL) strip = (le == pkt->body_len - 4u);
    if (strip) {
        pkt->body_ptr += 4u;
        pkt->body_len -= 4u;
        pkt->prefix_stripped = true;
    }
}

static bool try_read_body_stl(const BfMsfPlatform *plat, BfStlAbiKind abi, uintptr_t addr, BfBytesView *out) {
    const BfStlOps *ops = bf_stl_ops_get(abi);
    if (ops->read_string(plat, addr, BF_MSF_MAX_BODY_LEN, out) && bf_recv_probe_pages_readable(plat, out->ptr, out->len)) return true;
    if (ops->read_vector(plat, addr, BF_MSF_MAX_BODY_LEN, out) && bf_recv_probe_pages_readable(plat, out->ptr, out->len)) return true;
    return false;
}

static bool try_decode_flat(const BfMsfPlatform *plat, uintptr_t pkt_ptr, BfDecodedPacket *out) {
    BfFlatSsoPacket fp;
    if (pkt_ptr < 0x1000u || !plat->read_safe(plat->ctx, pkt_ptr, &fp, sizeof(fp))) return false;
    if (fp.cmd_len == 0u || fp.cmd_len >= sizeof(out->cmd) || fp.body_len > BF_MSF_MAX_BODY_LEN) return false;
    if (fp.cmd_ptr < 0x1000u || !plat->read_safe(plat->ctx, (uintptr_t)fp.cmd_ptr, out->cmd, (size_t)fp.cmd_len)) return false;
    out->cmd[fp.cmd_len] = '\0';
    if (!bf_stl_is_valid_ascii_cmd(out->cmd, (size_t)fp.cmd_len)) return false;
    if (!bf_recv_probe_pages_readable(plat, (uintptr_t)fp.body_ptr, (size_t)fp.body_len)) return false;
    out->seq = fp.seq;
    out->cmd_len = (uint32_t)fp.cmd_len;
    out->body_ptr = (uintptr_t)fp.body_ptr;
    out->body_len = (uint32_t)fp.body_len;
    return true;
}

static bool try_decode_stl_seq0(const BfMsfPlatform *plat, BfStlAbiKind abi, uintptr_t pkt_ptr, BfDecodedPacket *out) {
    uint64_t seq = 0;
    size_t ssz = bf_stl_string_size(abi);
    if (pkt_ptr < 0x1000u || !plat->read_safe(plat->ctx, pkt_ptr, &seq, sizeof(seq))) return false;
    if (!bf_stl_read_ascii_cmd(plat, abi, pkt_ptr + 8u, out->cmd, sizeof(out->cmd), &out->cmd_len)) return false;
    BfBytesView bv = { 0u, 0u };
    if (!try_read_body_stl(plat, abi, pkt_ptr + 8u + ssz, &bv)) return false;
    out->seq = seq;
    out->body_ptr = bv.ptr;
    out->body_len = (uint32_t)bv.len;
    return true;
}

static bool try_decode_stl_cmd0(const BfMsfPlatform *plat, BfStlAbiKind abi, uintptr_t pkt_ptr, BfDecodedPacket *out) {
    uint64_t seq = 0;
    size_t ssz = bf_stl_string_size(abi);
    if (pkt_ptr < 0x1000u) return false;
    if (!bf_stl_read_ascii_cmd(plat, abi, pkt_ptr, out->cmd, sizeof(out->cmd), &out->cmd_len)) return false;
    if (!plat->read_safe(plat->ctx, pkt_ptr + ssz, &seq, sizeof(seq))) return false;
    BfBytesView bv = { 0u, 0u };
    if (!try_read_body_stl(plat, abi, pkt_ptr + ssz + 8u, &bv)) return false;
    out->seq = seq;
    out->body_ptr = bv.ptr;
    out->body_len = (uint32_t)bv.len;
    return true;
}

static bool try_decode_core_msf_pkt_0x40(const BfMsfPlatform *plat, BfStlAbiKind abi, uintptr_t pkt_ptr, BfDecodedPacket *out) {
    if (pkt_ptr < 0x1000u || pkt_ptr > UINTPTR_MAX - 0x70u) return false;
    uint32_t hdr[2] = { 0u, 0u };
    if (!plat->read_safe(plat->ctx, pkt_ptr, hdr, sizeof(hdr))) return false;
    if (hdr[0] != 3u) return false;
    if (!bf_stl_read_ascii_cmd(plat, abi, pkt_ptr + 0x40u, out->cmd, sizeof(out->cmd), &out->cmd_len)) return false;
    const BfStlOps *ops = bf_stl_ops_get(abi);
    BfBytesView bv = { 0u, 0u };
    if (!ops->read_string(plat, pkt_ptr + 0x58u, BF_MSF_MAX_BODY_LEN, &bv)) return false;
    if (!bf_recv_probe_pages_readable(plat, bv.ptr, bv.len)) return false;
    out->seq = (uint64_t)hdr[1];
    out->body_ptr = bv.ptr;
    out->body_len = (uint32_t)bv.len;
    return true;
}

static bool try_core_candidate(const BfMsfPlatform *plat, BfStlAbiKind abi, int32_t idx, uintptr_t pair_ptr, BfDecodedPacket *out) {
    BfCoreRecvPair pair;
    if (pair_ptr < 0x1000u || !plat->read_safe(plat->ctx, pair_ptr, &pair, sizeof(pair))) return false;
    if (idx == BF_LAYOUT_CORE_STL_SEQ0) return try_decode_stl_seq0(plat, abi, (uintptr_t)pair.packet, out);
    if (idx == BF_LAYOUT_CORE_STL_CMD0) return try_decode_stl_cmd0(plat, abi, (uintptr_t)pair.packet, out);
    if (idx == BF_LAYOUT_CORE_PKT0_STL) return try_decode_stl_seq0(plat, abi, (uintptr_t)pair.client, out);
    if (idx == BF_LAYOUT_CORE_FLAT_PAIR) return try_decode_flat(plat, (uintptr_t)pair.packet, out);
    if (idx == BF_LAYOUT_CORE_MSF_PKT_0X40) return try_decode_core_msf_pkt_0x40(plat, abi, (uintptr_t)pair.packet, out);
    return false;
}

static bool try_decode_legacy_push_sp_0x20(const BfMsfPlatform *plat, BfStlAbiKind abi, uintptr_t pkt_ptr, BfDecodedPacket *out) {
    if (pkt_ptr < 0x1000u || pkt_ptr > UINTPTR_MAX - 0x40u) return false;
    uint64_t seq = 0u;
    if (!plat->read_safe(plat->ctx, pkt_ptr + 0x18u, &seq, sizeof(seq))) return false;
    if (!bf_stl_read_ascii_cmd(plat, abi, pkt_ptr + 0x20u, out->cmd, sizeof(out->cmd), &out->cmd_len)) return false;
    uintptr_t vec_ptr = 0u;
    if (!plat->read_safe(plat->ctx, pkt_ptr + 0x38u, &vec_ptr, sizeof(vec_ptr))) return false;
    BfBytesView bv = { 0u, 0u };
    if (vec_ptr != 0u) {
        const BfStlOps *ops = bf_stl_ops_get(abi);
        if (!ops || !ops->read_vector || !ops->read_vector(plat, vec_ptr, BF_MSF_MAX_BODY_LEN, &bv)) return false;
        if (!bf_recv_probe_pages_readable(plat, bv.ptr, bv.len)) return false;
    }
    out->seq = seq;
    out->body_ptr = bv.ptr;
    out->body_len = (uint32_t)bv.len;
    return true;
}

static bool try_legacy_candidate(const BfMsfPlatform *plat, BfStlAbiKind abi, int32_t idx, uintptr_t pkt_ptr, BfDecodedPacket *out) {
    if (idx == BF_LAYOUT_LEGACY_FLAT_RANGE) return try_decode_flat(plat, pkt_ptr, out);
    if (idx == BF_LAYOUT_LEGACY_STL_SEQ0) return try_decode_stl_seq0(plat, abi, pkt_ptr, out);
    if (idx == BF_LAYOUT_LEGACY_PUSH_SP_0X20) return try_decode_legacy_push_sp_0x20(plat, abi, pkt_ptr, out);
    return false;
}

bool bf_recv_decode_packet(const BfMsfPlatform *plat, BfMsfKind kind,
                           BfStlAbiKind stl_abi, BfRecvPrefixMode prefix_mode,
                           int32_t layout_hint, uintptr_t raw_arg,
                           BfDecodedPacket *out) {
    if (!plat || !plat->read_safe || !out || raw_arg < 0x1000u) return false;
    if (kind != BF_MSF_CORE && kind != BF_MSF_LEGACY) return false;
    bf_memzero(out, sizeof(*out));
    out->layout_idx = -1;

    int32_t count = (kind == BF_MSF_CORE) ? 5 : 3;
    if (layout_hint >= 0 && layout_hint < count) {
        bool ok = (kind == BF_MSF_CORE)
            ? try_core_candidate(plat, stl_abi, layout_hint, raw_arg, out)
            : try_legacy_candidate(plat, stl_abi, layout_hint, raw_arg, out);
        if (ok) { out->layout_idx = layout_hint; apply_prefix_strip(plat, prefix_mode, out); return true; }
    }
    for (int32_t i = 0; i < count; i++) {
        if (i == layout_hint) continue;
        bool ok = (kind == BF_MSF_CORE)
            ? try_core_candidate(plat, stl_abi, i, raw_arg, out)
            : try_legacy_candidate(plat, stl_abi, i, raw_arg, out);
        if (ok) { out->layout_idx = i; apply_prefix_strip(plat, prefix_mode, out); return true; }
    }
    return false;
}

int bf_recv_on_inbound(BfAdapterRuntime *rt, uintptr_t raw_arg,
                       uint64_t now_ms, bool *out_matched_reply) {
    if (out_matched_reply) *out_matched_reply = false;
    if (!rt || !rt->plat || !rt->ring) return BF_ERR_INVALID_ARG;
    if (BF_ATOMIC_LOAD_U32(&rt->conflict_detected) != 0u) return BF_ERR_INVALID_ARG;

    BfMsfKind kind = (BfMsfKind)BF_ATOMIC_LOAD_U32(&rt->active_kind);
    if (kind == BF_MSF_UNKNOWN) return BF_ERR_NOT_READY;

    BfDecodedPacket pkt;
    int32_t cfg_hint = (kind == BF_MSF_LEGACY && rt->cfg.legacy_recv_layout_hint >= 0)
        ? rt->cfg.legacy_recv_layout_hint
        : rt->cfg.recv_layout_hint;
    BfRecvPrefixMode pfx_mode = (kind == BF_MSF_LEGACY && rt->cfg.has_legacy_recv_prefix_mode)
        ? rt->cfg.legacy_recv_prefix_mode
        : rt->cfg.recv_prefix_mode;
    int32_t hint = (rt->recv_layout_idx >= 0) ? rt->recv_layout_idx : cfg_hint;
    if (!bf_recv_decode_packet(rt->plat, kind, rt->cfg.stl_abi, pfx_mode, hint, raw_arg, &pkt)) {
        BF_ATOMIC_ADD_U64(&rt->rx_packets_bad, 1u);
        return BF_ERR_PROTOCOL;
    }
    if (rt->recv_layout_idx < 0) rt->recv_layout_idx = pkt.layout_idx;

    uint64_t req_id = 0u;
    uint16_t op = (uint16_t)BF_OP_RECV_PACKET;
    if (rt->pending && pkt.cmd_len <= 128u &&
        bf_pending_take(rt->pending, pkt.cmd, pkt.cmd_len, pkt.seq, now_ms, &req_id)) {
        op = (uint16_t)BF_OP_SEND_REPLY;
        if (out_matched_reply) *out_matched_reply = true;
    }

    const uint8_t *body = (pkt.body_len > 0u) ? (const uint8_t *)pkt.body_ptr : NULL;
    bool pushed = bf_mpsc_try_push(rt->ring, op, req_id, pkt.seq, (const uint8_t *)pkt.cmd, pkt.cmd_len, body, pkt.body_len);
    if (!pushed) return BF_ERR_QUEUE_FULL;
    BF_ATOMIC_ADD_U64(&rt->rx_packets_ok, 1u);
    if (rt->recv_wake_cb) rt->recv_wake_cb(rt->recv_wake_ctx);
    return BF_OK;
}

typedef uintptr_t (*BfRawDetour3Fn)(uintptr_t a0, uintptr_t a1, uintptr_t a2);

static uintptr_t detour_common(uintptr_t this_ptr, uintptr_t arg1, uintptr_t arg2) {
    BfAdapterRuntime *rt = bf_recv_get_active_runtime();
    if (!rt) return 0u;
    if (!bf_hook_enter(&rt->recv_slot)) {
        BfRawDetour3Fn orig = (BfRawDetour3Fn)(uintptr_t)rt->recv_slot.tramp;
        return orig ? orig(this_ptr, arg1, arg2) : 0u;
    }
    if (BF_ATOMIC_LOAD_U32(&rt->active_kind) == (uint32_t)BF_MSF_UNKNOWN) {
        if (bf_discovery_classify_this(rt, this_ptr) != BF_OK &&
            rt->plat && rt->plat->read_safe && this_ptr >= 0x1000u) {
            uintptr_t pair_client = 0u;
            if (rt->plat->read_safe(rt->plat->ctx, this_ptr, &pair_client, sizeof(pair_client)) && pair_client >= 0x1000u) {
                (void)bf_discovery_classify_this(rt, pair_client);
            }
        }
    }
    bool is_legacy_push_sp = (!rt->hook_target_is_core && rt->cfg.legacy_recv_layout_hint == BF_LAYOUT_LEGACY_PUSH_SP_0X20);
    if (is_legacy_push_sp && rt->plat && rt->plat->read_safe && arg1 >= 0x1000u) {
        /* MSFService push lambda moves arg1 (shared_ptr<MSFPushMessage>*) on entry: inspect before calling orig. */
        uintptr_t pkt_ptr = 0u;
        if (rt->plat->read_safe(rt->plat->ctx, arg1, &pkt_ptr, sizeof(pkt_ptr)) && pkt_ptr >= 0x1000u) {
            uint64_t ms = rt->plat->mono_ms ? rt->plat->mono_ms(rt->plat->ctx) : 0u;
            (void)bf_recv_on_inbound(rt, pkt_ptr, ms, NULL);
        }
    }
    bool is_pair_arg0 = (rt->hook_target_is_core && rt->cfg.recv_layout_hint == BF_LAYOUT_CORE_MSF_PKT_0X40);
    uint32_t pkt_state = 0u;
    uint64_t pkt_seq = 0u;
    bool track_tls = false;
    if (is_pair_arg0 && rt->plat && rt->plat->read_safe && this_ptr >= 0x1000u) {
        BfCoreRecvPair pair;
        uint32_t phdr[2] = { 0u, 0u };
        if (rt->plat->read_safe(rt->plat->ctx, this_ptr, &pair, sizeof(pair)) &&
            pair.packet >= 0x1000u &&
            rt->plat->read_safe(rt->plat->ctx, (uintptr_t)pair.packet, phdr, sizeof(phdr))) {
            pkt_state = phdr[0];
            pkt_seq = (uint64_t)phdr[1];
            track_tls = (pkt_state == 3u || pkt_state == 4u);
        }
    }
    uint32_t prev_depth = 0u, prev_fired = 0u;
    uint64_t prev_seq = 0u;
#ifndef _WIN32
    if (track_tls) {
        prev_depth = g_recv_tls.depth;
        prev_fired = g_recv_tls.cb_fired;
        prev_seq = g_recv_tls.seq;
        g_recv_tls.depth = prev_depth + 1u;
        g_recv_tls.cb_fired = 0u;
        g_recv_tls.seq = pkt_seq;
    }
#else
    BfRecvTlsSlot *tls_slot = track_tls ? win_tls_acquire((uint32_t)GetCurrentThreadId()) : NULL;
    if (tls_slot) {
        prev_depth = tls_slot->depth;
        prev_fired = tls_slot->cb_fired;
        prev_seq = tls_slot->seq;
        tls_slot->depth = prev_depth + 1u;
        tls_slot->cb_fired = 0u;
        tls_slot->seq = pkt_seq;
    }
#endif
    BfRawDetour3Fn orig = (BfRawDetour3Fn)(uintptr_t)rt->recv_slot.tramp;
    uintptr_t rv = orig ? orig(this_ptr, arg1, arg2) : 0u;
    bool consumed_by_v2_cb = false;
#ifndef _WIN32
    if (track_tls) {
        consumed_by_v2_cb = (g_recv_tls.cb_fired != 0u);
        g_recv_tls.depth = prev_depth;
        g_recv_tls.cb_fired = prev_fired;
        g_recv_tls.seq = prev_seq;
    }
#else
    if (tls_slot) {
        consumed_by_v2_cb = (tls_slot->cb_fired != 0u);
        tls_slot->depth = prev_depth;
        tls_slot->cb_fired = prev_fired;
        tls_slot->seq = prev_seq;
        if (prev_depth == 0u) {
            BF_ATOMIC_STORE_U32(&tls_slot->tid, 0u);
        }
    }
#endif
    if (!is_legacy_push_sp && !consumed_by_v2_cb && (!is_pair_arg0 || pkt_state == 3u)) {
        uint64_t ms = (rt->plat && rt->plat->mono_ms) ? rt->plat->mono_ms(rt->plat->ctx) : 0u;
        (void)bf_recv_on_inbound(rt, is_pair_arg0 ? this_ptr : arg1, ms, NULL);
    }
    bf_hook_leave(&rt->recv_slot);
    return rv;
}

int bf_recv_install_hook(BfAdapterRuntime *rt, uintptr_t target_fn, bool is_core) {
    (void)is_core;
    if (!rt || !rt->plat || !rt->plat->alloc_exec_rw || !rt->plat->free_exec) return BF_ERR_INVALID_ARG;
    if (target_fn < 0x1000u) return BF_ERR_NOT_READY;
    if (rt->hooks_installed) return BF_OK;

    uint8_t src_bytes[32];
    if (!rt->plat->read_safe || !rt->plat->read_safe(rt->plat->ctx, target_fn, src_bytes, sizeof(src_bytes))) {
        return BF_ERR_NOT_READY;
    }
#if defined(_M_ARM64) || defined(__aarch64__)
    size_t max_dist = 128u * 1024u * 1024u;
#else
    size_t max_dist = 0x70000000u;
#endif
    uint8_t *tramp = (uint8_t *)rt->plat->alloc_exec_rw(rt->plat->ctx, target_fn, max_dist, BF_HOOK_TRAMP_CAP);
    if (!tramp) return BF_ERR_NO_MEM;

    uint8_t patch[BF_HOOK_MAX_SAVED];
    BfRelocResult res;
    bf_memzero(&res, sizeof(res));
    uint64_t detour_pc = (uint64_t)(uintptr_t)&detour_common;
#if defined(_M_ARM64) || defined(__aarch64__)
    int rrc = bf_arm64_relocate(src_bytes, sizeof(src_bytes), (uint64_t)target_fn,
                                (uint64_t)(uintptr_t)tramp, tramp, BF_HOOK_TRAMP_CAP,
                                detour_pc, patch, sizeof(patch), true, &res);
#else
    int rrc = bf_x64_relocate(src_bytes, sizeof(src_bytes), (uint64_t)target_fn,
                              (uint64_t)(uintptr_t)tramp, tramp, BF_HOOK_TRAMP_CAP,
                              detour_pc, patch, sizeof(patch), &res);
#endif
    if (rrc != BF_OK) { rt->plat->free_exec(rt->plat->ctx, tramp, BF_HOOK_TRAMP_CAP); return rrc; }

    bf_recv_set_active_runtime(rt);
    int irc = bf_hook_install(rt->plat, &rt->recv_slot, (void *)target_fn, (void *)&detour_common,
                              patch, res.patch_len, tramp, BF_HOOK_TRAMP_CAP);
    if (irc != BF_OK) { rt->plat->free_exec(rt->plat->ctx, tramp, BF_HOOK_TRAMP_CAP); return irc; }
    rt->hooks_installed = true;
    return BF_OK;
}

int bf_recv_uninstall_hook(BfAdapterRuntime *rt, uint32_t timeout_ms, int64_t *out_rem) {
    if (!rt || !rt->plat) { if (out_rem) *out_rem = 0; return BF_OK; }
    int rc = bf_hook_uninstall(rt->plat, &rt->recv_slot, timeout_ms, out_rem);
    if (rc == BF_OK) {
        rt->hooks_installed = false;
        if (bf_recv_get_active_runtime() == rt) bf_recv_set_active_runtime(NULL);
    }
    return rc;
}
