#include "bf_msf_platform.h"
#include "ams1_frame.h"

#define BF_MPSC_DEFAULT_CAP_FRAMES 512u
#define BF_MPSC_DEFAULT_CAP_BYTES  (32u * 1024u * 1024u)

typedef struct BfMpscSlot {
    uint32_t state;
    uint16_t op;
    int32_t  status;
    uint64_t request_id;
    uint64_t seq;
    uint32_t cmd_len;
    uint32_t body_len;
    size_t   arena_off;
} BfMpscSlot;

typedef struct BfMpscRing {
    const BfMsfPlatform *plat;
    BfMpscSlot          *slots;
    uint8_t             *arena;
    uint32_t             cap_frames;
    size_t               cap_bytes;
    uint32_t             head;
    uint32_t             tail;
    uint32_t             arena_lock;
    size_t               arena_used;
    size_t               arena_tail;
    uint64_t             dropped_total;
    uint64_t             dropped_delta;
    uint64_t             last_overflow_ms;
} BfMpscRing;

void bf_mpsc_destroy(BfMpscRing *r);

int bf_mpsc_init(BfMpscRing *r, const BfMsfPlatform *plat, uint32_t cap_frames, size_t cap_bytes) {
    if (!r || !plat || !plat->alloc || !plat->free) return BF_ERR_INVALID_ARG;
    bf_memzero(r, sizeof(*r));
    r->plat = plat;
    r->cap_frames = cap_frames ? cap_frames : BF_MPSC_DEFAULT_CAP_FRAMES;
    r->cap_bytes = cap_bytes ? cap_bytes : BF_MPSC_DEFAULT_CAP_BYTES;
    if ((r->cap_frames & (r->cap_frames - 1u)) != 0u) return BF_ERR_INVALID_ARG;
    r->slots = (BfMpscSlot *)plat->alloc(plat->ctx, (size_t)r->cap_frames * sizeof(BfMpscSlot));
    r->arena = (uint8_t *)plat->alloc(plat->ctx, r->cap_bytes);
    if (!r->slots || !r->arena) { bf_mpsc_destroy(r); return BF_ERR_NO_MEM; }
    bf_memzero(r->slots, (size_t)r->cap_frames * sizeof(BfMpscSlot));
    return BF_OK;
}

void bf_mpsc_destroy(BfMpscRing *r) {
    if (!r || !r->plat) return;
    if (r->slots) { r->plat->free(r->plat->ctx, r->slots); r->slots = NULL; }
    if (r->arena) { r->plat->free(r->plat->ctx, r->arena); r->arena = NULL; }
}

static void record_drop(BfMpscRing *r) {
    BF_ATOMIC_ADD_U64(&r->dropped_total, 1u);
    BF_ATOMIC_ADD_U64(&r->dropped_delta, 1u);
}

static void copy_to_ring(uint8_t *arena, size_t cap, size_t off, const uint8_t *src, size_t n) {
    if (n == 0u) return;
    size_t first = cap - off;
    if (first >= n) bf_memcpy(arena + off, src, n);
    else { bf_memcpy(arena + off, src, first); bf_memcpy(arena, src + first, n - first); }
}

static void copy_from_ring(const uint8_t *arena, size_t cap, size_t off, uint8_t *dst, size_t n) {
    if (n == 0u) return;
    size_t first = cap - off;
    if (first >= n) bf_memcpy(dst, arena + off, n);
    else { bf_memcpy(dst, arena + off, first); bf_memcpy(dst + first, arena, n - first); }
}

