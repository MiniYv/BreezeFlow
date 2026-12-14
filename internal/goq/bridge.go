package main

// bridge.go — the Go half of the napi invoke thread bridge.
//
// The napi basic APIs are not thread-safe: they must run on the JS thread that
// created the napi_env. goq's serve loop runs on a Go goroutine, so a direct
// napi call from there crashes QQ. The bridge instead posts one call (fn index
// + typed args) into a C-owned shared buffer and blocks until the C side runs it
// on the JS thread (from the napi string detour) and writes back the result.
//
// This file is pure Go: it holds the fn-index table, the request/result shapes,
// and the Bridge methods the Engine calls. The cgo half (bridge_cgo.go) assigns
// Bridge.submit to the real shared-memory submit; the !cgo build never builds a
// Bridge, so every bridged Engine method fails fast with ErrNoBridge instead of
// hanging. The submit is synchronous with a timeout: a missed detour returns an
// error, never a permanent block.

import (
	"fmt"
	"os"
	"strconv"
	"sync/atomic"
	"time"
)

// BridgeFn is the wire index of one napi primitive. The C side maps the same
// index to its own resolved function pointer. The order MUST match the C
// GOQ_FN_* enum one-for-one; never reorder one side without the other.
type BridgeFn uint32

const (
	FNGetGlobal BridgeFn = iota
	FNGetNamedProperty
	FNGetValueStringUTF8
	FNCreateStringUTF8
	FNCallFunction
	FNGetUndefined
	FNGetNull
	FNCreateObject
	FNSetNamedProperty
	FNCreateInt32
	FNGetValueInt32
	FNCreateFunction
	FNCreateArray
	FNSetElement
	FNGetSession
	FNGetMsgs
	FNGetWrapperPath
	FNDeleteReference
	FNAwait
	fnCount
)

// bridgeArgs carries one call's arguments. Which fields are live depends on fn;
// zero/empty fields are ignored by the C side.
type bridgeArgs struct {
	v0, v1 NapiValue
	argv   []NapiValue
	i32    int32
	str    string
}

// bridgeRes carries one call's result.
type bridgeRes struct {
	status NapiStatus
	value  NapiValue
	i32    int32
	str    string
}

// ErrNoBridge means no shared-memory port has been handed by C (pure-Go build,
// or the shell has not offered napi yet). It is a fast, non-blocking failure so
// atoms with a non-napi fallback keep working.
var ErrNoBridge = fmt.Errorf("napi: bridge unavailable")

// errBridgeTimeout means the JS thread did not run the request before the
// deadline. It is returned instead of blocking forever.
var errBridgeTimeout = fmt.Errorf("napi: bridge timeout")

// errPromiseRejected means an awaited native promise rejected instead of
// resolving; it surfaces as an error so the caller can read the reason rather
// than mistaking it for a hang.
var errPromiseRejected = fmt.Errorf("napi: promise rejected")

// errBridgeArgTooBig means an argument (string or argv) exceeded the shared
// buffer caps the C side allocated.
var errBridgeArgTooBig = fmt.Errorf("napi: bridge argument too big")

// errBridgeBusy means a low-priority listener submit lost the lock to an atom's
// bridge call and was dropped instead of blocking it.
var errBridgeBusy = fmt.Errorf("napi: bridge busy")

// defaultBridgeTimeout bounds one promise await (not one napi primitive). QQ's
// string detour fires constantly, so a healthy process answers in well under a
// second; the bound only caps the hang when wrapper.node is missing or the
// channel is wedged.
const defaultBridgeTimeout = 15 * time.Second

// submitTimeout bounds ONE napi primitive. A primitive runs in <1ms on a healthy
// JS thread; the bound only exists so a submit fails fast (errBridgeTimeout)
// when the JS thread stops serving the bridge (an unresolved in-flight promise
// blocks it), instead of tripping QQ's ~6s watchdog and crashing the process.
const submitTimeout = 3 * time.Second

// bridgeTimeout reads the timeout override, if any. Kept behind an env var so a
// slow machine can raise it without a rebuild.
func bridgeTimeout() time.Duration {
	if s := os.Getenv("BF_GOQ_BRIDGE_TIMEOUT_MS"); s != "" {
		if ms, err := strconv.Atoi(s); err == nil && ms > 0 {
			return time.Duration(ms) * time.Millisecond
		}
	}
	return defaultBridgeTimeout
}

