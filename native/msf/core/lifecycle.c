#ifndef _GNU_SOURCE
#define _GNU_SOURCE
#endif
#include "bf_msf_types.h"
#include "ams1_frame.h"
#include "bf_msf_platform.h"
#include "bf_msf_adapter.h"

#define BF_IPC_MAX_PENDING 4u
#define BF_IPC_FAIL_WIN    5u
#define BF_PENDING_CAP     1024u
#define BF_PENDING_CMD_MAX 128u

typedef struct BfCryptoGate BfCryptoGate;
typedef struct BfIpcPending {
    bool     used;
    uint64_t conn_id;
    uint64_t accepted_ms;
    uint8_t  srv_nonce[32];
} BfIpcPending;
typedef struct BfIpcChannelState {
    BfMsfChannel ch;
    uint64_t     active_conn;
    BfIpcPending pending[BF_IPC_MAX_PENDING];
    uint64_t     fail_ts[BF_IPC_FAIL_WIN];
    uint32_t     fail_idx;
    uint64_t     blocked_until_ms;
} BfIpcChannelState;
typedef struct BfIpcServer {
    const BfMsfPlatform *plat;
    BfCryptoGate        *gate;
    BfIpcChannelState    ctrl;
    BfIpcChannelState    recv;
} BfIpcServer;

typedef struct BfMpscSlot {
    uint32_t state;
    uint16_t op;
    int32_t  status;
    uint64_t request_id;
    uint64_t seq;
    uint32_t cmd_len;
    uint32_t body_len;
    size_t   arena_off;
} BfMpscSlot;
typedef struct BfMpscRing {
    const BfMsfPlatform *plat;
    BfMpscSlot          *slots;
    uint8_t             *arena;
    uint32_t             cap_frames;
    size_t               cap_bytes;
    uint32_t             head;
    uint32_t             tail;
    uint32_t             arena_lock;
    size_t               arena_used;
    size_t               arena_tail;
    uint64_t             dropped_total;
    uint64_t             dropped_delta;
    uint64_t             last_overflow_ms;
} BfMpscRing;

typedef struct BfPendingEntry {
    uint8_t  used;
    uint32_t cmd_hash;
    uint16_t cmd_len;
    uint64_t seq;
    uint64_t request_id;
    uint64_t expire_ms;
    char     cmd[BF_PENDING_CMD_MAX];
} BfPendingEntry;
typedef struct BfPendingTable {
    BfPendingEntry entries[BF_PENDING_CAP];
    uint32_t       count;
} BfPendingTable;

/* Core module exports */
extern bool     bf_json_get_str(const char *json, size_t len, const char *key, char *out, size_t cap, size_t *out_len);
extern bool     bf_json_get_i64(const char *json, size_t len, const char *key, int64_t *out);
extern bool     bf_json_get_bool(const char *json, size_t len, const char *key, bool *out);
extern size_t   bf_crypto_gate_sizeof(void);
extern bool     bf_crypto_hex_decode(const char *hex, uint8_t *out, size_t out_len);
extern void     bf_crypto_hex_encode(const uint8_t *in, size_t len, char *out);
extern bool     bf_parse_gen_hex16(const char *hex, uint64_t *out_gen);
extern void     bf_crypto_gate_init(BfCryptoGate *g, const uint8_t token[32], uint32_t pid, uint64_t gen);
extern void     bf_ipc_init(BfIpcServer *s, const BfMsfPlatform *plat, BfCryptoGate *gate);
extern int      bf_ipc_on_accept(BfIpcServer *s, BfMsfChannel ch, uint64_t conn_id, uint64_t now_ms, uint8_t out_srv_nonce[32]);
extern int      bf_ipc_on_auth_req(BfIpcServer *s, BfMsfChannel ch, uint64_t conn_id,
                                   const uint8_t cli_nonce[32], const uint8_t cli_mac[32],
                                   uint64_t now_ms, uint8_t out_srv_mac[32], uint64_t *out_evict_conn);
extern void     bf_ipc_on_close(BfIpcServer *s, BfMsfChannel ch, uint64_t conn_id);
extern uint32_t bf_ipc_sweep_timeouts(BfIpcServer *s, uint64_t now_ms);
extern int      bf_mpsc_init(BfMpscRing *r, const BfMsfPlatform *plat, uint32_t cap_frames, size_t cap_bytes);
extern void     bf_mpsc_destroy(BfMpscRing *r);
extern bool     bf_mpsc_pop_ex(BfMpscRing *r, uint16_t *op, uint64_t *req_id, uint64_t *seq, int32_t *status,
                               uint8_t *cmd_out, uint32_t cmd_cap, uint32_t *cmd_len,
                               uint8_t *body_out, uint32_t body_cap, uint32_t *body_len);
extern bool     bf_mpsc_take_overflow(BfMpscRing *r, uint64_t now_ms, uint64_t *out_total, uint64_t *out_delta);
extern void     bf_pending_init(BfPendingTable *t);
extern int      bf_pending_insert(BfPendingTable *t, const char *cmd, uint32_t cmd_len,
                                  uint64_t seq, uint64_t request_id, uint64_t now_ms, uint32_t ttl_ms);
extern bool     bf_pending_take(BfPendingTable *t, const char *cmd, uint32_t cmd_len,
                                uint64_t seq, uint64_t now_ms, uint64_t *out_req_id);
extern uint32_t bf_pending_gc(BfPendingTable *t, uint64_t now_ms);
extern int      bf_msf_dispatch_send(const BfMsfPlatform *plat, const BfMsfOps *ops,
                                     const BfMsfInstance *inst, void *ctx,
                                     const BfSsoSendReq *req, uint64_t *out_seq);

/* Platform module exports */
extern const BfMsfPlatform *bf_msf_platform_get(void);
extern uint64_t             bf_platform_process_start_time(void);
extern int                  bf_ipc_listen_open(const char *endpoint, int first_instance, uint64_t *out_listener);
extern int                  bf_ipc_accept_conn(const char *endpoint, uint64_t *listener_inout, uint64_t *out_conn);
extern void                 bf_ipc_wake_accept(const char *endpoint);
extern int                  bf_ipc_poll_readable(uint64_t conn, uint32_t timeout_ms);
extern int                  bf_ipc_write_all(uint64_t conn, const uint8_t *buf, size_t len);
extern void                 bf_ipc_flush(uint64_t conn);
extern void                 bf_ipc_close_raw(uint64_t conn);
extern void                 bf_ipc_close_listener(uint64_t listener);
extern int                  bf_ipc_read_exact(uint64_t conn, uint8_t *buf, size_t len, const uint32_t *stop_flag);
extern int                  bf_plat_thread_spawn(void (*fn)(void *), void *arg, void **out_handle);
extern void                 bf_plat_thread_join(void *handle);
extern int                  bf_plat_find_wrapper_module(BfModuleRange *out);
extern int                  bf_plat_find_rtti_vtable(const BfModuleRange *mod, const char *name, intptr_t off, uintptr_t *out_vt);
extern int                  bf_plat_lookup_func_start(const BfModuleRange *mod, BfModuleTag tag, uintptr_t va, uintptr_t *out_start);

#ifndef _WIN32
#include <unistd.h>
#endif

#if defined(_M_ARM64) || defined(__aarch64__)
#define BF_BUILD_ARCH_STR "arm64"
#else
#define BF_BUILD_ARCH_STR "x64"
#endif

#define BF_MAX_CONNS 16u

typedef struct BfConnSlot {
    uint32_t     in_use;
    uint32_t     pending_close;
    uint64_t     conn_id;
    BfMsfChannel ch;
    bool         authed;
    uint64_t     raw_handle;
    void        *write_mtx;
} BfConnSlot;

/* Static storage avoids >4 KiB stack frames under Windows /nodefaultlib (__chkstk). */
static uint32_t            g_lc_running = 0u;
static uint32_t            g_stop = 0u;
static uint32_t            g_detaching = 0u;
static uint32_t            g_defer_close = 0u;
static uint32_t            g_state_dirty = 0u;
static uint64_t            g_next_conn_gen = 0u;
static uint32_t            g_pid = 0u;
static uint64_t            g_gen_u64 = 0u;
static char                g_gen_hex[24];
static char                g_ctrl_ep[256];
static char                g_recv_ep[256];
static char                g_sess_path[512];
static char                g_handoff_buf[16384];
static char                g_sess_buf[2048];
static uint8_t             g_gate_storage[128];
static BfMsfPlatform       g_lc_plat;
static BfIpcServer         g_ipc;
static BfMpscRing          g_ring;
static BfPendingTable      g_pending;
static BfAdapterRuntime    g_rt;
static BfAdapterCompatCfg  g_disc_cfg;
static BfDiscoveredSymbols g_disc_syms;
static BfConnSlot          g_conns[BF_MAX_CONNS];
static void               *g_state_mtx = NULL;
static void               *g_recv_event = NULL;
static uint64_t            g_ctrl_listener = 0u;
static uint64_t            g_recv_listener = 0u;

/* Zero-heap JSON string builders */
static size_t append_str(char *dst, size_t pos, size_t cap, const char *s) {
    if (!s) return pos;
    while (*s && pos + 1u < cap) dst[pos++] = *s++;
    dst[pos] = '\0';
    return pos;
}
static size_t append_u64(char *dst, size_t pos, size_t cap, uint64_t v) {
    char t[24]; size_t k = 0u;
    do { t[k++] = (char)('0' + (v % 10u)); v /= 10u; } while (v);
    while (k-- && pos + 1u < cap) dst[pos++] = t[k];
    dst[pos] = '\0';
    return pos;
}
static size_t append_i64(char *dst, size_t pos, size_t cap, int64_t v) {
    if (v < 0) {
        if (pos + 1u < cap) dst[pos++] = '-';
        uint64_t u = (uint64_t)(-(v + 1)) + 1u;
        return append_u64(dst, pos, cap, u);
    }
    return append_u64(dst, pos, cap, (uint64_t)v);
}
static size_t append_json_escaped(char *dst, size_t pos, size_t cap, const char *s) {
    static const char hx[] = "0123456789abcdef";
    if (!s) return pos;
    for (; *s; ++s) {
        unsigned char c = (unsigned char)*s;
        if (c == '"' || c == '\\') {
            if (pos + 2u >= cap) break;
            dst[pos++] = '\\'; dst[pos++] = (char)c;
        } else if (c == '\n' || c == '\r' || c == '\t') {
            if (pos + 2u >= cap) break;
            dst[pos++] = '\\'; dst[pos++] = (c == '\n') ? 'n' : (c == '\r' ? 'r' : 't');
        } else if (c < 0x20u) {
            if (pos + 6u >= cap) break;
            dst[pos++] = '\\'; dst[pos++] = 'u'; dst[pos++] = '0'; dst[pos++] = '0';
            dst[pos++] = hx[(c >> 4) & 0xFu]; dst[pos++] = hx[c & 0xFu];
        } else {
            if (pos + 1u >= cap) break;
            dst[pos++] = (char)c;
        }
    }
    dst[pos] = '\0';
    return pos;
}