bool bf_mpsc_try_push_ex(BfMpscRing *r, uint16_t op, uint64_t req_id, uint64_t seq, int32_t status,
                         const uint8_t *cmd, uint32_t cmd_len, const uint8_t *body, uint32_t body_len) {
    if (!r || !r->slots || !r->arena) return false;
    if (cmd_len > BF_MSF_MAX_CMD_LEN || body_len > BF_MSF_MAX_BODY_LEN) { record_drop(r); return false; }
    size_t need = (size_t)cmd_len + (size_t)body_len;
    if (need > r->cap_bytes) { record_drop(r); return false; }

    /* Bounded 64-step CAS spin: drop-newest on contention, never block host QQ callback threads. */
    bool locked = false;
    for (int i = 0; i < 64; i++) {
        uint32_t exp = 0u;
        if (BF_ATOMIC_CAS_U32(&r->arena_lock, &exp, 1u)) { locked = true; break; }
    }
    if (!locked) { record_drop(r); return false; }

    uint32_t head = BF_ATOMIC_LOAD_U32(&r->head);
    if ((uint32_t)(r->tail - head) >= r->cap_frames || (r->cap_bytes - r->arena_used) < need) {
        BF_ATOMIC_STORE_U32(&r->arena_lock, 0u);
        record_drop(r);
        return false;
    }

    BfMpscSlot *s = &r->slots[r->tail & (r->cap_frames - 1u)];
    size_t off = r->arena_tail;
    copy_to_ring(r->arena, r->cap_bytes, off, cmd, cmd_len);
    copy_to_ring(r->arena, r->cap_bytes, (off + cmd_len) % r->cap_bytes, body, body_len);
    s->op = op; s->status = status; s->request_id = req_id; s->seq = seq;
    s->cmd_len = cmd_len; s->body_len = body_len; s->arena_off = off;
    r->arena_tail = (off + need) % r->cap_bytes;
    r->arena_used += need;
    BF_ATOMIC_STORE_U32(&s->state, 2u);
    r->tail++;
    BF_ATOMIC_STORE_U32(&r->arena_lock, 0u);
    return true;
}

bool bf_mpsc_try_push(BfMpscRing *r, uint16_t op, uint64_t req_id, uint64_t seq,
                      const uint8_t *cmd, uint32_t cmd_len, const uint8_t *body, uint32_t body_len) {
    return bf_mpsc_try_push_ex(r, op, req_id, seq, 0, cmd, cmd_len, body, body_len);
}

bool bf_mpsc_pop_ex(BfMpscRing *r, uint16_t *op, uint64_t *req_id, uint64_t *seq, int32_t *status,
                    uint8_t *cmd_out, uint32_t cmd_cap, uint32_t *cmd_len,
                    uint8_t *body_out, uint32_t body_cap, uint32_t *body_len) {
    if (!r || !r->slots) return false;
    uint32_t exp = 0u;
    while (!BF_ATOMIC_CAS_U32(&r->arena_lock, &exp, 1u)) { exp = 0u; }
    if (r->head == r->tail) { BF_ATOMIC_STORE_U32(&r->arena_lock, 0u); return false; }

    BfMpscSlot *s = &r->slots[r->head & (r->cap_frames - 1u)];
    if (s->cmd_len > cmd_cap || s->body_len > body_cap) {
        BF_ATOMIC_STORE_U32(&r->arena_lock, 0u);
        return false;
    }
    copy_from_ring(r->arena, r->cap_bytes, s->arena_off, cmd_out, s->cmd_len);
    copy_from_ring(r->arena, r->cap_bytes, (s->arena_off + s->cmd_len) % r->cap_bytes, body_out, s->body_len);
    if (op) *op = s->op;
    if (req_id) *req_id = s->request_id;
    if (seq) *seq = s->seq;
    if (status) *status = s->status;
    if (cmd_len) *cmd_len = s->cmd_len;
    if (body_len) *body_len = s->body_len;
    r->arena_used -= ((size_t)s->cmd_len + (size_t)s->body_len);
    BF_ATOMIC_STORE_U32(&s->state, 0u);
    BF_ATOMIC_STORE_U32(&r->head, r->head + 1u);
    BF_ATOMIC_STORE_U32(&r->arena_lock, 0u);
    return true;
}

bool bf_mpsc_pop(BfMpscRing *r, uint16_t *op, uint64_t *req_id, uint64_t *seq,
                 uint8_t *cmd_out, uint32_t cmd_cap, uint32_t *cmd_len,
                 uint8_t *body_out, uint32_t body_cap, uint32_t *body_len) {
    return bf_mpsc_pop_ex(r, op, req_id, seq, NULL, cmd_out, cmd_cap, cmd_len, body_out, body_cap, body_len);
}

bool bf_mpsc_take_overflow(BfMpscRing *r, uint64_t now_ms, uint64_t *out_total, uint64_t *out_delta) {
    if (!r) return false;
    if (BF_ATOMIC_LOAD_U64(&r->dropped_delta) == 0u) return false;
    if (r->last_overflow_ms != 0u && now_ms < r->last_overflow_ms + 200u) return false;
    uint64_t delta = BF_ATOMIC_EXCHANGE_U64(&r->dropped_delta, 0u);
    if (delta == 0u) return false;
    r->last_overflow_ms = now_ms;
    if (out_total) *out_total = BF_ATOMIC_LOAD_U64(&r->dropped_total);
    if (out_delta) *out_delta = delta;
    return true;
}
