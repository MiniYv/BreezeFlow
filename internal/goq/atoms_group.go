package main

// atoms_group.go — the "group" family migrated to goq (19 atoms).
//
// Every atom reproduces the goq closure one-for-one: the argument shape,
// the group-service lookup, the temporary-listener callback for the list/detail/
// bulletin calls, and the return JSON. Serialization reuses the msgAtom ser
// walker (serValue/jsStringify/objKeys/goToJS/callAndSer), because goq cannot
// reach the goq closure. honorCookies (groupHonorList) reuses the miscAtom
// client-key/pskey helpers and does the ptlogin2 + qun.qq.com HTTP over Go's
// net/http, since the injected process has no goq https closure.

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// groupAtom carries the deps every group atom needs. ser reuses the message
// family's serializer and type probes (they only need the shared engine).
type groupAtom struct {
	napi *Engine
	ser  *msgAtom
	// gcache holds list-style replies (groups/members) keyed by their params, so
	// the slow getter walk runs in the background and the caller gets the cached
	// value on the next pass.
	gcache sync.Map
	// fillInFlight dedups concurrent background fills for the same key.
	fillInFlight sync.Map
}

// registerGroup wires the group family into the action table. boot.go calls it
// once; keeping the wiring here means this file never edits boot.go.
func registerGroup(actions map[string]Action, eng *Engine, ctx *BootCtx) {
	a := &groupAtom{napi: eng, ser: &msgAtom{napi: eng}}
	actions["groupList"] = a.groupList
	actions["groupMembers"] = a.groupMembers
	actions["groupMemberInfo"] = a.groupMemberInfo
	actions["groupDetailInfo"] = a.groupDetailInfo
	actions["groupRemainAtTimes"] = a.groupRemainAtTimes
	actions["groupBulletinList"] = a.groupBulletinList
	actions["publishGroupBulletin"] = a.publishGroupBulletin
	actions["kickMember"] = a.kickMember
	actions["setMemberShutUp"] = a.setMemberShutUp
	actions["setGroupShutUp"] = a.setGroupShutUp
	actions["modifyGroupName"] = a.modifyGroupName
	actions["modifyMemberCardName"] = a.modifyMemberCardName
	actions["modifyMemberRole"] = a.modifyMemberRole
	actions["quitGroup"] = a.quitGroup
	actions["destroyGroup"] = a.destroyGroup
	actions["groupHonorList"] = a.groupHonorList
	actions["groupFileList"] = a.groupFileList
	actions["groupFileCreateFolder"] = a.groupFileCreateFolder
	actions["groupFileMove"] = a.groupFileMove
}

// --- service objects (the same chains goq used) ------------------------

func (a *groupAtom) sess() (NapiValue, error) {
	return a.napi.LiveSession()
}