// globalBridge is the single C-owned shared buffer, registered by
// goq_recv_bridge. There is exactly one napi_env, so one bridge serves the
// whole process. atomic.Pointer makes the handoff order-independent: the shell
// may offer the bridge before or after boot builds the Engine.
var globalBridge atomic.Pointer[Bridge]

// Bridge is one shared-memory port plus its submit primitive. submit and
// readEvent are assigned by the cgo build; the !cgo build never creates a
// Bridge with either, so every bridged Engine method fails fast with
// ErrNoBridge.
type Bridge struct {
	timeout time.Duration
	submit  func(fn BridgeFn, a bridgeArgs) (bridgeRes, error)
	// readEvent drains one callback event from the shared channel (cgo-assigned;
	// nil in the !cgo build). It is only ever called from the pump goroutine.
	readEvent func() (*CallbackEvent, error)
	// hub routes callback events to waiting promise-awaits (and, later, the
	// listener handlers).
	hub *callbackHub
}

// setBridge stores the port handed by C.
func setBridge(br *Bridge) { globalBridge.Store(br) }

// currentBridge returns the registered port, or nil when none has been handed.
func currentBridge() *Bridge { return globalBridge.Load() }

// submitOne runs one request. It is the only place Engine-visible code blocks
// on the JS thread.
func (b *Bridge) submitOne(fn BridgeFn, a bridgeArgs) (bridgeRes, error) {
	if b == nil || b.submit == nil {
		return bridgeRes{}, ErrNoBridge
	}
	return b.submit(fn, a)
}

func (b *Bridge) getGlobal() (NapiValue, error) {
	res, err := b.submitOne(FNGetGlobal, bridgeArgs{})
	if err != nil {
		return 0, err
	}
	if res.status != NapiOK {
		return 0, statusErr("get_global", res.status)
	}
	return res.value, nil
}

func (b *Bridge) getNamedProperty(obj NapiValue, name string) (NapiValue, error) {
	res, err := b.submitOne(FNGetNamedProperty, bridgeArgs{v0: obj, str: name})
	if err != nil {
		return 0, err
	}
	if res.status != NapiOK {
		return 0, statusErr("get_named_property "+name, res.status)
	}
	return res.value, nil
}

func (b *Bridge) setNamedProperty(obj NapiValue, name string, val NapiValue) error {
	res, err := b.submitOne(FNSetNamedProperty, bridgeArgs{v0: obj, v1: val, str: name})
	if err != nil {
		return err
	}
	if res.status != NapiOK {
		return statusErr("set_named_property "+name, res.status)
	}
	return nil
}

func (b *Bridge) callFunction(recv, fn NapiValue, argv []NapiValue) (NapiValue, error) {
	res, err := b.submitOne(FNCallFunction, bridgeArgs{v0: recv, v1: fn, argv: argv})
	if err != nil {
		return 0, err
	}
	if res.status != NapiOK {
		return 0, statusErr("call_function", res.status)
	}
	return res.value, nil
}

func (b *Bridge) createString(s string) (NapiValue, error) {
	res, err := b.submitOne(FNCreateStringUTF8, bridgeArgs{str: s})
	if err != nil {
		return 0, err
	}
	if res.status != NapiOK {
		return 0, statusErr("create_string_utf8", res.status)
	}
	return res.value, nil
}

func (b *Bridge) readString(v NapiValue) (string, error) {
	res, err := b.submitOne(FNGetValueStringUTF8, bridgeArgs{v0: v})
	if err != nil {
		return "", err
	}
	if res.status != NapiOK {
		return "", statusErr("get_value_string_utf8", res.status)
	}
	return res.str, nil
}

func (b *Bridge) createObject() (NapiValue, error) {
	res, err := b.submitOne(FNCreateObject, bridgeArgs{})
	if err != nil {
		return 0, err
	}
	if res.status != NapiOK {
		return 0, statusErr("create_object", res.status)
	}
	return res.value, nil
}

func (b *Bridge) createInt32(v int32) (NapiValue, error) {
	res, err := b.submitOne(FNCreateInt32, bridgeArgs{i32: v})
	if err != nil {
		return 0, err
	}
	if res.status != NapiOK {
		return 0, statusErr("create_int32", res.status)
	}
	return res.value, nil
}