static bool is_jws(char c) { return c == ' ' || c == '\t' || c == '\r' || c == '\n'; }
static bool skip_jstr(const char *s, size_t n, size_t *io) {
    size_t i = *io;
    if (i >= n || s[i] != '"') return false;
    ++i;
    while (i < n) {
        char c = s[i++];
        if (c == '"') { *io = i; return true; }
        if (c == '\\') { if (i >= n) return false; ++i; }
    }
    return false;
}
static bool skip_jval(const char *s, size_t n, size_t *io, int depth) {
    if (depth > 8) return false;
    size_t i = *io;
    while (i < n && is_jws(s[i])) ++i;
    if (i >= n) return false;
    if (s[i] == '"') { *io = i; return skip_jstr(s, n, io); }
    if (s[i] == '{' || s[i] == '[') {
        char end = (s[i] == '{') ? '}' : ']';
        ++i;
        while (i < n && is_jws(s[i])) ++i;
        while (i < n && s[i] != end) {
            if (end == '}') {
                if (!skip_jstr(s, n, &i)) return false;
                while (i < n && is_jws(s[i])) ++i;
                if (i >= n || s[i] != ':') return false;
                ++i;
            }
            if (!skip_jval(s, n, &i, depth + 1)) return false;
            while (i < n && is_jws(s[i])) ++i;
            if (i < n && s[i] == ',') { ++i; while (i < n && is_jws(s[i])) ++i; }
        }
        if (i >= n || s[i] != end) return false;
        *io = i + 1u;
        return true;
    }
    while (i < n && !is_jws(s[i]) && s[i] != ',' && s[i] != '}' && s[i] != ']') ++i;
    *io = i;
    return true;
}
static bool find_json_subobject(const char *s, size_t n, const char *key, const char **out_p, size_t *out_n) {
    size_t klen = bf_strlen(key), i = 0u;
    while (i < n && is_jws(s[i])) ++i;
    if (i >= n || s[i] != '{') return false;
    ++i;
    while (i < n) {
        while (i < n && is_jws(s[i])) ++i;
        if (i >= n || s[i] == '}') return false;
        size_t ks = i;
        if (!skip_jstr(s, n, &i)) return false;
        bool match = ((i - ks - 2u) == klen) && (bf_memcmp(s + ks + 1u, key, klen) == 0);
        while (i < n && is_jws(s[i])) ++i;
        if (i >= n || s[i] != ':') return false;
        ++i;
        while (i < n && is_jws(s[i])) ++i;
        size_t vs = i;
        if (!skip_jval(s, n, &i, 0)) return false;
        if (match) {
            if (vs >= n || s[vs] != '{') return false;
            *out_p = s + vs; *out_n = i - vs;
            return true;
        }
        while (i < n && is_jws(s[i])) ++i;
        if (i < n && s[i] == ',') ++i;
    }
    return false;
}

static bool str_eq(const char *a, const char *b) {
    if (!a || !b) return false;
    while (*a && *a == *b) { ++a; ++b; }
    return *a == *b;
}

static const char *err_code_str(int rc) {
    switch (rc) {
        case BF_ERR_PROTOCOL:        return "ERR_PROTOCOL";
        case BF_ERR_FRAME_TOO_LARGE: return "ERR_FRAME_TOO_LARGE";
        case BF_ERR_WRONG_CHANNEL:   return "ERR_WRONG_CHANNEL";
        case BF_ERR_AUTH_REQUIRED:   return "ERR_AUTH_REQUIRED";
        case BF_ERR_AUTH_FAILED:     return "ERR_AUTH_FAILED";
        case BF_ERR_AUTH_TIMEOUT:    return "ERR_AUTH_TIMEOUT";
        case BF_ERR_NOT_READY:       return "ERR_NOT_READY";
        case BF_ERR_RECV_NOT_READY:  return "ERR_RECV_NOT_READY";
        case BF_ERR_DETACHING:       return "ERR_DETACHING";
        case BF_ERR_SEND_FAILED:     return "ERR_SEND_FAILED";
        case BF_ERR_QUEUE_FULL:      return "ERR_QUEUE_FULL";
        case BF_ERR_RATE_LIMITED:    return "ERR_RATE_LIMITED";
        default:                     return "ERR_INTERNAL";
    }
}

static const char *kind_str(BfMsfKind k) {
    if (k == BF_MSF_CORE) return "core";
    if (k == BF_MSF_LEGACY) return "legacy";
    return "unknown";
}

/* Connection slot table with monotonic generation embedded in conn_id (ABA safe) */
static BfConnSlot *slot_by_id(uint64_t conn_id) {
    if (conn_id < BF_MAX_CONNS) return NULL;
    return &g_conns[conn_id & (BF_MAX_CONNS - 1u)];
}

static int lc_ipc_write(void *c, uint64_t conn_id, const uint8_t *data, size_t len) {
    (void)c;
    BfConnSlot *sl = slot_by_id(conn_id);
    if (!sl || !sl->write_mtx) return -1;
    g_lc_plat.mutex_lock(g_lc_plat.ctx, sl->write_mtx);
    int rc = (sl->conn_id == conn_id && sl->raw_handle != 0u && BF_ATOMIC_LOAD_U32(&sl->pending_close) == 0u)
        ? bf_ipc_write_all(sl->raw_handle, data, len) : -1;
    g_lc_plat.mutex_unlock(g_lc_plat.ctx, sl->write_mtx);
    return rc;
}

static void lc_ipc_close(void *c, uint64_t conn_id) {
    (void)c;
    BfConnSlot *sl = slot_by_id(conn_id);
    if (!sl || !sl->write_mtx) return;
    g_lc_plat.mutex_lock(g_lc_plat.ctx, sl->write_mtx);
    if (sl->conn_id == conn_id) {
        BF_ATOMIC_STORE_U32(&sl->pending_close, 1u);
        if (BF_ATOMIC_LOAD_U32(&g_defer_close) == 0u && sl->raw_handle != 0u) {
            bf_ipc_close_raw(sl->raw_handle);
            sl->raw_handle = 0u;
        }
    }
    g_lc_plat.mutex_unlock(g_lc_plat.ctx, sl->write_mtx);
}

static int send_frame(uint64_t conn_id, uint16_t op, uint32_t flags, int32_t status,
                      uint64_t req_id, uint64_t seq,
                      const uint8_t *cmd, uint32_t cmd_len,
                      const char *meta, uint32_t meta_len,
                      const uint8_t *body, uint32_t body_len,
                      bool force_flush) {
    BfConnSlot *sl = slot_by_id(conn_id);
    if (!sl || !sl->write_mtx) return -1;
    BfMsfFrameHeader hdr;
    bf_memzero(&hdr, sizeof(hdr));
    hdr.version = BF_MSF_PROTO_VERSION;
    hdr.op = op; hdr.flags = flags; hdr.status = status;
    hdr.request_id = req_id; hdr.seq = seq;
    hdr.cmd_len = cmd_len; hdr.meta_len = meta_len; hdr.body_len = body_len;
    uint8_t hbuf[BF_MSF_HEADER_BYTES];
    bf_frame_encode_header(&hdr, hbuf);

    g_lc_plat.mutex_lock(g_lc_plat.ctx, sl->write_mtx);
    int rc = -1;
    if (sl->conn_id == conn_id && sl->raw_handle != 0u) {
        rc = bf_ipc_write_all(sl->raw_handle, hbuf, sizeof(hbuf));
        if (rc == 0 && cmd_len > 0u) rc = bf_ipc_write_all(sl->raw_handle, cmd, cmd_len);
        if (rc == 0 && meta_len > 0u) rc = bf_ipc_write_all(sl->raw_handle, (const uint8_t *)meta, meta_len);
        if (rc == 0 && body_len > 0u) rc = bf_ipc_write_all(sl->raw_handle, body, body_len);
        if (rc == 0 && force_flush) bf_ipc_flush(sl->raw_handle);
    }
    g_lc_plat.mutex_unlock(g_lc_plat.ctx, sl->write_mtx);
    return rc;
}

static bool is_nonzero_digits_z(const char *s) {
    if (!s || s[0] < '1' || s[0] > '9') return false;
    size_t n = 1u;
    while (s[n] != '\0') {
        if (s[n] < '0' || s[n] > '9' || n >= 20u) return false;
        ++n;
    }
    return true;
}

static bool sync_observed_uin_locked(void) {
    uint32_t u_off = (g_rt.inst.kind == BF_MSF_CORE) ? g_rt.cfg.uin_offset
        : (g_rt.inst.kind == BF_MSF_LEGACY ? g_rt.cfg.legacy_uin_offset : 0u);
    if (u_off == 0u) return false;
    char next[32];
    if (!bf_adapter_read_uin(g_rt.plat, &g_rt.cfg, &g_rt.inst, next, sizeof(next))) {
        next[0] = '\0';
    }
    if (str_eq(g_rt.observed_uin, next)) return false;
    size_t nl = bf_strlen(next);
    bf_memcpy(g_rt.observed_uin, next, nl + 1u);
    return true;
}

