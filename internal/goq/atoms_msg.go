package main

// atoms_msg.go — the message + forward atom family, migrated to goq.
//
// Each atom reproduces the corresponding goq closure one-for-one: the
// argument shape, the peer/element construction, the Map conversion, the SSO
// protobuf encoding and the return JSON. The only real difference is that the
// cycle-safe ser() lives here in Go (serValue), because goq cannot reach the
// goq closure.

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// msgAtom carries the deps every message atom needs.
type msgAtom struct {
	napi *Engine
	// mcache tracks dedupe keys (media downloads; recentMsgs is never cached).
	mcache sync.Map
	// fillInFlight dedups concurrent background fills for the same key.
	fillInFlight sync.Map
	// outcomes maps sendToken to the background sendMsg promise result.
	outcomes sync.Map
}

// pendingSend is one native sendMsg promise being awaited in the background.
type pendingSend struct {
	done chan struct{}
	out  sendOutcome
}

// sendOutcome is the native sendMsg promise result surfaced to the host.
type sendOutcome struct {
	Done   bool   `json:"done"`
	Result int    `json:"result"`
	ErrMsg string `json:"errMsg"`
	MsgID  string `json:"msgId"`
	Err    string `json:"err,omitempty"`
}

var sendSeq atomic.Int64

// registerMsg wires the message + forward atoms into the action table. It is a
// separate function so the family files never edit boot.go; the summary wiring
// adds one call to it.
func registerMsg(actions map[string]Action, eng *Engine, ctx *BootCtx) {
	a := &msgAtom{napi: eng}
	actions["sendMsg"] = a.sendMsg
	actions["mediaPath"] = a.mediaPath
	actions["recallMsg"] = a.recallMsg
	actions["fetchMultiMsgRaw"] = a.fetchMultiMsgRaw
	actions["multiForwardMsgWithComment"] = a.multiForwardMsgWithComment
	actions["multiForwardMsg"] = a.multiForwardMsg
	actions["buildMultiForwardMsg"] = a.buildMultiForwardMsg
	actions["uploadLongMsg"] = a.uploadLongMsg
	actions["sendPoke"] = a.sendPoke
	actions["pttText"] = a.pttText
	actions["sendNudge"] = a.sendNudge
	actions["messageById"] = a.messageById
	actions["recentMsgs"] = a.recentMsgs
	actions["msgsBySeq"] = a.msgsBySeq
	actions["downloadMedia"] = a.downloadMedia
	actions["awaitSend"] = a.awaitSend
}

// --- argument parsing --------------------------------------------------------

// parseArgs decodes the positional-argument array obrtd sends for one atom.
// obrtd marshals c.args (a []any) as the command params, so every atom sees a
// JSON array, one slot per goq parameter.
func parseArgs(params json.RawMessage) ([]any, error) {
	if len(params) == 0 || string(params) == "null" {
		return nil, nil
	}
	var args []any
	if err := json.Unmarshal(params, &args); err != nil {
		return nil, err
	}
	return args, nil
}

func argString(args []any, i int) string {
	if i < 0 || i >= len(args) {
		return ""
	}
	s, _ := args[i].(string)
	return s
}

func argInt(args []any, i int) int {
	if i < 0 || i >= len(args) {
		return 0
	}
	switch v := args[i].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case string:
		n, _ := strconv.Atoi(v)
		return n
	}
	return 0
}

