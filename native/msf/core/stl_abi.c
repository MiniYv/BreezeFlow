#include "bf_msf_adapter.h"

#define BF_STL_MAX_CAP (256u * 1024u * 1024u)

static bool read_u64(const BfMsfPlatform *plat, uintptr_t addr, uint64_t *out) {
    return plat && plat->read_safe && addr >= 0x1000u && plat->read_safe(plat->ctx, addr, out, sizeof(*out));
}

static bool msvc_read_string(const BfMsfPlatform *plat, uintptr_t obj, size_t max_len, BfBytesView *out) {
    if (!out) return false;
    uint64_t w0 = 0, sz = 0, res = 0;
    if (!read_u64(plat, obj, &w0) || !read_u64(plat, obj + 0x10u, &sz) || !read_u64(plat, obj + 0x18u, &res)) return false;
    if (sz > max_len || sz > res || res > BF_STL_MAX_CAP) return false;
    uintptr_t ptr = (res < 16u) ? obj : (uintptr_t)w0;
    if (sz > 0u && ptr < 0x1000u) return false;
    out->ptr = ptr;
    out->len = (size_t)sz;
    return true;
}

static bool libstdcxx_read_string(const BfMsfPlatform *plat, uintptr_t obj, size_t max_len, BfBytesView *out) {
    if (!out) return false;
    uint64_t mp = 0, len = 0, cap = 0;
    if (!read_u64(plat, obj, &mp) || !read_u64(plat, obj + 0x08u, &len)) return false;
    if (len > max_len) return false;
    uintptr_t ptr = (uintptr_t)mp;
    if (ptr == obj + 0x10u) {
        if (len > 15u) return false;
    } else {
        if (ptr < 0x1000u || !read_u64(plat, obj + 0x10u, &cap)) return false;
        if (len > cap || cap > BF_STL_MAX_CAP) return false;
    }
    out->ptr = ptr;
    out->len = (size_t)len;
    return true;
}

static bool libcxx_read_string(const BfMsfPlatform *plat, uintptr_t obj, size_t max_len, BfBytesView *out) {
    if (!out) return false;
    uint64_t w0 = 0;
    if (!read_u64(plat, obj, &w0)) return false;
    if ((w0 & 1u) == 0u) {
        size_t len = (size_t)((w0 & 0xFFu) >> 1);
        if (len > 22u || len > max_len) return false;
        out->ptr = obj + 1u;
        out->len = len;
        return true;
    }
    uint64_t cap = w0 & ~1ULL, len = 0, ptr = 0;
    if (!read_u64(plat, obj + 0x08u, &len) || !read_u64(plat, obj + 0x10u, &ptr)) return false;
    if (cap > BF_STL_MAX_CAP || len > cap || len > max_len) return false;
    if (len > 0u && ptr < 0x1000u) return false;
    out->ptr = (uintptr_t)ptr;
    out->len = (size_t)len;
    return true;
}

static bool common_read_vector(const BfMsfPlatform *plat, uintptr_t obj, size_t max_len, BfBytesView *out) {
    if (!out) return false;
    uint64_t beg = 0, end = 0, cap_end = 0;
    if (!read_u64(plat, obj, &beg) || !read_u64(plat, obj + 0x08u, &end) || !read_u64(plat, obj + 0x10u, &cap_end)) return false;
    if (beg == 0u && end == 0u && cap_end == 0u) { out->ptr = 0u; out->len = 0u; return true; }
    if (beg < 0x1000u || end < beg || cap_end < end) return false;
    uint64_t len = end - beg, cap = cap_end - beg;
    if (len > max_len || cap > BF_STL_MAX_CAP) return false;
    out->ptr = (uintptr_t)beg;
    out->len = (size_t)len;
    return true;
}

static const BfStlOps g_stl_msvc      = { BF_STL_MSVC,      msvc_read_string,      common_read_vector };
static const BfStlOps g_stl_libstdcxx = { BF_STL_LIBSTDCXX, libstdcxx_read_string, common_read_vector };
static const BfStlOps g_stl_libcxx    = { BF_STL_LIBCXX,    libcxx_read_string,    common_read_vector };

const BfStlOps *bf_stl_ops_default(void) {
#ifdef _WIN32
    return &g_stl_msvc;
#else
    return &g_stl_libcxx;
#endif
}

const BfStlOps *bf_stl_ops_get(BfStlAbiKind kind) {
    if (kind == BF_STL_MSVC) return &g_stl_msvc;
    if (kind == BF_STL_LIBSTDCXX) return &g_stl_libstdcxx;
    if (kind == BF_STL_LIBCXX) return &g_stl_libcxx;
    return bf_stl_ops_default();
}

size_t bf_stl_string_size(BfStlAbiKind kind) {
    BfStlAbiKind k = (kind == BF_STL_UNKNOWN) ? bf_stl_ops_default()->kind : kind;
    return (k == BF_STL_LIBCXX) ? 24u : 32u;
}

bool bf_stl_is_valid_ascii_cmd(const char *s, size_t len) {
    if (!s || len == 0u || len > 4096u) return false;
    for (size_t i = 0; i < len; i++) {
        unsigned char c = (unsigned char)s[i];
        bool ok = (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') ||
                  (c >= '0' && c <= '9') || c == '.' || c == '_' || c == ':' || c == '-';
        if (!ok) return false;
    }
    return true;
}

bool bf_stl_read_ascii_cmd(const BfMsfPlatform *plat, BfStlAbiKind kind,
                           uintptr_t obj_addr, char *out, size_t cap, uint32_t *out_len) {
    if (!plat || !plat->read_safe || !out || cap < 2u) return false;
    const BfStlOps *ops = bf_stl_ops_get(kind);
    BfBytesView v = { 0u, 0u };
    if (!ops->read_string(plat, obj_addr, cap - 1u, &v) || v.len == 0u || v.len >= cap) return false;
    if (!plat->read_safe(plat->ctx, v.ptr, out, v.len)) return false;
    out[v.len] = '\0';
    if (!bf_stl_is_valid_ascii_cmd(out, v.len)) { out[0] = '\0'; return false; }
    if (out_len) *out_len = (uint32_t)v.len;
    return true;
}
