#ifndef _GNU_SOURCE
#define _GNU_SOURCE
#endif
#include <stdint.h>
#include <stddef.h>
#include "bf_msf_types.h"

static uint32_t rd32(const uint8_t *p) {
    return (uint32_t)p[0] | ((uint32_t)p[1] << 8) | ((uint32_t)p[2] << 16) | ((uint32_t)p[3] << 24);
}
static int32_t rdi32(const uint8_t *p) { return (int32_t)rd32(p); }
static uint64_t rd64(const uint8_t *p) { return (uint64_t)rd32(p) | ((uint64_t)rd32(p + 4) << 32); }

static int decode_eh_ptr(const uint8_t *p, uint8_t enc, uintptr_t datarel_base, uintptr_t *out, size_t *step) {
    if (enc == 0x1Bu || enc == 0x3Bu) { /* pcrel|sdata4 / datarel|sdata4 */
        uintptr_t ref = (enc == 0x1Bu) ? (uintptr_t)p : datarel_base;
        *out = (uintptr_t)((intptr_t)ref + (intptr_t)rdi32(p));
        *step = 4u; return 0;
    }
    if (enc == 0x03u) { *out = rd32(p); *step = 4u; return 0; }
    return -1;
}

static int scan_eh_frame_linear(const BfModuleRange *mod, uintptr_t eh_va, uintptr_t va, uintptr_t *out_start) {
    if (eh_va < mod->base || (size_t)(eh_va - mod->base) >= mod->image_size) return -1;
    size_t limit = mod->image_size - (size_t)(eh_va - mod->base), off = 0;
    const uint8_t *p = (const uint8_t *)eh_va;
    while (off + 4u <= limit) {
        uint32_t len = rd32(p + off);
        if (len == 0u || len > limit - off - 4u) break;
        if (len >= 12u && rd32(p + off + 4u) != 0u) {
            uintptr_t pc_beg = (uintptr_t)((intptr_t)(eh_va + off + 8u) + (intptr_t)rdi32(p + off + 8u));
            uint32_t pc_rng = rd32(p + off + 12u);
            if (va >= pc_beg && (uintptr_t)(va - pc_beg) < pc_rng) { *out_start = pc_beg; return 0; }
        }
        off += 4u + len;
    }
    return -1;
}

int bf_elf64_find_func_start(const BfModuleRange *mod, BfModuleTag tag, uintptr_t va, uintptr_t *out_start) {
    if (!mod || !out_start || mod->tag != tag || mod->unwind.size < 12u) return -1;
    const uint8_t *h = (const uint8_t *)mod->unwind.start;
    if (h[0] != 1u) return scan_eh_frame_linear(mod, mod->unwind.start, va, out_start);
    uintptr_t eh_ptr = 0, cnt = 0; size_t st1 = 0, st2 = 0;
    if (decode_eh_ptr(h + 4, h[1], mod->unwind.start, &eh_ptr, &st1) != 0) return -1;
    if (h[3] != 0x3Bu || decode_eh_ptr(h + 4 + st1, h[2], mod->unwind.start, &cnt, &st2) != 0 ||
        cnt == 0 || cnt > (mod->unwind.size - (4u + st1 + st2)) / 8u) {
        return scan_eh_frame_linear(mod, eh_ptr, va, out_start);
    }
    const uint8_t *tbl = h + 4u + st1 + st2;
    size_t lo = 0, hi = (size_t)cnt;
    while (lo < hi) {
        size_t mid = lo + (hi - lo) / 2u;
        uintptr_t loc = (uintptr_t)((intptr_t)mod->unwind.start + (intptr_t)rdi32(tbl + mid * 8u));
        if (loc <= va) lo = mid + 1u; else hi = mid;
    }
    if (lo == 0) return -1;
    uintptr_t fde_va = (uintptr_t)((intptr_t)mod->unwind.start + (intptr_t)rdi32(tbl + (lo - 1u) * 8u + 4u));
    if (fde_va < mod->base || (size_t)(fde_va - mod->base) + 16u > mod->image_size) return -1;
    const uint8_t *fde = (const uint8_t *)fde_va;
    if (rd32(fde) < 12u || rd32(fde + 4) == 0u) return -1; /* skip CIE */
    uintptr_t pc_beg = (uintptr_t)((intptr_t)(fde_va + 8u) + (intptr_t)rdi32(fde + 8u));
    uint32_t pc_range = rd32(fde + 12u);
    if (va < pc_beg || (uintptr_t)(va - pc_beg) >= pc_range) return -1;
    *out_start = pc_beg;
    return 0;
}

