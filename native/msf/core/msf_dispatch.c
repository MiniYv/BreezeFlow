#include "bf_msf_platform.h"

int bf_msf_dispatch_validate(const BfMsfPlatform *plat, const BfMsfOps *ops, const BfMsfInstance *inst) {
    if (!plat || !plat->read_safe || !ops || !inst) return BF_ERR_INVALID_ARG;
    if (inst->kind == BF_MSF_UNKNOWN || ops->kind != inst->kind) return BF_ERR_INVALID_ARG;
    if (inst->primary_this == 0u || inst->primary_vtable == 0u) return BF_ERR_NOT_READY;

    uintptr_t vptr0 = 0;
    if (!plat->read_safe(plat->ctx, inst->primary_this, &vptr0, sizeof(vptr0))) return BF_ERR_NOT_READY;
    if (vptr0 != inst->primary_vtable) return BF_ERR_INVALID_ARG;

    if (inst->kind == BF_MSF_LEGACY) {
        if (inst->api_offset == 0u) {
            if (inst->api_this != inst->primary_this) return BF_ERR_INVALID_ARG;
            return BF_OK;
        }
        if (inst->api_vtable == 0u || inst->primary_this > UINTPTR_MAX - inst->api_offset ||
            inst->api_this != inst->primary_this + inst->api_offset) {
            return BF_ERR_INVALID_ARG;
        }
        uintptr_t lvp1 = 0;
        if (!plat->read_safe(plat->ctx, inst->api_this, &lvp1, sizeof(lvp1))) return BF_ERR_NOT_READY;
        if (lvp1 != inst->api_vtable) return BF_ERR_INVALID_ARG;
        return BF_OK;
    }

    if (inst->api_vtable == 0u) return BF_ERR_INVALID_ARG;
    if (inst->api_offset == 0u && inst->api_vtable != inst->primary_vtable) return BF_ERR_INVALID_ARG;
    if (inst->primary_this > UINTPTR_MAX - inst->api_offset) return BF_ERR_INVALID_ARG;
    if (inst->api_this != inst->primary_this + inst->api_offset) return BF_ERR_INVALID_ARG;

    uintptr_t vptr1 = 0;
    if (!plat->read_safe(plat->ctx, inst->api_this, &vptr1, sizeof(vptr1))) return BF_ERR_NOT_READY;
    if (vptr1 != inst->api_vtable) return BF_ERR_INVALID_ARG;

    if (inst->sign_cb_offset == 0u || inst->primary_this > UINTPTR_MAX - inst->sign_cb_offset) return BF_ERR_NOT_READY;
    uintptr_t sign_cb = 0;
    if (!plat->read_safe(plat->ctx, inst->primary_this + inst->sign_cb_offset, &sign_cb, sizeof(sign_cb))) return BF_ERR_NOT_READY;
    if (sign_cb == 0u) return BF_ERR_NOT_READY;
    return BF_OK;
}

int bf_msf_dispatch_send(const BfMsfPlatform *plat, const BfMsfOps *ops,
                         const BfMsfInstance *inst, void *ctx,
                         const BfSsoSendReq *req, uint64_t *out_seq) {
    int rc = bf_msf_dispatch_validate(plat, ops, inst);
    if (rc != BF_OK) return rc;
    if (!ops->send_sso || !req || !out_seq) return BF_ERR_INVALID_ARG;
    return ops->send_sso(inst, ctx, req, out_seq);
}
