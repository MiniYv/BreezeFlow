#ifndef BF_MSF_HOOK_H
#define BF_MSF_HOOK_H

#include "bf_msf_platform.h"

#define BF_HOOK_MAX_SAVED 32u
#define BF_HOOK_TRAMP_CAP 128u
#define BF_HOOK_MAX_SLOTS 16u

typedef enum BfHookState {
    BF_HOOK_INACTIVE = 0,
    BF_HOOK_ACTIVE   = 1,
    BF_HOOK_DRAINING = 2
} BfHookState;

typedef struct BfRelocResult {
    size_t stolen_len;
    size_t tramp_len;
    size_t patch_len;
} BfRelocResult;

typedef struct BfHookSlot {
    uint32_t state;
    uint32_t old_prot;
    int64_t  active_refs;
    void    *target;
    void    *detour;
    uint8_t *tramp;
    size_t   tramp_cap;
    size_t   patch_len;
    uint8_t  saved[BF_HOOK_MAX_SAVED];
} BfHookSlot;

int bf_x64_relocate(const uint8_t *src, size_t src_avail, uint64_t src_pc,
                    uint64_t tramp_pc, uint8_t *tramp, size_t tramp_cap,
                    uint64_t detour_pc, uint8_t *patch, size_t patch_cap,
                    BfRelocResult *out);

int bf_arm64_relocate(const uint8_t *src, size_t src_avail, uint64_t src_pc,
                      uint64_t tramp_pc, uint8_t *tramp, size_t tramp_cap,
                      uint64_t detour_pc, uint8_t *patch, size_t patch_cap,
                      bool emit_bti, BfRelocResult *out);

int  bf_hook_install(const BfMsfPlatform *plat, BfHookSlot *slot, void *target,
                     void *detour, const uint8_t *patch, size_t patch_len,
                     uint8_t *tramp, size_t tramp_cap);
bool bf_hook_enter(BfHookSlot *slot);
void bf_hook_leave(BfHookSlot *slot);
int  bf_hook_uninstall(const BfMsfPlatform *plat, BfHookSlot *slot,
                       uint32_t drain_timeout_ms, int64_t *out_remaining_refs);

#endif
