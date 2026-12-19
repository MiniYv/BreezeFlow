#ifndef BF_MSF_AMS1_FRAME_H
#define BF_MSF_AMS1_FRAME_H

#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>

#define BF_MSF_MAGIC_0          0x41u /* 'A' */
#define BF_MSF_MAGIC_1          0x4Du /* 'M' */
#define BF_MSF_MAGIC_2          0x53u /* 'S' */
#define BF_MSF_MAGIC_3          0x31u /* '1' */
#define BF_MSF_PROTO_VERSION    1u
#define BF_MSF_HEADER_BYTES     48u

#define BF_MSF_MAX_CMD_LEN      4096u
#define BF_MSF_MAX_META_LEN     65536u
#define BF_MSF_MAX_BODY_LEN     16777216u
#define BF_MSF_MAX_PAYLOAD_LEN  (BF_MSF_MAX_CMD_LEN + BF_MSF_MAX_META_LEN + BF_MSF_MAX_BODY_LEN)
#define BF_MSF_PREAUTH_META_MAX 8192u

#define BF_MSF_FLAG_IS_RESPONSE (1u << 0)
#define BF_MSF_FLAG_SEQ_PENDING (1u << 1)
#define BF_MSF_FLAG_NO_REPLY    (1u << 2)
#define BF_MSF_FLAG_TRUNCATED   (1u << 3)
#define BF_MSF_FLAG_KNOWN_MASK  0x0000000Fu

typedef enum BfMsfOpcode {
    BF_OP_HELLO          = 0x0001,
    BF_OP_AUTH_REQ       = 0x0002,
    BF_OP_AUTH_OK        = 0x0003,
    BF_OP_STATE_UPDATE   = 0x0004,
    BF_OP_PING           = 0x0010,
    BF_OP_PONG           = 0x0011,
    BF_OP_DETACH         = 0x0013,
    BF_OP_DETACH_OK      = 0x0014,
    BF_OP_DETACH_BUSY    = 0x0015,
    BF_OP_DIAG_DUMP      = 0x0016,
    BF_OP_SEND_SSO       = 0x0020,
    BF_OP_SEND_ACK       = 0x0021,
    BF_OP_SEND_REPLY     = 0x0022,
    BF_OP_RECV_PACKET    = 0x0023,
    BF_OP_QUEUE_OVERFLOW = 0x0024,
    BF_OP_ERROR          = 0x00FF
} BfMsfOpcode;

typedef enum BfMsfChannel {
    BF_CHAN_CTRL = 1,
    BF_CHAN_RECV = 2
} BfMsfChannel;

typedef enum BfMsfPeerRole {
    BF_ROLE_SERVER = 1,
    BF_ROLE_CLIENT = 2
} BfMsfPeerRole;

typedef struct BfMsfFrameHeader {
    uint8_t  magic[4];
    uint16_t version;
    uint16_t op;
    uint32_t flags;
    int32_t  status;
    uint64_t request_id;
    uint64_t seq;
    uint32_t cmd_len;
    uint32_t meta_len;
    uint32_t body_len;
    uint32_t reserved;
} BfMsfFrameHeader;

_Static_assert(sizeof(BfMsfFrameHeader) == 48, "BfMsfFrameHeader must be 48 bytes");
_Static_assert(offsetof(BfMsfFrameHeader, version)    == 4,  "version offset mismatch");
_Static_assert(offsetof(BfMsfFrameHeader, op)         == 6,  "op offset mismatch");
_Static_assert(offsetof(BfMsfFrameHeader, flags)      == 8,  "flags offset mismatch");
_Static_assert(offsetof(BfMsfFrameHeader, status)     == 12, "status offset mismatch");
_Static_assert(offsetof(BfMsfFrameHeader, request_id) == 16, "request_id offset mismatch");
_Static_assert(offsetof(BfMsfFrameHeader, seq)        == 24, "seq offset mismatch");
_Static_assert(offsetof(BfMsfFrameHeader, cmd_len)    == 32, "cmd_len offset mismatch");
_Static_assert(offsetof(BfMsfFrameHeader, meta_len)   == 36, "meta_len offset mismatch");
_Static_assert(offsetof(BfMsfFrameHeader, body_len)   == 40, "body_len offset mismatch");
_Static_assert(offsetof(BfMsfFrameHeader, reserved)   == 44, "reserved offset mismatch");

void bf_frame_encode_header(const BfMsfFrameHeader *hdr, uint8_t out[48]);
int  bf_frame_decode_header(const uint8_t in[48], BfMsfPeerRole role, BfMsfChannel ch,
                            bool authenticated, BfMsfFrameHeader *out, uint64_t *out_total);
bool bf_frame_cmd_valid(const uint8_t *cmd, uint32_t cmd_len);

#endif