static void try_install_recv_hook_locked(uintptr_t fn, bool is_core) {
    if (g_rt.hooks_installed || fn == 0u) return;
    int32_t prev_rc = g_rt.last_hook_rc;
    uint32_t prev_att = g_rt.last_hook_attempts;
    g_rt.hook_target_is_core = is_core;
    int rc = bf_recv_install_hook(&g_rt, fn, is_core);
    g_rt.last_hook_rc = (int32_t)rc;
    g_rt.last_hook_attempts += 1u;
    if (g_rt.hooks_installed || prev_att == 0u || (int32_t)rc != prev_rc) {
        BF_ATOMIC_STORE_U32(&g_state_dirty, 1u);
    }
}

static size_t format_state_meta(char *buf, size_t cap, const char *server_mac_hex) {
    (void)sync_observed_uin_locked();
    int32_t reason_code = 0;
    const char *reason_str = NULL;
    bool ready = bf_adapter_is_ready(&g_rt, &reason_code, &reason_str);
    BfMsfKind k = (BfMsfKind)BF_ATOMIC_LOAD_U32(&g_rt.active_kind);
    const char *st = (BF_ATOMIC_LOAD_U32(&g_detaching) != 0u) ? "Detaching"
        : (ready ? "Ready" : (k != BF_MSF_UNKNOWN ? "WaitingLogin" : "Discovering"));
    size_t pos = 0u;
    pos = append_str(buf, pos, cap, "{");
    if (server_mac_hex) {
        pos = append_str(buf, pos, cap, "\"server_mac_hex\":\"");
        pos = append_str(buf, pos, cap, server_mac_hex);
        pos = append_str(buf, pos, cap, "\",");
    }
    pos = append_str(buf, pos, cap, "\"state\":\"");
    pos = append_str(buf, pos, cap, st);
    pos = append_str(buf, pos, cap, "\",\"msf_kind\":\"");
    pos = append_str(buf, pos, cap, kind_str(k));
    pos = append_str(buf, pos, cap, "\",\"ready\":");
    pos = append_str(buf, pos, cap, ready ? "true" : "false");
    pos = append_str(buf, pos, cap, ",\"uin\":");
    pos = append_str(buf, pos, cap, is_nonzero_digits_z(g_rt.observed_uin) ? g_rt.observed_uin : "0");
    if (reason_str) {
        pos = append_str(buf, pos, cap, ",\"reason\":\"");
        pos = append_json_escaped(buf, pos, cap, reason_str);
        pos = append_str(buf, pos, cap, "\"");
    }
    pos = append_str(buf, pos, cap, "}");
    return pos;
}

static void on_recv_wake(void *c) {
    (void)c;
    if (g_recv_event) g_lc_plat.event_signal(g_lc_plat.ctx, g_recv_event);
}

static void on_state_change(void *c, BfMsfKind kind, bool ready, const char *reason) {
    (void)c; (void)kind; (void)ready; (void)reason;
    BF_ATOMIC_STORE_U32(&g_state_dirty, 1u);
}

static int inspect_find_vtable(const BfModuleRange *mod, const char *rtti_name, uint32_t want_api_offset, uintptr_t *out_vt) {
#ifdef _WIN32
    return bf_plat_find_rtti_vtable(mod, rtti_name, (intptr_t)want_api_offset, out_vt);
#else
    return bf_plat_find_rtti_vtable(mod, rtti_name, -(intptr_t)want_api_offset, out_vt);
#endif
}

static const BfBinaryInspectOps g_inspect_ops = {
    .find_vtable = inspect_find_vtable,
    .find_func_start = bf_plat_lookup_func_start,
};

static int conn_read_exact(BfConnSlot *sl, uint64_t raw, uint8_t *buf, size_t len) {
    size_t off = 0u;
    while (off < len) {
        if (BF_ATOMIC_LOAD_U32(&g_stop) != 0u || BF_ATOMIC_LOAD_U32(&sl->pending_close) != 0u) return -2;
        int pr = bf_ipc_poll_readable(raw, 20u);
        if (pr < 0) return -1;
        if (pr == 0) continue;
        if (bf_ipc_read_exact(raw, buf + off, len - off, &g_stop) != 0) return -1;
        off = len;
    }
    return 0;
}

static void send_error_frame(uint64_t conn_id, uint64_t req_id, int rc, const char *detail) {
    char meta[512]; size_t pos = 0u;
    pos = append_str(meta, pos, sizeof(meta), "{\"code\":\"");
    pos = append_str(meta, pos, sizeof(meta), err_code_str(rc));
    pos = append_str(meta, pos, sizeof(meta), "\"");
    if (detail) {
        pos = append_str(meta, pos, sizeof(meta), ",\"message\":\"");
        pos = append_json_escaped(meta, pos, sizeof(meta), detail);
        pos = append_str(meta, pos, sizeof(meta), "\"");
    }
    pos = append_str(meta, pos, sizeof(meta), "}");
    (void)send_frame(conn_id, BF_OP_ERROR, BF_MSF_FLAG_IS_RESPONSE, (int32_t)rc,
                     req_id, 0u, NULL, 0u, meta, (uint32_t)pos, NULL, 0u, true);
}

static void handle_auth_req(BfConnSlot *sl, const BfMsfFrameHeader *hdr, const char *meta, uint32_t meta_len) {
    char cnonce_hex[80], cmac_hex[80], ch_str[16];
    size_t cnl = 0u, cml = 0u;
    bf_memzero(cnonce_hex, sizeof(cnonce_hex));
    bf_memzero(cmac_hex, sizeof(cmac_hex));
    bf_memzero(ch_str, sizeof(ch_str));
    if (!bf_json_get_str(meta, meta_len, "client_nonce_hex", cnonce_hex, sizeof(cnonce_hex), &cnl) || cnl != 64u ||
        !bf_json_get_str(meta, meta_len, "client_mac_hex", cmac_hex, sizeof(cmac_hex), &cml) || cml != 64u ||
        !bf_json_get_str(meta, meta_len, "channel", ch_str, sizeof(ch_str), NULL)) {
        send_error_frame(sl->conn_id, hdr->request_id, BF_ERR_PROTOCOL, "invalid_auth_req");
        BF_ATOMIC_STORE_U32(&sl->pending_close, 1u);
        return;
    }
    const char *want_ch = (sl->ch == BF_CHAN_CTRL) ? "ctrl" : "recv";
    if (!str_eq(ch_str, want_ch)) {
        send_error_frame(sl->conn_id, hdr->request_id, BF_ERR_WRONG_CHANNEL, "channel_mismatch");
        BF_ATOMIC_STORE_U32(&sl->pending_close, 1u);
        return;
    }
    uint8_t cnonce[32], cmac[32], smac[32];
    if (!bf_crypto_hex_decode(cnonce_hex, cnonce, 32u) || !bf_crypto_hex_decode(cmac_hex, cmac, 32u)) {
        send_error_frame(sl->conn_id, hdr->request_id, BF_ERR_PROTOCOL, "bad_hex");
        BF_ATOMIC_STORE_U32(&sl->pending_close, 1u);
        return;
    }

    uint64_t evict_conn = 0u;
    g_lc_plat.mutex_lock(g_lc_plat.ctx, g_state_mtx);
    BF_ATOMIC_STORE_U32(&g_defer_close, 1u);
    int rc = bf_ipc_on_auth_req(&g_ipc, sl->ch, sl->conn_id, cnonce, cmac,
                                g_lc_plat.mono_ms(g_lc_plat.ctx), smac, &evict_conn);
    BF_ATOMIC_STORE_U32(&g_defer_close, 0u);
    char ok_meta[512]; size_t ok_mlen = 0u;
    char st_meta[512]; size_t st_mlen = 0u;
    if (rc == BF_OK) {
        char smac_hex[65];
        bf_crypto_hex_encode(smac, 32u, smac_hex);
        ok_mlen = format_state_meta(ok_meta, sizeof(ok_meta), smac_hex);
        st_mlen = format_state_meta(st_meta, sizeof(st_meta), NULL);
    }
    g_lc_plat.mutex_unlock(g_lc_plat.ctx, g_state_mtx);

    bf_memzero(cnonce, sizeof(cnonce));
    bf_memzero(cmac, sizeof(cmac));
    bf_memzero(smac, sizeof(smac));

    if (rc != BF_OK) {
        send_error_frame(sl->conn_id, hdr->request_id, rc, NULL);
        BF_ATOMIC_STORE_U32(&sl->pending_close, 1u);
        return;
    }
    sl->authed = true;
    (void)send_frame(sl->conn_id, BF_OP_AUTH_OK, BF_MSF_FLAG_IS_RESPONSE, 0,
                     hdr->request_id, 0u, NULL, 0u, ok_meta, (uint32_t)ok_mlen, NULL, 0u, true);
    if (evict_conn != 0u) lc_ipc_close(NULL, evict_conn);
    if (sl->ch == BF_CHAN_CTRL) {
        (void)send_frame(sl->conn_id, BF_OP_STATE_UPDATE, 0u, 0,
                         0u, 0u, NULL, 0u, st_meta, (uint32_t)st_mlen, NULL, 0u, true);
    } else {
        on_recv_wake(NULL);
    }
}

