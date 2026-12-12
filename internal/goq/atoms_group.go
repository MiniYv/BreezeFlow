package main

// atoms_group.go — the "group" family migrated from bridge.js (19 atoms).
//
// Every atom reproduces the bridge.js closure one-for-one: the argument shape,
// the group-service lookup, the temporary-listener callback for the list/detail/
// bulletin calls, and the return JSON. Serialization reuses the msgAtom ser
// walker (serValue/jsStringify/objKeys/goToJS/callAndSer), because goq cannot
// reach the bridge.js closure. honorCookies (groupHonorList) reuses the miscAtom
// client-key/pskey helpers and does the ptlogin2 + qun.qq.com HTTP over Go's
// net/http, since the injected process has no bridge.js https closure.

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// groupAtom carries the deps every group atom needs. ser reuses the message
// family's serializer and type probes (they only need the shared engine).
type groupAtom struct {
	napi *Engine
	ser  *msgAtom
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

// --- service objects (the same chains bridge.js used) ------------------------

func (a *groupAtom) sess() (NapiValue, error) {
	return a.napi.LiveSession()
}

func (a *groupAtom) groupService() (NapiValue, error) {
	s, err := a.sess()
	if err != nil {
		return 0, fmt.Errorf("group service not ready")
	}
	svc, err := a.napi.CallMethod(s, "getGroupService")
	if err != nil || svc == 0 {
		return 0, fmt.Errorf("group service not ready")
	}
	return svc, nil
}

// msgService prefers the live getMsgService() instance (only the fresh one
// accepts a listener) with the captured __bf_msgs as fallback.
func (a *groupAtom) msgService() (NapiValue, error) {
	if s, err := a.sess(); err == nil {
		if m, merr := a.napi.CallMethod(s, "getMsgService"); merr == nil && m != 0 {
			return m, nil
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
	return svc, nil
}

func (a *groupAtom) selfUinGlobal() string {
	g, err := a.napi.GetGlobal()
	if err != nil {
		return ""
	}
	v, err := a.napi.GetNamedProperty(g, "__bf_selfUin")
	if err != nil {
		return ""
	}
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

// orStr returns the first non-empty coercion, matching bridge.js's `a || b || ”`.
func (a *groupAtom) orStr(vals ...any) string {
	for _, v := range vals {
		if s := a.toStr(v); s != "" {
			return s
		}
	}
	return ""
}

// orDefault mirrors bridge.js's `s || d` for string args that default to a
// non-empty value (the file-move dirs default to "/").
func (a *groupAtom) orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// awaitIfPromise resolves a promise if needed and returns the value unchanged.
func (a *groupAtom) awaitIfPromise(v NapiValue) (NapiValue, error) {
	if a.ser.isPromise(v) {
		return a.napi.AwaitPromise(v)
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

// --- temporary-listener pattern (bridge.js add/remove + setTimeout) ----------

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
		cleanup()
		return nil, nil, err
	}
	if err := a.napi.SetNamedProperty(listener, cbMethod, cb); err != nil {
		cleanup()
		return nil, nil, err
	}
	lidV, err := a.napi.CallMethod(svc, addMethod, listener)
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	lid, _ := a.napi.ReadInt32(lidV)
	cleanup = func() {
		br.hub.unregister(cbID)
		if lidArg, e := a.napi.Int32(lid); e == nil {
			_, _ = a.napi.CallMethod(svc, removeMethod, lidArg)
		}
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
	svc, err := a.groupService()
	if err != nil {
		return nil, err
	}
	ch, cleanup, err := a.tempListener(svc, "addKernelGroupListener", "removeKernelGroupListener", "onGroupListUpdate")
	if err != nil {
		return nil, err
	}
	defer cleanup()
	fb, err := a.ser.jsBool(force)
	if err != nil {
		return nil, err
	}
	if _, err := a.napi.CallMethod(svc, "getGroupList", fb); err != nil {
		return map[string]any{"groups": []any{}, "err": err.Error()}, nil
	}
	select {
	case ev := <-ch:
		return a.groupListReply(ev), nil
	case <-time.After(4 * time.Second):
		return map[string]any{"groups": []any{}, "err": "timeout"}, nil
	}
}

func (a *groupAtom) groupListReply(ev *CallbackEvent) any {
	if ev == nil || len(ev.Args) < 2 {
		return map[string]any{"groups": []any{}}
	}
	listV, err := a.napi.argToValue(ev.Args[1])
	if err != nil {
		return map[string]any{"groups": []any{}}
	}
	list, err := a.ser.serValue(listV, 0, map[uintptr]bool{})
	if err != nil {
		return map[string]any{"groups": []any{}}
	}
	arr, _ := list.([]any)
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

func (a *groupAtom) groupMembers(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	groupCode := argString(args, 0)
	force := a.argBool(args, 1)
	svc, err := a.groupService()
	if err != nil {
		return nil, err
	}
	gcV, err := a.napi.String(groupCode)
	if err != nil {
		return nil, err
	}
	fb, err := a.ser.jsBool(force)
	if err != nil {
		return nil, err
	}
	r, err := a.napi.CallMethod(svc, "getAllMemberList", gcV, fb)
	if err != nil {
		return nil, err
	}
	v, err := a.awaitIfPromise(r)
	if err != nil {
		return nil, err
	}
	return a.memberListReply(v), nil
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
	svc, err := a.groupService()
	if err != nil {
		return nil, err
	}
	ch, cleanup, err := a.tempListener(svc, "addKernelGroupListener", "removeKernelGroupListener", "onGroupDetailInfoChange")
	if err != nil {
		return nil, err
	}
	defer cleanup()
	gcV, err := a.napi.String(groupCode)
	if err != nil {
		return nil, err
	}
	twoV, err := a.napi.Int32(2)
	if err != nil {
		return nil, err
	}
	if _, err := a.napi.CallMethod(svc, "getGroupDetailInfo", gcV, twoV); err != nil {
		return map[string]any{"detail": nil, "err": err.Error()}, nil
	}
	select {
	case ev := <-ch:
		if ev == nil || len(ev.Args) == 0 {
			return map[string]any{"detail": nil}, nil
		}
		infoV, err := a.napi.argToValue(ev.Args[0])
		if err != nil {
			return map[string]any{"detail": nil}, nil
		}
		detail, err := a.ser.serValue(infoV, 0, map[uintptr]bool{})
		if err != nil {
			return map[string]any{"detail": nil}, nil
		}
		return map[string]any{"detail": detail}, nil
	case <-time.After(4 * time.Second):
		return map[string]any{"detail": nil, "err": "timeout"}, nil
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
	svc, err := a.groupService()
	if err != nil {
		return nil, err
	}
	if err := a.ser.hasMethod(svc, "getGroupRemainAtTimes"); err != nil {
		return nil, fmt.Errorf("getGroupRemainAtTimes unavailable")
	}
	gcV, err := a.napi.String(groupCode)
	if err != nil {
		return nil, err
	}
	r, err := a.napi.CallMethod(svc, "getGroupRemainAtTimes", gcV)
	if err != nil {
		return nil, err
	}
	v, err := a.awaitIfPromise(r)
	if err != nil {
		return nil, err
	}
	return a.remainReply(v), nil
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
	psKey, err := a.qunPSkey()
	if err != nil {
		return map[string]any{"feeds": []any{}, "err": "pskey unavailable"}, nil
	}
	svc, err := a.groupService()
	if err != nil {
		return nil, err
	}
	if err := a.ser.hasMethod(svc, "getGroupBulletinList"); err != nil {
		return map[string]any{"feeds": []any{}, "err": "getGroupBulletinList unavailable"}, nil
	}
	ch, cleanup, err := a.tempListener(svc, "addKernelGroupListener", "removeKernelGroupListener", "onGetGroupBulletinListResult")
	if err != nil {
		return nil, err
	}
	defer cleanup()
	paramsV, err := a.bulletinParams()
	if err != nil {
		return map[string]any{"feeds": []any{}, "err": err.Error()}, nil
	}
	gcV, err := a.napi.String(groupCode)
	if err != nil {
		return nil, err
	}
	psV, err := a.napi.String(psKey)
	if err != nil {
		return nil, err
	}
	emptyV, err := a.napi.String("")
	if err != nil {
		return nil, err
	}
	if _, err := a.napi.CallMethod(svc, "getGroupBulletinList", gcV, psV, emptyV, paramsV); err != nil {
		return map[string]any{"feeds": []any{}, "err": err.Error()}, nil
	}
	select {
	case ev := <-ch:
		return a.bulletinReply(ev), nil
	case <-time.After(4 * time.Second):
		return map[string]any{"feeds": []any{}, "err": "timeout"}, nil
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

// publishGroupBulletin sends one notice. Text-only for now; an image upload
// (uploadGroupBulletinPic) is the remaining edge path.
func (a *groupAtom) publishGroupBulletin(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	groupCode := argString(args, 0)
	text := argString(args, 1)
	imagePath := argString(args, 2)
	if imagePath != "" {
		// TODO: uploadGroupBulletinPic then carry picInfo.
		return nil, fmt.Errorf("bulletin image upload not yet migrated")
	}
	psKey, err := a.qunPSkey()
	if err != nil {
		return nil, fmt.Errorf("pskey unavailable")
	}
	svc, err := a.groupService()
	if err != nil {
		return nil, err
	}
	if err := a.ser.hasMethod(svc, "publishGroupBulletin"); err != nil {
		return nil, fmt.Errorf("publishGroupBulletin unavailable")
	}
	picInfo, _ := a.napi.Null()
	dataV, err := a.bulletinData(text, picInfo)
	if err != nil {
		return nil, err
	}
	gcV, err := a.napi.String(groupCode)
	if err != nil {
		return nil, err
	}
	psV, err := a.napi.String(psKey)
	if err != nil {
		return nil, err
	}
	r, err := a.napi.CallMethod(svc, "publishGroupBulletin", gcV, psV, dataV)
	if err != nil {
		return nil, err
	}
	v, err := a.awaitIfPromise(r)
	if err != nil {
		return nil, err
	}
	m, err := a.ser.serValue(v, 0, map[uintptr]bool{})
	if err != nil {
		m = map[string]any{}
	}
	obj, _ := m.(map[string]any)
	if obj == nil {
		obj = map[string]any{}
	}
	return map[string]any{"result": a.toInt(obj["result"]), "errMsg": a.toStr(obj["errMsg"])}, nil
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
	listV, err := a.shutUpItems(items)
	if err != nil {
		return nil, err
	}
	gcV, err := a.napi.String(groupCode)
	if err != nil {
		return nil, err
	}
	return a.ser.callAndSer(svc, "setMemberShutUp", gcV, listV)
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
			return 0, err
		}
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
	return a.ser.callAndSer(svc, "modifyGroupName", gcV, gnV, nb)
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
	return a.ser.callAndSer(svc, "modifyMemberCardName", gcV, uidV, cnV)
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
	return a.ser.callAndSer(svc, "modifyMemberRole", gcV, uidV, rv)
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
	clientKey, err := m.qzoneClientKey(nil)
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
	raw, _ := json.Marshal([]any{"qun.qq.com"})
	pskey := ""
	if pv, err := m.qzonePSkey(raw); err == nil {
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
// the Set-Cookie headers (the same regexes bridge.js ran).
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
	rm, err := a.richMedia()
	if err != nil {
		return map[string]any{"err": "rich media service unavailable"}, nil
	}
	if err := a.ser.hasMethod(rm, "getGroupFileList"); err != nil {
		return map[string]any{"err": "rich media service unavailable"}, nil
	}
	m, err := a.msgService()
	if err != nil {
		return map[string]any{"err": "msg service unavailable"}, nil
	}
	if err := a.ser.hasMethod(m, "addKernelMsgListener"); err != nil {
		return map[string]any{"err": "msg service unavailable"}, nil
	}
	ch, cleanup, err := a.tempListener(m, "addKernelMsgListener", "removeKernelMsgListener", "onGroupFileInfoUpdate")
	if err != nil {
		return nil, err
	}
	defer cleanup()
	paramsV, err := a.groupFileParams(folderId, startIndex)
	if err != nil {
		return map[string]any{"err": err.Error()}, nil
	}
	gcV, err := a.napi.String(groupCode)
	if err != nil {
		return nil, err
	}
	if _, err := a.napi.CallMethod(rm, "getGroupFileList", gcV, paramsV); err != nil {
		return map[string]any{"err": err.Error()}, nil
	}
	select {
	case ev := <-ch:
		return a.groupFileReply(ev), nil
	case <-time.After(4 * time.Second):
		return map[string]any{"err": "timeout"}, nil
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
	r, err := a.napi.CallMethod(rm, "createGroupFolder", gcV, fnV)
	if err != nil {
		return nil, err
	}
	v, err := a.awaitIfPromise(r)
	if err != nil {
		return nil, err
	}
	return a.createFolderReply(v), nil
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
	r, err := a.napi.CallMethod(rm, "moveGroupFile", gcV, busV, filesV, cdV, tdV)
	if err != nil {
		return nil, err
	}
	v, err := a.awaitIfPromise(r)
	if err != nil {
		return nil, err
	}
	return a.moveReply(v), nil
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

// qunPSkey reads the qun.qq.com scoped pskey via the miscAtom qzonePSkey atom.
func (a *groupAtom) qunPSkey() (string, error) {
	m := &miscAtom{napi: a.napi}
	raw, _ := json.Marshal([]any{"qun.qq.com"})
	v, err := m.qzonePSkey(raw)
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
