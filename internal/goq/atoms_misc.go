package main

// atoms_misc.go — the saved-sticker (emoji), online-device and QZone atom
// family, migrated one-for-one from goq.
//
// The emoji atoms ride the message service (fetchFavEmojiList/addFavEmoji/
// deleteFavEmoji/modifyFavEmojiDesc plus the OIDB sendSsoCmdReqByContend used by
// moveCustomFace); the device snapshot arrives on a temporary kernel listener;
// the QZone atoms mix napi ticket/profile/cookie access with one raw HTTPS jump
// (qzoneSKey) which goq re-implements with net/http because it runs as a
// c-archive inside QQ and cannot reach goq's https closure.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// favEmojiOut is one saved sticker as goq fetchFavEmoji mapped it; the
// field names match the JSON the OneBot layer already decodes (CustomFace).
type favEmojiOut struct {
	EmoID   int64  `json:"emoId"`
	ResID   string `json:"resId"`
	MD5     string `json:"md5"`
	URL     string `json:"url"`
	Desc    string `json:"desc"`
	EmoPath string `json:"emoPath"`
}

// moveEntry is one {emojiId, md5} pair moveCustomFace orders over.
type moveEntry struct {
	EmojiID string
	MD5     string
}

// miscAtom carries the deps the misc atoms share.
type miscAtom struct {
	napi *Engine
	// mcache holds slow read replies (qzone cookies/keys, fav emoji) keyed by
	// their params, filled in the background so the getter walk never blocks.
	mcache sync.Map
	// fillInFlight dedups concurrent background fills for the same key.
	fillInFlight sync.Map
}

// registerMisc wires the family into the action table. boot.go calls it once;
// the summary wiring keeps this file free of boot.go edits.
func registerMisc(actions map[string]Action, eng *Engine, ctx *BootCtx) {
	a := &miscAtom{napi: eng}
	actions["fetchFavEmoji"] = a.fetchFavEmoji
	actions["addFavEmoji"] = a.addFavEmoji
	actions["deleteFavEmoji"] = a.deleteFavEmoji
	actions["modifyFavEmojiDesc"] = a.modifyFavEmojiDesc
	actions["moveCustomFace"] = a.moveCustomFace
	actions["getOnLineDev"] = a.getOnLineDev
	actions["qzoneClientKey"] = a.qzoneClientKey
	actions["setQQAvatar"] = a.setQQAvatar
	actions["qzoneCookies"] = a.qzoneCookies
	actions["qzoneSKey"] = a.qzoneSKey
	actions["qzonePSkey"] = a.qzonePSkey
}

// --- service objects (the same chains goq used) ----------------------

func (a *miscAtom) sess() (NapiValue, error) {
	return a.napi.LiveSession()
}

// msgs prefers the live getMsgService() instance with __bf_msgs as fallback,
// mirroring goq's msgs() chain (only the fresh service accepts listeners).
func (a *miscAtom) msgs() (NapiValue, error) {
	if s, err := a.sess(); err == nil {
		if m, merr := a.napi.CallMethod(s, "getMsgService"); merr == nil && m != 0 {
			switch a.jsTag(m) {
			case "[object Null]", "[object Undefined]":
				release(m)
			default:
				return m, nil
			}
		}
	}
	return a.napi.LiveMsgs()
}

func (a *miscAtom) profileService() (NapiValue, error) {
	s, err := a.sess()
	if err != nil {
		return 0, err
	}
	svc, err := a.napi.CallMethod(s, "getProfileService")
	if err != nil || svc == 0 {
		return 0, err
	}
	switch a.jsTag(svc) {
	case "[object Null]", "[object Undefined]":
		release(svc)
		return 0, fmt.Errorf("profile service not ready")
	}
	return svc, nil
}

func (a *miscAtom) selfUinGlobal() string {
	g, err := a.napi.GetGlobal()
	if err != nil {
		return ""
	}
	defer release(g)
	v, err := a.napi.GetNamedProperty(g, "__bf_selfUin")
	if err != nil {
		return ""
	}
	defer release(v)
	s, err := a.napi.ReadString(v)
	if err != nil {
		return ""
	}
	return s
}

// --- type probes ------------------------------------------------------------

// jsTag returns Object.prototype.toString.call(v), the cheapest type
// discriminator reachable through the bridge (no typeof/instanceof primitive).
func (a *miscAtom) jsTag(v NapiValue) string {
	g, err := a.napi.GetGlobal()
	if err != nil {
		return ""
	}
	defer release(g)
	objCtor, err := a.napi.GetNamedProperty(g, "Object")
	if err != nil {
		return ""
	}
	defer release(objCtor)
	proto, err := a.napi.GetNamedProperty(objCtor, "prototype")
	if err != nil {
		return ""
	}
	defer release(proto)
	toStr, err := a.napi.GetNamedProperty(proto, "toString")
	if err != nil {
		return ""
	}
	defer release(toStr)
	r, err := a.napi.CallFunction(v, toStr, nil)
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

func (a *miscAtom) isFunction(v NapiValue) bool { return a.jsTag(v) == "[object Function]" }

func (a *miscAtom) isPromise(v NapiValue) bool {
	then, err := a.napi.GetNamedProperty(v, "then")
	if err != nil {
		return false
	}
	ok := a.isFunction(then)
	release(then)
	return ok
}

func (a *miscAtom) hasMethod(obj NapiValue, name string) error {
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

// --- value construction -----------------------------------------------------

// jsBool builds a real boolean through Boolean(0/1); the VTable has no
// napi_get_boolean, and the kernel methods read true/false strictly.
func (a *miscAtom) jsBool(b bool) (NapiValue, error) {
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

// goToJS converts a decoded JSON value back into a native value. Numbers use
// int32 (the only number primitive in the VTable); the emoji payload fields are
// all small ints or strings.
func (a *miscAtom) goToJS(v any) (NapiValue, error) {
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
				return 0, err
			}
		}
		return arr, nil
	case []string:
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
				return 0, err
			}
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
				return 0, err
			}
		}
		return obj, nil
	default:
		return 0, fmt.Errorf("goToJS: unsupported type %T", v)
	}
}

