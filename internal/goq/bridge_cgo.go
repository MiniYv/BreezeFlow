//go:build cgo

package main

// bridge_cgo.go — the cgo half of the napi invoke thread bridge: the C shared
// buffer layout and the submit primitive that fills it, publishes the request,
// blocks for the JS thread and reads the result back.
//
// The struct below is the contract with the C side (breeze-v8.c). The C side
// allocates ONE page-aligned goq_bridge (VirtualAlloc), calls goq_recv_bridge to
// hand it over once (after goq_boot), and — from the napi string detour on the
// JS thread — polls state == 1 and runs the request with its own env and its
// own resolved napi pointers. It must transition state with Interlocked* (or an
// equivalent full barrier), never plain stores.

/*
#include <stdint.h>

// Inline string budget: stage-1 property names and UTF-8 string values are
// short; call_function argv is bounded to a small fixed maximum. The Go side
// uses len() on the arrays below, so no matching Go constant can drift.
#define GOQ_BRIDGE_STR   65536
#define GOQ_BRIDGE_ARGC  16

// fn indices — MUST match the Go BridgeFn enum in bridge.go one-for-one.
enum {
    GOQ_FN_GET_GLOBAL = 0,
    GOQ_FN_GET_NAMED_PROPERTY,
    GOQ_FN_GET_VALUE_STRING_UTF8,
    GOQ_FN_CREATE_STRING_UTF8,
    GOQ_FN_CALL_FUNCTION,
    GOQ_FN_GET_UNDEFINED,
    GOQ_FN_GET_NULL,
    GOQ_FN_CREATE_OBJECT,
    GOQ_FN_SET_NAMED_PROPERTY,
    GOQ_FN_CREATE_INT32,
    GOQ_FN_GET_VALUE_INT32,
    GOQ_FN_CREATE_FUNCTION,
    GOQ_FN_CREATE_ARRAY,
    GOQ_FN_SET_ELEMENT,
    GOQ_FN_COUNT
};

// napi_value is transported as an opaque word; the C side casts back to
// napi_value when calling. Handles are written by the JS thread and read back
// by the same thread on a later call, so the C side owns their lifetime (it may
// pin them with napi_create_reference if a raw value does not survive scope
// boundaries — see the report).
typedef struct goq_bridge_req {
    uint32_t  fn;      // GOQ_FN_* index
    uint32_t  argc;    // call_function argv count
    int32_t   i32;     // create_int32 value
    uint32_t  seq;     // caller generation, echoed into res.seq
    uintptr_t v0;      // obj | recv | value
    uintptr_t v1;      // val | fn
    uintptr_t argv[GOQ_BRIDGE_ARGC]; // call_function argv words (contiguous)
    uint32_t  str_len; // str byte length, excluding the NUL terminator
    char      str[GOQ_BRIDGE_STR];   // name | utf8 string, NUL-terminated
} goq_bridge_req;

typedef struct goq_bridge_res {
    int32_t   status;  // napi_status (0 = OK)
    uintptr_t value;   // napi_value result (0 = none)
    int32_t   i32;     // get_value_int32 result
    uint32_t  str_len; // get_value_string_utf8 byte length
    uint32_t  seq;     // req.seq this result answers
    char      str[GOQ_BRIDGE_STR];   // get_value_string_utf8 bytes, NUL-terminated
} goq_bridge_res;

// ---------------- callback event channel ----------------
//
// A native callback (registered via GOQ_FN_CREATE_FUNCTION) fires on the JS
// thread. The C side serializes its arguments into one ring slot and bumps
// write_seq; Go drains slots on one pump goroutine and bumps read_seq. The ring
// is single-producer (the JS-thread callback trampoline) / single-consumer (the
// Go pump). write_seq/read_seq are uint32 monotonic counters; the C side must
// update write_seq with InterlockedIncrement and read read_seq with an
// Interlocked barrier read (InterlockedCompareExchange(&x,0,0)); Go uses
// atomic.LoadUint32/StoreUint32. When the ring is full the C side drops the
// event (listeners tolerate loss; a dropped promise resolve is recovered by the
// await timeout).

#define GOQ_EVT_SLOTS  128
#define GOQ_EVT_ARGC   8
#define GOQ_EVT_STR    1024

// argument kinds the trampoline emits (napi typeof folded to these).
enum {
    GOQ_ARG_UNDEF = 0,
    GOQ_ARG_NULL,
    GOQ_ARG_BOOL,
    GOQ_ARG_NUMBER,
    GOQ_ARG_STRING,
    GOQ_ARG_OBJECT,
    GOQ_ARG_FUNCTION
};

// one serialized callback argument. ref is set only for object/function (pinned
// via napi_create_reference); primitives are inlined (str / i32) and carry no
// ref, matching the "string + number + object reference" stage-2 scope.
typedef struct goq_evt_arg {
    uintptr_t ref;      // napi_ref for GOQ_ARG_OBJECT/GOQ_ARG_FUNCTION, else 0
    int32_t   i32;      // GOQ_ARG_BOOL (0/1) or integral GOQ_ARG_NUMBER
    uint32_t  kind;     // GOQ_ARG_*
    uint32_t  str_len;  // GOQ_ARG_STRING byte length, excluding NUL
    char      str[GOQ_EVT_STR]; // GOQ_ARG_STRING bytes, NUL-terminated
} goq_evt_arg;

typedef struct goq_evt_slot {
    uint32_t    callback_id;
    uint32_t    argc;
    goq_evt_arg argv[GOQ_EVT_ARGC];
} goq_evt_slot;

typedef struct goq_evt_chan {
    uint32_t    write_seq;
    uint32_t    read_seq;
    goq_evt_slot slots[GOQ_EVT_SLOTS];
    uint32_t    dropped;
    uint32_t    reserved;
} goq_evt_chan;

// state: 0 idle, 1 pending (Go filled req), 2 running (C executing), 3 done (C
// filled res). 32-bit on every supported platform; the C side may declare it
// volatile LONG (Windows) or volatile int32_t — the layout is identical.
typedef struct goq_bridge {
    int32_t       state;
    goq_bridge_req req;
    goq_bridge_res res;
    goq_evt_chan  evt;   // callback event ring, C writes / Go reads
} goq_bridge;
*/
import "C"

