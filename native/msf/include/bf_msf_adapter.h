#ifndef BF_MSF_ADAPTER_H
#define BF_MSF_ADAPTER_H

#include "bf_msf_types.h"
#include "bf_msf_platform.h"
#include "bf_msf_hook.h"
#include "bf_msf_stl_abi.h"

struct BfPendingTable;
struct BfMpscRing;

typedef enum BfSendAbiKind {
    BF_SEND_ABI_NONE          = 0,
    BF_SEND_ABI_LEGACY_V1     = 1,
    BF_SEND_ABI_CORE_V1       = 2,
    BF_SEND_ABI_CORE_V2_FU2   = 3, /* libc++ SendSSORequest(this, const string&, const vector<u8>&, fu2::abi_400<16>*) */
    BF_SEND_ABI_LEGACY_V2_FU2 = 4  /* libc++ MSFService::SendSSORequest(this, const string&, const vector<u8>&, fu2::abi_400<16>*) */
} BfSendAbiKind;

typedef enum BfRecvPrefixMode {
    BF_PREFIX_NONE    = 0,
    BF_PREFIX_AUTO_BE = 1,
    BF_PREFIX_BE_INCL = 2,
    BF_PREFIX_BE_EXCL = 3,
    BF_PREFIX_LE_INCL = 4,
    BF_PREFIX_LE_EXCL = 5
} BfRecvPrefixMode;

typedef enum BfRecvLayoutKind {
    BF_LAYOUT_AUTO               = -1,
    BF_LAYOUT_CORE_STL_SEQ0      = 0, /* {client,pkt*}; pkt: u64 seq@0, string cmd@8, string/vec body@8+str_sz */
    BF_LAYOUT_CORE_STL_CMD0      = 1, /* {client,pkt*}; pkt: string cmd@0, u64 seq@str_sz, string/vec body@str_sz+8 */
    BF_LAYOUT_CORE_PKT0_STL      = 2, /* {pkt*,client}; pkt: u64 seq@0, string cmd@8, string/vec body@8+str_sz */
    BF_LAYOUT_CORE_FLAT_PAIR     = 3, /* {client,pkt*}; pkt: BfFlatSsoPacket */
    BF_LAYOUT_CORE_MSF_PKT_0X40  = 4, /* onMSFPacketState lambda: {client*,pkt*}; pkt: u32 state@0 (==3), u32 seq@4, string cmd@0x40, string body@0x58 */
    BF_LAYOUT_LEGACY_FLAT_RANGE  = 0, /* pkt: BfFlatSsoPacket */
    BF_LAYOUT_LEGACY_STL_SEQ0    = 1, /* pkt: u64 seq@0, string cmd@8, string/vec body@8+str_sz */
    BF_LAYOUT_LEGACY_PUSH_SP_0X20 = 2 /* MSFService push lambda: arg1=shared_ptr<MSFPushMessage>*; pkt: u64 seq@0x18, string cmd@0x20, vector<u8>* body@0x38 */
} BfRecvLayoutKind;

typedef struct BfFlatSsoPacket {
    uint64_t seq;
    uint64_t cmd_ptr;
    uint64_t cmd_len;
    uint64_t body_ptr;
    uint64_t body_len;
} BfFlatSsoPacket;

typedef struct BfCoreRecvPair {
    uint64_t client;
    uint64_t packet;
} BfCoreRecvPair;

typedef int (*BfSendLegacyV1Fn)(uintptr_t primary_this, const char *cmd, uint32_t cmd_len,
                                const uint8_t *body, uint32_t body_len, uint64_t *out_seq);
typedef int (*BfSendCoreV1Fn)(uintptr_t api_this, const char *cmd, uint32_t cmd_len,
                              const uint8_t *body, uint32_t body_len, uint64_t *out_seq);

/*
 * Non-sensitive symbol anchors and layout hints parsed from handoff JSON "compat".
 * Never carries raw build-specific RVAs or absolute addresses.
 */
