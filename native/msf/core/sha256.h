/*
 * Pure open-source, zero-dependency RFC 6234 / FIPS 180-4 SHA-256
 * plus constant-time equality and hex decoding primitives.
 * Freestanding C11 compatible (no CRT required).
 */
#ifndef BF_MSF_SHA256_H
#define BF_MSF_SHA256_H

#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>

typedef struct sha256_ctx {
    uint32_t state[8];
    uint64_t total_len;
    uint8_t  buf[64];
    size_t   buf_len;
} sha256_ctx;

static inline uint32_t sha256_rotr32(uint32_t x, uint32_t n) {
    return (x >> n) | (x << (32u - n));
}

static inline void sha256_memzero(void *dst, size_t n) {
    volatile uint8_t *p = (volatile uint8_t *)dst;
    for (size_t i = 0; i < n; i++) p[i] = 0u;
}

static void sha256_compress(sha256_ctx *ctx, const uint8_t block[64]) {
    static const uint32_t k[64] = {
        0x428a2f98u, 0x71374491u, 0xb5c0fbcfu, 0xe9b5dba5u,
        0x3956c25bu, 0x59f111f1u, 0x923f82a4u, 0xab1c5ed5u,
        0xd807aa98u, 0x12835b01u, 0x243185beu, 0x550c7dc3u,
        0x72be5d74u, 0x80deb1feu, 0x9bdc06a7u, 0xc19bf174u,
        0xe49b69c1u, 0xefbe4786u, 0x0fc19dc6u, 0x240ca1ccu,
        0x2de92c6fu, 0x4a7484aau, 0x5cb0a9dcu, 0x76f988dau,
        0x983e5152u, 0xa831c66du, 0xb00327c8u, 0xbf597fc7u,
        0xc6e00bf3u, 0xd5a79147u, 0x06ca6351u, 0x14292967u,
        0x27b70a85u, 0x2e1b2138u, 0x4d2c6dfcu, 0x53380d13u,
        0x650a7354u, 0x766a0abbu, 0x81c2c92eu, 0x92722c85u,
        0xa2bfe8a1u, 0xa81a664bu, 0xc24b8b70u, 0xc76c51a3u,
        0xd192e819u, 0xd6990624u, 0xf40e3585u, 0x106aa070u,
        0x19a4c116u, 0x1e376c08u, 0x2748774cu, 0x34b0bcb5u,
        0x391c0cb3u, 0x4ed8aa4au, 0x5b9cca4fu, 0x682e6ff3u,
        0x748f82eeu, 0x78a5636fu, 0x84c87814u, 0x8cc70208u,
        0x90befffau, 0xa4506cebu, 0xbef9a3f7u, 0xc67178f2u
    };

    uint32_t w[64];
    for (size_t i = 0; i < 16u; i++) {
        size_t o = i * 4u;
        w[i] = ((uint32_t)block[o] << 24) |
               ((uint32_t)block[o + 1u] << 16) |
               ((uint32_t)block[o + 2u] << 8) |
               (uint32_t)block[o + 3u];
    }
    for (size_t i = 16u; i < 64u; i++) {
        uint32_t s0 = sha256_rotr32(w[i - 15u], 7u) ^ sha256_rotr32(w[i - 15u], 18u) ^ (w[i - 15u] >> 3);
        uint32_t s1 = sha256_rotr32(w[i - 2u], 17u) ^ sha256_rotr32(w[i - 2u], 19u) ^ (w[i - 2u] >> 10);
        w[i] = w[i - 16u] + s0 + w[i - 7u] + s1;
    }

    uint32_t a = ctx->state[0];
    uint32_t b = ctx->state[1];
    uint32_t c = ctx->state[2];
    uint32_t d = ctx->state[3];
    uint32_t e = ctx->state[4];
    uint32_t f = ctx->state[5];
    uint32_t g = ctx->state[6];
    uint32_t h = ctx->state[7];

    for (size_t i = 0; i < 64u; i++) {
        uint32_t ep1 = sha256_rotr32(e, 6u) ^ sha256_rotr32(e, 11u) ^ sha256_rotr32(e, 25u);
        uint32_t ch  = (e & f) ^ ((~e) & g);
        uint32_t t1  = h + ep1 + ch + k[i] + w[i];
        uint32_t ep0 = sha256_rotr32(a, 2u) ^ sha256_rotr32(a, 13u) ^ sha256_rotr32(a, 22u);
        uint32_t maj = (a & b) ^ (a & c) ^ (b & c);
        uint32_t t2  = ep0 + maj;

        h = g;
        g = f;
        f = e;
        e = d + t1;
        d = c;
        c = b;
        b = a;
        a = t1 + t2;
    }

    ctx->state[0] += a;
    ctx->state[1] += b;
    ctx->state[2] += c;
    ctx->state[3] += d;
    ctx->state[4] += e;
    ctx->state[5] += f;
    ctx->state[6] += g;
    ctx->state[7] += h;

    sha256_memzero(w, sizeof(w));
}

