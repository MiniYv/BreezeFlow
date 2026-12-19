#include "bf_msf_platform.h"
#include "ams1_frame.h"

#define BF_IPC_MAX_PENDING 4u
#define BF_IPC_FAIL_WIN    5u
#define BF_IPC_AUTH_TTL_MS 5000u

typedef struct BfCryptoGate BfCryptoGate;
void bf_crypto_compute_mac(const BfCryptoGate *g, BfMsfChannel ch, bool is_client,
                           const uint8_t srv_nonce[32], const uint8_t cli_nonce[32], uint8_t out[32]);
bool bf_crypto_ct_eq(const uint8_t *a, const uint8_t *b, size_t n);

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

static BfIpcChannelState *get_chan(BfIpcServer *s, BfMsfChannel ch) {
    return (ch == BF_CHAN_CTRL) ? &s->ctrl : &s->recv;
}

static void record_auth_fail(BfIpcChannelState *cs, uint64_t now_ms) {
    cs->fail_ts[cs->fail_idx % BF_IPC_FAIL_WIN] = now_ms;
    cs->fail_idx++;
    if (cs->fail_idx >= BF_IPC_FAIL_WIN) {
        uint64_t oldest = cs->fail_ts[cs->fail_idx % BF_IPC_FAIL_WIN];
        if (now_ms >= oldest && (now_ms - oldest) <= 10000u) {
            cs->blocked_until_ms = now_ms + 2000u;
        }
    }
}

void bf_ipc_init(BfIpcServer *s, const BfMsfPlatform *plat, BfCryptoGate *gate) {
    bf_memzero(s, sizeof(*s));
    s->plat = plat; s->gate = gate;
    s->ctrl.ch = BF_CHAN_CTRL; s->recv.ch = BF_CHAN_RECV;
}

int bf_ipc_on_accept(BfIpcServer *s, BfMsfChannel ch, uint64_t conn_id, uint64_t now_ms, uint8_t out_srv_nonce[32]) {
    if (!s || !s->plat || !s->plat->random_bytes || conn_id == 0u) return BF_ERR_INVALID_ARG;
    BfIpcChannelState *cs = get_chan(s, ch);
    if (now_ms < cs->blocked_until_ms) return BF_ERR_RATE_LIMITED;
    for (uint32_t i = 0; i < BF_IPC_MAX_PENDING; i++) {
        if (!cs->pending[i].used) {
            if (s->plat->random_bytes(s->plat->ctx, cs->pending[i].srv_nonce, 32u) != 0) return BF_ERR_NO_MEM;
            cs->pending[i].used = true;
            cs->pending[i].conn_id = conn_id;
            cs->pending[i].accepted_ms = now_ms;
            if (out_srv_nonce) bf_memcpy(out_srv_nonce, cs->pending[i].srv_nonce, 32u);
            return BF_OK;
        }
    }
    return BF_ERR_RATE_LIMITED;
}

int bf_ipc_on_auth_req(BfIpcServer *s, BfMsfChannel ch, uint64_t conn_id,
                       const uint8_t cli_nonce[32], const uint8_t cli_mac[32],
                       uint64_t now_ms, uint8_t out_srv_mac[32],
                       uint64_t *out_evict_conn) {
    if (out_evict_conn) *out_evict_conn = 0u;
    if (!s || !s->gate || !cli_nonce || !cli_mac) return BF_ERR_INVALID_ARG;
    BfIpcChannelState *cs = get_chan(s, ch);
    BfIpcPending *slot = NULL;
    for (uint32_t i = 0; i < BF_IPC_MAX_PENDING; i++) {
        if (cs->pending[i].used && cs->pending[i].conn_id == conn_id) { slot = &cs->pending[i]; break; }
    }
    if (!slot) return BF_ERR_AUTH_REQUIRED;
    if (now_ms > slot->accepted_ms + BF_IPC_AUTH_TTL_MS) {
        bf_memzero(slot, sizeof(*slot));
        if (s->plat && s->plat->ipc_close) s->plat->ipc_close(s->plat->ctx, conn_id);
        return BF_ERR_AUTH_TIMEOUT;
    }

    uint8_t exp_mac[32];
    bf_crypto_compute_mac(s->gate, ch, true, slot->srv_nonce, cli_nonce, exp_mac);
    bool mac_ok = bf_crypto_ct_eq(exp_mac, cli_mac, 32u);
    bf_memzero(exp_mac, sizeof(exp_mac));
    if (!mac_ok) {
        record_auth_fail(cs, now_ms);
        bf_memzero(slot, sizeof(*slot));
        if (s->plat && s->plat->ipc_close) s->plat->ipc_close(s->plat->ctx, conn_id);
        return BF_ERR_AUTH_FAILED;
    }

    if (out_srv_mac) bf_crypto_compute_mac(s->gate, ch, false, slot->srv_nonce, cli_nonce, out_srv_mac);
    uint64_t old_conn = cs->active_conn;
    cs->active_conn = conn_id;
    bf_memzero(slot, sizeof(*slot));
    /* Return old_conn so caller sends AUTH_OK on the new session before closing the old one. */
    if (out_evict_conn && old_conn != 0u && old_conn != conn_id) *out_evict_conn = old_conn;
    return BF_OK;
}

void bf_ipc_on_close(BfIpcServer *s, BfMsfChannel ch, uint64_t conn_id) {
    if (!s || conn_id == 0u) return;
    BfIpcChannelState *cs = get_chan(s, ch);
    if (cs->active_conn == conn_id) cs->active_conn = 0u;
    for (uint32_t i = 0; i < BF_IPC_MAX_PENDING; i++) {
        if (cs->pending[i].used && cs->pending[i].conn_id == conn_id) bf_memzero(&cs->pending[i], sizeof(cs->pending[i]));
    }
}

static uint32_t sweep_one(const BfMsfPlatform *plat, BfIpcChannelState *cs, uint64_t now_ms) {
    uint32_t n = 0u;
    for (uint32_t i = 0; i < BF_IPC_MAX_PENDING; i++) {
        if (cs->pending[i].used && now_ms > cs->pending[i].accepted_ms + BF_IPC_AUTH_TTL_MS) {
            uint64_t cid = cs->pending[i].conn_id;
            bf_memzero(&cs->pending[i], sizeof(cs->pending[i]));
            if (plat && plat->ipc_close) plat->ipc_close(plat->ctx, cid);
            n++;
        }
    }
    return n;
}

uint32_t bf_ipc_sweep_timeouts(BfIpcServer *s, uint64_t now_ms) {
    if (!s) return 0u;
    return sweep_one(s->plat, &s->ctrl, now_ms) + sweep_one(s->plat, &s->recv, now_ms);
}
