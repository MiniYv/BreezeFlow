#include "ams1_frame.h"
#include "bf_msf_types.h"

static void wr_le16(uint8_t *p, uint16_t v) { p[0] = (uint8_t)v; p[1] = (uint8_t)(v >> 8); }
static void wr_le32(uint8_t *p, uint32_t v) { for (int i = 0; i < 4; i++) p[i] = (uint8_t)(v >> (i * 8)); }
static void wr_le64(uint8_t *p, uint64_t v) { for (int i = 0; i < 8; i++) p[i] = (uint8_t)(v >> (i * 8)); }
static uint16_t rd_le16(const uint8_t *p) { return (uint16_t)((uint16_t)p[0] | ((uint16_t)p[1] << 8)); }
static uint32_t rd_le32(const uint8_t *p) {
    uint32_t v = 0;
    for (int i = 0; i < 4; i++) v |= ((uint32_t)p[i] << (i * 8));
    return v;
}
static uint64_t rd_le64(const uint8_t *p) {
    uint64_t v = 0;
    for (int i = 0; i < 8; i++) v |= ((uint64_t)p[i] << (i * 8));
    return v;
}

static bool op_allowed_on_channel(uint16_t op, BfMsfChannel ch) {
    if (op == BF_OP_HELLO || op == BF_OP_AUTH_REQ || op == BF_OP_AUTH_OK ||
        op == BF_OP_PING || op == BF_OP_PONG || op == BF_OP_ERROR) return true;
    if (ch == BF_CHAN_CTRL) {
        return op == BF_OP_STATE_UPDATE || op == BF_OP_DETACH ||
               op == BF_OP_DETACH_OK || op == BF_OP_DETACH_BUSY || op == BF_OP_DIAG_DUMP ||
               op == BF_OP_SEND_SSO || op == BF_OP_SEND_ACK;
    }
    return op == BF_OP_SEND_REPLY || op == BF_OP_RECV_PACKET || op == BF_OP_QUEUE_OVERFLOW;
}

void bf_frame_encode_header(const BfMsfFrameHeader *hdr, uint8_t out[48]) {
    out[0] = BF_MSF_MAGIC_0; out[1] = BF_MSF_MAGIC_1;
    out[2] = BF_MSF_MAGIC_2; out[3] = BF_MSF_MAGIC_3;
    wr_le16(out + 4, hdr->version);
    wr_le16(out + 6, hdr->op);
    wr_le32(out + 8, hdr->flags);
    wr_le32(out + 12, (uint32_t)hdr->status);
    wr_le64(out + 16, hdr->request_id);
    wr_le64(out + 24, hdr->seq);
    wr_le32(out + 32, hdr->cmd_len);
    wr_le32(out + 36, hdr->meta_len);
    wr_le32(out + 40, hdr->body_len);
    wr_le32(out + 44, hdr->reserved);
}

int bf_frame_decode_header(const uint8_t in[48], BfMsfPeerRole role, BfMsfChannel ch,
                           bool authenticated, BfMsfFrameHeader *out, uint64_t *out_total) {
    if (!in || !out || !out_total) return BF_ERR_INVALID_ARG;
    if (in[0] != BF_MSF_MAGIC_0 || in[1] != BF_MSF_MAGIC_1 ||
        in[2] != BF_MSF_MAGIC_2 || in[3] != BF_MSF_MAGIC_3) return BF_ERR_PROTOCOL;

    BfMsfFrameHeader h;
    bf_memcpy(h.magic, in, 4u);
    h.version = rd_le16(in + 4);
    h.op = rd_le16(in + 6);
    h.flags = rd_le32(in + 8);
    h.status = (int32_t)rd_le32(in + 12);
    h.request_id = rd_le64(in + 16);
    h.seq = rd_le64(in + 24);
    h.cmd_len = rd_le32(in + 32);
    h.meta_len = rd_le32(in + 36);
    h.body_len = rd_le32(in + 40);
    h.reserved = rd_le32(in + 44);

    if (h.version != BF_MSF_PROTO_VERSION || h.reserved != 0u) return BF_ERR_PROTOCOL;
    if ((h.flags & ~BF_MSF_FLAG_KNOWN_MASK) != 0u) return BF_ERR_PROTOCOL;
    if (h.cmd_len > BF_MSF_MAX_CMD_LEN || h.meta_len > BF_MSF_MAX_META_LEN ||
        h.body_len > BF_MSF_MAX_BODY_LEN) return BF_ERR_FRAME_TOO_LARGE;

    if (!authenticated) {
        bool ok_op = (role == BF_ROLE_SERVER)
            ? (h.op == BF_OP_AUTH_REQ)
            : (h.op == BF_OP_HELLO || h.op == BF_OP_AUTH_OK || h.op == BF_OP_ERROR);
        if (!ok_op) return BF_ERR_AUTH_REQUIRED;
        if (h.cmd_len != 0u || h.body_len != 0u || h.meta_len > BF_MSF_PREAUTH_META_MAX)
            return BF_ERR_FRAME_TOO_LARGE;
    } else if (!op_allowed_on_channel(h.op, ch)) {
        return BF_ERR_WRONG_CHANNEL;
    }

    uint64_t total = (uint64_t)h.cmd_len + (uint64_t)h.meta_len + (uint64_t)h.body_len;
    if (total > BF_MSF_MAX_PAYLOAD_LEN) return BF_ERR_FRAME_TOO_LARGE;
    *out = h;
    *out_total = total;
    return BF_OK;
}

bool bf_frame_cmd_valid(const uint8_t *cmd, uint32_t cmd_len) {
    if (cmd_len > BF_MSF_MAX_CMD_LEN || (cmd_len > 0u && !cmd)) return false;
    for (uint32_t i = 0; i < cmd_len; i++) {
        if (cmd[i] == 0u) return false;
    }
    return true;
}