static void handle_send_sso(BfConnSlot *sl, const BfMsfFrameHeader *hdr,
                            const uint8_t *cmd, const char *meta, uint32_t meta_len, const uint8_t *body) {
    if (BF_ATOMIC_LOAD_U32(&g_detaching) != 0u) {
        send_error_frame(sl->conn_id, hdr->request_id, BF_ERR_DETACHING, "detaching");
        return;
    }
    if (!bf_frame_cmd_valid(cmd, hdr->cmd_len) || hdr->cmd_len == 0u) {
        send_error_frame(sl->conn_id, hdr->request_id, BF_ERR_PROTOCOL, "invalid_cmd");
        return;
    }
    bool expect_reply = (hdr->flags & BF_MSF_FLAG_NO_REPLY) == 0u;
    int64_t tmo = 30000;
    if (meta_len > 0u) (void)bf_json_get_i64(meta, meta_len, "timeout_ms", &tmo);
    if (tmo <= 0 || tmo > 300000) tmo = 30000;

    uint64_t nms = g_lc_plat.mono_ms(g_lc_plat.ctx);
    uint64_t out_seq = 0u;
    int rc = BF_OK;
    const char *reason_str = NULL;
    g_lc_plat.mutex_lock(g_lc_plat.ctx, g_state_mtx);
    if (expect_reply && g_ipc.recv.active_conn == 0u) rc = BF_ERR_RECV_NOT_READY;
    if (rc == BF_OK && (!g_rt.active_ops || BF_ATOMIC_LOAD_U32(&g_rt.conflict_detected) != 0u)) {
        rc = BF_ERR_NOT_READY; reason_str = g_rt.last_reason;
    }
    if (rc == BF_OK) {
        BfSsoSendReq req;
        req.request_id = hdr->request_id;
        req.cmd = (const char *)cmd; req.cmd_len = hdr->cmd_len;
        req.body = body; req.body_len = hdr->body_len;
        req.timeout_ms = (uint32_t)tmo; req.flags = hdr->flags;
        rc = bf_msf_dispatch_send(&g_lc_plat, g_rt.active_ops, &g_rt.inst, &g_rt, &req, &out_seq);
        if (rc != BF_OK) reason_str = g_rt.last_reason;
    }
    if (rc == BF_OK && expect_reply && hdr->cmd_len <= BF_PENDING_CMD_MAX && out_seq != 0u) {
        (void)bf_pending_insert(&g_pending, (const char *)cmd, hdr->cmd_len, out_seq, hdr->request_id, nms, (uint32_t)tmo);
    }
    g_lc_plat.mutex_unlock(g_lc_plat.ctx, g_state_mtx);

    if (rc != BF_OK) {
        send_error_frame(sl->conn_id, hdr->request_id, rc, reason_str);
        return;
    }
    uint32_t aflags = BF_MSF_FLAG_IS_RESPONSE | (out_seq == 0u ? BF_MSF_FLAG_SEQ_PENDING : 0u);
    (void)send_frame(sl->conn_id, BF_OP_SEND_ACK, aflags, 0,
                     hdr->request_id, out_seq, NULL, 0u, "{}", 2u, NULL, 0u, true);
    on_recv_wake(NULL);
}

static void handle_diag_dump(BfConnSlot *sl, const BfMsfFrameHeader *hdr) {
    char *buf = (char *)g_lc_plat.alloc(g_lc_plat.ctx, 2048u);
    char *sub = (char *)g_lc_plat.alloc(g_lc_plat.ctx, 1024u);
    if (!buf || !sub) {
        if (buf) g_lc_plat.free(g_lc_plat.ctx, buf);
        if (sub) g_lc_plat.free(g_lc_plat.ctx, sub);
        send_error_frame(sl->conn_id, hdr->request_id, BF_ERR_NO_MEM, NULL);
        return;
    }
    g_lc_plat.mutex_lock(g_lc_plat.ctx, g_state_mtx);
    (void)sync_observed_uin_locked();
    BfMsfKind k = (BfMsfKind)BF_ATOMIC_LOAD_U32(&g_rt.active_kind);
    int32_t rc_r = 0; const char *rs = NULL;
    bool ready = bf_adapter_is_ready(&g_rt, &rc_r, &rs);
    const char *st = ready ? "Ready" : (k != BF_MSF_UNKNOWN ? "WaitingLogin" : "Discovering");
    size_t slen = 0u;
    if (g_rt.active_ops && g_rt.active_ops->dump_diag) {
        (void)g_rt.active_ops->dump_diag(&g_rt, sub, 1024u, &slen);
    }
    size_t pos = 0u;
    pos = append_str(buf, pos, 2048u, "{\"kind\":\"");
    pos = append_str(buf, pos, 2048u, kind_str(k));
    pos = append_str(buf, pos, 2048u, "\",\"msf_kind\":\"");
    pos = append_str(buf, pos, 2048u, kind_str(k));
    pos = append_str(buf, pos, 2048u, "\",\"state\":\"");
    pos = append_str(buf, pos, 2048u, st);
    pos = append_str(buf, pos, 2048u, "\",\"ready\":");
    pos = append_str(buf, pos, 2048u, ready ? "true" : "false");
    pos = append_str(buf, pos, 2048u, ",\"conflict\":");
    pos = append_str(buf, pos, 2048u, BF_ATOMIC_LOAD_U32(&g_rt.conflict_detected) ? "true" : "false");
    pos = append_str(buf, pos, 2048u, ",\"abi_verified_for_send\":");
    pos = append_str(buf, pos, 2048u, g_rt.cfg.abi_verified_for_send ? "true" : "false");
    pos = append_str(buf, pos, 2048u, ",\"dropped_total\":");
    pos = append_u64(buf, pos, 2048u, BF_ATOMIC_LOAD_U64(&g_ring.dropped_total));
    pos = append_str(buf, pos, 2048u, ",\"dropped_delta\":");
    pos = append_u64(buf, pos, 2048u, BF_ATOMIC_LOAD_U64(&g_ring.dropped_delta));
    pos = append_str(buf, pos, 2048u, ",\"rx_ok\":");
    pos = append_u64(buf, pos, 2048u, BF_ATOMIC_LOAD_U64(&g_rt.rx_packets_ok));
    pos = append_str(buf, pos, 2048u, ",\"rx_bad\":");
    pos = append_u64(buf, pos, 2048u, BF_ATOMIC_LOAD_U64(&g_rt.rx_packets_bad));
    pos = append_str(buf, pos, 2048u, ",\"active_ctrl\":");
    pos = append_str(buf, pos, 2048u, g_ipc.ctrl.active_conn ? "true" : "false");
    pos = append_str(buf, pos, 2048u, ",\"active_recv\":");
    pos = append_str(buf, pos, 2048u, g_ipc.recv.active_conn ? "true" : "false");
    pos = append_str(buf, pos, 2048u, ",\"hooks\":");
    pos = append_str(buf, pos, 2048u, g_rt.hooks_installed ? "true" : "false");
    pos = append_str(buf, pos, 2048u, ",\"last_hook_rc\":");
    pos = append_i64(buf, pos, 2048u, (int64_t)g_rt.last_hook_rc);
    pos = append_str(buf, pos, 2048u, ",\"last_hook_attempts\":");
    pos = append_u64(buf, pos, 2048u, (uint64_t)g_rt.last_hook_attempts);
    pos = append_str(buf, pos, 2048u, ",\"hook_target\":\"");
    pos = append_str(buf, pos, 2048u, g_rt.last_hook_attempts == 0u ? "none" : (g_rt.hook_target_is_core ? "core" : "legacy"));
    pos = append_str(buf, pos, 2048u, "\",\"has_core\":");
    pos = append_str(buf, pos, 2048u, g_rt.syms.has_core ? "true" : "false");
    pos = append_str(buf, pos, 2048u, ",\"has_legacy\":");
    pos = append_str(buf, pos, 2048u, g_rt.syms.has_legacy ? "true" : "false");
    pos = append_str(buf, pos, 2048u, ",\"core_recv_ready\":");
    pos = append_str(buf, pos, 2048u, g_rt.syms.core_recv_fn != 0u ? "true" : "false");
    pos = append_str(buf, pos, 2048u, ",\"legacy_recv_ready\":");
    pos = append_str(buf, pos, 2048u, g_rt.syms.legacy_recv_fn != 0u ? "true" : "false");
    pos = append_str(buf, pos, 2048u, ",\"core_send_ready\":");
    pos = append_str(buf, pos, 2048u, g_rt.syms.core_send_fn != 0u ? "true" : "false");
    pos = append_str(buf, pos, 2048u, ",\"legacy_send_ready\":");
    pos = append_str(buf, pos, 2048u, g_rt.syms.legacy_send_fn != 0u ? "true" : "false");
    pos = append_str(buf, pos, 2048u, ",\"legacy_send_slot\":");
    pos = append_i64(buf, pos, 2048u, (int64_t)g_rt.syms.legacy_send_vt_slot);
    pos = append_str(buf, pos, 2048u, ",\"legacy_api_offset\":");
    pos = append_u64(buf, pos, 2048u, (uint64_t)g_rt.syms.legacy_api_offset);
    pos = append_str(buf, pos, 2048u, ",\"uin_offset\":");
    pos = append_u64(buf, pos, 2048u, (uint64_t)((k == BF_MSF_LEGACY) ? g_rt.cfg.legacy_uin_offset : g_rt.cfg.uin_offset));
    pos = append_str(buf, pos, 2048u, ",\"uin_observed\":");
    pos = append_str(buf, pos, 2048u, is_nonzero_digits_z(g_rt.observed_uin) ? "true" : "false");
    pos = append_str(buf, pos, 2048u, ",\"recv_layout_idx\":");
    pos = append_i64(buf, pos, 2048u, (int64_t)g_rt.recv_layout_idx);
    int32_t eff_hint = (k == BF_MSF_LEGACY && g_rt.cfg.legacy_recv_layout_hint >= 0)
        ? g_rt.cfg.legacy_recv_layout_hint
        : g_rt.cfg.recv_layout_hint;
    pos = append_str(buf, pos, 2048u, ",\"recv_layout_hint\":");
    pos = append_i64(buf, pos, 2048u, (int64_t)eff_hint);
    if (rs) {
        pos = append_str(buf, pos, 2048u, ",\"reason\":\"");
        pos = append_json_escaped(buf, pos, 2048u, rs);
        pos = append_str(buf, pos, 2048u, "\"");
    }
    if (slen >= 2u && sub[0] == '{' && sub[slen - 1u] == '}' && pos + slen + 16u < 2048u) {
        pos = append_str(buf, pos, 2048u, ",\"adapter\":");
        bf_memcpy(buf + pos, sub, slen); pos += slen; buf[pos] = '\0';
    }
    pos = append_str(buf, pos, 2048u, "}");
    g_lc_plat.mutex_unlock(g_lc_plat.ctx, g_state_mtx);
    (void)send_frame(sl->conn_id, BF_OP_DIAG_DUMP, BF_MSF_FLAG_IS_RESPONSE, 0,
                     hdr->request_id, 0u, NULL, 0u, buf, (uint32_t)pos, NULL, 0u, true);
    g_lc_plat.free(g_lc_plat.ctx, buf);
    g_lc_plat.free(g_lc_plat.ctx, sub);
}

