#include "bf_msf_hook.h"

int bf_hook_install(const BfMsfPlatform *plat, BfHookSlot *slot, void *target,
                    void *detour, const uint8_t *patch, size_t patch_len,
                    uint8_t *tramp, size_t tramp_cap) {
    if (!plat || !slot || !target || !detour || !patch || !tramp) return BF_ERR_INVALID_ARG;
    if (patch_len == 0u || patch_len > BF_HOOK_MAX_SAVED) return BF_ERR_INVALID_ARG;
    if (!plat->protect_rw || !plat->protect_rx || !plat->flush_icache) return BF_ERR_INVALID_ARG;
    if (BF_ATOMIC_LOAD_U32(&slot->state) != BF_HOOK_INACTIVE) return BF_ERR_BUSY;

    bf_memcpy(slot->saved, target, patch_len);
    slot->target = target; slot->detour = detour;
    slot->tramp = tramp; slot->tramp_cap = tramp_cap;
    slot->patch_len = patch_len; slot->active_refs = 0;

    if (plat->protect_rx(plat->ctx, tramp, tramp_cap, 0u) != 0) return BF_ERR_SEND_FAILED;
    void *tok = NULL;
    if (plat->suspend_other_threads && plat->suspend_other_threads(plat->ctx, (uintptr_t)target, (uintptr_t)target + patch_len, &tok) != 0) {
        return BF_ERR_TARGET_LOADER_BUSY;
    }
    int prc = plat->protect_rw(plat->ctx, target, patch_len, &slot->old_prot);
    if (prc == 0) {
        bf_memcpy(target, patch, patch_len);
        BF_ATOMIC_STORE_U32(&slot->state, BF_HOOK_ACTIVE);
        plat->protect_rx(plat->ctx, target, patch_len, slot->old_prot);
        plat->flush_icache(plat->ctx, target, patch_len);
    }
    if (plat->resume_other_threads) plat->resume_other_threads(plat->ctx, tok);
    return (prc == 0) ? BF_OK : BF_ERR_SEND_FAILED;
}

bool bf_hook_enter(BfHookSlot *slot) {
    if (!slot) return false;
    BF_ATOMIC_ADD_I64(&slot->active_refs, 1);
    if (BF_ATOMIC_LOAD_U32(&slot->state) != BF_HOOK_ACTIVE) {
        BF_ATOMIC_SUB_I64(&slot->active_refs, 1);
        return false;
    }
    return true;
}

void bf_hook_leave(BfHookSlot *slot) {
    if (slot) BF_ATOMIC_SUB_I64(&slot->active_refs, 1);
}

int bf_hook_uninstall(const BfMsfPlatform *plat, BfHookSlot *slot,
                      uint32_t drain_timeout_ms, int64_t *out_remaining_refs) {
    if (!plat || !slot) return BF_ERR_INVALID_ARG;
    uint32_t st = BF_ATOMIC_LOAD_U32(&slot->state);
    for (;;) {
        if (st == BF_HOOK_INACTIVE) {
            if (out_remaining_refs) *out_remaining_refs = 0;
            return BF_OK;
        }
        if (st == BF_HOOK_DRAINING) break;
        if (BF_ATOMIC_CAS_U32(&slot->state, &st, BF_HOOK_DRAINING)) break;
    }

    if (st == BF_HOOK_ACTIVE && slot->target && slot->patch_len > 0u) {
        uint32_t dummy = 0u;
        void *tok = NULL;
        if (plat->suspend_other_threads &&
            plat->suspend_other_threads(plat->ctx, (uintptr_t)slot->target, (uintptr_t)slot->target + slot->patch_len, &tok) != 0) {
            BF_ATOMIC_STORE_U32(&slot->state, BF_HOOK_ACTIVE);
            return BF_ERR_TARGET_LOADER_BUSY;
        }
        if (plat->protect_rw(plat->ctx, slot->target, slot->patch_len, &dummy) == 0) {
            bf_memcpy(slot->target, slot->saved, slot->patch_len);
            plat->protect_rx(plat->ctx, slot->target, slot->patch_len, slot->old_prot);
            plat->flush_icache(plat->ctx, slot->target, slot->patch_len);
        }
        if (plat->resume_other_threads) plat->resume_other_threads(plat->ctx, tok);
    }

    uint64_t start = plat->mono_ms ? plat->mono_ms(plat->ctx) : 0u;
    uint32_t limit = drain_timeout_ms ? drain_timeout_ms : 5000u;
    for (;;) {
        int64_t refs = BF_ATOMIC_LOAD_I64(&slot->active_refs);
        if (refs <= 0) {
            if (plat->sleep_ms) plat->sleep_ms(plat->ctx, 50u);
            if (plat->free_exec && slot->tramp) { plat->free_exec(plat->ctx, slot->tramp, slot->tramp_cap); slot->tramp = NULL; }
            BF_ATOMIC_STORE_U32(&slot->state, BF_HOOK_INACTIVE);
            if (out_remaining_refs) *out_remaining_refs = 0;
            return BF_OK;
        }
        uint64_t now = plat->mono_ms ? plat->mono_ms(plat->ctx) : (start + limit + 1u);
        if (now >= start + limit) {
            if (out_remaining_refs) *out_remaining_refs = refs;
            return BF_ERR_BUSY;
        }
        if (plat->sleep_ms) plat->sleep_ms(plat->ctx, 5u);
    }
}
