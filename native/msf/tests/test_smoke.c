#include "test_common.h"
#include "ams1_frame.h"
#include "bf_msf_hook.h"
#include "bf_msf_adapter.h"

/* Core declarations exercised by smoke tests */
typedef struct BfCryptoGate { uint64_t opaque[8]; } BfCryptoGate;
size_t bf_crypto_gate_sizeof(void);
void   bf_crypto_sha256(const uint8_t *msg, size_t msg_len, uint8_t out[32]);
void   bf_crypto_hmac_sha256(const uint8_t *k, size_t kl, const uint8_t *m, size_t ml, uint8_t out[32]);
bool   bf_crypto_ct_eq(const uint8_t *a, const uint8_t *b, size_t n);
bool   bf_crypto_hex_decode(const char *hex, uint8_t *out, size_t out_len);
void   bf_crypto_hex_encode(const uint8_t *in, size_t len, char *out);
bool   bf_parse_gen_hex16(const char *hex, uint64_t *out_gen);
void   bf_crypto_gate_init(BfCryptoGate *g, const uint8_t token[32], uint32_t pid, uint64_t gen);
void   bf_crypto_compute_mac(const BfCryptoGate *g, BfMsfChannel ch, bool is_client,
                             const uint8_t srv_nonce[32], const uint8_t cli_nonce[32], uint8_t out[32]);

#define BF_IPC_MAX_PENDING 4u
#define BF_IPC_FAIL_WIN    5u
typedef struct BfIpcPending { bool used; uint64_t conn_id; uint64_t accepted_ms; uint8_t srv_nonce[32]; } BfIpcPending;
typedef struct BfIpcChannelState {
    BfMsfChannel ch; uint64_t active_conn; BfIpcPending pending[BF_IPC_MAX_PENDING];
    uint64_t fail_ts[BF_IPC_FAIL_WIN]; uint32_t fail_idx; uint64_t blocked_until_ms;
} BfIpcChannelState;
typedef struct BfIpcServer {
    const BfMsfPlatform *plat; BfCryptoGate *gate; BfIpcChannelState ctrl; BfIpcChannelState recv;
} BfIpcServer;
void     bf_ipc_init(BfIpcServer *s, const BfMsfPlatform *plat, BfCryptoGate *gate);
int      bf_ipc_on_accept(BfIpcServer *s, BfMsfChannel ch, uint64_t conn_id, uint64_t now_ms, uint8_t out_srv_nonce[32]);
int      bf_ipc_on_auth_req(BfIpcServer *s, BfMsfChannel ch, uint64_t conn_id,
                            const uint8_t cli_nonce[32], const uint8_t cli_mac[32],
                            uint64_t now_ms, uint8_t out_srv_mac[32], uint64_t *out_evict_conn);
void     bf_ipc_on_close(BfIpcServer *s, BfMsfChannel ch, uint64_t conn_id);
uint32_t bf_ipc_sweep_timeouts(BfIpcServer *s, uint64_t now_ms);

typedef struct BfMpscSlot {
    uint32_t state; uint16_t op; int32_t status; uint64_t request_id; uint64_t seq;
    uint32_t cmd_len; uint32_t body_len; size_t arena_off;
} BfMpscSlot;
typedef struct BfMpscRing {
    const BfMsfPlatform *plat; BfMpscSlot *slots; uint8_t *arena;
    uint32_t cap_frames; size_t cap_bytes; uint32_t head; uint32_t tail;
    uint32_t arena_lock; size_t arena_used; size_t arena_tail;
    uint64_t dropped_total; uint64_t dropped_delta; uint64_t last_overflow_ms;
} BfMpscRing;
int  bf_mpsc_init(BfMpscRing *r, const BfMsfPlatform *plat, uint32_t cap_frames, size_t cap_bytes);
void bf_mpsc_destroy(BfMpscRing *r);
bool bf_mpsc_try_push(BfMpscRing *r, uint16_t op, uint64_t req_id, uint64_t seq,
                      const uint8_t *cmd, uint32_t cmd_len, const uint8_t *body, uint32_t body_len);