// bufferFrom builds a Node Buffer from raw bytes; sendSsoCmdReqByContend needs a
// Buffer, not a plain array.
func (a *miscAtom) bufferFrom(bytes []byte) (NapiValue, error) {
	arr, err := a.napi.Array(len(bytes))
	if err != nil {
		return 0, err
	}
	defer release(arr)
	for i, b := range bytes {
		iv, err := a.napi.Int32(int32(b))
		if err != nil {
			return 0, err
		}
		if err := a.napi.SetElement(arr, uint32(i), iv); err != nil {
			release(iv)
			return 0, err
		}
		release(iv)
	}
	g, err := a.napi.GetGlobal()
	if err != nil {
		return 0, err
	}
	defer release(g)
	bufCtor, err := a.napi.GetNamedProperty(g, "Buffer")
	if err != nil {
		return 0, err
	}
	defer release(bufCtor)
	fromFn, err := a.napi.GetNamedProperty(bufCtor, "from")
	if err != nil {
		return 0, err
	}
	defer release(fromFn)
	return a.napi.CallFunction(bufCtor, fromFn, []NapiValue{arr})
}

// --- reply helpers ----------------------------------------------------------

// awaitReply awaits a promise-or-value result. A bare (non-thenable) value makes
// AwaitPromise's then-lookup fail with a status error, which this returns as-is
// (v, still owned by the caller); a genuine rejected promise surfaces as
// errBridgeTimeout. On a resolved promise the promise ref is released here and
// the resolve value is returned (owned by the caller, release it after reading).
func (a *miscAtom) awaitReply(v NapiValue) (NapiValue, error) {
	r, err := a.napi.AwaitPromise(v)
	if err != nil {
		if errors.Is(err, ErrNoBridge) || errors.Is(err, errBridgeTimeout) || errors.Is(err, errPromiseRejected) {
			return 0, err
		}
		return v, nil
	}
	release(v)
	return r, nil
}

// jsonOf serializes a napi value through JSON.stringify. undefined/void answer
// nil, matching goq's acceptance of void success replies.
func (a *miscAtom) jsonOf(v NapiValue) (json.RawMessage, error) {
	g, err := a.napi.GetGlobal()
	if err != nil {
		return nil, err
	}
	defer release(g)
	jsonObj, err := a.napi.GetNamedProperty(g, "JSON")
	if err != nil {
		return nil, err
	}
	defer release(jsonObj)
	s, err := a.napi.CallMethod(jsonObj, "stringify", v)
	if err != nil {
		return nil, err
	}
	defer release(s)
	out, err := a.napi.ReadString(s)
	if err != nil {
		return nil, err
	}
	out = strings.TrimSpace(out)
	if out == "" || out == "undefined" {
		return nil, nil
	}
	return json.RawMessage(out), nil
}

