#include "bf_msf_adapter.h"
#if defined(_M_X64) || defined(__x86_64__)
#include "hde64/hde64.h"
#endif

static uint32_t rd_le32(const uint8_t *p) {
    uint32_t v = 0;
    for (int i = 0; i < 4; i++) v |= ((uint32_t)p[i] << (i * 8));
    return v;
}

static int64_t sext21(uint32_t v) {
    uint32_t m = 1u << 20;
    return (int64_t)(int32_t)((v ^ m) - m);
}

static void copy_str_cap(char *dst, size_t cap, const char *src) {
    if (!dst || cap == 0u) return;
    if (!src) { dst[0] = '\0'; return; }
    size_t n = bf_strlen(src);
    if (n >= cap) n = cap - 1u;
    bf_memcpy(dst, src, n);
    dst[n] = '\0';
}

void bf_adapter_cfg_init_default(BfAdapterCompatCfg *cfg) {
    if (!cfg) return;
    bf_memzero(cfg, sizeof(*cfg));
#ifdef _WIN32
    copy_str_cap(cfg->rtti_legacy, sizeof(cfg->rtti_legacy), ".?AVMSFService@nt@@");
    copy_str_cap(cfg->rtti_core, sizeof(cfg->rtti_core), ".?AVMSFCoreService@nt@@");
#else
    copy_str_cap(cfg->rtti_legacy, sizeof(cfg->rtti_legacy), "N2nt10MSFServiceE");
    copy_str_cap(cfg->rtti_core, sizeof(cfg->rtti_core), "N2nt14MSFCoreServiceE");
#endif
    cfg->recv_layout_hint = BF_LAYOUT_AUTO;
    cfg->legacy_recv_layout_hint = BF_LAYOUT_AUTO;
}

void bf_adapter_runtime_init(BfAdapterRuntime *rt, const BfMsfPlatform *plat,
                             const BfBinaryInspectOps *inspect, const BfAdapterCompatCfg *cfg) {
    if (!rt) return;
    bf_memzero(rt, sizeof(*rt));
    rt->plat = plat;
    rt->inspect = inspect;
    rt->recv_layout_idx = BF_LAYOUT_AUTO;
    rt->syms.legacy_send_vt_slot = -1;
    rt->syms.core_send_vt_slot = -1;
    rt->last_reason = "initializing";
    if (cfg) rt->cfg = *cfg;
    else bf_adapter_cfg_init_default(&rt->cfg);
    if (rt->cfg.rtti_legacy[0] == '\0' || rt->cfg.rtti_core[0] == '\0') {
        BfAdapterCompatCfg def;
        bf_adapter_cfg_init_default(&def);
        if (rt->cfg.rtti_legacy[0] == '\0') copy_str_cap(rt->cfg.rtti_legacy, sizeof(rt->cfg.rtti_legacy), def.rtti_legacy);
        if (rt->cfg.rtti_core[0] == '\0') copy_str_cap(rt->cfg.rtti_core, sizeof(rt->cfg.rtti_core), def.rtti_core);
    }
}

static bool find_unique_rdata_string(const BfModuleRange *mod, const char *needle, uintptr_t *out_va) {
    if (!mod || mod->tag != BF_MOD_WRAPPER_NODE || !needle || !needle[0] || !out_va) return false;
    if (mod->rdata.size == 0u || mod->rdata.start < mod->base) return false;
    size_t nlen = bf_strlen(needle);
    if (nlen + 1u > mod->rdata.size) return false;
    uint32_t rdata_rva = (uint32_t)(mod->rdata.start - mod->base);
    const uint8_t *base_ptr = (const uint8_t *)bf_module_rva_to_ptr(mod, BF_MOD_WRAPPER_NODE, rdata_rva, mod->rdata.size);
    if (!base_ptr) return false;

    size_t hits = 0;
    uintptr_t found = 0;
    for (size_t i = 0; i + nlen < mod->rdata.size; i++) {
        if ((i == 0u || base_ptr[i - 1u] == 0u) &&
            base_ptr[i] == (uint8_t)needle[0] &&
            bf_memcmp(base_ptr + i, needle, nlen) == 0 &&
            base_ptr[i + nlen] == 0u) {
            found = mod->rdata.start + i;
            hits++;
            if (hits > 1u) return false;
        }
    }
    if (hits == 1u) { *out_va = found; return true; }
    return false;
}