bool bf_mpsc_pop(BfMpscRing *r, uint16_t *op, uint64_t *req_id, uint64_t *seq,
                 uint8_t *cmd_out, uint32_t cmd_cap, uint32_t *cmd_len,
                 uint8_t *body_out, uint32_t body_cap, uint32_t *body_len);
bool bf_mpsc_take_overflow(BfMpscRing *r, uint64_t now_ms, uint64_t *out_total, uint64_t *out_delta);

bool bf_json_get_str(const char *json, size_t len, const char *key, char *out, size_t cap, size_t *out_len);
bool bf_json_get_i64(const char *json, size_t len, const char *key, int64_t *out);
bool bf_json_get_bool(const char *json, size_t len, const char *key, bool *out);

int bf_fs_pick_linux_runtime_dir(const char *ov, const char *xdg, const char *home,
                                 uint32_t uid, uint32_t pid, char *out, size_t out_cap);

static void check_sha256_vec(const char *msg, const char *exp_hex) {
    uint8_t out[32], exp[32];
    bf_crypto_sha256((const uint8_t *)msg, bf_strlen(msg), out);
    ASSERT_TRUE(bf_crypto_hex_decode(exp_hex, exp, 32u));
    ASSERT_TRUE(bf_crypto_ct_eq(out, exp, 32u));
}

static void check_hmac_vec(const uint8_t *k, size_t kl, const uint8_t *d, size_t dl, const char *exp_hex, size_t cmp_len) {
    uint8_t out[32], exp[32];
    bf_crypto_hmac_sha256(k, kl, d, dl, out);
    ASSERT_TRUE(bf_crypto_hex_decode(exp_hex, exp, cmp_len));
    ASSERT_TRUE(bf_crypto_ct_eq(out, exp, cmp_len));
}

static void test_sha256_and_hmac(void) {
    /* FIPS 180-4 / RFC 6234 SHA-256 test vectors */
    check_sha256_vec("", "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855");
    check_sha256_vec("abc", "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad");
    check_sha256_vec("abcdbcdecdefdefgefghfghighijhijkijkljklmklmnlmnomnopnopq",
                     "248d6a61d20638b8e5c026930c3e6039a33ce45964ff2167f6ecedd419db06c1");

    /* RFC 4231 HMAC-SHA256 test cases 1..7 */
    uint8_t k20[20], d50[50], k25[25], k131[131];
    bf_memset(k20, 0x0bu, 20u);
    check_hmac_vec(k20, 20u, (const uint8_t *)"Hi There", 8u,
                   "b0344c61d8db38535ca8afceaf0bf12b881dc200c9833da726e9376c2e32cff7", 32u);
    check_hmac_vec((const uint8_t *)"Jefe", 4u, (const uint8_t *)"what do ya want for nothing?", 28u,
                   "5bdcc146bf60754e6a042426089575c75a003f089d2739839dec58b964ec3843", 32u);
    bf_memset(k20, 0xaau, 20u); bf_memset(d50, 0xddu, 50u);
    check_hmac_vec(k20, 20u, d50, 50u,
                   "773ea91e36800e46854db8ebd09181a72959098b3ef8c122d9635514ced565fe", 32u);
    for (int i = 0; i < 25; i++) k25[i] = (uint8_t)(i + 1);
    bf_memset(d50, 0xcdu, 50u);
    check_hmac_vec(k25, 25u, d50, 50u,
                   "82558a389a443c0ea4cc819899f2083a85f0faa3e578f8077a2e3ff46729665b", 32u);
    bf_memset(k20, 0x0cu, 20u);
    check_hmac_vec(k20, 20u, (const uint8_t *)"Test With Truncation", 20u,
                   "a3b6167473100ee06e0c796c2955552b", 16u);
    bf_memset(k131, 0xaau, 131u);
    const char *m6 = "Test Using Larger Than Block-Size Key - Hash Key First";
    check_hmac_vec(k131, 131u, (const uint8_t *)m6, bf_strlen(m6),
                   "60e431591ee0b67f0d8a26aacbf5b77f8e0bc6213728c5140546040f0ee37f54", 32u);
    const char *m7 = "This is a test using a larger than block-size key and a larger than block-size data. The key needs to be hashed before being used by the HMAC algorithm.";
    check_hmac_vec(k131, 131u, (const uint8_t *)m7, bf_strlen(m7),
                   "9b09ffa71b942fcb27635fbcd5b0e944bfdc63644f0713938a7f51535c3a35e2", 32u);

    uint64_t gen = 0;
    ASSERT_TRUE(bf_parse_gen_hex16("0194712a3b4c5d6e", &gen) && gen == 0x0194712a3b4c5d6eULL);
    ASSERT_TRUE(!bf_parse_gen_hex16("0000000000000000", &gen));
    ASSERT_TRUE(!bf_parse_gen_hex16("0194712A3B4C5D6E", &gen));
}