func (a *groupAtom) groupService() (NapiValue, error) {
	// getGroupService can lag behind getMsgService at boot; retry so a group atom
	// does not fail on a not-yet-wired service. The tag is logged so a stuck
	// "undefined" (service never wires) is visible instead of a silent timeout.
	reGrabbed := false
	for i := 0; i < 50; i++ {
		s, err := a.sess()
		if err == nil {
			if i == 0 || i%10 == 0 {
				diagLog(fmt.Sprintf("groupService sess try=%d sessTag=%q propKind=%q sess=%d", i, a.ser.jsTag(s), a.propKind(s, "getGroupService"), uintptr(s)))
			}
			svc, serr := a.napi.CallMethod(s, "getGroupService")
			if i == 0 || i%10 == 0 || serr != nil {
				diagLog(fmt.Sprintf("groupService call try=%d serr=%v svc=%d", i, serr, uintptr(svc)))
			}
			if serr != nil && !reGrabbed {
				// Shell session: getGroupService threw (its C++ member is still
				// NULL). Re-grab once to reach the wired session.
				diagLog(fmt.Sprintf("groupService getGroupService err=%v, re-grab", serr))
				if fresh, ferr := reGrabSession(a.napi); ferr == nil && fresh != 0 {
					reGrabbed = true
					s = fresh
					svc, serr = a.napi.CallMethod(fresh, "getGroupService")
				}
			}
			if serr == nil && svc != 0 {
				tag := a.ser.jsTag(svc)
				if i == 0 || i%10 == 0 {
					diagLog(fmt.Sprintf("groupService try=%d tag=%q svc=%d", i, tag, uintptr(svc)))
				}
				switch tag {
				case "[object Null]", "[object Undefined]":
					release(svc)
				default:
					return svc, nil
				}
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	return 0, fmt.Errorf("group service not ready")
}

// propKind reports whether a property on obj (walking the proto chain) is a
// getter, a method, or a plain value, via the C shell's __bf_propKind helper.
func (a *groupAtom) propKind(obj NapiValue, name string) string {
	g, err := a.napi.GetGlobal()
	if err != nil {
		return ""
	}
	defer release(g)
	fn, err := a.napi.GetNamedProperty(g, "__bf_propKind")
	if err != nil || fn == 0 {
		return ""
	}
	defer release(fn)
	argName, err := a.napi.String(name)
	if err != nil {
		return ""
	}
	defer release(argName)
	r, err := a.napi.CallFunction(g, fn, []NapiValue{obj, argName})
	if err != nil || r == 0 {
		return ""
	}
	defer release(r)
	s, err := a.napi.ReadString(r)
	if err != nil {
		return ""
	}
	return s
}

// msgService prefers the live getMsgService() instance (only the fresh one
// accepts a listener) with the captured __bf_msgs as fallback.
func (a *groupAtom) msgService() (NapiValue, error) {
	if s, err := a.sess(); err == nil {
		if m, merr := a.napi.CallMethod(s, "getMsgService"); merr == nil && m != 0 {
			switch a.ser.jsTag(m) {
			case "[object Null]", "[object Undefined]":
				release(m)
			default:
				return m, nil
			}
		}
	}
	return a.napi.LiveMsgs()
}

func (a *groupAtom) richMedia() (NapiValue, error) {
	s, err := a.sess()
	if err != nil {
		return 0, fmt.Errorf("rich media service unavailable")
	}
	svc, err := a.napi.CallMethod(s, "getRichMediaService")
	if err != nil || svc == 0 {
		return 0, fmt.Errorf("rich media service unavailable")
	}
	switch a.ser.jsTag(svc) {
	case "[object Null]", "[object Undefined]":
		release(svc)
		return 0, fmt.Errorf("rich media service unavailable")
	}
	return svc, nil
}

func (a *groupAtom) selfUinGlobal() string {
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

// --- small decode/coerce helpers --------------------------------------------

func (a *groupAtom) argBool(args []any, i int) bool {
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
		return v != "" && v != "0" && v != "false" && v != "False"
	}
	return false
}

func (a *groupAtom) toStr(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case int32:
		return strconv.Itoa(int(x))
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case nil:
		return ""
	}
	return fmt.Sprintf("%v", v)
}

func (a *groupAtom) toInt(v any) int {
	switch x := v.(type) {
	case int32:
		return int(x)
	case int:
		return x
	case int64:
		return int(x)
	case float64:
		return int(x)
	case string:
		n, _ := strconv.Atoi(x)
		return n
	}
	return 0
}

func (a *groupAtom) toBool(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		return x == "true"
	case int32:
		return x != 0
	case int:
		return x != 0
	case float64:
		return x != 0
	}
	return false
}

// orStr returns the first non-empty coercion, matching goq's `a || b || ”`.
func (a *groupAtom) orStr(vals ...any) string {
	for _, v := range vals {
		if s := a.toStr(v); s != "" {
			return s
		}
	}
	return ""
}

// orDefault mirrors goq's `s || d` for string args that default to a
// non-empty value (the file-move dirs default to "/").
func (a *groupAtom) orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// awaitIfPromise resolves a promise if needed and returns the value unchanged.
// On a resolved promise the promise ref is released here; the returned value is
// owned by the caller (release it after reading). A bare value is returned as-is.
func (a *groupAtom) awaitIfPromise(v NapiValue) (NapiValue, error) {
	if a.ser.isPromise(v) {
		r, err := a.napi.AwaitPromise(v)
		release(v)
		return r, err
	}
	return v, nil
}

// --- native array builders ---------------------------------------------------

func (a *groupAtom) strArray(ss []string) (NapiValue, error) {
	arr, err := a.napi.Array(len(ss))
	if err != nil {
		return 0, err
	}
	for i, s := range ss {
		sv, err := a.napi.String(s)
		if err != nil {
			return 0, err
		}
		if err := a.napi.SetElement(arr, uint32(i), sv); err != nil {
			return 0, err
		}
	}
	return arr, nil
}

func (a *groupAtom) anyStrArray(items []any) (NapiValue, error) {
	arr, err := a.napi.Array(len(items))
	if err != nil {
		return 0, err
	}
	for i, e := range items {
		sv, err := a.napi.String(a.toStr(e))
		if err != nil {
			return 0, err
		}
		if err := a.napi.SetElement(arr, uint32(i), sv); err != nil {
			return 0, err
		}
	}
	return arr, nil
}

func (a *groupAtom) intArray(items []any) (NapiValue, error) {
	arr, err := a.napi.Array(len(items))
	if err != nil {
		return 0, err
	}
	for i, e := range items {
		nv, err := a.napi.Int32(int32(a.toInt(e)))
		if err != nil {
			return 0, err
		}
		if err := a.napi.SetElement(arr, uint32(i), nv); err != nil {
			return 0, err
		}
	}
	return arr, nil
}

// --- temporary-listener pattern (goq add/remove + setTimeout) ----------

// listenerWait bounds how long a tempListener caller waits for the kernel
// callback. The group list/detail/bulletin/file callbacks answer only after QQ
// fetches from the server, which is far slower than 4s (and queues behind other
// JS-thread work), so a short deadline drops the callback after cleanup already
// unregistered the waiter.
const listenerWait = 15 * time.Second

// tempListener installs a one-shot listener whose only callback is cbMethod, on
// the service's addMethod/removeMethod pair. It returns the wait channel plus a
// cleanup that removes the listener and releases the waiter; the caller triggers
// the native call then selects on the channel with its own timeout.
func (a *groupAtom) tempListener(svc NapiValue, addMethod, removeMethod, cbMethod string) (chan *CallbackEvent, func(), error) {
	br := currentBridge()
	if br == nil || br.submit == nil || br.readEvent == nil || br.hub == nil {
		return nil, nil, ErrNoBridge
	}
	cbID, ch := br.hub.register()
	diagLog(fmt.Sprintf("tempListener %s cbID=%d", cbMethod, cbID))
	cleanup := func() {
		br.hub.unregister(cbID)
	}
	cb, err := a.napi.CreateFunction(cbMethod, int32(cbID))
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	listener, err := a.napi.Object()
	if err != nil {
		release(cb)
		cleanup()
		return nil, nil, err
	}
	if err := a.napi.SetNamedProperty(listener, cbMethod, cb); err != nil {
		release(listener)
		release(cb)
		cleanup()
		return nil, nil, err
	}
	lidV, err := a.napi.CallMethod(svc, addMethod, listener)
	if err != nil {
		release(listener)
		release(cb)
		cleanup()
		return nil, nil, err
	}
	lid, _ := a.napi.ReadInt32(lidV)
	release(lidV) // the id number is read; the ref is no longer needed
	// Hold cb/listener refs until cleanup: releasing them here can let QQ GC the
	// listener before the callback fires (the service may not hold a strong ref),
	// which both drops the callback (empty data) and leaves a dangling listener
	// ref in the service (crash on the next add/remove).
	cleanup = func() {
		br.hub.unregister(cbID)
		if lidArg, e := a.napi.Int32(lid); e == nil {
			if res, e2 := a.napi.CallMethod(svc, removeMethod, lidArg); e2 == nil {
				release(res)
			}
			release(lidArg)
		}
		release(listener)
		release(cb)
	}
	return ch, cleanup, nil
}

// --- atoms -------------------------------------------------------------------

// groupList arrives on a listener callback, not the return value; one temporary
// listener collects it and is removed right after.
func (a *groupAtom) groupList(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	force := a.argBool(args, 0)
	key := fmt.Sprintf("groups:%v", force)
	if v := asyncCache(&a.gcache, &a.fillInFlight, key, func() any { return a.groupListSync(force) }); v != nil {
		return v, nil
	}
	return map[string]any{"groups": []any{}}, nil
}

func (a *groupAtom) groupListSync(force bool) any {
	svc, err := a.groupService()
	if err != nil {
		return nil
	}
	if res, ok := a.groupListOnce(svc, force); ok {
		release(svc)
		return res
	}
	release(svc)
	// getGroupList threw (shell group service whose C++ member is NULL): re-grab
	// a fresh session, re-get ITS group service, and retry once.
	diagLog("groupListSync re-grab (shell group service)")
	if fresh, ferr := reGrabSession(a.napi); ferr == nil && fresh != 0 {
		if freshSvc, serr := a.napi.CallMethod(fresh, "getGroupService"); serr == nil && freshSvc != 0 {
			res, _ := a.groupListOnce(freshSvc, force)
			release(freshSvc)
			return res
		}
	}
	return map[string]any{"groups": []any{}, "err": "timeout"}
}

// groupListOnce registers a temp listener, fires getGroupList, then waits for
// the callback. ok=false means the getGroupList call itself threw (so the
// listener is useless and the caller should re-grab).
func (a *groupAtom) groupListOnce(svc NapiValue, force bool) (any, bool) {
	ch, cleanup, err := a.tempListener(svc, "addKernelGroupListener", "removeKernelGroupListener", "onGroupListUpdate")
	if err != nil {
		return nil, false
	}
	defer cleanup()
	fb, err := a.ser.jsBool(force)
	if err != nil {
		return nil, false
	}
	if rr, err := a.napi.CallMethod(svc, "getGroupList", fb); err != nil {
		diagLog(fmt.Sprintf("groupListOnce getGroupList err=%v", err))
		return nil, false
	} else {
		release(rr)
	}
	select {
	case ev := <-ch:
		return a.groupListReply(ev), true
	case <-time.After(listenerWait):
		return map[string]any{"groups": []any{}, "err": "timeout"}, true
	}
}

func (a *groupAtom) groupListReply(ev *CallbackEvent) any {
	if ev == nil || len(ev.Args) < 2 {
		diagLog(fmt.Sprintf("groupListReply bad args (argc=%d)", arglen(ev)))
		return map[string]any{"groups": []any{}}
	}
	listV, err := a.napi.argToValue(ev.Args[1])
	if err != nil {
		diagLog(fmt.Sprintf("groupListReply argToValue err=%v", err))
		return map[string]any{"groups": []any{}}
	}
	defer release(listV)
	if s, serr := a.ser.jsStringify(listV); serr == nil {
		diagLog(fmt.Sprintf("groupListReply arg[1] json=%s", truncateRunes(s, 160)))
	}
	list, err := a.ser.serValue(listV, 0, map[uintptr]bool{})
	if err != nil {
		diagLog(fmt.Sprintf("groupListReply serValue err=%v", err))
		return map[string]any{"groups": []any{}}
	}
	arr, _ := list.([]any)
	diagLog(fmt.Sprintf("groupListReply list len=%d", len(arr)))
	out := make([]map[string]any, 0, len(arr))
	for _, e := range arr {
		g, _ := e.(map[string]any)
		if g == nil {
			continue
		}
		out = append(out, map[string]any{
			"groupCode": a.toStr(g["groupCode"]),
			"groupName": a.toStr(g["groupName"]),
		})
	}
	return map[string]any{"groups": out}
}

func arglen(ev *CallbackEvent) int {
	if ev == nil {
		return -1
	}
	return len(ev.Args)
}

func (a *groupAtom) groupMembers(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	groupCode := argString(args, 0)
	force := a.argBool(args, 1)
	key := fmt.Sprintf("members:%s:%v", groupCode, force)
	if v := asyncCache(&a.gcache, &a.fillInFlight, key, func() any { return a.groupMembersSync(groupCode, force) }); v != nil {
		return v, nil
	}
	return map[string]any{"members": []any{}}, nil
}

func (a *groupAtom) groupMembersSync(groupCode string, force bool) any {
	svc, err := a.groupService()
	if err != nil {
		return nil
	}
	defer release(svc)
	gcV, err := a.napi.String(groupCode)
	if err != nil {
		return nil
	}
	defer release(gcV)
	fb, err := a.ser.jsBool(force)
	if err != nil {
		return nil
	}
	defer release(fb)
	r, err := a.napi.CallMethod(svc, "getAllMemberList", gcV, fb)
	if err != nil {
		return nil
	}
	v, err := a.awaitIfPromise(r)
	if err != nil {
		return nil
	}
	out := a.memberListReply(v)
	release(v)
	return out
}

func (a *groupAtom) memberListReply(v NapiValue) any {
	raw, err := a.ser.serValue(v, 0, map[uintptr]bool{})
	if err != nil {
		return nil
	}
	m, _ := raw.(map[string]any)
	if m == nil {
		return raw
	}
	res, _ := m["result"].(map[string]any)
	if res == nil {
		return m
	}
	infos, ok := res["infos"].([]any)
	if !ok {
		return m
	}
	return map[string]any{"errCode": m["errCode"], "errMsg": m["errMsg"], "members": infos}
}

func (a *groupAtom) groupMemberInfo(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	groupCode := argString(args, 0)
	uids := argStrings(args, 1)
	force := a.argBool(args, 2)
	svc, err := a.groupService()
	if err != nil {
		return nil, err
	}
	defer release(svc)
	gcV, err := a.napi.String(groupCode)
	if err != nil {
		return nil, err
	}
	uidsV, err := a.strArray(uids)
	if err != nil {
		return nil, err
	}
	fb, err := a.ser.jsBool(force)
	if err != nil {
		return nil, err
	}
	return a.ser.callAndSer(svc, "getMemberInfo", gcV, uidsV, fb)
}

// groupDetailInfo answers on a listener callback (source 2, the data-card source
// the client itself uses), so a temporary listener collects it the way groupList
// does.
func (a *groupAtom) groupDetailInfo(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	groupCode := argString(args, 0)
	key := "detail:" + groupCode
	if v := asyncCache(&a.gcache, &a.fillInFlight, key, func() any { return a.groupDetailSync(groupCode) }); v != nil {
		return v, nil
	}
	return map[string]any{"detail": nil, "err": "pending"}, nil
}

func (a *groupAtom) groupDetailSync(groupCode string) any {
	svc, err := a.groupService()
	if err != nil {
		return nil
	}
	defer release(svc)
	ch, cleanup, err := a.tempListener(svc, "addKernelGroupListener", "removeKernelGroupListener", "onGroupDetailInfoChange")
	if err != nil {
		return nil
	}
	defer cleanup()
	gcV, err := a.napi.String(groupCode)
	if err != nil {
		return nil
	}
	twoV, err := a.napi.Int32(2)
	if err != nil {
		return nil
	}
	if rr, err := a.napi.CallMethod(svc, "getGroupDetailInfo", gcV, twoV); err != nil {
		return nil
	} else {
		release(rr)
	}
	select {
	case ev := <-ch:
		if ev == nil || len(ev.Args) == 0 {
			return nil
		}
		infoV, err := a.napi.argToValue(ev.Args[0])
		if err != nil {
			return nil
		}
		defer release(infoV)
		detail, err := a.ser.serValue(infoV, 0, map[uintptr]bool{})
		if err != nil {
			return nil
		}
		return map[string]any{"detail": detail}
	case <-time.After(listenerWait):
		return nil
	}
}

// groupRemainAtTimes answers the @all budget directly; the native field names are
// capitalised, so they are normalised here.
func (a *groupAtom) groupRemainAtTimes(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	groupCode := argString(args, 0)
	key := "remain:" + groupCode
	if v := asyncCache(&a.gcache, &a.fillInFlight, key, func() any {
		svc, err := a.groupService()
		if err != nil {
			return nil
		}
		defer release(svc)
		if err := a.ser.hasMethod(svc, "getGroupRemainAtTimes"); err != nil {
			return nil
		}
		gcV, err := a.napi.String(groupCode)
		if err != nil {
			return nil
		}
		r, err := a.napi.CallMethod(svc, "getGroupRemainAtTimes", gcV)
		if err != nil {
			return nil
		}
		v, err := a.awaitIfPromise(r)
		if err != nil {
			return nil
		}
		out := a.remainReply(v)
		release(v)
		return out
	}); v != nil {
		return v, nil
	}
	return map[string]any{"errCode": -1, "canAtAll": false}, nil
}

func (a *groupAtom) remainReply(v NapiValue) any {
	m, err := a.ser.serValue(v, 0, map[uintptr]bool{})
	if err != nil {
		m = map[string]any{}
	}
	obj, _ := m.(map[string]any)
	if obj == nil {
		obj = map[string]any{}
	}
	ai, _ := obj["atInfo"].(map[string]any)
	if ai == nil {
		ai = map[string]any{}
	}
	return map[string]any{
		"errCode":        a.toInt(obj["errCode"]),
		"canAtAll":       a.toBool(ai["canAtAll"]),
		"remainForUin":   a.toInt(ai["RemainAtAllCountForUin"]),
		"remainForGroup": a.toInt(ai["RemainAtAllCountForGroup"]),
	}
}

// groupBulletinList answers on a group listener callback; a temporary listener
// collects it. It needs a qun.qq.com pskey first.
func (a *groupAtom) groupBulletinList(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	groupCode := argString(args, 0)
	key := "bulletin:" + groupCode
	if v := asyncCache(&a.gcache, &a.fillInFlight, key, func() any { return a.bulletinSync(groupCode) }); v != nil {
		return v, nil
	}
	return map[string]any{"feeds": []any{}, "err": "pending"}, nil
}

// bulletinSync runs the slow bulletin-list walk (pskey + temporary listener) in
// the background and returns the feeds reply, or nil on any failure.
func (a *groupAtom) bulletinSync(groupCode string) any {
	psKey, err := a.qunPSkey()
	if err != nil {
		return nil
	}
	svc, err := a.groupService()
	if err != nil {
		return nil
	}
	defer release(svc)
	if err := a.ser.hasMethod(svc, "getGroupBulletinList"); err != nil {
		return nil
	}
	ch, cleanup, err := a.tempListener(svc, "addKernelGroupListener", "removeKernelGroupListener", "onGetGroupBulletinListResult")
	if err != nil {
		return nil
	}
	defer cleanup()
	paramsV, err := a.bulletinParams()
	if err != nil {
		return nil
	}
	defer release(paramsV)
	gcV, err := a.napi.String(groupCode)
	if err != nil {
		return nil
	}
	defer release(gcV)
	psV, err := a.napi.String(psKey)
	if err != nil {
		return nil
	}
	defer release(psV)
	emptyV, err := a.napi.String("")
	if err != nil {
		return nil
	}
	defer release(emptyV)
	if rr, err := a.napi.CallMethod(svc, "getGroupBulletinList", gcV, psV, emptyV, paramsV); err != nil {
		return nil
	} else {
		release(rr)
	}
	select {
	case ev := <-ch:
		return a.bulletinReply(ev)
	case <-time.After(listenerWait):
		return nil
	}
}

func (a *groupAtom) bulletinParams() (NapiValue, error) {
	obj, err := a.napi.Object()
	if err != nil {
		return 0, err
	}
	if err := a.ser.setInt(obj, "startIndex", -1); err != nil {
		return 0, err
	}
	if err := a.ser.setInt(obj, "num", 20); err != nil {
		return 0, err
	}
	if err := a.ser.setInt(obj, "needInstructionsForJoinGroup", 1); err != nil {
		return 0, err
	}
	if err := a.ser.setInt(obj, "needPublisherInfo", 1); err != nil {
		return 0, err
	}
	return obj, nil
}

func (a *groupAtom) bulletinReply(ev *CallbackEvent) any {
	if ev == nil || len(ev.Args) < 3 {
		return map[string]any{"feeds": []any{}}
	}
	resultV, err := a.napi.argToValue(ev.Args[2])
	if err != nil {
		return map[string]any{"feeds": []any{}}
	}
	defer release(resultV)
	m, err := a.ser.serValue(resultV, 0, map[uintptr]bool{})
	if err != nil {
		m = map[string]any{}
	}
	obj, _ := m.(map[string]any)
	if obj == nil {
		obj = map[string]any{}
	}
	feeds, _ := obj["feeds"].([]any)
	if feeds == nil {
		feeds = []any{}
	}
	return map[string]any{"feeds": feeds}
}

// publishGroupBulletin sends one notice. An optional image uploads first
// (uploadGroupBulletinPic) so the publish can carry its picInfo, matching
// goq: no image answers null picInfo, a failed upload errors out.
func (a *groupAtom) publishGroupBulletin(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	groupCode := argString(args, 0)
	text := argString(args, 1)
	imagePath := argString(args, 2)
	key := fmt.Sprintf("bulletinPub:%s:%s:%s", groupCode, text, imagePath)
	if v := asyncCache(&a.gcache, &a.fillInFlight, key, func() any { return a.bulletinPublishSync(groupCode, text, imagePath) }); v != nil {
		return v, nil
	}
	return map[string]any{"result": 0, "errMsg": "pending"}, nil
}

func (a *groupAtom) bulletinPublishSync(groupCode, text, imagePath string) any {
	psKey, err := a.qunPSkey()
	if err != nil {
		return nil
	}
	svc, err := a.groupService()
	if err != nil {
		return nil
	}
	defer release(svc)
	if err := a.ser.hasMethod(svc, "publishGroupBulletin"); err != nil {
		return nil
	}
	gcV, err := a.napi.String(groupCode)
	if err != nil {
		return nil
	}
	defer release(gcV)
	psV, err := a.napi.String(psKey)
	if err != nil {
		return nil
	}
	defer release(psV)
	// Optional image upload; picInfo defaults to null (no image).
	picInfo, _ := a.napi.Null()
	if imagePath != "" {
		if err := a.ser.hasMethod(svc, "uploadGroupBulletinPic"); err != nil {
			return nil
		}
		ipV, err := a.napi.String(imagePath)
		if err != nil {
			return nil
		}
		defer release(ipV)
		ur, err := a.napi.CallMethod(svc, "uploadGroupBulletinPic", gcV, psV, ipV)
		if err != nil {
			return nil
		}
		uv, err := a.awaitIfPromise(ur)
		if err != nil {
			return nil
		}
		defer release(uv)
		if n, ok := a.ser.readIntField(uv, "errCode"); ok && n != 0 {
			return nil
		}
		if pv, perr := a.napi.GetNamedProperty(uv, "picInfo"); perr == nil && pv != 0 {
			picInfo = pv
			defer release(picInfo)
		}
	}
	dataV, err := a.bulletinData(text, picInfo)
	if err != nil {
		return nil
	}
	defer release(dataV)
	r, err := a.napi.CallMethod(svc, "publishGroupBulletin", gcV, psV, dataV)
	if err != nil {
		return nil
	}
	v, err := a.awaitIfPromise(r)
	if err != nil {
		return nil
	}
	m, err := a.ser.serValue(v, 0, map[uintptr]bool{})
	release(v)
	if err != nil {
		m = map[string]any{}
	}
	obj, _ := m.(map[string]any)
	if obj == nil {
		obj = map[string]any{}
	}
	return map[string]any{"result": a.toInt(obj["result"]), "errMsg": a.toStr(obj["errMsg"])}
}

func (a *groupAtom) bulletinData(text string, picInfo NapiValue) (NapiValue, error) {
	obj, err := a.napi.Object()
	if err != nil {
		return 0, err
	}
	if err := a.ser.setStr(obj, "text", a.jsEncodeURI(text)); err != nil {
		return 0, err
	}
	if err := a.napi.SetNamedProperty(obj, "picInfo", picInfo); err != nil {
		return 0, err
	}
	if err := a.ser.setStr(obj, "oldFeedsId", ""); err != nil {
		return 0, err
	}
	if err := a.ser.setInt(obj, "pinned", 0); err != nil {
		return 0, err
	}
	if err := a.ser.setInt(obj, "confirmRequired", 0); err != nil {
		return 0, err
	}
	return obj, nil
}

// --- group admin -------------------------------------------------------------

func (a *groupAtom) kickMember(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	groupCode := argString(args, 0)
	uids := argStrings(args, 1)
	refuseForever := a.argBool(args, 2)
	kickReason := argString(args, 3)
	svc, err := a.groupService()
	if err != nil {
		return nil, err
	}
	defer release(svc)
	gcV, err := a.napi.String(groupCode)
	if err != nil {
		return nil, err
	}
	listV, err := a.strArray(uids)
	if err != nil {
		return nil, err
	}
	rb, err := a.ser.jsBool(refuseForever)
	if err != nil {
		return nil, err
	}
	rsV, err := a.napi.String(kickReason)
	if err != nil {
		return nil, err
	}
	return a.ser.callAndSer(svc, "kickMember", gcV, listV, rb, rsV)
}

func (a *groupAtom) setMemberShutUp(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	groupCode := argString(args, 0)
	items := argArray(args, 1)
	svc, err := a.groupService()
	if err != nil {
		return nil, err
	}
	defer release(svc)
	listV, err := a.shutUpItems(items)
	if err != nil {
		return nil, err
	}
	gcV, err := a.napi.String(groupCode)
	if err != nil {
		return nil, err
	}
	return a.ser.callFireForget(svc, "setMemberShutUp", gcV, listV)
}

func (a *groupAtom) shutUpItems(items []any) (NapiValue, error) {
	arr, err := a.napi.Array(len(items))
	if err != nil {
		return 0, err
	}
	for i, e := range items {
		m, _ := e.(map[string]any)
		if m == nil {
			m = map[string]any{}
		}
		obj, err := a.napi.Object()
		if err != nil {
			return 0, err
		}
		if err := a.ser.setStr(obj, "uid", a.toStr(m["uid"])); err != nil {
			return 0, err
		}
		if err := a.ser.setInt(obj, "timeStamp", a.toInt(m["timeStamp"])); err != nil {
			return 0, err
		}
		if err := a.napi.SetElement(arr, uint32(i), obj); err != nil {
			release(obj)
			return 0, err
		}
		release(obj)
	}
	return arr, nil
}

func (a *groupAtom) setGroupShutUp(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	groupCode := argString(args, 0)
	shutUp := a.argBool(args, 1)
	svc, err := a.groupService()
	if err != nil {
		return nil, err
	}
	defer release(svc)
	gcV, err := a.napi.String(groupCode)
	if err != nil {
		return nil, err
	}
	sb, err := a.ser.jsBool(shutUp)
	if err != nil {
		return nil, err
	}
	return a.ser.callAndSer(svc, "setGroupShutUp", gcV, sb)
}

func (a *groupAtom) modifyGroupName(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	groupCode := argString(args, 0)
	groupName := argString(args, 1)
	isNormalMember := a.argBool(args, 2)
	svc, err := a.groupService()
	if err != nil {
		return nil, err
	}
	defer release(svc)
	gcV, err := a.napi.String(groupCode)
	if err != nil {
		return nil, err
	}
	gnV, err := a.napi.String(groupName)
	if err != nil {
		return nil, err
	}
	nb, err := a.ser.jsBool(isNormalMember)
	if err != nil {
		return nil, err
	}
	return a.ser.callFireForget(svc, "modifyGroupName", gcV, gnV, nb)
}

func (a *groupAtom) modifyMemberCardName(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	groupCode := argString(args, 0)
	uid := argString(args, 1)
	cardName := argString(args, 2)
	svc, err := a.groupService()
	if err != nil {
		return nil, err
	}
	gcV, err := a.napi.String(groupCode)
	if err != nil {
		return nil, err
	}
	uidV, err := a.napi.String(uid)
	if err != nil {
		return nil, err
	}
	cnV, err := a.napi.String(cardName)
	if err != nil {
		return nil, err
	}
	return a.ser.callFireForget(svc, "modifyMemberCardName", gcV, uidV, cnV)
}

func (a *groupAtom) modifyMemberRole(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	groupCode := argString(args, 0)
	uid := argString(args, 1)
	role := argInt(args, 2)
	svc, err := a.groupService()
	if err != nil {
		return nil, err
	}
	gcV, err := a.napi.String(groupCode)
	if err != nil {
		return nil, err
	}
	uidV, err := a.napi.String(uid)
	if err != nil {
		return nil, err
	}
	rv, err := a.napi.Int32(int32(role))
	if err != nil {
		return nil, err
	}
	return a.ser.callFireForget(svc, "modifyMemberRole", gcV, uidV, rv)
}

func (a *groupAtom) quitGroup(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	groupCode := argString(args, 0)
	svc, err := a.groupService()
	if err != nil {
		return nil, err
	}
	gcV, err := a.napi.String(groupCode)
	if err != nil {
		return nil, err
	}
	return a.ser.callAndSer(svc, "quitGroup", gcV)
}

func (a *groupAtom) destroyGroup(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	groupCode := argString(args, 0)
	svc, err := a.groupService()
	if err != nil {
		return nil, err
	}
	gcV, err := a.napi.String(groupCode)
	if err != nil {
		return nil, err
	}
	return a.ser.callAndSer(svc, "destroyGroup", gcV)
}

// --- group honor (HTTP) ------------------------------------------------------

func (a *groupAtom) groupHonorList(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	groupCode := argString(args, 0)
	numeric := argInt(args, 1)
	uin := argString(args, 2)
	path, listKey := a.honorPath(numeric, groupCode)
	if path == "" {
		return map[string]any{"list": []any{}}, nil
	}
	cookie, bkn, err := a.honorCookies(uin)
	if err != nil || cookie == "" {
		return map[string]any{"list": []any{}}, nil
	}
	body, err := a.honorFetch(path, bkn, cookie)
	if err != nil {
		return map[string]any{"list": []any{}}, nil
	}
	return map[string]any{"list": a.honorParse(body, listKey)}, nil
}

func (a *groupAtom) honorPath(numeric int, groupCode string) (string, string) {
	gc := url.QueryEscape(groupCode)
	switch numeric {
	case 1:
		return "/cgi-bin/qunapp/honor_talkative?gc=" + gc + "&num=3000", "talkative_list"
	case 2, 3:
		return "/cgi-bin/qunapp/honor_continuous?gc=" + gc + "&num=3000&continuous_type=" + strconv.Itoa(numeric), "continuous_list"
	case 6:
		return "/cgi-bin/qunapp/honor_emotion?gc=" + gc + "&num=3000", "emotion_list"
	}
	return "", ""
}

// honorCookies builds the qun.qq.com cookie + bkn the honor endpoint requires:
// client key → ptlogin2 jump (skey + jump uin) → tip-off pskey.
func (a *groupAtom) honorCookies(uin string) (string, string, error) {
	if uin == "" {
		uin = a.selfUinGlobal()
	}
	if uin == "" {
		return "", "", fmt.Errorf("no uin")
	}
	m := &miscAtom{napi: a.napi}
	clientKey, err := m.qzoneClientKeySync()
	if err != nil {
		return "", "", err
	}
	ck, _ := clientKey.(string)
	if ck == "" {
		return "", "", fmt.Errorf("no client key")
	}
	path := "/jump?ptlang=1033&clientuin=" + m.encodeURIComponent(uin) +
		"&clientkey=" + m.encodeURIComponent(ck) +
		"&u1=" + m.encodeURIComponent("https://qun.qq.com/"+uin+"/infocenter") +
		"&keyindex=19"
	skey, jumpUin, err := a.ptloginJump(path)
	if err != nil {
		return "", "", err
	}
	pskey := ""
	if pv, err := m.qzonePSkeySync("qun.qq.com"); err == nil {
		pskey, _ = pv.(string)
	}
	u := jumpUin
	if u == "" {
		u = "o0" + uin
	}
	parts := []string{"uin=" + u, "p_uin=" + u}
	if skey != "" {
		parts = append(parts, "skey="+skey)
	}
	if pskey != "" {
		parts = append(parts, "p_skey="+pskey)
	}
	var hash int32 = 5381
	for i := 0; i < len(skey); i++ {
		hash = hash + ((hash << 5) + int32(skey[i]))
	}
	return strings.Join(parts, "; "), strconv.Itoa(int(hash & 0x7fffffff)), nil
}

// ptloginJump follows the ssl.ptlogin2.qq.com jump and pulls skey + jump uin from
// the Set-Cookie headers (the same regexes goq ran).
func (a *groupAtom) ptloginJump(path string) (string, string, error) {
	client := &http.Client{Timeout: 8 * time.Second}
	req, err := http.NewRequest("GET", "https://ssl.ptlogin2.qq.com"+path, nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0")
	resp, err := client.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	skey, jumpUin := "", ""
	for _, c := range resp.Header.Values("Set-Cookie") {
		if skey == "" {
			skey = cookieValue(c, "skey")
		}
		if jumpUin == "" {
			jumpUin = cookieValue(c, "uin")
		}
	}
	return skey, jumpUin, nil
}

func (a *groupAtom) honorFetch(path, bkn, cookie string) ([]byte, error) {
	client := &http.Client{Timeout: 5 * time.Second}
	req, err := http.NewRequest("GET", "https://qun.qq.com"+path+"&bkn="+bkn, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0")
	req.Header.Set("Cookie", cookie)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return io.ReadAll(io.LimitReader(resp.Body, 1<<20))
}

func (a *groupAtom) honorParse(body []byte, listKey string) []any {
	var j struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &j); err != nil {
		return []any{}
	}
	var list []map[string]any
	if raw, ok := j.Data[listKey]; ok {
		_ = json.Unmarshal(raw, &list)
	}
	out := make([]any, 0, len(list))
	for _, e := range list {
		out = append(out, map[string]any{
			"uin":    a.toInt(e["uin"]),
			"name":   a.orStr(e["nick"], e["name"]),
			"avatar": a.toStr(e["avatar"]),
			"desc":   a.orStr(e["desc"], e["day_count"]),
		})
	}
	return out
}

// --- group files -------------------------------------------------------------

func (a *groupAtom) groupFileList(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	groupCode := argString(args, 0)
	folderId := argString(args, 1)
	startIndex := argInt(args, 2)
	key := fmt.Sprintf("file:%s:%s:%d", groupCode, folderId, startIndex)
	if v := asyncCache(&a.gcache, &a.fillInFlight, key, func() any { return a.groupFileSync(groupCode, folderId, startIndex) }); v != nil {
		return v, nil
	}
	return map[string]any{"err": "pending"}, nil
}

func (a *groupAtom) groupFileSync(groupCode, folderId string, startIndex int) any {
	rm, err := a.richMedia()
	if err != nil {
		return nil
	}
	defer release(rm)
	if err := a.ser.hasMethod(rm, "getGroupFileList"); err != nil {
		return nil
	}
	m, err := a.msgService()
	if err != nil {
		return nil
	}
	if err := a.ser.hasMethod(m, "addKernelMsgListener"); err != nil {
		return nil
	}
	ch, cleanup, err := a.tempListener(m, "addKernelMsgListener", "removeKernelMsgListener", "onGroupFileInfoUpdate")
	if err != nil {
		return nil
	}
	defer cleanup()
	paramsV, err := a.groupFileParams(folderId, startIndex)
	if err != nil {
		return nil
	}
	defer release(paramsV)
	gcV, err := a.napi.String(groupCode)
	if err != nil {
		return nil
	}
	defer release(gcV)
	if rr, err := a.napi.CallMethod(rm, "getGroupFileList", gcV, paramsV); err != nil {
		return nil
	} else {
		release(rr)
	}
	select {
	case ev := <-ch:
		return a.groupFileReply(ev)
	case <-time.After(listenerWait):
		return nil
	}
}

func (a *groupAtom) groupFileParams(folderId string, startIndex int) (NapiValue, error) {
	obj, err := a.napi.Object()
	if err != nil {
		return 0, err
	}
	if err := a.ser.setInt(obj, "sortType", 1); err != nil {
		return 0, err
	}
	if err := a.ser.setInt(obj, "fileCount", 100); err != nil {
		return 0, err
	}
	if err := a.ser.setInt(obj, "startIndex", startIndex); err != nil {
		return 0, err
	}
	if err := a.ser.setInt(obj, "sortOrder", 2); err != nil {
		return 0, err
	}
	if err := a.ser.setInt(obj, "showOnlinedocFolder", 0); err != nil {
		return 0, err
	}
	if folderId != "" && folderId != "/" {
		if err := a.ser.setStr(obj, "folderId", folderId); err != nil {
			return 0, err
		}
	}
	return obj, nil
}

func (a *groupAtom) groupFileReply(ev *CallbackEvent) any {
	empty := map[string]any{"files": []any{}, "folders": []any{}}
	if ev == nil || len(ev.Args) == 0 {
		return empty
	}
	fiV, err := a.napi.argToValue(ev.Args[0])
	if err != nil {
		return empty
	}
	defer release(fiV)
	fi, err := a.ser.serValue(fiV, 0, map[uintptr]bool{})
	if err != nil {
		return empty
	}
	fiMap, _ := fi.(map[string]any)
	if fiMap == nil {
		return empty
	}
	items, _ := fiMap["item"].([]any)
	var files, folders []any
	for _, e := range items {
		it, _ := e.(map[string]any)
		if it == nil {
			continue
		}
		if f, ok := it["fileInfo"].(map[string]any); ok {
			files = append(files, map[string]any{
				"file_id":        a.toStr(f["fileId"]),
				"file_name":      a.toStr(f["fileName"]),
				"busid":          a.toInt(f["busId"]),
				"file_size":      a.toInt(f["fileSize"]),
				"upload_time":    a.toInt(f["uploadTime"]),
				"dead_time":      a.toInt(f["deadTime"]),
				"modify_time":    a.toInt(f["modifyTime"]),
				"download_times": a.toInt(f["downloadTimes"]),
				"uploader":       a.toInt(f["uploaderUin"]),
				"uploader_name":  a.toStr(f["uploaderName"]),
			})
		} else if d, ok := it["folderInfo"].(map[string]any); ok {
			folders = append(folders, map[string]any{
				"folder_id":        a.toStr(d["folderId"]),
				"folder_name":      a.toStr(d["folderName"]),
				"create_time":      a.toInt(d["createTime"]),
				"creator":          a.toInt(d["createUin"]),
				"create_name":      a.toStr(d["creatorName"]),
				"total_file_count": a.toInt(d["totalFileCount"]),
			})
		}
	}
	return map[string]any{
		"files":     files,
		"folders":   folders,
		"isEnd":     a.toBool(fiMap["isEnd"]),
		"nextIndex": a.toInt(fiMap["nextIndex"]),
	}
}

// groupFileCreateFolder and groupFileMove answer directly (no listener).
func (a *groupAtom) groupFileCreateFolder(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	groupCode := argString(args, 0)
	folderName := argString(args, 1)
	rm, err := a.richMedia()
	if err != nil {
		return nil, fmt.Errorf("createGroupFolder unavailable")
	}
	if err := a.ser.hasMethod(rm, "createGroupFolder"); err != nil {
		return nil, fmt.Errorf("createGroupFolder unavailable")
	}
	gcV, err := a.napi.String(groupCode)
	if err != nil {
		return nil, err
	}
	fnV, err := a.napi.String(folderName)
	if err != nil {
		return nil, err
	}
	return a.ser.callFireForget(rm, "createGroupFolder", gcV, fnV)
}

func (a *groupAtom) createFolderReply(v NapiValue) any {
	out := map[string]any{"retCode": 0, "retMsg": "", "folderId": "", "folderName": ""}
	m, err := a.ser.serValue(v, 0, map[uintptr]bool{})
	if err != nil {
		m = map[string]any{}
	}
	obj, _ := m.(map[string]any)
	if obj == nil {
		obj = map[string]any{}
	}
	g, _ := obj["resultWithGroupItem"].(map[string]any)
	if g == nil {
		g = obj
	}
	if r, ok := g["result"].(map[string]any); ok {
		out["retCode"] = a.toInt(r["retCode"])
		out["retMsg"] = a.toStr(r["retMsg"])
	}
	items, _ := g["groupItem"].([]any)
	for _, e := range items {
		it, _ := e.(map[string]any)
		if it == nil {
			continue
		}
		fi, _ := it["folderInfo"].(map[string]any)
		if fi == nil {
			fi = it
		}
		if a.toStr(fi["folderId"]) != "" || a.toStr(fi["folderName"]) != "" {
			out["folderId"] = a.toStr(fi["folderId"])
			out["folderName"] = a.toStr(fi["folderName"])
			break
		}
	}
	return out
}

func (a *groupAtom) groupFileMove(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	groupCode := argString(args, 0)
	busIds := argArray(args, 1)
	fileIds := argArray(args, 2)
	currentDir := argString(args, 3)
	targetDir := argString(args, 4)
	rm, err := a.richMedia()
	if err != nil {
		return nil, fmt.Errorf("moveGroupFile unavailable")
	}
	if err := a.ser.hasMethod(rm, "moveGroupFile"); err != nil {
		return nil, fmt.Errorf("moveGroupFile unavailable")
	}
	busV, err := a.intArray(busIds)
	if err != nil {
		return nil, err
	}
	filesV, err := a.anyStrArray(fileIds)
	if err != nil {
		return nil, err
	}
	gcV, err := a.napi.String(groupCode)
	if err != nil {
		return nil, err
	}
	cdV, err := a.napi.String(a.orDefault(currentDir, "/"))
	if err != nil {
		return nil, err
	}
	tdV, err := a.napi.String(a.orDefault(targetDir, "/"))
	if err != nil {
		return nil, err
	}
	return a.ser.callFireForget(rm, "moveGroupFile", gcV, busV, filesV, cdV, tdV)
}

func (a *groupAtom) moveReply(v NapiValue) any {
	m, err := a.ser.serValue(v, 0, map[uintptr]bool{})
	if err != nil {
		m = map[string]any{}
	}
	obj, _ := m.(map[string]any)
	if obj == nil {
		obj = map[string]any{}
	}
	mr, _ := obj["moveGroupFileResult"].(map[string]any)
	var r map[string]any
	if mr != nil {
		r, _ = mr["result"].(map[string]any)
	}
	if r == nil {
		r, _ = obj["result"].(map[string]any)
	}
	if r == nil {
		r = map[string]any{}
	}
	code := a.toInt(r["retCode"])
	if _, ok := r["retCode"]; !ok || r["retCode"] == nil {
		code = -1
	}
	return map[string]any{"retCode": code, "retMsg": a.toStr(r["retMsg"])}
}

// --- helpers ---------------------------------------------------------------

// jsEncodeURI reproduces JS encodeURI (escape all but the RFC3986 unreserved
// set plus the reserved characters encodeURI leaves intact).
func (a *groupAtom) jsEncodeURI(s string) string {
	const hex = "0123456789ABCDEF"
	const reserved = ";,/?:@&=+$-_.!~*'()#"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
			strings.IndexByte(reserved, c) >= 0 {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&0xf])
	}
	return b.String()
}

// qunPSkey reads the qun.qq.com scoped pskey via the miscAtom qzonePSkeySync.
func (a *groupAtom) qunPSkey() (string, error) {
	m := &miscAtom{napi: a.napi}
	v, err := m.qzonePSkeySync("qun.qq.com")
	if err != nil {
		return "", err
	}
	s, _ := v.(string)
	return s, nil
}

// cookieValue pulls one name=value token from a Set-Cookie header string.
func cookieValue(c, name string) string {
	prefix := name + "="
	c = strings.TrimSpace(c)
	if !strings.HasPrefix(c, prefix) {
		return ""
	}
	v := c[len(prefix):]
	if i := strings.IndexByte(v, ';'); i >= 0 {
		v = v[:i]
	}
	return v
}