typedef struct BfAdapterCompatCfg {
    char             core_send_log[128];
    char             core_send_log_alt[128];
    char             core_recv_log[128];
    char             legacy_send_log[128];
    char             legacy_send_log_alt[128];
    char             legacy_recv_log[128];
    char             rtti_legacy[96];
    char             rtti_core[96];
    uint32_t         api_offset_hint;
    uint32_t         legacy_api_offset_hint;
    uint32_t         sign_cb_offset;
    bool             sign_cb_is_std_function;
    uint32_t         messenger_offset;
    uint32_t         uin_offset;
    uint32_t         legacy_uin_offset;
    BfStlAbiKind     stl_abi;
    BfSendAbiKind    send_abi;
    BfSendAbiKind    legacy_send_abi;
    bool             abi_verified_for_send;
    BfRecvPrefixMode recv_prefix_mode;
    BfRecvPrefixMode legacy_recv_prefix_mode;
    bool             has_legacy_recv_prefix_mode;
    int32_t          recv_layout_hint;
    int32_t          legacy_recv_layout_hint;
} BfAdapterCompatCfg;

typedef struct BfBinaryInspectOps {
    /* want_api_offset >= 0; Windows passes +COL.offset, Linux passes -(intptr_t)want_api_offset */
    int (*find_vtable)(const BfModuleRange *mod, const char *rtti_name,
                       uint32_t want_api_offset, uintptr_t *out_vt);
    int (*find_func_start)(const BfModuleRange *mod, BfModuleTag tag,
                           uintptr_t va, uintptr_t *out_start);
} BfBinaryInspectOps;

typedef struct BfDiscoveredSymbols {
    BfModuleRange wrapper;
    uintptr_t     legacy_primary_vt;
    uintptr_t     legacy_api_vt;
    uint32_t      legacy_api_offset;
    uintptr_t     core_primary_vt;
    uintptr_t     core_api_vt;
    uint32_t      core_api_offset;
    uintptr_t     legacy_send_fn;
    uintptr_t     legacy_recv_fn;
    uintptr_t     core_send_fn;
    uintptr_t     core_recv_fn;
    int32_t       legacy_send_vt_slot;
    int32_t       core_send_vt_slot;
    bool          has_legacy;
    bool          has_core;
} BfDiscoveredSymbols;

typedef struct BfDecodedPacket {
    uint64_t  seq;
    char      cmd[1024];
    uint32_t  cmd_len;
    uintptr_t body_ptr;
    uint32_t  body_len;
    bool      prefix_stripped;
    int32_t   layout_idx;
} BfDecodedPacket;

typedef void (*BfRecvWakeCb)(void *ctx);
typedef void (*BfStateChangeCb)(void *ctx, BfMsfKind kind, bool ready, const char *reason);

typedef struct BfAdapterRuntime {
    const BfMsfPlatform      *plat;
    const BfBinaryInspectOps *inspect;
    BfAdapterCompatCfg        cfg;
    BfDiscoveredSymbols       syms;
    BfMsfInstance             inst;
    uint32_t                  active_kind;
    const BfMsfOps           *active_ops;
    uint32_t                  conflict_detected;
    const char               *last_reason;
    struct BfPendingTable    *pending;
    struct BfMpscRing        *ring;
    char                      observed_uin[32];
    BfRecvWakeCb              recv_wake_cb;
    void                     *recv_wake_ctx;
    BfStateChangeCb           state_cb;
    void                     *state_ctx;
    BfHookSlot                recv_slot;
    BfHookSlot                capture_slots[2];
    bool                      hooks_installed;
    int32_t                   last_hook_rc;
    uint32_t                  last_hook_attempts;
    bool                      hook_target_is_core;
    int32_t                   recv_layout_idx;
    uint64_t                  rx_packets_ok;
    uint64_t                  rx_packets_bad;
    uint32_t                  v2_inflight_cbs;
    uint32_t                  shutdown_flag;
} BfAdapterRuntime;

