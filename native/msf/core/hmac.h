/*
 * Pure open-source RFC 2104 HMAC-SHA256 built directly on core/sha256.h.
 */
#ifndef BF_MSF_HMAC_H
#define BF_MSF_HMAC_H

#include "sha256.h"

static void bf_hmac_sha256(
    const uint8_t *key, size_t key_len,
    const uint8_t *msg, size_t msg_len,
    uint8_t out[32]
) {
    uint8_t k_pad[64], ipad[64], opad[64], inner[32];
    sha256_ctx ctx;
    sha256_memzero(k_pad, sizeof(k_pad));
    if (key_len > 64u) {
        sha256_init(&ctx);
        sha256_update(&ctx, key, key_len);
        sha256_final(&ctx, k_pad);
    } else if (key_len > 0u && key) {
        for (size_t i = 0; i < key_len; i++) k_pad[i] = key[i];
    }
    for (int i = 0; i < 64; i++) {
        ipad[i] = (uint8_t)(k_pad[i] ^ 0x36u);
        opad[i] = (uint8_t)(k_pad[i] ^ 0x5cu);
    }
    sha256_init(&ctx);
    sha256_update(&ctx, ipad, 64u);
    if (msg_len > 0u && msg) sha256_update(&ctx, msg, msg_len);
    sha256_final(&ctx, inner);

    sha256_init(&ctx);
    sha256_update(&ctx, opad, 64u);
    sha256_update(&ctx, inner, 32u);
    sha256_final(&ctx, out);

    sha256_memzero(k_pad, sizeof(k_pad));
    sha256_memzero(ipad, sizeof(ipad));
    sha256_memzero(opad, sizeof(opad));
    sha256_memzero(inner, sizeof(inner));
    sha256_memzero(&ctx, sizeof(ctx));
}

#endif