static void sha256_init(sha256_ctx *ctx) {
    ctx->state[0] = 0x6a09e667u;
    ctx->state[1] = 0xbb67ae85u;
    ctx->state[2] = 0x3c6ef372u;
    ctx->state[3] = 0xa54ff53au;
    ctx->state[4] = 0x510e527fu;
    ctx->state[5] = 0x9b05688cu;
    ctx->state[6] = 0x1f83d9abu;
    ctx->state[7] = 0x5be0cd19u;
    ctx->total_len = 0u;
    ctx->buf_len = 0u;
    sha256_memzero(ctx->buf, sizeof(ctx->buf));
}

static void sha256_update(sha256_ctx *ctx, const uint8_t *data, size_t len) {
    if (!ctx || !data || len == 0u) return;
    ctx->total_len += (uint64_t)len;
    size_t off = 0u;

    if (ctx->buf_len > 0u) {
        size_t need = 64u - ctx->buf_len;
        size_t take = (len < need) ? len : need;
        for (size_t i = 0; i < take; i++) ctx->buf[ctx->buf_len + i] = data[i];
        ctx->buf_len += take;
        off += take;
        if (ctx->buf_len == 64u) {
            sha256_compress(ctx, ctx->buf);
            ctx->buf_len = 0u;
        }
    }

    while (off + 64u <= len) {
        sha256_compress(ctx, data + off);
        off += 64u;
    }

    while (off < len) {
        ctx->buf[ctx->buf_len++] = data[off++];
    }
}

static void sha256_final(sha256_ctx *ctx, uint8_t out[32]) {
    uint64_t total_bits = ctx->total_len * 8ULL;
    ctx->buf[ctx->buf_len++] = 0x80u;
    if (ctx->buf_len > 56u) {
        while (ctx->buf_len < 64u) ctx->buf[ctx->buf_len++] = 0u;
        sha256_compress(ctx, ctx->buf);
        ctx->buf_len = 0u;
    }
    while (ctx->buf_len < 56u) ctx->buf[ctx->buf_len++] = 0u;
    for (int i = 0; i < 8; i++) {
        ctx->buf[56 + i] = (uint8_t)(total_bits >> ((7 - i) * 8));
    }
    sha256_compress(ctx, ctx->buf);

    for (size_t i = 0; i < 8u; i++) {
        out[i * 4u]      = (uint8_t)(ctx->state[i] >> 24);
        out[i * 4u + 1u] = (uint8_t)(ctx->state[i] >> 16);
        out[i * 4u + 2u] = (uint8_t)(ctx->state[i] >> 8);
        out[i * 4u + 3u] = (uint8_t)(ctx->state[i]);
    }
    sha256_memzero(ctx, sizeof(*ctx));
}

static int hex_nibble(char c) {
    if (c >= '0' && c <= '9') return (int)(c - '0');
    if (c >= 'a' && c <= 'f') return (int)(c - 'a' + 10);
    if (c >= 'A' && c <= 'F') return (int)(c - 'A' + 10);
    return -1;
}

static bool hex_decode(const char *hex, uint8_t *out, size_t out_len) {
    if (!hex || (out_len > 0u && !out)) return false;
    for (size_t i = 0; i < out_len; i++) {
        int hi = hex_nibble(hex[i * 2u]);
        if (hi < 0) return false;
        int lo = hex_nibble(hex[i * 2u + 1u]);
        if (lo < 0) return false;
        out[i] = (uint8_t)((hi << 4) | lo);
    }
    return hex[out_len * 2u] == '\0';
}

static bool ct_eq(const uint8_t *a, const uint8_t *b, size_t n) {
    if (n > 0u && (!a || !b)) return false;
    volatile uint8_t diff = 0u;
    for (size_t i = 0; i < n; i++) {
        diff |= (uint8_t)(a[i] ^ b[i]);
    }
    return diff == 0u;
}

#endif
