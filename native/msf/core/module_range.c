#include "bf_msf_types.h"

bool bf_span_contains(BfMemSpan span, uintptr_t addr, size_t len) {
    if (span.size == 0u || addr < span.start) return false;
    uintptr_t off = addr - span.start;
    if (off > span.size) return false;
    return len <= span.size - (size_t)off;
}

const void *bf_module_rva_to_ptr(const BfModuleRange *mod, BfModuleTag expected_tag,
                                 uint32_t rva, size_t access_len) {
    if (!mod || mod->tag == BF_MOD_INVALID || mod->tag != expected_tag) return NULL;
    if (mod->base == 0u || mod->image_size == 0u) return NULL;
    size_t r = (size_t)rva;
    if (r > mod->image_size || access_len > mod->image_size - r) return NULL;
    if (mod->base > UINTPTR_MAX - r) return NULL;
    return (const void *)(mod->base + r);
}