import (
	"fmt"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"
)

// Bridge states, shared with the C side.
const (
	bridgeIdle    int32 = 0
	bridgePending int32 = 1
	bridgeRunning int32 = 2
	bridgeDone    int32 = 3
)

// bridgePollInterval is the sleep between callback-ring event polls.
const bridgePollInterval = time.Millisecond

// bridgeSubmitPoll is the tighter sleep between submit state polls so the next
// pipelined request is published while the JS thread is still draining a burst.
const bridgeSubmitPoll = 250 * time.Microsecond

//export goq_recv_bridge
func goq_recv_bridge(b *C.goq_bridge) {
	if b == nil {
		return
	}
	setBridge(newBridge(b))
}

// newBridge wraps the C-owned shared buffer into a Bridge whose submit and
// readEvent closures capture the state/req/res/evt pointers. It never blocks:
// the export must return quickly so it can run on the JS thread.
func newBridge(b *C.goq_bridge) *Bridge {
	state := (*int32)(unsafe.Pointer(&b.state))
	req := &b.req
	res := &b.res
	evt := &b.evt
	timeout := bridgeTimeout()
	br := &Bridge{timeout: timeout, hub: newCallbackHub()}
	// The bridge is a single slot shared by every goroutine (serve dispatch,
	// grab session, listener retry). Serialize submits so two callers cannot
	// clobber each other's request/results and time out. A submit uses the short
	// submitTimeout (one primitive); promise awaits use the longer br.timeout.
	var submitMu sync.Mutex
	br.submit = func(fn BridgeFn, a bridgeArgs) (bridgeRes, error) {
		submitMu.Lock()
		defer submitMu.Unlock()
		return submitC(state, req, res, submitTimeout, fn, a)
	}
	br.readEvent = func() (*CallbackEvent, error) {
		return readEventC(evt)
	}
	br.startPump()
	return br
}

