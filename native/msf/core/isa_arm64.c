#include "bf_msf_hook.h"

static uint32_t rd32(const uint8_t *p) { uint32_t v = 0; for (int i = 0; i < 4; i++) v |= ((uint32_t)p[i] << (i * 8)); return v; }
static void wr32(uint8_t *p, uint32_t v) { for (int i = 0; i < 4; i++) p[i] = (uint8_t)(v >> (i * 8)); }
static int64_t sext(uint32_t v, int bits) { uint32_t m = 1u << (bits - 1); return (int64_t)(int32_t)((v ^ m) - m); }
static bool fits_s(int64_t v, int bits) { int64_t hi = (int64_t)((1ULL << (bits - 1)) - 1ULL); return v >= (-hi - 1) && v <= hi; }

static bool emit32(uint8_t *buf, size_t cap, size_t *io, uint32_t v) {
    if (*io + 4u > cap) return false;
    wr32(buf + *io, v); *io += 4u; return true;
}
static bool emit_br17(uint8_t *buf, size_t cap, size_t *io, uint64_t target) {
    if (*io + 16u > cap) return false;
    wr32(buf + *io, 0x58000051u);      /* LDR X17, #8 */
    wr32(buf + *io + 4u, 0xD61F0220u); /* BR X17 */
    bf_memcpy(buf + *io + 8u, &target, 8u);
    *io += 16u; return true;
}

