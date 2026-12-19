#include "bf_msf_hook.h"
#if defined(_M_X64) || defined(__x86_64__)
#include "hde64/hde64.h"

static bool fits_i32(int64_t v) { return v >= INT32_MIN && v <= INT32_MAX; }
static void emit_abs_jmp(uint8_t *dst, uint64_t target) {
    dst[0] = 0xFFu; dst[1] = 0x25u; dst[2] = 0u; dst[3] = 0u; dst[4] = 0u; dst[5] = 0u;
    bf_memcpy(dst + 6, &target, 8u);
}

int bf_x64_relocate(const uint8_t *src, size_t src_avail, uint64_t src_pc,
                    uint64_t tramp_pc, uint8_t *tramp, size_t tramp_cap,
                    uint64_t detour_pc, uint8_t *patch, size_t patch_cap,
                    BfRelocResult *out) {
    if (!src || !tramp || !patch || !out) return BF_ERR_INVALID_ARG;
    int64_t d_rel = (int64_t)detour_pc - (int64_t)(src_pc + 5u);
    size_t need = fits_i32(d_rel) ? 5u : 14u;
    if (patch_cap < need || src_avail < need) return BF_ERR_HOOK_UNSUPPORTED_INSN;

    size_t si = 0, ti = 0;
    while (si < need) {
        if (si >= src_avail) return BF_ERR_HOOK_UNSUPPORTED_INSN;
        hde64s hs;
        unsigned int len = hde64_disasm(src + si, &hs);
        if (len == 0u || (hs.flags & F_ERROR) != 0u || si + len > src_avail) return BF_ERR_HOOK_UNSUPPORTED_INSN;
        uint64_t cur_src = src_pc + si;
        uint64_t cur_tr = tramp_pc + ti;

        if ((hs.flags & F_MODRM) && hs.modrm_mod == 0u && hs.modrm_rm == 5u) {
            size_t imm_sz = (hs.flags & F_IMM8) ? 1u : (hs.flags & F_IMM16) ? 2u : (hs.flags & F_IMM32) ? 4u : (hs.flags & F_IMM64) ? 8u : 0u;
            if (len < imm_sz + 4u || ti + len > tramp_cap) return BF_ERR_HOOK_UNSUPPORTED_INSN;
            int64_t target = (int64_t)(cur_src + len) + (int32_t)hs.disp.disp32;
            int64_t nd = target - (int64_t)(cur_tr + len);
            if (!fits_i32(nd)) return BF_ERR_HOOK_UNSUPPORTED_INSN;
            int32_t nd32 = (int32_t)nd;
            bf_memcpy(tramp + ti, src + si, len);
            bf_memcpy(tramp + ti + (len - imm_sz - 4u), &nd32, 4u);
            ti += len;
        } else if (hs.opcode == 0xE8u || hs.opcode == 0xE9u) {
            int64_t target = (int64_t)(cur_src + len) + (int32_t)hs.imm.imm32;
            int64_t nd = target - (int64_t)(cur_tr + 5u);
            if (!fits_i32(nd) || ti + 5u > tramp_cap) return BF_ERR_HOOK_UNSUPPORTED_INSN;
            int32_t nd32 = (int32_t)nd;
            tramp[ti] = hs.opcode; bf_memcpy(tramp + ti + 1u, &nd32, 4u); ti += 5u;
        } else if (hs.opcode == 0xEBu) {
            int64_t target = (int64_t)(cur_src + len) + (int8_t)hs.imm.imm8;
            int64_t nd = target - (int64_t)(cur_tr + 5u);
            if (!fits_i32(nd) || ti + 5u > tramp_cap) return BF_ERR_HOOK_UNSUPPORTED_INSN;
            int32_t nd32 = (int32_t)nd;
            tramp[ti] = 0xE9u; bf_memcpy(tramp + ti + 1u, &nd32, 4u); ti += 5u;
        } else if (hs.opcode >= 0x70u && hs.opcode <= 0x7Fu) {
            int64_t target = (int64_t)(cur_src + len) + (int8_t)hs.imm.imm8;
            int64_t nd = target - (int64_t)(cur_tr + 6u);
            if (!fits_i32(nd) || ti + 6u > tramp_cap) return BF_ERR_HOOK_UNSUPPORTED_INSN;
            int32_t nd32 = (int32_t)nd;
            tramp[ti] = 0x0Fu; tramp[ti + 1u] = (uint8_t)(hs.opcode + 0x10u);
            bf_memcpy(tramp + ti + 2u, &nd32, 4u); ti += 6u;
        } else if (hs.opcode == 0x0Fu && hs.opcode2 >= 0x80u && hs.opcode2 <= 0x8Fu) {
            int64_t target = (int64_t)(cur_src + len) + (int32_t)hs.imm.imm32;
            int64_t nd = target - (int64_t)(cur_tr + 6u);
            if (!fits_i32(nd) || ti + 6u > tramp_cap) return BF_ERR_HOOK_UNSUPPORTED_INSN;
            int32_t nd32 = (int32_t)nd;
            tramp[ti] = 0x0Fu; tramp[ti + 1u] = hs.opcode2;
            bf_memcpy(tramp + ti + 2u, &nd32, 4u); ti += 6u;
        } else if (hs.opcode == 0xC2u || hs.opcode == 0xC3u) {
            if (si + len < need) return BF_ERR_HOOK_UNSUPPORTED_INSN;
            if (ti + len > tramp_cap) return BF_ERR_HOOK_UNSUPPORTED_INSN;
            bf_memcpy(tramp + ti, src + si, len); ti += len;
        } else {
            if (ti + len > tramp_cap) return BF_ERR_HOOK_UNSUPPORTED_INSN;
            bf_memcpy(tramp + ti, src + si, len); ti += len;
        }
        si += len;
    }

    if (ti + 14u > tramp_cap) return BF_ERR_HOOK_UNSUPPORTED_INSN;
    emit_abs_jmp(tramp + ti, src_pc + si);
    ti += 14u;

    if (need == 5u) {
        int32_t r32 = (int32_t)d_rel;
        patch[0] = 0xE9u; bf_memcpy(patch + 1u, &r32, 4u);
    } else {
        emit_abs_jmp(patch, detour_pc);
    }
    out->stolen_len = si; out->tramp_len = ti; out->patch_len = need;
    return BF_OK;
}
#endif