// submitC runs one request through the shared buffer and blocks for the result.
// It is the only place that touches the C memory after registration.
func submitC(state *int32, req *C.goq_bridge_req, res *C.goq_bridge_res, timeout time.Duration, fn BridgeFn, a bridgeArgs) (bridgeRes, error) {
	deadline := time.Now().Add(timeout)

	// Acquire the single slot. A previous submit that timed out may have left
	// its call in flight; the JS thread finishes it later and writes done.
	// Results are tagged with req.seq: a done state whose res.seq does not
	// match this caller is a stale answer and is dropped before reuse.
acquire:
	for {
		st := atomic.LoadInt32(state)
		switch st {
		case bridgeIdle:
			// fall through to acquire
		case bridgeDone:
			// A previous call finished after its caller gave up. Drop the stale
			// result without reading it: it is not this caller's answer.
			clearRes(res)
			atomic.StoreInt32(state, bridgeIdle)
			continue
		case bridgePending, bridgeRunning:
			// A previous call is still queued or executing on the JS thread.
			if time.Now().After(deadline) {
				// Pending means the JS thread has not claimed it yet (claim is a
				// CAS 1->2). Releasing it is safe: a racing claim will see 0 and
				// skip the request, so a pending slot can never stay stuck.
				// Running (2) is never reset here: C owns req/res until done;
				// the next acquire will wait for done and drop the stale seq.
				if atomic.CompareAndSwapInt32(state, bridgePending, bridgeIdle) {
					diagLog(fmt.Sprintf("submitC timeout reclaimed pending fn=%d", int(fn)))
				} else {
					diagLog(fmt.Sprintf("submitC timeout state=%d fn=%d", atomic.LoadInt32(state), int(fn)))
				}
				return bridgeRes{}, errBridgeTimeout
			}
			time.Sleep(bridgeSubmitPoll)
			continue
		}
		break
	}

	mySeq := atomic.AddUint32(&bridgeSeq, 1)
	req.seq = C.uint32_t(mySeq)
	if !fillReq(req, fn, a) {
		atomic.StoreInt32(state, bridgeIdle)
		return bridgeRes{}, errBridgeArgTooBig
	}
	// Publish: the request bytes must be visible before state 0->1.
	atomic.StoreInt32(state, bridgePending)
	waitStart := time.Now()

	for {
		if atomic.LoadInt32(state) == bridgeDone {
			if uint32(res.seq) != mySeq {
				// Stale result from an abandoned request: discard and go back
				// to acquiring the slot for this request.
				clearRes(res)
				atomic.StoreInt32(state, bridgeIdle)
				diagLog(fmt.Sprintf("submitC dropped stale result fn=%d", int(fn)))
				goto acquire
			}
			if dt := time.Since(waitStart); dt > 50*time.Millisecond {
				diagLog(fmt.Sprintf("submitC wait=%dms fn=%d", dt.Milliseconds(), int(fn)))
			}
			out := readRes(res)
			// Clear the result slot as soon as it is consumed: the C side clears
			// it again on the next claim, but leaving a stale result word here
			// lets any reader that observes done before that claim see the old
			// value. Reset state only after the slot is empty.
			clearRes(res)
			atomic.StoreInt32(state, bridgeIdle)
			return out, nil
		}
		if time.Now().After(deadline) {
			// Same reclaim rule as above: only a still-pending request is safe
			// to release; a running one is left for the next caller to wait out.
			if atomic.CompareAndSwapInt32(state, bridgePending, bridgeIdle) {
				diagLog(fmt.Sprintf("submitC timeout reclaimed pending fn=%d", int(fn)))
			} else {
				diagLog(fmt.Sprintf("submitC timeout state=%d fn=%d", atomic.LoadInt32(state), int(fn)))
			}
			return bridgeRes{}, errBridgeTimeout
		}
		time.Sleep(bridgeSubmitPoll)
	}
}

// bridgeSeq is the generation tag carried by each request/result pair.
var bridgeSeq uint32

