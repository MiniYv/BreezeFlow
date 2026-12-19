#ifndef BF_MSF_PLATFORM_H
#define BF_MSF_PLATFORM_H

#include "bf_msf_types.h"

typedef struct BfMsfPlatform {
    void *ctx;
    void *(*alloc)(void *ctx, size_t size);
    void  (*free)(void *ctx, void *ptr);
    void *(*alloc_exec_rw)(void *ctx, uintptr_t near_addr, size_t max_dist, size_t size);
    int   (*protect_rw)(void *ctx, void *addr, size_t size, uint32_t *out_old);
    int   (*protect_rx)(void *ctx, void *addr, size_t size, uint32_t old_prot);
    void  (*free_exec)(void *ctx, void *addr, size_t size);
    void  (*flush_icache)(void *ctx, const void *addr, size_t size);
    bool  (*read_safe)(void *ctx, uintptr_t addr, void *dst, size_t len);
    int   (*read_delete_handoff)(void *ctx, const char *runtime_dir, uint32_t pid,
                                 char *buf, size_t cap, size_t *out_len);
    int   (*write_session_atomic)(void *ctx, const char *path, const char *json, size_t len);
    int   (*remove_session)(void *ctx, const char *path);
    uint64_t (*mono_ms)(void *ctx);
    int64_t  (*wall_sec)(void *ctx);
    int   (*random_bytes)(void *ctx, uint8_t *out, size_t len);
    int   (*ipc_write)(void *ctx, uint64_t conn_id, const uint8_t *data, size_t len);
    void  (*ipc_close)(void *ctx, uint64_t conn_id);
    void *(*mutex_create)(void *ctx);
    void  (*mutex_lock)(void *ctx, void *mtx);
    void  (*mutex_unlock)(void *ctx, void *mtx);
    void  (*mutex_destroy)(void *ctx, void *mtx);
    void *(*event_create)(void *ctx);
    void  (*event_signal)(void *ctx, void *ev);
    void  (*event_wait)(void *ctx, void *ev, uint32_t timeout_ms);
    void  (*event_destroy)(void *ctx, void *ev);
    void  (*sleep_ms)(void *ctx, uint32_t ms);
    int   (*suspend_other_threads)(void *ctx, uintptr_t guard_lo, uintptr_t guard_hi, void **token);
    void  (*resume_other_threads)(void *ctx, void *token);
    void  (*unload_self_and_exit)(void *ctx, uintptr_t self_module);
} BfMsfPlatform;

void bf_msf_lifecycle_start_async(const BfMsfEntryCtx *ctx);
int  bf_msf_reattach_wake(void);

#endif
