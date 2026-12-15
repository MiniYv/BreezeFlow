package main

// napi.go — the single call point for every napi operation.
//
// The C shell resolves the napi C ABI at runtime (GetProcAddress on wrapper.node
// on Windows, dlsym on Linux) and hands goq a VTable of function pointers plus
// the env. All atoms reach the native layer through Engine methods here; no
// atom constructs a call by hand.
//
// The thread-safe synchronous primitives (GetGlobal, GetNamedProperty,
// SetNamedProperty, CallFunction, String, ReadString, Object, Int32, ReadInt32,
// Undefined, Null) route through the invoke bridge (bridge.go): they post a
// request and block for the JS thread to run it, because a direct call from the
// serve goroutine crashes QQ. The remaining primitives still use the direct
// trampolines below (assigned by bindPrims / the !cgo stub); they are bridged
// in later stages.

import (
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

// VTable holds the napi C function pointers the shell resolved. Every field is
// one napi_* export; the names match the node C ABI. The listener-related ones
// (CreateFunction, DefineClass, GetCbInfo) are unused in stage 0 but declared
// now so the shell's handoff struct does not change shape later.
type VTable struct {
	GetGlobal         uintptr
	GetNamedProperty  uintptr
	SetNamedProperty  uintptr
	CallFunction      uintptr
	CreateStringUTF8  uintptr
	CreateArray       uintptr
	SetElement        uintptr
	GetStringUTF8     uintptr
	CreateObject      uintptr
	CreateInt32       uintptr
	GetUndefined      uintptr
	GetNull           uintptr
	CreateReference   uintptr
	GetReferenceValue uintptr
	OpenHandleScope   uintptr
	CloseHandleScope  uintptr
	CreateFunction    uintptr
	DefineClass       uintptr
	GetCbInfo         uintptr
}

// The primitive trampolines. Concrete implementations are assigned once by
// bindPrims (cgo build) or by the stub init (!cgo build). They take Go types
// and return NapiStatus so the engine methods read naturally.
var (
	pGetGlobal        func(env NapiEnv, out *NapiValue) NapiStatus
	pGetNamedProperty func(env NapiEnv, obj NapiValue, name string, out *NapiValue) NapiStatus
	pSetNamedProperty func(env NapiEnv, obj NapiValue, name string, val NapiValue) NapiStatus
	pCallFunction     func(env NapiEnv, recv, fn NapiValue, argv []NapiValue, out *NapiValue) NapiStatus
	pCreateStringUTF8 func(env NapiEnv, s string, out *NapiValue) NapiStatus
	pCreateArray      func(env NapiEnv, n int, out *NapiValue) NapiStatus
	pSetElement       func(env NapiEnv, arr NapiValue, idx uint32, val NapiValue) NapiStatus
	pGetStringUTF8    func(env NapiEnv, v NapiValue, out *string) NapiStatus
	pCreateObject     func(env NapiEnv, out *NapiValue) NapiStatus
	pCreateInt32      func(env NapiEnv, v int32, out *NapiValue) NapiStatus
	pGetUndefined     func(env NapiEnv, out *NapiValue) NapiStatus
	pGetNull          func(env NapiEnv, out *NapiValue) NapiStatus
	pCreateRef        func(env NapiEnv, v NapiValue, count uint32, out *NapiValue) NapiStatus
	pGetRefValue      func(env NapiEnv, ref NapiValue, out *NapiValue) NapiStatus
	pOpenScope        func(env NapiEnv, out *NapiValue) NapiStatus
	pCloseScope       func(env NapiEnv, scope NapiValue) NapiStatus
)

// ErrNoCgo is returned by every engine call when the library was built without
// cgo. The stub trampolines exist only so the pure-Go half compiles and can be
// unit-tested outside QQ.
var ErrNoCgo = fmt.Errorf("napi: built without cgo")

// Engine wraps one napi_env plus its VTable. There is a single napi env in the
// QQ process, so boot constructs exactly one Engine and hands it to every atom.
type Engine struct {
	env NapiEnv
	vt  *VTable
}

// NewEngine builds the engine the atoms share.
func NewEngine(env NapiEnv, vt *VTable) *Engine {
	return &Engine{env: env, vt: vt}
}

// Env returns the env handle, for atoms that must pass it on unchanged.
func (e *Engine) Env() NapiEnv { return e.env }

// GetGlobal returns the global object (window/globalThis).
func (e *Engine) GetGlobal() (NapiValue, error) {
	if br := currentBridge(); br != nil {
		return br.getGlobal()
	}
	return 0, ErrNoBridge
}

// protectedRefs holds long-lived ref words that must never be deleted by
// release(): deleting one twice or freeing a shared session ref hangs inside
// napi_delete_reference on QQ's JS thread (submitC timeout fn=17).
var (
	protectedMu   sync.Mutex
	protectedRefs = map[NapiValue]struct{}{}
)

func protectRef(v NapiValue) {
	if v == 0 {
		return
	}
	protectedMu.Lock()
	protectedRefs[v] = struct{}{}
	protectedMu.Unlock()
}

func isProtectedRef(v NapiValue) bool {
	protectedMu.Lock()
	_, ok := protectedRefs[v]
	protectedMu.Unlock()
	return ok
}

// GetSession returns the C-held napi_ref to QQ's session object. Atoms use this
// instead of reading globalThis.__bf_sess, whose value is a raw handle that dies
// when the detour's handle scope closes.
func (e *Engine) GetSession() (NapiValue, error) {
	if br := currentBridge(); br != nil {
		v, err := br.getSession()
		if err == nil {
			protectRef(v)
		}
		return v, err
	}
	return 0, ErrNoBridge
}

// GetMsgs returns the C-held napi_ref to QQ's message service.
func (e *Engine) GetMsgs() (NapiValue, error) {
	if br := currentBridge(); br != nil {
		v, err := br.getMsgs()
		if err == nil {
			protectRef(v)
		}
		return v, err
	}
	return 0, ErrNoBridge
}

// GetWrapperPath returns the filesystem path of wrapper.node resolved by the C
// shell from its module handle.
func (e *Engine) GetWrapperPath() (string, error) {
	if br := currentBridge(); br != nil {
		return br.getWrapperPath()
	}
	return "", ErrNoBridge
}

// sessionSel caches the first usable session found, so LiveSession does not
// re-run the service validation on every atom call. The cached word is a
// long-lived pinned ref owned elsewhere (g_session_ref is C-held, the grabbed
// session lives in grabState); this cache only remembers the chosen word and
// never releases it.
var sessionSel struct {
	mu   sync.Mutex
	sess NapiValue
	done bool
}

// LiveSession returns the first ready session: the validated grabbed session,
// else the C-held g_session_ref only when it passes the same group-ready check.
// The choice is cached; a re-grab clears the cache.
func (e *Engine) LiveSession() (NapiValue, error) {
	sessionSel.mu.Lock()
	defer sessionSel.mu.Unlock()
	if sessionSel.done {
		if sessionSel.sess != 0 {
			return sessionSel.sess, nil
		}
		return 0, ErrNoBridge
	}
	// Prefer the actively grabbed session.
	if sess, _, err := grabbedSession(); err == nil && sess != 0 {
		protectRef(sess)
		sessionSel.sess = sess
		sessionSel.done = true
		return sess, nil
	}
	// The C-held ref is captured on the first getNTWrapperSession call, which
	// can be a starter shell; accept it only when its services resolve.
	if sess, err := e.GetSession(); err == nil {
		if ok, reason := sessionReady(e, sess); ok {
			protectRef(sess)
			sessionSel.sess = sess
			sessionSel.done = true
			return sess, nil
		} else {
			diagLog(fmt.Sprintf("LiveSession C-held rejected: %s", reason))
		}
	}
	if sess, ok := e.waitGrabbed(); ok {
		protectRef(sess)
		sessionSel.sess = sess
		sessionSel.done = true
		return sess, nil
	}
	// No usable session yet; leave done=false so a later call retries (the
	// background grab may still be running).
	return 0, ErrNoBridge
}

// ResetSession clears the cached session so the next LiveSession re-reads from
// the C-held/grabbed sources. Called after a re-grab replaces the shell session
// with a wired one.
func (e *Engine) ResetSession() {
	sessionSel.mu.Lock()
	sessionSel.sess = 0
	sessionSel.done = false
	sessionSel.mu.Unlock()
}

// LiveMsgs prefers the actively-grabbed message service over the C-held ref.
func (e *Engine) LiveMsgs() (NapiValue, error) {
	if _, msgs, err := grabbedSession(); err == nil && msgs != 0 {
		return msgs, nil
	}
	return e.GetMsgs()
}

// waitGrabbed blocks until the background grab finishes (success or failure) or
// a short deadline passes, then reports the grabbed session if one exists.
func (e *Engine) waitGrabbed() (NapiValue, bool) {
	deadline := time.Now().Add(5 * time.Second)
	for {
		sess, _, err := grabbedSession()
		if err == nil && sess != 0 {
			return sess, true
		}
		if err != nil && err != errGrabPending {
			return 0, false
		}
		if time.Now().After(deadline) {
			return 0, false
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// GetNamedProperty reads one property of an object.
func (e *Engine) GetNamedProperty(obj NapiValue, name string) (NapiValue, error) {
	if br := currentBridge(); br != nil {
		return br.getNamedProperty(obj, name)
	}
	return 0, ErrNoBridge
}

// SetNamedProperty sets one property on an object.
func (e *Engine) SetNamedProperty(obj NapiValue, name string, val NapiValue) error {
	if br := currentBridge(); br != nil {
		return br.setNamedProperty(obj, name, val)
	}
	return ErrNoBridge
}

// CallFunction invokes fn with recv as this and the given arguments.
var callFunctionCount atomic.Int64

func (e *Engine) CallFunction(recv, fn NapiValue, argv []NapiValue) (NapiValue, error) {
	if br := currentBridge(); br != nil {
		n := callFunctionCount.Add(1)
		if n&4095 == 0 {
			diagLog(fmt.Sprintf("callFunction count=%d", n))
		}
		return br.callFunction(recv, fn, argv)
	}
	return 0, ErrNoBridge
}

// CallMethod is the single call point atoms use: look a method up on obj, then
// call it with obj as receiver. This mirrors goq fn.call(obj, ...). The
// looked-up function is a fresh pinned reference only needed for this one call,
// so it is released straight after CallFunction (the object still holds the
// method property; no caller reuses the lookup).
func (e *Engine) CallMethod(obj NapiValue, method string, argv ...NapiValue) (NapiValue, error) {
	fn, err := e.GetNamedProperty(obj, method)
	if err != nil {
		return 0, err
	}
	res, err := e.CallFunction(obj, fn, argv)
	release(fn)
	return res, err
}

// String builds a JS string value.
func (e *Engine) String(s string) (NapiValue, error) {
	if br := currentBridge(); br != nil {
		return br.createString(s)
	}
	return 0, ErrNoBridge
}

// Array builds a JS array of the given length. The value is a pinned reference,
// usable across bridge calls until the C side releases it.
func (e *Engine) Array(n int) (NapiValue, error) {
	if br := currentBridge(); br != nil {
		return br.createArray(n)
	}
	return 0, ErrNoBridge
}

// SetElement writes one index of an array. arr and val must be pinned
// references (the C side dereferences both before napi_set_element).
func (e *Engine) SetElement(arr NapiValue, idx uint32, val NapiValue) error {
	if br := currentBridge(); br != nil {
		return br.setElement(arr, idx, val)
	}
	return ErrNoBridge
}

// ReadString reads a JS string value as UTF-8.
func (e *Engine) ReadString(v NapiValue) (string, error) {
	if br := currentBridge(); br != nil {
		return br.readString(v)
	}
	return "", ErrNoBridge
}

// Object builds a plain JS object.
func (e *Engine) Object() (NapiValue, error) {
	if br := currentBridge(); br != nil {
		return br.createObject()
	}
	return 0, ErrNoBridge
}

// Int32 builds a JS number from an int32.
func (e *Engine) Int32(v int32) (NapiValue, error) {
	if br := currentBridge(); br != nil {
		return br.createInt32(v)
	}
	return 0, ErrNoBridge
}

// ReadInt32 reads a JS number value as int32.
func (e *Engine) ReadInt32(v NapiValue) (int32, error) {
	if br := currentBridge(); br != nil {
		return br.readInt32(v)
	}
	return 0, ErrNoBridge
}

// Undefined returns the undefined value.
func (e *Engine) Undefined() (NapiValue, error) {
	if br := currentBridge(); br != nil {
		return br.getUndefined()
	}
	return 0, ErrNoBridge
}

// Null returns the null value.
func (e *Engine) Null() (NapiValue, error) {
	if br := currentBridge(); br != nil {
		return br.getNull()
	}
	return 0, ErrNoBridge
}

// CreateFunction registers a native callback under name and pins it as a
// reference. cbID is the callback id the C shell reports back in the callback
// event channel when QQ invokes it. The returned NapiValue is the pinned
// reference; pass it to CallFunction (which dereferences it) to register it,
// e.g. as a Promise then-callback or a listener.
func (e *Engine) CreateFunction(name string, cbID int32) (NapiValue, error) {
	if br := currentBridge(); br != nil {
		return br.createFunction(name, cbID)
	}
	return 0, ErrNoBridge
}

// GetPropertyString is a convenience for reading one string property.
func (e *Engine) GetPropertyString(obj NapiValue, name string) (string, error) {
	v, err := e.GetNamedProperty(obj, name)
	if err != nil {
		return "", err
	}
	s, err := e.ReadString(v)
	release(v)
	return s, err
}

// MakeMap builds a real JS Map from the given entries. QQ's message atoms pass
// Map arguments (sendMsg's 4th arg, multiForwardMsgWithComment's extra map), and
// goq converts plain objects to `new Map()` because the native layer
// checks `instanceof Map` — a plain object is NOT accepted. There is no
// napi_new_instance pointer in the VTable, so this builds the Map through the
// JS global Reflect.construct: Reflect.construct(Map, [entriesArray]) ===
// new Map(entriesArray). entries are [key, value] pairs; pass an empty slice
// for an empty Map. All values must be pinned references (String/Object/Array
// results already are).
func (e *Engine) MakeMap(entries [][2]NapiValue) (NapiValue, error) {
	br := currentBridge()
	if br == nil {
		return 0, ErrNoBridge
	}
	return e.makeMap(br, entries)
}

func (e *Engine) makeMap(br *Bridge, entries [][2]NapiValue) (NapiValue, error) {
	global, err := br.getGlobal()
	if err != nil {
		return 0, err
	}
	defer release(global)
	mapCtor, err := br.getNamedProperty(global, "Map")
	if err != nil {
		return 0, err
	}
	defer release(mapCtor)
	reflectObj, err := br.getNamedProperty(global, "Reflect")
	if err != nil {
		return 0, err
	}
	defer release(reflectObj)
	constructFn, err := br.getNamedProperty(reflectObj, "construct")
	if err != nil {
		return 0, err
	}
	defer release(constructFn)

	entriesArr, err := br.createArray(len(entries))
	if err != nil {
		return 0, err
	}
	defer release(entriesArr)
	for i, kv := range entries {
		pair, err := br.createArray(2)
		if err != nil {
			return 0, err
		}
		if err := br.setElement(pair, 0, kv[0]); err != nil {
			release(pair)
			return 0, err
		}
		if err := br.setElement(pair, 1, kv[1]); err != nil {
			release(pair)
			return 0, err
		}
		if err := br.setElement(entriesArr, uint32(i), pair); err != nil {
			release(pair)
			return 0, err
		}
		release(pair)
	}

	// Reflect.construct(Map, [entriesArr]) — the single-argument list wraps the
	// entries array so the constructor receives it as its one argument.
	argList, err := br.createArray(1)
	if err != nil {
		return 0, err
	}
	defer release(argList)
	if err := br.setElement(argList, 0, entriesArr); err != nil {
		return 0, err
	}
	return br.callFunction(reflectObj, constructFn, []NapiValue{mapCtor, argList})
}

// statusErr wraps a napi status into an error.
func statusErr(op string, st NapiStatus) error {
	return fmt.Errorf("napi %s: status %d", op, st)
}

// Release drops one pinned reference handed back by the bridged primitives
// (GetNamedProperty, CallFunction/CallMethod, String, Object, Array, Int32,
// GetGlobal, CreateFunction). It must NOT be called on Undefined()/Null() (raw
// handles, not references) or on the long-lived session/msgs refs returned by
// GetSession/GetMsgs/LiveSession/LiveMsgs (the C side owns those for the life of
// the process).
func (e *Engine) Release(v NapiValue) error {
	if v == 0 {
		return nil
	}
	if br := currentBridge(); br != nil {
		return br.deleteReference(v)
	}
	return ErrNoBridge
}

// release is the fire-and-forget form of Release: transient refs (method lookups,
// property reads) are dropped through it so a release failure never fails the
// atom that produced the value.
var releaseCount atomic.Int64

func release(v NapiValue) {
	if v == 0 {
		return
	}
	if isProtectedRef(v) {
		return
	}
	if br := currentBridge(); br != nil {
		n := releaseCount.Add(1)
		if n&4095 == 0 {
			diagLog(fmt.Sprintf("release count=%d", n))
		}
		_ = br.deleteReference(v)
	}
}