static void test_ams1_frame_and_ipc(void) {
    BfMsfFrameHeader in = { { 'A', 'M', 'S', '1' }, 1u, BF_OP_SEND_SSO, BF_MSF_FLAG_NO_REPLY, 0, 42u, 99u, 16u, 32u, 128u, 0u };
    uint8_t raw[48];
    bf_frame_encode_header(&in, raw);
    ASSERT_EQ(raw[0], 0x41); ASSERT_EQ(raw[3], 0x31);

    BfMsfFrameHeader out; uint64_t total = 0;
    ASSERT_EQ(bf_frame_decode_header(raw, BF_ROLE_SERVER, BF_CHAN_CTRL, true, &out, &total), BF_OK);
    ASSERT_EQ(out.request_id, 42); ASSERT_EQ(out.seq, 99); ASSERT_EQ(total, 176);
    ASSERT_EQ(bf_frame_decode_header(raw, BF_ROLE_SERVER, BF_CHAN_RECV, true, &out, &total), BF_ERR_WRONG_CHANNEL);
    ASSERT_EQ(bf_frame_decode_header(raw, BF_ROLE_SERVER, BF_CHAN_CTRL, false, &out, &total), BF_ERR_AUTH_REQUIRED);

    /* Ensure removed 0x0012 opcode is rejected */
    BfMsfFrameHeader bad_op = { { 'A', 'M', 'S', '1' }, 1u, 0x0012u, 0u, 0, 1u, 0u, 0u, 2u, 0u, 0u };
    bf_frame_encode_header(&bad_op, raw);
    ASSERT_EQ(bf_frame_decode_header(raw, BF_ROLE_SERVER, BF_CHAN_CTRL, true, &out, &total), BF_ERR_WRONG_CHANNEL);

    /* Dual-channel auth state machine */
    BfMsfPlatform plat; bf_memzero(&plat, sizeof(plat));
    plat.random_bytes = test_random_bytes;
    uint8_t tok[32]; bf_memset(tok, 0x33u, 32u);
    static BfCryptoGate gate;
    ASSERT_TRUE(sizeof(BfCryptoGate) >= bf_crypto_gate_sizeof());
    bf_crypto_gate_init(&gate, tok, 77u, 0x1122334455667788ULL);

    BfIpcServer srv;
    bf_ipc_init(&srv, &plat, &gate);
    uint8_t sn1[32], cn1[32], cm1[32], sm1[32];
    bf_memset(cn1, 0x01u, 32u);
    ASSERT_EQ(bf_ipc_on_accept(&srv, BF_CHAN_CTRL, 10u, 1000u, sn1), BF_OK);
    bf_crypto_compute_mac(&gate, BF_CHAN_CTRL, true, sn1, cn1, cm1);
    uint64_t evict = 0;
    ASSERT_EQ(bf_ipc_on_auth_req(&srv, BF_CHAN_CTRL, 10u, cn1, cm1, 1010u, sm1, &evict), BF_OK);
    ASSERT_EQ(srv.ctrl.active_conn, 10); ASSERT_EQ(evict, 0);

    /* Invalid MAC must never evict active_conn */
    uint8_t sn2[32], bad_mac[32]; bf_memset(bad_mac, 0xFFu, 32u);
    ASSERT_EQ(bf_ipc_on_accept(&srv, BF_CHAN_CTRL, 20u, 1100u, sn2), BF_OK);
    ASSERT_EQ(bf_ipc_on_auth_req(&srv, BF_CHAN_CTRL, 20u, cn1, bad_mac, 1110u, sm1, &evict), BF_ERR_AUTH_FAILED);
    ASSERT_EQ(srv.ctrl.active_conn, 10);

    /* Cross-channel MAC must fail (domain separation) */
    uint8_t sn3[32], recv_mac[32];
    ASSERT_EQ(bf_ipc_on_accept(&srv, BF_CHAN_CTRL, 21u, 1200u, sn3), BF_OK);
    bf_crypto_compute_mac(&gate, BF_CHAN_RECV, true, sn3, cn1, recv_mac);
    ASSERT_EQ(bf_ipc_on_auth_req(&srv, BF_CHAN_CTRL, 21u, cn1, recv_mac, 1210u, sm1, &evict), BF_ERR_AUTH_FAILED);
    ASSERT_EQ(srv.ctrl.active_conn, 10);

    /* Valid reconnect returns evict=10 */
    uint8_t sn4[32], cm4[32], sm4[32];
    ASSERT_EQ(bf_ipc_on_accept(&srv, BF_CHAN_CTRL, 40u, 2000u, sn4), BF_OK);
    bf_crypto_compute_mac(&gate, BF_CHAN_CTRL, true, sn4, cn1, cm4);
    ASSERT_EQ(bf_ipc_on_auth_req(&srv, BF_CHAN_CTRL, 40u, cn1, cm4, 2010u, sm4, &evict), BF_OK);
    ASSERT_EQ(srv.ctrl.active_conn, 40); ASSERT_EQ(evict, 10);
}