func argStrings(args []any, i int) []string {
	if i < 0 || i >= len(args) {
		return nil
	}
	arr, _ := args[i].([]any)
	out := make([]string, 0, len(arr))
	for _, e := range arr {
		if s, ok := e.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func argArray(args []any, i int) []any {
	if i < 0 || i >= len(args) {
		return nil
	}
	a, _ := args[i].([]any)
	return a
}

func argMap(args []any, i int) map[string]any {
	if i < 0 || i >= len(args) {
		return nil
	}
	m, _ := args[i].(map[string]any)
	return m
}

// --- service + object construction ------------------------------------------

// msgs returns the message service the C shell captured (g_msgs_ref, already a
// pinned napi_ref). Reading it avoids the raw __bf_msgs global, whose value dies
// across handle scopes.
func (a *msgAtom) msgs() (NapiValue, error) {
	return a.napi.LiveMsgs()
}

// peer builds the {chatType, peerUid, guildId} object every message call takes.
func (a *msgAtom) peer(chatType int, peerUID string) (NapiValue, error) {
	obj, err := a.napi.Object()
	if err != nil {
		return 0, err
	}
	ct, err := a.napi.Int32(int32(chatType))
	if err != nil {
		return 0, err
	}
	if err := a.napi.SetNamedProperty(obj, "chatType", ct); err != nil {
		return 0, err
	}
	release(ct)
	uid, err := a.napi.String(peerUID)
	if err != nil {
		return 0, err
	}
	if err := a.napi.SetNamedProperty(obj, "peerUid", uid); err != nil {
		return 0, err
	}
	release(uid)
	gid, err := a.napi.String("")
	if err != nil {
		return 0, err
	}
	if err := a.napi.SetNamedProperty(obj, "guildId", gid); err != nil {
		return 0, err
	}
	release(gid)
	return obj, nil
}

// hasMethod checks a method exists and is callable, giving the same error text
// goq threw before a guarded call.
func (a *msgAtom) hasMethod(obj NapiValue, name string) error {
	fn, err := a.napi.GetNamedProperty(obj, name)
	if err != nil {
		return fmt.Errorf("%s unavailable", name)
	}
	ok := a.isFunction(fn)
	release(fn)
	if !ok {
		return fmt.Errorf("%s unavailable", name)
	}
	return nil
}

// goToJS converts a decoded JSON value back into a native value. Numbers use
// int32 (the only number primitive in the VTable), so a value beyond int32 range
// truncates; the element/forward fields this build sends are all small ints.
func (a *msgAtom) goToJS(v any) (NapiValue, error) {
	switch x := v.(type) {
	case nil:
		return a.napi.Null()
	case string:
		return a.napi.String(x)
	case bool:
		return a.jsBool(x)
	case float64:
		return a.napi.Int32(int32(x))
	case int:
		return a.napi.Int32(int32(x))
	case int64:
		return a.napi.Int32(int32(x))
	case json.Number:
		n, err := strconv.ParseInt(x.String(), 10, 64)
		if err != nil {
			return 0, err
		}
		return a.napi.Int32(int32(n))
	case []any:
		arr, err := a.napi.Array(len(x))
		if err != nil {
			return 0, err
		}
		for i, el := range x {
			jv, err := a.goToJS(el)
			if err != nil {
				return 0, err
			}
			if err := a.napi.SetElement(arr, uint32(i), jv); err != nil {
				release(jv)
				return 0, err
			}
			release(jv)
		}
		return arr, nil
	case []string:
		// Fast path: one JS-side JSON.parse builds the whole array instead of
		// 2 bridge calls per element (create_string + set_element).
		if b, err := json.Marshal(x); err == nil {
			if arr, ferr := a.fromJSON(string(b)); ferr == nil && arr != 0 {
				return arr, nil
			}
		}
		arr, err := a.napi.Array(len(x))
		if err != nil {
			return 0, err
		}
		for i, s := range x {
			jv, err := a.napi.String(s)
			if err != nil {
				return 0, err
			}
			if err := a.napi.SetElement(arr, uint32(i), jv); err != nil {
				release(jv)
				return 0, err
			}
			release(jv)
		}
		return arr, nil
	case map[string]any:
		obj, err := a.napi.Object()
		if err != nil {
			return 0, err
		}
		for k, val := range x {
			jv, err := a.goToJS(val)
			if err != nil {
				return 0, err
			}
			if err := a.napi.SetNamedProperty(obj, k, jv); err != nil {
				release(jv)
				return 0, err
			}
			release(jv)
		}
		return obj, nil
	default:
		return 0, fmt.Errorf("goToJS: unsupported type %T", v)
	}
}

// fromJSONFns caches the __bf_fromJSON global fn (long-lived, never released).
var fromJSONFns sync.Map

// fromJSON runs the C shell's __bf_fromJSON (JSON.parse) once to build a JS
// value from its JSON text, avoiding one bridge call per element. The global fn
// is cached so a call costs only String + CallFunction, not a fresh global walk.
func (a *msgAtom) fromJSON(s string) (NapiValue, error) {
	fn, ok := fromJSONFns.Load("__bf_fromJSON")
	if !ok || fn == nil {
		g, err := a.napi.GetGlobal()
		if err != nil {
			return 0, err
		}
		f, err := a.napi.GetNamedProperty(g, "__bf_fromJSON")
		release(g)
		if err != nil || f == 0 {
			return 0, fmt.Errorf("__bf_fromJSON missing")
		}
		fromJSONFns.Store("__bf_fromJSON", f)
		fn = f
	}
	arg, err := a.napi.String(s)
	if err != nil {
		return 0, err
	}
	defer release(arg)
	return a.napi.CallFunction(fn.(NapiValue), fn.(NapiValue), []NapiValue{arg})
}

// jsBool builds a boolean through the Boolean constructor: the VTable has no
// napi_get_boolean, so Boolean(0/1) is the reachable route.
func (a *msgAtom) jsBool(b bool) (NapiValue, error) {
	g, err := a.napi.GetGlobal()
	if err != nil {
		return 0, err
	}
	defer release(g)
	boolCtor, err := a.napi.GetNamedProperty(g, "Boolean")
	if err != nil {
		return 0, err
	}
	defer release(boolCtor)
	var arg NapiValue
	if b {
		arg, err = a.napi.Int32(1)
	} else {
		arg, err = a.napi.Int32(0)
	}
	if err != nil {
		return 0, err
	}
	defer release(arg)
	return a.napi.CallFunction(g, boolCtor, []NapiValue{arg})
}

// setStr / setInt / setBool are the shorthand property writers the flat-object
// atoms (mediaPath, downloadMedia) use.
func (a *msgAtom) setStr(obj NapiValue, k, v string) error {
	jv, err := a.napi.String(v)
	if err != nil {
		return err
	}
	defer release(jv)
	return a.napi.SetNamedProperty(obj, k, jv)
}

func (a *msgAtom) setInt(obj NapiValue, k string, v int) error {
	jv, err := a.napi.Int32(int32(v))
	if err != nil {
		return err
	}
	defer release(jv)
	return a.napi.SetNamedProperty(obj, k, jv)
}

func (a *msgAtom) setBool(obj NapiValue, k string, v bool) error {
	jv, err := a.jsBool(v)
	if err != nil {
		return err
	}
	defer release(jv)
	return a.napi.SetNamedProperty(obj, k, jv)
}

// --- type probes + cycle-safe serialization ---------------------------------

// toStringFns caches Object.prototype.toString (long-lived, never released).
var toStringFns sync.Map

// jsTag returns Object.prototype.toString.call(v), the cheapest type discriminator
// reachable through the bridge (there is no typeof/instanceof primitive). The
// Object/prototype/toString chain is a global constant, so it is cached: a call
// then costs only CallFunction + ReadString, not the 3-property walk.
func (a *msgAtom) jsTag(v NapiValue) string {
	fn, ok := toStringFns.Load("toString")
	if !ok || fn == nil {
		g, err := a.napi.GetGlobal()
		if err != nil {
			return ""
		}
		objCtor, err := a.napi.GetNamedProperty(g, "Object")
		if err != nil {
			release(g)
			return ""
		}
		proto, err := a.napi.GetNamedProperty(objCtor, "prototype")
		release(objCtor)
		if err != nil {
			release(g)
			return ""
		}
		toStr, err := a.napi.GetNamedProperty(proto, "toString")
		release(proto)
		release(g)
		if err != nil || toStr == 0 {
			return ""
		}
		toStringFns.Store("toString", toStr)
		fn = toStr
	}
	// Object.prototype.toString reads this, not the argument: call it with v as
	// receiver and no arguments (toString.call(v)).
	r, err := a.napi.CallFunction(v, fn.(NapiValue), nil)
	if err != nil {
		return ""
	}
	defer release(r)
	s, err := a.napi.ReadString(r)
	if err != nil {
		return ""
	}
	return s
}

func (a *msgAtom) isFunction(v NapiValue) bool {
	return a.jsTag(v) == "[object Function]"
}

// isPromise mirrors goq's "r && typeof r.then === 'function'" branch.
func (a *msgAtom) isPromise(v NapiValue) bool {
	then, err := a.napi.GetNamedProperty(v, "then")
	if err != nil {
		return false
	}
	ok := a.isFunction(then)
	release(then)
	return ok
}

// stringMethodFns caches String.prototype.slice/charCodeAt (long-lived refs).
var stringMethodFns sync.Map

// stringChunkUnits is the UTF-16 slice size. At 3 UTF-8 bytes per unit a
// chunk stays below the 64KB bridge string buffer.
const stringChunkUnits = 16000

// bridgeStringCap matches the C side's GOQ_BRIDGE_STR - 1 (NUL byte).
const bridgeStringCap = 65535

func (a *msgAtom) stringMethod(name string) (NapiValue, bool) {
	if fn, ok := stringMethodFns.Load(name); ok && fn != nil {
		return fn.(NapiValue), true
	}
	g, err := a.napi.GetGlobal()
	if err != nil {
		return 0, false
	}
	defer release(g)
	ctor, err := a.napi.GetNamedProperty(g, "String")
	if err != nil || ctor == 0 {
		return 0, false
	}
	defer release(ctor)
	proto, err := a.napi.GetNamedProperty(ctor, "prototype")
	if err != nil || proto == 0 {
		return 0, false
	}
	defer release(proto)
	fn, err := a.napi.GetNamedProperty(proto, name)
	if err != nil || fn == 0 {
		return 0, false
	}
	stringMethodFns.Store(name, fn)
	return fn, true
}

// readJSString reads a JS string, slicing it in JS when it is longer than the
// bridge buffer. A single oversized read returns truncated UTF-8, which makes
// JSON parsing fail and falls back to a per-field bridge walk.
func (a *msgAtom) readJSString(v NapiValue) (string, error) {
	s, err := a.napi.ReadString(v)
	if err != nil {
		return "", err
	}
	if len(s) < bridgeStringCap {
		return s, nil
	}
	// At the cap the result may be truncated; re-read through JS slices.
	lv, lerr := a.napi.GetNamedProperty(v, "length")
	if lerr == nil && lv != 0 {
		n, rerr := a.napi.ReadInt32(lv)
		release(lv)
		if rerr == nil && int(n) > stringChunkUnits {
			if full, ferr := a.readJSStringChunks(v, int(n)); ferr == nil {
				return full, nil
			}
		}
	}
	return s, nil
}

func (a *msgAtom) readJSStringChunks(v NapiValue, n int) (string, error) {
	sliceFn, ok := a.stringMethod("slice")
	if !ok {
		return a.napi.ReadString(v)
	}
	var b strings.Builder
	b.Grow(n)
	for start := 0; start < n; {
		end := start + stringChunkUnits
		if end > n {
			end = n
		}
		// Avoid splitting a surrogate pair at the chunk edge.
		if end < n && end-1 > start {
			if code, ok := a.charCodeAt(v, end-1); ok && code >= 0xD800 && code <= 0xDBFF {
				end--
			}
		}
		sv, err := a.napi.Int32(int32(start))
		if err != nil {
			return "", err
		}
		ev, err := a.napi.Int32(int32(end))
		if err != nil {
			release(sv)
			return "", err
		}
		part, err := a.napi.CallFunction(v, sliceFn, []NapiValue{sv, ev})
		release(sv)
		release(ev)
		if err != nil {
			return "", err
		}
		s, err := a.napi.ReadString(part)
		release(part)
		if err != nil {
			return "", err
		}
		b.WriteString(s)
		start = end
	}
	return b.String(), nil
}

func (a *msgAtom) charCodeAt(v NapiValue, idx int) (int32, bool) {
	fn, ok := a.stringMethod("charCodeAt")
	if !ok {
		return 0, false
	}
	iv, err := a.napi.Int32(int32(idx))
	if err != nil {
		return 0, false
	}
	r, err := a.napi.CallFunction(v, fn, []NapiValue{iv})
	release(iv)
	if err != nil || r == 0 {
		return 0, false
	}
	code, cerr := a.napi.ReadInt32(r)
	release(r)
	if cerr != nil {
		return 0, false
	}
	return code, true
}

// jsStringify runs JSON.stringify through the bridge. It is only safe for values
// without cycles (numbers, booleans, string-key arrays); cyclic message records
// go through serValue instead.
func (a *msgAtom) jsStringify(v NapiValue) (string, error) {
	g, err := a.napi.GetGlobal()
	if err != nil {
		return "", err
	}
	defer release(g)
	// Prefer the C shell's __bf_ser (JSON.stringify + depth/cycle guard): one JS
	// round trip serializes the whole graph, instead of one bridge call per field.
	if ser, err := a.napi.GetNamedProperty(g, "__bf_ser"); err == nil && ser != 0 {
		if r, cerr := a.napi.CallFunction(ser, ser, []NapiValue{v}); cerr == nil && r != 0 {
			s, rerr := a.readJSString(r)
			release(r)
			release(ser)
			if rerr == nil {
				return s, nil
			}
		} else {
			release(ser)
		}
	}
	jsonObj, err := a.napi.GetNamedProperty(g, "JSON")
	if err != nil {
		return "", err
	}
	defer release(jsonObj)
	stringify, err := a.napi.GetNamedProperty(jsonObj, "stringify")
	if err != nil {
		return "", err
	}
	defer release(stringify)
	r, err := a.napi.CallFunction(jsonObj, stringify, []NapiValue{v})
	if err != nil {
		return "", err
	}
	defer release(r)
	return a.readJSString(r)
}

// serValue reproduces goq's ser(): a walk capped at depth 6, 200 array
// items and 96 object keys. It cannot compare native handles for identity (no
// napi_strict_equals), so a true cycle is stopped by the depth cap ("[deep]")
// instead of the "[cycle]" marker; the fields the runtime reads are all shallow,
// so the cap is enough.
func (a *msgAtom) serValue(v NapiValue, depth int, seen map[uintptr]bool) (any, error) {
	if v == 0 {
		return nil, nil
	}
	// Fast path: one JS-side serialization (__bf_ser) round trips the whole
	// graph instead of walking it field-by-field through the bridge.
	if s, err := a.jsStringify(v); err == nil && s != "" && s != "{}" && s != "[]" {
		var out any
		if json.Unmarshal([]byte(s), &out) == nil {
			return out, nil
		}
	}
	if depth > 6 {
		return "[deep]", nil
	}
	switch a.jsTag(v) {
	case "[object String]":
		return a.napi.ReadString(v)
	case "[object Number]":
		if n, err := a.napi.ReadInt32(v); err == nil {
			return n, nil
		}
		s, err := a.jsStringify(v)
		if err != nil {
			return nil, nil
		}
		f, _ := strconv.ParseFloat(strings.TrimSpace(s), 64)
		return f, nil
	case "[object Boolean]":
		s, err := a.jsStringify(v)
		if err != nil {
			return false, nil
		}
		return strings.TrimSpace(s) == "true", nil
	case "[object Array]":
		return a.serArray(v, depth, seen)
	case "[object Null]", "[object Undefined]", "[object Function]":
		return nil, nil
	default:
		return a.serObject(v, depth, seen)
	}
}

func (a *msgAtom) serArray(v NapiValue, depth int, seen map[uintptr]bool) (any, error) {
	key := uintptr(v)
	if seen[key] {
		return "[cycle]", nil
	}
	seen[key] = true
	defer delete(seen, key)
	lv, err := a.napi.GetNamedProperty(v, "length")
	if err != nil {
		return nil, fmt.Errorf("serArray: length property: %w", err)
	}
	n, err := a.napi.ReadInt32(lv)
	release(lv)
	if err != nil || n < 0 {
		return nil, fmt.Errorf("serArray: length value: %v", err)
	}
	if n > 200 {
		n = 200
	}
	out := make([]any, 0, n)
	for i := int32(0); i < n; i++ {
		el, err := a.napi.GetNamedProperty(v, strconv.Itoa(int(i)))
		if err != nil {
			continue
		}
		ev, err := a.serValue(el, depth+1, seen)
		release(el)
		if err != nil {
			continue
		}
		out = append(out, ev)
	}
	return out, nil
}

func (a *msgAtom) serObject(v NapiValue, depth int, seen map[uintptr]bool) (any, error) {
	key := uintptr(v)
	if seen[key] {
		return "[cycle]", nil
	}
	seen[key] = true
	defer delete(seen, key)
	keys, err := a.objKeys(v)
	if err != nil {
		// Never fabricate an empty object: callers would project a real QQ
		// message as {}, and the event is lost without a trace. Surface the
		// failure so the caller can log/skip it instead of emitting junk.
		return nil, fmt.Errorf("serObject: ownKeys: %w", err)
	}
	out := make(map[string]any, len(keys))
	for i, k := range keys {
		if i >= 96 {
			break
		}
		if k == "__proto__" || k == "constructor" {
			continue
		}
		pv, err := a.napi.GetNamedProperty(v, k)
		if err != nil {
			continue
		}
		if a.isFunction(pv) {
			release(pv)
			continue
		}
		val, err := a.serValue(pv, depth+1, seen)
		release(pv)
		if err != nil {
			continue
		}
		out[k] = val
	}
	return out, nil
}

// objKeys lists an object's own property names the way goq's ser() did
// (Object.getOwnPropertyNames). The keys array is read by JSON.stringifying it:
// there is no GetElement primitive, and string keys stringify losslessly.
func (a *msgAtom) objKeys(v NapiValue) ([]string, error) {
	g, err := a.napi.GetGlobal()
	if err != nil {
		return nil, err
	}
	defer release(g)
	objCtor, err := a.napi.GetNamedProperty(g, "Object")
	if err != nil {
		return nil, err
	}
	defer release(objCtor)
	getNames, err := a.napi.GetNamedProperty(objCtor, "getOwnPropertyNames")
	if err != nil {
		return nil, err
	}
	defer release(getNames)
	keysArr, err := a.napi.CallFunction(objCtor, getNames, []NapiValue{v})
	if err != nil {
		return nil, err
	}
	defer release(keysArr)
	js, err := a.jsStringify(keysArr)
	if err != nil {
		return nil, err
	}
	var keys []string
	if err := json.Unmarshal([]byte(js), &keys); err != nil {
		return nil, err
	}
	return keys, nil
}

// callAndSer invokes one msgservice method and serializes its result the way
// goq's ser() did: an awaited promise for async calls, a plain value
// otherwise. Both the method result r and the awaited value v are pinned refs
// that are released once read.
func (a *msgAtom) callAndSer(obj NapiValue, method string, argv ...NapiValue) (any, error) {
	r, err := a.napi.CallMethod(obj, method, argv...)
	for _, v := range argv {
		release(v)
	}
	if err != nil {
		return nil, err
	}
	if a.isPromise(r) {
		v, err := a.napi.AwaitPromise(r)
		release(r)
		if err != nil {
			return nil, err
		}
		out, serr := a.serValue(v, 0, map[uintptr]bool{})
		release(v)
		return out, serr
	}
	out, serr := a.serValue(r, 0, map[uintptr]bool{})
	release(r)
	return out, serr
}

// callFireForget fires a native mutation without awaiting its promise: the slow
// native op (a media send, a poke, a like) would otherwise hold the bridge for
// tens of seconds. The real result arrives through a listener event; answer an
// accepted placeholder so the request path returns immediately.
func (a *msgAtom) callFireForget(obj NapiValue, method string, argv ...NapiValue) (any, error) {
	r, err := a.napi.CallMethod(obj, method, argv...)
	for _, v := range argv {
		release(v)
	}
	if err != nil {
		return nil, err
	}
	release(r)
	return map[string]any{"result": 0, "accepted": true}, nil
}

// --- element construction ---------------------------------------------------

// asyncCache serves a value through the cache + background-fill pattern shared by
// the slow read atoms: a cache hit returns immediately, a miss starts one deduped
// background fill and then waits for it (polling the cache up to asyncCacheWait)
// so the first caller gets the value instead of a placeholder. The fill stores
// the first non-nil result. fillSem bounds concurrent fills. The wait must cover
// the tempListener-based fills whose callback arrives only after QQ's server
// fetch (group list/detail/bulletin/file), which exceeds the old 6s bound.
// The first groupList after a fresh start can spend ~15s in service/session
// warm-up before the listener callback lands, so leave headroom for one cold
// fill instead of answering an empty placeholder to the first caller.
const asyncCacheWait = 30 * time.Second

func asyncCache(cache, inflight *sync.Map, key string, fill func() any) any {
	if v, ok := cache.Load(key); ok {
		diagLog(fmt.Sprintf("asyncCache hit key=%s", key))
		return v
	}
	diagLog(fmt.Sprintf("asyncCache miss key=%s, starting fill", key))
	if _, loaded := inflight.LoadOrStore(key, true); !loaded {
		go func() {
			diagLog(fmt.Sprintf("asyncCache fill waiting sem key=%s", key))
			t0 := time.Now()
			fillSem <- struct{}{}
			diagLog(fmt.Sprintf("asyncCache fill got sem key=%s waited=%v", key, time.Since(t0)))
			defer func() { <-fillSem }()
			defer inflight.Delete(key)
			diagLog(fmt.Sprintf("asyncCache fill running key=%s", key))
			if v := fill(); v != nil {
				cache.Store(key, v)
			}
			diagLog(fmt.Sprintf("asyncCache fill done key=%s", key))
		}()
	}
	// Wait for the fill instead of answering a placeholder: poll the cache until
	// the deadline, so a call that arrives just after the fill completes returns
	// the real value. A fill slower than the deadline still answers nil.
	deadline := time.Now().Add(asyncCacheWait)
	for time.Now().Before(deadline) {
		if v, ok := cache.Load(key); ok {
			return v
		}
		time.Sleep(20 * time.Millisecond)
	}
	return nil
}

// sendElement builds one native message element. The only goq transform is
// the video thumbPath: a plain object must become a real Map, because the native
// sendMsg checks instanceof Map and rejects a plain object.
func (a *msgAtom) sendElement(el map[string]any) (NapiValue, error) {
	ve, hasVideo := el["videoElement"].(map[string]any)
	if !hasVideo {
		return a.goToJS(el)
	}
	tp, hasThumb := ve["thumbPath"].(map[string]any)
	if !hasThumb {
		return a.goToJS(el)
	}
	obj, err := a.goToJS(el)
	if err != nil {
		return 0, err
	}
	videoObj, err := a.videoElementWithMapThumb(ve, tp)
	if err != nil {
		return 0, err
	}
	if err := a.napi.SetNamedProperty(obj, "videoElement", videoObj); err != nil {
		release(videoObj)
		return 0, err
	}
	release(videoObj)
	return obj, nil
}

func (a *msgAtom) videoElementWithMapThumb(ve, thumb map[string]any) (NapiValue, error) {
	videoObj, err := a.goToJS(ve)
	if err != nil {
		return 0, err
	}
	entries := make([][2]NapiValue, 0, len(thumb))
	for k, val := range thumb {
		key, err := a.napi.String(k)
		if err != nil {
			return 0, err
		}
		jv, err := a.goToJS(val)
		if err != nil {
			return 0, err
		}
		entries = append(entries, [2]NapiValue{key, jv})
	}
	m, err := a.napi.MakeMap(entries)
	for _, e := range entries {
		release(e[0])
		release(e[1])
	}
	if err != nil {
		return 0, err
	}
	if err := a.napi.SetNamedProperty(videoObj, "thumbPath", m); err != nil {
		release(m)
		return 0, err
	}
	release(m)
	return videoObj, nil
}

// mapArg turns the 5th multiForwardMsgWithComment argument into a real Map,
// matching goq's "instanceof Map ? keep : wrap the object's keys".
func (a *msgAtom) mapArg(v any) (NapiValue, error) {
	m, ok := v.(map[string]any)
	if !ok {
		return a.napi.MakeMap(nil)
	}
	entries := make([][2]NapiValue, 0, len(m))
	for k, val := range m {
		key, err := a.napi.String(k)
		if err != nil {
			return 0, err
		}
		jv, err := a.goToJS(val)
		if err != nil {
			return 0, err
		}
		entries = append(entries, [2]NapiValue{key, jv})
	}
	return a.napi.MakeMap(entries)
}

// --- protobuf + Buffer helpers (sendPoke / pttText) -------------------------

func pbVarint(n uint64) []byte {
	var out []byte
	for n > 127 {
		out = append(out, byte(n&127)|128)
		n >>= 7
	}
	out = append(out, byte(n))
	return out
}

func pbUint(field, n uint64) []byte {
	return append(pbVarint(field<<3), pbVarint(n)...)
}

func pbBytes(field uint64, bytes []byte) []byte {
	out := pbVarint(field<<3 | 2)
	out = append(out, pbVarint(uint64(len(bytes)))...)
	return append(out, bytes...)
}

func pbStr(field uint64, s string) []byte {
	b := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		b = append(b, byte(s[i]))
	}
	return pbBytes(field, b)
}

// pbUint64 encodes a decimal string as a varint. Go's uint64 does the base-128
// division natively, so the JS long-division-on-a-string trick is unneeded.
func pbUint64(field uint64, v string) []byte {
	n, _ := strconv.ParseUint(digitsOnly(v), 10, 64)
	return append(pbVarint(field<<3), pbVarint(n)...)
}

func digitsOnly(s string) string {
	b := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] >= '0' && s[i] <= '9' {
			b = append(b, s[i])
		}
	}
	return string(b)
}