int bf_discovery_find_string_ref_x64(const BfModuleRange *mod, uintptr_t str_va,
                                     uintptr_t *out_refs, size_t max_refs, size_t *out_count) {
    if (out_count) *out_count = 0u;
    if (!mod || mod->tag != BF_MOD_WRAPPER_NODE || !out_refs || max_refs == 0u || !out_count) return BF_ERR_INVALID_ARG;
#if defined(_M_X64) || defined(__x86_64__)
    if (mod->text.size == 0u || mod->text.start < mod->base) return BF_ERR_NOT_FOUND;
    uint32_t text_rva = (uint32_t)(mod->text.start - mod->base);
    const uint8_t *code = (const uint8_t *)bf_module_rva_to_ptr(mod, BF_MOD_WRAPPER_NODE, text_rva, mod->text.size);
    if (!code) return BF_ERR_INVALID_ARG;

    size_t cnt = 0;
    size_t i = 0;
    while (i < mod->text.size) {
        hde64s hs;
        unsigned int len = hde64_disasm(code + i, &hs);
        if (len == 0u || (hs.flags & F_ERROR) != 0u || i + len > mod->text.size) { i++; continue; }
        if (hs.opcode == 0x8Du && (hs.flags & F_MODRM) != 0u && hs.modrm_mod == 0u && hs.modrm_rm == 5u) {
            int64_t next_rip = (int64_t)(mod->text.start + i + len);
            int64_t target = next_rip + (int32_t)hs.disp.disp32;
            if ((uintptr_t)target == str_va) {
                if (cnt < max_refs) out_refs[cnt++] = mod->text.start + i;
            }
        }
        i += len;
    }
    *out_count = cnt;
    return (cnt > 0u) ? BF_OK : BF_ERR_NOT_FOUND;
#else
    (void)str_va;
    return BF_ERR_HOOK_UNSUPPORTED_INSN;
#endif
}

static bool arm64_insn_ends_or_clobbers(uint32_t w, uint32_t xd) {
    if ((w & 0xFC000000u) == 0x14000000u || (w & 0xFC000000u) == 0x94000000u) return true;
    if ((w & 0xFE1FFC1Fu) == 0xD61F0000u || w == 0xD65F03C0u) return true;
    if ((w & 0xFF000000u) == 0xD5000000u) return false;
    uint32_t rd = w & 0x1Fu;
    if ((w & 0x1C000000u) == 0x10000000u && rd == xd) return true;
    if ((w & 0x0E000000u) == 0x0A000000u && rd == xd) return true;
    if ((w & 0x0A000000u) == 0x08000000u && (w & 0x00400000u) != 0u) {
        if (rd == xd) return true;
        if ((w & 0x3A000000u) == 0x28000000u && ((w >> 10) & 0x1Fu) == xd) return true;
    }
    if ((w & 0x3B000000u) == 0x18000000u && rd == xd) return true;
    return false;
}