static void test_mpsc_json_isa_and_stl(void) {
    /* MPSC ring: push/pop + drop-newest + 200ms overflow throttle */
    BfMsfPlatform plat; bf_memzero(&plat, sizeof(plat));
    plat.alloc = test_alloc; plat.free = test_free; plat.read_safe = test_read_safe_direct;
    BfMpscRing ring;
    ASSERT_EQ(bf_mpsc_init(&ring, &plat, 4u, 256u), BF_OK);
    const uint8_t cmd[] = "trpc.test";
    const uint8_t body[] = { 1, 2, 3, 4 };
    for (int i = 0; i < 4; i++) {
        ASSERT_TRUE(bf_mpsc_try_push(&ring, BF_OP_RECV_PACKET, 0u, (uint64_t)(i + 1), cmd, 9u, body, 4u));
    }
    ASSERT_TRUE(!bf_mpsc_try_push(&ring, BF_OP_RECV_PACKET, 0u, 5u, cmd, 9u, body, 4u));
    uint64_t tot = 0, delta = 0;
    ASSERT_TRUE(bf_mpsc_take_overflow(&ring, 1000u, &tot, &delta));
    ASSERT_EQ(tot, 1); ASSERT_EQ(delta, 1);
    ASSERT_TRUE(!bf_mpsc_try_push(&ring, BF_OP_RECV_PACKET, 0u, 6u, cmd, 9u, body, 4u));
    ASSERT_TRUE(!bf_mpsc_take_overflow(&ring, 1100u, &tot, &delta));
    ASSERT_TRUE(bf_mpsc_take_overflow(&ring, 1200u, &tot, &delta));
    ASSERT_EQ(tot, 2); ASSERT_EQ(delta, 1);

    uint16_t op = 0; uint64_t rid = 0, sq = 0; uint8_t cb[32], bb[32]; uint32_t cl = 0, bl = 0;
    ASSERT_TRUE(bf_mpsc_pop(&ring, &op, &rid, &sq, cb, sizeof(cb), &cl, bb, sizeof(bb), &bl));
    ASSERT_EQ(op, BF_OP_RECV_PACKET); ASSERT_EQ(sq, 1); ASSERT_EQ(cl, 9); ASSERT_EQ(bl, 4);
    bf_mpsc_destroy(&ring);

    /* JSON extractor */
    const char *j = "{\"pid\":1234,\"ok\":true,\"gen\":\"0123456789abcdef\"}";
    int64_t iv = 0; bool bv = false; char sv[32];
    ASSERT_TRUE(bf_json_get_i64(j, bf_strlen(j), "pid", &iv) && iv == 1234);
    ASSERT_TRUE(bf_json_get_bool(j, bf_strlen(j), "ok", &bv) && bv);
    ASSERT_TRUE(bf_json_get_str(j, bf_strlen(j), "gen", sv, sizeof(sv), NULL) && bf_memcmp(sv, "0123456789abcdef", 16u) == 0);

    /* ARM64 relocation smoke (independent of host ISA) */
    uint8_t arm_src[16] = { 0x1F, 0x20, 0x03, 0xD5, 0x1F, 0x20, 0x03, 0xD5, 0x1F, 0x20, 0x03, 0xD5, 0x1F, 0x20, 0x03, 0xD5 };
    uint8_t tramp[128], patch[32]; BfRelocResult res;
    ASSERT_EQ(bf_arm64_relocate(arm_src, sizeof(arm_src), 0x10000000ULL, 0x10001000ULL, tramp, sizeof(tramp), 0x10002000ULL, patch, sizeof(patch), true, &res), BF_OK);
    ASSERT_EQ(res.patch_len, 4);

#if defined(_M_X64) || defined(__x86_64__)
    /* x64 relocation smoke with RIP-relative LEA */
    uint8_t x64_src[16] = { 0x48, 0x8D, 0x05, 0x10, 0x00, 0x00, 0x00, 0xC3, 0x90, 0x90, 0x90, 0x90, 0x90, 0x90, 0x90, 0x90 };
    ASSERT_EQ(bf_x64_relocate(x64_src, sizeof(x64_src), 0x10000000ULL, 0x10001000ULL, tramp, sizeof(tramp), 0x10002000ULL, patch, sizeof(patch), &res), BF_OK);
    ASSERT_EQ(res.patch_len, 5);
    ASSERT_EQ(res.stolen_len, 7);
#endif

    /* libc++ SSO string read */
    uint8_t sso[24]; bf_memzero(sso, sizeof(sso));
    sso[0] = (uint8_t)(8u << 1);
    bf_memcpy(sso + 1, "Msg.Send", 8u);
    char cmd_out[32]; uint32_t cmd_out_len = 0;
    ASSERT_TRUE(bf_stl_read_ascii_cmd(&plat, BF_STL_LIBCXX, (uintptr_t)sso, cmd_out, sizeof(cmd_out), &cmd_out_len));
    ASSERT_EQ(cmd_out_len, 8);
    ASSERT_EQ(bf_memcmp(cmd_out, "Msg.Send", 8u), 0);

    /* Linux runtime dir sun_path <= 107B check */
    char rdir[128];
    ASSERT_EQ(bf_fs_pick_linux_runtime_dir(NULL, "/run/user/1000", NULL, 1000u, 12345u, rdir, sizeof(rdir)), 0);
    ASSERT_TRUE(bf_strlen(rdir) + 35u + 5u <= 107u);
}