func (b *Bridge) getUndefined() (NapiValue, error) {
	res, err := b.submitOne(FNGetUndefined, bridgeArgs{})
	if err != nil {
		return 0, err
	}
	if res.status != NapiOK {
		return 0, statusErr("get_undefined", res.status)
	}
	return res.value, nil
}

func (b *Bridge) getNull() (NapiValue, error) {
	res, err := b.submitOne(FNGetNull, bridgeArgs{})
	if err != nil {
		return 0, err
	}
	if res.status != NapiOK {
		return 0, statusErr("get_null", res.status)
	}
	return res.value, nil
}

func (b *Bridge) readInt32(v NapiValue) (int32, error) {
	res, err := b.submitOne(FNGetValueInt32, bridgeArgs{v0: v})
	if err != nil {
		return 0, err
	}
	if res.status != NapiOK {
		return 0, statusErr("get_value_int32", res.status)
	}
	return res.i32, nil
}

// createFunction registers a native callback and pins it as a reference. name
// is the JS-visible function name; cbID is the callback id the C shell stores
// as the callback's user-data pointer and reports back in the event channel.
func (b *Bridge) createFunction(name string, cbID int32) (NapiValue, error) {
	res, err := b.submitOne(FNCreateFunction, bridgeArgs{str: name, i32: cbID})
	if err != nil {
		return 0, err
	}
	if res.status != NapiOK {
		return 0, statusErr("create_function "+name, res.status)
	}
	return res.value, nil
}

// createArray builds a JS array of the given length. The result is the pinned
// reference the C side wrote back; pass it to setElement unchanged.
func (b *Bridge) createArray(n int) (NapiValue, error) {
	res, err := b.submitOne(FNCreateArray, bridgeArgs{i32: int32(n)})
	if err != nil {
		return 0, err
	}
	if res.status != NapiOK {
		return 0, statusErr("create_array", res.status)
	}
	return res.value, nil
}

// setElement writes one index of an array. arr and val are pinned references;
// the C side dereferences both before napi_set_element.
func (b *Bridge) setElement(arr NapiValue, idx uint32, val NapiValue) error {
	res, err := b.submitOne(FNSetElement, bridgeArgs{v0: arr, v1: val, i32: int32(idx)})
	if err != nil {
		return err
	}
	if res.status != NapiOK {
		return statusErr("set_element", res.status)
	}
	return nil
}

// getSession returns the C-held napi_ref to QQ's session object. The C side
// already pinned it (g_session_ref) when it captured getNTWrapperSession, so the
// word is handed over directly instead of re-pinning.
func (b *Bridge) getSession() (NapiValue, error) {
	res, err := b.submitOne(FNGetSession, bridgeArgs{})
	if err != nil {
		return 0, err
	}
	if res.status != NapiOK {
		return 0, statusErr("get_session", res.status)
	}
	return res.value, nil
}

// getMsgs returns the C-held napi_ref to QQ's message service.
func (b *Bridge) getMsgs() (NapiValue, error) {
	res, err := b.submitOne(FNGetMsgs, bridgeArgs{})
	if err != nil {
		return 0, err
	}
	if res.status != NapiOK {
		return 0, statusErr("get_msgs", res.status)
	}
	return res.value, nil
}

// getWrapperPath returns the filesystem path of wrapper.node, resolved by the C
// shell from its module handle (GetModuleFileNameA). grab session uses it to
// require the wrapper module without reading process.resourcesPath, whose napi
// getter throws.
func (b *Bridge) getWrapperPath() (string, error) {
	res, err := b.submitOne(FNGetWrapperPath, bridgeArgs{})
	if err != nil {
		return "", err
	}
	if res.status != NapiOK {
		return "", statusErr("get_wrapper_path", res.status)
	}
	return res.str, nil
}

// deleteReference drops one pinned reference (a refword handed back by getGlobal/
// getNamedProperty/createString/callFunction/createObject/createInt32/createArray/
// createFunction). Every such primitive pins a fresh napi_ref on the C side; a
// value that is read once and discarded must be released here so the references
// do not accumulate without bound across repeated interface probes.
func (b *Bridge) deleteReference(v NapiValue) error {
	res, err := b.submitOne(FNDeleteReference, bridgeArgs{v0: v})
	if err != nil {
		return err
	}
	if res.status != NapiOK {
		return statusErr("delete_reference", res.status)
	}
	return nil
}