static void handle_detach(BfConnSlot *sl, const BfMsfFrameHeader *hdr, const char *meta, uint32_t meta_len) {
    int64_t drain_ms = 5000;
    if (meta_len > 0u) (void)bf_json_get_i64(meta, meta_len, "drain_timeout_ms", &drain_ms);
    if (drain_ms <= 0 || drain_ms > 60000) drain_ms = 5000;
    BF_ATOMIC_STORE_U32(&g_detaching, 1u);
    BF_ATOMIC_STORE_U32(&g_rt.shutdown_flag, 1u);

    int64_t rem = 0;
    int urc = BF_OK;
    g_lc_plat.mutex_lock(g_lc_plat.ctx, g_state_mtx);
    bool had_hook = g_rt.hooks_installed;
    if (had_hook) {
        urc = bf_recv_uninstall_hook(&g_rt, (uint32_t)drain_ms, &rem);
    }
    g_lc_plat.mutex_unlock(g_lc_plat.ctx, g_state_mtx);
    int64_t waited = 0;
    while (BF_ATOMIC_LOAD_U32(&g_rt.v2_inflight_cbs) > 0u && waited < drain_ms) {
        g_lc_plat.sleep_ms(g_lc_plat.ctx, 10u);
        waited += 10;
    }
    uint32_t inflight = BF_ATOMIC_LOAD_U32(&g_rt.v2_inflight_cbs);
    if (urc != BF_OK || rem > 0 || inflight > 0u) {
        char bm[128]; size_t pos = 0u;
        int64_t total_refs = (rem > 0 ? rem : (urc != BF_OK ? 1 : 0)) + (int64_t)inflight;
        pos = append_str(bm, pos, sizeof(bm), "{\"active_refs\":");
        pos = append_i64(bm, pos, sizeof(bm), total_refs);
        pos = append_str(bm, pos, sizeof(bm), ",\"retry_after_ms\":1000}");
        (void)send_frame(sl->conn_id, BF_OP_DETACH_BUSY, BF_MSF_FLAG_IS_RESPONSE, 0,
                         hdr->request_id, 0u, NULL, 0u, bm, (uint32_t)pos, NULL, 0u, true);
        return;
    }
    (void)g_lc_plat.remove_session(g_lc_plat.ctx, g_sess_path);
    (void)send_frame(sl->conn_id, BF_OP_DETACH_OK, BF_MSF_FLAG_IS_RESPONSE, 0,
                     hdr->request_id, 0u, NULL, 0u, "{}", 2u, NULL, 0u, true);
    g_lc_plat.sleep_ms(g_lc_plat.ctx, 20u);
    BF_ATOMIC_STORE_U32(&g_stop, 1u);
    bf_ipc_wake_accept(g_ctrl_ep);
    bf_ipc_wake_accept(g_recv_ep);
    on_recv_wake(NULL);
}

static void conn_reader_thread(void *arg) {
    BfConnSlot *sl = (BfConnSlot *)arg;
    const uint64_t my_cid = sl->conn_id;
    const uint64_t raw = sl->raw_handle;
    const BfMsfChannel my_ch = sl->ch;
    uint8_t *pay = NULL; size_t pay_cap = 0u;
    while (BF_ATOMIC_LOAD_U32(&g_stop) == 0u && BF_ATOMIC_LOAD_U32(&sl->pending_close) == 0u) {
        uint8_t hbuf[BF_MSF_HEADER_BYTES];
        if (conn_read_exact(sl, raw, hbuf, sizeof(hbuf)) != 0) break;
        BfMsfFrameHeader hdr; uint64_t total = 0u;
        bf_memzero(&hdr, sizeof(hdr));
        int drc = bf_frame_decode_header(hbuf, BF_ROLE_SERVER, my_ch, sl->authed, &hdr, &total);
        if (drc != BF_OK) {
            send_error_frame(my_cid, 0u, drc, NULL);
            break;
        }
        if (total > pay_cap) {
            uint8_t *nb = (uint8_t *)g_lc_plat.alloc(g_lc_plat.ctx, (size_t)total + 1u);
            if (!nb) break;
            if (pay) { bf_memzero(pay, pay_cap); g_lc_plat.free(g_lc_plat.ctx, pay); }
            pay = nb; pay_cap = (size_t)total;
        }
        if (total > 0u && conn_read_exact(sl, raw, pay, (size_t)total) != 0) break;
        if (pay) pay[total] = 0u;
        const uint8_t *cmd = (pay && hdr.cmd_len > 0u) ? pay : NULL;
        const char *meta = (pay && hdr.meta_len > 0u) ? (const char *)(pay + hdr.cmd_len) : "";
        const uint8_t *body = (pay && hdr.body_len > 0u) ? (pay + hdr.cmd_len + hdr.meta_len) : NULL;

        if (!sl->authed) {
            handle_auth_req(sl, &hdr, meta, hdr.meta_len);
            if (BF_ATOMIC_LOAD_U32(&sl->pending_close) != 0u) break;
            continue;
        }
        if (hdr.op == BF_OP_PING) {
            (void)send_frame(my_cid, BF_OP_PONG, BF_MSF_FLAG_IS_RESPONSE, 0,
                             hdr.request_id, 0u, NULL, 0u, meta, hdr.meta_len, NULL, 0u, true);
        } else if (my_ch == BF_CHAN_CTRL && hdr.op == BF_OP_SEND_SSO) {
            handle_send_sso(sl, &hdr, cmd, meta, hdr.meta_len, body);
        } else if (my_ch == BF_CHAN_CTRL && hdr.op == BF_OP_DIAG_DUMP) {
            handle_diag_dump(sl, &hdr);
        } else if (my_ch == BF_CHAN_CTRL && hdr.op == BF_OP_DETACH) {
            handle_detach(sl, &hdr, meta, hdr.meta_len);
            if (BF_ATOMIC_LOAD_U32(&g_stop) != 0u) break;
        } else {
            send_error_frame(my_cid, hdr.request_id, BF_ERR_PROTOCOL, "unexpected_op");
        }
    }
    if (pay) { bf_memzero(pay, pay_cap); g_lc_plat.free(g_lc_plat.ctx, pay); }

    g_lc_plat.mutex_lock(g_lc_plat.ctx, g_state_mtx);
    bf_ipc_on_close(&g_ipc, my_ch, my_cid);
    g_lc_plat.mutex_unlock(g_lc_plat.ctx, g_state_mtx);

    g_lc_plat.mutex_lock(g_lc_plat.ctx, sl->write_mtx);
    if (sl->conn_id == my_cid) {
        if (sl->raw_handle != 0u) { bf_ipc_close_raw(sl->raw_handle); sl->raw_handle = 0u; }
        sl->conn_id = 0u;
    }
    g_lc_plat.mutex_unlock(g_lc_plat.ctx, sl->write_mtx);
    sl->authed = false;
    BF_ATOMIC_STORE_U32(&sl->pending_close, 0u);
    BF_ATOMIC_STORE_U32(&sl->in_use, 0u);
}

typedef struct { BfMsfChannel ch; const char *ep; uint64_t *listener; } AcceptArg;
static void accept_thread(void *arg) {
    AcceptArg *a = (AcceptArg *)arg;
    const char *ch_name = (a->ch == BF_CHAN_CTRL) ? "ctrl" : "recv";
    while (BF_ATOMIC_LOAD_U32(&g_stop) == 0u) {
        uint64_t raw = 0u;
        int ar = bf_ipc_accept_conn(a->ep, a->listener, &raw);
        if (ar == 0) continue;
        if (ar < 0 || BF_ATOMIC_LOAD_U32(&g_stop) != 0u) {
            if (raw) bf_ipc_close_raw(raw);
            if (BF_ATOMIC_LOAD_U32(&g_stop) != 0u) break;
            g_lc_plat.sleep_ms(g_lc_plat.ctx, 20u);
            continue;
        }
        BfConnSlot *chosen = NULL; uint64_t cid = 0u;
        for (uint32_t i = 0u; i < BF_MAX_CONNS; ++i) {
            uint32_t z = 0u;
            if (BF_ATOMIC_CAS_U32(&g_conns[i].in_use, &z, 1u)) {
                chosen = &g_conns[i];
                cid = ((BF_ATOMIC_ADD_U64(&g_next_conn_gen, 1u) + 1u) << 4) | (uint64_t)i;
                break;
            }
        }
        if (!chosen) { bf_ipc_close_raw(raw); continue; }
        g_lc_plat.mutex_lock(g_lc_plat.ctx, chosen->write_mtx);
        chosen->conn_id = cid;
        chosen->raw_handle = raw;
        chosen->ch = a->ch;
        chosen->authed = false;
        BF_ATOMIC_STORE_U32(&chosen->pending_close, 0u);
        g_lc_plat.mutex_unlock(g_lc_plat.ctx, chosen->write_mtx);

        uint8_t srv_nonce[32];
        g_lc_plat.mutex_lock(g_lc_plat.ctx, g_state_mtx);
        int orc = bf_ipc_on_accept(&g_ipc, a->ch, cid, g_lc_plat.mono_ms(g_lc_plat.ctx), srv_nonce);
        g_lc_plat.mutex_unlock(g_lc_plat.ctx, g_state_mtx);
        if (orc != BF_OK) {
            g_lc_plat.mutex_lock(g_lc_plat.ctx, chosen->write_mtx);
            if (chosen->raw_handle != 0u) { bf_ipc_close_raw(chosen->raw_handle); chosen->raw_handle = 0u; }
            chosen->conn_id = 0u;
            g_lc_plat.mutex_unlock(g_lc_plat.ctx, chosen->write_mtx);
            BF_ATOMIC_STORE_U32(&chosen->in_use, 0u);
            continue;
        }
        char nhex[65]; bf_crypto_hex_encode(srv_nonce, 32u, nhex);
        bf_memzero(srv_nonce, sizeof(srv_nonce));
        char hm[256]; size_t hp = 0u;
        hp = append_str(hm, hp, sizeof(hm), "{\"protocol_version\":1,\"pid\":");
        hp = append_u64(hm, hp, sizeof(hm), g_pid);
        hp = append_str(hm, hp, sizeof(hm), ",\"gen\":\"");
        hp = append_str(hm, hp, sizeof(hm), g_gen_hex);
        hp = append_str(hm, hp, sizeof(hm), "\",\"channel\":\"");
        hp = append_str(hm, hp, sizeof(hm), ch_name);
        hp = append_str(hm, hp, sizeof(hm), "\",\"server_nonce_hex\":\"");
        hp = append_str(hm, hp, sizeof(hm), nhex);
        hp = append_str(hm, hp, sizeof(hm), "\"}");
        (void)send_frame(cid, BF_OP_HELLO, 0u, 0, 0u, 0u, NULL, 0u, hm, (uint32_t)hp, NULL, 0u, true);
        if (bf_plat_thread_spawn(conn_reader_thread, chosen, NULL) != 0) {
            g_lc_plat.mutex_lock(g_lc_plat.ctx, g_state_mtx);
            bf_ipc_on_close(&g_ipc, a->ch, cid);
            g_lc_plat.mutex_unlock(g_lc_plat.ctx, g_state_mtx);
            g_lc_plat.mutex_lock(g_lc_plat.ctx, chosen->write_mtx);
            if (chosen->raw_handle != 0u) { bf_ipc_close_raw(chosen->raw_handle); chosen->raw_handle = 0u; }
            chosen->conn_id = 0u;
            g_lc_plat.mutex_unlock(g_lc_plat.ctx, chosen->write_mtx);
            BF_ATOMIC_STORE_U32(&chosen->in_use, 0u);
        }
    }
}