/* Cross-compiler STL ABI readers (stl_abi.c) */
const BfStlOps *bf_stl_ops_get(BfStlAbiKind kind);
const BfStlOps *bf_stl_ops_default(void);
size_t          bf_stl_string_size(BfStlAbiKind kind);
bool            bf_stl_is_valid_ascii_cmd(const char *s, size_t len);
bool            bf_stl_read_ascii_cmd(const BfMsfPlatform *plat, BfStlAbiKind kind,
                                      uintptr_t obj_addr, char *out, size_t cap, uint32_t *out_len);

/* Zero-hardcoded-RVA symbol & singleton discovery (discovery.c) */
void bf_adapter_cfg_init_default(BfAdapterCompatCfg *cfg);
void bf_adapter_runtime_init(BfAdapterRuntime *rt, const BfMsfPlatform *plat,
                             const BfBinaryInspectOps *inspect, const BfAdapterCompatCfg *cfg);
int  bf_discovery_find_string_ref_x64(const BfModuleRange *mod, uintptr_t str_va,
                                      uintptr_t *out_refs, size_t max_refs, size_t *out_count);
int  bf_discovery_find_string_ref_arm64(const BfModuleRange *mod, uintptr_t str_va,
                                        uintptr_t *out_refs, size_t max_refs, size_t *out_count);
int  bf_discovery_find_string_ref(const BfModuleRange *mod, uintptr_t str_va,
                                  uintptr_t *out_refs, size_t max_refs, size_t *out_count);
int  bf_discovery_probe_all(const BfMsfPlatform *plat, const BfBinaryInspectOps *inspect,
                            const BfModuleRange *wrapper, const BfAdapterCompatCfg *cfg,
                            BfDiscoveredSymbols *out);
int  bf_discovery_scan_singleton(const BfMsfPlatform *plat, const BfModuleRange *wrapper,
                                 const BfDiscoveredSymbols *syms, BfMsfKind *out_kind,
                                 uintptr_t *out_primary_this);
int  bf_discovery_classify_this(BfAdapterRuntime *rt, uintptr_t candidate_this);

/* Inbound decode & trampoline hook (recv_hook.c) */
bool              bf_recv_decode_packet(const BfMsfPlatform *plat, BfMsfKind kind,
                                        BfStlAbiKind stl_abi, BfRecvPrefixMode prefix_mode,
                                        int32_t layout_hint, uintptr_t raw_arg,
                                        BfDecodedPacket *out);
int               bf_recv_on_inbound(BfAdapterRuntime *rt, uintptr_t raw_arg,
                                     uint64_t now_ms, bool *out_matched_reply);
void              bf_recv_set_active_runtime(BfAdapterRuntime *rt);
BfAdapterRuntime *bf_recv_get_active_runtime(void);
int               bf_recv_install_hook(BfAdapterRuntime *rt, uintptr_t target_fn, bool is_core);
int               bf_recv_uninstall_hook(BfAdapterRuntime *rt, uint32_t timeout_ms, int64_t *out_rem);
bool              bf_recv_probe_pages_readable(const BfMsfPlatform *plat, uintptr_t ptr, size_t len);
uint64_t          bf_recv_tls_mark_v2_reply(void);

/* V2 fu2::abi_400<16> callback bridge (ops_core.c) */
int      bf_send_v2_fu2_call(BfAdapterRuntime *rt, uintptr_t target_this, uintptr_t send_fn,
                             const BfSsoSendReq *req, uint64_t *out_seq);
uint32_t bf_fu2_get_active_calls(void);
void     bf_fu2_wait_active_drain(const BfMsfPlatform *plat, uint32_t max_ms);

/* Legacy & Core adapters (ops_legacy.c / ops_core.c) */
const BfMsfOps *bf_msf_ops_legacy(void);
const BfMsfOps *bf_msf_ops_core(void);
bool            bf_adapter_is_ready(const BfAdapterRuntime *rt, int32_t *out_reason_code, const char **out_reason_str);
bool            bf_adapter_read_uin(const BfMsfPlatform *plat, const BfAdapterCompatCfg *cfg,
                                    const BfMsfInstance *inst, char *out, size_t cap);

/* Dispatch validation (msf_dispatch.c) */
int bf_msf_dispatch_validate(const BfMsfPlatform *plat, const BfMsfOps *ops, const BfMsfInstance *inst);

#endif