int bf_arm64_relocate(const uint8_t *src, size_t src_avail, uint64_t src_pc,
                      uint64_t tramp_pc, uint8_t *tramp, size_t tramp_cap,
                      uint64_t detour_pc, uint8_t *patch, size_t patch_cap,
                      bool emit_bti, BfRelocResult *out) {
    if (!src || !tramp || !patch || !out || (src_pc & 3u) || (tramp_pc & 3u) || (detour_pc & 3u)) return BF_ERR_INVALID_ARG;
    int64_t d_off = ((int64_t)detour_pc - (int64_t)src_pc) >> 2;
    size_t need = fits_s(d_off, 26) ? 4u : 16u;
    if (patch_cap < need || src_avail < need) return BF_ERR_HOOK_UNSUPPORTED_INSN;

    size_t ti = 0;
    for (size_t si = 0; si < need; si += 4u) {
        uint32_t insn = rd32(src + si);
        uint64_t spc = src_pc + si, tpc = tramp_pc + ti;

        if ((insn & 0xFFFFFF3Fu) == 0xD503241Fu || insn == 0xD503233Fu || insn == 0xD503237Fu) {
            if (!emit32(tramp, tramp_cap, &ti, insn)) return BF_ERR_HOOK_UNSUPPORTED_INSN;
            if (si == 0u && (insn & 0xFFFFFF3Fu) == 0xD503241Fu) emit_bti = false;
            continue;
        }
        if (si == 0u && emit_bti) {
            if (!emit32(tramp, tramp_cap, &ti, 0xD503245Fu)) return BF_ERR_HOOK_UNSUPPORTED_INSN; /* BTI jc */
            tpc = tramp_pc + ti;
        }

        if ((insn & 0xFC000000u) == 0x14000000u || (insn & 0xFC000000u) == 0x94000000u) {
            uint64_t tgt = spc + ((uint64_t)sext(insn & 0x03FFFFFFu, 26) << 2);
            int64_t nd = ((int64_t)tgt - (int64_t)tpc) >> 2;
            if (fits_s(nd, 26)) {
                if (!emit32(tramp, tramp_cap, &ti, (insn & 0xFC000000u) | ((uint32_t)nd & 0x03FFFFFFu))) return BF_ERR_HOOK_UNSUPPORTED_INSN;
            } else if ((insn & 0xFC000000u) == 0x14000000u) {
                if (!emit_br17(tramp, tramp_cap, &ti, tgt)) return BF_ERR_HOOK_UNSUPPORTED_INSN;
            } else {
                if (ti + 20u > tramp_cap) return BF_ERR_HOOK_UNSUPPORTED_INSN;
                wr32(tramp + ti, 0x58000071u); wr32(tramp + ti + 4u, 0xD63F0220u); wr32(tramp + ti + 8u, 0x14000003u);
                bf_memcpy(tramp + ti + 12u, &tgt, 8u); ti += 20u;
            }
        } else if ((insn & 0xFF000010u) == 0x54000000u) {
            uint64_t tgt = spc + ((uint64_t)sext((insn >> 5) & 0x7FFFFu, 19) << 2);
            int64_t nd = ((int64_t)tgt - (int64_t)tpc) >> 2;
            if (fits_s(nd, 19)) {
                if (!emit32(tramp, tramp_cap, &ti, (insn & 0xFF00001Fu) | (((uint32_t)nd & 0x7FFFFu) << 5))) return BF_ERR_HOOK_UNSUPPORTED_INSN;
            } else {
                if (!emit32(tramp, tramp_cap, &ti, 0x540000A0u | ((insn & 0xFu) ^ 1u)) || !emit_br17(tramp, tramp_cap, &ti, tgt)) return BF_ERR_HOOK_UNSUPPORTED_INSN;
            }
        } else if ((insn & 0x7E000000u) == 0x34000000u) {
            uint64_t tgt = spc + ((uint64_t)sext((insn >> 5) & 0x7FFFFu, 19) << 2);
            int64_t nd = ((int64_t)tgt - (int64_t)tpc) >> 2;
            if (!fits_s(nd, 19) || !emit32(tramp, tramp_cap, &ti, (insn & 0xFF00001Fu) | (((uint32_t)nd & 0x7FFFFu) << 5))) return BF_ERR_HOOK_UNSUPPORTED_INSN;
        } else if ((insn & 0x7E000000u) == 0x36000000u) {
            uint64_t tgt = spc + ((uint64_t)sext((insn >> 5) & 0x3FFFu, 14) << 2);
            int64_t nd = ((int64_t)tgt - (int64_t)tpc) >> 2;
            if (!fits_s(nd, 14) || !emit32(tramp, tramp_cap, &ti, (insn & 0xFFF8001Fu) | (((uint32_t)nd & 0x3FFFu) << 5))) return BF_ERR_HOOK_UNSUPPORTED_INSN;
        } else if ((insn & 0x9F000000u) == 0x10000000u || (insn & 0x9F000000u) == 0x90000000u) {
            bool is_p = (insn & 0x80000000u) != 0u;
            uint32_t imm = (((insn >> 5) & 0x7FFFFu) << 2) | ((insn >> 29) & 3u);
            uint64_t base = is_p ? (spc & ~0xFFFULL) : spc;
            uint64_t tgt = base + (is_p ? ((uint64_t)sext(imm, 21) << 12) : (uint64_t)sext(imm, 21));
            uint64_t tbase = is_p ? (tpc & ~0xFFFULL) : tpc;
            int64_t nd = (int64_t)tgt - (int64_t)tbase;
            if (is_p) nd >>= 12;
            if (fits_s(nd, 21)) {
                uint32_t u = (uint32_t)nd;
                uint32_t enc = (insn & 0x9F00001Fu) | ((u & 3u) << 29) | (((u >> 2) & 0x7FFFFu) << 5);
                if (!emit32(tramp, tramp_cap, &ti, enc)) return BF_ERR_HOOK_UNSUPPORTED_INSN;
            } else {
                uint32_t rd = insn & 0x1Fu;
                if (rd == 31u || ti + 16u > tramp_cap) return BF_ERR_HOOK_UNSUPPORTED_INSN;
                wr32(tramp + ti, 0x58000040u | rd); wr32(tramp + ti + 4u, 0x14000003u);
                bf_memcpy(tramp + ti + 8u, &tgt, 8u); ti += 16u;
            }
        } else if ((insn & 0x3B000000u) == 0x18000000u) {
            if ((insn & 0xC4000000u) == 0xC4000000u) return BF_ERR_HOOK_UNSUPPORTED_INSN;
            uint64_t tgt = spc + ((uint64_t)sext((insn >> 5) & 0x7FFFFu, 19) << 2);
            int64_t nd = ((int64_t)tgt - (int64_t)tpc) >> 2;
            if (!fits_s(nd, 19) || !emit32(tramp, tramp_cap, &ti, (insn & 0xFF00001Fu) | (((uint32_t)nd & 0x7FFFFu) << 5))) return BF_ERR_HOOK_UNSUPPORTED_INSN;
        } else {
            if (!emit32(tramp, tramp_cap, &ti, insn)) return BF_ERR_HOOK_UNSUPPORTED_INSN;
        }
    }

    if (!emit_br17(tramp, tramp_cap, &ti, src_pc + need)) return BF_ERR_HOOK_UNSUPPORTED_INSN;
    if (need == 4u) {
        wr32(patch, 0x14000000u | ((uint32_t)d_off & 0x03FFFFFFu));
    } else {
        size_t pi = 0; emit_br17(patch, patch_cap, &pi, detour_pc);
    }
    out->stolen_len = need; out->tramp_len = ti; out->patch_len = need;
    return BF_OK;
}
