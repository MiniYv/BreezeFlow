#include "bf_msf_types.h"

#define BF_PENDING_CAP     1024u
#define BF_PENDING_CMD_MAX 128u

typedef struct BfPendingEntry {
    uint8_t  used;
    uint32_t cmd_hash;
    uint16_t cmd_len;
    uint64_t seq;
    uint64_t request_id;
    uint64_t expire_ms;
    char     cmd[BF_PENDING_CMD_MAX];
} BfPendingEntry;

typedef struct BfPendingTable {
    BfPendingEntry entries[BF_PENDING_CAP];
    uint32_t       count;
} BfPendingTable;

static uint32_t fnv1a(const char *s, uint32_t n) {
    uint32_t h = 2166136261u;
    for (uint32_t i = 0; i < n; i++) { h ^= (uint8_t)s[i]; h *= 16777619u; }
    return h;
}

void bf_pending_init(BfPendingTable *t) {
    if (t) bf_memzero(t, sizeof(*t));
}

int bf_pending_insert(BfPendingTable *t, const char *cmd, uint32_t cmd_len,
                      uint64_t seq, uint64_t request_id, uint64_t now_ms, uint32_t ttl_ms) {
    if (!t || !cmd || cmd_len == 0u || cmd_len > BF_PENDING_CMD_MAX) return BF_ERR_INVALID_ARG;
    if (t->count >= BF_PENDING_CAP) return BF_ERR_QUEUE_FULL;
    uint32_t h = fnv1a(cmd, cmd_len);
    uint32_t start = (h ^ (uint32_t)seq) & (BF_PENDING_CAP - 1u);
    for (uint32_t i = 0; i < BF_PENDING_CAP; i++) {
        BfPendingEntry *e = &t->entries[(start + i) & (BF_PENDING_CAP - 1u)];
        if (!e->used || e->expire_ms <= now_ms) {
            if (!e->used) t->count++;
            e->used = 1u; e->cmd_hash = h; e->cmd_len = (uint16_t)cmd_len;
            e->seq = seq; e->request_id = request_id;
            e->expire_ms = now_ms + (ttl_ms ? ttl_ms : 30000u);
            bf_memcpy(e->cmd, cmd, cmd_len);
            return BF_OK;
        }
    }
    return BF_ERR_QUEUE_FULL;
}

bool bf_pending_take(BfPendingTable *t, const char *cmd, uint32_t cmd_len,
                     uint64_t seq, uint64_t now_ms, uint64_t *out_req_id) {
    if (!t || !cmd || cmd_len == 0u || cmd_len > BF_PENDING_CMD_MAX) return false;
    uint32_t h = fnv1a(cmd, cmd_len);
    for (uint32_t i = 0; i < BF_PENDING_CAP; i++) {
        BfPendingEntry *e = &t->entries[i];
        if (!e->used) continue;
        if (e->expire_ms <= now_ms) { e->used = 0u; t->count--; continue; }
        if (e->seq == seq && e->cmd_hash == h && e->cmd_len == cmd_len &&
            bf_memcmp(e->cmd, cmd, cmd_len) == 0) {
            if (out_req_id) *out_req_id = e->request_id;
            e->used = 0u; t->count--;
            return true;
        }
    }
    return false;
}

uint32_t bf_pending_gc(BfPendingTable *t, uint64_t now_ms) {
    if (!t) return 0u;
    uint32_t removed = 0u;
    for (uint32_t i = 0; i < BF_PENDING_CAP; i++) {
        if (t->entries[i].used && t->entries[i].expire_ms <= now_ms) {
            t->entries[i].used = 0u; t->count--; removed++;
        }
    }
    return removed;
}
