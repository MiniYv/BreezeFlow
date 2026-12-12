package main

// atoms_friend.go — the uid + friend atom family, migrated from bridge.js.
//
// The five uid resolvers answer one string (uid or uin) with the same
// map-shaped service replies bridge.js read. The buddy-service calls answer the
// raw native reply via callAndSer. The two list calls reshape getBuddyListV2
// into flat uid + category arrays, and coreInfo unwraps a JS Map into
// {key, value} pairs because JSON.stringify renders a Map as {}.

import (
	"encoding/json"
	"fmt"
	"strconv"
)

// friendAtom carries the deps the uid + friend atoms share. ser reuses the
// msgAtom helpers (goToJS / jsBool / serValue / hasMethod / callAndSer) so this
// family does not reimplement serialization.
type friendAtom struct {
	napi *Engine
	ser  *msgAtom
}

// registerFriend wires the uid + friend family into the action table. boot.go
// calls it once (or the summary wiring does); this file never edits boot.go.
func registerFriend(actions map[string]Action, eng *Engine, ctx *BootCtx) {
	a := &friendAtom{napi: eng, ser: &msgAtom{napi: eng}}
	actions["uidFromConverter"] = a.uidFromConverter
	actions["uidFromFriends"] = a.uidFromFriends
	actions["uidFromGroups"] = a.uidFromGroups
	actions["uidFromDetail"] = a.uidFromDetail
	actions["uinFromUid"] = a.uinFromUid
	actions["buddyList"] = a.buddyList
	actions["coreInfo"] = a.coreInfo
	actions["strangerProfile"] = a.strangerProfile
	actions["buddyNick"] = a.buddyNick
	actions["buddyRemark"] = a.buddyRemark
	actions["friendApply"] = a.friendApply
	actions["friendDelete"] = a.friendDelete
	actions["friendRemark"] = a.friendRemark
	actions["friendsWithCategory"] = a.friendsWithCategory
	actions["buddyLike"] = a.buddyLike
}

// --- service objects --------------------------------------------------------

func (a *friendAtom) sess() (NapiValue, error) {
	return a.napi.LiveSession()
}

// service looks a session service up on every call, like bridge.js did, because
// QQ rebuilds them on relogin and a cached object answers on a dead session.
func (a *friendAtom) service(getter string) (NapiValue, error) {
	s, err := a.sess()
	if err != nil {
		return 0, fmt.Errorf("session not ready")
	}
	diagLog(fmt.Sprintf("friend.service %s sess=%d", getter, uintptr(s)))
	fn, ferr := a.napi.GetNamedProperty(s, getter)
	diagLog(fmt.Sprintf("friend.service %s fn=%d ferr=%v isFn=%v", getter, uintptr(fn), ferr, a.ser.isFunction(fn)))
	if a.ser.hasMethod(s, getter) != nil {
		return 0, fmt.Errorf("%s missing", getter)
	}
	svc, err := a.napi.CallMethod(s, getter)
	if err != nil || svc == 0 {
		return 0, fmt.Errorf("%s failed", getter)
	}
	return svc, nil
}

func (a *friendAtom) buddyService() (NapiValue, error)   { return a.service("getBuddyService") }
func (a *friendAtom) profileService() (NapiValue, error) { return a.service("getProfileService") }
func (a *friendAtom) groupService() (NapiValue, error)   { return a.service("getGroupService") }
func (a *friendAtom) profileLikeService() (NapiValue, error) {
	return a.service("getProfileLikeService")
}
func (a *friendAtom) uixConvertService() (NapiValue, error) { return a.service("getUixConvertService") }

// --- map + array reads ------------------------------------------------------

// mapGet reads one entry from a JS Map the way bridge.js's mapGet did: empty
// string when the map or the key is missing, String(value) otherwise.
func (a *friendAtom) mapGet(m NapiValue, key string) string {
	if m == 0 || a.ser.hasMethod(m, "get") != nil {
		return ""
	}
	kv, err := a.napi.String(key)
	if err != nil {
		return ""
	}
	v, err := a.napi.CallMethod(m, "get", kv)
	if err != nil || v == 0 {
		return ""
	}
	switch a.ser.jsTag(v) {
	case "[object Null]", "[object Undefined]":
		return ""
	}
	s, err := a.napi.ReadString(v)
	if err != nil {
		return ""
	}
	return s
}