static void recv_pump_thread(void *arg) {
    (void)arg;
    uint8_t *cmd_buf = (uint8_t *)g_lc_plat.alloc(g_lc_plat.ctx, BF_MSF_MAX_CMD_LEN + 1u);
    size_t body_cap = 65536u;
    uint8_t *body_buf = (uint8_t *)g_lc_plat.alloc(g_lc_plat.ctx, body_cap);
    if (!cmd_buf || !body_buf) {
        if (cmd_buf) g_lc_plat.free(g_lc_plat.ctx, cmd_buf);
        if (body_buf) g_lc_plat.free(g_lc_plat.ctx, body_buf);
        return;
    }
    while (BF_ATOMIC_LOAD_U32(&g_stop) == 0u) {
        g_lc_plat.event_wait(g_lc_plat.ctx, g_recv_event, 50u);
        if (BF_ATOMIC_LOAD_U32(&g_stop) != 0u) break;
        uint64_t now_ms = g_lc_plat.mono_ms(g_lc_plat.ctx);
        g_lc_plat.mutex_lock(g_lc_plat.ctx, g_state_mtx);
        uint64_t ov_rcid = g_ipc.recv.active_conn;
        g_lc_plat.mutex_unlock(g_lc_plat.ctx, g_state_mtx);
        uint64_t tot = 0u, delta = 0u;
        if (ov_rcid != 0u && bf_mpsc_take_overflow(&g_ring, now_ms, &tot, &delta)) {
            char om[128]; size_t op_pos = 0u;
            op_pos = append_str(om, op_pos, sizeof(om), "{\"dropped_total\":");
            op_pos = append_u64(om, op_pos, sizeof(om), tot);
            op_pos = append_str(om, op_pos, sizeof(om), ",\"dropped_delta\":");
            op_pos = append_u64(om, op_pos, sizeof(om), delta);
            op_pos = append_str(om, op_pos, sizeof(om), "}");
            (void)send_frame(ov_rcid, BF_OP_QUEUE_OVERFLOW, 0u, 0, 0u, 0u, NULL, 0u, om, (uint32_t)op_pos, NULL, 0u, true);
        }
        for (;;) {
            if (BF_ATOMIC_LOAD_U32(&g_stop) != 0u) break;
            if (g_ring.slots) {
                uint32_t hidx = BF_ATOMIC_LOAD_U32(&g_ring.head) & (g_ring.cap_frames - 1u);
                if (BF_ATOMIC_LOAD_U32(&g_ring.slots[hidx].state) == 2u) {
                    uint32_t need = g_ring.slots[hidx].body_len;
                    if (need > body_cap && need <= BF_MSF_MAX_BODY_LEN) {
                        uint8_t *nb = (uint8_t *)g_lc_plat.alloc(g_lc_plat.ctx, need);
                        if (!nb) break;
                        g_lc_plat.free(g_lc_plat.ctx, body_buf);
                        body_buf = nb; body_cap = need;
                    }
                }
            }
            uint16_t op = 0u; uint64_t req_id = 0u, seq = 0u; int32_t sso_status = 0;
            uint32_t clen = 0u, blen = 0u;
            if (!bf_mpsc_pop_ex(&g_ring, &op, &req_id, &seq, &sso_status, cmd_buf, BF_MSF_MAX_CMD_LEN, &clen, body_buf, (uint32_t)body_cap, &blen)) break;
            now_ms = g_lc_plat.mono_ms(g_lc_plat.ctx);

            g_lc_plat.mutex_lock(g_lc_plat.ctx, g_state_mtx);
            uint64_t rcid = g_ipc.recv.active_conn;
            if (rcid != 0u && op == BF_OP_RECV_PACKET && req_id == 0u && seq != 0u && clen <= BF_PENDING_CMD_MAX) {
                if (bf_pending_take(&g_pending, (const char *)cmd_buf, clen, seq, now_ms, &req_id)) {
                    op = BF_OP_SEND_REPLY;
                }
            }
            g_lc_plat.mutex_unlock(g_lc_plat.ctx, g_state_mtx);

            if (rcid == 0u) {
                BF_ATOMIC_ADD_U64(&g_ring.dropped_total, 1u);
                BF_ATOMIC_ADD_U64(&g_ring.dropped_delta, 1u);
                continue;
            }
            if (op == BF_OP_SEND_REPLY && sso_status != 0) {
                char emsg[512];
                size_t elen = (blen < sizeof(emsg) - 1u) ? (size_t)blen : (sizeof(emsg) - 1u);
                if (elen > 0u) bf_memcpy(emsg, body_buf, elen);
                emsg[elen] = '\0';
                char emeta[768]; size_t ep = 0u;
                ep = append_str(emeta, ep, sizeof(emeta), "{\"code\":\"ERR_SSO_FAILED\",\"sso_result\":");
                ep = append_i64(emeta, ep, sizeof(emeta), (int64_t)sso_status);
                ep = append_str(emeta, ep, sizeof(emeta), ",\"message\":\"");
                ep = append_json_escaped(emeta, ep, sizeof(emeta), emsg);
                ep = append_str(emeta, ep, sizeof(emeta), "\"}");
                (void)send_frame(rcid, op, BF_MSF_FLAG_IS_RESPONSE, BF_ERR_SEND_FAILED,
                                 req_id, seq, cmd_buf, clen, emeta, (uint32_t)ep, NULL, 0u, true);
                continue;
            }
            (void)send_frame(rcid, op, 0u, 0, req_id, seq, cmd_buf, clen, "{}", 2u, body_buf, blen, true);
        }
    }
    g_lc_plat.free(g_lc_plat.ctx, cmd_buf);
    g_lc_plat.free(g_lc_plat.ctx, body_buf);
}