int bf_discovery_find_string_ref_arm64(const BfModuleRange *mod, uintptr_t str_va,
                                       uintptr_t *out_refs, size_t max_refs, size_t *out_count) {
    if (out_count) *out_count = 0u;
    if (!mod || mod->tag != BF_MOD_WRAPPER_NODE || !out_refs || max_refs == 0u || !out_count) return BF_ERR_INVALID_ARG;
    if (mod->text.size < 8u || mod->text.start < mod->base) return BF_ERR_NOT_FOUND;
    uint32_t text_rva = (uint32_t)(mod->text.start - mod->base);
    const uint8_t *code = (const uint8_t *)bf_module_rva_to_ptr(mod, BF_MOD_WRAPPER_NODE, text_rva, mod->text.size);
    if (!code) return BF_ERR_INVALID_ARG;

    size_t cnt = 0;
    for (size_t i = 0; i + 4u <= mod->text.size; i += 4u) {
        uint32_t insn = rd_le32(code + i);
        if ((insn & 0x9F000000u) != 0x90000000u) continue; /* ADRP */
        uint32_t xd = insn & 0x1Fu;
        if (xd == 31u) continue;
        uint32_t imm = (((insn >> 5) & 0x7FFFFu) << 2) | ((insn >> 29) & 3u);
        uint64_t adrp_va = (uint64_t)(mod->text.start + i);
        uint64_t page = (uint64_t)((int64_t)(adrp_va & ~0xFFFULL) + (sext21(imm) << 12));

        for (size_t k = 1u; k <= 8u && i + k * 4u + 4u <= mod->text.size; k++) {
            uint32_t w = rd_le32(code + i + k * 4u);
            if ((w & 0xFFC00000u) == 0x91000000u) { /* ADD Xn, Xd, #imm12 */
                uint32_t rn = (w >> 5) & 0x1Fu;
                if (rn == xd) {
                    uint32_t imm12 = (w >> 10) & 0xFFFu;
                    if ((uintptr_t)(page + imm12) == str_va) {
                        if (cnt < max_refs) out_refs[cnt++] = (uintptr_t)adrp_va;
                        break;
                    }
                }
            }
            if (arm64_insn_ends_or_clobbers(w, xd)) break;
        }
    }
    *out_count = cnt;
    return (cnt > 0u) ? BF_OK : BF_ERR_NOT_FOUND;
}

int bf_discovery_find_string_ref(const BfModuleRange *mod, uintptr_t str_va,
                                 uintptr_t *out_refs, size_t max_refs, size_t *out_count) {
#if defined(_M_ARM64) || defined(__aarch64__)
    return bf_discovery_find_string_ref_arm64(mod, str_va, out_refs, max_refs, out_count);
#else
    return bf_discovery_find_string_ref_x64(mod, str_va, out_refs, max_refs, out_count);
#endif
}

static size_t collect_funcs_for_anchor(const BfBinaryInspectOps *inspect, const BfModuleRange *mod,
                                       const char *anchor, uintptr_t *out_fns, size_t max_fns) {
    if (!inspect || !inspect->find_func_start || !anchor || !anchor[0]) return 0u;
    uintptr_t str_va = 0;
    if (!find_unique_rdata_string(mod, anchor, &str_va)) return 0u;
    uintptr_t refs[16];
    size_t rcnt = 0;
    if (bf_discovery_find_string_ref(mod, str_va, refs, 16u, &rcnt) != BF_OK) return 0u;
    size_t fcnt = 0;
    for (size_t i = 0; i < rcnt; i++) {
        uintptr_t fn = 0;
        if (inspect->find_func_start(mod, BF_MOD_WRAPPER_NODE, refs[i], &fn) != 0 || fn == 0u) continue;
        bool dup = false;
        for (size_t j = 0; j < fcnt; j++) { if (out_fns[j] == fn) { dup = true; break; } }
        if (!dup && fcnt < max_fns) out_fns[fcnt++] = fn;
    }
    return fcnt;
}

static uintptr_t resolve_unique_anchor_fn(const BfBinaryInspectOps *inspect, const BfModuleRange *mod,
                                          const char *primary, const char *alt) {
    uintptr_t f1[16];
    size_t n1 = collect_funcs_for_anchor(inspect, mod, primary, f1, 16u);
    if (n1 == 1u) return f1[0];
    if (n1 == 0u || !alt || !alt[0]) return 0u;
    uintptr_t f2[16];
    size_t n2 = collect_funcs_for_anchor(inspect, mod, alt, f2, 16u);
    uintptr_t match = 0;
    size_t mcnt = 0;
    for (size_t i = 0; i < n1; i++) {
        for (size_t j = 0; j < n2; j++) {
            if (f1[i] == f2[j]) { match = f1[i]; mcnt++; }
        }
    }
    return (mcnt == 1u) ? match : 0u;
}

