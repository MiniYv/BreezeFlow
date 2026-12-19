#ifndef BF_MSF_TEST_COMMON_H
#define BF_MSF_TEST_COMMON_H

#include "bf_msf_types.h"
#include "bf_msf_platform.h"

static int g_test_failures = 0;
static int g_test_count = 0;

#ifdef BF_MSF_NO_CRT
extern void *__stdcall GetStdHandle(uint32_t n);
extern int   __stdcall WriteFile(void *h, const void *buf, uint32_t len, uint32_t *wr, void *ov);
extern void  __stdcall ExitProcess(uint32_t code);
extern void *__stdcall GetProcessHeap(void);
extern void *__stdcall HeapAlloc(void *h, uint32_t flags, size_t bytes);
extern int   __stdcall HeapFree(void *h, uint32_t flags, void *mem);

static void test_puts(const char *s) {
    uint32_t wr = 0;
    WriteFile(GetStdHandle(0xFFFFFFF5u), s, (uint32_t)bf_strlen(s), &wr, NULL);
}
static void test_put_i64(int64_t v) {
    char buf[32]; int i = 31; buf[i] = 0;
    uint64_t u = (v < 0) ? (uint64_t)(-(v + 1)) + 1u : (uint64_t)v;
    if (u == 0) buf[--i] = '0';
    while (u > 0) { buf[--i] = (char)('0' + (u % 10u)); u /= 10u; }
    if (v < 0) buf[--i] = '-';
    test_puts(&buf[i]);
}
static void *test_alloc(void *c, size_t n) { (void)c; return HeapAlloc(GetProcessHeap(), 8u, n ? n : 1u); }
static void  test_free(void *c, void *p)   { (void)c; if (p) HeapFree(GetProcessHeap(), 0u, p); }
#define BF_TEST_MAIN(fn) void bf_test_win_entry(void) { fn(); test_puts(g_test_failures ? "FAIL\n" : "PASS\n"); ExitProcess(g_test_failures ? 1u : 0u); }
#else
#include <stdio.h>
#include <stdlib.h>
static void test_puts(const char *s) { fputs(s, stdout); }
static void test_put_i64(int64_t v)  { printf("%lld", (long long)v); }
static void *test_alloc(void *c, size_t n) { (void)c; return calloc(1u, n ? n : 1u); }
static void  test_free(void *c, void *p)   { (void)c; free(p); }
#define BF_TEST_MAIN(fn) int main(void) { fn(); printf("%s (%d assertions, %d failed)\n", g_test_failures ? "FAIL" : "PASS", g_test_count, g_test_failures); return g_test_failures ? 1 : 0; }
#endif

#define ASSERT_TRUE(cond) do { g_test_count++; if (!(cond)) { \
    test_puts("ASSERT FAILED: " #cond " @ line "); test_put_i64(__LINE__); test_puts("\n"); \
    g_test_failures++; return; } } while (0)
#define ASSERT_EQ(a, b) do { int64_t _a = (int64_t)(a), _b = (int64_t)(b); g_test_count++; \
    if (_a != _b) { test_puts("ASSERT_EQ FAILED: " #a "="); test_put_i64(_a); \
    test_puts(" != " #b "="); test_put_i64(_b); test_puts(" @ line "); test_put_i64(__LINE__); \
    test_puts("\n"); g_test_failures++; return; } } while (0)

static bool test_read_safe_direct(void *c, uintptr_t addr, void *dst, size_t len) {
    (void)c;
    if (addr < 0x1000u) return false;
    bf_memcpy(dst, (const void *)addr, len);
    return true;
}

static uint32_t g_test_rng_state = 0x12345678u;
static int test_random_bytes(void *c, uint8_t *out, size_t len) {
    (void)c;
    for (size_t i = 0; i < len; i++) {
        uint32_t x = g_test_rng_state;
        x ^= x << 13; x ^= x >> 17; x ^= x << 5;
        g_test_rng_state = x;
        out[i] = (uint8_t)(x & 0xFFu);
    }
    return 0;
}

#endif