int bf_elf64_find_itanium_vtable(const BfModuleRange *mod, const char *ti_name, intptr_t want_offset_to_top, uintptr_t *out_vt) {
    if (!mod || !ti_name || !out_vt || !mod->rdata.size || mod->relro.size < 24u) return -1;
    size_t nlen = 0; while (ti_name[nlen]) ++nlen;
    const uint8_t *rd = (const uint8_t *)mod->rdata.start;
    uintptr_t name_va = 0;
    for (size_t i = 0; i + nlen < mod->rdata.size; ++i) {
        size_t k = 0; while (k <= nlen && rd[i + k] == (uint8_t)ti_name[k]) ++k;
        if (k == nlen + 1) { name_va = mod->rdata.start + i; break; }
    }
    if (!name_va) return -1;
    const uint8_t *rr = (const uint8_t *)mod->relro.start;
    uintptr_t ti_va = 0;
    for (size_t i = 8u; i + 8u <= mod->relro.size; i += 8u) {
        if (rd64(rr + i) == (uint64_t)name_va) { ti_va = mod->relro.start + i - 8u; break; }
    }
    if (!ti_va) return -1;
    for (size_t i = 8u; i + 16u <= mod->relro.size; i += 8u) {
        if (rd64(rr + i) == (uint64_t)ti_va && (int64_t)rd64(rr + i - 8u) == (int64_t)want_offset_to_top) {
            *out_vt = mod->relro.start + i + 8u;
            return 0;
        }
    }
    return -1;
}

#ifdef __linux__
#include <link.h>
#include <string.h>
typedef struct { const char *base_name; BfModuleTag tag; BfModuleRange *out; int found; } ElfFindCtx;
static int on_phdr(struct dl_phdr_info *info, size_t sz, void *data) {
    (void)sz;
    ElfFindCtx *c = (ElfFindCtx *)data;
    const char *sl = strrchr(info->dlpi_name, '/');
    const char *bn = sl ? sl + 1 : info->dlpi_name;
    if (strcmp(bn, c->base_name) != 0) return 0;
    memset(c->out, 0, sizeof(*c->out));
    c->out->tag = c->tag; c->out->base = (uintptr_t)info->dlpi_addr;
    uintptr_t max_end = c->out->base;
    uintptr_t first_rw_va = 0u, non_relro_rw_va = 0u;
    size_t first_rw_sz = 0u, non_relro_rw_sz = 0u;
    for (ElfW(Half) i = 0; i < info->dlpi_phnum; ++i) {
        const ElfW(Phdr) *ph = &info->dlpi_phdr[i];
        uintptr_t va = (uintptr_t)info->dlpi_addr + (uintptr_t)ph->p_vaddr;
        if (ph->p_type == PT_GNU_RELRO) {
            c->out->relro.start = va; c->out->relro.size = ph->p_memsz;
        } else if (ph->p_type == PT_GNU_EH_FRAME) {
            c->out->unwind.start = va; c->out->unwind.size = ph->p_memsz;
        }
    }
    for (ElfW(Half) i = 0; i < info->dlpi_phnum; ++i) {
        const ElfW(Phdr) *ph = &info->dlpi_phdr[i];
        uintptr_t va = (uintptr_t)info->dlpi_addr + (uintptr_t)ph->p_vaddr;
        if (ph->p_type == PT_LOAD) {
            if (va + ph->p_memsz > max_end) max_end = va + ph->p_memsz;
            if ((ph->p_flags & PF_X) && !c->out->text.size) { c->out->text.start = va; c->out->text.size = ph->p_memsz; }
            else if ((ph->p_flags == PF_R) && !c->out->rdata.size) { c->out->rdata.start = va; c->out->rdata.size = ph->p_memsz; }
            else if (ph->p_flags & PF_W) {
                if (!first_rw_sz) { first_rw_va = va; first_rw_sz = ph->p_memsz; }
                /* Modern lld/clang splits RW into RELRO PT_LOAD + .data/.bss PT_LOAD. */
                if (!(c->out->relro.size && va >= c->out->relro.start && va < c->out->relro.start + c->out->relro.size)) {
                    non_relro_rw_va = va; non_relro_rw_sz = ph->p_memsz;
                }
            }
        }
    }
    if (non_relro_rw_sz) { c->out->data.start = non_relro_rw_va; c->out->data.size = non_relro_rw_sz; }
    else if (first_rw_sz) { c->out->data.start = first_rw_va; c->out->data.size = first_rw_sz; }
    c->out->image_size = (size_t)(max_end - c->out->base);
    c->found = 1;
    return 1;
}
int bf_linux_find_wrapper_module(const char *basename, BfModuleTag tag, BfModuleRange *out) {
    ElfFindCtx ctx = { basename, tag, out, 0 };
    dl_iterate_phdr(on_phdr, &ctx);
    return ctx.found ? 0 : -1;
}
#endif