#if defined(_M_X64) || defined(__x86_64__)
typedef struct FakeDiscInspectCtx {
    uintptr_t core_pri_vt;
    uintptr_t core_api_vt;
    uintptr_t legacy_pri_vt;
    uintptr_t legacy_vt_10;
    uintptr_t legacy_vt_18;
    uintptr_t core_send_fn;
    uintptr_t legacy_send_fn;
} FakeDiscInspectCtx;

static FakeDiscInspectCtx g_fake_disc;

static int fake_find_vtable(const BfModuleRange *mod, const char *rtti_name,
                            uint32_t want_api_offset, uintptr_t *out_vt) {
    (void)mod;
    if (!rtti_name || !out_vt) return -1;
    if (bf_strlen(rtti_name) == 23u && bf_memcmp(rtti_name, ".?AVMSFCoreService@nt@@", 23u) == 0) {
        if (want_api_offset == 0u && g_fake_disc.core_pri_vt) { *out_vt = g_fake_disc.core_pri_vt; return 0; }
        if (want_api_offset == 0x10u && g_fake_disc.core_api_vt) { *out_vt = g_fake_disc.core_api_vt; return 0; }
        return -1;
    }
    if (bf_strlen(rtti_name) == 19u && bf_memcmp(rtti_name, ".?AVMSFService@nt@@", 19u) == 0) {
        if (want_api_offset == 0u && g_fake_disc.legacy_pri_vt) { *out_vt = g_fake_disc.legacy_pri_vt; return 0; }
        if (want_api_offset == 0x10u && g_fake_disc.legacy_vt_10) { *out_vt = g_fake_disc.legacy_vt_10; return 0; }
        if (want_api_offset == 0x18u && g_fake_disc.legacy_vt_18) { *out_vt = g_fake_disc.legacy_vt_18; return 0; }
        return -1;
    }
    return -1;
}