// clearRes zeroes one result struct so a stale result word is never observable
// between a completed call and the C side's next claim.
func clearRes(r *C.goq_bridge_res) {
	r.value = 0
	r.status = 0
	r.i32 = 0
	r.str_len = 0
	r.seq = 0
	r.str[0] = 0
}

// fillReq writes the Go arguments into the C request struct. It reports false
// when an argument exceeds a shared-buffer cap.
func fillReq(r *C.goq_bridge_req, fn BridgeFn, a bridgeArgs) bool {
	r.fn = C.uint32_t(fn)
	r.argc = C.uint32_t(len(a.argv))
	r.i32 = C.int32_t(a.i32)
	r.v0 = C.uintptr_t(a.v0)
	r.v1 = C.uintptr_t(a.v1)
	if len(a.argv) > len(r.argv) {
		return false
	}
	for i, v := range a.argv {
		r.argv[i] = C.uintptr_t(v)
	}
	if len(a.str) >= len(r.str) {
		return false
	}
	b := unsafe.Slice((*byte)(unsafe.Pointer(&r.str[0])), len(r.str))
	copy(b, a.str)
	b[len(a.str)] = 0
	r.str_len = C.uint32_t(len(a.str))
	return true
}

// readRes reads the C result struct back into a Go value.
func readRes(r *C.goq_bridge_res) bridgeRes {
	out := bridgeRes{
		status: NapiStatus(r.status),
		value:  NapiValue(uintptr(r.value)),
		i32:    int32(r.i32),
	}
	n := uint32(r.str_len)
	if int(n) > len(r.str)-1 {
		n = uint32(len(r.str) - 1)
	}
	out.str = string(unsafe.Slice((*byte)(unsafe.Pointer(&r.str[0])), int(n)))
	return out
}

// readEventC blocks until one callback event is available on the ring, decodes
// it, and advances read_seq. It is only ever called from the single pump
// goroutine (single consumer), so read_seq needs no lock beyond the atomic
// store. The producer writes a slot's bytes and then InterlockedIncrement's
// write_seq; the atomic.LoadUint32 below is the matching acquire.
func readEventC(evt *C.goq_evt_chan) (*CallbackEvent, error) {
	if evt == nil {
		return nil, ErrNoBridge
	}
	writeSeq := (*uint32)(unsafe.Pointer(&evt.write_seq))
	readSeq := (*uint32)(unsafe.Pointer(&evt.read_seq))
	slots := len(evt.slots) // GOQ_EVT_SLOTS, a power of two
	mask := uint32(slots - 1)
	for {
		r := atomic.LoadUint32(readSeq)
		w := atomic.LoadUint32(writeSeq)
		if w != r {
			ev := decodeSlot(&evt.slots[r&mask])
			atomic.StoreUint32(readSeq, r+1)
			if ev != nil {
				diagLog(fmt.Sprintf("readEvent got cb_id=%d argc=%d r=%d w=%d", ev.CallbackID, len(ev.Args), r, w))
			}
			return ev, nil
		}
		time.Sleep(bridgePollInterval)
	}
}

// decodeSlot reads one serialized callback slot back into a Go value. argc is
// clamped to the shared array bound; a string's byte length is clamped to the
// inline buffer (mirroring readRes above).
func decodeSlot(slot *C.goq_evt_slot) *CallbackEvent {
	argc := int(slot.argc)
	if argc > len(slot.argv) {
		argc = len(slot.argv)
	}
	ev := &CallbackEvent{CallbackID: uint32(slot.callback_id), Args: make([]CallbackArg, 0, argc)}
	for i := 0; i < argc; i++ {
		a := &slot.argv[i]
		arg := CallbackArg{
			Kind: ArgKind(uint32(a.kind)),
			Ref:  NapiValue(uintptr(a.ref)),
			I32:  int32(a.i32),
		}
		if arg.Kind == ArgString {
			n := int(a.str_len)
			if n > len(a.str)-1 {
				n = len(a.str) - 1
			}
			arg.Str = string(unsafe.Slice((*byte)(unsafe.Pointer(&a.str[0])), n))
		}
		ev.Args = append(ev.Args, arg)
	}
	return ev
}