// mapToArray flattens a JS Map into [{key, value}] pairs. It drives Array.from
// (which yields [key, value] entries) instead of bridge.js's forEach callback,
// so no JS callback object has to cross the bridge.
func (a *friendAtom) mapToArray(m NapiValue) ([]any, error) {
	if m == 0 || a.ser.hasMethod(m, "forEach") != nil {
		return nil, nil
	}
	g, err := a.napi.GetGlobal()
	if err != nil {
		return nil, err
	}
	arrCtor, err := a.napi.GetNamedProperty(g, "Array")
	if err != nil {
		return nil, err
	}
	fromFn, err := a.napi.GetNamedProperty(arrCtor, "from")
	if err != nil {
		return nil, err
	}
	r, err := a.napi.CallFunction(arrCtor, fromFn, []NapiValue{m})
	if err != nil {
		return nil, err
	}
	raw, err := a.ser.serValue(r, 0, map[uintptr]bool{})
	if err != nil {
		return nil, err
	}
	pairs, _ := raw.([]any)
	out := make([]any, 0, len(pairs))
	for _, p := range pairs {
		pair, _ := p.([]any)
		if len(pair) < 2 {
			continue
		}
		out = append(out, map[string]any{"key": scalarStr(pair[0]), "value": pair[1]})
	}
	return out, nil
}

func scalarStr(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case int:
		return strconv.Itoa(x)
	case int32:
		return strconv.FormatInt(int64(x), 10)
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	default:
		return fmt.Sprint(v)
	}
}

// readAny serializes one field with serValue, preserving its natural JSON type
// (used for categoryId, which is an int on some builds and a string on others).
func (a *friendAtom) readAny(obj NapiValue, name string) any {
	pv, err := a.napi.GetNamedProperty(obj, name)
	if err != nil {
		return nil
	}
	v, err := a.ser.serValue(pv, 0, map[uintptr]bool{})
	if err != nil {
		return nil
	}
	return v
}

// readStrArray reads a field holding an array of strings.
func (a *friendAtom) readStrArray(obj NapiValue, name string) []string {
	pv, err := a.napi.GetNamedProperty(obj, name)
	if err != nil {
		return nil
	}
	return a.strArray(pv)
}

func (a *friendAtom) strArray(arr NapiValue) []string {
	if arr == 0 {
		return nil
	}
	lv, err := a.napi.GetNamedProperty(arr, "length")
	if err != nil {
		return nil
	}
	n, err := a.napi.ReadInt32(lv)
	if err != nil || n < 0 {
		return nil
	}
	out := make([]string, 0, n)
	for i := int32(0); i < n; i++ {
		ev, err := a.napi.GetNamedProperty(arr, strconv.Itoa(int(i)))
		if err != nil {
			continue
		}
		s, err := a.napi.ReadString(ev)
		if err != nil {
			continue
		}
		out = append(out, s)
	}
	return out
}

// objField returns one object property, or 0 when it is absent, so nested
// reads (detail.simpleInfo.coreInfo) degrade to empty instead of erroring.
func (a *friendAtom) objField(v NapiValue, name string) NapiValue {
	if v == 0 {
		return 0
	}
	pv, err := a.napi.GetNamedProperty(v, name)
	if err != nil {
		return 0
	}
	return pv
}