static void maint_thread(void *arg) {
    (void)arg;
    uint64_t last_gc = g_lc_plat.mono_ms(g_lc_plat.ctx);
    uint64_t next_disc = last_gc;
    uint64_t next_ready_chk = last_gc;
    uint32_t backoff = 50u;
    uintptr_t probed_base = 0u;
    size_t probed_size = 0u;
    bool probed_ok = false;
    bool last_ready = false;
    while (BF_ATOMIC_LOAD_U32(&g_stop) == 0u) {
        g_lc_plat.sleep_ms(g_lc_plat.ctx, 50u);
        if (BF_ATOMIC_LOAD_U32(&g_stop) != 0u) break;
        uint64_t now_ms = g_lc_plat.mono_ms(g_lc_plat.ctx);
        uint64_t push_cid = 0u; char push_meta[512]; size_t push_mlen = 0u;
        g_lc_plat.mutex_lock(g_lc_plat.ctx, g_state_mtx);
        (void)bf_ipc_sweep_timeouts(&g_ipc, now_ms);
        if (now_ms >= last_gc + 1000u) { (void)bf_pending_gc(&g_pending, now_ms); last_gc = now_ms; }
        bool need_disc = (g_rt.active_ops == NULL &&
                          BF_ATOMIC_LOAD_U32(&g_rt.conflict_detected) == 0u &&
                          now_ms >= next_disc);
        if (g_rt.active_ops != NULL && now_ms >= next_ready_chk) {
            bool uin_changed = sync_observed_uin_locked();
            bool cur_ready = bf_adapter_is_ready(&g_rt, NULL, NULL);
            if (cur_ready != last_ready || uin_changed) {
                last_ready = cur_ready;
                BF_ATOMIC_STORE_U32(&g_state_dirty, 1u);
            }
            next_ready_chk = now_ms + 250u;
        }
        uint32_t dirty_one = 1u;
        if (BF_ATOMIC_CAS_U32(&g_state_dirty, &dirty_one, 0u)) {
            push_cid = g_ipc.ctrl.active_conn;
            if (push_cid != 0u) push_mlen = format_state_meta(push_meta, sizeof(push_meta), NULL);
        }
        g_lc_plat.mutex_unlock(g_lc_plat.ctx, g_state_mtx);

        if (push_cid != 0u) {
            (void)send_frame(push_cid, BF_OP_STATE_UPDATE, 0u, 0, 0u, 0u, NULL, 0u, push_meta, (uint32_t)push_mlen, NULL, 0u, true);
        }

        if (need_disc) {
            BfModuleRange wrapper;
            bool hooks_on = false;
            if (bf_plat_find_wrapper_module(&wrapper) == 0) {
                bool need_probe = (!probed_ok || wrapper.base != probed_base || wrapper.image_size != probed_size);
                bool can_run = false;
                g_lc_plat.mutex_lock(g_lc_plat.ctx, g_state_mtx);
                if (BF_ATOMIC_LOAD_U32(&g_stop) == 0u && BF_ATOMIC_LOAD_U32(&g_detaching) == 0u &&
                    g_rt.active_ops == NULL && BF_ATOMIC_LOAD_U32(&g_rt.conflict_detected) == 0u) {
                    if (need_probe) g_disc_cfg = g_rt.cfg;
                    can_run = true;
                }
                hooks_on = g_rt.hooks_installed;
                g_lc_plat.mutex_unlock(g_lc_plat.ctx, g_state_mtx);

                if (can_run && need_probe) {
                    probed_ok = (bf_discovery_probe_all(&g_lc_plat, &g_inspect_ops, &wrapper, &g_disc_cfg, &g_disc_syms) == BF_OK);
                    if (probed_ok) {
                        probed_base = wrapper.base; probed_size = wrapper.image_size;
                        g_lc_plat.mutex_lock(g_lc_plat.ctx, g_state_mtx);
                        if (BF_ATOMIC_LOAD_U32(&g_stop) == 0u && BF_ATOMIC_LOAD_U32(&g_detaching) == 0u) {
                            g_rt.syms = g_disc_syms;
                        }
                        g_lc_plat.mutex_unlock(g_lc_plat.ctx, g_state_mtx);
                    }
                }
                BfMsfKind dk = BF_MSF_UNKNOWN; uintptr_t pthis = 0u;
                bool found_single = false;
                if (can_run && probed_ok && BF_ATOMIC_LOAD_U32(&g_rt.active_kind) == (uint32_t)BF_MSF_UNKNOWN &&
                    BF_ATOMIC_LOAD_U32(&g_stop) == 0u && BF_ATOMIC_LOAD_U32(&g_detaching) == 0u) {
                    found_single = (bf_discovery_scan_singleton(&g_lc_plat, &wrapper, &g_disc_syms, &dk, &pthis) == BF_OK && pthis != 0u);
                }
                if (can_run && probed_ok) {
                    g_lc_plat.mutex_lock(g_lc_plat.ctx, g_state_mtx);
                    if (BF_ATOMIC_LOAD_U32(&g_stop) == 0u && BF_ATOMIC_LOAD_U32(&g_detaching) == 0u &&
                        g_rt.active_ops == NULL && BF_ATOMIC_LOAD_U32(&g_rt.conflict_detected) == 0u) {
                        if (found_single && bf_discovery_classify_this(&g_rt, pthis) == BF_OK) {
                            bool want_core = (dk == BF_MSF_CORE);
                            uintptr_t rfn = want_core ? g_rt.syms.core_recv_fn : g_rt.syms.legacy_recv_fn;
                            if (g_rt.hooks_installed && g_rt.hook_target_is_core != want_core && rfn != 0u) {
                                (void)bf_recv_uninstall_hook(&g_rt, 1000u, NULL);
                            }
                            if (rfn != 0u && !g_rt.hooks_installed) {
                                try_install_recv_hook_locked(rfn, want_core);
                            }
                            last_ready = bf_adapter_is_ready(&g_rt, NULL, NULL);
                            on_state_change(NULL, dk, last_ready, "discovered");
                        } else if (!g_rt.hooks_installed) {
                            if (g_rt.syms.has_core && g_rt.syms.core_recv_fn != 0u) {
                                try_install_recv_hook_locked(g_rt.syms.core_recv_fn, true);
                            } else if (g_rt.syms.has_legacy && g_rt.syms.legacy_recv_fn != 0u) {
                                try_install_recv_hook_locked(g_rt.syms.legacy_recv_fn, false);
                            }
                        }
                        hooks_on = g_rt.hooks_installed;
                    }
                    g_lc_plat.mutex_unlock(g_lc_plat.ctx, g_state_mtx);
                }
            }
            next_disc = g_lc_plat.mono_ms(g_lc_plat.ctx) + backoff;
            uint32_t max_backoff = hooks_on ? 15000u : 500u;
            if (backoff < max_backoff) { backoff *= 2u; if (backoff > max_backoff) backoff = max_backoff; }
        }
    }
}

static void parse_compat_cfg(const char *json, size_t len, BfAdapterCompatCfg *cfg) {
    bf_adapter_cfg_init_default(cfg);
    const char *cp = NULL; size_t cn = 0u;
    if (!find_json_subobject(json, len, "compat", &cp, &cn)) return;
    int64_t iv = 0; bool bv = false;
    if (bf_json_get_i64(cp, cn, "api_offset_hint", &iv) && iv >= 0 && iv <= 4096) cfg->api_offset_hint = (uint32_t)iv;
    if (bf_json_get_i64(cp, cn, "legacy_api_offset_hint", &iv) && iv >= 0 && iv <= 4096) cfg->legacy_api_offset_hint = (uint32_t)iv;
    if (bf_json_get_i64(cp, cn, "sign_cb_offset", &iv) && iv >= 0 && iv <= 4096) cfg->sign_cb_offset = (uint32_t)iv;
    if (bf_json_get_bool(cp, cn, "sign_cb_is_std_function", &bv)) cfg->sign_cb_is_std_function = bv;
    if (bf_json_get_i64(cp, cn, "messenger_offset", &iv) && iv >= 0 && iv <= 4096) cfg->messenger_offset = (uint32_t)iv;
    if (bf_json_get_i64(cp, cn, "uin_offset", &iv) && iv >= 0 && iv <= 4096) cfg->uin_offset = (uint32_t)iv;
    if (bf_json_get_i64(cp, cn, "legacy_uin_offset", &iv) && iv >= 0 && iv <= 4096) cfg->legacy_uin_offset = (uint32_t)iv;
    if (bf_json_get_i64(cp, cn, "stl_abi", &iv) && iv >= 0 && iv <= 3) cfg->stl_abi = (BfStlAbiKind)iv;
    if (bf_json_get_i64(cp, cn, "send_abi", &iv) && iv >= 0 && iv <= 4) cfg->send_abi = (BfSendAbiKind)iv;
    if (bf_json_get_i64(cp, cn, "legacy_send_abi", &iv) && iv >= 0 && iv <= 4) cfg->legacy_send_abi = (BfSendAbiKind)iv;
    if (bf_json_get_bool(cp, cn, "abi_verified_for_send", &bv)) cfg->abi_verified_for_send = bv;
    if (bf_json_get_i64(cp, cn, "recv_prefix_mode", &iv) && iv >= 0 && iv <= 5) cfg->recv_prefix_mode = (BfRecvPrefixMode)iv;
    if (bf_json_get_i64(cp, cn, "legacy_recv_prefix_mode", &iv) && iv >= 0 && iv <= 5) {
        cfg->legacy_recv_prefix_mode = (BfRecvPrefixMode)iv;
        cfg->has_legacy_recv_prefix_mode = true;
    }
    if (bf_json_get_i64(cp, cn, "recv_layout_hint", &iv) && iv >= -1 && iv <= 16) cfg->recv_layout_hint = (int32_t)iv;
    if (bf_json_get_i64(cp, cn, "legacy_recv_layout_hint", &iv) && iv >= -1 && iv <= 16) cfg->legacy_recv_layout_hint = (int32_t)iv;
    const char *ap = NULL; size_t an = 0u;
    if (find_json_subobject(cp, cn, "anchors", &ap, &an)) {
        (void)bf_json_get_str(ap, an, "core_send_log", cfg->core_send_log, sizeof(cfg->core_send_log), NULL);
        (void)bf_json_get_str(ap, an, "core_send_log_alt", cfg->core_send_log_alt, sizeof(cfg->core_send_log_alt), NULL);
        (void)bf_json_get_str(ap, an, "core_recv_log", cfg->core_recv_log, sizeof(cfg->core_recv_log), NULL);
        (void)bf_json_get_str(ap, an, "legacy_send_log", cfg->legacy_send_log, sizeof(cfg->legacy_send_log), NULL);
        (void)bf_json_get_str(ap, an, "legacy_send_log_alt", cfg->legacy_send_log_alt, sizeof(cfg->legacy_send_log_alt), NULL);
        (void)bf_json_get_str(ap, an, "legacy_recv_log", cfg->legacy_recv_log, sizeof(cfg->legacy_recv_log), NULL);
        (void)bf_json_get_str(ap, an, "rtti_legacy", cfg->rtti_legacy, sizeof(cfg->rtti_legacy), NULL);
        (void)bf_json_get_str(ap, an, "rtti_core", cfg->rtti_core, sizeof(cfg->rtti_core), NULL);
    }
}