// bufferFrom builds a Node Buffer from raw bytes via base64; sendSsoCmdReqByContend
// needs a Buffer, not a plain array.
func (a *msgAtom) bufferFrom(bytes []byte) (NapiValue, error) {
	return bufferFromBytes(a.napi, bytes)
}

// bufferBytes reads a native Buffer/Uint8Array/byte-array back into Go bytes by
// re-encoding it to base64 (Buffer.from().toString('base64')); there is no raw
// buffer read primitive in the bridge.
func (a *msgAtom) bufferBytes(v NapiValue) ([]byte, bool) {
	g, err := a.napi.GetGlobal()
	if err != nil {
		return nil, false
	}
	defer release(g)
	bufCtor, err := a.napi.GetNamedProperty(g, "Buffer")
	if err != nil {
		return nil, false
	}
	defer release(bufCtor)
	fromFn, err := a.napi.GetNamedProperty(bufCtor, "from")
	if err != nil {
		return nil, false
	}
	defer release(fromFn)
	nb, err := a.napi.CallFunction(bufCtor, fromFn, []NapiValue{v})
	if err != nil {
		return nil, false
	}
	defer release(nb)
	b64v, err := a.napi.String("base64")
	if err != nil {
		return nil, false
	}
	defer release(b64v)
	s, err := a.napi.CallMethod(nb, "toString", b64v)
	if err != nil {
		return nil, false
	}
	defer release(s)
	b64, err := a.napi.ReadString(s)
	if err != nil {
		return nil, false
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil {
		return nil, false
	}
	return raw, true
}

// respBytes reads the SSO response payload from whichever field the build put it
// in, the same field order goq tried.
func (a *msgAtom) respBytes(v NapiValue) ([]byte, bool) {
	for _, name := range []string{"respBuf", "resp", "data", "pbContent", "responseData"} {
		pv, err := a.napi.GetNamedProperty(v, name)
		if err != nil {
			continue
		}
		tag := a.jsTag(pv)
		if tag == "[object Null]" || tag == "[object Undefined]" {
			release(pv)
			continue
		}
		raw, ok := a.bufferBytes(pv)
		release(pv)
		if ok {
			return raw, true
		}
	}
	return nil, false
}

// ssoRespBytes reads the SSO reply buffer, covering the contend path's
// rspbuffer field plus the older resp/data names.
func (a *msgAtom) ssoRespBytes(v NapiValue) ([]byte, bool) {
	if raw, ok := a.respBytes(v); ok && len(raw) > 0 {
		return raw, true
	}
	for _, name := range []string{"rspbuffer", "rspBuf", "rsp_buffer", "respBuffer", "resp_buffer", "respBuf", "responseBuf", "pb", "payload", "body"} {
		pv, err := a.napi.GetNamedProperty(v, name)
		if err != nil || pv == 0 {
			release(pv)
			continue
		}
		tag := a.jsTag(pv)
		if tag == "[object Null]" || tag == "[object Undefined]" {
			release(pv)
			continue
		}
		raw, ok := a.bufferBytes(pv)
		release(pv)
		if ok && len(raw) > 0 {
			return raw, true
		}
	}
	return nil, false
}

func pbDecode(buf []byte) map[uint64]any {
	out := map[uint64]any{}
	p := 0
	for p < len(buf) {
		tag := uint64(0)
		shift := uint(0)
		for {
			if p >= len(buf) {
				return out
			}
			b := buf[p]
			p++
			tag |= uint64(b&127) << shift
			shift += 7
			if b&128 == 0 {
				break
			}
		}
		field := tag >> 3
		wire := tag & 7
		switch wire {
		case 0:
			v := uint64(0)
			sh := uint(0)
			for {
				if p >= len(buf) {
					break
				}
				b := buf[p]
				p++
				v |= uint64(b&127) << sh
				sh += 7
				if b&128 == 0 {
					break
				}
			}
			out[field] = v
		case 2:
			length := uint64(0)
			sh := uint(0)
			for {
				if p >= len(buf) {
					break
				}
				b := buf[p]
				p++
				length |= uint64(b&127) << sh
				sh += 7
				if b&128 == 0 {
					break
				}
			}
			end := p + int(length)
			if end > len(buf) {
				end = len(buf)
			}
			out[field] = buf[p:end]
			p = end
		case 5:
			p += 4
		case 1:
			p += 8
		default:
			return out
		}
	}
	return out
}

// decodePttText pulls the transcript out of a pttTrans response buffer. Field
// tags come from ptt_trans_worker: outer type + item, inner errCode + text.
func decodePttText(buf []byte, isGroup bool) (string, bool) {
	outer := pbDecode(buf)
	var subField, textField uint64
	if isGroup {
		subField = 2
		textField = 9
	} else {
		subField = 3
		textField = 8
	}
	subAny, ok := outer[subField]
	if !ok {
		return "", false
	}
	sub, ok := subAny.([]byte)
	if !ok {
		return "", false
	}
	inner := pbDecode(sub)
	tb, ok := inner[textField].([]byte)
	if !ok {
		return "", false
	}
	return string(tb), true
}

func parseUin(s string) uint64 {
	n, _ := strconv.ParseUint(strings.TrimSpace(s), 10, 64)
	return n
}

func boolUint(b bool, t, f uint64) uint64 {
	if b {
		return t
	}
	return f
}

func argStringField(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

func argUint64Str(m map[string]any, key string) string {
	switch v := m[key].(type) {
	case string:
		return v
	case float64:
		return strconv.FormatInt(int64(v), 10)
	case int64:
		return strconv.FormatInt(v, 10)
	}
	return ""
}

func argUintField(m map[string]any, key string) uint64 {
	switch v := m[key].(type) {
	case float64:
		return uint64(v)
	case int64:
		return uint64(v)
	case string:
		n, _ := strconv.ParseUint(v, 10, 64)
		return n
	}
	return 0
}

func (a *msgAtom) readIntField(obj NapiValue, name string) (int, bool) {
	pv, err := a.napi.GetNamedProperty(obj, name)
	if err != nil {
		return 0, false
	}
	defer release(pv)
	n, err := a.napi.ReadInt32(pv)
	if err != nil {
		return 0, false
	}
	return int(n), true
}

func (a *msgAtom) readStringField(obj NapiValue, name string) string {
	pv, err := a.napi.GetNamedProperty(obj, name)
	if err != nil {
		return ""
	}
	defer release(pv)
	s, err := a.napi.ReadString(pv)
	if err != nil {
		return ""
	}
	return s
}

// --- the atoms --------------------------------------------------------------

// mapSentinelKey marks a Go map that must become a real JS Map on the QQ side
// (JSON has no Map type). __goqSendMsg restores any object carrying this key to
// `new Map(entries)`.
const mapSentinelKey = "__bfMap"

// wrapSendElements builds a JSON-safe copy of the element array with any
// Map-shaped field (video thumbPath) wrapped in a {__bfMap:[[k,v],...]}
// sentinel the JS helper restores. Video is normally routed through the media
// fire-and-forget path, so this wrap is defensive for the non-media fast path.
func wrapSendElements(elements []any) []any {
	wrapped := make([]any, len(elements))
	for i, el := range elements {
		wrapped[i] = wrapMapSentinels(el)
	}
	return wrapped
}

// wrapMapSentinels replaces the video element's thumbPath map with the sentinel
// object the JS helper turns back into a native Map.
func wrapMapSentinels(v any) any {
	m, ok := v.(map[string]any)
	if !ok {
		return v
	}
	ve, ok := m["videoElement"].(map[string]any)
	if !ok {
		return v
	}
	tp, ok := ve["thumbPath"].(map[string]any)
	if !ok {
		return v
	}
	ve2 := make(map[string]any, len(ve))
	for k, val := range ve {
		if k == "thumbPath" {
			ve2[k] = mapSentinel(tp)
		} else {
			ve2[k] = val
		}
	}
	m2 := make(map[string]any, len(m))
	for k, val := range m {
		if k == "videoElement" {
			m2[k] = ve2
		} else {
			m2[k] = val
		}
	}
	return m2
}

// mapSentinel builds the {__bfMap:[[k,v],...]} wrapper the JS helper converts
// into new Map(entries).
func mapSentinel(m map[string]any) map[string]any {
	entries := make([][]any, 0, len(m))
	for k, v := range m {
		entries = append(entries, []any{k, v})
	}
	return map[string]any{mapSentinelKey: entries}
}

// sendMsg sends one message. "0" is required on cold-started clients: an empty
// msgId answers result=5, while "0" lets QQ assign the id normally.
func (a *msgAtom) sendMsg(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	chatType := argInt(args, 0)
	peerUID := argString(args, 1)
	elements := argArray(args, 2)
	m, err := a.msgs()
	if err != nil {
		return nil, err
	}
	// A media send uploads the payload inside QQ before its promise settles
	// (tens of seconds); fire-and-forget it so the request path is not blocked.
	// The host polls recentMsgs for completion. A text send resolves fast and
	// must keep its synchronous message id.
	if hasMedia(elements) {
		return a.sendMsgMedia(m, chatType, peerUID, elements)
	}
	return a.sendMsgFast(m, chatType, peerUID, elements)
}

// sendMsgMedia keeps the original primitive-by-primitive build for media
// elements and fire-and-forgets the call: the upload blocks inside QQ for tens
// of seconds, so the request path must not wait on it.
func (a *msgAtom) sendMsgMedia(m NapiValue, chatType int, peerUID string, elements []any) (any, error) {
	native, err := a.napi.Array(len(elements))
	if err != nil {
		return nil, err
	}
	for i, raw := range elements {
		var jv NapiValue
		if el, ok := raw.(map[string]any); ok {
			jv, err = a.sendElement(el)
		} else {
			jv, err = a.goToJS(raw)
		}
		if err != nil {
			return nil, err
		}
		if err := a.napi.SetElement(native, uint32(i), jv); err != nil {
			return nil, err
		}
	}
	peer, err := a.peer(chatType, peerUID)
	if err != nil {
		return nil, err
	}
	zero, err := a.napi.String("0")
	if err != nil {
		return nil, err
	}
	empty, err := a.napi.MakeMap(nil)
	if err != nil {
		return nil, err
	}
	out, err := a.callFireForget(m, "sendMsg", zero, peer, native, empty)
	diagLog(fmt.Sprintf("sendMsg fireForget media err=%v", err))
	return out, err
}

// sendMsgFast sends a non-media message through one cached evalJS helper call
// instead of a primitive per field. Every bridge primitive is a synchronous
// submitC that waits for the C side's 16ms uv_timer heartbeat, so the naive
// build (array + one object walk per element + peer + map) stacked to ~1.5s.
// Everything Go already decided is packed into one JSON string; the helper
// JSON-parses it, restores any Map sentinel, builds the peer and calls sendMsg
// in one JS turn. The send is issued synchronously inside that one call, so it
// is fire-and-forget: the returned Promise only carries the acceptance code and
// a server-assigned id, neither of which the host reads. Awaiting it adds the
// fixed promise-await chain (heartbeat flush + event ring) that roughly doubles
// text latency; delivery is confirmed by the onAddSendMsg echo on the host side.
func (a *msgAtom) sendMsgFast(m NapiValue, chatType int, peerUID string, elements []any) (any, error) {
	if err := ensureJSQueue(a.napi); err != nil {
		return nil, err
	}
	if jsSendMsgFn == 0 {
		return nil, fmt.Errorf("__goqSendMsg unavailable")
	}
	argsJSON, err := json.Marshal(map[string]any{
		"chatType": chatType,
		"peerUid":  peerUID,
		"msgId":    "0",
		"elements": wrapSendElements(elements),
	})
	if err != nil {
		return nil, err
	}
	argStr, err := a.napi.String(string(argsJSON))
	if err != nil {
		return nil, err
	}
	r, err := a.napi.CallFunction(jsGlobalRef, jsSendMsgFn, []NapiValue{m, argStr})
	release(argStr)
	if err != nil || r == 0 {
		release(r)
		if err == nil {
			err = fmt.Errorf("__goqSendMsg returned null")
		}
		return nil, err
	}
	// Keep the fast send path non-blocking, but keep the native promise result
	// in Go so a rejection can be returned instead of becoming an echo timeout.
	token := strconv.FormatInt(sendSeq.Add(1), 10)
	p := &pendingSend{done: make(chan struct{})}
	a.outcomes.Store(token, p)
	go a.finishSend(token, r, p)
	return map[string]any{"result": 0, "accepted": true, "sendToken": token}, nil
}

func (a *msgAtom) finishSend(token string, r NapiValue, p *pendingSend) {
	out := sendOutcome{Done: true}
	v, err := a.napi.AwaitPromiseTimeout(r, 30*time.Second)
	release(r)
	switch {
	case err != nil:
		out.Err = err.Error()
	case v == 0:
		out.Err = "__goqSendMsg await returned null"
	default:
		s, serr := a.napi.ReadString(v)
		release(v)
		if serr != nil {
			out.Err = serr.Error()
		} else {
			var packed struct {
				Result int    `json:"result"`
				ErrMsg string `json:"errMsg"`
				MsgID  string `json:"msgId"`
			}
			if json.Unmarshal([]byte(s), &packed) != nil {
				out.Err = "__goqSendMsg returned invalid JSON"
			} else {
				out.Result = packed.Result
				out.ErrMsg = packed.ErrMsg
				out.MsgID = packed.MsgID
			}
		}
	}
	p.out = out
	close(p.done)
	time.AfterFunc(2*time.Minute, func() { a.outcomes.Delete(token) })
}

// awaitSend waits for the background native sendMsg promise result of a token
// returned by sendMsg. It is bounded so a stalled promise cannot wedge the host.
func (a *msgAtom) awaitSend(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	token := argString(args, 0)
	if token == "" {
		return map[string]any{"done": false}, nil
	}
	v, ok := a.outcomes.Load(token)
	if !ok {
		return map[string]any{"done": false}, nil
	}
	p := v.(*pendingSend)
	timer := time.NewTimer(6 * time.Second)
	defer timer.Stop()
	select {
	case <-p.done:
		return p.out, nil
	case <-timer.C:
		return map[string]any{"done": false}, nil
	}
}

// hasMedia reports whether any element carries a rich-media payload (image,
// voice, video, file) whose native send blocks on an upload.
func hasMedia(elements []any) bool {
	for _, raw := range elements {
		el, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		for _, k := range []string{"picElement", "pttElement", "videoElement", "fileElement", "imageElement", "voiceElement"} {
			if el[k] != nil {
				return true
			}
		}
	}
	return false
}

// mediaPath asks QQ where a media file must live in its cache.
func (a *msgAtom) mediaPath(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	m, err := a.msgs()
	if err != nil {
		return nil, err
	}
	obj, err := a.napi.Object()
	if err != nil {
		return nil, err
	}
	if err := a.setStr(obj, "md5HexStr", argString(args, 0)); err != nil {
		return nil, err
	}
	if err := a.setStr(obj, "fileName", argString(args, 1)); err != nil {
		return nil, err
	}
	if err := a.setInt(obj, "elementType", argInt(args, 2)); err != nil {
		return nil, err
	}
	if err := a.setInt(obj, "elementSubType", argInt(args, 3)); err != nil {
		return nil, err
	}
	if err := a.setInt(obj, "thumbSize", 0); err != nil {
		return nil, err
	}
	if err := a.setBool(obj, "needCreate", true); err != nil {
		return nil, err
	}
	if err := a.setInt(obj, "downloadType", 1); err != nil {
		return nil, err
	}
	if err := a.setStr(obj, "file_uuid", ""); err != nil {
		return nil, err
	}
	return a.callAndSer(m, "getRichMediaFilePathForGuild", obj)
}

// recallMsg withdraws one of this account's messages by its server-assigned id.
func (a *msgAtom) recallMsg(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	m, err := a.msgs()
	if err != nil {
		return nil, err
	}
	p, err := a.peer(argInt(args, 0), argString(args, 1))
	if err != nil {
		return nil, err
	}
	ids, err := a.goToJS(argStrings(args, 2))
	if err != nil {
		return nil, err
	}
	return a.callAndSer(m, "recallMsg", p, ids)
}

// fetchMultiMsgRaw reads one merged-forward level by root and parent message id.
func (a *msgAtom) fetchMultiMsgRaw(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	m, err := a.msgs()
	if err != nil {
		return nil, err
	}
	if err := a.hasMethod(m, "getMultiMsg"); err != nil {
		return nil, err
	}
	root := argString(args, 2)
	parent := argString(args, 3)
	if parent == "" {
		parent = root
	}
	p, err := a.peer(argInt(args, 0), argString(args, 1))
	if err != nil {
		return nil, err
	}
	rootV, err := a.napi.String(root)
	if err != nil {
		return nil, err
	}
	parentV, err := a.napi.String(parent)
	if err != nil {
		return nil, err
	}
	return a.callAndSer(m, "getMultiMsg", p, rootV, parentV)
}

// multiForwardMsgWithComment builds and sends the complete merged message.
func (a *msgAtom) multiForwardMsgWithComment(params json.RawMessage) (any, error) {
	outer, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	callArgs := argArray(outer, 0)
	if len(callArgs) != 5 {
		return nil, fmt.Errorf("multiForwardMsgWithComment requires five native arguments")
	}
	m, err := a.msgs()
	if err != nil {
		return nil, err
	}
	if err := a.hasMethod(m, "multiForwardMsgWithComment"); err != nil {
		return nil, err
	}
	argv := make([]NapiValue, 5)
	for i := 0; i < 4; i++ {
		jv, err := a.goToJS(callArgs[i])
		if err != nil {
			return nil, err
		}
		argv[i] = jv
	}
	argv[4], err = a.mapArg(callArgs[4])
	if err != nil {
		return nil, err
	}
	return a.callAndSer(m, "multiForwardMsgWithComment", argv...)
}

// uploadLongMsgContend sends the prebuilt SendLongMsgReq through the kernel's
// contend SSO sender and returns the raw SendLongMsgResp buffer as rsp.
func (a *msgAtom) uploadLongMsgContend(raw []byte) (map[string]any, error) {
	m, err := a.msgs()
	if err != nil {
		return nil, err
	}
	defer release(m)
	if err := a.hasMethod(m, "sendSsoCmdReqByContend"); err != nil {
		return nil, err
	}
	buf, err := a.bufferFrom(raw)
	if err != nil {
		return nil, err
	}
	defer release(buf)
	cmd, err := a.napi.String("trpc.group.long_msg_interface.MsgService.SsoSendLongMsg")
	if err != nil {
		return nil, err
	}
	defer release(cmd)
	r, err := a.napi.CallMethod(m, "sendSsoCmdReqByContend", cmd, buf)
	if err != nil {
		release(r)
		return nil, err
	}
	v, err := awaitIfNeeded(a.napi, a, r)
	if err != nil {
		release(v)
		return nil, err
	}
	defer release(v)
	result := -1
	if n, ok := a.readIntField(v, "result"); ok {
		result = n
	}
	out := map[string]any{"result": result, "errMsg": a.readStringField(v, "errMsg")}
	if rsp, ok := a.ssoRespBytes(v); ok && len(rsp) > 0 {
		out["rsp"] = base64.StdEncoding.EncodeToString(rsp)
	}
	return out, nil
}

// uploadLongMsg sends a prebuilt SsoSendLongMsg request over raw MSF and
// returns the response bytes, bypassing the kernel's contend command filter.
func (a *msgAtom) uploadLongMsg(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	raw, err := base64.StdEncoding.DecodeString(argString(args, 0))
	if err != nil || len(raw) == 0 {
		return nil, fmt.Errorf("uploadLongMsg requires a base64 request")
	}
	account := strings.TrimSpace(argString(args, 1))
	for _, r := range account {
		if r < '0' || r > '9' {
			return nil, fmt.Errorf("uploadLongMsg account must be numeric")
		}
	}
	// Prefer the contend SSO sender: it carries a real reply where raw MSF was
	// send-only and ECDH returned a task error.
	hexData := hex.EncodeToString(raw)
	if out, cerr := a.uploadLongMsgContend(raw); cerr == nil {
		if rsp, _ := out["rsp"].(string); rsp != "" {
			diagLog(fmt.Sprintf("uploadLongMsg contend ok rspLen=%d", len(rsp)))
			return out, nil
		}
		diagLog(fmt.Sprintf("uploadLongMsg contend empty rsp result=%v errMsg=%q reqHex=%s", out["result"], out["errMsg"], hexData))
	} else {
		diagLog(fmt.Sprintf("uploadLongMsg contend failed: %v reqHex=%s", cerr, hexData))
	}
	setup := `return (function(){try{
		var w=globalThis.__goqWrapperFound;
		var s=globalThis.__goqLiveSess||globalThis.__bf_sess;
		if(!s&&w&&w.NodeIQQNTWrapperSession){
			var C=w.NodeIQQNTWrapperSession;
			var g=C.getNTWrapperSession||C.get||C.getSession;
			if(g){ var ids=['nt_1','nt_2','nt_3','nt_4','nt_5']; for(var i=0;i<ids.length;i++){try{var t=g(ids[i]); if(t){s=t;break;}}catch(e){}} }
		}
		if(!s) return 'ERR no-session';
		var m=null; try{ if(typeof s.getMSFService==='function') m=s.getMSFService(); }catch(ex){}
		if(!m||typeof m.sendMsfRequest!=='function') return 'ERR no-msf';
		var requestId='goqfwd_'+Math.random().toString(36).slice(2)+'_'+Date.now();
		var diag={paths:[],fails:[],hooked:0,scanned:0};
		try{ var pk=[];var cur=m;for(var d=0;cur&&d<3;d++,cur=Object.getPrototypeOf(cur)){Object.getOwnPropertyNames(cur).forEach(function(n){pk.push(n);});} diag.msfKeys=pk.slice(0,100); }catch(e){}
		try{ var sk=[];Object.getOwnPropertyNames(s).forEach(function(n){sk.push(n);}); diag.sessKeys=sk.slice(0,80); }catch(e){}
		var replies=[]; globalThis.__goqUploadReplies=replies;
		globalThis.__goqUploadRes={done:false,requestId:requestId};
		function extract(args){
			var out={strings:[]};
			function addStr(v){ if(out.strings.length<10) out.strings.push(String(v).slice(0,400)); }
			function scan(o,depth,path){
				if(o===null||o===undefined||depth>4) return;
				if(typeof o==='string'){ addStr(o); return; }
				if(typeof o==='number'||typeof o==='boolean'){ if(out[path]===undefined&&depth<=1) out[path]=o; return; }
				if(Buffer.isBuffer(o)||o instanceof Uint8Array){ if(!out.b64){out.b64=Buffer.from(o).toString('base64');out.binPath=path;} return; }
				if(typeof o!=='object') return;
				try{
					['ssoRetCode','trpcRetCode','trpcFuncCode','errorMsg'].forEach(function(k){ if(o[k]!==undefined&&o[k]!==null&&out[k]===undefined) out[k]=String(o[k]).slice(0,300); });
					var ks=Object.keys(o);
					for(var i=0;i<ks.length&&i<60;i++){
						var k=ks[i]; if(k==='transInfoMap') continue;
						var v=null; try{ v=o[k]; }catch(e){ continue; }
						if(v===null||v===undefined) continue;
						if(Buffer.isBuffer(v)||v instanceof Uint8Array){
							if(k==='pbBuffer'||k==='rsp'||k==='rspbuffer'||k==='responseData'){ out.b64=Buffer.from(v).toString('base64'); out.binPath=path+'.'+k; }
							else if(!out.b64){ out.b64=Buffer.from(v).toString('base64'); out.binPath=path+'.'+k; }
						} else if(typeof v==='string'){
							if(k==='ssoCmd'||k==='cmd'||k==='requestId'||k==='callbackRequestId'||k==='errorMsg'){ if(out[k]===undefined) out[k]=v.slice(0,400); }
							addStr(v);
						} else if(typeof v==='number'||typeof v==='boolean'){ if(out[k]===undefined) out[k]=String(v).slice(0,100); }
						else if(typeof v==='object'){ scan(v,depth+1,path+'.'+k); }
					}
				}catch(e){}
			}
			for(var i=0;i<args.length;i++) scan(args[i],0,'a'+i);
			return out;
		}
		function onReply(args){
			var rep=extract(args);
			replies.push(rep);
			try{
				var joined=JSON.stringify(rep.strings||[])+' '+(rep.requestId||'')+' '+(rep.callbackRequestId||'');
				if(joined.indexOf(requestId)>=0){
					globalThis.__goqUploadRes={done:true,requestId:requestId,b64:rep.b64||'',matched:true,result:(rep.trpcRetCode||rep.ssoRetCode||''),errMsg:rep.errorMsg||'',codes:rep};
				}
			}catch(e){}
		}
		var hookedSet=new WeakSet();
		function hook(o,path){
			if(!o||(typeof o!=='object'&&typeof o!=='function')||hookedSet.has(o)) return false;
			var orig=null; try{ orig=o.onSendMsfReply; }catch(e){ return false; }
			if(typeof orig!=='function') return false;
			if(orig.__goqUploadWrapped){ hookedSet.add(o); return false; }
			var wrapper=function(){ var args=Array.prototype.slice.call(arguments); try{ onReply(args); }catch(e){} return orig.apply(this,arguments); };
			wrapper.__goqUploadWrapped=true;
			try{ Object.defineProperty(o,'onSendMsfReply',{value:wrapper,writable:true,configurable:true,enumerable:false}); hookedSet.add(o); diag.hooked++; diag.paths.push(path); return true; }
			catch(e){
				try{ o.onSendMsfReply=wrapper; hookedSet.add(o); diag.hooked++; diag.paths.push(path); return true; }
				catch(e2){ if(diag.fails.length<10) diag.fails.push(path+':'+String(e2).slice(0,80)); }
			}
			return false;
		}
		var budget=25000;
		function walk(o,path,depth){
			if(budget<=0||depth>5||!o||(typeof o!=='object'&&typeof o!=='function')) return;
			if(hookedSet.has(o)) return;
			try{ if(walk.seen.has(o)) return; walk.seen.add(o); }catch(e){ return; }
			budget--; diag.scanned++;
			try{ if(!globalThis.__goqFoundEcdh&&typeof o.getECDHService==='function'){ var ev=o.getECDHService(); if(ev){ globalThis.__goqFoundEcdh=ev; diag.ecdhPath=path+'.getECDHService'; } } }catch(e){}
			try{ if(typeof o.onSendMsfReply==='function'){ if(hook(o,path)) return; } }catch(e){}
			if(depth>=5) return;
			var names=[]; try{ names=Object.getOwnPropertyNames(o).slice(0,120); }catch(e){ return; }
			for(var i=0;i<names.length&&budget>0;i++){
				var n=names[i]; if(n==='prototype'||n==='constructor'||n==='caller'||n==='callee'||n==='arguments') continue;
				var v=null; try{ v=o[n]; }catch(e){ continue; }
				if(v&&(typeof v==='object'||typeof v==='function')) walk(v,path+'.'+n,depth+1);
			}
		}
		walk.seen=new WeakSet();
		globalThis.__goqFoundEcdh=null;
		walk(m,'msf',0);
		walk(s,'sess',0);
		if(w) walk(w,'wrapper',0);
		try{ var gk=Object.getOwnPropertyNames(globalThis); for(var i=0;i<gk.length&&i<1500;i++){ var k=gk[i]; if(k==='globalThis'||k==='process'||k==='console'||k==='Buffer'||k==='require'||k==='module'||k==='exports'||k==='__goqUploadRes'||k==='__goqUploadReplies') continue; var gv=null; try{ gv=globalThis[k]; }catch(e){ continue; } if(gv&&(typeof gv==='object'||typeof gv==='function')) walk(gv,'g.'+k,0); } }catch(e){ diag.globalErr=String(e).slice(0,120); }
		try{
			var req=(process.mainModule&&process.mainModule.require)?process.mainModule.require:(typeof require==='function'?require:null);
			var cache=req&&req.cache;
			if(cache){ var ck=Object.keys(cache); for(var ci=0;ci<ck.length&&ci<1200&&budget>0;ci++){ var p=ck[ci]; if(!/major\.node|wrapper\.node|app\.asar|background|main|qq/i.test(p)) continue; var mod=null; try{ mod=cache[p]; }catch(e){ continue; } if(!mod) continue; var ex=null; try{ ex=mod.exports; }catch(e){} if(ex) walk(ex,'cache:'+p.slice(-70),0); } }
		}catch(e){ diag.cacheErr=String(e).slice(0,120); }
		diag.budget=budget;
		globalThis.__goqUploadDiag=diag;
		var ecdh=null;
		try{ if(typeof s.getECDHService==='function'){ ecdh=s.getECDHService(); diag.ecdhSource='session'; } }catch(ex){}
		if(!ecdh&&globalThis.__goqFoundEcdh){ ecdh=globalThis.__goqFoundEcdh; diag.ecdhSource='scan'; }
		diag.engineKeys=[];
		if(!ecdh&&w){
			var E=null; try{ E=w.NodeIQQNTWrapperEngine; }catch(e){}
			if(E){
				try{ var ek0=[]; var curE=E; for(var d=0;curE&&d<3;d++,curE=Object.getPrototypeOf(curE)){Object.getOwnPropertyNames(curE).forEach(function(n){ek0.push(n);});} diag.engineKeys=ek0.slice(0,80); }catch(e){}
				try{ if(typeof E.getECDHService==='function'){ ecdh=E.getECDHService(); diag.ecdhSource='engine-static'; } }catch(e){}
				try{ if(!ecdh&&typeof E.get==='function'){ var eng=E.get(); if(eng&&typeof eng.getECDHService==='function'){ ecdh=eng.getECDHService(); diag.ecdhSource='engine-get'; } } }catch(e){}
				try{ if(!ecdh&&typeof E==='function'){ var eng2=new E(); if(eng2&&typeof eng2.getECDHService==='function'){ ecdh=eng2.getECDHService(); diag.ecdhSource='engine-new'; } } }catch(e){}
			}
		}
		try{ if(!ecdh&&w&&typeof w.getECDHService==='function'){ ecdh=w.getECDHService(); diag.ecdhSource='wrapper'; } }catch(e){}
		diag.ecdhKeys=[];
		if(ecdh){ try{ var ek=[]; var cur=ecdh; for(var d=0;cur&&d<3;d++,cur=Object.getPrototypeOf(cur)){Object.getOwnPropertyNames(cur).forEach(function(n){ek.push(n);});} diag.ecdhKeys=ek.slice(0,80); }catch(e){} }
		globalThis.__goqEcdhResult={done:false,candidates:[],trials:[]};
		var ecdhCalls=[];
		function collectCandidates(v,out,depth){
			if(v===null||v===undefined||depth>4) return;
			if(Buffer.isBuffer(v)||v instanceof Uint8Array){ var b=Buffer.from(v).toString('base64'); if(b) out.b64.push(b); return; }
			if(typeof v==='string'){
				if(out.strs.length<12) out.strs.push(v.slice(0,400));
				if(v.length>=4&&v.length%4===0&&/^[A-Za-z0-9+/]+={0,2}$/.test(v)) out.b64.push(v);
				return;
			}
			if(typeof v==='number'||typeof v==='boolean'){ if(out.vals.length<12) out.vals.push(String(v)); return; }
			if(typeof v!=='object') return;
			try{
				['result','errMsg','retCode','code','error','message','resId','requestId','seq','cmd'].forEach(function(k){ if(v[k]!==undefined&&v[k]!==null&&out.fields[k]===undefined) out.fields[k]=String(v[k]).slice(0,300); });
				var ks=Object.keys(v).slice(0,50);
				for(var i=0;i<ks.length;i++){
					var k=ks[i]; if(k==='transInfoMap') continue;
					var val=null; try{ val=v[k]; }catch(e){ continue; }
					collectCandidates(val,out,depth+1);
					if(typeof val==='string'&&out.strs.length<12) out.strs.push(k+'='+val.slice(0,250));
				}
			}catch(e){}
		}
		diag.ecdhInit='';
		try{ if(ecdh&&typeof ecdh.init==='function'){ var ir=ecdh.init(); diag.ecdhInit=String(ir); if(ir&&typeof ir.then==='function'){ ir.then(function(v){diag.ecdhInitResolved=String(v);},function(e){diag.ecdhInitRejected=String(e).slice(0,200);}); } } }catch(e){ diag.ecdhInitErr=String(e).slice(0,250); }
		diag.deviceInfo='';
		try{
			var eng=null; if(w&&w.NodeIQQNTWrapperEngine&&typeof w.NodeIQQNTWrapperEngine.get==='function'){ eng=w.NodeIQQNTWrapperEngine.get(); }
			if(eng&&typeof eng.getDeviceInfo==='function'){
				var dev=eng.getDeviceInfo(); diag.deviceInfo=String(JSON.stringify(dev)).slice(0,400);
				var guid=dev&&(dev.guid||dev.deviceGuid||dev.machineId);
				if(guid&&ecdh&&typeof ecdh.setGuid==='function'){ try{ ecdh.setGuid(String(guid)); diag.setGuid='ok'; }catch(e){ diag.setGuid='err:'+String(e).slice(0,120); } }
			}
		}catch(e){ diag.deviceInfo='err:'+String(e).slice(0,160); }
		if(ecdh&&typeof ecdh.sendSSORequest==='function'){
			var hexData='` + hexData + `';
			var reqBytes=Buffer.from(hexData,'hex');
			var b64Data=reqBytes.toString('base64');
			var rawData=reqBytes.toString('latin1');
			var dataVars=[{tag:'hex',v:hexData},{tag:'b64',v:b64Data},{tag:'raw',v:rawData},{tag:'empty',v:''}];
			var vecVars=[{tag:'reqBuf',v:reqBytes},{tag:'reqU8',v:new Uint8Array(reqBytes)},{tag:'emptyU8',v:new Uint8Array(0)},{tag:'emptyStr',v:''}];
			var svcVars=[0,1];
			for(var si=0;si<svcVars.length;si++) for(var di=0;di<dataVars.length;di++) for(var vi=0;vi<vecVars.length;vi++){
				(function(svc,dv,vv){
					var tag='ecdh_s'+svc+'_'+dv.tag+'_'+vv.tag;
					var rec={tag:tag,state:'pending'}; ecdhCalls.push(rec);
					try{
						var ret=ecdh.sendSSORequest('trpc.group.long_msg_interface.MsgService.SsoSendLongMsg',svc,dv.v,vv.v);
						if(ret&&typeof ret.then==='function'){
							ret.then(function(v){ try{ var out={b64:[],strs:[],vals:[],fields:{}}; collectCandidates(v,out,0); rec.state='resolved'; rec.out=out; }catch(e){ rec.state='resolved'; } }, function(er){ rec.state='rejected'; rec.err=String(er).slice(0,400); });
						} else { rec.state='sync'; try{ var out2={b64:[],strs:[],vals:[],fields:{}}; collectCandidates(ret,out2,0); rec.out=out2; }catch(e){} }
					}catch(ex){ rec.state='throw'; rec.err=String(ex).slice(0,400); }
				})(svcVars[si],dataVars[di],vecVars[vi]);
			}
		} else if(ecdh) { diag.ecdhErr='no-sendSSORequest'; } else { diag.ecdhErr='no-ecdh-service'; }
		try{
			var ms=null; try{ if(typeof s.getMsgService==='function') ms=s.getMsgService(); }catch(e){}
			if(ms&&typeof ms.sendSsoCmdReqByContend==='function'){
				var recS={tag:'contend_exact',state:'pending'}; ecdhCalls.push(recS);
				try{
					var retS=ms.sendSsoCmdReqByContend('trpc.group.long_msg_interface.MsgService.SsoSendLongMsg', Buffer.from(hexData,'hex'));
					if(retS&&typeof retS.then==='function'){
						retS.then(function(v){ try{ var outS={b64:[],strs:[],vals:[],fields:{}}; collectCandidates(v,outS,0); recS.state='resolved'; recS.out=outS; }catch(e){ recS.state='resolved'; } }, function(er){ recS.state='rejected'; recS.err=String(er).slice(0,400); });
					} else { recS.state='sync'; try{ var outS2={b64:[],strs:[],vals:[],fields:{}}; collectCandidates(retS,outS2,0); recS.out=outS2; }catch(e){} }
				}catch(ex){ recS.state='throw'; recS.err=String(ex).slice(0,400); }
			}
		}catch(e){}
		var started=Date.now();
		var timer=setInterval(function(){
			try{
				if(globalThis.__goqUploadRes&&globalThis.__goqUploadRes.done){ clearInterval(timer); return; }
				var pending=false; var cands=[];
				for(var ei2=0;ei2<ecdhCalls.length;ei2++){ var ec=ecdhCalls[ei2]; if(ec.state==='pending'){ pending=true; } if(ec.out&&ec.out.b64&&ec.out.b64.length){ for(var bi=0;bi<ec.out.b64.length&&cands.length<60;bi++){ if(cands.indexOf(ec.out.b64[bi])<0) cands.push(ec.out.b64[bi]); } } }
				if(cands.length>0){ globalThis.__goqEcdhResult={done:true,candidates:cands,trials:ecdhCalls}; globalThis.__goqUploadRes={done:true,requestId:requestId,candidates:cands,via:'ecdh',diag:diag,trials:ecdhCalls.map(function(x){return {tag:x.tag,state:x.state,err:x.err||'',fields:(x.out&&x.out.fields)||null};})}; clearInterval(timer); return; }
				if(!pending&&ecdhCalls.length>0){ globalThis.__goqEcdhResult={done:true,candidates:cands,trials:ecdhCalls}; }
				if(Date.now()-started>20000){ globalThis.__goqUploadRes={done:true,timeout:true,candidates:cands,diag:diag,replies:replies.slice(-4),trials:ecdhCalls.map(function(x){return {tag:x.tag,state:x.state,err:x.err||'',fields:(x.out&&x.out.fields)||null};})}; clearInterval(timer); return; }
				if(Date.now()-started>8000&&replies.length>0){
					for(var i=replies.length-1;i>=0;i--){ var r=replies[i]; if(r&&r.b64&&JSON.stringify(r.strings||[]).indexOf('long_msg_interface')>=0){ globalThis.__goqUploadRes={done:true,requestId:requestId,b64:r.b64,matched:false,result:(r.trpcRetCode||r.ssoRetCode||''),errMsg:r.errorMsg||'',codes:r,diag:diag}; clearInterval(timer); return; } }
				}
			}catch(e){}
		},200);
		try{
			var opt={sendTimeout:15000,sendTimeoutOnSlowNet:15000,resendNum:1,sendOptions:1,reqTargetAccountType:1,account:'` + account + `',accountType:1,transInfoMap:new Map()};
			var p=m.sendMsfRequest.call(m,requestId,'trpc.group.long_msg_interface.MsgService.SsoSendLongMsg',Buffer.from('` + hexData + `','hex'),opt);
			if(p&&typeof p.then==='function'){ p.then(function(v){ try{ if(v!==undefined&&v!==null){ var rep=extract([v]); if(rep&&rep.b64&&!globalThis.__goqUploadRes.done){ globalThis.__goqUploadRes={done:true,requestId:requestId,b64:rep.b64,matched:true,result:(rep.trpcRetCode||rep.ssoRetCode||''),errMsg:rep.errorMsg||'',codes:rep}; } } }catch(e){} },function(er){ if(!globalThis.__goqUploadRes.done) globalThis.__goqUploadRes={done:true,err:String(er).slice(0,300),diag:diag}; }); }
		}catch(ex){ globalThis.__goqUploadRes={done:true,err:String(ex).slice(0,300),diag:diag}; }
		return 'fired';
	}catch(ex){return 'EXC '+String(ex).slice(0,180);}})()`
	out, err := evalJS(a.napi, setup)
	if err != nil || out != "fired" {
		return nil, fmt.Errorf("uploadLongMsg raw MSF setup failed: %s (%v)", out, err)
	}
	deadline := time.Now().Add(21 * time.Second)
	for time.Now().Before(deadline) {
		js, jerr := evalJS(a.napi, `return JSON.stringify(globalThis.__goqUploadRes||{});`)
		if jerr == nil && js != "" {
			var res map[string]any
			if json.Unmarshal([]byte(js), &res) == nil {
				if done, _ := res["done"].(bool); done {
					if errMsg, _ := res["err"].(string); errMsg != "" {
						return nil, fmt.Errorf("uploadLongMsg raw MSF failed: %s", errMsg)
					}
					if to, _ := res["timeout"].(bool); to {
						diagLog(fmt.Sprintf("uploadLongMsg raw MSF timeout res=%s", truncateRunes(js, 2000)))
						return nil, fmt.Errorf("uploadLongMsg raw MSF timed out: %s", truncateRunes(js, 2000))
					}
					b64, _ := res["b64"].(string)
					result, _ := res["result"].(string)
					errMsg, _ := res["errMsg"].(string)
					cands := []string{}
					if list, ok := res["candidates"].([]any); ok {
						for _, item := range list {
							if s, ok := item.(string); ok && s != "" {
								cands = append(cands, s)
							}
						}
					}
					if b64 != "" {
						cands = append([]string{b64}, cands...)
					}
					if len(cands) == 0 {
						diagLog(fmt.Sprintf("uploadLongMsg raw MSF empty res=%s", truncateRunes(js, 2000)))
						return nil, fmt.Errorf("uploadLongMsg raw MSF returned no payload: %s", truncateRunes(js, 2000))
					}
					if via, _ := res["via"].(string); via == "ecdh" {
						diagJSON, _ := json.Marshal(res["trials"])
						diagLog(fmt.Sprintf("uploadLongMsg via=ecdh candidates=%d trials=%s", len(cands), truncateRunes(string(diagJSON), 1800)))
					}
					return map[string]any{"rsp": cands[0], "candidates": cands, "result": result, "errMsg": errMsg}, nil
				}
			}
		}
		time.Sleep(40 * time.Millisecond)
	}
	return nil, fmt.Errorf("uploadLongMsg raw MSF timed out")
}

// buildMultiForwardMsg asks QQ to build/upload a forward card element from stored messages.
func (a *msgAtom) buildMultiForwardMsg(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	ids := argStrings(args, 2)
	if ids == nil {
		ids = []string{}
	}
	idsJSON, _ := json.Marshal(ids)
	peerJSON, _ := json.Marshal(map[string]any{
		"chatType": argInt(args, 0),
		"peerUid":  argString(args, 1),
		"guildId":  "",
	})
	reqJSON, _ := json.Marshal(map[string]any{
		"srcMsgIds":  json.RawMessage(idsJSON),
		"srcContact": json.RawMessage(peerJSON),
	})
	setup := `return (function(){try{
		var w=globalThis.__goqWrapperFound;
		var s=globalThis.__goqLiveSess||globalThis.__bf_sess;
		if(!s&&w&&w.NodeIQQNTWrapperSession){
			var C=w.NodeIQQNTWrapperSession;
			var g=C.getNTWrapperSession||C.get||C.getSession;
			if(g){ var ids=['nt_1','nt_2','nt_3','nt_4','nt_5']; for(var i=0;i<ids.length;i++){try{var t=g(ids[i]); if(t){s=t;break;}}catch(e){}} }
		}
		if(!s) return 'ERR no-session';
		var m=null; try{ if(typeof s.getMsgService==='function') m=s.getMsgService(); }catch(ex){}
		if(!m||typeof m.buildMultiForwardMsg!=='function') return 'ERR no-build';
		function pack(v){ try{ return JSON.stringify(v, function(k,x){ if(typeof x==='bigint') return String(x); if(x instanceof Uint8Array) return {__u8:Array.prototype.slice.call(x,0,64)}; return x; }); }catch(e){ return JSON.stringify({serErr:String(e).slice(0,200)}); } }
		globalThis.__goqBuildRes={done:false};
		var req=` + string(reqJSON) + `;
		try{
			var r=m.buildMultiForwardMsg(req);
			if(r&&typeof r.then==='function'){
				r.then(function(v){ globalThis.__goqBuildRes={done:true,txt:pack(v)}; },function(e){ globalThis.__goqBuildRes={done:true,err:String(e).slice(0,400)}; });
				setTimeout(function(){ if(!globalThis.__goqBuildRes.done) globalThis.__goqBuildRes={done:true,timeout:true}; },8000);
			} else { globalThis.__goqBuildRes={done:true,txt:pack(r)}; }
		}catch(ex){ globalThis.__goqBuildRes={done:true,err:String(ex).slice(0,400)}; }
		return 'fired';
	}catch(ex){return 'EXC '+String(ex).slice(0,180);}})()`
	out, err := evalJS(a.napi, setup)
	if err != nil || out != "fired" {
		return nil, fmt.Errorf("buildMultiForwardMsg setup failed: %s (%v)", out, err)
	}
	deadline := time.Now().Add(9 * time.Second)
	for time.Now().Before(deadline) {
		js, jerr := evalJS(a.napi, `return JSON.stringify(globalThis.__goqBuildRes||{});`)
		if jerr == nil && js != "" {
			var res map[string]any
			if json.Unmarshal([]byte(js), &res) == nil {
				if done, _ := res["done"].(bool); done {
					if errMsg, _ := res["err"].(string); errMsg != "" {
						return nil, fmt.Errorf("buildMultiForwardMsg failed: %s", errMsg)
					}
					if to, _ := res["timeout"].(bool); to {
						return nil, fmt.Errorf("buildMultiForwardMsg timed out")
					}
					txt, _ := res["txt"].(string)
					var value any
					if json.Unmarshal([]byte(txt), &value) != nil {
						return nil, fmt.Errorf("buildMultiForwardMsg result decode failed")
					}
					return value, nil
				}
			}
		}
		time.Sleep(40 * time.Millisecond)
	}
	return nil, fmt.Errorf("buildMultiForwardMsg timed out")
}

// multiForwardMsg forwards existing QQ server message ids into a destination.
func (a *msgAtom) multiForwardMsg(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	m, err := a.msgs()
	if err != nil {
		return nil, err
	}
	if err := a.hasMethod(m, "multiForwardMsg"); err != nil {
		return nil, err
	}
	dst, err := a.peer(argInt(args, 0), argString(args, 1))
	if err != nil {
		return nil, err
	}
	src, err := a.peer(argInt(args, 2), argString(args, 3))
	if err != nil {
		return nil, err
	}
	msgIDs := argStrings(args, 4)
	if msgIDs == nil {
		msgIDs = []string{}
	}
	ids, err := a.goToJS(msgIDs)
	if err != nil {
		return nil, err
	}
	return a.callAndSer(m, "multiForwardMsg", dst, src, ids)
}

// sendPoke nudges a conversation member over the poke OIDB SSO, building the
// protobuf body by hand because QQ exposes only the raw SSO sender for nudges.
func (a *msgAtom) sendPoke(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	chatType := argInt(args, 0)
	isGroup := chatType == 2
	peer := parseUin(argString(args, 1))
	target := parseUin(argString(args, 2))
	if target == 0 {
		target = peer
	}
	body := pbUint(1, target)
	if isGroup {
		body = append(body, pbUint(2, peer)...)
	} else {
		body = append(body, pbUint(5, peer)...)
	}
	body = append(body, pbUint(6, 0)...)
	m, err := a.msgs()
	if err != nil {
		return nil, err
	}
	if err := a.hasMethod(m, "sendSsoCmdReqByContend"); err != nil {
		return nil, err
	}
	buf, err := a.bufferFrom(body)
	if err != nil {
		return nil, err
	}
	cmd, err := a.napi.String("OidbSvcTrpcTcp.0xED3_1")
	if err != nil {
		return nil, err
	}
	// The poke SSO resolves slowly; fire-and-forget so the request returns
	// immediately and the nudge outcome arrives via the listener stream.
	return a.callFireForget(m, "sendSsoCmdReqByContend", cmd, buf)
}

// pttText transcribes one voice message over the pttTrans SSO. args is the
// resolved record {isGroup, msgId, senderUin, peerUin, md5Hex, duration, size,
// format, uuid, fileId}; the reply is {result, errMsg, text}.
func (a *msgAtom) pttText(params json.RawMessage) (any, error) {
	outer, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	arg := argMap(outer, 0)
	if arg == nil {
		return nil, fmt.Errorf("pttText requires an args object")
	}
	m, err := a.msgs()
	if err != nil {
		return nil, err
	}
	if err := a.hasMethod(m, "sendSsoCmdReqByContend"); err != nil {
		return nil, err
	}
	isGroup, _ := arg["isGroup"].(bool)
	item := a.pttItem(arg, isGroup)
	body := pbUint(1, boolUint(isGroup, 1, 2))
	if isGroup {
		body = append(body, pbBytes(2, item)...)
	} else {
		body = append(body, pbBytes(3, item)...)
	}
	cmdName := "pttTrans.TransC2CPttReq"
	if isGroup {
		cmdName = "pttTrans.TransGroupPttReq"
	}
	buf, err := a.bufferFrom(body)
	if err != nil {
		return nil, err
	}
	cmd, err := a.napi.String(cmdName)
	if err != nil {
		return nil, err
	}
	r, err := a.napi.CallMethod(m, "sendSsoCmdReqByContend", cmd, buf)
	if err != nil {
		return nil, err
	}
	v, err := a.napi.AwaitPromise(r)
	if err != nil {
		release(r)
		return nil, err
	}
	defer release(v)
	result := -1
	if n, ok := a.readIntField(v, "result"); ok {
		result = n
	}
	errMsg := a.readStringField(v, "errMsg")
	text := ""
	if raw, ok := a.respBytes(v); ok {
		text, _ = decodePttText(raw, isGroup)
	}
	return map[string]any{"result": result, "errMsg": errMsg, "text": text}, nil
}

func (a *msgAtom) pttItem(arg map[string]any, isGroup bool) []byte {
	item := pbUint64(1, argUint64Str(arg, "msgId"))
	item = append(item, pbUint64(2, argUint64Str(arg, "senderUin"))...)
	item = append(item, pbUint64(3, argUint64Str(arg, "peerUin"))...)
	uuid := argStringField(arg, "uuid")
	md5Hex := argStringField(arg, "md5Hex")
	duration := argUintField(arg, "duration")
	size := argUintField(arg, "size")
	format := argUintField(arg, "format")
	fileID := argUintField(arg, "fileId")
	if isGroup {
		if fileID != 0 {
			item = append(item, pbUint(4, fileID)...)
		}
		if md5Hex != "" {
			item = append(item, pbStr(5, md5Hex)...)
		}
		if duration != 0 {
			item = append(item, pbUint(6, duration)...)
		}
		if size != 0 {
			item = append(item, pbUint(7, size)...)
		}
		if format != 0 {
			item = append(item, pbUint(8, format)...)
		}
		if uuid != "" {
			item = append(item, pbStr(9, uuid)...)
		}
	} else {
		if uuid != "" {
			item = append(item, pbStr(4, uuid)...)
		}
		if duration != 0 {
			item = append(item, pbUint(5, duration)...)
		}
		if size != 0 {
			item = append(item, pbUint(6, size)...)
		}
		if format != 0 {
			item = append(item, pbUint(7, format)...)
		}
		if md5Hex != "" {
			item = append(item, pbStr(9, md5Hex)...)
		}
	}
	return item
}

// sendNudge answers {result, errMsg}; -1 means QQ refused (no reason is given).
func (a *msgAtom) sendNudge(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	m, err := a.msgs()
	if err != nil {
		return nil, err
	}
	p, err := a.peer(argInt(args, 0), argString(args, 1))
	if err != nil {
		return nil, err
	}
	target, err := a.napi.String(argString(args, 2))
	if err != nil {
		return nil, err
	}
	one, err := a.napi.Int32(1)
	if err != nil {
		return nil, err
	}
	return a.callAndSer(m, "sendNudge", p, target, one)
}

// messageById reads one message record by id (getMsgsIncludeSelf).
func (a *msgAtom) messageById(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	m, err := a.msgs()
	if err != nil {
		return nil, err
	}
	if err := a.hasMethod(m, "getMsgsIncludeSelf"); err != nil {
		return nil, err
	}
	p, err := a.peer(argInt(args, 0), argString(args, 1))
	if err != nil {
		return nil, err
	}
	msgID, err := a.napi.String(argString(args, 2))
	if err != nil {
		return nil, err
	}
	one, err := a.napi.Int32(1)
	if err != nil {
		return nil, err
	}
	falseV, err := a.jsBool(false)
	if err != nil {
		return nil, err
	}
	return a.callAndSer(m, "getMsgsIncludeSelf", p, msgID, one, falseV)
}

// msgsBySeq reads count messages around a QQ sequence. desc=true walks toward
// older sequences; the native API returns the same {result,errMsg,msgList} shape.
func (a *msgAtom) msgsBySeq(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	m, err := a.msgs()
	if err != nil {
		return nil, err
	}
	if err := a.hasMethod(m, "getMsgsBySeqAndCount"); err != nil {
		return nil, err
	}
	p, err := a.peer(argInt(args, 0), argString(args, 1))
	if err != nil {
		return nil, err
	}
	seqV, err := a.napi.String(argString(args, 2))
	if err != nil {
		return nil, err
	}
	cntV, err := a.napi.Int32(int32(argInt(args, 3)))
	if err != nil {
		return nil, err
	}
	descV, err := a.jsBool(argBool(args, 4))
	if err != nil {
		return nil, err
	}
	// The last native argument is an opaque flag; false matches the goq probe.
	zeroV, err := a.jsBool(false)
	if err != nil {
		return nil, err
	}
	return a.callAndSer(m, "getMsgsBySeqAndCount", p, seqV, cntV, descV, zeroV)
}

// recentMsgs reads the newest messages of a conversation. getLatestDbMsgs reads
// the local message database (not the stale first-view snapshot); the other two
// are fallbacks, mirroring goq's method chain.
func (a *msgAtom) recentMsgs(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	// Never cache: callers poll this to confirm a just-sent upload and to serve
	// history, so a snapshot would hide every new message.
	if v := a.recentMsgsSync(args); v != nil {
		return v, nil
	}
	// The host unmarshals this into {result, errMsg, msgList}; an array here
	// breaks json.Unmarshal ("cannot unmarshal array into Go value").
	return map[string]any{"result": 0, "errMsg": "", "msgList": []any{}}, nil
}

func (a *msgAtom) recentMsgsSync(args []any) any {
	m, err := a.msgs()
	if err != nil {
		return nil
	}
	defer release(m)
	p, err := a.peer(argInt(args, 0), argString(args, 1))
	if err != nil {
		return nil
	}
	n := argInt(args, 2)
	if n <= 0 {
		n = 5
	}
	count, err := a.napi.Int32(int32(n))
	if err != nil {
		return nil
	}
	if a.hasMethod(m, "getLatestDbMsgs") == nil {
		out, err := a.callAndSer(m, "getLatestDbMsgs", p, count)
		if err != nil {
			return nil
		}
		if reply, ok := out.(map[string]any); ok {
			if list, ok := reply["msgList"].([]any); ok {
				diagLog(fmt.Sprintf("recentMsgs getLatestDbMsgs chat=%d peer=%s count=%d rows=%d",
					argInt(args, 0), argString(args, 1), n, len(list)))
			}
		}
		return out
	}
	if a.hasMethod(m, "getAioFirstViewLatestMsgs") == nil {
		out, err := a.callAndSer(m, "getAioFirstViewLatestMsgs", p, count)
		if err != nil {
			return nil
		}
		return out
	}
	empty, err := a.napi.String("")
	if err != nil {
		return nil
	}
	falseV, err := a.jsBool(false)
	if err != nil {
		return nil
	}
	out, err := a.callAndSer(m, "getMsgsIncludeSelf", p, empty, count, falseV)
	if err != nil {
		return nil
	}
	return out
}

// downloadMedia triggers QQ's own original-media download for one element. The
// host fires it per media element with a short timeout and ignores the reply, so
// it is fire-and-forget here too: repeated elements are deduped and the slow
// downloadRichMedia await runs in the background instead of piling up goroutines.
func (a *msgAtom) downloadMedia(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	key := "dl:" + argString(args, 0) + ":" + argString(args, 3) // msgId + elementId
	if _, ok := a.mcache.Load(key); ok {
		return map[string]any{"result": 0, "accepted": true}, nil
	}
	if _, loaded := a.fillInFlight.LoadOrStore(key, true); !loaded {
		go func() {
			fillSem <- struct{}{}
			defer func() { <-fillSem }()
			defer a.fillInFlight.Delete(key)
			a.fillDownloadMedia(key, args)
		}()
	}
	return map[string]any{"result": 0, "accepted": true}, nil
}

// fillDownloadMedia runs the slow downloadRichMedia call and caches the reply.
func (a *msgAtom) fillDownloadMedia(key string, args []any) {
	m, err := a.msgs()
	if err != nil {
		return
	}
	if err := a.hasMethod(m, "downloadRichMedia"); err != nil {
		return
	}
	obj, err := a.napi.Object()
	if err != nil {
		return
	}
	if err := a.setStr(obj, "fileModelId", "0"); err != nil {
		return
	}
	if err := a.setInt(obj, "downSourceType", 0); err != nil {
		return
	}
	if err := a.setInt(obj, "downloadSourceType", 0); err != nil {
		return
	}
	if err := a.setInt(obj, "triggerType", 1); err != nil {
		return
	}
	if err := a.setStr(obj, "msgId", argString(args, 0)); err != nil {
		return
	}
	if err := a.setInt(obj, "chatType", argInt(args, 1)); err != nil {
		return
	}
	if err := a.setStr(obj, "peerUid", argString(args, 2)); err != nil {
		return
	}
	if err := a.setStr(obj, "elementId", argString(args, 3)); err != nil {
		return
	}
	if err := a.setInt(obj, "thumbSize", 0); err != nil {
		return
	}
	if err := a.setInt(obj, "downloadType", 1); err != nil {
		return
	}
	if err := a.setStr(obj, "filePath", argString(args, 4)); err != nil {
		return
	}
	if out, err := a.callAndSer(m, "downloadRichMedia", obj); err == nil {
		a.mcache.Store(key, out)
	}
}