#define BF_VT_SCAN_MAX_SLOTS 64

static int32_t find_vtable_slot(const BfMsfPlatform *plat, uintptr_t vt, uintptr_t target_fn) {
    if (!plat || !plat->read_safe || vt == 0u || target_fn == 0u) return -1;
    for (int32_t slot = 0; slot < BF_VT_SCAN_MAX_SLOTS; slot++) {
        uintptr_t off = (uintptr_t)slot * sizeof(uintptr_t);
        if (off > UINTPTR_MAX - sizeof(uintptr_t) || vt > UINTPTR_MAX - off - sizeof(uintptr_t)) break;
        uintptr_t fn = 0;
        if (!plat->read_safe(plat->ctx, vt + off, &fn, sizeof(fn))) break;
        if (fn == target_fn) return slot;
    }
    return -1;
}

static bool fn_calls_target_direct(const BfMsfPlatform *plat, uintptr_t fn, uintptr_t target) {
    if (!plat || !plat->read_safe || fn < 0x1000u || target < 0x1000u) return false;
    uint8_t code[128];
    size_t avail = 0u;
    for (size_t chunk = sizeof(code); chunk >= 16u; chunk >>= 1) {
        if (plat->read_safe(plat->ctx, fn, code, chunk)) { avail = chunk; break; }
    }
    if (avail < 5u) return false;
#if defined(_M_X64) || defined(__x86_64__)
    size_t off = 0u;
    while (off < avail) {
        if (code[off] == 0xCCu || code[off] == 0xC3u || code[off] == 0xC2u) break;
        hde64s hs;
        unsigned int len = hde64_disasm(code + off, &hs);
        if (len == 0u || (hs.flags & F_ERROR) != 0u || off + len > avail) break;
        if (hs.opcode == 0xE8u || hs.opcode == 0xE9u) {
            uintptr_t dst = (uintptr_t)((int64_t)(fn + off + len) + (int32_t)hs.imm.imm32);
            if (dst == target) return true;
        }
        off += len;
    }
#elif defined(_M_ARM64) || defined(__aarch64__)
    for (size_t off = 0u; off + 4u <= avail; off += 4u) {
        uint32_t insn = rd_le32(code + off);
        if (insn == 0xD65F03C0u) break;
        if ((insn & 0xFC000000u) == 0x94000000u || (insn & 0xFC000000u) == 0x14000000u) {
            int32_t imm26 = (int32_t)((insn & 0x03FFFFFFu) << 6) >> 6;
            uintptr_t dst = (uintptr_t)((int64_t)(fn + off) + ((int64_t)imm26 << 2));
            if (dst == target) return true;
        }
    }
#endif
    return false;
}

static int32_t match_legacy_vtable_slot(const BfMsfPlatform *plat, uintptr_t vt,
                                        uintptr_t legacy_send_fn, int32_t core_send_vt_slot,
                                        uintptr_t *out_resolved_fn) {
    if (!plat || !plat->read_safe || vt == 0u || legacy_send_fn == 0u) return -1;
    int32_t lslot = find_vtable_slot(plat, vt, legacy_send_fn);
    if (lslot >= 0) {
        if (out_resolved_fn) *out_resolved_fn = legacy_send_fn;
        return lslot;
    }
    if (core_send_vt_slot >= 0) {
        uintptr_t vfn = 0u;
        uintptr_t soff = (uintptr_t)core_send_vt_slot * sizeof(uintptr_t);
        if (vt <= UINTPTR_MAX - soff - sizeof(uintptr_t) &&
            plat->read_safe(plat->ctx, vt + soff, &vfn, sizeof(vfn)) &&
            fn_calls_target_direct(plat, vfn, legacy_send_fn)) {
            if (out_resolved_fn) *out_resolved_fn = vfn;
            return core_send_vt_slot;
        }
    }
    return -1;
}