static int fake_find_func_start(const BfModuleRange *mod, BfModuleTag tag, uintptr_t va, uintptr_t *out_start) {
    (void)mod; (void)tag;
    if (!out_start) return -1;
    if (va >= g_fake_disc.core_send_fn && va < g_fake_disc.core_send_fn + 0x40u) {
        *out_start = g_fake_disc.core_send_fn;
        return 0;
    }
    if (va >= g_fake_disc.legacy_send_fn && va < g_fake_disc.legacy_send_fn + 0x40u) {
        *out_start = g_fake_disc.legacy_send_fn;
        return 0;
    }
    return -1;
}

static void emit_x64_lea_rip(uint8_t *dst, uintptr_t insn_va, uintptr_t target_va) {
    int32_t disp = (int32_t)((int64_t)target_va - (int64_t)(insn_va + 7u));
    dst[0] = 0x48u; dst[1] = 0x8Du; dst[2] = 0x05u;
    dst[3] = (uint8_t)(disp & 0xFF);
    dst[4] = (uint8_t)((disp >> 8) & 0xFF);
    dst[5] = (uint8_t)((disp >> 16) & 0xFF);
    dst[6] = (uint8_t)((disp >> 24) & 0xFF);
}

static void emit_x64_call_rel32(uint8_t *dst, uintptr_t insn_va, uintptr_t target_va) {
    int32_t disp = (int32_t)((int64_t)target_va - (int64_t)(insn_va + 5u));
    dst[0] = 0xE8u;
    dst[1] = (uint8_t)(disp & 0xFF);
    dst[2] = (uint8_t)((disp >> 8) & 0xFF);
    dst[3] = (uint8_t)((disp >> 16) & 0xFF);
    dst[4] = (uint8_t)((disp >> 24) & 0xFF);
    dst[5] = 0xC3u;
}

