#include <stdint.h>
#include <stddef.h>
#include "bf_msf_types.h"

static uint16_t rd16(const uint8_t *p) { return (uint16_t)(p[0] | ((uint16_t)p[1] << 8)); }
static uint32_t rd32(const uint8_t *p) {
    return (uint32_t)p[0] | ((uint32_t)p[1] << 8) | ((uint32_t)p[2] << 16) | ((uint32_t)p[3] << 24);
}
static uint64_t rd64(const uint8_t *p) { return (uint64_t)rd32(p) | ((uint64_t)rd32(p + 4) << 32); }
static int eq_sec(const uint8_t *n, const char *lit) {
    for (int i = 0; i < 8; ++i) { if (lit[i] == '\0') return n[i] == 0; if (n[i] != (uint8_t)lit[i]) return 0; }
    return 1;
}

int bf_pe64_parse_image(uintptr_t base, BfModuleTag tag, BfModuleRange *out) {
    if (!base || !out) return -1;
    const uint8_t *b = (const uint8_t *)base;
    if (rd16(b) != 0x5A4Du) return -1;
    uint32_t lfanew = rd32(b + 0x3C);
    if (lfanew > 0x100000u) return -1;
    const uint8_t *nt = b + lfanew;
    if (rd32(nt) != 0x00004550u) return -1;
    uint16_t nsec = rd16(nt + 6), opt_sz = rd16(nt + 20);
    if (opt_sz < 0x40u || rd16(nt + 24) != 0x020Bu) return -1;
    uint32_t img_sz = rd32(nt + 24 + 56);
    if (img_sz < lfanew + 24u + opt_sz + (uint32_t)nsec * 40u) return -1;
    for (size_t i = 0; i < sizeof(*out); ++i) ((uint8_t *)out)[i] = 0;
    out->tag = tag; out->base = base; out->image_size = img_sz;
    const uint8_t *sec = nt + 24 + opt_sz;
    for (uint16_t i = 0; i < nsec; ++i, sec += 40) {
        uint32_t vsz = rd32(sec + 8), rva = rd32(sec + 12), ch = rd32(sec + 36);
        const void *ptr = bf_module_rva_to_ptr(out, tag, rva, vsz);
        if (!ptr) continue;
        BfMemSpan sp = { (uintptr_t)ptr, vsz };
        if (eq_sec(sec, ".text") || (!out->text.size && (ch & 0x20000000u))) out->text = sp;
        else if (eq_sec(sec, ".rdata")) out->rdata = sp;
        else if (eq_sec(sec, ".data")) out->data = sp;
        else if (eq_sec(sec, ".pdata")) out->unwind = sp;
    }
    return 0;
}

int bf_pe64_find_func_start(const BfModuleRange *mod, BfModuleTag tag, uintptr_t va, uintptr_t *out_start) {
    if (!mod || !out_start || mod->tag != tag || !mod->unwind.size || va < mod->base || mod->image_size < 0x40u) return -1;
    const uint8_t *b = (const uint8_t *)mod->base;
    uint32_t lfanew = rd32(b + 0x3C);
    if (lfanew > mod->image_size - 24u || rd32(b + lfanew) != 0x00004550u) return -1;
    uint16_t mach = rd16(b + lfanew + 4u);
    size_t diff = (size_t)(va - mod->base);
    if (diff >= mod->image_size) return -1;
    uint32_t rva = (uint32_t)diff;
    const uint8_t *tbl = (const uint8_t *)mod->unwind.start;
    if (mach == 0x8664u) {
        size_t lo = 0, hi = mod->unwind.size / 12u;
        while (lo < hi) {
            size_t mid = lo + (hi - lo) / 2u;
            uint32_t beg = rd32(tbl + mid * 12u), end = rd32(tbl + mid * 12u + 4u);
            if (rva < beg) hi = mid;
            else if (rva >= end) lo = mid + 1u;
            else {
                const void *p = bf_module_rva_to_ptr(mod, tag, beg, 1);
                if (!p) return -1;
                *out_start = (uintptr_t)p;
                return 0;
            }
        }
        return -1;
    }
    if (mach == 0xAA64u) {
        size_t lo = 0, hi = mod->unwind.size / 8u;
        while (lo < hi) {
            size_t mid = lo + (hi - lo) / 2u;
            uint32_t beg = rd32(tbl + mid * 8u);
            if (beg <= rva) lo = mid + 1u; else hi = mid;
        }
        if (lo == 0) return -1;
        uint32_t beg = rd32(tbl + (lo - 1u) * 8u), uw = rd32(tbl + (lo - 1u) * 8u + 4u), flen = 0;
        if ((uw & 3u) != 0u) {
            flen = ((uw >> 2) & 0x7FFu) * 4u;
        } else {
            const uint8_t *xd = (const uint8_t *)bf_module_rva_to_ptr(mod, tag, uw, 4u);
            if (!xd) return -1;
            flen = (rd32(xd) & 0x3FFFFu) * 4u;
        }
        if (flen == 0u || (rva - beg) >= flen) return -1;
        const void *p = bf_module_rva_to_ptr(mod, tag, beg, 1);
        if (!p) return -1;
        *out_start = (uintptr_t)p;
        return 0;
    }
    return -1;
}

static uintptr_t find_td_in_span(BfMemSpan sp, const char *td_name, size_t nlen) {
    if (sp.size < 0x10u + nlen + 1u) return 0;
    const uint8_t *p = (const uint8_t *)sp.start;
    for (size_t i = 0x10u; i + nlen < sp.size; ++i) {
        size_t k = 0; while (k <= nlen && p[i + k] == (uint8_t)td_name[k]) ++k;
        if (k == nlen + 1) return sp.start + i - 0x10u;
    }
    return 0;
}

int bf_pe64_find_msvc_vtable(const BfModuleRange *mod, const char *td_name, uint32_t want_offset, uintptr_t *out_vt) {
    if (!mod || !td_name || !out_vt || mod->rdata.size < 32u) return -1;
    size_t nlen = 0; while (td_name[nlen]) ++nlen;
    uintptr_t td_va = find_td_in_span(mod->data, td_name, nlen);
    if (!td_va) td_va = find_td_in_span(mod->rdata, td_name, nlen);
    if (!td_va || td_va < mod->base || (size_t)(td_va - mod->base) + 0x10u > mod->image_size) return -1;
    const uint8_t *rd = (const uint8_t *)mod->rdata.start;
    uint32_t td_rva = (uint32_t)(td_va - mod->base);
    for (size_t i = 0; i + 24u <= mod->rdata.size; i += 4u) {
        uint32_t col_rva = (uint32_t)((mod->rdata.start + i) - mod->base);
        if (rd32(rd + i) == 1u && rd32(rd + i + 4u) == want_offset &&
            rd32(rd + i + 12u) == td_rva && rd32(rd + i + 20u) == col_rva) {
            uint64_t col_va = (uint64_t)(mod->rdata.start + i);
            for (size_t j = 0; j + 16u <= mod->rdata.size; j += 8u) {
                if (rd64(rd + j) == col_va) { *out_vt = mod->rdata.start + j + 8u; return 0; }
            }
        }
    }
    return -1;
}

#ifdef _WIN32
extern __declspec(dllimport) void *__stdcall GetModuleHandleW(const unsigned short *);
int bf_win_find_wrapper_module(const unsigned short *wname, BfModuleTag tag, BfModuleRange *out) {
    void *h = GetModuleHandleW(wname);
    return h ? bf_pe64_parse_image((uintptr_t)h, tag, out) : -1;
}
#endif