int bf_discovery_probe_all(const BfMsfPlatform *plat, const BfBinaryInspectOps *inspect,
                           const BfModuleRange *wrapper, const BfAdapterCompatCfg *cfg,
                           BfDiscoveredSymbols *out) {
    if (!wrapper || wrapper->tag != BF_MOD_WRAPPER_NODE || !cfg || !out) return BF_ERR_INVALID_ARG;
    bf_memzero(out, sizeof(*out));
    out->wrapper = *wrapper;
    out->legacy_send_vt_slot = -1;
    out->core_send_vt_slot = -1;

    static const uint32_t api_offset_cands[6] = { 0x10u, 0x08u, 0x18u, 0x20u, 0x28u, 0x30u };
    if (inspect && inspect->find_vtable) {
        if (cfg->rtti_legacy[0] && inspect->find_vtable(wrapper, cfg->rtti_legacy, 0u, &out->legacy_primary_vt) == 0) {
            out->has_legacy = true;
            if (cfg->legacy_api_offset_hint > 0u) {
                if (inspect->find_vtable(wrapper, cfg->rtti_legacy, cfg->legacy_api_offset_hint, &out->legacy_api_vt) == 0) {
                    out->legacy_api_offset = cfg->legacy_api_offset_hint;
                }
            } else {
                for (size_t i = 0; i < 6u; i++) {
                    if (inspect->find_vtable(wrapper, cfg->rtti_legacy, api_offset_cands[i], &out->legacy_api_vt) == 0) {
                        out->legacy_api_offset = api_offset_cands[i];
                        break;
                    }
                }
            }
        }
        if (cfg->rtti_core[0] && inspect->find_vtable(wrapper, cfg->rtti_core, 0u, &out->core_primary_vt) == 0) {
            out->has_core = true;
            if (cfg->api_offset_hint > 0u) {
                if (inspect->find_vtable(wrapper, cfg->rtti_core, cfg->api_offset_hint, &out->core_api_vt) == 0) {
                    out->core_api_offset = cfg->api_offset_hint;
                }
            } else {
                for (size_t i = 0; i < 6u; i++) {
                    if (inspect->find_vtable(wrapper, cfg->rtti_core, api_offset_cands[i], &out->core_api_vt) == 0) {
                        out->core_api_offset = api_offset_cands[i];
                        break;
                    }
                }
            }
        }
    }

    out->legacy_send_fn = resolve_unique_anchor_fn(inspect, wrapper, cfg->legacy_send_log, cfg->legacy_send_log_alt);
    out->legacy_recv_fn = resolve_unique_anchor_fn(inspect, wrapper, cfg->legacy_recv_log, NULL);
    out->core_send_fn   = resolve_unique_anchor_fn(inspect, wrapper, cfg->core_send_log, cfg->core_send_log_alt);
    out->core_recv_fn   = resolve_unique_anchor_fn(inspect, wrapper, cfg->core_recv_log, NULL);

    if (plat && plat->read_safe && out->core_send_fn != 0u) {
        int32_t slot = find_vtable_slot(plat, out->core_api_vt, out->core_send_fn);
        if (slot >= 0) {
            out->core_send_vt_slot = slot;
        } else if (out->core_primary_vt != 0u && out->core_primary_vt != out->core_api_vt) {
            slot = find_vtable_slot(plat, out->core_primary_vt, out->core_send_fn);
            if (slot >= 0) {
                out->core_send_vt_slot = slot;
                out->core_api_vt = out->core_primary_vt;
                out->core_api_offset = 0u;
            }
        }
    }

    if (plat && plat->read_safe && out->legacy_send_fn != 0u) {
        bool require_vt = (cfg->legacy_api_offset_hint > 0u) || (cfg->legacy_send_abi == BF_SEND_ABI_LEGACY_V2_FU2);
        int32_t matched_slot = -1;
        uintptr_t resolved_fn = 0u;
        if (cfg->legacy_api_offset_hint > 0u) {
            if (out->legacy_api_vt != 0u) {
                matched_slot = match_legacy_vtable_slot(plat, out->legacy_api_vt, out->legacy_send_fn, out->core_send_vt_slot, &resolved_fn);
            }
        } else {
            if (out->legacy_api_vt != 0u) {
                matched_slot = match_legacy_vtable_slot(plat, out->legacy_api_vt, out->legacy_send_fn, out->core_send_vt_slot, &resolved_fn);
            }
            if (matched_slot < 0 && inspect && inspect->find_vtable && cfg->rtti_legacy[0]) {
                for (size_t i = 0; i < 6u; i++) {
                    if (api_offset_cands[i] == out->legacy_api_offset && out->legacy_api_vt != 0u) continue;
                    uintptr_t cand_vt = 0u;
                    if (inspect->find_vtable(wrapper, cfg->rtti_legacy, api_offset_cands[i], &cand_vt) == 0 && cand_vt != 0u) {
                        int32_t s = match_legacy_vtable_slot(plat, cand_vt, out->legacy_send_fn, out->core_send_vt_slot, &resolved_fn);
                        if (s >= 0) {
                            matched_slot = s;
                            out->legacy_api_vt = cand_vt;
                            out->legacy_api_offset = api_offset_cands[i];
                            break;
                        }
                    }
                }
            }
            if (matched_slot < 0 && out->legacy_primary_vt != 0u) {
                int32_t s = match_legacy_vtable_slot(plat, out->legacy_primary_vt, out->legacy_send_fn, out->core_send_vt_slot, &resolved_fn);
                if (s >= 0) {
                    matched_slot = s;
                    out->legacy_api_vt = out->legacy_primary_vt;
                    out->legacy_api_offset = 0u;
                }
            }
        }
        if (matched_slot >= 0) {
            out->legacy_send_fn = resolved_fn;
            out->legacy_send_vt_slot = matched_slot;
        } else if (require_vt) {
            out->legacy_send_fn = 0u;
        }
    }

    return (out->has_legacy || out->has_core) ? BF_OK : BF_ERR_NOT_FOUND;
}