static void test_discovery_legacy_secondary_vtable_fallback(void) {
    /* Synthetic in-memory wrapper.node image: [0x000..0x200) .text, [0x200..0x400) .rdata */
    static uint8_t img[0x600];
    bf_memzero(img, sizeof(img));
    uintptr_t base = (uintptr_t)img;

    const char *core_log = "SendSSORequest cmd={} req_size={}";
    const char *leg_log = "msf.SendSSORequest";
    bf_memcpy(img + 0x210u, core_log, bf_strlen(core_log) + 1u);
    bf_memcpy(img + 0x260u, leg_log, bf_strlen(leg_log) + 1u);

    uintptr_t core_send_va = base + 0x20u;
    uintptr_t leg_send_va = base + 0x80u;
    uintptr_t leg_thunk_va = base + 0xE0u;
    emit_x64_lea_rip(img + 0x28u, base + 0x28u, base + 0x210u);
    img[0x2Fu] = 0xC3u;
    emit_x64_lea_rip(img + 0x88u, base + 0x88u, base + 0x260u);
    img[0x8Fu] = 0xC3u;
    emit_x64_call_rel32(img + 0xE0u, leg_thunk_va, leg_send_va);

    uintptr_t core_pri_vt[8]; bf_memzero(core_pri_vt, sizeof(core_pri_vt));
    uintptr_t core_api_vt[8]; bf_memzero(core_api_vt, sizeof(core_api_vt));
    uintptr_t leg_pri_vt[8];  bf_memzero(leg_pri_vt, sizeof(leg_pri_vt));
    uintptr_t leg_vt_10[8];   bf_memzero(leg_vt_10, sizeof(leg_vt_10));
    uintptr_t leg_vt_18[8];   bf_memzero(leg_vt_18, sizeof(leg_vt_18));
    core_api_vt[3] = core_send_va;

    BfModuleRange wrapper; bf_memzero(&wrapper, sizeof(wrapper));
    wrapper.tag = BF_MOD_WRAPPER_NODE;
    wrapper.base = base;
    wrapper.image_size = sizeof(img);
    wrapper.text.start = base;
    wrapper.text.size = 0x200u;
    wrapper.rdata.start = base + 0x200u;
    wrapper.rdata.size = 0x200u;
    wrapper.data.start = base + 0x400u;
    wrapper.data.size = 0x200u;

    BfMsfPlatform plat; bf_memzero(&plat, sizeof(plat));
    plat.read_safe = test_read_safe_direct;

    BfBinaryInspectOps inspect; bf_memzero(&inspect, sizeof(inspect));
    inspect.find_vtable = fake_find_vtable;
    inspect.find_func_start = fake_find_func_start;

    BfAdapterCompatCfg cfg;
    bf_adapter_cfg_init_default(&cfg);
    bf_memcpy(cfg.rtti_core, ".?AVMSFCoreService@nt@@", 24u);
    bf_memcpy(cfg.rtti_legacy, ".?AVMSFService@nt@@", 20u);
    bf_memcpy(cfg.core_send_log, core_log, bf_strlen(core_log) + 1u);
    bf_memcpy(cfg.legacy_send_log, leg_log, bf_strlen(leg_log) + 1u);
    cfg.legacy_api_offset_hint = 0u; /* explicitly unconfigured */

    /* Case 1: secondary vtable at +0x10 with slot 3 thunk -> CALL legacy_send_va */
    bf_memzero(&g_fake_disc, sizeof(g_fake_disc));
    g_fake_disc.core_pri_vt = (uintptr_t)core_pri_vt;
    g_fake_disc.core_api_vt = (uintptr_t)core_api_vt;
    g_fake_disc.legacy_pri_vt = (uintptr_t)leg_pri_vt;
    g_fake_disc.legacy_vt_10 = (uintptr_t)leg_vt_10;
    g_fake_disc.core_send_fn = core_send_va;
    g_fake_disc.legacy_send_fn = leg_send_va;
    leg_vt_10[3] = leg_thunk_va;

    BfDiscoveredSymbols syms;
    ASSERT_EQ(bf_discovery_probe_all(&plat, &inspect, &wrapper, &cfg, &syms), BF_OK);
    ASSERT_EQ(syms.core_send_vt_slot, 3);
    ASSERT_EQ(syms.legacy_api_offset, 0x10);
    ASSERT_TRUE(syms.legacy_api_vt == (uintptr_t)leg_vt_10);
    ASSERT_EQ(syms.legacy_send_vt_slot, 3);
    ASSERT_TRUE(syms.legacy_send_fn == leg_thunk_va);

    /* Case 2: decoy secondary at +0x10, real API vtable at +0x18 */
    leg_vt_10[3] = 0u;
    leg_vt_18[3] = leg_thunk_va;
    g_fake_disc.legacy_vt_18 = (uintptr_t)leg_vt_18;
    ASSERT_EQ(bf_discovery_probe_all(&plat, &inspect, &wrapper, &cfg, &syms), BF_OK);
    ASSERT_EQ(syms.legacy_api_offset, 0x18);
    ASSERT_TRUE(syms.legacy_api_vt == (uintptr_t)leg_vt_18);
    ASSERT_EQ(syms.legacy_send_vt_slot, 3);
    ASSERT_TRUE(syms.legacy_send_fn == leg_thunk_va);

    /* Case 3: secondary vtables have no send, fallback to primary vtable (offset=0) slot 4 */
    leg_vt_18[3] = 0u;
    leg_pri_vt[4] = leg_send_va;
    ASSERT_EQ(bf_discovery_probe_all(&plat, &inspect, &wrapper, &cfg, &syms), BF_OK);
    ASSERT_EQ(syms.legacy_api_offset, 0);
    ASSERT_TRUE(syms.legacy_api_vt == (uintptr_t)leg_pri_vt);
    ASSERT_EQ(syms.legacy_send_vt_slot, 4);
    ASSERT_TRUE(syms.legacy_send_fn == leg_send_va);
}
#endif

static void run_tests(void) {
    test_sha256_and_hmac();
    test_ams1_frame_and_ipc();
    test_mpsc_json_isa_and_stl();
#if defined(_M_X64) || defined(__x86_64__)
    test_discovery_legacy_secondary_vtable_fallback();
#endif
}

BF_TEST_MAIN(run_tests)
