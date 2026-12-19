#ifndef BF_MSF_TYPES_H
#define BF_MSF_TYPES_H

#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>

#define BF_ATOMIC_LOAD_U32(p)          __atomic_load_n((p), __ATOMIC_SEQ_CST)
#define BF_ATOMIC_STORE_U32(p, v)      __atomic_store_n((p), (v), __ATOMIC_SEQ_CST)
#define BF_ATOMIC_EXCHANGE_U32(p, v)   __atomic_exchange_n((p), (v), __ATOMIC_SEQ_CST)
#define BF_ATOMIC_CAS_U32(p, exp, des) __atomic_compare_exchange_n((p), (exp), (des), 0, __ATOMIC_SEQ_CST, __ATOMIC_SEQ_CST)
#define BF_ATOMIC_ADD_I64(p, v)        __atomic_fetch_add((p), (v), __ATOMIC_SEQ_CST)
#define BF_ATOMIC_SUB_I64(p, v)        __atomic_fetch_sub((p), (v), __ATOMIC_SEQ_CST)
#define BF_ATOMIC_LOAD_I64(p)          __atomic_load_n((p), __ATOMIC_SEQ_CST)
#define BF_ATOMIC_ADD_U64(p, v)        __atomic_fetch_add((p), (v), __ATOMIC_RELAXED)
#define BF_ATOMIC_LOAD_U64(p)          __atomic_load_n((p), __ATOMIC_ACQUIRE)
#define BF_ATOMIC_EXCHANGE_U64(p, v)   __atomic_exchange_n((p), (v), __ATOMIC_ACQ_REL)

typedef enum BfMsfKind {
    BF_MSF_UNKNOWN = 0,
    BF_MSF_LEGACY  = 1,
    BF_MSF_CORE    = 2
} BfMsfKind;

typedef enum BfModuleTag {
    BF_MOD_INVALID      = 0,
    BF_MOD_WRAPPER_NODE = 1,
    BF_MOD_SELF_BRIDGE  = 2,
    BF_MOD_LIBC         = 3
} BfModuleTag;

typedef enum BfMsfError {
    BF_OK                        = 0,
    BF_ERR_PROTOCOL              = -1001,
    BF_ERR_FRAME_TOO_LARGE       = -1002,
    BF_ERR_WRONG_CHANNEL         = -1003,
    BF_ERR_AUTH_REQUIRED         = -1004,
    BF_ERR_AUTH_FAILED           = -1005,
    BF_ERR_AUTH_TIMEOUT          = -1006,
    BF_ERR_NOT_READY             = -1012,
    BF_ERR_RECV_NOT_READY        = -1013,
    BF_ERR_DETACHING             = -1014,
    BF_ERR_SEND_FAILED           = -1015,
    BF_ERR_QUEUE_FULL            = -1016,
    BF_ERR_RATE_LIMITED          = -1017,
    BF_ERR_HOOK_UNSUPPORTED_INSN = -2001,
    BF_ERR_TARGET_LOADER_BUSY    = -2002,
    BF_ERR_INVALID_ARG           = -2003,
    BF_ERR_NO_MEM                = -2004,
    BF_ERR_BUSY                  = -2005,
    BF_ERR_NOT_FOUND             = -2006
} BfMsfError;

typedef struct BfMemSpan {
    uintptr_t start;
    size_t    size;
} BfMemSpan;

typedef struct BfModuleRange {
    BfModuleTag tag;
    uint32_t    reserved;
    uintptr_t   base;
    size_t      image_size;
    BfMemSpan   text;
    BfMemSpan   rdata;
    BfMemSpan   relro;
    BfMemSpan   data;
    BfMemSpan   unwind;
} BfModuleRange;

typedef struct BfMsfInstance {
    BfMsfKind kind;
    uint32_t  api_offset;
    uintptr_t primary_this;
    uintptr_t api_this;
    uintptr_t primary_vtable;
    uintptr_t api_vtable;
    uint32_t  sign_cb_offset;
    uint32_t  flags;
} BfMsfInstance;

typedef struct BfSsoSendReq {
    uint64_t       request_id;
    const char    *cmd;
    uint32_t       cmd_len;
    const uint8_t *body;
    uint32_t       body_len;
    uint32_t       timeout_ms;
    uint32_t       flags;
} BfSsoSendReq;

typedef struct BfMsfOps {
    BfMsfKind   kind;
    const char *name;
    int  (*probe_symbols)(const BfModuleRange *wrapper, const void *compat_cfg, void *ctx);
    int  (*discover_instance)(const BfModuleRange *wrapper, void *ctx, BfMsfInstance *out);
    bool (*is_ready)(const BfMsfInstance *inst, int32_t *out_reason_code);
    int  (*send_sso)(const BfMsfInstance *inst, void *ctx, const BfSsoSendReq *req, uint64_t *out_seq);
    int  (*install_recv_hook)(void *ctx);
    int  (*uninstall_recv_hook)(void *ctx, uint32_t timeout_ms);
    int  (*dump_diag)(const void *ctx, char *json_buf, size_t cap, size_t *out_len);
} BfMsfOps;

#define BF_ENTRY_FLAG_REATTACH  (1u << 0)
#define BF_ENTRY_FLAG_NO_UNLOAD (1u << 1)

typedef struct BfMsfEntryCtx {
    uintptr_t   self_module;
    uint32_t    pid;
    uint32_t    flags;
    const char *runtime_dir_override;
} BfMsfEntryCtx;

void   bf_memzero(void *dst, size_t n);
void  *bf_memcpy(void *dst, const void *src, size_t n);
void  *bf_memset(void *dst, int val, size_t n);
void  *bf_memmove(void *dst, const void *src, size_t n);
int    bf_memcmp(const void *a, const void *b, size_t n);
size_t bf_strlen(const char *s);

bool        bf_span_contains(BfMemSpan span, uintptr_t addr, size_t len);
const void *bf_module_rva_to_ptr(const BfModuleRange *mod, BfModuleTag expected_tag,
                                 uint32_t rva, size_t access_len);

#endif