static bool syms_core_api_valid(const BfDiscoveredSymbols *syms) {
    if (!syms || syms->core_primary_vt == 0u || syms->core_api_vt == 0u) return false;
    if (syms->core_api_offset > 0u) return true;
    return syms->core_api_vt == syms->core_primary_vt && syms->core_send_vt_slot >= 0;
}

int bf_discovery_scan_singleton(const BfMsfPlatform *plat, const BfModuleRange *wrapper,
                                const BfDiscoveredSymbols *syms, BfMsfKind *out_kind,
                                uintptr_t *out_primary_this) {
    if (!plat || !plat->read_safe || !wrapper || wrapper->tag != BF_MOD_WRAPPER_NODE || !syms || !out_kind || !out_primary_this) {
        return BF_ERR_INVALID_ARG;
    }
    *out_kind = BF_MSF_UNKNOWN;
    *out_primary_this = 0u;
    if (wrapper->data.size < sizeof(uintptr_t) || wrapper->data.start < wrapper->base) return BF_ERR_NOT_FOUND;
    uint32_t data_rva = (uint32_t)(wrapper->data.start - wrapper->base);
    if (!bf_module_rva_to_ptr(wrapper, BF_MOD_WRAPPER_NODE, data_rva, wrapper->data.size)) return BF_ERR_INVALID_ARG;

    BfMsfKind found_kind = BF_MSF_UNKNOWN;
    uintptr_t found_obj = 0u;
    uintptr_t chunk[256];
    const size_t chunk_bytes = sizeof(chunk);
    for (size_t base_off = 0; base_off + sizeof(uintptr_t) <= wrapper->data.size; base_off += chunk_bytes) {
        size_t rem = wrapper->data.size - base_off;
        size_t nwords = (rem >= chunk_bytes ? chunk_bytes : rem) / sizeof(uintptr_t);
        size_t nbytes = nwords * sizeof(uintptr_t);
        bool bulk_ok = plat->read_safe(plat->ctx, wrapper->data.start + base_off, chunk, nbytes);
        for (size_t i = 0; i < nwords; ++i) {
            uintptr_t cand = 0u;
            if (bulk_ok) {
                cand = chunk[i];
            } else if (!plat->read_safe(plat->ctx, wrapper->data.start + base_off + i * sizeof(uintptr_t), &cand, sizeof(cand))) {
                continue;
            }
            if (cand < 0x10000u || (cand & (sizeof(uintptr_t) - 1u)) != 0u ||
                (uint64_t)cand >= 0x0000800000000000ULL) {
                continue;
            }
            if (cand >= wrapper->base && (size_t)(cand - wrapper->base) < wrapper->image_size &&
                !bf_span_contains(wrapper->data, cand, sizeof(uintptr_t))) {
                continue;
            }
            uintptr_t vptr = 0u;
            if (!plat->read_safe(plat->ctx, cand, &vptr, sizeof(vptr))) continue;

            BfMsfKind k = BF_MSF_UNKNOWN;
            if (syms_core_api_valid(syms) && vptr == syms->core_primary_vt) {
                if (syms->core_api_offset == 0u) {
                    k = BF_MSF_CORE;
                } else {
                    uintptr_t vptr_api = 0u;
                    if (cand <= UINTPTR_MAX - syms->core_api_offset &&
                        plat->read_safe(plat->ctx, cand + syms->core_api_offset, &vptr_api, sizeof(vptr_api)) &&
                        vptr_api == syms->core_api_vt) {
                        k = BF_MSF_CORE;
                    }
                }
            } else if (syms->legacy_primary_vt != 0u && vptr == syms->legacy_primary_vt) {
                if (syms->legacy_api_offset == 0u) {
                    k = BF_MSF_LEGACY;
                } else {
                    uintptr_t lapi = 0u;
                    if (syms->legacy_api_vt != 0u && cand <= UINTPTR_MAX - syms->legacy_api_offset &&
                        plat->read_safe(plat->ctx, cand + syms->legacy_api_offset, &lapi, sizeof(lapi)) &&
                        lapi == syms->legacy_api_vt) {
                        k = BF_MSF_LEGACY;
                    }
                }
            }
            if (k != BF_MSF_UNKNOWN) {
                if (found_kind != BF_MSF_UNKNOWN && (found_kind != k || found_obj != cand)) {
                    return BF_ERR_INVALID_ARG;
                }
                found_kind = k;
                found_obj = cand;
            }
        }
    }
    if (found_kind == BF_MSF_UNKNOWN) return BF_ERR_NOT_FOUND;
    *out_kind = found_kind;
    *out_primary_this = found_obj;
    return BF_OK;
}