func (a *miscAtom) readStrField(obj NapiValue, name string) string {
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

func (a *miscAtom) readIntField(obj NapiValue, name string) (int, bool) {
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

// toStr reproduces String(x || empty) for the reply fields: null/undefined/
// empty answer "", a string passes through, everything else renders verbatim.
func (a *miscAtom) toStr(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

// toInt64 reproduces Number(x) || 0 for the numeric reply fields, accepting the
// string form QQ sometimes returns for ids.
func (a *miscAtom) toInt64(v any) int64 {
	switch x := v.(type) {
	case nil:
		return 0
	case float64:
		return int64(x)
	case int:
		return int64(x)
	case int64:
		return x
	case json.Number:
		n, _ := x.Int64()
		return n
	case string:
		n, _ := strconv.ParseInt(strings.TrimSpace(x), 10, 64)
		return n
	}
	return 0
}

// resultErrMsg normalises a native {result, errMsg} reply the way the three
// set-call atoms did: a null/void reply answers all-zero.
func (a *miscAtom) resultErrMsg(v NapiValue) map[string]any {
	if v == 0 {
		return map[string]any{"result": 0, "errMsg": ""}
	}
	switch a.jsTag(v) {
	case "[object Null]", "[object Undefined]":
		return map[string]any{"result": 0, "errMsg": ""}
	}
	result := 0
	if n, ok := a.readIntField(v, "result"); ok {
		result = n
	}
	return map[string]any{"result": result, "errMsg": a.readStrField(v, "errMsg")}
}

// readEmojiMaps reads the emojiInfoList out of a fetchFavEmojiList reply by
// stringifying the whole reply and unmarshalling; the descriptor list is plain
// kernel data, so JSON.stringify is safe.
func (a *miscAtom) readEmojiMaps(r NapiValue) ([]map[string]any, error) {
	raw, err := a.jsonOf(r)
	if err != nil || len(raw) == 0 {
		return []map[string]any{}, nil
	}
	var payload struct {
		EmojiInfoList []map[string]any `json:"emojiInfoList"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return []map[string]any{}, nil
	}
	if payload.EmojiInfoList == nil {
		return []map[string]any{}, nil
	}
	return payload.EmojiInfoList, nil
}

// fetchEmojiRaw runs fetchFavEmojiList(empty, count, true, true) and returns
// the raw descriptor rows; fetchFavEmoji and moveCustomFace both use it.
func (a *miscAtom) fetchEmojiRaw(m NapiValue, count int) ([]map[string]any, error) {
	empty, err := a.napi.String("")
	if err != nil {
		return nil, err
	}
	nv, err := a.napi.Int32(int32(count))
	if err != nil {
		return nil, err
	}
	t1, err := a.jsBool(true)
	if err != nil {
		return nil, err
	}
	t2, err := a.jsBool(true)
	if err != nil {
		return nil, err
	}
	r, err := a.napi.CallMethod(m, "fetchFavEmojiList", empty, nv, t1, t2)
	if err != nil {
		return nil, err
	}
	v, err := a.awaitReply(r)
	if err != nil {
		release(r)
		return nil, err
	}
	out, err := a.readEmojiMaps(v)
	release(v)
	return out, err
}

// encodeURIComponent reproduces JS encodeURIComponent (escape all but the
// RFC3986 unreserved set plus !*'()), which the ptlogin2 jump path expects.
func (a *miscAtom) encodeURIComponent(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == '!' || c == '~' || c == '*' || c == '\'' || c == '(' || c == ')' {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&0xf])
	}
	return b.String()
}

// --- emoji atoms ------------------------------------------------------------

// fetchFavEmoji lists the saved stickers with the exact field mapping goq
// applied (Number(emoId) || 0, String(x || empty) for the rest). The slow
// fetchFavEmojiList walk runs in the background and the reply is cached by count,
// so a repeated command never blocks on QQ's getter walk.
func (a *miscAtom) fetchFavEmoji(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	count := argInt(args, 0)
	if count <= 0 {
		count = 100
	}
	key := fmt.Sprintf("favEmoji:%d", count)
	if v := asyncCache(&a.mcache, &a.fillInFlight, key, func() any { return a.favEmojiSync(count) }); v != nil {
		return v, nil
	}
	return []favEmojiOut{}, nil
}

// favEmojiSync runs the slow fetchFavEmojiList walk and returns the mapped list.
func (a *miscAtom) favEmojiSync(count int) any {
	diagLog(fmt.Sprintf("favEmojiSync start count=%d", count))
	m, err := a.msgs()
	if err != nil {
		diagLog(fmt.Sprintf("favEmojiSync msgs err=%v", err))
		return nil
	}
	if err := a.hasMethod(m, "fetchFavEmojiList"); err != nil {
		diagLog(fmt.Sprintf("favEmojiSync hasMethod err=%v", err))
		return nil
	}
	list, err := a.fetchEmojiRaw(m, count)
	if err != nil {
		diagLog(fmt.Sprintf("favEmojiSync fetchEmojiRaw err=%v", err))
		return nil
	}
	out := make([]favEmojiOut, 0, len(list))
	for _, e := range list {
		out = append(out, favEmojiOut{
			EmoID:   a.toInt64(e["emoId"]),
			ResID:   a.toStr(e["resId"]),
			MD5:     a.toStr(e["md5"]),
			URL:     a.toStr(e["url"]),
			Desc:    a.toStr(e["desc"]),
			EmoPath: a.toStr(e["emoPath"]),
		})
	}
	diagLog(fmt.Sprintf("favEmojiSync done n=%d", len(out)))
	return out
}

// addFavEmoji uploads one image into the saved stickers.
func (a *miscAtom) addFavEmoji(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	m, err := a.msgs()
	if err != nil {
		return nil, err
	}
	if err := a.hasMethod(m, "addFavEmoji"); err != nil {
		return nil, err
	}
	arg := argMap(args, 0)
	jv, err := a.goToJS(arg)
	if err != nil {
		return nil, err
	}
	r, err := a.napi.CallMethod(m, "addFavEmoji", jv)
	if err != nil {
		return nil, err
	}
	v, err := a.awaitReply(r)
	if err != nil {
		release(r)
		return nil, err
	}
	out := a.resultErrMsg(v)
	release(v)
	return out, nil
}

// deleteFavEmoji removes saved stickers by resId.
func (a *miscAtom) deleteFavEmoji(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	m, err := a.msgs()
	if err != nil {
		return nil, err
	}
	if err := a.hasMethod(m, "deleteFavEmoji"); err != nil {
		return nil, err
	}
	ids := argStrings(args, 0)
	if ids == nil {
		ids = []string{}
	}
	jv, err := a.goToJS(ids)
	if err != nil {
		return nil, err
	}
	r, err := a.napi.CallMethod(m, "deleteFavEmoji", jv)
	if err != nil {
		return nil, err
	}
	v, err := a.awaitReply(r)
	if err != nil {
		release(r)
		return nil, err
	}
	out := a.resultErrMsg(v)
	release(v)
	return out, nil
}

// modifyFavEmojiDesc rewrites one sticker's remark.
func (a *miscAtom) modifyFavEmojiDesc(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	m, err := a.msgs()
	if err != nil {
		return nil, err
	}
	if err := a.hasMethod(m, "modifyFavEmojiDesc"); err != nil {
		return nil, err
	}
	items := argArray(args, 0)
	if items == nil {
		items = []any{}
	}
	jv, err := a.goToJS(items)
	if err != nil {
		return nil, err
	}
	r, err := a.napi.CallMethod(m, "modifyFavEmojiDesc", jv)
	if err != nil {
		return nil, err
	}
	v, err := a.awaitReply(r)
	if err != nil {
		release(r)
		return nil, err
	}
	out := a.resultErrMsg(v)
	release(v)
	return out, nil
}

// moveCustomFace reorders the saved-sticker list over OIDB: 0x902f (order
// instruction) then 0x902e opType=2 (upload the new full order). The target is
// matched by emojiId or md5 (case-insensitive) and moved to the front.
func (a *miscAtom) moveCustomFace(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	emojiID := argString(args, 0)
	m, err := a.msgs()
	if err != nil {
		return nil, err
	}
	if err := a.hasMethod(m, "sendSsoCmdReqByContend"); err != nil {
		return nil, err
	}
	if err := a.hasMethod(m, "fetchFavEmojiList"); err != nil {
		return nil, err
	}
	const ver = "9.9.26"
	list, err := a.fetchEmojiRaw(m, 500)
	if err != nil {
		return nil, err
	}
	entries := make([]moveEntry, 0, len(list))
	var target *moveEntry
	for _, it := range list {
		eid := a.toStr(it["emojiId"])
		if eid == "" {
			eid = a.toStr(it["resId"])
		}
		md5 := a.toStr(it["md5"])
		entries = append(entries, moveEntry{EmojiID: eid, MD5: md5})
		if target == nil && (eid == emojiID || strings.ToUpper(md5) == strings.ToUpper(emojiID)) {
			t := moveEntry{EmojiID: eid, MD5: md5}
			target = &t
		}
	}
	if target == nil {
		return nil, fmt.Errorf("custom face not found: %s", emojiID)
	}
	ordered := []moveEntry{*target}
	for _, e := range entries {
		if e.EmojiID != target.EmojiID {
			ordered = append(ordered, e)
		}
	}

	// 0x902f: env = pbBytes(1, pbUint(1,1024)+pbStr(2,ver)+pbStr(3,ver)), then
	// order body appends pbStr(2, emojiId)+pbUint(3,1).
	envInner := append(pbUint(1, 1024), pbStr(2, ver)...)
	envInner = append(envInner, pbStr(3, ver)...)
	orderBody := pbBytes(1, envInner)
	orderBody = append(orderBody, pbStr(2, target.EmojiID)...)
	orderBody = append(orderBody, pbUint(3, 1)...)
	buf1, err := a.bufferFrom(orderBody)
	if err != nil {
		return nil, err
	}
	cmd1, err := a.napi.String("OidbSvcTrpcTcp.0x902f_1")
	if err != nil {
		return nil, err
	}
	r1, err := a.napi.CallMethod(m, "sendSsoCmdReqByContend", cmd1, buf1)
	if err != nil {
		return nil, err
	}
	v1, err := a.awaitReply(r1)
	if err != nil {
		release(r1)
		return nil, err
	}
	release(v1)

	// 0x902e: moveBody = pbUint(1,1)+pbStr(2,ver)+pbUint(3,2), then one
	// pbBytes(4, pbStr(1,emojiId)+pbStr(2,md5)) per ordered entry.
	moveBody := append(pbUint(1, 1), pbStr(2, ver)...)
	moveBody = append(moveBody, pbUint(3, 2)...)
	for _, e := range ordered {
		ee := append(pbStr(1, e.EmojiID), pbStr(2, e.MD5)...)
		moveBody = append(moveBody, pbBytes(4, ee)...)
	}
	buf2, err := a.bufferFrom(moveBody)
	if err != nil {
		return nil, err
	}
	cmd2, err := a.napi.String("OidbSvcTrpcTcp.0x902e_1")
	if err != nil {
		return nil, err
	}
	r2, err := a.napi.CallMethod(m, "sendSsoCmdReqByContend", cmd2, buf2)
	if err != nil {
		return nil, err
	}
	v2, err := a.awaitReply(r2)
	if err != nil {
		release(r2)
		return nil, err
	}
	defer release(v2)
	if res2, ok := a.readIntField(v2, "result"); ok && res2 != 0 {
		msg := a.readStrField(v2, "errMsg")
		if msg == "" {
			msg = fmt.Sprintf("result=%d", res2)
		}
		return nil, fmt.Errorf("%s", msg)
	}
	return map[string]any{"result": 0, "errMsg": ""}, nil
}

// --- online device atom -----------------------------------------------------

// getOnLineDev answers through a temporary kernel listener, not its return
// value; a 15s deadline mirrors goq's setTimeout.
func (a *miscAtom) getOnLineDev(params json.RawMessage) (any, error) {
	const key = "onLineDev"
	if v := asyncCache(&a.mcache, &a.fillInFlight, key, func() any { return a.onLineDevSync() }); v != nil {
		return v, nil
	}
	return map[string]any{"clients": []any{}, "err": "pending"}, nil
}

func (a *miscAtom) onLineDevSync() any {
	m, err := a.msgs()
	if err != nil {
		return nil
	}
	if err := a.hasMethod(m, "getOnLineDev"); err != nil {
		return nil
	}
	br := currentBridge()
	if br == nil || br.submit == nil || br.readEvent == nil || br.hub == nil {
		return nil
	}
	cbID, ch := br.hub.register()
	defer br.hub.unregister(cbID)

	cb, err := a.napi.CreateFunction("onLineDev", int32(cbID))
	if err != nil {
		return nil
	}
	defer release(cb)
	listener, err := a.napi.Object()
	if err != nil {
		return nil
	}
	defer release(listener)
	if err := a.napi.SetNamedProperty(listener, "onLineDev", cb); err != nil {
		return nil
	}
	lidV, err := a.napi.CallMethod(m, "addKernelMsgListener", listener)
	if err != nil {
		return nil
	}
	defer release(lidV)
	lid, _ := a.napi.ReadInt32(lidV)
	defer func() {
		lidArg, e := a.napi.Int32(lid)
		if e != nil {
			return
		}
		defer release(lidArg)
		_, _ = a.napi.CallMethod(m, "removeKernelMsgListener", lidArg)
	}()

	if rr, err := a.napi.CallMethod(m, "getOnLineDev"); err != nil {
		return nil
	} else {
		release(rr)
	}

	select {
	case ev := <-ch:
		r, _ := a.onLineDevReply(ev)
		return r
	case <-time.After(15 * time.Second):
		return nil
	}
}

// onLineDevReply decodes the listener payload and folds the device list into the
// deduped {app_id, device_name, device_kind} shape goq normalize() built.
func (a *miscAtom) onLineDevReply(ev *CallbackEvent) (any, error) {
	if ev == nil || len(ev.Args) == 0 {
		return map[string]any{"clients": []any{}, "err": "no data"}, nil
	}
	data, err := a.napi.argToValue(ev.Args[0])
	if err != nil {
		return map[string]any{"clients": []any{}, "err": err.Error()}, nil
	}
	defer release(data)
	raw, err := a.jsonOf(data)
	if err != nil || len(raw) == 0 {
		return map[string]any{"clients": []any{}, "err": "no data"}, nil
	}
	var list []map[string]any
	if err := json.Unmarshal(raw, &list); err != nil {
		return map[string]any{"clients": []any{}, "err": err.Error()}, nil
	}
	kindName := map[string]string{"computer": "电脑", "phone": "手机", "pad": "平板", "unknown": "未知设备"}
	seen := map[string]bool{}
	clients := make([]map[string]any, 0, len(list))
	for _, d := range list {
		kind := a.onLineDevKind(a.toInt64(d["clientType"]))
		if seen[kind] {
			continue
		}
		seen[kind] = true
		name := a.toStr(d["deviceName"])
		if name == "" {
			name = a.toStr(d["appName"])
		}
		if name == "" {
			name = kindName[kind]
		}
		clients = append(clients, map[string]any{
			"app_id":      a.toInt64(d["appId"]),
			"device_name": name,
			"device_kind": kind,
		})
	}
	return map[string]any{"clients": clients}, nil
}

// onLineDevKind maps a client-type byte to goq's kindOf bucket.
func (a *miscAtom) onLineDevKind(ct int64) string {
	switch int(ct) & 0xff {
	case 1, 5, 15:
		return "computer"
	case 2, 3, 4, 6, 7, 12:
		return "phone"
	case 8, 9, 10, 11, 13:
		return "pad"
	}
	return "unknown"
}

// --- QZone atoms ------------------------------------------------------------

// qzoneClientKey answers the login client key through a cached background fill:
// the key is computed once in the background and served from cache, so repeated
// commands never re-walk the service/method chain.
func (a *miscAtom) qzoneClientKey(params json.RawMessage) (any, error) {
	const key = "clientKey"
	if v, ok := a.mcache.Load(key); ok {
		return v, nil
	}
	out, err := a.qzoneClientKeySync()
	if err == nil {
		a.mcache.Store(key, out)
	}
	return out, err
}

// qzoneClientKeySync walks goq's candidate service/method chain until one
// yields a client key; the forceFetchClientKey route is checked for result==0.
// Internal callers that need a fresh key call this directly (no cache).
func (a *miscAtom) qzoneClientKeySync() (any, error) {
	s, err := a.sess()
	if err != nil {
		return nil, fmt.Errorf("session not ready")
	}
	getters := []string{
		"getKernelLoginService", "getLoginService", "getCoreService", "getUserService",
		"getUixService", "getUixServiceV2", "getKernelTicketService", "getTicketService",
		"getKernelUserService", "getWiFiPhotoClientService",
	}
	for _, getter := range getters {
		fn, err := a.napi.GetNamedProperty(s, getter)
		if err != nil || !a.isFunction(fn) {
			release(fn)
			continue
		}
		svc, err := a.napi.CallFunction(s, fn, nil)
		release(fn)
		if err != nil || svc == 0 {
			continue
		}
		for _, name := range []string{"forceFetchClientKey", "fetchClientKey", "getClientKey", "getClientkey", "clientKey"} {
			mfn, err := a.napi.GetNamedProperty(svc, name)
			if err != nil || !a.isFunction(mfn) {
				release(mfn)
				continue
			}
			if name == "forceFetchClientKey" {
				empty, err := a.napi.String("")
				if err != nil {
					release(mfn)
					continue
				}
				r, err := a.napi.CallFunction(svc, mfn, []NapiValue{empty})
				release(empty)
				release(mfn)
				if err != nil {
					continue
				}
				v, err := a.awaitReply(r)
				if err != nil {
					continue
				}
				if n, ok := a.readIntField(v, "result"); ok && n != 0 {
					return nil, fmt.Errorf("ticket service result=%d %s", n, a.readStrField(v, "errMsg"))
				}
				return a.readStrField(v, "clientKey"), nil
			}
			v, err := a.napi.CallFunction(svc, mfn, nil)
			release(mfn)
			if err != nil {
				continue
			}
			if a.isPromise(v) {
				rv, err := a.awaitReply(v)
				// awaitReply returns v itself on a non-fatal status error (bare
				// value), so only release the promise when it is not the same
				// word as the awaited result.
				if rv != v {
					release(v)
				}
				if err != nil {
					continue
				}
				if ck := a.extractClientKey(rv); ck != "" {
					return ck, nil
				}
			} else if ck := a.extractClientKey(v); ck != "" {
				release(v)
				return ck, nil
			} else {
				release(v)
			}
		}
		for _, p := range []string{"clientKey", "clientkey", "key"} {
			if ck := a.readStrField(svc, p); ck != "" {
				return ck, nil
			}
		}
		release(svc)
	}
	return nil, fmt.Errorf("client key unavailable")
}

// extractClientKey mirrors goq's extract: a string returns as-is, an
// object answers its clientKey/clientkey/key/data field.
func (a *miscAtom) extractClientKey(x NapiValue) string {
	if x == 0 {
		return ""
	}
	if a.jsTag(x) == "[object String]" {
		s, err := a.napi.ReadString(x)
		if err != nil {
			return ""
		}
		return s
	}
	for _, k := range []string{"clientKey", "clientkey", "key", "data"} {
		if s := a.readStrField(x, k); s != "" {
			return s
		}
	}
	return ""
}

// setQQAvatar changes the current account avatar via the profile service.
func (a *miscAtom) setQQAvatar(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	path := argString(args, 0)
	p, err := a.profileService()
	if err != nil {
		return nil, fmt.Errorf("profile service unavailable")
	}
	if err := a.hasMethod(p, "setHeader"); err != nil {
		return nil, fmt.Errorf("profile setHeader unavailable")
	}
	pv, err := a.napi.String(path)
	if err != nil {
		return nil, err
	}
	r, err := a.napi.CallMethod(p, "setHeader", pv)
	if err != nil {
		return nil, err
	}
	v, err := a.awaitReply(r)
	if err != nil {
		release(r)
		return nil, err
	}
	defer release(v)
	if n, ok := a.readIntField(v, "result"); ok && n != 0 {
		msg := a.readStrField(v, "errMsg")
		if msg == "" {
			msg = fmt.Sprintf("result=%d", n)
		}
		return nil, fmt.Errorf("%s", msg)
	}
	var response any
	if v != 0 {
		if raw, e := a.jsonOf(v); e == nil && len(raw) > 0 {
			response = raw
		}
	}
	return map[string]any{"result": 0, "response": response}, nil
}

// qzoneCookies reads the filtered Electron cookie store. The require('electron')
// route is the injected __bf_rq function; partitions are probed the same names
// goq tried, and every session's cookies.get is run for each QZone url.
func (a *miscAtom) qzoneCookies(params json.RawMessage) (any, error) {
	const key = "qzoneCookies"
	// cookies.get is an Electron IPC that blocks ~5s per store, so the walk
	// (~35s) must not sit on the request path: serve the cached result and fill
	// in the background (boot prewarm triggers the first fill).
	if v := asyncCache(&a.mcache, &a.fillInFlight, key, func() any {
		out, err := a.qzoneCookiesSync()
		if err != nil {
			return nil
		}
		return out
	}); v != nil {
		return v, nil
	}
	return map[string]any{}, nil
}

func (a *miscAtom) qzoneCookiesSync() (any, error) {
	g, err := a.napi.GetGlobal()
	if err != nil {
		return nil, fmt.Errorf("electron cookie store unavailable")
	}
	defer release(g)
	rq, err := a.napi.GetNamedProperty(g, "__bf_rq")
	if err != nil {
		return nil, fmt.Errorf("electron cookie store unavailable")
	}
	defer release(rq)
	mod, err := a.napi.String("electron")
	if err != nil {
		return nil, err
	}
	defer release(mod)
	electronMod, err := a.napi.CallFunction(g, rq, []NapiValue{mod})
	if err != nil {
		return nil, fmt.Errorf("electron cookie store unavailable")
	}
	defer release(electronMod)
	base, err := a.napi.GetNamedProperty(electronMod, "session")
	if err != nil {
		diagLog("qzoneCookies: electron.session missing")
		return nil, fmt.Errorf("electron cookie store unavailable")
	}
	defer release(base)
	diagLog("qzoneCookies: electron.session present")
	defaultSession, err := a.napi.GetNamedProperty(base, "defaultSession")
	if err != nil {
		return nil, fmt.Errorf("electron cookie store unavailable")
	}
	defer release(defaultSession)
	stores := []NapiValue{defaultSession}
	if fp, err := a.napi.GetNamedProperty(base, "fromPartition"); err == nil && a.isFunction(fp) {
		defer release(fp)
		for _, name := range []string{"persist:qq", "persist:QQ", "persist:default", "persist:main", "persist:login", "persist:render"} {
			nv, err := a.napi.String(name)
			if err != nil {
				continue
			}
			store, err := a.napi.CallFunction(base, fp, []NapiValue{nv})
			release(nv)
			if err != nil {
				continue
			}
			stores = append(stores, store)
		}
	}
	urls := []string{
		"https://qzone.qq.com", "https://user.qzone.qq.com",
		"https://h5.qzone.qq.com", "https://ssl.ptlogin2.qq.com",
	}
	var jobs []NapiValue
	diagLog(fmt.Sprintf("qzoneCookies: %d stores to probe", len(stores)))
	for _, ses := range stores {
		for _, url := range urls {
			t0 := time.Now()
			p, err := a.cookieGetPromise(ses, url)
			diagLog(fmt.Sprintf("qzoneCookies: cookieGetPromise url=%s cost=%dms err=%v", url, time.Since(t0).Milliseconds(), err))
			if err != nil {
				continue
			}
			jobs = append(jobs, p)
		}
	}
	if len(jobs) == 0 {
		diagLog("qzoneCookies: no jobs")
		return map[string]any{}, nil
	}
	diagLog(fmt.Sprintf("qzoneCookies: %d cookie jobs", len(jobs)))
	arr, err := a.napi.Array(len(jobs))
	if err != nil {
		return nil, err
	}
	defer release(arr)
	for i, p := range jobs {
		if err := a.napi.SetElement(arr, uint32(i), p); err != nil {
			return nil, err
		}
	}
	promiseCtor, err := a.napi.GetNamedProperty(g, "Promise")
	if err != nil {
		return nil, err
	}
	defer release(promiseCtor)
	allFn, err := a.napi.GetNamedProperty(promiseCtor, "all")
	if err != nil {
		return nil, err
	}
	defer release(allFn)
	allPromise, err := a.napi.CallFunction(promiseCtor, allFn, []NapiValue{arr})
	if err != nil {
		return nil, err
	}
	lists, err := a.awaitReply(allPromise)
	if err != nil {
		diagLog(fmt.Sprintf("qzoneCookies: Promise.all err=%v", err))
		release(allPromise)
		return nil, err
	}
	diagLog("qzoneCookies: Promise.all resolved")
	raw, err := a.jsonOf(lists)
	release(lists)
	if err != nil || len(raw) == 0 {
		return map[string]any{}, nil
	}
	return a.filterCookies(raw), nil
}

// cookieGetPromise runs one session.cookies.get({url}) and returns the promise.
func (a *miscAtom) cookieGetPromise(ses NapiValue, url string) (NapiValue, error) {
	cookies, err := a.napi.GetNamedProperty(ses, "cookies")
	if err != nil {
		return 0, err
	}
	defer release(cookies)
	getFn, err := a.napi.GetNamedProperty(cookies, "get")
	if err != nil || !a.isFunction(getFn) {
		return 0, fmt.Errorf("cookies.get unavailable")
	}
	defer release(getFn)
	urlObj, err := a.napi.Object()
	if err != nil {
		return 0, err
	}
	defer release(urlObj)
	uv, err := a.napi.String(url)
	if err != nil {
		return 0, err
	}
	defer release(uv)
	if err := a.napi.SetNamedProperty(urlObj, "url", uv); err != nil {
		return 0, err
	}
	return a.napi.CallFunction(cookies, getFn, []NapiValue{urlObj})
}

// filterCookies keeps only the credential allowlist and merges them into one map.
func (a *miscAtom) filterCookies(raw json.RawMessage) map[string]any {
	var lists [][]map[string]any
	if err := json.Unmarshal(raw, &lists); err != nil {
		return map[string]any{}
	}
	allowed := map[string]bool{
		"p_uin": true, "uin": true, "skey": true,
		"p_skey": true, "pt4_token": true, "pt_local_token": true,
	}
	out := map[string]any{}
	for _, list := range lists {
		for _, c := range list {
			name, _ := c["name"].(string)
			if !allowed[name] {
				continue
			}
			if val := a.toStr(c["value"]); val != "" {
				out[name] = val
			}
		}
	}
	return out
}

// qzoneSKey runs the ptlogin2 jump over Go's net/http (the only non-napi atom:
// goq is a c-archive in QQ and cannot reach goq's https closure) and pulls
// the skey out of the Set-Cookie header. The jump is slow, so it runs in the
// background and the skey is cached by (clientKey, uin).
func (a *miscAtom) qzoneSKey(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	clientKey := argString(args, 0)
	uin := argString(args, 1)
	if uin == "" {
		uin = a.selfUinGlobal()
	}
	if uin == "" || clientKey == "" {
		return nil, fmt.Errorf("qzone jump requires uin and client key")
	}
	key := "skey:" + clientKey + ":" + uin
	if v, ok := a.mcache.Load(key); ok {
		return v, nil
	}
	out, err := a.qzoneSKeySync(clientKey, uin)
	if err == nil {
		a.mcache.Store(key, out)
	}
	return out, err
}

// qzoneSKeySync performs the ptlogin2 jump and returns the skey (no cache).
func (a *miscAtom) qzoneSKeySync(clientKey, uin string) (any, error) {
	path := "/jump?ptlang=1033&clientuin=" + a.encodeURIComponent(uin) +
		"&clientkey=" + a.encodeURIComponent(clientKey) +
		"&u1=" + a.encodeURIComponent("https://qzone.qq.com/"+uin+"/infocenter") +
		"&keyindex=19"
	req, err := http.NewRequest("GET", "https://ssl.ptlogin2.qq.com"+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0")
	req.Header.Set("Referer", "https://qzone.qq.com/"+uin+"/infocenter")
	t0 := time.Now()
	client := &http.Client{Timeout: 8 * time.Second}
	resp, err := client.Do(req)
	diagLog(fmt.Sprintf("qzoneSKeySync http cost=%dms err=%v", time.Since(t0).Milliseconds(), err))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	for _, c := range resp.Header.Values("Set-Cookie") {
		if strings.HasPrefix(c, "skey=") {
			v := c[len("skey="):]
			if idx := strings.IndexByte(v, ';'); idx >= 0 {
				v = v[:idx]
			}
			return v, nil
		}
	}
	return nil, fmt.Errorf("qzone jump response has no skey status=%d", resp.StatusCode)
}

// qzonePSkey reads the domain-scoped pskey from the tip-off service. goq
// hardcoded qzone.qq.com; the optional domain argument honours the Go caller's
// QzonePSKey(domain), defaulting to qzone.qq.com when absent. The getter walk is
// slow, so it runs in the background and the pskey is cached by domain.
func (a *miscAtom) qzonePSkey(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	domain := argString(args, 0)
	if domain == "" {
		domain = "qzone.qq.com"
	}
	key := "pskey:" + domain
	if v, ok := a.mcache.Load(key); ok {
		return v, nil
	}
	out, err := a.qzonePSkeySync(domain)
	if err == nil {
		a.mcache.Store(key, out)
	}
	return out, err
}

// qzonePSkeySync reads the domain-scoped pskey from the tip-off service (no cache).
func (a *miscAtom) qzonePSkeySync(domain string) (any, error) {
	s, err := a.sess()
	if err != nil {
		return nil, fmt.Errorf("tip-off service unavailable")
	}
	if err := a.hasMethod(s, "getTipOffService"); err != nil {
		return nil, fmt.Errorf("tip-off service unavailable")
	}
	svc, err := a.napi.CallMethod(s, "getTipOffService")
	if err != nil {
		return nil, fmt.Errorf("tip-off service unavailable")
	}
	defer release(svc)
	if err := a.hasMethod(svc, "getPskey"); err != nil {
		return nil, fmt.Errorf("pskey unavailable")
	}
	arr, err := a.napi.Array(1)
	if err != nil {
		return nil, err
	}
	defer release(arr)
	dom, err := a.napi.String(domain)
	if err != nil {
		return nil, err
	}
	defer release(dom)
	if err := a.napi.SetElement(arr, 0, dom); err != nil {
		return nil, err
	}
	tv, err := a.jsBool(true)
	if err != nil {
		return nil, err
	}
	defer release(tv)
	r, err := a.napi.CallMethod(svc, "getPskey", arr, tv)
	if err != nil {
		return nil, err
	}
	v, err := a.awaitReply(r)
	if err != nil {
		release(r)
		return nil, err
	}
	out := a.pickPskey(v, domain)
	release(v)
	return out, nil
}

// pickPskey follows goq's v.domainPskeyMap || v.pskeyMap || v selection,
// then reads the domain either through a Map.get or a plain property.
func (a *miscAtom) pickPskey(v NapiValue, domain string) string {
	if v == 0 {
		return ""
	}
	for _, name := range []string{"domainPskeyMap", "pskeyMap"} {
		m, err := a.napi.GetNamedProperty(v, name)
		if err != nil {
			continue
		}
		switch a.jsTag(m) {
		case "[object Null]", "[object Undefined]":
			release(m)
			continue
		}
		s := a.mapGetString(m, domain)
		release(m)
		return s
	}
	return a.mapGetString(v, domain)
}

// mapGetString reads one domain from a Map (via get) or a plain object (via
// property), matching goq's typeof m.get === 'function' branch.
func (a *miscAtom) mapGetString(m NapiValue, key string) string {
	if m == 0 {
		return ""
	}
	if getFn, err := a.napi.GetNamedProperty(m, "get"); err == nil && a.isFunction(getFn) {
		defer release(getFn)
		kv, err := a.napi.String(key)
		if err != nil {
			return ""
		}
		defer release(kv)
		r, err := a.napi.CallFunction(m, getFn, []NapiValue{kv})
		if err != nil {
			return ""
		}
		defer release(r)
		if s, err := a.napi.ReadString(r); err == nil {
			return s
		}
		return ""
	}
	return a.readStrField(m, key)
}