func firstStr(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func intOr0(n int, ok bool) int {
	if !ok {
		return 0
	}
	return n
}

func firstNonZero(vals ...int) int {
	for _, v := range vals {
		if v != 0 {
			return v
		}
	}
	return 0
}

// --- arg helpers ------------------------------------------------------------

func argBool(args []any, i int) bool {
	if i < 0 || i >= len(args) {
		return false
	}
	switch v := args[i].(type) {
	case bool:
		return v
	case float64:
		return v != 0
	case int:
		return v != 0
	case string:
		return v == "true" || v == "1"
	}
	return false
}

// --- uid resolvers ----------------------------------------------------------

// resolveUid runs the shared shape of uidFromConverter/Friends/Groups: call a
// service method with a one-string array, await it, then mapGet the result
// (optionally after stepping into one property holding the Map).
func (a *friendAtom) resolveUid(svc NapiValue, method, key, prop string, extra string) (string, error) {
	arr, err := a.ser.goToJS([]string{key})
	if err != nil {
		return "", err
	}
	var r NapiValue
	if extra != "" {
		ev, err := a.napi.String(extra)
		if err != nil {
			return "", err
		}
		r, err = a.napi.CallMethod(svc, method, ev, arr)
	} else {
		r, err = a.napi.CallMethod(svc, method, arr)
	}
	if err != nil {
		return "", err
	}
	if a.ser.isPromise(r) {
		r, err = a.napi.AwaitPromise(r)
		if err != nil {
			return "", err
		}
	}
	m := r
	if prop != "" {
		m, err = a.napi.GetNamedProperty(r, prop)
		if err != nil {
			return "", nil
		}
	}
	return a.mapGet(m, key), nil
}

func (a *friendAtom) uidFromConverter(params json.RawMessage) (any, error) {
	args, _ := parseArgs(params)
	c, err := a.uixConvertService()
	if err != nil {
		return nil, err
	}
	return a.resolveUid(c, "getUid", argString(args, 0), "uidInfo", "")
}

func (a *friendAtom) uidFromFriends(params json.RawMessage) (any, error) {
	args, _ := parseArgs(params)
	p, err := a.profileService()
	if err != nil {
		return nil, err
	}
	return a.resolveUid(p, "getUidByUin", argString(args, 0), "", "FriendsServiceImpl")
}

func (a *friendAtom) uidFromGroups(params json.RawMessage) (any, error) {
	args, _ := parseArgs(params)
	g, err := a.groupService()
	if err != nil {
		return nil, err
	}
	return a.resolveUid(g, "getUidByUins", argString(args, 0), "uids", "")
}

// uidFromDetail reads d.detail.uid directly (a plain string, not a Map).
func (a *friendAtom) uidFromDetail(params json.RawMessage) (any, error) {
	args, _ := parseArgs(params)
	p, err := a.profileService()
	if err != nil {
		return nil, err
	}
	uv, err := a.napi.String(argString(args, 0))
	if err != nil {
		return nil, err
	}
	r, err := a.napi.CallMethod(p, "getUserDetailInfoByUin", uv)
	if err != nil {
		return nil, err
	}
	if a.ser.isPromise(r) {
		r, err = a.napi.AwaitPromise(r)
		if err != nil {
			return nil, err
		}
	}
	return a.ser.readStringField(a.objField(r, "detail"), "uid"), nil
}

func (a *friendAtom) uinFromUid(params json.RawMessage) (any, error) {
	args, _ := parseArgs(params)
	c, err := a.uixConvertService()
	if err != nil {
		return nil, err
	}
	uid := argString(args, 0)
	arr, err := a.ser.goToJS([]string{uid})
	if err != nil {
		return nil, err
	}
	r, err := a.napi.CallMethod(c, "getUin", arr)
	if err != nil {
		return nil, err
	}
	if a.ser.isPromise(r) {
		r, err = a.napi.AwaitPromise(r)
		if err != nil {
			return nil, err
		}
	}
	m, err := a.napi.GetNamedProperty(r, "uinInfo")
	if err != nil {
		m, err = a.napi.GetNamedProperty(r, "uidInfo")
		if err != nil {
			return "", nil
		}
	}
	return a.mapGet(m, uid), nil
}

// --- buddy list -------------------------------------------------------------

// reshapeBuddyList turns a getBuddyListV2 reply into bridge.js's shape. flat
// selects the buddyList shape (a flat uid list, categories carry a count) vs
// the friendsWithCategory shape (categories carry the uid array).
func (a *friendAtom) reshapeBuddyList(v NapiValue, flat bool) map[string]any {
	out := map[string]any{"result": -1, "errMsg": "", "categories": []any{}}
	if flat {
		out["buddyUids"] = []any{}
	}
	if v == 0 {
		return out
	}
	if n, ok := a.ser.readIntField(v, "result"); ok {
		out["result"] = n
	}
	out["errMsg"] = a.ser.readStringField(v, "errMsg")
	data, err := a.napi.GetNamedProperty(v, "data")
	if err != nil || data == 0 {
		return out
	}
	lv, err := a.napi.GetNamedProperty(data, "length")
	if err != nil {
		return out
	}
	n, err := a.napi.ReadInt32(lv)
	if err != nil || n < 0 {
		return out
	}
	var flatUids []any
	cats := make([]any, 0, n)
	for i := int32(0); i < n; i++ {
		c, err := a.napi.GetNamedProperty(data, strconv.Itoa(int(i)))
		if err != nil {
			continue
		}
		uids := a.readStrArray(c, "buddyUids")
		if uids == nil {
			uids = []string{}
		}
		cat := map[string]any{
			"id":   a.readAny(c, "categoryId"),
			"name": a.ser.readStringField(c, "categroyName"),
		}
		if flat {
			cat["count"] = a.categoryCount(c, uids)
			for _, u := range uids {
				flatUids = append(flatUids, u)
			}
		} else {
			cat["uids"] = uids
		}
		cats = append(cats, cat)
	}
	out["categories"] = cats
	if flat {
		out["buddyUids"] = flatUids
	}
	return out
}

func (a *friendAtom) categoryCount(c NapiValue, uids []string) int {
	if n, ok := a.ser.readIntField(c, "categroyMbCount"); ok && n != 0 {
		return n
	}
	return len(uids)
}

func (a *friendAtom) buddyList(params json.RawMessage) (any, error) {
	args, _ := parseArgs(params)
	pull := argBool(args, 0)
	reqType := argInt(args, 1)
	b, err := a.buddyService()
	if err != nil {
		return nil, err
	}
	zero, err := a.napi.String("0")
	if err != nil {
		return nil, err
	}
	pullV, err := a.ser.jsBool(pull)
	if err != nil {
		return nil, err
	}
	rtV, err := a.napi.Int32(int32(reqType))
	if err != nil {
		return nil, err
	}
	r, err := a.napi.CallMethod(b, "getBuddyListV2", zero, pullV, rtV)
	if err != nil {
		return nil, err
	}
	if a.ser.isPromise(r) {
		r, err = a.napi.AwaitPromise(r)
		if err != nil {
			return nil, err
		}
	}
	return a.reshapeBuddyList(r, true), nil
}

func (a *friendAtom) friendsWithCategory(params json.RawMessage) (any, error) {
	args, _ := parseArgs(params)
	pull := argBool(args, 0)
	b, err := a.buddyService()
	if err != nil {
		return nil, err
	}
	zero, err := a.napi.String("0")
	if err != nil {
		return nil, err
	}
	pullV, err := a.ser.jsBool(pull)
	if err != nil {
		return nil, err
	}
	rtV, err := a.napi.Int32(0)
	if err != nil {
		return nil, err
	}
	r, err := a.napi.CallMethod(b, "getBuddyListV2", zero, pullV, rtV)
	if err != nil {
		return nil, err
	}
	if a.ser.isPromise(r) {
		r, err = a.napi.AwaitPromise(r)
		if err != nil {
			return nil, err
		}
	}
	return a.reshapeBuddyList(r, false), nil
}

// --- profile ----------------------------------------------------------------

func (a *friendAtom) coreInfo(params json.RawMessage) (any, error) {
	args, _ := parseArgs(params)
	uids := argStrings(args, 0)
	p, err := a.profileService()
	if err != nil {
		return nil, err
	}
	store, err := a.napi.String("nodeStore")
	if err != nil {
		return nil, err
	}
	arr, err := a.ser.goToJS(uids)
	if err != nil {
		return nil, err
	}
	r, err := a.napi.CallMethod(p, "getCoreAndBaseInfo", store, arr)
	if err != nil {
		return nil, err
	}
	if a.ser.isPromise(r) {
		r, err = a.napi.AwaitPromise(r)
		if err != nil {
			return nil, err
		}
	}
	out, err := a.mapToArray(r)
	if err != nil {
		return nil, err
	}
	if out == nil {
		out = []any{}
	}
	return out, nil
}

func (a *friendAtom) strangerProfile(params json.RawMessage) (any, error) {
	args, _ := parseArgs(params)
	p, err := a.profileService()
	if err != nil {
		return nil, err
	}
	uv, err := a.napi.String(argString(args, 0))
	if err != nil {
		return nil, err
	}
	r, err := a.napi.CallMethod(p, "getUserDetailInfoByUin", uv)
	if err != nil {
		return nil, err
	}
	if a.ser.isPromise(r) {
		r, err = a.napi.AwaitPromise(r)
		if err != nil {
			return nil, err
		}
	}
	return a.normStranger(r), nil
}

// normStranger reproduces bridge.js's norm(): nick from core/simple/detail/info,
// sex and age coerced to numbers with the same ||-fallthrough.
func (a *friendAtom) normStranger(v NapiValue) map[string]any {
	d := a.objField(v, "detail")
	if d == 0 {
		d = v
	}
	si := a.objField(d, "simpleInfo")
	core := a.objField(si, "coreInfo")
	base := a.objField(si, "baseInfo")
	info := a.objField(v, "info")

	nick := firstStr(
		a.ser.readStringField(core, "nick"),
		a.ser.readStringField(core, "nickName"),
		a.ser.readStringField(d, "nick"),
		a.ser.readStringField(d, "nickName"),
		a.ser.readStringField(info, "nick"),
	)
	sex := firstNonZero(
		intOr0(a.ser.readIntField(base, "sex")),
		intOr0(a.ser.readIntField(d, "sex")),
		intOr0(a.ser.readIntField(info, "sex")),
	)
	age := firstNonZero(
		intOr0(a.ser.readIntField(base, "age")),
		intOr0(a.ser.readIntField(d, "age")),
		intOr0(a.ser.readIntField(info, "age")),
	)
	return map[string]any{"nick": nick, "sex": sex, "age": age}
}

// --- buddy mutations + reads -------------------------------------------------

func (a *friendAtom) buddyNick(params json.RawMessage) (any, error) {
	args, _ := parseArgs(params)
	b, err := a.buddyService()
	if err != nil {
		return nil, err
	}
	uv, err := a.napi.String(argString(args, 0))
	if err != nil {
		return nil, err
	}
	return a.ser.callAndSer(b, "getBuddyNick", uv)
}

func (a *friendAtom) buddyRemark(params json.RawMessage) (any, error) {
	args, _ := parseArgs(params)
	b, err := a.buddyService()
	if err != nil {
		return nil, err
	}
	uv, err := a.napi.String(argString(args, 0))
	if err != nil {
		return nil, err
	}
	return a.ser.callAndSer(b, "getBuddyRemark", uv)
}

func (a *friendAtom) friendApply(params json.RawMessage) (any, error) {
	args, _ := parseArgs(params)
	b, err := a.buddyService()
	if err != nil {
		return nil, err
	}
	obj, err := a.ser.goToJS(map[string]any{
		"friendUid": argString(args, 0),
		"reqTime":   argString(args, 1),
		"accept":    argBool(args, 2),
	})
	if err != nil {
		return nil, err
	}
	return a.ser.callAndSer(b, "approvalFriendRequest", obj)
}

func (a *friendAtom) friendDelete(params json.RawMessage) (any, error) {
	args, _ := parseArgs(params)
	b, err := a.buddyService()
	if err != nil {
		return nil, err
	}
	obj, err := a.ser.goToJS(map[string]any{
		"friendUid":   argString(args, 0),
		"tempBlock":   false,
		"tempBothDel": false,
	})
	if err != nil {
		return nil, err
	}
	return a.ser.callAndSer(b, "delBuddy", obj)
}

func (a *friendAtom) friendRemark(params json.RawMessage) (any, error) {
	args, _ := parseArgs(params)
	b, err := a.buddyService()
	if err != nil {
		return nil, err
	}
	obj, err := a.ser.goToJS(map[string]any{
		"uid":    argString(args, 0),
		"remark": argString(args, 1),
	})
	if err != nil {
		return nil, err
	}
	return a.ser.callAndSer(b, "setBuddyRemark", obj)
}

func (a *friendAtom) buddyLike(params json.RawMessage) (any, error) {
	args, _ := parseArgs(params)
	count := argInt(args, 1)
	if count == 0 {
		count = 1
	}
	pl, err := a.profileLikeService()
	if err != nil {
		return nil, err
	}
	obj, err := a.ser.goToJS(map[string]any{
		"friendUid":       argString(args, 0),
		"sourceId":        71,
		"doLikeCount":     count,
		"doLikeTollCount": 0,
	})
	if err != nil {
		return nil, err
	}
	return a.ser.callAndSer(pl, "setBuddyProfileLike", obj)
}