int bf_discovery_classify_this(BfAdapterRuntime *rt, uintptr_t candidate_this) {
    if (!rt || !rt->plat || !rt->plat->read_safe || candidate_this < 0x1000u) return BF_ERR_INVALID_ARG;
    if (BF_ATOMIC_LOAD_U32(&rt->conflict_detected) != 0u) return BF_ERR_INVALID_ARG;

    uintptr_t vptr = 0u;
    if (!rt->plat->read_safe(rt->plat->ctx, candidate_this, &vptr, sizeof(vptr))) return BF_ERR_NOT_READY;

    BfMsfKind matched = BF_MSF_UNKNOWN;
    uintptr_t primary = 0u;
    if (rt->syms.legacy_primary_vt != 0u && vptr == rt->syms.legacy_primary_vt) {
        if (rt->syms.legacy_api_offset == 0u) {
            matched = BF_MSF_LEGACY;
            primary = candidate_this;
        } else {
            uintptr_t lvapi = 0u;
            if (rt->syms.legacy_api_vt != 0u && candidate_this <= UINTPTR_MAX - rt->syms.legacy_api_offset &&
                rt->plat->read_safe(rt->plat->ctx, candidate_this + rt->syms.legacy_api_offset, &lvapi, sizeof(lvapi)) &&
                lvapi == rt->syms.legacy_api_vt) {
                matched = BF_MSF_LEGACY;
                primary = candidate_this;
            }
        }
    } else if (rt->syms.legacy_api_vt != 0u && vptr == rt->syms.legacy_api_vt &&
               rt->syms.legacy_primary_vt != 0u && rt->syms.legacy_api_offset > 0u &&
               candidate_this >= rt->syms.legacy_api_offset + 0x1000u) {
        uintptr_t p = candidate_this - rt->syms.legacy_api_offset;
        uintptr_t vp = 0u;
        if (rt->plat->read_safe(rt->plat->ctx, p, &vp, sizeof(vp)) && vp == rt->syms.legacy_primary_vt) {
            matched = BF_MSF_LEGACY;
            primary = p;
        }
    } else if (syms_core_api_valid(&rt->syms) && vptr == rt->syms.core_primary_vt) {
        if (rt->syms.core_api_offset == 0u) {
            matched = BF_MSF_CORE;
            primary = candidate_this;
        } else {
            uintptr_t vapi = 0u;
            if (candidate_this <= UINTPTR_MAX - rt->syms.core_api_offset &&
                rt->plat->read_safe(rt->plat->ctx, candidate_this + rt->syms.core_api_offset, &vapi, sizeof(vapi)) &&
                vapi == rt->syms.core_api_vt) {
                matched = BF_MSF_CORE;
                primary = candidate_this;
            }
        }
    } else if (rt->syms.core_api_vt != 0u && vptr == rt->syms.core_api_vt &&
               rt->syms.core_primary_vt != 0u && rt->syms.core_api_offset > 0u &&
               candidate_this >= rt->syms.core_api_offset + 0x1000u) {
        uintptr_t p = candidate_this - rt->syms.core_api_offset;
        uintptr_t vp = 0u;
        if (rt->plat->read_safe(rt->plat->ctx, p, &vp, sizeof(vp)) && vp == rt->syms.core_primary_vt) {
            matched = BF_MSF_CORE;
            primary = p;
        }
    }
    if (matched == BF_MSF_UNKNOWN) return BF_ERR_NOT_FOUND;

    uint32_t expected = (uint32_t)BF_MSF_UNKNOWN;
    if (BF_ATOMIC_CAS_U32(&rt->active_kind, &expected, (uint32_t)matched)) {
        rt->inst.kind = matched;
        rt->inst.primary_this = primary;
        if (matched == BF_MSF_CORE) {
            rt->inst.api_offset = rt->syms.core_api_offset;
            rt->inst.api_this = primary + rt->syms.core_api_offset;
            rt->inst.primary_vtable = rt->syms.core_primary_vt;
            rt->inst.api_vtable = rt->syms.core_api_vt;
            rt->inst.sign_cb_offset = rt->cfg.sign_cb_offset;
            rt->active_ops = bf_msf_ops_core();
        } else {
            rt->inst.api_offset = rt->syms.legacy_api_offset;
            rt->inst.api_this = primary + rt->syms.legacy_api_offset;
            rt->inst.primary_vtable = rt->syms.legacy_primary_vt;
            rt->inst.api_vtable = (rt->syms.legacy_api_offset > 0u) ? rt->syms.legacy_api_vt : rt->syms.legacy_primary_vt;
            rt->inst.sign_cb_offset = 0u;
            rt->active_ops = bf_msf_ops_legacy();
        }
        if (rt->state_cb) rt->state_cb(rt->state_ctx, matched, bf_adapter_is_ready(rt, NULL, NULL), "classified");
        return BF_OK;
    }

    if (expected != (uint32_t)matched) {
        BF_ATOMIC_STORE_U32(&rt->conflict_detected, 1u);
        rt->last_reason = "msf_kind_conflict";
        if (rt->state_cb) rt->state_cb(rt->state_ctx, (BfMsfKind)expected, false, rt->last_reason);
        return BF_ERR_INVALID_ARG;
    }
    return BF_OK;
}
