#include "bf_msf_types.h"
#include "ams1_frame.h"
#include "sha256.h"
#include "hmac.h"

typedef struct BfCryptoGate {
    uint8_t  auth_token[32];
    uint32_t pid;
    uint64_t gen;
} BfCryptoGate;

size_t bf_crypto_gate_sizeof(void) { return sizeof(BfCryptoGate); }

void bf_crypto_sha256(const uint8_t *msg, size_t msg_len, uint8_t out[32]) {
    sha256_ctx ctx;
    sha256_init(&ctx);
    if (msg_len > 0u && msg) sha256_update(&ctx, msg, msg_len);
    sha256_final(&ctx, out);
}

void bf_crypto_hmac_sha256(const uint8_t *k, size_t kl, const uint8_t *m, size_t ml, uint8_t out[32]) {
    bf_hmac_sha256(k, kl, m, ml, out);
}

bool bf_crypto_ct_eq(const uint8_t *a, const uint8_t *b, size_t n) {
    return ct_eq(a, b, n);
}

bool bf_crypto_hex_decode(const char *hex, uint8_t *out, size_t out_len) {
    return hex_decode(hex, out, out_len);
}

void bf_crypto_hex_encode(const uint8_t *in, size_t len, char *out) {
    static const char hx[] = "0123456789abcdef";
    for (size_t i = 0; i < len; i++) {
        out[i * 2u]      = hx[in[i] >> 4];
        out[i * 2u + 1u] = hx[in[i] & 0x0Fu];
    }
    out[len * 2u] = '\0';
}

bool bf_parse_gen_hex16(const char *hex, uint64_t *out_gen) {
    if (!hex || !out_gen || bf_strlen(hex) != 16u) return false;
    uint64_t v = 0;
    for (size_t i = 0; i < 16u; i++) {
        char c = hex[i];
        uint64_t d;
        if (c >= '0' && c <= '9') d = (uint64_t)(c - '0');
        else if (c >= 'a' && c <= 'f') d = (uint64_t)(c - 'a' + 10);
        else return false;
        v = (v << 4) | d;
    }
    if (v == 0u) return false;
    *out_gen = v;
    return true;
}

void bf_crypto_gate_init(BfCryptoGate *g, const uint8_t token[32], uint32_t pid, uint64_t gen) {
    if (!g) return;
    bf_memzero(g, sizeof(*g));
    if (token) bf_memcpy(g->auth_token, token, 32u);
    g->pid = pid;
    g->gen = gen;
}

/*
 * 97-byte domain-separated AMS1 mutual authentication transcript:
 *   [0..19]  "AMS1-AUTH-CLIENT-v1\0" or "AMS1-AUTH-SERVER-v1\0" (20B)
 *   [20..23] pid (u32le)
 *   [24..31] gen (u64le)
 *   [32]     channel (0x01 = ctrl, 0x02 = recv)
 *   [33..64] server_nonce (32B)
 *   [65..96] client_nonce (32B)
 */
void bf_crypto_compute_mac(const BfCryptoGate *g, BfMsfChannel ch, bool is_client,
                           const uint8_t srv_nonce[32], const uint8_t cli_nonce[32], uint8_t out[32]) {
    uint8_t msg[97];
    const char *pfx = is_client ? "AMS1-AUTH-CLIENT-v1" : "AMS1-AUTH-SERVER-v1";
    bf_memcpy(msg, pfx, 20u); /* includes trailing NUL */
    for (int i = 0; i < 4; i++) msg[20 + i] = (uint8_t)(g->pid >> (i * 8));
    for (int i = 0; i < 8; i++) msg[24 + i] = (uint8_t)(g->gen >> (i * 8));
    msg[32] = (ch == BF_CHAN_CTRL) ? 0x01u : 0x02u;
    bf_memcpy(msg + 33, srv_nonce, 32u);
    bf_memcpy(msg + 65, cli_nonce, 32u);
    bf_hmac_sha256(g->auth_token, 32u, msg, sizeof(msg), out);
    bf_memzero(msg, sizeof(msg));
}