static int run_lifecycle_impl(const BfMsfEntryCtx *ctx) {
    const BfMsfPlatform *base_plat = bf_msf_platform_get();
    if (!ctx || !base_plat) return -1;
    uint32_t zero = 0u;
    if (!BF_ATOMIC_CAS_U32(&g_lc_running, &zero, 1u)) return BF_ERR_BUSY;

    g_lc_plat = *base_plat;
    g_lc_plat.ipc_write = lc_ipc_write;
    g_lc_plat.ipc_close = lc_ipc_close;
    BF_ATOMIC_STORE_U32(&g_stop, 0u);
    BF_ATOMIC_STORE_U32(&g_detaching, 0u);
    BF_ATOMIC_STORE_U32(&g_defer_close, 0u);
    BF_ATOMIC_STORE_U32(&g_state_dirty, 0u);
    bf_memzero(g_conns, sizeof(g_conns));
    g_ctrl_listener = 0u; g_recv_listener = 0u;

    int rc = -1;
    size_t hlen = 0u, tok_len = 0u;
    int64_t hf_pid = -1, exp_ms = 0;
    char tok_hex[80]; uint8_t tok_raw[32];
    bf_memzero(tok_hex, sizeof(tok_hex));
    bf_memzero(tok_raw, sizeof(tok_raw));

    if (g_lc_plat.read_delete_handoff(g_lc_plat.ctx, ctx->runtime_dir_override, ctx->pid,
                                      g_handoff_buf, sizeof(g_handoff_buf) - 1u, &hlen) != 0) {
        goto out_early;
    }
    g_handoff_buf[hlen] = '\0';

    bool ok = bf_json_get_i64(g_handoff_buf, hlen, "pid", &hf_pid) && hf_pid == (int64_t)ctx->pid &&
              bf_json_get_str(g_handoff_buf, hlen, "gen", g_gen_hex, sizeof(g_gen_hex), NULL) &&
              bf_parse_gen_hex16(g_gen_hex, &g_gen_u64) &&
              bf_json_get_str(g_handoff_buf, hlen, "auth_token_hex", tok_hex, sizeof(tok_hex), &tok_len) &&
              tok_len == 64u && bf_crypto_hex_decode(tok_hex, tok_raw, 32u) &&
              bf_json_get_str(g_handoff_buf, hlen, "ctrl_endpoint", g_ctrl_ep, sizeof(g_ctrl_ep), NULL) &&
              bf_json_get_str(g_handoff_buf, hlen, "recv_endpoint", g_recv_ep, sizeof(g_recv_ep), NULL) &&
              bf_json_get_str(g_handoff_buf, hlen, "session_path", g_sess_path, sizeof(g_sess_path), NULL) &&
              bf_json_get_i64(g_handoff_buf, hlen, "expires_at_ms", &exp_ms) &&
              g_lc_plat.wall_sec(g_lc_plat.ctx) * 1000LL <= exp_ms &&
              bf_crypto_gate_sizeof() <= sizeof(g_gate_storage);

    BfAdapterCompatCfg *cfg = (BfAdapterCompatCfg *)g_lc_plat.alloc(g_lc_plat.ctx, sizeof(BfAdapterCompatCfg));
    if (!ok || !cfg) {
        if (cfg) g_lc_plat.free(g_lc_plat.ctx, cfg);
        goto out_early;
    }
    parse_compat_cfg(g_handoff_buf, hlen, cfg);
    bf_memzero(g_handoff_buf, sizeof(g_handoff_buf));

    g_pid = ctx->pid;
    bf_crypto_gate_init((BfCryptoGate *)g_gate_storage, tok_raw, g_pid, g_gen_u64);

    g_state_mtx = g_lc_plat.mutex_create(g_lc_plat.ctx);
    g_recv_event = g_lc_plat.event_create(g_lc_plat.ctx);
    bool mtx_ok = (g_state_mtx != NULL && g_recv_event != NULL);
    for (uint32_t i = 0u; mtx_ok && i < BF_MAX_CONNS; ++i) {
        g_conns[i].write_mtx = g_lc_plat.mutex_create(g_lc_plat.ctx);
        if (!g_conns[i].write_mtx) mtx_ok = false;
    }
    if (!mtx_ok || bf_mpsc_init(&g_ring, &g_lc_plat, 0u, 0u) != BF_OK) {
        g_lc_plat.free(g_lc_plat.ctx, cfg);
        goto out_cleanup;
    }
    bf_pending_init(&g_pending);
    bf_ipc_init(&g_ipc, &g_lc_plat, (BfCryptoGate *)g_gate_storage);
    bf_adapter_runtime_init(&g_rt, &g_lc_plat, &g_inspect_ops, cfg);
    g_lc_plat.free(g_lc_plat.ctx, cfg);
    g_rt.pending = NULL;
    g_rt.ring = &g_ring;
    g_rt.recv_wake_cb = on_recv_wake;
    g_rt.state_cb = on_state_change;
    bf_recv_set_active_runtime(&g_rt);

    if (bf_ipc_listen_open(g_ctrl_ep, 1, &g_ctrl_listener) != 0 ||
        bf_ipc_listen_open(g_recv_ep, 1, &g_recv_listener) != 0) {
        goto out_cleanup;
    }

    size_t sp = 0u;
    sp = append_str(g_sess_buf, sp, sizeof(g_sess_buf), "{\"schema_version\":1,\"pid\":");
    sp = append_u64(g_sess_buf, sp, sizeof(g_sess_buf), g_pid);
    sp = append_str(g_sess_buf, sp, sizeof(g_sess_buf), ",\"gen\":\"");
    sp = append_str(g_sess_buf, sp, sizeof(g_sess_buf), g_gen_hex);
    sp = append_str(g_sess_buf, sp, sizeof(g_sess_buf), "\",\"arch\":\"" BF_BUILD_ARCH_STR "\",\"process_start_time\":\"");
    sp = append_u64(g_sess_buf, sp, sizeof(g_sess_buf), bf_platform_process_start_time());
    sp = append_str(g_sess_buf, sp, sizeof(g_sess_buf), "\",\"ctrl_endpoint\":\"");
    sp = append_json_escaped(g_sess_buf, sp, sizeof(g_sess_buf), g_ctrl_ep);
    sp = append_str(g_sess_buf, sp, sizeof(g_sess_buf), "\",\"recv_endpoint\":\"");
    sp = append_json_escaped(g_sess_buf, sp, sizeof(g_sess_buf), g_recv_ep);
    sp = append_str(g_sess_buf, sp, sizeof(g_sess_buf), "\",\"auth_token_hex\":\"");
    sp = append_str(g_sess_buf, sp, sizeof(g_sess_buf), tok_hex);
    sp = append_str(g_sess_buf, sp, sizeof(g_sess_buf), "\"}");
    if (g_lc_plat.write_session_atomic(g_lc_plat.ctx, g_sess_path, g_sess_buf, sp) != 0) {
        bf_memzero(g_sess_buf, sizeof(g_sess_buf));
        goto out_cleanup;
    }
    bf_memzero(g_sess_buf, sizeof(g_sess_buf));
    bf_memzero(tok_hex, sizeof(tok_hex));
    bf_memzero(tok_raw, sizeof(tok_raw));

    AcceptArg a_ctrl = { BF_CHAN_CTRL, g_ctrl_ep, &g_ctrl_listener };
    AcceptArg a_recv = { BF_CHAN_RECV, g_recv_ep, &g_recv_listener };
    void *t_ctrl = NULL, *t_recv = NULL, *t_pump = NULL, *t_maint = NULL;
    if (bf_plat_thread_spawn(recv_pump_thread, NULL, &t_pump) != 0 ||
        bf_plat_thread_spawn(maint_thread, NULL, &t_maint) != 0 ||
        bf_plat_thread_spawn(accept_thread, &a_ctrl, &t_ctrl) != 0 ||
        bf_plat_thread_spawn(accept_thread, &a_recv, &t_recv) != 0) {
        BF_ATOMIC_STORE_U32(&g_stop, 1u);
        bf_ipc_wake_accept(g_ctrl_ep);
        bf_ipc_wake_accept(g_recv_ep);
        on_recv_wake(NULL);
    } else {
        while (BF_ATOMIC_LOAD_U32(&g_stop) == 0u) {
            g_lc_plat.sleep_ms(g_lc_plat.ctx, 25u);
        }
        rc = 0;
    }
    bf_ipc_wake_accept(g_ctrl_ep);
    bf_ipc_wake_accept(g_recv_ep);
    on_recv_wake(NULL);
    if (t_ctrl) bf_plat_thread_join(t_ctrl);
    if (t_recv) bf_plat_thread_join(t_recv);
    if (t_pump) bf_plat_thread_join(t_pump);
    if (t_maint) bf_plat_thread_join(t_maint);

    for (uint32_t i = 0u; i < BF_MAX_CONNS; ++i) BF_ATOMIC_STORE_U32(&g_conns[i].pending_close, 1u);
    for (int wait = 0; wait < 100; ++wait) {
        bool any = false;
        for (uint32_t i = 0u; i < BF_MAX_CONNS; ++i) if (BF_ATOMIC_LOAD_U32(&g_conns[i].in_use) != 0u) any = true;
        if (!any) break;
        g_lc_plat.sleep_ms(g_lc_plat.ctx, 20u);
    }
    (void)g_lc_plat.remove_session(g_lc_plat.ctx, g_sess_path);

out_cleanup:
    if (g_ctrl_listener) { bf_ipc_close_listener(g_ctrl_listener); g_ctrl_listener = 0u; }
    if (g_recv_listener) { bf_ipc_close_listener(g_recv_listener); g_recv_listener = 0u; }
#ifndef _WIN32
    if (g_ctrl_ep[0]) unlink(g_ctrl_ep);
    if (g_recv_ep[0]) unlink(g_recv_ep);
#endif
    BF_ATOMIC_STORE_U32(&g_rt.shutdown_flag, 1u);
    bf_recv_set_active_runtime(NULL);
    bf_fu2_wait_active_drain(&g_lc_plat, 1000u);
    if (g_rt.hooks_installed) (void)bf_recv_uninstall_hook(&g_rt, 1000u, NULL);
    bool fu2_idle = (bf_fu2_get_active_calls() == 0u);
    if (fu2_idle) bf_mpsc_destroy(&g_ring);
    for (uint32_t i = 0u; i < BF_MAX_CONNS; ++i) {
        if (g_conns[i].raw_handle != 0u) { bf_ipc_close_raw(g_conns[i].raw_handle); g_conns[i].raw_handle = 0u; }
        if (g_conns[i].write_mtx) { g_lc_plat.mutex_destroy(g_lc_plat.ctx, g_conns[i].write_mtx); g_conns[i].write_mtx = NULL; }
    }
    if (g_recv_event) { g_lc_plat.event_destroy(g_lc_plat.ctx, g_recv_event); g_recv_event = NULL; }
    if (g_state_mtx) { g_lc_plat.mutex_destroy(g_lc_plat.ctx, g_state_mtx); g_state_mtx = NULL; }

out_early:
    bool can_unload_self = (bf_fu2_get_active_calls() == 0u &&
                            BF_ATOMIC_LOAD_U32(&g_rt.v2_inflight_cbs) == 0u &&
                            !g_rt.hooks_installed);
    bf_memzero(g_handoff_buf, sizeof(g_handoff_buf));
    bf_memzero(g_sess_buf, sizeof(g_sess_buf));
    bf_memzero(g_gate_storage, sizeof(g_gate_storage));
    bf_memzero(&g_pending, sizeof(g_pending));
    bf_memzero(&g_ipc, sizeof(g_ipc));
    bf_memzero(&g_disc_cfg, sizeof(g_disc_cfg));
    bf_memzero(&g_disc_syms, sizeof(g_disc_syms));
    if (can_unload_self) bf_memzero(&g_rt, sizeof(g_rt));
    bf_memzero(tok_hex, sizeof(tok_hex));
    bf_memzero(tok_raw, sizeof(tok_raw));
    if (can_unload_self) BF_ATOMIC_STORE_U32(&g_lc_running, 0u);
    if (can_unload_self && (ctx->flags & BF_ENTRY_FLAG_NO_UNLOAD) == 0u) {
        g_lc_plat.unload_self_and_exit(g_lc_plat.ctx, ctx->self_module);
    }
    return rc;
}

void bf_msf_lifecycle_start_async(const BfMsfEntryCtx *ctx) {
    (void)run_lifecycle_impl(ctx);
}
