package main

// atoms_group.go — the "group" family migrated to goq (20 atoms).
//
// Every atom reproduces the goq closure one-for-one: the argument shape,
// the group-service lookup, the temporary-listener callback for the list/detail/
// bulletin calls, and the return JSON. Serialization reuses the msgAtom ser
// walker (serValue/jsStringify/objKeys/goToJS/callAndSer), because goq cannot
// reach the goq closure. honorCookies (groupHonorList) reuses the miscAtom
// client-key/pskey helpers and does the ptlogin2 + qun.qq.com HTTP over Go's
// net/http, since the injected process has no goq https closure.

import (
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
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
	// gdetailCache holds background-filled group detail fields; one sequential
	// worker keeps native detail calls off the hot path.
	gdetailCache    sync.Map
	gdetailMiss     sync.Map
	gdetailInFlight sync.Map
	gdetailQueue    chan gdetailJob
	gdetailOnce     sync.Once
	gbatchQueue     chan []string
	gbatchInFlight  sync.Map
	gbatchOnce      sync.Once
}

type gdetailJob struct {
	code string
}

type gdetailEntry struct {
	value map[string]any
	exp   int64
}

// groupListCacheInvalidate drops the cached group list when a group notify
// arrives; the group listener calls it so the next get_group_list is fresh.
var groupListCacheInvalidate func()

// groupMemberCacheInvalidate drops one group's member cache when a member
// add/leave notify arrives; the group listener calls it with the group code.
var groupMemberCacheInvalidate func(groupCode string)

// registerGroup wires the group family into the action table. boot.go calls it
// once; keeping the wiring here means this file never edits boot.go.
func registerGroup(actions map[string]Action, eng *Engine, ctx *BootCtx) {
	a := &groupAtom{napi: eng, ser: &msgAtom{napi: eng}}
	groupListCacheInvalidate = a.invalidateGroupList
	groupMemberCacheInvalidate = a.invalidateGroupMembers
	actions["groupList"] = a.groupList
	actions["groupMembers"] = a.groupMembers
	actions["groupMemberInfo"] = a.groupMemberInfo
	actions["groupMemberFast"] = a.groupMemberFast
	actions["groupDetailInfo"] = a.groupDetailInfo
	actions["groupDetails"] = a.groupDetails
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
	actions["groupHonorAll"] = a.groupHonorAll
	actions["groupFileList"] = a.groupFileList
	actions["groupFileCreateFolder"] = a.groupFileCreateFolder
	actions["groupFileMove"] = a.groupFileMove
	actions["groupFileUrl"] = a.groupFileUrl
	actions["privateFileUrl"] = a.privateFileUrl
	actions["groupFileInvalidate"] = a.groupFileInvalidate
	actions["groupFileUploadInit"] = a.groupFileUploadInit
	actions["privateFileUploadInit"] = a.privateFileUploadInit
	actions["uploadRMFile"] = a.uploadRMFile
	actions["uploadFileViaSend"] = a.uploadFileViaSend
}

// invalidateGroupList drops the cached group list (groups:*) so the next
// get_group_list re-fetches after a join/leave/notify.
func (a *groupAtom) invalidateGroupList() {
	a.dropCachePrefix("groups:")
}

// invalidateGroupMembers drops one group's member base and per-member info
// caches so the next get_group_member_list re-fetches after a member change.
func (a *groupAtom) invalidateGroupMembers(groupCode string) {
	if groupCode == "" {
		return
	}
	a.gcache.Delete("mb:" + groupCode)
	a.dropCachePrefix("mi:" + groupCode + ":")
}

// dropCachePrefix deletes every gcache key with the given prefix.
func (a *groupAtom) dropCachePrefix(prefix string) {
	keys := []string{}
	a.gcache.Range(func(k, _ any) bool {
		if ks, ok := k.(string); ok && strings.HasPrefix(ks, prefix) {
			keys = append(keys, ks)
		}
		return true
	})
	for _, k := range keys {
		a.gcache.Delete(k)
	}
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
	case uint64:
		return int(x)
	case uint32:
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
	if len(ss) == 0 {
		return a.napi.Array(0)
	}
	// One JS JSON.parse builds the array instead of 2 bridge submits per uid.
	return a.ser.goToJS(append([]string(nil), ss...))
}

func (a *groupAtom) anyStrArray(items []any) (NapiValue, error) {
	if len(items) == 0 {
		return a.napi.Array(0)
	}
	ss := make([]string, len(items))
	for i, e := range items {
		ss[i] = a.toStr(e)
	}
	return a.ser.goToJS(ss)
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
		diagLog(fmt.Sprintf("tempListener %s no bridge", cbMethod))
		return nil, nil, ErrNoBridge
	}
	// Service tag/kind tell a shell service (null impl) from a wired one; a
	// shell's add method throws while its method property still looks callable.
	diagLog(fmt.Sprintf("tempListener %s enter svc=%d svcTag=%q methodKind=%q", cbMethod, uintptr(svc), a.ser.jsTag(svc), a.propKind(svc, addMethod)))
	cbID, ch := br.hub.register()
	diagLog(fmt.Sprintf("tempListener %s cbID=%d", cbMethod, cbID))
	cleanup := func() {
		br.hub.unregister(cbID)
	}
	t0 := time.Now()
	cb, err := a.napi.CreateFunction(cbMethod, int32(cbID))
	if err != nil {
		diagLog(fmt.Sprintf("tempListener %s CreateFunction err=%v cost=%dms", cbMethod, err, time.Since(t0).Milliseconds()))
		cleanup()
		return nil, nil, err
	}
	diagLog(fmt.Sprintf("tempListener %s CreateFunction ok cb=%d cost=%dms", cbMethod, uintptr(cb), time.Since(t0).Milliseconds()))
	// QQ's listener dispatch breaks on a bare native napi function object;
	// wrap it in an ordinary JS function that forwards to the native callback.
	if wrapped, werr := wrapNativeCallback(a.napi, cb); werr == nil && wrapped != 0 {
		release(cb)
		cb = wrapped
		diagLog(fmt.Sprintf("tempListener %s wrapped callback=%d", cbMethod, uintptr(cb)))
	} else {
		release(wrapped)
		diagLog(fmt.Sprintf("tempListener %s wrap callback failed err=%v", cbMethod, werr))
	}
	t0 = time.Now()
	listener, err := a.napi.Object()
	if err != nil {
		diagLog(fmt.Sprintf("tempListener %s Object err=%v cost=%dms", cbMethod, err, time.Since(t0).Milliseconds()))
		release(cb)
		cleanup()
		return nil, nil, err
	}
	diagLog(fmt.Sprintf("tempListener %s Object ok listener=%d cost=%dms", cbMethod, uintptr(listener), time.Since(t0).Milliseconds()))
	t0 = time.Now()
	if err := a.napi.SetNamedProperty(listener, cbMethod, cb); err != nil {
		diagLog(fmt.Sprintf("tempListener %s SetNamedProperty err=%v cost=%dms", cbMethod, err, time.Since(t0).Milliseconds()))
		release(listener)
		release(cb)
		cleanup()
		return nil, nil, err
	}
	// Verify the argument really carries a callable callback so a TypeError from
	// the service can be attributed to the service, not to a bad listener object.
	if pv, perr := a.napi.GetNamedProperty(listener, cbMethod); perr != nil {
		diagLog(fmt.Sprintf("tempListener %s listener prop read err=%v", cbMethod, perr))
	} else {
		diagLog(fmt.Sprintf("tempListener %s listenerTag=%q propKind=%q", cbMethod, a.ser.jsTag(listener), a.ser.jsTag(pv)))
		release(pv)
	}
	diagLog(fmt.Sprintf("tempListener %s SetNamedProperty ok cost=%dms calling %s", cbMethod, time.Since(t0).Milliseconds(), addMethod))
	t0 = time.Now()
	lidV, err := a.napi.CallMethod(svc, addMethod, listener)
	if err != nil {
		diagLog(fmt.Sprintf("tempListener %s %s err=%v cost=%dms", cbMethod, addMethod, err, time.Since(t0).Milliseconds()))
		release(listener)
		release(cb)
		cleanup()
		return nil, nil, err
	}
	// Linux QQ 3.2.x's addKernelGroupListener answers the listener id as a JS String,
	// not an int32; keep both the numeric and string forms so remove receives
	// the same type.
	lid, lidErr := a.napi.ReadInt32(lidV)
	lidStr := ""
	lidIsStr := false
	if lidErr != nil {
		if s, serr := a.napi.ReadString(lidV); serr == nil {
			lidStr = s
			lidIsStr = true
		}
	}
	diagLog(fmt.Sprintf("tempListener %s %s ok lidV=%d lid=%d lidStr=%q lidErr=%v cost=%dms", cbMethod, addMethod, uintptr(lidV), lid, lidStr, lidErr, time.Since(t0).Milliseconds()))
	release(lidV) // the id is read; the ref is no longer needed
	// Hold cb/listener refs until cleanup: releasing them here can let QQ GC the
	// listener before the callback fires (the service may not hold a strong ref),
	// which both drops the callback (empty data) and leaves a dangling listener
	// ref in the service (crash on the next add/remove).
	cleanup = func() {
		br.hub.unregister(cbID)
		var rmErr error
		var lidArg NapiValue
		var e error
		if lidIsStr {
			lidArg, e = a.napi.String(lidStr)
		} else {
			lidArg, e = a.napi.Int32(lid)
		}
		if e == nil {
			if res, e2 := a.napi.CallMethod(svc, removeMethod, lidArg); e2 == nil {
				release(res)
			} else {
				rmErr = e2
			}
			release(lidArg)
		} else {
			rmErr = e
		}
		diagLog(fmt.Sprintf("tempListener %s cleanup lid=%d lidStr=%q removeErr=%v", cbMethod, lid, lidStr, rmErr))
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
	diagLog(fmt.Sprintf("groupList enter force=%v key=%s", force, key))
	if v := asyncCache(&a.gcache, &a.fillInFlight, key, func() any {
		res := a.groupListSync(force)
		a.prefetchGroupDetailCodes(res)
		return res
	}); v != nil {
		a.prefetchGroupDetailCodes(v)
		return v, nil
	}
	return map[string]any{"groups": []any{}}, nil
}

// prefetchGroupDetailCodes schedules background detail fills for listed groups.
func (a *groupAtom) prefetchGroupDetailCodes(res any) {
	if a == nil || a.napi == nil {
		return
	}
	m, _ := res.(map[string]any)
	arr, _ := m["groups"].([]map[string]any)
	codes := make([]string, 0, len(arr))
	for _, g := range arr {
		if code := a.toStr(g["groupCode"]); code != "" {
			codes = append(codes, code)
		}
	}
	a.scheduleGroupDetails(codes)
}

// scheduleGroupDetails filters unknown codes and starts one batch attempt.
func (a *groupAtom) scheduleGroupDetails(codes []string) {
	now := time.Now().Unix()
	missing := make([]string, 0, len(codes))
	for _, code := range codes {
		if code == "" {
			continue
		}
		if v, ok := a.gdetailCache.Load(code); ok {
			if ent, ok := v.(gdetailEntry); ok && now < ent.exp && groupEntryComplete(ent.value) {
				continue
			}
		}
		missing = append(missing, code)
	}
	if len(missing) > 0 {
		a.enqueueGroupBatch(missing)
	}
}

func (a *groupAtom) enqueueGroupBatch(codes []string) {
	if len(codes) == 0 {
		return
	}
	key := hashKey("gb", codes...)
	if _, loaded := a.gbatchInFlight.LoadOrStore(key, true); loaded {
		return
	}
	a.gbatchOnce.Do(func() {
		a.gbatchQueue = make(chan []string, 32)
		go a.gbatchLoop()
	})
	select {
	case a.gbatchQueue <- codes:
	default:
		a.gbatchInFlight.Delete(key)
	}
}

func (a *groupAtom) gbatchLoop() {
	for codes := range a.gbatchQueue {
		a.runGroupBatch(codes)
	}
}

func (a *groupAtom) scheduleSlowGroupDetails(codes []string) {
	for _, code := range codes {
		a.enqueueGroupDetail(code)
	}
}

func (a *groupAtom) runGroupBatch(codes []string) {
	key := hashKey("gb", codes...)
	defer a.gbatchInFlight.Delete(key)
	if a.napi == nil {
		a.scheduleSlowGroupDetails(codes)
		return
	}
	svc, err := a.groupService()
	if err != nil {
		a.scheduleSlowGroupDetails(codes)
		return
	}
	if err := ensureJSQueue(a.napi); err != nil {
		release(svc)
		a.scheduleSlowGroupDetails(codes)
		return
	}
	g, err := a.napi.GetGlobal()
	if err != nil {
		release(svc)
		a.scheduleSlowGroupDetails(codes)
		return
	}
	fn, err := a.napi.GetNamedProperty(g, "__goqRequestGroupDetails")
	if err != nil || fn == 0 || isNullishValue(a.napi, fn) {
		release(fn)
		release(g)
		release(svc)
		a.scheduleSlowGroupDetails(codes)
		return
	}
	codesV, err := a.ser.goToJS(codes)
	if err != nil {
		release(fn)
		release(g)
		release(svc)
		a.scheduleSlowGroupDetails(codes)
		return
	}
	keyV, err := a.napi.String(key)
	if err != nil {
		release(codesV)
		release(fn)
		release(g)
		release(svc)
		a.scheduleSlowGroupDetails(codes)
		return
	}
	res, cerr := a.napi.CallFunction(g, fn, []NapiValue{svc, codesV, keyV})
	release(res)
	release(codesV)
	release(keyV)
	release(fn)
	release(g)
	release(svc)
	if cerr != nil {
		a.scheduleSlowGroupDetails(codes)
		return
	}
	filled := map[string]bool{}
	deadline := time.Now().Add(groupBatchBudget)
	for time.Now().Before(deadline) {
		if es := readGlobalMapString(a.napi, "__goqGroupErr", key); es != "" {
			diagLog(fmt.Sprintf("groupBatch js err=%s", truncateRunes(es, 160)))
			break
		}
		rs := readGlobalMapString(a.napi, "__goqGroupRes", key)
		if rs == "" {
			time.Sleep(100 * time.Millisecond)
			continue
		}
		var parsed map[string]map[string]any
		if json.Unmarshal([]byte(rs), &parsed) == nil {
			exp := time.Now().Add(groupDetailTTL).Unix()
			for code, val := range parsed {
				if code == "" || val == nil || !groupEntryComplete(val) {
					continue
				}
				a.gdetailCache.Store(code, gdetailEntry{value: val, exp: exp})
				filled[code] = true
			}
		}
		break
	}
	diagLog(fmt.Sprintf("groupBatch requested=%d filled=%d", len(codes), len(filled)))
	var remaining []string
	for _, code := range codes {
		if !filled[code] {
			remaining = append(remaining, code)
		}
	}
	if len(remaining) > 0 {
		a.scheduleSlowGroupDetails(remaining)
	}
}

func (a *groupAtom) groupListSync(force bool) any {
	diagLog(fmt.Sprintf("groupListSync enter force=%v", force))
	// The session probe already fires getGroupList successfully on this build;
	// its onGroupListUpdate lands in the JS queue. Prefer that result over a
	// fresh call on the cached session, which throws status 10.
	if res := a.takeQueueGroupList(); res != nil {
		diagLog("groupListSync using queued probe result")
		return a.normalizeAndName(res)
	}
	if res := takeProbedGroupList(); res != nil {
		diagLog("groupListSync using probed getGroupList return value")
		return a.normalizeAndName(res)
	}
	// Do NOT start ensureGroupListener here: its retry goroutine calls
	// getGroupService every second, which competes with this bridge-heavy
	// lookup and caused bridge timeouts.
	if res := a.groupListFromGroupListForce(); res != nil {
		diagLog("groupListSync using getGroupList(true)")
		return a.normalizeAndName(res)
	}
	if res := a.groupListFromGroupExt(); res != nil {
		diagLog("groupListSync using getGroupExtList")
		return a.normalizeAndName(res)
	}
	if res := a.groupListFromRecent(); res != nil {
		return a.normalizeAndName(res)
	}
	diagLog("groupListSync: no group list source available")
	return map[string]any{"groups": []any{}, "err": "unavailable"}
}

// normalizeAndName converts groups to []map[string]any and fills empty names
// from cached get_group_info details or getGroupAllInfo.
func (a *groupAtom) normalizeAndName(res any) any {
	m, ok := res.(map[string]any)
	if !ok {
		return res
	}
	var gs []map[string]any
	switch arr := m["groups"].(type) {
	case []map[string]any:
		gs = arr
	case []any:
		for _, e := range arr {
			if em, ok := e.(map[string]any); ok {
				gs = append(gs, em)
			}
		}
		m["groups"] = gs
	}
	if len(gs) > 0 {
		a.fillGroupNames(gs)
	}
	return m
}

func (a *groupAtom) fillGroupNames(groups []map[string]any) {
	need := false
	for _, g := range groups {
		if a.toStr(g["groupName"]) == "" {
			need = true
			break
		}
	}
	if !need {
		return
	}
	svc, err := a.groupService()
	if err != nil {
		diagLog(fmt.Sprintf("fillGroupNames groupService err=%v", err))
		return
	}
	defer release(svc)
	fb, err := a.ser.jsBool(false)
	if err != nil {
		return
	}
	defer release(fb)
	for i, g := range groups {
		if a.toStr(g["groupName"]) != "" {
			continue
		}
		code := a.toStr(g["groupCode"])
		if code == "" {
			continue
		}
		if v, ok := a.gcache.Load("gname:" + code); ok {
			if s, _ := v.(string); s != "" {
				g["groupName"] = s
				continue
			}
		}
		if v, ok := a.gcache.Load("detail:" + code); ok {
			if s := groupNameFromAny(v, 0); s != "" {
				a.gcache.Store("gname:"+code, s)
				g["groupName"] = s
				continue
			}
		}
		gcV, err := a.napi.String(code)
		if err != nil {
			continue
		}
		r, cerr := a.napi.CallMethod(svc, "getGroupAllInfo", gcV, fb)
		release(gcV)
		if cerr != nil {
			release(r)
			if i < 2 {
				diagLog(fmt.Sprintf("fillGroupNames getGroupAllInfo %s err=%v", code, cerr))
			}
			continue
		}
		v, werr := awaitIfNeeded(a.napi, a.ser, r)
		if werr != nil || v == 0 {
			release(v)
			continue
		}
		raw, serr := a.ser.serValue(v, 0, map[uintptr]bool{})
		release(v)
		if serr != nil {
			continue
		}
		if i < 2 {
			if b, merr := json.Marshal(raw); merr == nil {
				diagLog(fmt.Sprintf("fillGroupNames getGroupAllInfo %s json=%s", code, truncateRunes(string(b), 400)))
			}
		}
		if name := groupNameFromAny(raw, 0); name != "" {
			a.gcache.Store("gname:"+code, name)
			g["groupName"] = name
		}
	}
}

// groupNameFromAny finds a group name in a group-detail-like object.
func groupNameFromAny(v any, depth int) string {
	if depth > 4 {
		return ""
	}
	switch x := v.(type) {
	case map[string]any:
		for _, key := range []string{"groupName", "groupNameInCard", "name"} {
			if s, ok := x[key].(string); ok && s != "" {
				return s
			}
		}
		for _, vv := range x {
			if s := groupNameFromAny(vv, depth+1); s != "" {
				return s
			}
		}
	case []any:
		for _, e := range x {
			if s := groupNameFromAny(e, depth+1); s != "" {
				return s
			}
		}
	}
	return ""
}

// listArg builds the argument shapes tried for enumeration APIs. none reports
// that the call takes no argument.
func (a *groupAtom) listArg(shape string) (NapiValue, bool) {
	switch shape {
	case "none":
		return 0, true
	case "bool":
		v, err := a.ser.jsBool(false)
		return v, err == nil && v != 0
	case "boolTrue":
		v, err := a.ser.jsBool(true)
		return v, err == nil && v != 0
	case "obj":
		v, err := a.napi.Object()
		return v, err == nil && v != 0
	case "objForce":
		v, err := a.napi.Object()
		if err != nil || v == 0 {
			return 0, false
		}
		b, berr := a.ser.jsBool(true)
		if berr == nil {
			_ = a.napi.SetNamedProperty(v, "force", b)
			release(b)
		}
		return v, true
	case "int100":
		v, err := a.napi.Int32(100)
		return v, err == nil && v != 0
	}
	return 0, false
}

// tryGroupSource calls obj[method] with one argument shape, logs the raw JSON,
// and returns parsed groups when it finds any.
func (a *groupAtom) tryGroupSource(obj NapiValue, method, shape, tag string) any {
	if a.ser.hasMethod(obj, method) != nil {
		return nil
	}
	arg, ok := a.listArg(shape)
	if !ok {
		return nil
	}
	var r NapiValue
	var err error
	if shape == "none" {
		r, err = a.napi.CallMethod(obj, method)
	} else {
		r, err = a.napi.CallMethod(obj, method, arg)
		release(arg)
	}
	if err != nil {
		release(r)
		diagLog(fmt.Sprintf("%s %s(%s) err=%v", tag, method, shape, err))
		return nil
	}
	v, werr := awaitIfNeeded(a.napi, a.ser, r)
	if werr != nil || v == 0 {
		release(v)
		diagLog(fmt.Sprintf("%s %s(%s) await err=%v", tag, method, shape, werr))
		return nil
	}
	raw, serr := a.ser.serValue(v, 0, map[uintptr]bool{})
	release(v)
	if serr != nil {
		return nil
	}
	if b, merr := json.Marshal(raw); merr == nil {
		diagLog(fmt.Sprintf("%s %s(%s) json=%s", tag, method, shape, truncateRunes(string(b), 400)))
	}
	if out := a.parseGroupListValue(raw); out != nil {
		return out
	}
	if groups := a.extractRecentGroups(raw); len(groups) > 0 {
		return map[string]any{"groups": groups}
	}
	return nil
}

// groupListFromGroupListForce tries getGroupList with a listener attached (the
// result is delivered through onGroupListUpdate on this build) and then the
// plain return-value shapes.
func (a *groupAtom) groupListFromGroupListForce() any {
	svc, err := a.groupService()
	if err != nil {
		return nil
	}
	defer release(svc)
	if out := a.groupListViaListener(svc, true); out != nil {
		return out
	}
	for _, shape := range []string{"boolTrue", "objForce"} {
		if out := a.tryGroupSource(svc, "getGroupList", shape, "groupListForce"); out != nil {
			return out
		}
	}
	return nil
}

// groupListViaListener registers a JS queue listener, calls getGroupList and
// waits for the asynchronous onGroupListUpdate event carrying the full list.
func (a *groupAtom) groupListViaListener(svc NapiValue, force bool) any {
	// Build the whole listener object in the JS realm (like bridge.js's inline
	// literal) and count invocations in __goqListenerHits.
	listener, err := makeGroupListenerObj(a.napi)
	if err != nil || listener == 0 {
		release(listener)
		diagLog(fmt.Sprintf("groupListViaListener makeGroupListenerObj err=%v", err))
		return nil
	}
	defer release(listener)
	lidV, err := a.napi.CallMethod(svc, "addKernelGroupListener", listener)
	if err != nil || lidV == 0 {
		release(lidV)
		return nil
	}
	lidStr := ""
	if s, serr := a.napi.ReadString(lidV); serr == nil {
		lidStr = s
	}
	lidNum, _ := a.napi.ReadInt32(lidV)
	release(lidV)
	defer func() {
		var arg NapiValue
		var e error
		if lidStr != "" {
			arg, e = a.napi.String(lidStr)
		} else {
			arg, e = a.napi.Int32(lidNum)
		}
		if e == nil {
			r, _ := a.napi.CallMethod(svc, "removeKernelGroupListener", arg)
			release(arg)
			release(r)
		}
	}()
	clearJSQueue(a.napi)
	fb, err := a.ser.jsBool(force)
	if err != nil {
		return nil
	}
	r, cerr := a.napi.CallMethod(svc, "getGroupList", fb)
	release(fb)
	if cerr != nil {
		release(r)
		diagLog(fmt.Sprintf("groupListViaListener getGroupList(%v) err=%v", force, cerr))
		return nil
	}
	diagLog(fmt.Sprintf("groupListViaListener getGroupList(%v) ok tag=%s", force, objectTag(a.napi, r)))
	v, aerr := awaitIfNeeded(a.napi, a.ser, r)
	if aerr == nil && v != 0 {
		if raw, serr := a.ser.serValue(v, 0, map[uintptr]bool{}); serr == nil {
			if b, merr := json.Marshal(raw); merr == nil {
				diagLog(fmt.Sprintf("groupListViaListener getGroupList(%v) resolved json=%s", force, truncateRunes(string(b), 600)))
			}
		}
	}
	release(v)
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		evs, perr := pollJSQueue(a.napi)
		if perr != nil {
			diagLog(fmt.Sprintf("groupListViaListener poll err=%v", perr))
		}
		for _, ev := range evs {
			diagLog(fmt.Sprintf("groupListViaListener event name=%q args=%d err=%q", ev.Name, len(ev.Args), ev.Err))
			if ev.Name != "onGroupListUpdate" || len(ev.Args) < 2 {
				continue
			}
			var raw any
			if uerr := json.Unmarshal(ev.Args[1], &raw); uerr != nil {
				diagLog(fmt.Sprintf("groupListViaListener args[1] unmarshal err=%v head=%s", uerr, truncateRunes(string(ev.Args[1]), 120)))
				continue
			}
			if out := a.parseGroupListValue(raw); out != nil {
				n := 0
				if m, ok := out.(map[string]any); ok {
					switch gs := m["groups"].(type) {
					case []map[string]any:
						n = len(gs)
					case []any:
						n = len(gs)
					}
				}
				diagLog(fmt.Sprintf("groupListViaListener got groups=%d from onGroupListUpdate", n))
				return out
			}
			diagLog(fmt.Sprintf("groupListViaListener parseGroupListValue nil head=%s", truncateRunes(string(ev.Args[1]), 160)))
		}
		time.Sleep(250 * time.Millisecond)
	}
	diagLog(fmt.Sprintf("groupListViaListener getGroupList(%v) no event listenerHits=%d meta=%q last=%q",
		force, readGlobalInt(a.napi, "__goqListenerHits"), readGlobalString(a.napi, "__goqListenerMeta"), readGlobalString(a.napi, "__goqJSLast")))
	return nil
}

// groupListFromGroupExt tries the group inspection/enumeration APIs as
// alternative sources and logs their raw JSON so the field shape is verifiable.
func (a *groupAtom) groupListFromGroupExt() any {
	svc, err := a.groupService()
	if err != nil {
		diagLog(fmt.Sprintf("groupListFromGroupExt groupService err=%v", err))
		return nil
	}
	defer release(svc)
	sources := []struct {
		method string
		shapes []string
	}{
		{"getGroupExtList", []string{"bool", "boolTrue", "obj", "objForce"}},
		{"getTransferableGroupList", []string{"bool", "obj"}},
		{"batchQueryCachedGroupDetailInfo", []string{"obj", "int100"}},
	}
	for _, src := range sources {
		for _, shape := range src.shapes {
			if out := a.tryGroupSource(svc, src.method, shape, "groupListFromGroupExt"); out != nil {
				return out
			}
		}
	}
	return nil
}

// takeQueueGroupList drains the JS event queue and returns the first
// onGroupListUpdate payload, or nil when none is queued.
func (a *groupAtom) takeQueueGroupList() any {
	evs, err := pollJSQueue(a.napi)
	if err != nil {
		return nil
	}
	for _, ev := range evs {
		if ev.Name == "onGroupListUpdate" && len(ev.Args) >= 2 {
			diagLog(fmt.Sprintf("groupList queue event args=%d", len(ev.Args)))
			return a.groupListReplyJSON(ev.Args[1])
		}
	}
	return nil
}

// waitQueueGroupList polls the JS queue until an onGroupListUpdate arrives or
// the deadline passes.
func (a *groupAtom) waitQueueGroupList(timeout time.Duration) any {
	deadline := time.Now().Add(timeout)
	for {
		if res := a.takeQueueGroupList(); res != nil {
			return res
		}
		if time.Now().After(deadline) {
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// groupListFromRecent builds the group list from QQ's recent-contact list: its
// group entries carry the group code (peerUid) and display name. This is the
// fallback for Linux QQ 3.2.x where getGroupList throws.
func (a *groupAtom) groupListFromRecent() any {
	s, err := a.sess()
	if err != nil {
		diagLog(fmt.Sprintf("groupListFromRecent sess err=%v", err))
		return nil
	}
	defer release(s)
	rc, err := a.napi.CallMethod(s, "getRecentContactService")
	if err != nil || rc == 0 {
		release(rc)
		diagLog(fmt.Sprintf("groupListFromRecent getRecentContactService err=%v", err))
		return nil
	}
	defer release(rc)
	sources := []struct {
		method string
		shapes []string
	}{
		{"getRecentContactListSync", []string{"none"}},
		{"getRecentContactList", []string{"none"}},
		{"getRecentContactInfos", []string{"none"}},
		{"getContacts", []string{"obj", "int100", "none"}},
		{"getRecentContactListSnapShot", []string{"int100"}},
		{"getRecentContactListSyncLimit", []string{"int100"}},
	}
	for _, src := range sources {
		for _, shape := range src.shapes {
			if out := a.tryGroupSource(rc, src.method, shape, "groupListFromRecent"); out != nil {
				return out
			}
		}
	}
	return nil
}

// extractRecentGroups walks the recent-contact response for maps that look like
// group chats: numeric peerUid/groupCode (QQ user peers use "u_" uids).
func (a *groupAtom) extractRecentGroups(raw any) []map[string]any {
	seen := map[string]bool{}
	out := []map[string]any{}
	handle := func(m map[string]any) {
		code := strings.TrimSpace(a.orStr(m["groupCode"], m["peerUid"], m["peerUin"], m["peer"], m["uin"]))
		if code == "" || !isDigits(code) {
			return
		}
		if seen[code] {
			return
		}
		seen[code] = true
		name := a.fieldStr(m["groupName"])
		if name == "" {
			name = a.fieldStr(m["peerName"])
		}
		if name == "" {
			name = a.fieldStr(m["remark"])
		}
		if name == "" {
			name = a.fieldStr(m["name"])
		}
		if name == "" {
			name = a.fieldStr(m["displayName"])
		}
		if name == "" {
			name = decodeByteString(m["stringGroupName"])
		}
		mc, mm, rm := a.groupMeta(m)
		out = append(out, map[string]any{
			"groupCode": code, "groupName": name,
			"memberCount": mc, "maxMember": mm, "remarkName": rm,
		})
	}
	var walk func(any, int)
	walk = func(v any, d int) {
		if d > 5 {
			return
		}
		switch x := v.(type) {
		case map[string]any:
			if _, ok := x["peerUid"]; ok || x["chatType"] != nil || x["groupCode"] != nil {
				handle(x)
			}
			for _, vv := range x {
				walk(vv, d+1)
			}
		case []any:
			for _, e := range x {
				walk(e, d+1)
			}
		}
	}
	walk(raw, 0)
	return out
}

// fieldStr returns a string field as-is and decodes byte-buffer objects
// (e.g. stringGroupName serialized as {"0":49,"1":50,...}) as UTF-8.
func (a *groupAtom) fieldStr(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return decodeByteString(v)
}

// numField returns the first present numeric field, tolerating the float64/
// string encodings serValue produces. 0 counts as absent so a missing key and a
// genuine zero both yield 0 without masking a later alias.
func (a *groupAtom) numField(m map[string]any, keys ...string) int64 {
	for _, k := range keys {
		v, ok := m[k]
		if !ok || v == nil {
			continue
		}
		if n := a.toInt(v); n != 0 {
			return int64(n)
		}
	}
	return 0
}

// groupMeta reads a getGroupList entry's member counts and remark. The list
// reply uses the Group shape (memberCount/maxMember/remarkName); some builds
// fall back to the detail-style memberNum/maxMemberNum aliases.
// copyGroupExtras carries native group-list fields the host projects into the
// OneBot group_list response, avoiding a per-group detail fetch.
func (a *groupAtom) copyGroupExtras(dst, src map[string]any) map[string]any {
	for _, k := range []string{"createTime", "groupCreateTime", "groupShutupExpireTime", "shutUpAllTimestamp", "isGroupFreeze", "groupMemo", "richFingerMemo", "groupGrade", "hasMemo", "isTop"} {
		if v, ok := src[k]; ok && v != nil {
			dst[k] = v
		}
	}
	return dst
}

func (a *groupAtom) groupMeta(m map[string]any) (memberCount, maxMember int64, remark string) {
	memberCount = a.numField(m, "memberCount", "memberNum", "groupMemberNum")
	maxMember = a.numField(m, "maxMember", "maxMemberNum", "maxMemberCount")
	remark = a.fieldStr(m["remarkName"])
	if remark == "" {
		remark = a.fieldStr(m["groupRemark"])
	}
	if remark == "" {
		remark = a.fieldStr(m["remark"])
	}
	return
}

// decodeByteString decodes QQ's string-buffer shape (object keyed by byte index
// or an array of byte values) into a UTF-8 string.
func decodeByteString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []any:
		bs := make([]byte, 0, len(x))
		for _, e := range x {
			f, ok := e.(float64)
			if !ok || f < 0 || f > 255 {
				return ""
			}
			bs = append(bs, byte(f))
		}
		return string(bs)
	case map[string]any:
		type kv struct {
			i int
			b byte
		}
		items := make([]kv, 0, len(x))
		maxIdx := -1
		for k, val := range x {
			i, err := strconv.Atoi(k)
			if err != nil || i < 0 || i > 100000 {
				return ""
			}
			f, ok := val.(float64)
			if !ok {
				// serValue may already have converted numbers into string keys.
				if s, ok2 := val.(string); ok2 {
					n, e2 := strconv.Atoi(s)
					if e2 != nil {
						return ""
					}
					f = float64(n)
					ok = true
				}
			}
			if !ok || f < 0 || f > 255 {
				return ""
			}
			items = append(items, kv{i, byte(f)})
			if i > maxIdx {
				maxIdx = i
			}
		}
		if len(items) == 0 || maxIdx+1 != len(items) {
			return ""
		}
		sort.Slice(items, func(i, j int) bool { return items[i].i < items[j].i })
		bs := make([]byte, len(items))
		for idx, it := range items {
			bs[idx] = it.b
		}
		return string(bs)
	}
	return ""
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// groupListOnce registers a JS-side listener (no native napi callback, which
// QQ's synchronous listener dispatch rejects), fires getGroupList, then polls
// the JS queue for onGroupListUpdate. ok=false means the call sequence failed
// before getGroupList could fire.
func (a *groupAtom) groupListOnce(svc NapiValue, force bool) (any, bool) {
	diagLog(fmt.Sprintf("groupListOnce enter svc=%d force=%v", uintptr(svc), force))
	fn, err := makeJSListener(a.napi, "onGroupListUpdate")
	if err != nil || fn == 0 {
		release(fn)
		diagLog(fmt.Sprintf("groupListOnce makeJSListener err=%v", err))
		return nil, false
	}
	defer release(fn)
	listener, err := a.napi.Object()
	if err != nil || listener == 0 {
		release(listener)
		diagLog(fmt.Sprintf("groupListOnce listener object err=%v", err))
		return nil, false
	}
	defer release(listener)
	if err := a.napi.SetNamedProperty(listener, "onGroupListUpdate", fn); err != nil {
		diagLog(fmt.Sprintf("groupListOnce set listener err=%v", err))
		return nil, false
	}
	lidV, err := a.napi.CallMethod(svc, "addKernelGroupListener", listener)
	if err != nil {
		release(lidV)
		diagLog(fmt.Sprintf("groupListOnce addKernelGroupListener err=%v", err))
		return nil, false
	}
	lidStr := ""
	if s, serr := a.napi.ReadString(lidV); serr == nil {
		lidStr = s
	}
	lidNum, lidErr := a.napi.ReadInt32(lidV)
	release(lidV)
	diagLog(fmt.Sprintf("groupListOnce listener lidStr=%q lid=%d lidErr=%v", lidStr, lidNum, lidErr))
	defer func() {
		var arg NapiValue
		var e error
		if lidStr != "" {
			arg, e = a.napi.String(lidStr)
		} else {
			arg, e = a.napi.Int32(lidNum)
		}
		if e == nil {
			r, rerr := a.napi.CallMethod(svc, "removeKernelGroupListener", arg)
			diagLog(fmt.Sprintf("groupListOnce cleanup lid=%q err=%v", lidStr, rerr))
			release(r)
			release(arg)
		}
	}()
	fb, err := a.ser.jsBool(force)
	if err != nil {
		diagLog(fmt.Sprintf("groupListOnce jsBool err=%v", err))
		return nil, false
	}
	defer release(fb)
	clearJSQueue(a.napi)
	res, err := a.callGetGroupList(svc, "groupListOnce")
	if err != nil {
		diagLog(fmt.Sprintf("groupListOnce getGroupList err=%v", err))
		return nil, false
	}
	if res != nil {
		diagLog("groupListOnce got groups from getGroupList return value")
		return res, true
	}
	_ = fb
	diagLog("groupListOnce getGroupList fired, polling js queue")
	deadline := time.Now().Add(listenerWait)
	for time.Now().Before(deadline) {
		evs, perr := pollJSQueue(a.napi)
		if perr == nil {
			for _, ev := range evs {
				if ev.Name != "onGroupListUpdate" {
					continue
				}
				diagLog(fmt.Sprintf("groupListOnce got js event args=%d", len(ev.Args)))
				if len(ev.Args) >= 2 {
					return a.groupListReplyJSON(ev.Args[1]), true
				}
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	diagLog("groupListOnce timeout (no js event)")
	return map[string]any{"groups": []any{}, "err": "timeout"}, true
}

// groupListReplyJSON builds the reply from the JSON-serialized list argument.
func (a *groupAtom) groupListReplyJSON(raw json.RawMessage) any {
	var arr []map[string]any
	if err := json.Unmarshal(raw, &arr); err != nil {
		diagLog(fmt.Sprintf("groupListReplyJSON unmarshal err=%v", err))
		return map[string]any{"groups": []any{}}
	}
	out := make([]map[string]any, 0, len(arr))
	for _, g := range arr {
		if g == nil {
			continue
		}
		entry := map[string]any{
			"groupCode":   a.toStr(g["groupCode"]),
			"groupName":   a.toStr(g["groupName"]),
			"memberCount": a.numField(g, "memberCount", "memberNum"),
			"maxMember":   a.numField(g, "maxMember", "maxMemberNum"),
			"remarkName":  a.fieldStr(g["remarkName"]),
		}
		out = append(out, a.copyGroupExtras(entry, g))
	}
	diagLog(fmt.Sprintf("groupListReplyJSON groups=%d", len(out)))
	return map[string]any{"groups": out}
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
		entry := map[string]any{
			"groupCode":   a.toStr(g["groupCode"]),
			"groupName":   a.toStr(g["groupName"]),
			"memberCount": a.numField(g, "memberCount", "memberNum"),
			"maxMember":   a.numField(g, "maxMember", "maxMemberNum"),
			"remarkName":  a.fieldStr(g["remarkName"]),
		}
		out = append(out, a.copyGroupExtras(entry, g))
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
	if out := a.groupMembersFresh(groupCode, force); out != nil {
		return out, nil
	}
	return map[string]any{"members": []any{}, "err": "unavailable"}, nil
}

// groupMembersFresh returns members immediately: base uid/uin list is cached in
// gcache (mb:<group>), nick/card come from the mi:<group>:<uid> cache filled in
// the background. Missing entries are never awaited on this call, because one
// stuck promise used to stretch a groupMembers call past 100s while holding the
// group lane and every queued caller behind it.
func (a *groupAtom) groupMembersFresh(groupCode string, force bool) any {
	var base map[string]any
	if v, ok := a.gcache.Load("mb:" + groupCode); ok {
		base, _ = v.(map[string]any)
	}
	if base == nil || force {
		base = a.fetchMemberBase(groupCode, force)
		if base == nil {
			return nil
		}
		a.gcache.Store("mb:"+groupCode, base)
	}
	uids := memberUIDs(base)
	out := a.mergeMemberCache(base, groupCode)
	if len(uids) == 0 {
		return out
	}
	a.scheduleMemberFill(groupCode, uids)
	diagLog(fmt.Sprintf("groupMembers %s returning n=%d nicks=%d", groupCode, countMembers(out), nickCount(out)))
	return out
}

// memberFillBudget bounds one background fill pass. memberAwaitTimeout bounds
// a single uid's promise await so the budget also bounds wall-clock cost.
const (
	memberFillBudget       = 3 * time.Second
	memberAwaitTimeout     = 500 * time.Millisecond
	memberFastAwaitTimeout = 2 * time.Second
)

// scheduleMemberFill starts one deduped background fill for missing per-member
// cache entries; later calls see the filled entries without blocking.
func (a *groupAtom) scheduleMemberFill(groupCode string, uids []string) {
	missing := make([]string, 0, len(uids))
	for _, uid := range uids {
		if v, ok := a.gcache.Load("mi:" + groupCode + ":" + uid); ok {
			if _, ok2 := v.(map[string]any); ok2 {
				continue
			}
		}
		missing = append(missing, uid)
	}
	if len(missing) == 0 {
		return
	}
	key := "mifill:" + groupCode
	if _, loaded := a.fillInFlight.LoadOrStore(key, true); loaded {
		return
	}
	go func() {
		defer a.fillInFlight.Delete(key)
		select {
		case fillSem <- struct{}{}:
			defer func() { <-fillSem }()
		default:
			return
		}
		a.fillMembersBudget(groupCode, missing, memberFillBudget)
	}()
}

// fillMembersBudget fetches missing memberInfo entries one uid at a time,
// stopping when the budget expires. Every await is also bounded so an
// unsettled promise cannot overrun the budget.
func (a *groupAtom) fillMembersBudget(groupCode string, uids []string, budget time.Duration) {
	if err := ensureJSQueue(a.napi); err != nil {
		return
	}
	svc, err := a.groupService()
	if err != nil {
		return
	}
	defer release(svc)
	gcV, err := a.napi.String(groupCode)
	if err != nil {
		return
	}
	defer release(gcV)
	start := time.Now()
	fetched := 0
	for _, uid := range uids {
		remaining := budget - time.Since(start)
		if remaining <= 0 {
			diagLog(fmt.Sprintf("fillMembersBudget %s budget hit fetched=%d cost=%v", groupCode, fetched, time.Since(start)))
			return
		}
		if v, ok := a.gcache.Load("mi:" + groupCode + ":" + uid); ok {
			if _, ok2 := v.(map[string]any); ok2 {
				continue
			}
		}
		uidV, err := a.napi.String(uid)
		if err != nil {
			continue
		}
		r, cerr := a.napi.CallMethod(svc, "getMemberInfoCache", gcV, uidV)
		release(uidV)
		if cerr != nil {
			release(r)
			continue
		}
		wait := remaining
		if wait > memberAwaitTimeout {
			wait = memberAwaitTimeout
		}
		v, werr := awaitIfNeededTimeout(a.napi, a.ser, r, wait)
		if werr != nil || v == 0 {
			release(v)
			continue
		}
		miObj, merr := a.napi.GetNamedProperty(v, "memberInfo")
		release(v)
		if merr != nil || miObj == 0 || isNullishValue(a.napi, miObj) {
			release(miObj)
			continue
		}
		sJSON, jerr := callJSString(a.napi, jsPickMemberFn, miObj)
		release(miObj)
		if jerr != nil || sJSON == "" {
			continue
		}
		mi := map[string]any{}
		if json.Unmarshal([]byte(sJSON), &mi) == nil && len(mi) > 0 {
			a.gcache.Store("mi:"+groupCode+":"+uid, mi)
			fetched++
		}
	}
	diagLog(fmt.Sprintf("fillMembersBudget %s done fetched=%d cost=%v", groupCode, fetched, time.Since(start)))
}

// fetchMemberInfosJS runs __goqMemberInfoBatch(svc, groupCode, uids) in small
// chunks so one JS turn never blocks the QQ thread for a whole member list.
func (a *groupAtom) fetchMemberInfosJS(svc NapiValue, groupCode string, uids []string) []map[string]any {
	if err := ensureJSQueue(a.napi); err != nil {
		return nil
	}
	if jsMemberBatchFn == 0 {
		return nil
	}
	gcV, err := a.napi.String(groupCode)
	if err != nil {
		return nil
	}
	defer release(gcV)
	const chunk = 16
	var out []map[string]any
	start := time.Now()
	for off := 0; off < len(uids); off += chunk {
		end := off + chunk
		if end > len(uids) {
			end = len(uids)
		}
		arr, err := a.strArray(uids[off:end])
		if err != nil {
			break
		}
		r, cerr := a.napi.CallFunction(jsGlobalRef, jsMemberBatchFn, []NapiValue{svc, gcV, arr})
		release(arr)
		if cerr != nil || r == 0 {
			release(r)
			diagLog(fmt.Sprintf("memberInfoBatch %s call err=%v", groupCode, cerr))
			continue
		}
		// The helper writes its JSON to __goqMemberBatchResult and returns "1":
		// promise-resolution strings in the callback event ring are capped at
		// GOQ_EVT_STR (1024), so a JSON return would be truncated/malformed.
		v, werr := awaitIfNeeded(a.napi, a.ser, r)
		if werr != nil || v == 0 {
			release(v)
			diagLog(fmt.Sprintf("memberInfoBatch %s await err=%v", groupCode, werr))
			continue
		}
		release(v)
		s := readGlobalString(a.napi, "__goqMemberBatchResult")
		if s == "" {
			diagLog(fmt.Sprintf("memberInfoBatch %s empty result chunk=%d", groupCode, off/chunk))
			continue
		}
		var list []map[string]any
		if uerr := json.Unmarshal([]byte(s), &list); uerr != nil {
			diagLog(fmt.Sprintf("memberInfoBatch %s unmarshal err=%v len=%d head=%s", groupCode, uerr, len(s), truncateRunes(s, 120)))
			continue
		}
		out = append(out, list...)
	}
	diagLog(fmt.Sprintf("memberInfoBatch %s parsed=%d of %d cost=%v", groupCode, len(out), len(uids), time.Since(start)))
	return out
}

// fetchMemberBase performs getAllMemberList (+force retry/V2) and resolves uids
// to uins in one batch, yielding members with uid+uin only.
func (a *groupAtom) fetchMemberBase(groupCode string, force bool) map[string]any {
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
	t0 := time.Now()
	out, n := a.memberListCall(svc, "getAllMemberList", gcV, groupCode, force)
	diagLog(fmt.Sprintf("fetchMemberBase %s memberList cost=%v n=%d", groupCode, time.Since(t0), n))
	if n == 0 && !force {
		if out2, n2 := a.memberListCall(svc, "getAllMemberList", gcV, groupCode, true); n2 > 0 || out == nil {
			out = out2
		}
	}
	if n == 0 && a.ser.hasMethod(svc, "getAllMemberListV2") == nil {
		if out2, n2 := a.memberListCall(svc, "getAllMemberListV2", gcV, groupCode, true); n2 > 0 || out == nil {
			out = out2
		}
	}
	m, _ := out.(map[string]any)
	if m == nil {
		return nil
	}
	if uids := memberUIDs(m); len(uids) > 0 {
		diagLog(fmt.Sprintf("groupMembers uids=%d from %s", len(uids), groupCode))
		t0 := time.Now()
		// One JS call loops getMemberInfoCache per uid and returns uid/uin/nick/
		// card/role JSON, avoiding 2 bridge round-trips per member.
		infos := a.fetchMemberInfosJS(svc, groupCode, uids)
		diagLog(fmt.Sprintf("fetchMemberBase %s memberInfoBatch got=%d of %d cost=%v", groupCode, len(infos), len(uids), time.Since(t0)))
		have := map[string]bool{}
		for _, mi := range infos {
			uid := a.toStr(mi["uid"])
			if uid == "" {
				continue
			}
			a.gcache.Store("mi:"+groupCode+":"+uid, mi)
			if uin := a.toStr(mi["uin"]); uin != "" {
				a.gcache.Store("uin:"+uid, uin)
			}
			have[uid] = true
		}
		missing := make([]string, 0)
		for _, uid := range uids {
			if !have[uid] {
				missing = append(missing, uid)
			}
		}
		// A group never opened in this QQ has empty memberInfoCache entries;
		// fetch the cold members from the server through getMemberInfo(force).
		if len(missing) > 0 {
			t1 := time.Now()
			server := a.fetchMemberInfosServer(svc, gcV, groupCode, missing)
			diagLog(fmt.Sprintf("fetchMemberBase %s getMemberInfo got=%d of %d cost=%v", groupCode, len(server), len(missing), time.Since(t1)))
			for _, mi := range server {
				uid := a.toStr(mi["uid"])
				if uid == "" {
					continue
				}
				a.gcache.Store("mi:"+groupCode+":"+uid, mi)
				if uin := a.toStr(mi["uin"]); uin != "" {
					a.gcache.Store("uin:"+uid, uin)
				}
			}
		}
		// Resolve any uin still missing from both caches in one batch.
		mapped := map[string]string{}
		need := make([]string, 0)
		for _, uid := range uids {
			if v, ok := a.gcache.Load("uin:" + uid); ok {
				if s, ok2 := v.(string); ok2 && s != "" {
					mapped[uid] = s
					continue
				}
			}
			need = append(need, uid)
		}
		if len(need) > 0 {
			if got := a.resolveUinsBatch(need); len(got) > 0 {
				for k, v := range got {
					mapped[k] = v
					a.gcache.Store("uin:"+k, v)
				}
			}
		}
		diagLog(fmt.Sprintf("fetchMemberBase %s resolveUins cost=%v mapped=%d of %d", groupCode, time.Since(t0), len(mapped), len(uids)))
		if len(mapped) > 0 {
			a.mergeUins(m, mapped)
		}
	}
	if countMembers(m) == 0 {
		return nil
	}
	return m
}

// fetchMemberInfosServer pulls cold member info from the server through
// getMemberInfo(force=true), batches first then single-uid fallback.
func (a *groupAtom) fetchMemberInfosServer(svc, gcV NapiValue, groupCode string, uids []string) []map[string]any {
	if len(uids) == 0 {
		return nil
	}
	out := make([]map[string]any, 0, len(uids))
	chunk := 10
	for start := 0; start < len(uids); {
		end := start + chunk
		if end > len(uids) {
			end = len(uids)
		}
		infos, ok := a.memberInfoChunk(svc, gcV, groupCode, uids[start:end], true)
		if !ok {
			if chunk > 1 {
				chunk = 1
				continue
			}
			start++
			continue
		}
		for i, raw := range infos {
			em, _ := raw.(map[string]any)
			if em == nil {
				continue
			}
			fallbackUID := ""
			if end-start == 1 {
				fallbackUID = uids[start]
			} else if i < end-start {
				fallbackUID = uids[start+i]
			}
			mi := a.normalizeServerMember(em, fallbackUID)
			if mi != nil {
				out = append(out, mi)
			}
		}
		start = end
	}
	return out
}

// normalizeServerMember unwraps {memberInfo:...} and normalizes field aliases.
func (a *groupAtom) normalizeServerMember(raw map[string]any, fallbackUID string) map[string]any {
	if raw == nil {
		return nil
	}
	mi := raw
	for _, k := range []string{"memberInfo", "info", "member"} {
		if nested, ok := raw[k].(map[string]any); ok && len(nested) > 0 {
			cp := make(map[string]any, len(nested)+2)
			for kk, vv := range nested {
				cp[kk] = vv
			}
			for _, kk := range []string{"uid", "uin"} {
				if a.toStr(cp[kk]) == "" {
					if s := a.toStr(raw[kk]); s != "" {
						cp[kk] = s
					}
				}
			}
			mi = cp
			break
		}
	}
	if a.toStr(mi["uid"]) == "" {
		if s := a.toStr(raw["uid"]); s != "" {
			mi["uid"] = s
		} else if fallbackUID != "" {
			mi["uid"] = fallbackUID
		}
	}
	aliases := map[string][]string{
		"nick":          {"nickName", "nickname"},
		"cardName":      {"card"},
		"remark":        {"autoRemark"},
		"role":          {"memberRole"},
		"joinTime":      {"join_time"},
		"lastSpeakTime": {"last_speak_time"},
		"shutUpTime":    {"shut_up_time"},
		"memberLevel":   {"member_level"},
	}
	for dst, srcs := range aliases {
		if a.toStr(mi[dst]) != "" && a.toStr(mi[dst]) != "0" {
			continue
		}
		for _, s := range srcs {
			if v, ok := mi[s]; ok && a.toStr(v) != "" {
				mi[dst] = v
				break
			}
		}
	}
	if a.toStr(mi["uid"]) == "" {
		return nil
	}
	return mi
}

// mergeMemberCache builds a fresh member list from the base entries and any
// cached memberInfo (nick/card/role etc.) or uin mapping without mutating base.
func (a *groupAtom) mergeMemberCache(base map[string]any, groupCode string) map[string]any {
	arr, _ := base["members"].([]any)
	out := make([]any, 0, len(arr))
	for _, e := range arr {
		em, ok := e.(map[string]any)
		if !ok {
			continue
		}
		uid := a.toStr(em["uid"])
		if v, ok := a.gcache.Load("mi:" + groupCode + ":" + uid); ok {
			if mi, ok := v.(map[string]any); ok {
				out = append(out, a.memberFromInfoMap(mi, em))
				continue
			}
		}
		cp := make(map[string]any, len(em))
		for k, v := range em {
			cp[k] = v
		}
		if a.toStr(cp["uin"]) == "" {
			if v, ok := a.gcache.Load("uin:" + uid); ok {
				if s, ok := v.(string); ok && s != "" {
					cp["uin"] = s
				}
			}
		}
		out = append(out, cp)
	}
	return map[string]any{"errCode": 0, "errMsg": "", "members": out}
}

func nickCount(out any) int {
	m, _ := out.(map[string]any)
	arr, _ := m["members"].([]any)
	n := 0
	for _, e := range arr {
		if em, ok := e.(map[string]any); ok && em["nick"] != nil && em["nick"] != "" {
			n++
		}
	}
	return n
}

// diagMemberCacheOnce probes whether getMemberInfoCache accepts a uid array.
var diagMemberCacheOnce sync.Once

// diagMemberCacheBatch logs getMemberInfoCache(groupCode, [uid1,uid2]) raw JSON
// once per process so batch support/shape can be verified.
func (a *groupAtom) diagMemberCacheBatch(svc NapiValue, gcV NapiValue, groupCode string, uids []string) {
	n := len(uids)
	if n > 10 {
		n = 10
	}
	arr, err := a.strArray(uids[:n])
	if err != nil {
		return
	}
	defer release(arr)
	r, cerr := a.napi.CallMethod(svc, "getMemberInfoCache", gcV, arr)
	if cerr != nil {
		release(r)
		diagLog(fmt.Sprintf("memberCacheBatch %s err=%v", groupCode, cerr))
		return
	}
	v, werr := awaitIfNeeded(a.napi, a.ser, r)
	if werr != nil || v == 0 {
		release(v)
		diagLog(fmt.Sprintf("memberCacheBatch %s await err=%v", groupCode, werr))
		return
	}
	raw, serr := a.ser.serValue(v, 0, map[uintptr]bool{})
	release(v)
	if serr != nil {
		return
	}
	if b, merr := json.Marshal(raw); merr == nil {
		diagLog(fmt.Sprintf("memberCacheBatch %s n=%d json=%s", groupCode, n, truncateRunes(string(b), 700)))
	}
}

// enrichMembersByCache builds members from per-uid getMemberInfoCache calls
// (batch getMemberInfo is unusable), caching each memberInfo and keeping the
// uid/uin from the base list. Fetching stops after a time budget so the first
// request still answers with the members fetched so far.
func (a *groupAtom) enrichMembersByCache(svc NapiValue, gcV NapiValue, groupCode string, uids []string, base any) any {
	baseMembers := map[string]map[string]any{}
	if bm, ok := base.(map[string]any); ok {
		if arr, ok := bm["members"].([]any); ok {
			for _, e := range arr {
				if em, ok := e.(map[string]any); ok {
					if uid := a.toStr(em["uid"]); uid != "" {
						baseMembers[uid] = em
					}
				}
			}
		}
	}
	if err := ensureJSQueue(a.napi); err != nil {
		diagLog(fmt.Sprintf("enrichMembersByCache js infra err=%v", err))
	}
	deadline := time.Now().Add(9 * time.Second)
	fetched := 0
	for _, uid := range uids {
		if v, ok := a.gcache.Load("mi:" + groupCode + ":" + uid); ok {
			if mi, ok := v.(map[string]any); ok {
				baseMembers[uid] = a.memberFromInfoMap(mi, baseMembers[uid])
				fetched++
			}
			continue
		}
		if time.Now().After(deadline) {
			continue
		}
		uidV, err := a.napi.String(uid)
		if err != nil {
			continue
		}
		r, cerr := a.napi.CallMethod(svc, "getMemberInfoCache", gcV, uidV)
		release(uidV)
		if cerr != nil {
			release(r)
			diagLog(fmt.Sprintf("enrichMembersByCache getMemberInfoCache %s err=%v", uid, cerr))
			continue
		}
		v, werr := awaitIfNeeded(a.napi, a.ser, r)
		if werr != nil || v == 0 {
			release(v)
			continue
		}
		miObj, merr := a.napi.GetNamedProperty(v, "memberInfo")
		release(v)
		if merr != nil || miObj == 0 || isNullishValue(a.napi, miObj) {
			release(miObj)
			if fetched == 0 {
				diagLog(fmt.Sprintf("enrichMembersByCache %s getMemberInfoCache %s no memberInfo err=%v", groupCode, uid, merr))
			}
			continue
		}
		sJSON, jerr := callJSString(a.napi, jsPickMemberFn, miObj)
		release(miObj)
		if jerr != nil || sJSON == "" {
			continue
		}
		mi := map[string]any{}
		if uerr := json.Unmarshal([]byte(sJSON), &mi); uerr != nil {
			continue
		}
		if len(mi) == 0 {
			continue
		}
		if fetched == 0 {
			diagLog(fmt.Sprintf("enrichMembersByCache %s first memberInfo=%s", groupCode, truncateRunes(sJSON, 300)))
		}
		a.gcache.Store("mi:"+groupCode+":"+uid, mi)
		baseMembers[uid] = a.memberFromInfoMap(mi, baseMembers[uid])
		fetched++
	}
	out := make([]any, 0, len(uids))
	for _, uid := range uids {
		if m, ok := baseMembers[uid]; ok {
			out = append(out, m)
		}
	}
	diagLog(fmt.Sprintf("enrichMembersByCache %s fetched=%d total=%d", groupCode, fetched, len(out)))
	if len(out) == 0 {
		return nil
	}
	return map[string]any{"errCode": 0, "errMsg": "", "members": out}
}

// memberFromInfoMap overlays getMemberInfoCache's memberInfo onto a base member
// entry, keeping uid/uin and mapping autoRemark to remark when remark is empty.
func (a *groupAtom) memberFromInfoMap(mi, base map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range mi {
		out[k] = v
	}
	if a.toStr(out["uid"]) == "" {
		if u, ok := base["uid"]; ok {
			out["uid"] = u
		}
	}
	if a.toStr(out["remark"]) == "" {
		if s := a.fieldStr(mi["autoRemark"]); s != "" {
			out["remark"] = s
		}
	}
	// Normalize common QQ memberInfo aliases to the host's GroupMember tags.
	if a.toStr(out["nick"]) == "" {
		for _, k := range []string{"nickName", "nickname", "nick"} {
			if s := a.fieldStr(mi[k]); s != "" {
				out["nick"] = s
				break
			}
		}
	}
	if a.toStr(out["cardName"]) == "" {
		for _, k := range []string{"cardName", "card"} {
			if s := a.fieldStr(mi[k]); s != "" {
				out["cardName"] = s
				break
			}
		}
	}
	if a.toStr(out["role"]) == "" {
		for _, k := range []string{"role", "memberRole"} {
			if v, ok := mi[k]; ok && v != nil {
				out["role"] = v
				break
			}
		}
	}
	return out
}

// mergeUins fills each member's uin from the uid->uin map when missing.
func (a *groupAtom) mergeUins(out any, mapped map[string]string) {
	m, ok := out.(map[string]any)
	if !ok {
		return
	}
	arr, ok := m["members"].([]any)
	if !ok {
		return
	}
	for _, e := range arr {
		em, ok := e.(map[string]any)
		if !ok {
			continue
		}
		if uin, ok := mapped[a.toStr(em["uid"])]; ok && a.toStr(em["uin"]) == "" {
			em["uin"] = uin
		}
	}
}

// resolveUinsBatch converts uids to uins through UixConvertService.getUin in one
// call (Map uid->uin), avoiding a per-member RPC on the host side.
func (a *groupAtom) resolveUinsBatch(uids []string) map[string]string {
	out := map[string]string{}
	s, err := a.sess()
	if err != nil {
		return out
	}
	defer release(s)
	c, err := a.napi.CallMethod(s, "getUixConvertService")
	if err != nil || c == 0 {
		release(c)
		diagLog(fmt.Sprintf("resolveUinsBatch getUixConvertService err=%v", err))
		return out
	}
	defer release(c)
	arr, err := a.strArray(uids)
	if err != nil {
		return out
	}
	defer release(arr)
	r, err := a.napi.CallMethod(c, "getUin", arr)
	if err != nil {
		diagLog(fmt.Sprintf("resolveUinsBatch getUin err=%v", err))
		return out
	}
	v, err := awaitIfNeeded(a.napi, a.ser, r)
	if err != nil || v == 0 {
		release(v)
		diagLog(fmt.Sprintf("resolveUinsBatch getUin await err=%v", err))
		return out
	}
	defer release(v)
	m, err := a.napi.GetNamedProperty(v, "uinInfo")
	if err != nil || m == 0 || isNullishValue(a.napi, m) {
		release(m)
		m, err = a.napi.GetNamedProperty(v, "uidInfo")
		if err != nil || m == 0 || isNullishValue(a.napi, m) {
			release(m)
			if raw, serr := a.ser.serValue(v, 0, map[uintptr]bool{}); serr == nil {
				if b, merr := json.Marshal(raw); merr == nil {
					diagLog(fmt.Sprintf("resolveUinsBatch unexpected json=%s", truncateRunes(string(b), 200)))
				}
			}
			return out
		}
	}
	defer release(m)
	if err := ensureJSQueue(a.napi); err != nil {
		diagLog(fmt.Sprintf("resolveUinsBatch js infra err=%v", err))
		return out
	}
	// Converting the Map entry-by-entry costs 2-3 bridge round-trips per uid
	// (~13s for 128 uids); one JS forEach+JSON.stringify call replaces all of it.
	sJSON, jerr := callJSString(a.napi, jsMapJSONFn, m)
	if jerr != nil || sJSON == "" {
		diagLog(fmt.Sprintf("resolveUinsBatch mapToJSON err=%v", jerr))
		return out
	}
	if err := json.Unmarshal([]byte(sJSON), &out); err != nil {
		diagLog(fmt.Sprintf("resolveUinsBatch mapToJSON unmarshal err=%v", err))
		return out
	}
	diagLog(fmt.Sprintf("resolveUinsBatch mapped=%d of %d", len(out), len(uids)))
	return out
}

// memberUIDs collects the uid strings from a reply's members array.
func memberUIDs(out any) []string {
	m, _ := out.(map[string]any)
	if m == nil {
		return nil
	}
	arr, _ := m["members"].([]any)
	seen := map[string]bool{}
	uids := make([]string, 0, len(arr))
	for _, e := range arr {
		em, _ := e.(map[string]any)
		if em == nil {
			continue
		}
		uid, _ := em["uid"].(string)
		if uid == "" || seen[uid] {
			continue
		}
		seen[uid] = true
		uids = append(uids, uid)
	}
	return uids
}

// enrichMembers calls getMemberInfo with the whole uid list and returns the
// shaped reply, logging the raw JSON when the shape is unexpected.
func (a *groupAtom) enrichMembers(svc NapiValue, gcV NapiValue, groupCode string, uids []string, force bool) any {
	// getMemberInfo with 128 uids answers result:0 on this build, while a
	// single uid succeeds; request in batches and fall back to 10 per batch.
	chunk := 50
	var members []any
	okAny := false
	for start := 0; start < len(uids); {
		end := start + chunk
		if end > len(uids) {
			end = len(uids)
		}
		infos, ok := a.memberInfoChunk(svc, gcV, groupCode, uids[start:end], force)
		if !ok && chunk > 10 {
			chunk = 10
			continue
		}
		if !ok {
			break
		}
		okAny = true
		members = append(members, infos...)
		start = end
	}
	if !okAny {
		return nil
	}
	diagLog(fmt.Sprintf("enrichMembers %s got %d/%d members", groupCode, len(members), len(uids)))
	return map[string]any{"errCode": 0, "errMsg": "", "members": members}
}

// diagMemberOnce limits the one-off member-info API probe to the first group.
var diagMemberOnce sync.Once

// diagMemberInfo logs raw responses for getMemberInfo on a single uid and a few
// alternative member-info APIs, so the nickname source can be identified.
func (a *groupAtom) diagMemberInfo(svc NapiValue, gcV NapiValue, groupCode, uid string) {
	uidV, err := a.napi.String(uid)
	if err != nil {
		return
	}
	defer release(uidV)
	arr1, err := a.strArray([]string{uid})
	if err != nil {
		return
	}
	defer release(arr1)
	logRaw := func(tag string, r NapiValue, cerr error) {
		if cerr != nil {
			release(r)
			diagLog(fmt.Sprintf("diagMember %s %s err=%v", groupCode, tag, cerr))
			return
		}
		v, werr := awaitIfNeeded(a.napi, a.ser, r)
		if werr != nil || v == 0 {
			release(v)
			diagLog(fmt.Sprintf("diagMember %s %s await err=%v", groupCode, tag, werr))
			return
		}
		raw, serr := a.ser.serValue(v, 0, map[uintptr]bool{})
		release(v)
		if serr != nil {
			return
		}
		if b, merr := json.Marshal(raw); merr == nil {
			diagLog(fmt.Sprintf("diagMember %s %s json=%s", groupCode, tag, truncateRunes(string(b), 500)))
		}
	}
	for _, f := range []bool{false, true} {
		bv, berr := a.ser.jsBool(f)
		if berr != nil {
			continue
		}
		r, cerr := a.napi.CallMethod(svc, "getMemberInfo", gcV, arr1, bv)
		release(bv)
		logRaw(fmt.Sprintf("getMemberInfo(force=%v)", f), r, cerr)
	}
	if r, cerr := a.napi.CallMethod(svc, "getMemberInfoCache", gcV, uidV); true {
		logRaw("getMemberInfoCache(gc,uid)", r, cerr)
	}
	if r, cerr := a.napi.CallMethod(svc, "getMemberInfoCache", gcV, arr1); true {
		logRaw("getMemberInfoCache(gc,[uid])", r, cerr)
	}
	if r, cerr := a.napi.CallMethod(svc, "getMemberCommonInfo", uidV); true {
		logRaw("getMemberCommonInfo(uid)", r, cerr)
	}
	if r, cerr := a.napi.CallMethod(svc, "getMemberExtInfo", uidV); true {
		logRaw("getMemberExtInfo(uid)", r, cerr)
	}
	if r, cerr := a.napi.CallMethod(svc, "getGroupMemberCardInfo", uidV); true {
		logRaw("getGroupMemberCardInfo(uid)", r, cerr)
	}
}

// memberInfoChunk calls getMemberInfo for one batch of uids and returns the
// infos it carried; ok is false when the response has no usable member list.
func (a *groupAtom) memberInfoChunk(svc NapiValue, gcV NapiValue, groupCode string, uids []string, force bool) ([]any, bool) {
	uidsV, err := a.strArray(uids)
	if err != nil {
		return nil, false
	}
	defer release(uidsV)
	fb, err := a.ser.jsBool(force)
	if err != nil {
		return nil, false
	}
	defer release(fb)
	r, err := a.napi.CallMethod(svc, "getMemberInfo", gcV, uidsV, fb)
	if err != nil {
		diagLog(fmt.Sprintf("enrichMembers getMemberInfo %s n=%d err=%v", groupCode, len(uids), err))
		return nil, false
	}
	v, err := awaitIfNeeded(a.napi, a.ser, r)
	if err != nil || v == 0 {
		release(v)
		diagLog(fmt.Sprintf("enrichMembers getMemberInfo %s n=%d await err=%v", groupCode, len(uids), err))
		return nil, false
	}
	raw, serr := a.ser.serValue(v, 0, map[uintptr]bool{})
	release(v)
	if serr != nil {
		diagLog(fmt.Sprintf("enrichMembers getMemberInfo %s n=%d ser err=%v", groupCode, len(uids), serr))
		return nil, false
	}
	if len(uids) <= 10 {
		if b, merr := json.Marshal(raw); merr == nil {
			diagLog(fmt.Sprintf("enrichMembers getMemberInfo %s n=%d json=%s", groupCode, len(uids), truncateRunes(string(b), 500)))
		}
	}
	out := a.memberListReplyRaw(raw)
	m, _ := out.(map[string]any)
	if m == nil {
		return nil, false
	}
	if arr, ok := m["members"].([]any); ok && len(arr) > 0 {
		return arr, true
	}
	return nil, false
}

// memberListCall runs one member-list request and returns the shaped reply plus
// the number of members it carried, logging the raw JSON so an unexpected
// shape (e.g. infos as Map) is visible instead of looking like an empty list.
func (a *groupAtom) memberListCall(svc NapiValue, method string, gcV NapiValue, groupCode string, force bool) (any, int) {
	fb, err := a.ser.jsBool(force)
	if err != nil {
		return nil, 0
	}
	defer release(fb)
	r, err := a.napi.CallMethod(svc, method, gcV, fb)
	if err != nil {
		diagLog(fmt.Sprintf("memberList %s %s err=%v", method, groupCode, err))
		return nil, 0
	}
	v, err := awaitIfNeeded(a.napi, a.ser, r)
	if err != nil {
		release(v)
		diagLog(fmt.Sprintf("memberList %s %s await err=%v", method, groupCode, err))
		return nil, 0
	}
	if v == 0 {
		diagLog(fmt.Sprintf("memberList %s %s nullish value", method, groupCode))
		return nil, 0
	}
	raw, serr := a.ser.serValue(v, 0, map[uintptr]bool{})
	release(v)
	if serr != nil {
		diagLog(fmt.Sprintf("memberList %s %s ser err=%v", method, groupCode, serr))
		return nil, 0
	}
	if b, merr := json.Marshal(raw); merr == nil {
		diagLog(fmt.Sprintf("memberList %s %s force=%v json=%s", method, groupCode, force, truncateRunes(string(b), 500)))
	}
	out := a.memberListReplyRaw(raw)
	return out, countMembers(out)
}

func countMembers(out any) int {
	m, _ := out.(map[string]any)
	if m == nil {
		return 0
	}
	if arr, ok := m["members"].([]any); ok {
		return len(arr)
	}
	if res, ok := m["result"].(map[string]any); ok {
		if arr, ok := res["infos"].([]any); ok {
			return len(arr)
		}
	}
	return 0
}

func (a *groupAtom) memberListReply(v NapiValue) any {
	raw, err := a.ser.serValue(v, 0, map[uintptr]bool{})
	if err != nil {
		return nil
	}
	return a.memberListReplyRaw(raw)
}

func (a *groupAtom) memberListReplyRaw(raw any) any {
	m, _ := raw.(map[string]any)
	if m == nil {
		return raw
	}
	if infos, ok := m["infos"].([]any); ok {
		return map[string]any{"errCode": m["errCode"], "errMsg": m["errMsg"], "members": infos}
	}
	if arr, ok := m["members"].([]any); ok {
		return map[string]any{"errCode": m["errCode"], "errMsg": m["errMsg"], "members": arr}
	}
	res, _ := m["result"].(map[string]any)
	if res == nil {
		return m
	}
	if infos, ok := res["infos"].([]any); ok {
		return map[string]any{"errCode": m["errCode"], "errMsg": m["errMsg"], "members": infos}
	}
	// Linux QQ 3.2.x's getAllMemberList result carries ids: [{index, uid}, ...].
	if ids, ok := res["ids"].([]any); ok {
		members := make([]any, 0, len(ids))
		for _, e := range ids {
			em, _ := e.(map[string]any)
			if em == nil {
				continue
			}
			uid := a.toStr(em["uid"])
			if uid == "" {
				continue
			}
			members = append(members, map[string]any{"uid": uid})
		}
		return map[string]any{"errCode": m["errCode"], "errMsg": m["errMsg"], "members": members}
	}
	return m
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

// groupMemberFast returns one member without walking the group list. It reads
// mi:<group>:<uid> from gcache and, on a miss, asks only that uid through
// getMemberInfoCache. A miss returns an empty members list so the host can
// decide whether to fall back; this atom never calls the slow full-list path.
func (a *groupAtom) groupMemberFast(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	empty := map[string]any{"errCode": 0, "errMsg": "", "members": []any{}}
	groupCode := argString(args, 0)
	uid := argString(args, 1)
	if groupCode == "" || uid == "" {
		return empty, nil
	}
	key := "mi:" + groupCode + ":" + uid
	if v, ok := a.gcache.Load(key); ok {
		if mi, ok2 := v.(map[string]any); ok2 && len(mi) > 0 {
			return map[string]any{"errCode": 0, "errMsg": "", "members": []any{a.normalizeFastMember(mi, uid)}}, nil
		}
	}
	if a.napi == nil {
		return empty, nil
	}
	if err := ensureJSQueue(a.napi); err != nil {
		return empty, nil
	}
	svc, err := a.groupService()
	if err != nil {
		return empty, nil
	}
	defer release(svc)
	gcV, err := a.napi.String(groupCode)
	if err != nil {
		return empty, nil
	}
	defer release(gcV)
	uidV, err := a.napi.String(uid)
	if err != nil {
		return empty, nil
	}
	r, cerr := a.napi.CallMethod(svc, "getMemberInfoCache", gcV, uidV)
	release(uidV)
	if cerr != nil {
		release(r)
		return empty, nil
	}
	v, werr := awaitIfNeededTimeout(a.napi, a.ser, r, memberFastAwaitTimeout)
	if werr != nil || v == 0 {
		release(v)
		return empty, nil
	}
	miObj, merr := a.napi.GetNamedProperty(v, "memberInfo")
	release(v)
	if merr != nil || miObj == 0 || isNullishValue(a.napi, miObj) {
		release(miObj)
		return empty, nil
	}
	sJSON, jerr := callJSString(a.napi, jsPickMemberFn, miObj)
	release(miObj)
	if jerr != nil || sJSON == "" {
		return empty, nil
	}
	mi := map[string]any{}
	if json.Unmarshal([]byte(sJSON), &mi) != nil || len(mi) == 0 {
		return empty, nil
	}
	mi = a.normalizeFastMember(mi, uid)
	if a.toStr(mi["uin"]) == "" {
		if cached, ok := a.gcache.Load("uin:" + uid); ok {
			if s, ok2 := cached.(string); ok2 && s != "" {
				mi["uin"] = s
			}
		}
	}
	a.gcache.Store(key, mi)
	if uin := a.toStr(mi["uin"]); uin != "" {
		a.gcache.Store("uin:"+uid, uin)
	}
	diagLog(fmt.Sprintf("groupMemberFast %s %s ok", groupCode, uid))
	return map[string]any{"errCode": 0, "errMsg": "", "members": []any{mi}}, nil
}

// normalizeFastMember makes a cached member safe for the host's typed decode:
// role is numeric even in older entries that stored it as a string, and uid is
// always present.
func (a *groupAtom) normalizeFastMember(mi map[string]any, uid string) map[string]any {
	out := make(map[string]any, len(mi))
	for k, v := range mi {
		out[k] = v
	}
	if a.toStr(out["uid"]) == "" {
		out["uid"] = uid
	}
	switch r := out["role"].(type) {
	case string:
		if n, err := strconv.ParseInt(strings.TrimSpace(r), 10, 32); err == nil {
			out["role"] = n
		} else {
			out["role"] = int64(0)
		}
	case float64:
		out["role"] = int64(r)
	}
	return out
}

const (
	groupBatchBudget   = 3 * time.Second
	groupDetailMissTTL = 60 * time.Second
	groupDetailTTL     = 30 * time.Minute
)

// groupDetails returns cached detail fields and schedules missing codes for a
// bounded background worker; it never waits on native detail promises.
func (a *groupAtom) groupDetails(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	codes := argStrings(args, 0)
	out := make(map[string]any, len(codes))
	missing := make([]string, 0)
	now := time.Now().Unix()
	for _, code := range codes {
		if code == "" {
			continue
		}
		if v, ok := a.gdetailCache.Load(code); ok {
			if ent, ok := v.(gdetailEntry); ok && now < ent.exp && groupEntryComplete(ent.value) {
				out[code] = ent.value
				continue
			}
		}
		missing = append(missing, code)
	}
	if len(missing) > 0 && a.napi != nil {
		a.enqueueGroupBatch(missing)
	}
	return out, nil
}

func (a *groupAtom) enqueueGroupDetail(code string) {
	if code == "" {
		return
	}
	if exp, ok := a.gdetailMiss.Load(code); ok {
		if t, ok := exp.(int64); ok && time.Now().Unix() < t {
			return
		}
	}
	if _, loaded := a.gdetailInFlight.LoadOrStore(code, true); loaded {
		return
	}
	a.gdetailOnce.Do(func() {
		a.gdetailQueue = make(chan gdetailJob, 512)
		for i := 0; i < 6; i++ {
			go a.gdetailLoop()
		}
	})
	select {
	case a.gdetailQueue <- gdetailJob{code: code}:
	default:
		a.gdetailInFlight.Delete(code)
	}
}

func (a *groupAtom) gdetailLoop() {
	for job := range a.gdetailQueue {
		a.fillGroupDetail(job.code)
	}
}

func (a *groupAtom) markGroupDetailMiss(code string) {
	a.gdetailMiss.Store(code, time.Now().Add(groupDetailMissTTL).Unix())
	diagLog(fmt.Sprintf("groupDetails miss code=%s", code))
}

// groupDetailForFill fetches one group's native detail via a temporary listener.
func (a *groupAtom) groupDetailForFill(svc NapiValue, code string) (map[string]any, error) {
	ch, cleanup, err := a.tempListener(svc, "addKernelGroupListener", "removeKernelGroupListener", "onGroupDetailInfoChange")
	if err != nil {
		return nil, err
	}
	defer cleanup()
	gcV, err := a.napi.String(code)
	if err != nil {
		return nil, err
	}
	defer release(gcV)
	twoV, err := a.napi.Int32(2)
	if err != nil {
		return nil, err
	}
	defer release(twoV)
	if rr, rerr := a.napi.CallMethod(svc, "getGroupDetailInfo", gcV, twoV); rerr != nil {
		return nil, rerr
	} else {
		release(rr)
	}
	deadline := time.Now().Add(8 * time.Second)
	for {
		remain := time.Until(deadline)
		if remain <= 0 {
			return nil, fmt.Errorf("group detail timeout")
		}
		select {
		case ev := <-ch:
			if ev == nil || len(ev.Args) == 0 {
				continue
			}
			infoV, aerr := a.napi.argToValue(ev.Args[0])
			if aerr != nil {
				continue
			}
			detail, serr := a.ser.serValue(infoV, 0, map[uintptr]bool{})
			release(infoV)
			if serr != nil {
				continue
			}
			m, _ := detail.(map[string]any)
			if m != nil && a.toStr(m["groupCode"]) == code {
				return m, nil
			}
		case <-time.After(remain):
			return nil, fmt.Errorf("group detail timeout")
		}
	}
}

func pickGroupFillFields(detail map[string]any, pick map[string]any) {
	for _, k := range []string{"groupCreateTime", "groupGrade", "groupMemo", "richFingerMemo", "shutUpAllTimestamp", "groupName"} {
		if v, ok := detail[k]; ok && v != nil {
			pick[k] = v
		}
	}
}

// parseGroupListenerEvent extracts a group info map from listener arguments.
func (a *groupAtom) parseGroupListenerEvent(ev *CallbackEvent, code string) map[string]any {
	if ev == nil || len(ev.Args) == 0 {
		return nil
	}
	for _, raw := range ev.Args {
		infoV, err := a.napi.argToValue(raw)
		if err != nil {
			continue
		}
		val, serr := a.ser.serValue(infoV, 0, map[uintptr]bool{})
		release(infoV)
		if serr != nil {
			continue
		}
		m, _ := val.(map[string]any)
		if m == nil {
			continue
		}
		if code == "" || a.toStr(m["groupCode"]) == code {
			return m
		}
	}
	return nil
}

// groupAllInfoForFill listens for onGroupAllInfoChange after getGroupAllInfo.
func (a *groupAtom) groupAllInfoForFill(svc NapiValue, code string) (map[string]any, error) {
	ch, cleanup, err := a.tempListener(svc, "addKernelGroupListener", "removeKernelGroupListener", "onGroupAllInfoChange")
	if err != nil {
		return nil, err
	}
	defer cleanup()
	gcV, err := a.napi.String(code)
	if err != nil {
		return nil, err
	}
	defer release(gcV)
	srcV, err := a.napi.Int32(4)
	if err != nil {
		return nil, err
	}
	defer release(srcV)
	if rr, rerr := a.napi.CallMethod(svc, "getGroupAllInfo", gcV, srcV); rerr != nil {
		return nil, rerr
	} else {
		release(rr)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		remain := time.Until(deadline)
		if remain <= 0 {
			return nil, fmt.Errorf("group all info timeout")
		}
		select {
		case ev := <-ch:
			if m := a.parseGroupListenerEvent(ev, code); m != nil {
				return m, nil
			}
		case <-time.After(remain):
			return nil, fmt.Errorf("group all info timeout")
		}
	}
}

func (a *groupAtom) fillGroupDetail(code string) {
	defer a.gdetailInFlight.Delete(code)
	svc, err := a.groupService()
	if err != nil {
		a.markGroupDetailMiss(code)
		return
	}
	pick := make(map[string]any, 6)
	var aerr error
	if allInfo, e := a.groupAllInfoForFill(svc, code); e == nil {
		pickGroupFillFields(allInfo, pick)
		if groupEntryComplete(pick) {
			release(svc)
			a.storeGroupDetail(code, pick)
			return
		}
	} else {
		aerr = e
	}
	detail, derr := a.groupDetailForFill(svc, code)
	release(svc)
	if derr == nil {
		pickGroupFillFields(detail, pick)
	}
	if !groupEntryComplete(pick) {
		diagLog(fmt.Sprintf("groupDetails incomplete code=%s allerr=%v detailerr=%v keys=%d", code, aerr, derr, len(pick)))
		a.markGroupDetailMiss(code)
		return
	}
	a.storeGroupDetail(code, pick)
}

func (a *groupAtom) storeGroupDetail(code string, pick map[string]any) {
	a.gdetailCache.Store(code, gdetailEntry{value: pick, exp: time.Now().Add(groupDetailTTL).Unix()})
	diagLog(fmt.Sprintf("groupDetails filled code=%s memo=%q desc=%q level=%v create=%v", code, a.toStr(pick["groupMemo"]), a.toStr(pick["richFingerMemo"]), pick["groupGrade"], pick["groupCreateTime"]))
}

// groupEntryComplete reports whether a detail entry carries every target field.
func groupEntryComplete(v any) bool {
	m, _ := v.(map[string]any)
	if m == nil {
		return false
	}
	for _, k := range []string{"groupCreateTime", "groupGrade", "groupMemo", "richFingerMemo", "shutUpAllTimestamp"} {
		if _, ok := m[k]; !ok {
			return false
		}
	}
	return true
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
	force := a.argBool(args, 1)
	key := "detail:" + groupCode
	if !force {
		if v, ok := a.gcache.Load(key); ok {
			return v, nil
		}
	}
	res, err := a.groupDetailSync(groupCode)
	if err != nil {
		return nil, err
	}
	a.gcache.Store(key, res)
	return res, nil
}

func (a *groupAtom) groupDetailSync(groupCode string) (any, error) {
	diagLog(fmt.Sprintf("groupDetailInfo group=%s start", groupCode))
	svc, err := a.groupService()
	if err != nil {
		return nil, err
	}
	defer release(svc)
	ch, cleanup, err := a.tempListener(svc, "addKernelGroupListener", "removeKernelGroupListener", "onGroupDetailInfoChange")
	if err != nil {
		return nil, err
	}
	defer cleanup()
	gcV, err := a.napi.String(groupCode)
	if err != nil {
		return nil, err
	}
	defer release(gcV)
	twoV, err := a.napi.Int32(2)
	if err != nil {
		return nil, err
	}
	defer release(twoV)
	if rr, rerr := a.napi.CallMethod(svc, "getGroupDetailInfo", gcV, twoV); rerr != nil {
		return nil, rerr
	} else {
		release(rr)
	}
	select {
	case ev := <-ch:
		if ev == nil || len(ev.Args) == 0 {
			return nil, fmt.Errorf("group detail callback empty")
		}
		infoV, err := a.napi.argToValue(ev.Args[0])
		if err != nil {
			return nil, err
		}
		detail, serr := a.ser.serValue(infoV, 0, map[uintptr]bool{})
		release(infoV)
		if serr != nil {
			return nil, serr
		}
		if b, jerr := json.Marshal(detail); jerr == nil {
			diagLog(fmt.Sprintf("groupDetailInfo group=%s raw=%s", groupCode, truncateRunes(string(b), 600)))
		}
		return map[string]any{"detail": detail}, nil
	case <-time.After(listenerWait):
		return nil, fmt.Errorf("getGroupDetailInfo timeout")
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
	count := argInt(args, 1)
	return a.bulletinSync(groupCode, count)
}

// bulletinSync waits for the listener callback and returns its reply or the
// underlying failure, never a placeholder that looks like an empty list.
func (a *groupAtom) bulletinSync(groupCode string, count int) (any, error) {
	psKey, err := a.qunPSkey()
	if err != nil {
		return nil, err
	}
	if psKey == "" {
		return nil, fmt.Errorf("qun pskey empty")
	}
	diagLog(fmt.Sprintf("bulletinSync group=%s pskeyLen=%d", groupCode, len(psKey)))
	svc, err := a.groupService()
	if err != nil {
		return nil, err
	}
	defer release(svc)
	if err := a.ser.hasMethod(svc, "getGroupBulletinList"); err != nil {
		return nil, err
	}
	ch, cleanup, err := a.tempListener(svc, "addKernelGroupListener", "removeKernelGroupListener", "onGetGroupBulletinListResult")
	if err != nil {
		return nil, err
	}
	defer cleanup()
	paramsV, err := a.bulletinParams(count)
	if err != nil {
		return nil, err
	}
	defer release(paramsV)
	gcV, err := a.napi.String(groupCode)
	if err != nil {
		return nil, err
	}
	defer release(gcV)
	psV, err := a.napi.String(psKey)
	if err != nil {
		return nil, err
	}
	defer release(psV)
	emptyV, err := a.napi.String("")
	if err != nil {
		return nil, err
	}
	defer release(emptyV)
	if rr, rerr := a.napi.CallMethod(svc, "getGroupBulletinList", gcV, psV, emptyV, paramsV); rerr != nil {
		return nil, rerr
	} else {
		release(rr)
	}
	select {
	case ev := <-ch:
		return a.bulletinReply(ev)
	case <-time.After(listenerWait):
		return nil, fmt.Errorf("getGroupBulletinList timeout")
	}
}

func (a *groupAtom) bulletinParams(count int) (NapiValue, error) {
	obj, err := a.napi.Object()
	if err != nil {
		return 0, err
	}
	if count <= 0 {
		count = 20
	}
	if count > 100 {
		count = 100
	}
	if err := a.ser.setInt(obj, "startIndex", -1); err != nil {
		return 0, err
	}
	if err := a.ser.setInt(obj, "num", count); err != nil {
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

func (a *groupAtom) bulletinReply(ev *CallbackEvent) (any, error) {
	if ev == nil || len(ev.Args) < 3 {
		diagLog(fmt.Sprintf("bulletinReply short ev=%v argc=%d", ev != nil, arglen(ev)))
		return nil, fmt.Errorf("bulletin callback missing args argc=%d", arglen(ev))
	}
	resultV, err := a.napi.argToValue(ev.Args[2])
	if err != nil {
		return nil, err
	}
	m, err := a.ser.serValue(resultV, 0, map[uintptr]bool{})
	release(resultV)
	if err != nil {
		return nil, err
	}
	if b, jerr := json.Marshal(m); jerr == nil {
		diagLog(fmt.Sprintf("bulletinReply raw=%s", truncateRunes(string(b), 500)))
	}
	obj, _ := m.(map[string]any)
	if obj == nil {
		obj = map[string]any{}
	}
	feeds, _ := obj["feeds"].([]any)
	if feeds == nil {
		feeds = []any{}
	}
	// inst carries the new-member notices; the host merges both collections.
	inst, _ := obj["inst"].([]any)
	if inst == nil {
		inst = []any{}
	}
	return map[string]any{"feeds": feeds, "inst": inst}, nil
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
	opts := map[string]any{}
	if len(args) > 3 {
		if m, ok := args[3].(map[string]any); ok {
			opts = m
		}
	}
	return a.bulletinPublish(groupCode, text, imagePath, opts)
}

// bulletinPublish picks the native call for plain notices and the qun web
// endpoint when edit-card/popup/new-member switches are present.
func (a *groupAtom) bulletinPublish(groupCode, text, imagePath string, opts map[string]any) (any, error) {
	if noticeHasKey(opts, "type", "send_to_new_members", "is_show_edit_card", "tip_window_type") {
		return a.bulletinWebPublish(groupCode, text, imagePath, opts)
	}
	pinned := noticeOptInt(opts, "pinned", 0)
	confirm := noticeOptInt(opts, "confirm_required", 0)
	return a.bulletinNativePublish(groupCode, text, imagePath, pinned, confirm)
}

// bulletinNativePublish runs the whole publish synchronously so pskey, upload
// and publish failures surface to the caller instead of a fake result 0.
func (a *groupAtom) bulletinNativePublish(groupCode, text, imagePath string, pinned, confirmRequired int) (any, error) {
	psKey, err := a.qunPSkey()
	if err != nil {
		return nil, err
	}
	if psKey == "" {
		return nil, fmt.Errorf("qun pskey empty")
	}
	diagLog(fmt.Sprintf("bulletinPublish group=%s pskeyLen=%d textLen=%d image=%q", groupCode, len(psKey), len(text), imagePath))
	svc, err := a.groupService()
	if err != nil {
		return nil, err
	}
	defer release(svc)
	if err := a.ser.hasMethod(svc, "publishGroupBulletin"); err != nil {
		return nil, err
	}
	gcV, err := a.napi.String(groupCode)
	if err != nil {
		return nil, err
	}
	defer release(gcV)
	psV, err := a.napi.String(psKey)
	if err != nil {
		return nil, err
	}
	defer release(psV)
	// Optional image upload; picInfo defaults to null (no image).
	picInfo, err := a.napi.Null()
	if err != nil {
		return nil, err
	}
	if imagePath != "" {
		pv, uerr := a.uploadBulletinPic(svc, groupCode, psKey, imagePath)
		if uerr != nil {
			release(picInfo)
			return nil, uerr
		}
		release(picInfo)
		picInfo = pv
	}
	defer release(picInfo)
	dataV, err := a.bulletinData(text, picInfo, pinned, confirmRequired)
	if err != nil {
		return nil, err
	}
	defer release(dataV)
	r, err := a.napi.CallMethod(svc, "publishGroupBulletin", gcV, psV, dataV)
	if err != nil {
		return nil, err
	}
	v, err := a.awaitIfPromise(r)
	if err != nil {
		return nil, err
	}
	m, serr := a.ser.serValue(v, 0, map[uintptr]bool{})
	release(v)
	if serr != nil {
		return nil, serr
	}
	obj, _ := m.(map[string]any)
	if obj == nil {
		obj = map[string]any{}
	}
	result := a.toInt(obj["result"])
	errMsg := a.toStr(obj["errMsg"])
	diagLog(fmt.Sprintf("bulletinPublish group=%s result=%d errMsg=%q", groupCode, result, errMsg))
	return map[string]any{"result": result, "errMsg": errMsg}, nil
}

// uploadBulletinPic uploads one notice image and returns its native picInfo.
func (a *groupAtom) uploadBulletinPic(svc NapiValue, groupCode, psKey, imagePath string) (NapiValue, error) {
	if err := a.ser.hasMethod(svc, "uploadGroupBulletinPic"); err != nil {
		return 0, err
	}
	gcV, err := a.napi.String(groupCode)
	if err != nil {
		return 0, err
	}
	defer release(gcV)
	psV, err := a.napi.String(psKey)
	if err != nil {
		return 0, err
	}
	defer release(psV)
	ipV, err := a.napi.String(imagePath)
	if err != nil {
		return 0, err
	}
	defer release(ipV)
	ur, err := a.napi.CallMethod(svc, "uploadGroupBulletinPic", gcV, psV, ipV)
	if err != nil {
		return 0, err
	}
	uv, err := a.awaitIfPromise(ur)
	if err != nil {
		return 0, err
	}
	defer release(uv)
	if n, ok := a.ser.readIntField(uv, "errCode"); ok && n != 0 {
		return 0, fmt.Errorf("uploadGroupBulletinPic errCode=%d", n)
	}
	pv, perr := a.napi.GetNamedProperty(uv, "picInfo")
	if perr != nil || pv == 0 {
		release(pv)
		return 0, fmt.Errorf("uploadGroupBulletinPic missing picInfo")
	}
	return pv, nil
}

// bulletinWebPublish posts the notice through qun.qq.com, which is the only
// route that applies edit-card, popup and new-member flags.
func (a *groupAtom) bulletinWebPublish(groupCode, text, imagePath string, opts map[string]any) (any, error) {
	typeVal := noticeOptInt(opts, "type", 0)
	if v, ok := opts["send_to_new_members"].(bool); ok && v && typeVal == 0 {
		typeVal = 20
	}
	if typeVal == 0 {
		typeVal = 1
	}
	pinned := noticeOptInt(opts, "pinned", 0)
	isShow := noticeOptInt(opts, "is_show_edit_card", 1)
	tip := noticeOptInt(opts, "tip_window_type", 1)
	confirm := noticeOptInt(opts, "confirm_required", 1)

	picID, imgW, imgH := "", 0, 0
	if imagePath != "" {
		psKey, err := a.qunPSkey()
		if err != nil {
			return nil, err
		}
		if psKey == "" {
			return nil, fmt.Errorf("qun pskey empty")
		}
		svc, err := a.groupService()
		if err != nil {
			return nil, err
		}
		pv, uerr := a.uploadBulletinPic(svc, groupCode, psKey, imagePath)
		release(svc)
		if uerr != nil {
			return nil, uerr
		}
		m, serr := a.ser.serValue(pv, 0, map[uintptr]bool{})
		release(pv)
		if serr != nil {
			return nil, serr
		}
		if pi, ok := m.(map[string]any); ok {
			picID = a.toStr(pi["id"])
			imgW = a.toInt(pi["width"])
			imgH = a.toInt(pi["height"])
		}
	}
	cookie, _, err := a.honorCookies(a.selfUinGlobal())
	if err != nil {
		return nil, err
	}
	skey, pskey := noticeCookiePair(cookie)
	if pskey == "" {
		pskey = skey
	}
	settings, _ := json.Marshal(map[string]int{
		"is_show_edit_card": isShow,
		"tip_window_type":   tip,
		"confirm_required":  confirm,
	})
	form := url.Values{}
	form.Set("qid", groupCode)
	form.Set("bkn", noticeBkn(skey))
	form.Set("text", text)
	form.Set("pinned", strconv.Itoa(pinned))
	form.Set("type", strconv.Itoa(typeVal))
	form.Set("settings", string(settings))
	if picID != "" {
		form.Set("pic", picID)
		form.Set("imgWidth", strconv.Itoa(imgW))
		form.Set("imgHeight", strconv.Itoa(imgH))
	}
	endpoint := "add_qun_notice"
	if typeVal == 20 {
		endpoint = "add_qun_instruction"
	}
	u := "https://web.qun.qq.com/cgi-bin/announce/" + endpoint + "?bkn=" + url.QueryEscape(noticeBkn(pskey))
	req, err := http.NewRequest("POST", u, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Referer", "https://web.qun.qq.com/mannounce/index.html?_wv=1031&_bid=148")
	req.Header.Set("Cookie", cookie)
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, rerr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if rerr != nil {
		return nil, rerr
	}
	var ret struct {
		Ec int    `json:"ec"`
		Em string `json:"em"`
	}
	if jerr := json.Unmarshal(body, &ret); jerr != nil {
		return nil, fmt.Errorf("group notice web: bad reply status=%d", resp.StatusCode)
	}
	if ret.Ec != 0 {
		return nil, fmt.Errorf("group notice web: ec=%d em=%s", ret.Ec, ret.Em)
	}
	diagLog(fmt.Sprintf("bulletinWebPublish group=%s type=%d pinned=%d settings=%s", groupCode, typeVal, pinned, settings))
	return map[string]any{"result": 0, "errMsg": ""}, nil
}

// noticeHasKey reports whether any named option was supplied by the caller.
func noticeHasKey(m map[string]any, keys ...string) bool {
	for _, k := range keys {
		if _, ok := m[k]; ok {
			return true
		}
	}
	return false
}

// noticeOptInt reads an option that may arrive as a JSON number or string.
func noticeOptInt(m map[string]any, key string, def int) int {
	v, ok := m[key]
	if !ok || v == nil {
		return def
	}
	switch t := v.(type) {
	case float64:
		return int(t)
	case int:
		return t
	case string:
		if n, err := strconv.Atoi(t); err == nil {
			return n
		}
	}
	return def
}

// noticeCookiePair splits skey and p_skey out of a cookie header string.
func noticeCookiePair(cookie string) (string, string) {
	skey, pskey := "", ""
	for _, part := range strings.Split(cookie, ";") {
		part = strings.TrimSpace(part)
		if strings.HasPrefix(part, "skey=") {
			skey = strings.TrimPrefix(part, "skey=")
		} else if strings.HasPrefix(part, "p_skey=") {
			pskey = strings.TrimPrefix(part, "p_skey=")
		}
	}
	return skey, pskey
}

// noticeBkn reproduces the QQ web bkn hash from a skey/pskey value.
func noticeBkn(skey string) string {
	var hash int32 = 5381
	for i := 0; i < len(skey); i++ {
		hash = hash + ((hash << 5) + int32(skey[i]))
	}
	return strconv.Itoa(int(hash & 0x7fffffff))
}

func (a *groupAtom) bulletinData(text string, picInfo NapiValue, pinned, confirmRequired int) (NapiValue, error) {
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
	if err := a.ser.setInt(obj, "pinned", pinned); err != nil {
		return 0, err
	}
	if err := a.ser.setInt(obj, "confirmRequired", confirmRequired); err != nil {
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
	res, err := a.ser.callAndSer(svc, "setMemberShutUp", gcV, listV)
	diagLog(fmt.Sprintf("setMemberShutUp group=%s items=%d result=%v err=%v", groupCode, len(items), res, err))
	return res, err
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
	res, err := a.ser.callAndSer(svc, "setGroupShutUp", gcV, sb)
	diagLog(fmt.Sprintf("setGroupShutUp group=%s enable=%v result=%v err=%v", groupCode, shutUp, res, err))
	return res, err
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
	res, err := a.ser.callAndSer(svc, "modifyGroupName", gcV, gnV, nb)
	diagLog(fmt.Sprintf("modifyGroupName group=%s name=%q normal=%v result=%v err=%v", groupCode, groupName, isNormalMember, res, err))
	return res, err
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
	res, err := a.ser.callAndSer(svc, "modifyMemberCardName", gcV, uidV, cnV)
	diagLog(fmt.Sprintf("modifyMemberCardName group=%s uid=%s card=%q result=%v err=%v", groupCode, uid, cardName, res, err))
	return res, err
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
	res, err := a.ser.callAndSer(svc, "modifyMemberRole", gcV, uidV, rv)
	diagLog(fmt.Sprintf("modifyMemberRole group=%s uid=%s role=%d result=%v err=%v", groupCode, uid, role, res, err))
	return res, err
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
	if groupCode == "" {
		return nil, fmt.Errorf("groupHonorList: missing group code")
	}
	numeric := argInt(args, 1)
	// The host may pass the uin as a string or a number; both are accepted.
	uin := honorArgUin(args, 2, a.selfUinGlobal())
	path, listKey := a.honorPath(numeric, groupCode)
	if path == "" {
		return nil, fmt.Errorf("groupHonorList: unsupported honor category %d", numeric)
	}
	if uin == "" {
		return nil, fmt.Errorf("groupHonorList: no self uin for honor cookies")
	}
	cookie, bkn, err := a.honorCookies(uin)
	if err != nil || cookie == "" {
		if err == nil {
			err = fmt.Errorf("empty cookie")
		}
		diagLog(fmt.Sprintf("groupHonorList cookie failed group=%s cat=%d uin=%s err=%v", groupCode, numeric, uin, err))
		return nil, fmt.Errorf("groupHonorList: honor cookies: %w", err)
	}
	diagLog(fmt.Sprintf("groupHonorList cookie ok group=%s cat=%d uin=%s names=[%s] bknLen=%d",
		groupCode, numeric, uin, honorCookieNames(cookie), len(bkn)))

	body, status, err := a.honorFetch(groupCode, numeric, cookie)
	if err == nil {
		list, perr := a.honorParse(body, numeric)
		if perr == nil {
			diagLog(fmt.Sprintf("groupHonorList modern ok group=%s cat=%d n=%d", groupCode, numeric, len(list)))
			return map[string]any{"list": list}, nil
		}
		err = perr
	} else if status != 0 {
		err = fmt.Errorf("status=%d %w", status, err)
	}
	diagLog(fmt.Sprintf("groupHonorList modern failed group=%s cat=%d err=%v", groupCode, numeric, err))

	lbody, lstatus, lerr := a.honorLegacyFetch(path, bkn, cookie)
	if lerr == nil {
		list, perr := a.honorParseLegacy(lbody, listKey)
		if perr == nil {
			diagLog(fmt.Sprintf("groupHonorList legacy ok group=%s cat=%d n=%d", groupCode, numeric, len(list)))
			return map[string]any{"list": list}, nil
		}
		lerr = perr
	} else if lstatus != 0 {
		lerr = fmt.Errorf("status=%d %w", lstatus, lerr)
	}
	diagLog(fmt.Sprintf("groupHonorList legacy failed group=%s cat=%d err=%v", groupCode, numeric, lerr))
	return nil, fmt.Errorf("groupHonorList: modern: %v; legacy: %v", err, lerr)
}

// groupHonorAll fetches the four standard honor categories concurrently with
// one shared cookie/bkn build, so honorType=all costs one round-trip instead of
// four serial HTTP requests.
func (a *groupAtom) groupHonorAll(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	groupCode := argString(args, 0)
	if groupCode == "" {
		return nil, fmt.Errorf("groupHonorAll: missing group code")
	}
	uin := honorArgUin(args, 1, a.selfUinGlobal())
	if uin == "" {
		return nil, fmt.Errorf("groupHonorAll: no self uin for honor cookies")
	}
	cookie, bkn, err := a.honorCookies(uin)
	if err != nil || cookie == "" {
		if err == nil {
			err = fmt.Errorf("empty cookie")
		}
		return nil, fmt.Errorf("groupHonorAll: honor cookies: %w", err)
	}
	cats := []int{1, 2, 3, 6}
	type honorRes struct {
		cat  int
		list []any
		err  error
	}
	ch := make(chan honorRes, len(cats))
	for _, cat := range cats {
		go func(cat int) {
			path, listKey := a.honorPath(cat, groupCode)
			body, status, ferr := a.honorFetch(groupCode, cat, cookie)
			if ferr == nil {
				if list, perr := a.honorParse(body, cat); perr == nil {
					ch <- honorRes{cat: cat, list: list}
					return
				} else {
					ferr = perr
				}
			} else if status != 0 {
				ferr = fmt.Errorf("status=%d %w", status, ferr)
			}
			lbody, lstatus, lerr := a.honorLegacyFetch(path, bkn, cookie)
			if lerr == nil {
				if list, perr := a.honorParseLegacy(lbody, listKey); perr == nil {
					ch <- honorRes{cat: cat, list: list}
					return
				} else {
					lerr = perr
				}
			} else if lstatus != 0 {
				lerr = fmt.Errorf("status=%d %w", lstatus, lerr)
			}
			ch <- honorRes{cat: cat, err: fmt.Errorf("modern: %v; legacy: %v", ferr, lerr)}
		}(cat)
	}
	out := map[string]any{}
	for range cats {
		r := <-ch
		if r.err != nil {
			return nil, fmt.Errorf("honor category %d: %w", r.cat, r.err)
		}
		out[strconv.Itoa(r.cat)] = r.list
	}
	return map[string]any{"categories": out}, nil
}

// honorArgUin reads the uin argument, tolerating JSON numbers from the host.
func honorArgUin(args []any, i int, fallback string) string {
	if i >= 0 && i < len(args) {
		switch v := args[i].(type) {
		case string:
			if v != "" && v != "0" {
				return v
			}
		case float64:
			if v > 0 {
				return strconv.FormatInt(int64(v), 10)
			}
		case int64:
			if v > 0 {
				return strconv.FormatInt(v, 10)
			}
		case int:
			if v > 0 {
				return strconv.Itoa(v)
			}
		}
	}
	return fallback
}

// honorCookieNames lists only cookie names so secrets never reach the diag log.
func honorCookieNames(cookie string) string {
	names := []string{}
	for _, part := range strings.Split(cookie, ";") {
		name := strings.TrimSpace(part)
		if i := strings.IndexByte(name, '='); i > 0 {
			name = name[:i]
		}
		if name != "" {
			names = append(names, name)
		}
	}
	return strings.Join(names, ",")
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
		diagLog(fmt.Sprintf("honorCookies uin=%s clientKey err=%v", uin, err))
		return "", "", fmt.Errorf("no client key: %w", err)
	}
	ck, _ := clientKey.(string)
	if ck == "" {
		diagLog(fmt.Sprintf("honorCookies uin=%s clientKey empty", uin))
		return "", "", fmt.Errorf("no client key")
	}
	path := "/jump?ptlang=1033&clientuin=" + m.encodeURIComponent(uin) +
		"&clientkey=" + m.encodeURIComponent(ck) +
		"&u1=" + m.encodeURIComponent("https://qun.qq.com/"+uin+"/infocenter") +
		"&keyindex=19"
	skey, jumpUin, err := a.ptloginJump(path)
	if err != nil {
		diagLog(fmt.Sprintf("honorCookies uin=%s ptlogin err=%v", uin, err))
		return "", "", err
	}
	pskey := ""
	var pverr error
	if pv, err := m.qzonePSkeySync("qun.qq.com"); err == nil {
		pskey, _ = pv.(string)
	} else {
		pverr = err
	}
	if skey == "" && pskey == "" {
		diagLog(fmt.Sprintf("honorCookies uin=%s no skey/pskey pskeyErr=%v", uin, pverr))
		return "", "", fmt.Errorf("ptlogin yielded no skey and pskey missing: %v", pverr)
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
	bkn := strconv.Itoa(int(hash & 0x7fffffff))
	diagLog(fmt.Sprintf("honorCookies uin=%s jumpUin=%q skeyLen=%d pskeyLen=%d pskeyErr=%v bknLen=%d",
		uin, jumpUin, len(skey), len(pskey), pverr, len(bkn)))
	return strings.Join(parts, "; "), bkn, nil
}

// ptloginJump follows the ssl.ptlogin2.qq.com jump and pulls skey + jump uin from
// the Set-Cookie headers (the same regexes goq ran).
func (a *groupAtom) ptloginJump(path string) (string, string, error) {
	// Do not follow the jump redirect: skey/uin arrive as Set-Cookie on the
	// 302 response itself, and Go drops intermediate cookies when following.
	client := &http.Client{
		Timeout: 10 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	req, err := http.NewRequest("GET", "https://ssl.ptlogin2.qq.com"+path, nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0")
	req.Header.Set("Referer", "https://qun.qq.com/")
	t0 := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		diagLog(fmt.Sprintf("honor ptlogin err cost=%dms err=%v", time.Since(t0).Milliseconds(), err))
		return "", "", err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	skey, jumpUin := "", ""
	cookies := resp.Header.Values("Set-Cookie")
	for _, c := range cookies {
		if skey == "" {
			skey = cookieValue(c, "skey")
		}
		if jumpUin == "" {
			jumpUin = cookieValue(c, "uin")
		}
	}
	diagLog(fmt.Sprintf("honor ptlogin status=%d cost=%dms setCookieN=%d skeyLen=%d jumpUin=%q",
		resp.StatusCode, time.Since(t0).Milliseconds(), len(cookies), len(skey), jumpUin))
	return skey, jumpUin, nil
}

// honorFetch requests the qun.qq.com interactive honor page. It serves
// window.__INITIAL_STATE__ JSON and is the endpoint current QQ clients use.
func (a *groupAtom) honorFetch(groupCode string, numeric int, cookie string) ([]byte, int, error) {
	u := "https://qun.qq.com/interactive/honorlist?gc=" + url.QueryEscape(groupCode) +
		"&type=" + strconv.Itoa(numeric)
	return a.honorHTTPGet(u, cookie, "honorFetch")
}

// honorLegacyFetch requests the old cgi JSON endpoint as a fallback.
func (a *groupAtom) honorLegacyFetch(path, bkn, cookie string) ([]byte, int, error) {
	u := "https://qun.qq.com" + path + "&bkn=" + url.QueryEscape(bkn)
	return a.honorHTTPGet(u, cookie, "honorLegacyFetch")
}

// honorHTTPGet performs one honor GET and logs status/url/error/body snippet.
func (a *groupAtom) honorHTTPGet(rawURL, cookie, tag string) ([]byte, int, error) {
	t0 := time.Now()
	client := &http.Client{Timeout: 10 * time.Second}
	req, err := http.NewRequest("GET", rawURL, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36")
	req.Header.Set("Accept", "text/html,application/json,*/*")
	req.Header.Set("Referer", "https://qun.qq.com/")
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	resp, err := client.Do(req)
	if err != nil {
		diagLog(fmt.Sprintf("%s err cost=%dms url=%s err=%v", tag, time.Since(t0).Milliseconds(), honorMaskURL(rawURL), err))
		return nil, 0, err
	}
	defer resp.Body.Close()
	body, rerr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	diagLog(fmt.Sprintf("%s status=%d cost=%dms len=%d rerr=%v url=%s body=%q",
		tag, resp.StatusCode, time.Since(t0).Milliseconds(), len(body), rerr, honorMaskURL(rawURL), truncateRunes(string(body), 500)))
	if rerr != nil {
		return body, resp.StatusCode, rerr
	}
	if resp.StatusCode != http.StatusOK {
		return body, resp.StatusCode, fmt.Errorf("http status %d", resp.StatusCode)
	}
	return body, resp.StatusCode, nil
}

// honorMaskURL hides the bkn token while keeping the URL shape visible.
func honorMaskURL(u string) string {
	i := strings.Index(u, "bkn=")
	if i < 0 {
		return u
	}
	j := i + len("bkn=")
	k := j
	for k < len(u) && u[k] != '&' {
		k++
	}
	if k == j {
		return u
	}
	return u[:j] + fmt.Sprintf("<%dbytes>", k-j) + u[k:]
}

// honorParse decodes window.__INITIAL_STATE__ from the interactive page.
// talkativeList answers type 1; actorList answers performer/legend/emotion.
func (a *groupAtom) honorParse(body []byte, numeric int) ([]any, error) {
	s := string(body)
	const marker = "__INITIAL_STATE__"
	i := strings.Index(s, marker)
	if i < 0 {
		return nil, fmt.Errorf("honor page has no %s body=%s", marker, truncateRunes(s, 500))
	}
	rest := strings.TrimLeft(s[i+len(marker):], " \t\r\n")
	if !strings.HasPrefix(rest, "=") {
		return nil, fmt.Errorf("honor page %s not followed by '=' body=%s", marker, truncateRunes(s, 500))
	}
	rest = strings.TrimLeft(rest[1:], " \t\r\n")
	var state struct {
		TalkativeList []map[string]any `json:"talkativeList"`
		ActorList     []map[string]any `json:"actorList"`
	}
	if err := json.NewDecoder(strings.NewReader(rest)).Decode(&state); err != nil {
		return nil, fmt.Errorf("honor state decode: %w body=%s", err, truncateRunes(s, 500))
	}
	list := state.ActorList
	if numeric == 1 {
		list = state.TalkativeList
	}
	out := make([]any, 0, len(list))
	for _, e := range list {
		out = append(out, a.honorItem(e))
	}
	return out, nil
}

// honorParseLegacy decodes the old cgi JSON shape data[listKey].
func (a *groupAtom) honorParseLegacy(body []byte, listKey string) ([]any, error) {
	var j struct {
		Code *int                       `json:"code"`
		Msg  string                     `json:"msg"`
		Data map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &j); err != nil {
		return nil, fmt.Errorf("honor legacy json: %w body=%s", err, truncateRunes(string(body), 500))
	}
	if j.Code != nil && *j.Code != 0 {
		return nil, fmt.Errorf("honor legacy code=%d msg=%q body=%s", *j.Code, j.Msg, truncateRunes(string(body), 500))
	}
	raw, ok := j.Data[listKey]
	if !ok {
		// Some captures wrap the list under "list" or the category key.
		for _, alt := range []string{"list", "continuous_list", "emotion_list", "talkative_list"} {
			if v, found := j.Data[alt]; found {
				raw, ok = v, true
				break
			}
		}
	}
	if !ok {
		return nil, fmt.Errorf("honor legacy key %q missing body=%s", listKey, truncateRunes(string(body), 500))
	}
	var list []map[string]any
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("honor legacy list: %w", err)
	}
	out := make([]any, 0, len(list))
	for _, e := range list {
		out = append(out, a.honorItem(e))
	}
	return out, nil
}

// honorItem normalizes one honor entry from either endpoint.
func (a *groupAtom) honorItem(e map[string]any) map[string]any {
	day := a.toInt(e["day_count"])
	if day == 0 {
		day = a.toInt(e["dayCount"])
	}
	if day == 0 {
		day = a.toInt(e["days"])
	}
	return map[string]any{
		"uin":       a.toInt(e["uin"]),
		"name":      a.orStr(e["name"], e["nick"]),
		"avatar":    a.toStr(e["avatar"]),
		"desc":      a.orStr(e["desc"], e["description"], e["day_count"]),
		"day_count": day,
	}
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
	if v, ok := a.gcache.Load(key); ok {
		return v, nil
	}
	prev, hadPrev := a.gcache.Load(key)
	res := a.groupFileSync(groupCode, folderId, startIndex)
	if m, ok := res.(map[string]any); ok {
		if es, _ := m["err"].(string); es == "" {
			a.gcache.Store(key, res)
		} else if hadPrev {
			diagLog(fmt.Sprintf("groupFileList %s %s timeout; serving previous cached list", groupCode, folderId))
			return prev, nil
		}
	}
	return res, nil
}

func (a *groupAtom) groupFileSync(groupCode, folderId string, startIndex int) any {
	rm, err := a.richMedia()
	if err != nil {
		return map[string]any{"files": []any{}, "folders": []any{}, "err": "richMedia unavailable"}
	}
	defer release(rm)
	if err := a.ser.hasMethod(rm, "getGroupFileList"); err != nil {
		return map[string]any{"files": []any{}, "folders": []any{}, "err": "getGroupFileList missing"}
	}
	// QQ dispatches onGroupFileInfoUpdate only to the persistent native msg
	// listener (atoms_listener), not to a temporary JS/native listener object.
	// The persistent handler publishes the serialized args to subscribers here.
	subID, ch := subscribeGroupFileEvent()
	defer unsubscribeGroupFileEvent(subID)
	paramsV, err := a.groupFileParams(folderId, startIndex)
	if err != nil {
		return map[string]any{"files": []any{}, "folders": []any{}, "err": "params failed"}
	}
	defer release(paramsV)
	gcV, err := a.napi.String(groupCode)
	if err != nil {
		return map[string]any{"files": []any{}, "folders": []any{}, "err": "groupCode failed"}
	}
	defer release(gcV)
	if rr, err := a.napi.CallMethod(rm, "getGroupFileList", gcV, paramsV); err != nil {
		release(rr)
		return map[string]any{"files": []any{}, "folders": []any{}, "err": fmt.Sprintf("getGroupFileList: %v", err)}
	} else {
		release(rr)
	}
	diagLog(fmt.Sprintf("groupFileSync %s fired, waiting persistent listener event", groupCode))
	select {
	case payload := <-ch:
		diagLog(fmt.Sprintf("groupFileSync %s persistent event len=%d", groupCode, len(payload)))
		return a.groupFileReplyJSON(payload)
	case <-time.After(6 * time.Second):
		diagLog(fmt.Sprintf("groupFileSync %s timeout no persistent event", groupCode))
		return map[string]any{"files": []any{}, "folders": []any{}, "err": "timeout"}
	}
}

// groupFileReplyJSON shapes the persistent listener's serialized args ([data]).
func (a *groupAtom) groupFileReplyJSON(payload json.RawMessage) any {
	empty := map[string]any{"files": []any{}, "folders": []any{}}
	var args []json.RawMessage
	if json.Unmarshal(payload, &args) != nil || len(args) == 0 {
		return empty
	}
	var fi any
	if json.Unmarshal(args[0], &fi) != nil {
		return empty
	}
	fiMap, _ := fi.(map[string]any)
	if fiMap == nil {
		return empty
	}
	return a.shapeGroupFileMap(fiMap)
}

// groupFileReplyValue shapes one onGroupFileInfoUpdate argument value.
func (a *groupAtom) groupFileReplyValue(fiV NapiValue) any {
	empty := map[string]any{"files": []any{}, "folders": []any{}}
	if fiV == 0 {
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
	return a.shapeGroupFileMap(fiMap)
}

// shapeGroupFileMap converts one onGroupFileInfoUpdate payload into the host's
// {files, folders, isEnd, nextIndex} shape.
func (a *groupAtom) shapeGroupFileMap(fiMap map[string]any) any {
	empty := map[string]any{"files": []any{}, "folders": []any{}}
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
			url := a.fieldStr(f["url"])
			if url == "" {
				url = a.fieldStr(f["downloadUrl"])
			}
			if url == "" {
				url = a.fieldStr(f["fileUrl"])
			}
			files = append(files, map[string]any{
				"file_id":          a.toStr(f["fileId"]),
				"file_name":        a.toStr(f["fileName"]),
				"busid":            a.toInt(f["busId"]),
				"file_size":        a.toInt(f["fileSize"]),
				"upload_time":      a.toInt(f["uploadTime"]),
				"dead_time":        a.toInt(f["deadTime"]),
				"modify_time":      a.toInt(f["modifyTime"]),
				"download_times":   a.toInt(f["downloadTimes"]),
				"uploader":         a.toInt(f["uploaderUin"]),
				"uploader_name":    a.toStr(f["uploaderName"]),
				"url":              url,
				"file_model_id":    a.toStr(f["fileModelId"]),
				"parent_folder_id": a.toStr(f["parentFolderId"]),
			})
		} else if d, ok := it["folderInfo"].(map[string]any); ok {
			folders = append(folders, map[string]any{
				"folder_id":          a.toStr(d["folderId"]),
				"folder_name":        a.toStr(d["folderName"]),
				"create_time":        a.toInt(d["createTime"]),
				"creator":            a.toInt(d["createUin"]),
				"create_name":        a.toStr(d["creatorName"]),
				"total_file_count":   a.toInt(d["totalFileCount"]),
				"last_upload_time":   a.toInt(d["modifyTime"]),
				"last_uploader":      a.toInt(d["modifyUin"]),
				"last_uploader_name": a.orStr(d["modifierName"], d["modifyName"]),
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
	return a.groupFileReplyValue(fiV)
}

// groupFileCreateFolder / groupFileMove resolve their promises; the native
// calls answer through the returned promise, not a listener.
func (a *groupAtom) groupFileCreateFolder(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	groupCode := argString(args, 0)
	folderName := argString(args, 1)
	rm, err := a.richMedia()
	if err != nil {
		return nil, fmt.Errorf("createGroupFolder unavailable: %w", err)
	}
	defer release(rm)
	if err := a.ser.hasMethod(rm, "createGroupFolder"); err != nil {
		return nil, fmt.Errorf("createGroupFolder unavailable")
	}
	gcV, err := a.napi.String(groupCode)
	if err != nil {
		return nil, err
	}
	fnV, err := a.napi.String(folderName)
	if err != nil {
		release(gcV)
		return nil, err
	}
	raw, err := a.ser.callAndSer(rm, "createGroupFolder", gcV, fnV)
	if err != nil {
		return nil, err
	}
	out := a.createFolderReplyValue(raw, folderName)
	if a.toInt(out["retCode"]) == 0 && a.toStr(out["folderId"]) != "" {
		a.clearGroupFileCache(groupCode)
	}
	return out, nil
}

// findKeyNum walks a reply for the first numeric field with one of keys.
func (a *groupAtom) findKeyNum(v any, keys ...string) (int, bool) {
	switch x := v.(type) {
	case map[string]any:
		for _, k := range keys {
			if val, ok := x[k]; ok && val != nil {
				if s, ok := val.(string); ok {
					if n, err := strconv.Atoi(s); err == nil {
						return n, true
					}
					continue
				}
				return a.toInt(val), true
			}
		}
		for _, vv := range x {
			if n, ok := a.findKeyNum(vv, keys...); ok {
				return n, true
			}
		}
	case []any:
		for _, e := range x {
			if n, ok := a.findKeyNum(e, keys...); ok {
				return n, true
			}
		}
	}
	return 0, false
}

// findKeyStr walks a reply for the first non-empty string field with one of keys.
func (a *groupAtom) findKeyStr(v any, keys ...string) (string, bool) {
	switch x := v.(type) {
	case map[string]any:
		for _, k := range keys {
			if val, ok := x[k]; ok && val != nil {
				if s := a.toStr(val); s != "" {
					return s, true
				}
			}
		}
		for _, vv := range x {
			if s, ok := a.findKeyStr(vv, keys...); ok {
				return s, true
			}
		}
	case []any:
		for _, e := range x {
			if s, ok := a.findKeyStr(e, keys...); ok {
				return s, true
			}
		}
	}
	return "", false
}

// findFolderMap locates the first map carrying a non-empty folderId.
func (a *groupAtom) findFolderMap(v any) map[string]any {
	switch x := v.(type) {
	case map[string]any:
		if id := a.toStr(x["folderId"]); id != "" {
			return x
		}
		for _, k := range []string{"folderInfo", "groupItem", "resultWithGroupItem", "result"} {
			if vv, ok := x[k]; ok {
				if fm := a.findFolderMap(vv); fm != nil {
					return fm
				}
			}
		}
		for _, vv := range x {
			if fm := a.findFolderMap(vv); fm != nil {
				return fm
			}
		}
	case []any:
		for _, e := range x {
			if fm := a.findFolderMap(e); fm != nil {
				return fm
			}
		}
	}
	return nil
}

func (a *groupAtom) createFolderReplyValue(raw any, fallbackName string) map[string]any {
	out := map[string]any{
		"retCode": 0, "retMsg": "", "folderId": "", "folderName": fallbackName,
		"folderPath": "", "createTime": 0, "modifyTime": 0, "createUin": 0, "modifyUin": 0,
	}
	if m, ok := raw.(map[string]any); ok {
		if code, ok2 := a.findKeyNum(m, "retCode", "retcode"); ok2 {
			out["retCode"] = code
		}
		if msg, ok2 := a.findKeyStr(m, "retMsg", "errMsg", "clientWording"); ok2 {
			out["retMsg"] = msg
		}
		if fm := a.findFolderMap(m); fm != nil {
			out["folderId"] = a.toStr(fm["folderId"])
			if name := a.toStr(fm["folderName"]); name != "" {
				out["folderName"] = name
			}
			out["folderPath"] = a.toStr(fm["folderPath"])
			out["createTime"] = a.toInt(fm["createTime"])
			out["modifyTime"] = a.toInt(fm["modifyTime"])
			out["createUin"] = a.toInt(fm["createUin"])
			out["modifyUin"] = a.toInt(fm["modifyUin"])
		}
	}
	return out
}

func (a *groupAtom) createFolderReply(v NapiValue) any {
	m, err := a.ser.serValue(v, 0, map[uintptr]bool{})
	if err != nil {
		m = map[string]any{}
	}
	return a.createFolderReplyValue(m, "")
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
		return nil, fmt.Errorf("moveGroupFile unavailable: %w", err)
	}
	defer release(rm)
	if err := a.ser.hasMethod(rm, "moveGroupFile"); err != nil {
		return nil, fmt.Errorf("moveGroupFile unavailable")
	}
	busV, err := a.intArray(busIds)
	if err != nil {
		return nil, err
	}
	filesV, err := a.anyStrArray(fileIds)
	if err != nil {
		release(busV)
		return nil, err
	}
	gcV, err := a.napi.String(groupCode)
	if err != nil {
		release(busV)
		release(filesV)
		return nil, err
	}
	cdV, err := a.napi.String(a.orDefault(currentDir, "/"))
	if err != nil {
		release(busV)
		release(filesV)
		release(gcV)
		return nil, err
	}
	tdV, err := a.napi.String(a.orDefault(targetDir, "/"))
	if err != nil {
		release(busV)
		release(filesV)
		release(gcV)
		release(cdV)
		return nil, err
	}
	raw, err := a.ser.callAndSer(rm, "moveGroupFile", gcV, busV, filesV, cdV, tdV)
	if err != nil {
		return nil, err
	}
	out := a.moveReplyValue(raw)
	if a.toInt(out["retCode"]) == 0 {
		a.clearGroupFileCache(groupCode)
	}
	return out, nil
}

func (a *groupAtom) moveReplyValue(raw any) map[string]any {
	out := map[string]any{"retCode": 0, "retMsg": ""}
	if m, ok := raw.(map[string]any); ok {
		if code, ok2 := a.findKeyNum(m, "retCode", "retcode"); ok2 {
			out["retCode"] = code
		} else if result, ok3 := m["result"]; ok3 {
			switch result.(type) {
			case float64, int, int64, uint64, int32, uint32:
				out["retCode"] = a.toInt(result)
			}
		}
		if msg, ok2 := a.findKeyStr(m, "retMsg", "errMsg", "clientWording"); ok2 {
			out["retMsg"] = msg
		}
	}
	return out
}

func (a *groupAtom) moveReply(v NapiValue) any {
	m, err := a.ser.serValue(v, 0, map[uintptr]bool{})
	if err != nil {
		m = map[string]any{}
	}
	return a.moveReplyValue(m)
}

// clearGroupFileCache drops every cached listing page of one group.
func (a *groupAtom) clearGroupFileCache(groupCode string) {
	prefix := "file:" + groupCode + ":"
	drop := func(m *sync.Map) {
		keys := []string{}
		m.Range(func(k, _ any) bool {
			if ks, ok := k.(string); ok && strings.HasPrefix(ks, prefix) {
				keys = append(keys, ks)
			}
			return true
		})
		for _, k := range keys {
			m.Delete(k)
		}
	}
	drop(&a.gcache)
	drop(&a.fillInFlight)
}

func (a *groupAtom) groupFileInvalidate(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	groupCode := argString(args, 0)
	if groupCode == "" {
		return nil, fmt.Errorf("groupFileInvalidate requires groupId")
	}
	a.clearGroupFileCache(groupCode)
	return map[string]any{"ok": true}, nil
}

// oidbCmdName spells an OIDB command the way QQ's SSO router expects it.
func oidbCmdName(cmd, sub int) string {
	return fmt.Sprintf("OidbSvcTrpcTcp.0x%X_%d", cmd, sub)
}

// oidbCmdNameLower is the lowercase-hex spelling used by the proven contend path.
func oidbCmdNameLower(cmd, sub int) string {
	return fmt.Sprintf("OidbSvcTrpcTcp.0x%x_%d", cmd, sub)
}

// oidbWebCmdName spells the legacy web OIDB transport that QQ routes some
// commands through instead of OidbSvcTrpcTcp; login-days uses it live.
func oidbWebCmdName(cmd, sub int) string {
	return fmt.Sprintf("MQUpdateSvc_com_qq_ti.web.OidbSvc.0x%x_%d", cmd, sub)
}

// oidbResultKind labels an OIDB result for the diag stream: 145 is the
// envelope-level "decode req failed", anything else reached the business handler.
func oidbResultKind(n int) string {
	if n == 145 {
		return "decode-reject"
	}
	return "handler-reject"
}

// oidbFieldMap renders a protobuf buffer's top-level tags so a schema mismatch
// (wrong field number/wire type) is visible without a native decoder.
func oidbFieldMap(b []byte) string {
	m := pbDecode(b)
	keys := make([]uint64, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	var sb strings.Builder
	for i, k := range keys {
		if i > 0 {
			sb.WriteByte(',')
		}
		switch v := m[k].(type) {
		case uint64:
			fmt.Fprintf(&sb, "%d:v%d", k, v)
		case []byte:
			fmt.Fprintf(&sb, "%d:b%d", k, len(v))
		}
	}
	return sb.String()
}

// resolveOidbCmdName asks QQ's own util for the SSO command spelling and falls
// back to the lowercase contend name only when the util returns nothing. Any
// non-empty string is trusted verbatim, including the web transport spelling
// (MQUpdateSvc_com_qq_ti.web.OidbSvc.*) that the trpc-only guard used to drop.
func (a *groupAtom) resolveOidbCmdName(cmd, sub int) string {
	if a.napi == nil {
		return oidbCmdNameLower(cmd, sub)
	}
	// The returned value is tagged with its JS type so the diag stream shows
	// exactly what QQ's routing table answered instead of silently filtering.
	js := fmt.Sprintf(`return (function(){try{
		var w=globalThis.__goqWrapperFound;
		var u=w&&w.NodeQQNTWrapperUtil;
		if(!u) return "T:no-util";
		if(typeof u.getSsoCmdOfOidbReq!=="function") return "T:no-fn";
		var r=u.getSsoCmdOfOidbReq(0x%x,%d);
		if(typeof r==="string") return "S:"+r;
		if(r&&typeof r==="object"){
			if(typeof r.cmd==="string") return "S:"+r.cmd;
			try{ return "O:"+JSON.stringify(r).slice(0,200); }catch(e){ return "O:?"; }
		}
		if(r!==undefined&&r!==null) return "V:"+String(r);
		return "E:empty";
	}catch(e){return "X:"+String(e).slice(0,120);}})()`, cmd, sub)
	raw, err := evalJS(a.napi, js)
	if err != nil {
		diagLog(fmt.Sprintf("resolveOidbCmdName cmd=0x%x sub=%d evalErr=%v", cmd, sub, err))
		return oidbCmdNameLower(cmd, sub)
	}
	diagLog(fmt.Sprintf("resolveOidbCmdName cmd=0x%x sub=%d raw=%q", cmd, sub, truncateRunes(raw, 220)))
	if strings.HasPrefix(raw, "S:") && len(raw) > 2 {
		return raw[2:]
	}
	return oidbCmdNameLower(cmd, sub)
}

// buildOidbRequestEnvelope wraps one OIDB body in the canonical OidbBase
// envelope; zero subcommands are omitted like a proto3 encoder.
func buildOidbRequestEnvelope(cmd, sub uint64, body []byte, uinForm bool) []byte {
	env := pbUint(1, cmd)
	if sub != 0 {
		env = append(env, pbUint(2, sub)...)
	}
	env = append(env, pbBytes(4, body)...)
	if uinForm {
		env = append(env, pbUint(12, 1)...)
	}
	return env
}

// isOidbPackagingError reports whether the SSO reply rejected the envelope
// itself rather than the business request, so another envelope shape is safe.
func isOidbPackagingError(s string) bool {
	return strings.Contains(s, "result=145") || strings.Contains(s, "invalid pkg") ||
		strings.Contains(s, "result=236") || strings.Contains(s, "cmd not found")
}

// sendOidbWithEnvelope tries the proven lowercase raw-body contend shape first,
// then envelope variants; retries only on package-level rejections. The command
// name is resolved through QQ's own getSsoCmdOfOidbReq util so a routing
// mismatch shows up as a different name instead of a silent 145.
func (a *groupAtom) sendOidbWithEnvelope(cmd, sub int, body []byte, defaultReserved bool) ([]byte, error) {
	resolved := a.resolveOidbCmdName(cmd, sub)
	type variant struct {
		cmd     string
		raw     bool
		uinForm bool
	}
	web := oidbWebCmdName(cmd, sub)
	variants := []variant{
		{resolved, true, defaultReserved},
		{resolved, false, defaultReserved},
		{resolved, false, !defaultReserved},
		{web, false, defaultReserved},
		{web, false, !defaultReserved},
		{oidbCmdName(cmd, sub), true, defaultReserved},
		{oidbCmdName(cmd, sub), false, defaultReserved},
		{oidbCmdName(cmd, sub), false, !defaultReserved},
	}
	diagLog(fmt.Sprintf("sendOidbWithEnvelope cmd=0x%x sub=%d resolved=%q variants=%d bodyMap=%s bodyHex=%s", cmd, sub, resolved, len(variants), oidbFieldMap(body), hex.EncodeToString(body[:minInt(len(body), 96)])))
	var errs []string
	for i, v := range variants {
		payload := body
		if !v.raw {
			payload = buildOidbRequestEnvelope(uint64(cmd), uint64(sub), body, v.uinForm)
		}
		raw, err := a.sendSsoOidb(v.cmd, payload)
		if err == nil {
			return raw, nil
		}
		diagLog(fmt.Sprintf("sendOidbWithEnvelope variant[%d] cmd=%s raw=%v uinForm=%v err=%s", i, v.cmd, v.raw, v.uinForm, err.Error()))
		errs = append(errs, err.Error())
		if !isOidbPackagingError(err.Error()) {
			return nil, err
		}
	}
	return nil, fmt.Errorf("all OIDB wire variants rejected: %s", strings.Join(errs, " | "))
}

// buildGroupFileUploadInitBody encodes OidbGroupFileReq.file (0x6D6_0).
func buildGroupFileUploadInitBody(groupID uint64, folderID, fileName string, fileSize uint64, sha1Raw, md5Raw []byte, busID uint32) []byte {
	if folderID == "" {
		folderID = "/"
	}
	file := pbUint(1, groupID)
	file = append(file, pbUint(2, 4)...)
	file = append(file, pbUint(3, uint64(busID))...)
	file = append(file, pbUint(4, 6)...)
	file = append(file, pbStr(5, folderID)...)
	file = append(file, pbStr(6, fileName)...)
	file = append(file, pbStr(7, "/"+fileName)...)
	file = append(file, pbUint(8, fileSize)...)
	if len(sha1Raw) > 0 {
		file = append(file, pbBytes(9, sha1Raw)...)
	}
	if len(md5Raw) > 0 {
		file = append(file, pbBytes(11, md5Raw)...)
	}
	file = append(file, pbUint(15, 1)...)
	return pbBytes(1, file)
}

// buildPrivateFileUploadInitBody encodes OidbSvcTrpcTcp0XE37_1700.
func buildPrivateFileUploadInitBody(senderUID, receiverUID, fileName string, fileSize uint64, md5Head, sha1Raw, md5Raw []byte) []byte {
	inner := pbStr(10, senderUID)
	inner = append(inner, pbStr(20, receiverUID)...)
	inner = append(inner, pbUint(30, fileSize)...)
	inner = append(inner, pbStr(40, fileName)...)
	if len(md5Head) > 0 {
		inner = append(inner, pbBytes(50, md5Head)...)
	}
	if len(sha1Raw) > 0 {
		inner = append(inner, pbBytes(60, sha1Raw)...)
	}
	inner = append(inner, pbStr(70, "/")...)
	if len(md5Raw) > 0 {
		inner = append(inner, pbBytes(110, md5Raw)...)
	}
	body := pbUint(1, 1700)
	// field2 is the seq/service-type field QQ NT's 0xE37 envelope requires;
	// the download subcommand emits it too (field2=1 there).
	body = append(body, pbUint(2, 2)...)
	// The 0xE37 body lives in field 14 (not 19); QQ NT's download subcommand
	// uses 14 and the upload subcommand shares the same envelope.
	body = append(body, pbBytes(14, inner)...)
	body = append(body, pbUint(101, 3)...)
	body = append(body, pbUint(102, 1)...)
	body = append(body, pbUint(200, 1)...)
	return body
}

// decodeOidbBody checks the OidbBase envelope and returns its body bytes.
func decodeOidbBody(raw []byte) ([]byte, error) {
	env := pbDecode(raw)
	if code, ok := env[3].(uint64); ok && code != 0 {
		return nil, fmt.Errorf("oidb error %d: %s", int64(code), pbPBString(env[5]))
	}
	if b, ok := env[4].([]byte); ok {
		return b, nil
	}
	return raw, nil
}

func pbInt64(v any) int64 {
	switch x := v.(type) {
	case uint64:
		return int64(x)
	case int64:
		return x
	case int:
		return int64(x)
	case int32:
		return int64(x)
	}
	return 0
}

func pbHexBytes(v any) string {
	b, _ := v.([]byte)
	if len(b) == 0 {
		return ""
	}
	return hex.EncodeToString(b)
}

// parseGroupFileUploadInitResponse shapes OidbSvcTrpcTcp0x6D6Response.upload.
func parseGroupFileUploadInitResponse(raw []byte) (map[string]any, error) {
	body, err := decodeOidbBody(raw)
	if err != nil {
		return nil, err
	}
	m := pbDecode(body)
	upBytes, ok := m[1].([]byte)
	if !ok {
		return nil, fmt.Errorf("group file upload init response missing upload")
	}
	u := pbDecode(upBytes)
	return map[string]any{
		"retCode":       int(pbInt64(u[1])),
		"retMsg":        pbPBString(u[2]),
		"clientWording": pbPBString(u[3]),
		"uploadIp":      pbPBString(u[4]),
		"serverDns":     pbPBString(u[5]),
		"busId":         int(pbInt64(u[6])),
		"fileId":        pbPBString(u[7]),
		"checkKey":      pbHexBytes(u[8]),
		"fileKey":       pbHexBytes(u[9]),
		"boolFileExist": pbInt64(u[10]) != 0,
		"uploadPort":    int(pbInt64(u[14])),
	}, nil
}

// parsePrivateFileUploadInitResponse shapes OidbSvcTrpcTcp0XE37Response.upload.
func parsePrivateFileUploadInitResponse(raw []byte) (map[string]any, error) {
	body, err := decodeOidbBody(raw)
	if err != nil {
		return nil, err
	}
	m := pbDecode(body)
	upBytes, ok := m[14].([]byte)
	if !ok {
		return nil, fmt.Errorf("private file upload init response missing upload")
	}
	u := pbDecode(upBytes)
	fileID := pbPBString(u[90])
	return map[string]any{
		"retCode":       int(pbInt64(u[10])),
		"retMsg":        pbPBString(u[20]),
		"uploadIp":      pbPBString(u[60]),
		"uploadPort":    int(pbInt64(u[80])),
		"fileId":        fileID,
		"uuid":          fileID,
		"fileAddon":     pbPBString(u[200]),
		"boolFileExist": pbInt64(u[110]) != 0,
	}, nil
}

// groupFileUploadInit performs the QQ group-file preflight without sending a
// chat message, returning the server-issued file id and upload metadata.
func (a *groupAtom) groupFileUploadInit(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	groupCode := argString(args, 0)
	folderID := argString(args, 1)
	fileName := argString(args, 2)
	fileSize := uint64(argInt(args, 3))
	sha1Raw, _ := hex.DecodeString(argString(args, 4))
	md5Raw, _ := hex.DecodeString(argString(args, 5))
	busID := argInt(args, 6)
	if busID <= 0 {
		busID = 102
	}
	groupUin, perr := strconv.ParseUint(groupCode, 10, 64)
	if perr != nil || groupUin == 0 || fileName == "" {
		return nil, fmt.Errorf("groupFileUploadInit requires groupId and fileName")
	}
	if len(sha1Raw) == 0 || len(md5Raw) == 0 {
		return nil, fmt.Errorf("groupFileUploadInit requires sha1 and md5")
	}
	body := buildGroupFileUploadInitBody(groupUin, folderID, fileName, fileSize, sha1Raw, md5Raw, uint32(busID))
	raw, err := a.sendOidbWithEnvelope(0x6d6, 0, body, true)
	if err != nil {
		return nil, fmt.Errorf("group file upload init: %w", err)
	}
	out, err := parseGroupFileUploadInitResponse(raw)
	if err != nil {
		return nil, err
	}
	if out["busId"] == 0 {
		out["busId"] = busID
	}
	return out, nil
}

// privateFileUploadInit performs the QQ c2c-file preflight without sending a
// chat message, returning the server-issued file uuid and upload metadata.
func (a *groupAtom) privateFileUploadInit(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	senderUID := argString(args, 0)
	receiverUID := argString(args, 1)
	fileName := argString(args, 2)
	fileSize := uint64(argInt(args, 3))
	md5Head, _ := hex.DecodeString(argString(args, 4))
	sha1Raw, _ := hex.DecodeString(argString(args, 5))
	md5Raw, _ := hex.DecodeString(argString(args, 6))
	if senderUID == "" || receiverUID == "" || fileName == "" {
		return nil, fmt.Errorf("privateFileUploadInit requires senderUid, receiverUid and fileName")
	}
	if len(md5Head) == 0 || len(sha1Raw) == 0 || len(md5Raw) == 0 {
		return nil, fmt.Errorf("privateFileUploadInit requires md5, sha1 and head md5")
	}
	body := buildPrivateFileUploadInitBody(senderUID, receiverUID, fileName, fileSize, md5Head, sha1Raw, md5Raw)
	raw, err := a.sendOidbWithEnvelope(0xe37, 1700, body, false)
	if err != nil {
		return nil, fmt.Errorf("private file upload init: %w", err)
	}
	return parsePrivateFileUploadInitResponse(raw)
}

func pbPBString(v any) string {
	if b, ok := v.([]byte); ok {
		return string(b)
	}
	return ""
}

// uploadRMFile uploads a local file to QQ storage without sending a chat
// message and returns the issued file id. bizType: 1 c2c, 2 group.
func (a *groupAtom) uploadRMFile(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	filePath := argString(args, 0)
	bizType := int32(argInt(args, 1))
	peerUid := argString(args, 2)
	if filePath == "" || peerUid == "" {
		return nil, fmt.Errorf("uploadRMFile requires filePath, bizType and peerUid")
	}
	if bizType <= 0 {
		bizType = 2
	}
	diagLog(fmt.Sprintf("uploadRMFile enter path=%q biz=%d peer=%q", filePath, bizType, peerUid))
	if fi, serr := os.Stat(filePath); serr != nil {
		diagLog(fmt.Sprintf("uploadRMFile file stat err=%v", serr))
	} else {
		diagLog(fmt.Sprintf("uploadRMFile file stat ok size=%d", fi.Size()))
	}
	m, err := a.msgService()
	if err != nil {
		diagLog(fmt.Sprintf("uploadRMFile msgService err=%v", err))
		return nil, err
	}
	defer release(m)
	rm, err := a.richMedia()
	if err != nil {
		diagLog(fmt.Sprintf("uploadRMFile richMedia err=%v", err))
		return nil, err
	}
	defer release(rm)
	diagLog(fmt.Sprintf("uploadRMFile richMedia tag=%q", a.ser.jsTag(rm)))
	if err := a.ser.hasMethod(rm, "uploadRMFileWithoutMsg"); err != nil {
		diagLog(fmt.Sprintf("uploadRMFile hasMethod err=%v", err))
		return nil, err
	}

	// Probe a trivial RichMedia getter to confirm the service is wired (not a
	// null-impl shell that silently no-ops uploads) and log QQ's file tmp dir.
	if tmp, terr := a.napi.CallMethod(rm, "getFileTmpPath"); terr == nil && tmp != 0 {
		if s, serr := a.napi.ReadString(tmp); serr == nil {
			diagLog(fmt.Sprintf("uploadRMFile getFileTmpPath=%q", s))
		} else {
			diagLog(fmt.Sprintf("uploadRMFile getFileTmpPath tag=%q", a.ser.jsTag(tmp)))
		}
		release(tmp)
	} else {
		diagLog(fmt.Sprintf("uploadRMFile getFileTmpPath err=%v", terr))
	}

	// Stage the file into QQ's media cache path (getRichMediaFilePathForGuild)
	// and upload from there; an arbitrary path may make the upload method skip.
	stagedPath := filePath
	if sp, serr := a.stageUploadFile(m, filePath); serr == nil && sp != "" {
		stagedPath = sp
		diagLog(fmt.Sprintf("uploadRMFile stagedPath=%q", stagedPath))
	} else {
		diagLog(fmt.Sprintf("uploadRMFile stage err=%v (using original path)", serr))
	}

	// Observe every RichMedia listener callback so a silent no-op variant is
	// distinguishable from an event delivered under a different name.
	probeNames := []string{
		"onRichMediaUploadComplete",
		"onRichMediaDownloadComplete",
		"onRichMediaProgerssUpdate",
		"onGroupFileInfoUpdate",
	}
	chans, cleanup, err := a.tempMsgListenerMulti(m, probeNames)
	if err != nil {
		diagLog(fmt.Sprintf("uploadRMFile tempMsgListenerMulti err=%v", err))
		return nil, err
	}
	if cleanup != nil {
		defer cleanup()
	}

	transferID := newTransferID()
	diagLog(fmt.Sprintf("uploadRMFile transferId=%q", transferID))

	variants := []struct {
		tag    string
		strVal string
		isBool bool
	}{
		{tag: `useNTV2="0"`, strVal: "0"},
		{tag: `useNTV2="1"`, strVal: "1"},
		{tag: `useNTV2=bool(true)`, isBool: true},
	}
	var observed []string
	for _, v := range variants {
		diagLog(fmt.Sprintf("uploadRMFile trying variant %s", v.tag))
		var ntv2 NapiValue
		if v.isBool {
			ntv2, err = jsBoolValue(a.napi, true)
		} else {
			ntv2, err = a.napi.String(v.strVal)
		}
		if err != nil {
			diagLog(fmt.Sprintf("uploadRMFile %s ntv2 build err=%v", v.tag, err))
			continue
		}
		obj, err := a.uploadRMArgObj(stagedPath, bizType, peerUid, transferID, ntv2)
		release(ntv2)
		if err != nil {
			diagLog(fmt.Sprintf("uploadRMFile %s argObj err=%v", v.tag, err))
			continue
		}
		r, err := a.napi.CallMethod(rm, "uploadRMFileWithoutMsg", obj)
		release(obj)
		if err != nil {
			diagLog(fmt.Sprintf("uploadRMFile %s CallMethod err=%v", v.tag, err))
			continue
		}
		prom := a.ser.isPromise(r)
		diagLog(fmt.Sprintf("uploadRMFile %s ret=%q isPromise=%v", v.tag, a.ser.jsTag(r), prom))
		if prom {
			v2, aerr := a.napi.AwaitPromiseTimeout(r, 4*time.Second)
			release(r)
			if aerr == nil {
				resCode, _ := a.ser.readIntField(v2, "result")
				resMsg := a.ser.readStringField(v2, "errMsg")
				diagLog(fmt.Sprintf("uploadRMFile %s promise result=%d errMsg=%q", v.tag, resCode, truncateRunes(resMsg, 120)))
				release(v2)
				if resCode != 0 {
					continue
				}
			} else {
				diagLog(fmt.Sprintf("uploadRMFile %s await err=%v", v.tag, aerr))
			}
		} else {
			release(r)
		}

		if out, hit, seen := a.waitUploadDone(chans, v.tag, 5*time.Second); hit {
			return out, nil
		} else {
			observed = append(observed, seen...)
		}
	}
	if out, err := a.tryOnlyUploadFile(rm, chans, bizType, peerUid, stagedPath, transferID); err == nil && out != nil {
		return out, nil
	} else {
		diagLog(fmt.Sprintf("uploadRMFile onlyUploadFile fallback err=%v", err))
	}
	if len(observed) > 0 {
		return nil, fmt.Errorf("uploadRMFile timeout: no upload-complete; observed=[%s] transferId=%s", strings.Join(observed, ","), transferID)
	}
	return nil, fmt.Errorf("uploadRMFile timeout: no RichMedia callback for any variant; transferId=%s", transferID)
}

// tryOnlyUploadFile attempts the newer onlyUploadFile(peer, fileInfo) API and
// returns the decoded file id on success. Logs ret tag + result.
func (a *groupAtom) tryOnlyUploadFile(rm NapiValue, chans map[string]chan *CallbackEvent, bizType int32, peerUid, filePath, transferID string) (map[string]any, error) {
	if err := a.ser.hasMethod(rm, "onlyUploadFile"); err != nil {
		return nil, err
	}
	chatType := 2
	if bizType == 1 {
		chatType = 1
	}
	peer, err := a.ser.peer(chatType, peerUid)
	if err != nil {
		return nil, err
	}
	defer release(peer)
	info, err := a.napi.Object()
	if err != nil {
		return nil, err
	}
	defer release(info)
	fileName := filePath
	if i := strings.LastIndexAny(filePath, `/\`); i >= 0 {
		fileName = filePath[i+1:]
	}
	fileSize := ""
	if fi, serr := os.Stat(filePath); serr == nil {
		fileSize = strconv.FormatInt(fi.Size(), 10)
	}
	setStr := func(name, val string) error {
		v, verr := a.napi.String(val)
		if verr != nil {
			return verr
		}
		defer release(v)
		return a.napi.SetNamedProperty(info, name, v)
	}
	for name, val := range map[string]string{
		"fileName":   fileName,
		"filePath":   filePath,
		"fileSize":   fileSize,
		"md5HexStr":  fileMD5Hex(filePath),
		"folderId":   "",
		"transferId": transferID,
	} {
		if err := setStr(name, val); err != nil {
			return nil, err
		}
	}
	r, err := a.napi.CallMethod(rm, "onlyUploadFile", peer, info)
	if err != nil {
		diagLog(fmt.Sprintf("tryOnlyUploadFile CallMethod err=%v", err))
		return nil, err
	}
	diagLog(fmt.Sprintf("tryOnlyUploadFile ret=%q isPromise=%v", a.ser.jsTag(r), a.ser.isPromise(r)))
	if a.ser.isPromise(r) {
		v, aerr := a.napi.AwaitPromiseTimeout(r, 6*time.Second)
		release(r)
		if aerr != nil {
			diagLog(fmt.Sprintf("tryOnlyUploadFile await err=%v", aerr))
			return nil, aerr
		}
		raw, _ := (&miscAtom{napi: a.napi}).jsonOf(v)
		diagLog(fmt.Sprintf("tryOnlyUploadFile promise raw=%s", truncateRunes(string(raw), 400)))
		resCode, _ := a.ser.readIntField(v, "result")
		resMsg := a.ser.readStringField(v, "errMsg")
		if out, ok := a.uploadResultFromValue(v); ok {
			release(v)
			return out, nil
		}
		release(v)
		if resCode != 0 {
			return nil, fmt.Errorf("onlyUploadFile result=%d %s", resCode, resMsg)
		}
	} else {
		release(r)
	}
	if out, hit, _ := a.waitUploadDone(chans, "onlyUploadFile", 6*time.Second); hit {
		return out, nil
	}
	return nil, fmt.Errorf("onlyUploadFile no completion event")
}

// uploadResultFromValue extracts fileId/fileModelId/uuid from an upload result
// object; ok=false when none of the id fields are present.
func (a *groupAtom) uploadResultFromValue(v NapiValue) (map[string]any, bool) {
	raw, err := (&miscAtom{napi: a.napi}).jsonOf(v)
	if err != nil || len(raw) == 0 {
		return nil, false
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, false
	}
	common := mapAny(m["commonFileInfo"])
	out := map[string]any{
		"fileId":      strAny(m["fileId"]),
		"fileModelId": strAny(m["fileModelId"]),
		"uuid":        strAny(common["uuid"]),
		"retMsg":      strAny(m["fileErrMsg"]),
	}
	if out["fileId"] == "" && out["fileModelId"] == "" && out["uuid"] == "" {
		return nil, false
	}
	return out, true
}

// stageUploadFile copies the source file into QQ's media cache path (via
// getRichMediaFilePathForGuild) so an upload method sees a staged file.
func (a *groupAtom) stageUploadFile(m NapiValue, filePath string) (string, error) {
	fileName := filePath
	if i := strings.LastIndexAny(filePath, `/\`); i >= 0 {
		fileName = filePath[i+1:]
	}
	obj, err := a.napi.Object()
	if err != nil {
		return "", err
	}
	defer release(obj)
	if err := a.ser.setStr(obj, "md5HexStr", fileMD5Hex(filePath)); err != nil {
		return "", err
	}
	if err := a.ser.setStr(obj, "fileName", fileName); err != nil {
		return "", err
	}
	if err := a.ser.setInt(obj, "elementType", 3); err != nil { // File
		return "", err
	}
	if err := a.ser.setInt(obj, "elementSubType", 0); err != nil {
		return "", err
	}
	if err := a.ser.setInt(obj, "thumbSize", 0); err != nil {
		return "", err
	}
	if err := a.ser.setBool(obj, "needCreate", true); err != nil {
		return "", err
	}
	if err := a.ser.setInt(obj, "downloadType", 1); err != nil {
		return "", err
	}
	if err := a.ser.setStr(obj, "file_uuid", ""); err != nil {
		return "", err
	}
	r, err := a.napi.CallMethod(m, "getRichMediaFilePathForGuild", obj)
	if err != nil {
		return "", err
	}
	v, err := awaitIfNeededTimeout(a.napi, a.ser, r, 5*time.Second)
	if err != nil {
		release(v)
		return "", err
	}
	dest, err := a.napi.ReadString(v)
	release(v)
	if err != nil || dest == "" {
		return "", fmt.Errorf("getRichMediaFilePathForGuild non-string")
	}
	if err := copyFileTo(filePath, dest); err != nil {
		return "", err
	}
	return dest, nil
}

// copyFileTo copies src to dst, creating/truncating dst.
func copyFileTo(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// fileMD5Hex computes the lowercase hex MD5 of a file, or "" on any error.
func fileMD5Hex(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := md5.New()
	if _, err := io.Copy(h, f); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

// uploadFileViaSend uploads a local file by sending it as a file message and
// reading the issued file id from the onAddSendMsg echo, then recalling the
// message so no chat card remains. Arg order matches uploadRMFile:
// (filePath, bizType, peerUid). The recall is the unavoidable cost of this
// build: uploadRMFileWithoutMsg/onlyUploadFile are compiled no-ops, so the
// only byte-mover is the message send path.
func (a *groupAtom) uploadFileViaSend(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	filePath := argString(args, 0)
	bizType := int32(argInt(args, 1))
	peerUid := argString(args, 2)
	if filePath == "" || peerUid == "" {
		return nil, fmt.Errorf("uploadFileViaSend requires filePath, bizType, peerUid")
	}
	if bizType <= 0 {
		bizType = 2
	}
	chatType := 2
	if bizType == 1 {
		chatType = 1
	}
	m, err := a.msgService()
	if err != nil {
		return nil, err
	}
	defer release(m)
	stagedPath := filePath
	if sp, serr := a.stageUploadFile(m, filePath); serr == nil && sp != "" {
		stagedPath = sp
		diagLog(fmt.Sprintf("uploadFileViaSend stagedPath=%q", stagedPath))
	} else {
		diagLog(fmt.Sprintf("uploadFileViaSend stage err=%v", serr))
	}
	fileName := filePath
	if i := strings.LastIndexAny(filePath, `/\`); i >= 0 {
		fileName = filePath[i+1:]
	}
	fileSize := ""
	if fi, serr := os.Stat(filePath); serr == nil {
		fileSize = strconv.FormatInt(fi.Size(), 10)
	}
	md5hex := fileMD5Hex(filePath)
	el := map[string]any{
		"elementType": 3,
		"elementId":   "",
		"fileElement": map[string]any{
			"fileName":  fileName,
			"filePath":  stagedPath,
			"md5HexStr": md5hex,
			"fileMd5":   md5hex,
			"fileSize":  fileSize,
			"fileUuid":  "",
			"fileSubId": "",
		},
	}
	chans, cleanup, err := a.tempMsgListenerMulti(m, []string{
		"onAddSendMsg",
		"onRichMediaUploadComplete",
		"onRichMediaDownloadComplete",
		"onRichMediaProgerssUpdate",
		"onMsgInfoListUpdate",
		"onMsgInfoListAdd",
	})
	if err != nil {
		diagLog(fmt.Sprintf("uploadFileViaSend tempMsgListenerMulti err=%v", err))
		return nil, err
	}
	if cleanup != nil {
		defer cleanup()
	}
	peer, err := a.ser.peer(chatType, peerUid)
	if err != nil {
		return nil, err
	}
	jv, err := a.ser.goToJS(el)
	if err != nil {
		release(peer)
		return nil, err
	}
	arr, err := a.napi.Array(1)
	if err != nil {
		release(peer)
		release(jv)
		return nil, err
	}
	if err := a.napi.SetElement(arr, 0, jv); err != nil {
		release(peer)
		release(jv)
		release(arr)
		return nil, err
	}
	release(jv)
	zero, err := a.napi.String("0")
	if err != nil {
		release(peer)
		release(arr)
		return nil, err
	}
	empty, err := a.napi.MakeMap(nil)
	if err != nil {
		release(peer)
		release(arr)
		release(zero)
		return nil, err
	}
	out, err := a.ser.callFireForget(m, "sendMsg", zero, peer, arr, empty)
	if err != nil {
		diagLog(fmt.Sprintf("uploadFileViaSend sendMsg err=%v", err))
		return nil, err
	}
	diagLog(fmt.Sprintf("uploadFileViaSend sendMsg accepted=%v", out))
	// The onAddSendMsg echo carries the msgId but the file id is still empty:
	// the upload is async, so collect the id from onRichMediaUploadComplete (or
	// the later message update) and recall only after both are known.
	var msgID, fileID, modelID, uuid string
	deadline := time.After(20 * time.Second)
	for msgID == "" || (fileID == "" && modelID == "" && uuid == "") {
		select {
		case ev := <-chans["onAddSendMsg"]:
			mID, fID, mID2, uID := a.extractSentFileID(ev)
			diagLog(fmt.Sprintf("uploadFileViaSend onAddSendMsg msgId=%q fileId=%q fileModelId=%q uuid=%q", mID, fID, mID2, uID))
			if msgID == "" {
				msgID = mID
			}
			if fID != "" || mID2 != "" || uID != "" {
				fileID, modelID, uuid = fID, mID2, uID
			}
		case ev := <-chans["onRichMediaUploadComplete"]:
			out2, derr := a.uploadRMReply(ev)
			diagLog(fmt.Sprintf("uploadFileViaSend onRichMediaUploadComplete out=%v err=%v", out2, derr))
			if derr == nil && out2 != nil {
				fileID = strAny(out2["fileId"])
				modelID = strAny(out2["fileModelId"])
				uuid = strAny(out2["uuid"])
			}
		case ev := <-chans["onRichMediaDownloadComplete"]:
			diagLog(fmt.Sprintf("uploadFileViaSend onRichMediaDownloadComplete %s", a.uploadEvBrief(ev)))
		case ev := <-chans["onRichMediaProgerssUpdate"]:
			diagLog(fmt.Sprintf("uploadFileViaSend onRichMediaProgerssUpdate %s", a.uploadEvBrief(ev)))
		case ev := <-chans["onMsgInfoListUpdate"]:
			mID, fID, mID2, uID := a.extractSentFileID(ev)
			diagLog(fmt.Sprintf("uploadFileViaSend onMsgInfoListUpdate msgId=%q fileId=%q fileModelId=%q uuid=%q", mID, fID, mID2, uID))
			if fID != "" || mID2 != "" || uID != "" {
				fileID, modelID, uuid = fID, mID2, uID
			}
		case ev := <-chans["onMsgInfoListAdd"]:
			mID, fID, mID2, uID := a.extractSentFileID(ev)
			diagLog(fmt.Sprintf("uploadFileViaSend onMsgInfoListAdd msgId=%q fileId=%q fileModelId=%q uuid=%q", mID, fID, mID2, uID))
			if fID != "" || mID2 != "" || uID != "" {
				fileID, modelID, uuid = fID, mID2, uID
			}
		case <-deadline:
			diagLog(fmt.Sprintf("uploadFileViaSend timeout msgId=%q fileId=%q fileModelId=%q uuid=%q", msgID, fileID, modelID, uuid))
			return nil, fmt.Errorf("uploadFileViaSend timeout: msgId=%s fileId=%s", msgID, fileID)
		}
	}
	if msgID != "" {
		a.recallUploadedMsg(m, chatType, peerUid, msgID)
	}
	id := fileID
	if id == "" {
		id = uuid
	}
	if id == "" {
		id = modelID
	}
	if id == "" {
		return nil, fmt.Errorf("uploadFileViaSend no file id (msgId=%s)", msgID)
	}
	return map[string]any{"fileId": fileID, "fileModelId": modelID, "uuid": uuid}, nil
}

// extractSentFileID pulls the msgId and file-element ids out of an onAddSendMsg
// echo, whose payload is a bare record or a [record, ...] array.
func (a *groupAtom) extractSentFileID(ev *CallbackEvent) (msgID, fileID, modelID, uuid string) {
	if ev == nil || len(ev.Args) == 0 {
		return "", "", "", ""
	}
	data, err := a.napi.argToValue(ev.Args[0])
	if err != nil {
		return "", "", "", ""
	}
	defer release(data)
	raw, err := (&miscAtom{napi: a.napi}).jsonOf(data)
	if err != nil || len(raw) == 0 {
		return "", "", "", ""
	}
	var arr []map[string]any
	if err := json.Unmarshal(raw, &arr); err == nil && len(arr) > 0 {
		return a.fileIDsFromRecord(arr[0])
	}
	var rec map[string]any
	if err := json.Unmarshal(raw, &rec); err == nil {
		return a.fileIDsFromRecord(rec)
	}
	return "", "", "", ""
}

// fileIDsFromRecord reads the file element's id fields and the message id.
func (a *groupAtom) fileIDsFromRecord(rec map[string]any) (msgID, fileID, modelID, uuid string) {
	msgID = strAny(rec["msgId"])
	els, _ := rec["elements"].([]any)
	for _, e := range els {
		em, ok := e.(map[string]any)
		if !ok {
			continue
		}
		fe, ok := em["fileElement"].(map[string]any)
		if !ok {
			continue
		}
		fileID = strAny(fe["fileId"])
		modelID = strAny(fe["fileModelId"])
		uuid = strAny(fe["fileUuid"])
		if fileID != "" || modelID != "" || uuid != "" {
			return
		}
	}
	return
}

// recallUploadedMsg withdraws the just-sent file message so no chat card stays.
func (a *groupAtom) recallUploadedMsg(m NapiValue, chatType int, peerUid, msgID string) {
	peer, err := a.ser.peer(chatType, peerUid)
	if err != nil {
		diagLog(fmt.Sprintf("uploadFileViaSend recall peer err=%v", err))
		return
	}
	ids, err := a.ser.goToJS([]string{msgID})
	if err != nil {
		release(peer)
		diagLog(fmt.Sprintf("uploadFileViaSend recall ids err=%v", err))
		return
	}
	_, err = a.ser.callFireForget(m, "recallMsg", peer, ids)
	diagLog(fmt.Sprintf("uploadFileViaSend recall msgId=%s err=%v", msgID, err))
}

// uploadRMArgObj builds the uploadRMFileWithoutMsg argument object. ntv2 is a
// pinned value consumed by the object (released by the caller).
func (a *groupAtom) uploadRMArgObj(filePath string, bizType int32, peerUid, transferID string, ntv2 NapiValue) (NapiValue, error) {
	obj, err := a.napi.Object()
	if err != nil {
		return 0, err
	}
	fail := func(e error) (NapiValue, error) {
		release(obj)
		return 0, e
	}
	setStr := func(name, val string) error {
		v, err := a.napi.String(val)
		if err != nil {
			return err
		}
		defer release(v)
		return a.napi.SetNamedProperty(obj, name, v)
	}
	if err := setStr("filePath", filePath); err != nil {
		return fail(err)
	}
	bt, err := a.napi.Int32(bizType)
	if err != nil {
		return fail(err)
	}
	if err := a.napi.SetNamedProperty(obj, "bizType", bt); err != nil {
		release(bt)
		return fail(err)
	}
	release(bt)
	if err := setStr("peerUid", peerUid); err != nil {
		return fail(err)
	}
	if err := setStr("transferId", transferID); err != nil {
		return fail(err)
	}
	if err := a.napi.SetNamedProperty(obj, "useNTV2", ntv2); err != nil {
		return fail(err)
	}
	return obj, nil
}

// waitUploadDone waits for a RichMedia callback after one variant call,
// returning the decoded result on completion and logging every other callback
// name observed within the window.
func (a *groupAtom) waitUploadDone(chans map[string]chan *CallbackEvent, tag string, timeout time.Duration) (map[string]any, bool, []string) {
	deadline := time.After(timeout)
	var seen []string
	for {
		select {
		case ev := <-chans["onRichMediaUploadComplete"]:
			diagLog(fmt.Sprintf("uploadRMFile %s got onRichMediaUploadComplete", tag))
			out, err := a.uploadRMReply(ev)
			if err != nil {
				diagLog(fmt.Sprintf("uploadRMFile %s uploadRMReply err=%v", tag, err))
				return nil, false, []string{"onRichMediaUploadComplete"}
			}
			return out, true, nil
		case ev := <-chans["onRichMediaProgerssUpdate"]:
			seen = append(seen, "onRichMediaProgerssUpdate")
			diagLog(fmt.Sprintf("uploadRMFile %s onRichMediaProgerssUpdate %s", tag, a.uploadEvBrief(ev)))
		case ev := <-chans["onRichMediaDownloadComplete"]:
			seen = append(seen, "onRichMediaDownloadComplete")
			diagLog(fmt.Sprintf("uploadRMFile %s onRichMediaDownloadComplete %s", tag, a.uploadEvBrief(ev)))
		case ev := <-chans["onGroupFileInfoUpdate"]:
			seen = append(seen, "onGroupFileInfoUpdate")
			diagLog(fmt.Sprintf("uploadRMFile %s onGroupFileInfoUpdate %s", tag, a.uploadEvBrief(ev)))
		case <-deadline:
			return nil, false, seen
		}
	}
}

// uploadEvBrief renders one callback payload compactly for the diagnostic log.
func (a *groupAtom) uploadEvBrief(ev *CallbackEvent) string {
	if ev == nil || len(ev.Args) == 0 {
		return "no-args"
	}
	data, err := a.napi.argToValue(ev.Args[0])
	if err != nil {
		return "arg-err"
	}
	defer release(data)
	raw, err := (&miscAtom{napi: a.napi}).jsonOf(data)
	if err != nil || len(raw) == 0 {
		return "undecodable"
	}
	return truncateRunes(string(raw), 220)
}

// newTransferID mints an opaque correlation string; the kernel echoes it back
// in onRichMediaUploadComplete.
func newTransferID() string {
	return fmt.Sprintf("bf-%d-%d", time.Now().UnixNano(), os.Getpid())
}

// tempMsgListenerMulti installs one msg listener carrying several callback
// names, each bound to its own channel, so a caller can observe which event
// the kernel actually dispatches. Returns name->channel plus a cleanup.
func (a *groupAtom) tempMsgListenerMulti(m NapiValue, names []string) (map[string]chan *CallbackEvent, func(), error) {
	br := currentBridge()
	if br == nil || br.submit == nil || br.readEvent == nil || br.hub == nil {
		return nil, nil, ErrNoBridge
	}
	listener, err := a.napi.Object()
	if err != nil {
		return nil, nil, err
	}
	chans := make(map[string]chan *CallbackEvent, len(names))
	ids := make(map[string]uint32, len(names))
	cbs := make([]NapiValue, 0, len(names))
	releaseAll := func() {
		for _, cb := range cbs {
			release(cb)
		}
		release(listener)
	}
	unregisterAll := func() {
		for _, n := range ids {
			br.hub.unregister(n)
		}
	}
	for _, name := range names {
		id, ch := br.hub.register()
		cb, cerr := a.napi.CreateFunction(name, int32(id))
		if cerr != nil {
			unregisterAll()
			releaseAll()
			return nil, nil, cerr
		}
		if wrapped, werr := wrapNativeCallback(a.napi, cb); werr == nil && wrapped != 0 {
			release(cb)
			cb = wrapped
		} else {
			release(wrapped)
		}
		if serr := a.napi.SetNamedProperty(listener, name, cb); serr != nil {
			release(cb)
			unregisterAll()
			releaseAll()
			return nil, nil, serr
		}
		cbs = append(cbs, cb)
		ids[name] = id
		chans[name] = ch
	}
	lidV, err := a.napi.CallMethod(m, "addKernelMsgListener", listener)
	if err != nil {
		unregisterAll()
		releaseAll()
		return nil, nil, err
	}
	lid, lidErr := a.napi.ReadInt32(lidV)
	lidStr := ""
	lidIsStr := false
	if lidErr != nil {
		if s, serr := a.napi.ReadString(lidV); serr == nil {
			lidStr = s
			lidIsStr = true
		}
	}
	diagLog(fmt.Sprintf("tempMsgListenerMulti addKernelMsgListener lid=%d lidStr=%q lidErr=%v names=%d", lid, lidStr, lidErr, len(names)))
	release(lidV)

	removed := false
	cleanup := func() {
		if removed {
			return
		}
		removed = true
		var lidArg NapiValue
		var e error
		if lidIsStr {
			lidArg, e = a.napi.String(lidStr)
		} else {
			lidArg, e = a.napi.Int32(lid)
		}
		if e == nil {
			if res, e2 := a.napi.CallMethod(m, "removeKernelMsgListener", lidArg); e2 == nil {
				release(res)
			}
			release(lidArg)
		}
		unregisterAll()
		releaseAll()
	}
	return chans, cleanup, nil
}

// uploadRMReply decodes the onRichMediaUploadComplete payload into the file id.
func (a *groupAtom) uploadRMReply(ev *CallbackEvent) (map[string]any, error) {
	if ev == nil || len(ev.Args) == 0 {
		return nil, fmt.Errorf("upload event empty")
	}
	data, err := a.napi.argToValue(ev.Args[0])
	if err != nil {
		return nil, err
	}
	defer release(data)
	raw, err := (&miscAtom{napi: a.napi}).jsonOf(data)
	if err != nil || len(raw) == 0 {
		return nil, fmt.Errorf("upload payload empty")
	}
	diagLog(fmt.Sprintf("uploadRMFile uploadRMReply raw=%s", truncateRunes(string(raw), 400)))
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	common := mapAny(m["commonFileInfo"])
	return map[string]any{
		"fileId":      strAny(m["fileId"]),
		"fileModelId": strAny(m["fileModelId"]),
		"uuid":        strAny(common["uuid"]),
		"retMsg":      strAny(m["fileErrMsg"]),
	}, nil
}

// sendSsoOidb sends one raw SSO command and returns the response payload.
func (a *groupAtom) sendSsoOidb(cmdName string, payload []byte) ([]byte, error) {
	m, err := a.msgService()
	if err != nil {
		return nil, err
	}
	defer release(m)
	if err := a.ser.hasMethod(m, "sendSsoCmdReqByContend"); err != nil {
		return nil, err
	}
	buf, err := a.ser.bufferFrom(payload)
	if err != nil {
		return nil, err
	}
	defer release(buf)
	// Verify the JS Buffer carries exactly the intended bytes; a mismatch would
	// otherwise look like a server-side decode rejection.
	match := false
	if back, bok := a.ser.bufferBytes(buf); bok {
		match = string(back) == string(payload)
	}
	diagLog(fmt.Sprintf("sendSsoOidb cmd=%s len=%d bufMatch=%v hex=%s", cmdName, len(payload), match, hex.EncodeToString(payload[:minInt(len(payload), 96)])))
	cv, err := a.napi.String(cmdName)
	if err != nil {
		return nil, err
	}
	defer release(cv)
	r, err := a.napi.CallMethod(m, "sendSsoCmdReqByContend", cv, buf)
	if err != nil {
		release(r)
		return nil, err
	}
	v, err := awaitIfNeeded(a.napi, a.ser, r)
	if err != nil {
		release(v)
		return nil, err
	}
	defer release(v)
	if n, ok := a.ser.readIntField(v, "result"); ok && n != 0 {
		msg := a.ser.readStringField(v, "errMsg")
		// Dump whatever response body came back: 145 carries no business body
		// (the dispatcher rejected before the handler), non-145 may carry a
		// decodable OIDB envelope whose inner body explains the handler rejection.
		if resp, rok := a.ssoRespBytes(v); rok && len(resp) > 0 {
			diagLog(fmt.Sprintf("sendSsoOidb cmd=%s result=%d kind=%s errMsg=%q respHex=%s",
				cmdName, n, oidbResultKind(n), msg, hex.EncodeToString(resp[:minInt(len(resp), 256)])))
		} else {
			diagLog(fmt.Sprintf("sendSsoOidb cmd=%s result=%d kind=%s errMsg=%q respEmpty=true",
				cmdName, n, oidbResultKind(n), msg))
		}
		return nil, fmt.Errorf("sso %s result=%d %s", cmdName, n, msg)
	}
	raw, ok := a.ssoRespBytes(v)
	if !ok || len(raw) == 0 {
		return nil, fmt.Errorf("sso %s: empty response", cmdName)
	}
	return raw, nil
}

// ssoRespBytes reads the response Buffer from sendSsoCmdReqByContend; the
// native field is rspbuffer, alongside the older respBuf/data names.
func (a *groupAtom) ssoRespBytes(v NapiValue) ([]byte, bool) {
	if raw, ok := a.ser.respBytes(v); ok && len(raw) > 0 {
		return raw, true
	}
	for _, name := range []string{"rspbuffer", "rspBuf", "rsp_buffer", "respBuffer", "resp_buffer", "respBuf", "responseBuf"} {
		pv, err := a.napi.GetNamedProperty(v, name)
		if err != nil || pv == 0 {
			release(pv)
			continue
		}
		tag := a.ser.jsTag(pv)
		if tag == "[object Null]" || tag == "[object Undefined]" {
			release(pv)
			continue
		}
		raw, ok := a.ser.bufferBytes(pv)
		release(pv)
		if ok && len(raw) > 0 {
			return raw, true
		}
	}
	return nil, false
}

// parseGroupFileDownloadURL decodes 0x6D6_2 and builds the ftn_handler link.
func parseGroupFileDownloadURL(raw []byte, fileID string) (string, error) {
	env := pbDecode(raw)
	body := raw
	if cmd, ok := env[1].(uint64); ok && cmd == 0x6d6 {
		if code, ok2 := env[3].(uint64); ok2 && code != 0 {
			return "", fmt.Errorf("oidb 0x6d6_2 error %d: %s", code, pbPBString(env[5]))
		}
		if b, ok2 := env[4].([]byte); ok2 {
			body = b
		}
	}
	m := pbDecode(body)
	dl := m
	if b, ok2 := m[3].([]byte); ok2 {
		dl = pbDecode(b)
	}
	if code, ok2 := dl[1].(uint64); ok2 && code != 0 {
		return "", fmt.Errorf("group file url retCode=%d %s", code, pbPBString(dl[2]))
	}
	dns := pbPBString(dl[5])
	if dns == "" {
		dns = pbPBString(dl[4])
	}
	urlBytes, _ := dl[6].([]byte)
	if dns == "" || len(urlBytes) == 0 {
		return "", fmt.Errorf("group file url response missing dns/url")
	}
	return fmt.Sprintf("https://%s/ftn_handler/%s/?fname=%s", dns, strings.ToUpper(hex.EncodeToString(urlBytes)), fileID), nil
}

// groupFileUrl resolves a group file id to a downloadable ftn_handler URL over
// OIDB 0x6D6_2. The native rich-media list carries no url.
func (a *groupAtom) groupFileUrl(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	groupCode := argString(args, 0)
	fileID := argString(args, 1)
	busID := argInt(args, 2)
	if groupCode == "" || fileID == "" {
		return nil, fmt.Errorf("groupFileUrl requires groupId and fileId")
	}
	if busID <= 0 {
		busID = 102
	}
	// Linux QQ 3.2.x's 0x6d6_2 body is the uid-era flat request: field1 is the peer
	// uid string (group number), field2 is 4, field3 is the file business id,
	// field4 is the file uuid, and fields 5/7 are mutually exclusive flags.
	buildBody := func(file string, flags int) []byte {
		b := pbStr(1, groupCode)
		b = append(b, pbUint(2, 4)...)
		b = append(b, pbUint(3, uint64(busID))...)
		if file != "" {
			b = append(b, pbStr(4, file)...)
		}
		if flags&1 != 0 {
			b = append(b, pbUint(5, 1)...)
		}
		if flags&2 != 0 {
			b = append(b, pbUint(7, 1)...)
		}
		return b
	}
	buildEnv := func(body []byte, reserved bool) []byte {
		e := pbUint(1, 0x6d6)
		e = append(e, pbUint(2, 2)...)
		e = append(e, pbBytes(4, body)...)
		if reserved {
			e = append(e, pbUint(12, 1)...)
		}
		return e
	}
	type attempt struct {
		cmd     string
		payload []byte
		label   string
	}
	// Ask QQ's own utility what SSO command it maps to OIDB 0x6d6/2; keeps the
	// command spelling authoritative instead of guessing.
	cmdFromUtil := ""
	if s, jerr := evalJS(a.napi, `return (function(){try{
		var w=globalThis.__goqWrapperFound;
		var u=w&&w.NodeQQNTWrapperUtil;
		if(!u) return "no-util";
		if(typeof u.getSsoCmdOfOidbReq!=="function") return "no-fn";
		var r=u.getSsoCmdOfOidbReq(0x6d6,2);
		if(typeof r==="string") return r;
		if(r&&r.cmd) return String(r.cmd);
		return JSON.stringify(r);
	}catch(e){return "err:"+String(e).slice(0,120);}})()`); jerr == nil && s != "" {
		cmdFromUtil = s
	}
	diagLog(fmt.Sprintf("groupFileUrl getSsoCmdOfOidbReq=%q", truncateRunes(cmdFromUtil, 120)))
	cmdL := "OidbSvcTrpcTcp.0x6d6_2"
	if strings.HasPrefix(cmdFromUtil, "OidbSvc") {
		cmdL = cmdFromUtil
	}
	bodyF5 := buildBody(fileID, 1)
	bodyF7 := buildBody(fileID, 2)
	envF5 := buildEnv(bodyF5, true)
	// The SSO "contend" path reports cmd not found for every spelling, so try
	// the numeric OIDB APIs (ECDH sendOIDBRequest*) and raw MSF send first.
	if u, diag := a.tryJsOidbFallbacks(fileID, bodyF5, bodyF7, envF5); u != "" {
		return map[string]any{"url": u}, nil
	} else if diag != "" {
		diagLog(fmt.Sprintf("groupFileUrl jsOidbFallback result=%s", truncateRunes(diag, 1400)))
	}
	// Keep the last known SSO shapes as a short fallback.
	attempts := []attempt{
		{cmdL, bodyF5, "raw-f5"},
		{cmdL, bodyF7, "raw-f7"},
		{cmdL, envF5, "env-f5"},
	}
	var errs []string
	for _, at := range attempts {
		raw, serr := a.sendSsoOidb(at.cmd, at.payload)
		if serr != nil {
			diagLog(fmt.Sprintf("groupFileUrl attempt %s cmd=%s payloadLen=%d payloadHex=%s err=%v", at.label, at.cmd, len(at.payload), hex.EncodeToString(at.payload[:minInt(len(at.payload), 96)]), serr))
			errs = append(errs, at.label+": "+serr.Error())
			continue
		}
		u, perr := parseGroupFileDownloadURL(raw, fileID)
		if perr == nil {
			diagLog(fmt.Sprintf("groupFileUrl attempt %s ok rawLen=%d", at.label, len(raw)))
			return map[string]any{"url": u}, nil
		}
		diagLog(fmt.Sprintf("groupFileUrl attempt %s cmd=%s payloadLen=%d payloadHex=%s rawLen=%d parseErr=%v rawHex=%s", at.label, at.cmd, len(at.payload), hex.EncodeToString(at.payload[:minInt(len(at.payload), 96)]), len(raw), perr, hex.EncodeToString(raw[:minInt(len(raw), 96)])))
		errs = append(errs, at.label+": "+perr.Error())
	}
	return nil, fmt.Errorf("groupFileUrl failed: %s", strings.Join(errs, " | "))
}

// privateFileUrl resolves a private file uuid+hash to a download URL through
// OIDB 0xE37_1200. The server deserializer requires the field99999 cookie.
func (a *groupAtom) privateFileUrl(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	selfUid, fileID, fileHash := argString(args, 0), argString(args, 1), argString(args, 2)
	if selfUid == "" || fileID == "" || fileHash == "" {
		return nil, fmt.Errorf("privateFileUrl requires selfUid, fileId and fileHash")
	}
	cmd := "OidbSvcTrpcTcp.0xe37_1200"
	if s, jerr := evalJS(a.napi, `return (function(){try{
		var w=globalThis.__goqWrapperFound;
		var u=w&&w.NodeQQNTWrapperUtil;
		if(!u||typeof u.getSsoCmdOfOidbReq!=="function") return "";
		var r=u.getSsoCmdOfOidbReq(0xe37,1200);
		if(typeof r==="string") return r;
		if(r&&r.cmd) return String(r.cmd);
		return "";
	}catch(e){return "";}})()`); jerr == nil && strings.HasPrefix(s, "OidbSvc") {
		cmd = s
	}
	env := buildPrivateFileRequestEnv(selfUid, fileID, fileHash)
	body := buildPrivateFileRequestBody(selfUid, fileID, fileHash)
	var errs []string
	// The contend API may wrap the OIDB envelope itself, so try both shapes.
	for _, payload := range [][]byte{env, body} {
		raw, serr := a.sendSsoOidb(cmd, payload)
		if serr != nil {
			errs = append(errs, serr.Error())
			continue
		}
		u, perr := parsePrivateFileURL(raw)
		if perr == nil {
			return map[string]any{"url": u}, nil
		}
		errs = append(errs, perr.Error())
	}
	return nil, fmt.Errorf("privateFileUrl failed: %s", strings.Join(errs, " | "))
}

// buildPrivateFileRequestBody encodes OidbPrivateFileDownloadReq.
func buildPrivateFileRequestBody(selfUid, fileID, fileHash string) []byte {
	inner := pbStr(10, selfUid)
	inner = append(inner, pbStr(20, fileID)...)
	inner = append(inner, pbUint(30, 2)...)
	inner = append(inner, pbStr(60, fileHash)...)
	inner = append(inner, pbUint(601, 0)...)
	body := pbUint(1, 1200)
	body = append(body, pbUint(2, 1)...)
	body = append(body, pbBytes(14, inner)...)
	body = append(body, pbUint(101, 3)...)
	body = append(body, pbUint(102, 103)...)
	body = append(body, pbUint(200, 1)...)
	body = append(body, pbBytes(99999, []byte{0xc0, 0x85, 0x2c, 0x01})...)
	return body
}

// buildPrivateFileRequestEnv wraps the request body in the OidbBase envelope.
func buildPrivateFileRequestEnv(selfUid, fileID, fileHash string) []byte {
	env := pbUint(1, 0xe37)
	env = append(env, pbUint(2, 1200)...)
	env = append(env, pbBytes(4, buildPrivateFileRequestBody(selfUid, fileID, fileHash))...)
	return env
}

// parsePrivateFileURL decodes the 0xE37_1200 reply into the download URL.
func parsePrivateFileURL(raw []byte) (string, error) {
	env := pbDecode(raw)
	body := raw
	if cmd, ok := env[1].(uint64); ok && cmd == 0xe37 {
		if code, ok2 := env[3].(uint64); ok2 && code != 0 {
			return "", fmt.Errorf("oidb 0xe37_1200 error %d: %s", code, pbPBString(env[5]))
		}
		if b, ok2 := env[4].([]byte); ok2 {
			body = b
		}
	}
	m := pbDecode(body)
	inner := m
	if b, ok2 := m[14].([]byte); ok2 {
		inner = pbDecode(b)
	}
	res := inner
	if b, ok2 := inner[30].([]byte); ok2 {
		res = pbDecode(b)
	}
	server := pbPBString(res[20])
	port, _ := res[40].(uint64)
	urlStr := pbPBString(res[50])
	if server == "" || port == 0 || urlStr == "" {
		return "", fmt.Errorf("private file url response invalid")
	}
	return fmt.Sprintf("http://%s:%d%s&isthumb=0", server, uint32(port), urlStr), nil
}

// tryJsOidbFallbacks tries the numeric OIDB APIs exposed on the live session
// (ECDH sendOIDBRequest/V2 with cmd/serviceType/subCmd) and raw MSF
// sendMsfRequest. Calls run as JS promises with a bounded poll so a hanging
// native promise never blocks the bridge thread.
func (a *groupAtom) tryJsOidbFallbacks(fileID string, bodyF5, bodyF7, envF5 []byte) (string, string) {
	hexF5 := hex.EncodeToString(bodyF5)
	hexF7 := hex.EncodeToString(bodyF7)
	b64F5 := base64.StdEncoding.EncodeToString(bodyF5)
	hexEnv := hex.EncodeToString(envF5)
	setup := `return (function(){try{
		var w=globalThis.__goqWrapperFound;
		var s=globalThis.__goqLiveSess||globalThis.__bf_sess;
		if(!s && w && w.NodeIQQNTWrapperSession){
			var C=w.NodeIQQNTWrapperSession;
			var g=C.getNTWrapperSession||C.get||C.getSession;
			if(g){ var ids=['nt_1','nt_2','nt_3','nt_4','nt_5']; for(var i=0;i<ids.length;i++){try{var t=g(ids[i]); if(t){s=t;break;}}catch(e){}} }
		}
		if(!s) return 'ERR no-session wrapper='+(!!w);
		var e=null; try{ if(typeof s.getECDHService==='function') e=s.getECDHService(); }catch(ex){}
		var m=null; try{ if(typeof s.getMSFService==='function') m=s.getMSFService(); }catch(ex){}
		globalThis.__goqEcdh=e; globalThis.__goqMsf=m;
		return 'OK ecdh='+(!!e)+' sendOIDBRequest='+(e?typeof e.sendOIDBRequest:'-')+' sendOIDBRequestV2='+(e?typeof e.sendOIDBRequestV2:'-')+' msf='+(!!m)+' sendMsfRequest='+(m?typeof m.sendMsfRequest:'-');
	}catch(ex){return 'EXC '+String(ex).slice(0,160);}})()`
	if s, serr := a.sess(); serr == nil && s != 0 {
		if g, gerr := a.napi.GetGlobal(); gerr == nil {
			_ = a.napi.SetNamedProperty(g, "__goqLiveSess", s)
			release(g)
		}
	}
	setupOut, serr := evalJS(a.napi, setup)
	diagLog(fmt.Sprintf("groupFileUrl jsOidbFallback setup=%s err=%v", truncateRunes(setupOut, 300), serr))
	if serr != nil || !strings.HasPrefix(setupOut, "OK") {
		return "", "setup=" + setupOut
	}
	fire := fmt.Sprintf(`return (function(){try{
		var R={}; globalThis.__goqOidbResults=R;
		function pack(v){
			var o={}; try{
				if(v&&typeof v==='object'&&typeof v.length==='number'&&typeof v.slice==='function'){
					o.kind=Object.prototype.toString.call(v); o.len=v.length;
					try{o.b64=Buffer.from(v).toString('base64');}catch(e){}
				} else if(v&&typeof v==='object'){
					o.kind=Object.prototype.toString.call(v);
					o.keys=Object.keys(v).slice(0,20);
					['result','errMsg','retCode','code','error','status'].forEach(function(k){ if(v[k]!==undefined&&v[k]!==null) o[k]=String(v[k]).slice(0,200); });
					var ks=['rspbuffer','pbBuffer','buffer','data','rspBuf','respBuf','body'];
					for(var i=0;i<ks.length;i++){ var b=v[ks[i]]; if(b!==undefined&&b!==null){ try{o.b64=Buffer.from(b).toString('base64');}catch(e){ try{o.str=String(b).slice(0,500);}catch(e2){} } break; } }
				} else { o.val=String(v).slice(0,300); }
			}catch(e){o.serErr=String(e).slice(0,120);}
			return o;
		}
		function attach(tag,p){
			if(p&&typeof p.then==='function'){
				p.then(function(v){R[tag]={done:true,snap:pack(v)};},function(er){R[tag]={done:true,err:String(er).slice(0,300)};});
				setTimeout(function(){ if(R[tag]&&!R[tag].done) R[tag]={done:true,timeout:true}; },4000);
			} else { R[tag]={done:true,snap:pack(p)}; }
		}
		function goE(tag,meth,data,extra){
			R[tag]={done:false};
			try{ var e=globalThis.__goqEcdh; if(!e||typeof e[meth]!=='function'){R[tag]={done:true,err:'no-'+meth};return;} attach(tag,e[meth].call(e,0x6d6,0,2,data,extra)); }
			catch(ex){R[tag]={done:true,err:'EXC '+String(ex).slice(0,220)};}
		}
		function goM(tag,cmd,hexdata){
			R[tag]={done:false};
			try{ var m=globalThis.__goqMsf; if(!m||typeof m.sendMsfRequest!=='function'){R[tag]={done:true,err:'no-sendMsfRequest'};return;}
				var opt={sendTimeout:5000,sendTimeoutOnSlowNet:5000,resendNum:0,sendOptions:0,reqTargetAccountType:0,account:'',accountType:0,transInfoMap:new Map()};
				attach(tag,m.sendMsfRequest.call(m,'1',cmd,Buffer.from(hexdata,'hex'),opt));
			}catch(ex){R[tag]={done:true,err:'EXC '+String(ex).slice(0,220)};}
		}
		var H5='%s', B5='%s', H7='%s', HE='%s';
		goE('ecdh-hex-f5','sendOIDBRequest',H5,'');
		goE('ecdh-b64-f5','sendOIDBRequest',B5,'');
		goE('ecdh-hex-f5-arr','sendOIDBRequest',H5,[]);
		goE('ecdh-hex-f7','sendOIDBRequest',H7,'');
		goE('ecdh-env-hex','sendOIDBRequest',HE,'');
		goE('ecdh2-hex-f5','sendOIDBRequestV2',H5,'');
		goE('ecdh2-b64-f5','sendOIDBRequestV2',B5,'');
		goM('msf-env-l','OidbSvcTrpcTcp.0x6d6_2',HE);
		goM('msf-env-u','OidbSvcTrpcTcp.0x6D6_2',HE);
		goM('msf-raw-l','OidbSvcTrpcTcp.0x6d6_2',H5);
		goM('msf-raw-u','OidbSvcTrpcTcp.0x6D6_2',H5);
		return 'fired';
	}catch(ex){return 'EXC '+String(ex).slice(0,180);}})()`, hexF5, b64F5, hexF7, hexEnv)
	fireOut, ferr := evalJS(a.napi, fire)
	diagLog(fmt.Sprintf("groupFileUrl jsOidbFallback fire=%s err=%v", truncateRunes(fireOut, 200), ferr))
	if ferr != nil || fireOut != "fired" {
		return "", "fire=" + fireOut
	}
	deadline := time.Now().Add(5500 * time.Millisecond)
	lastJSON := ""
	for time.Now().Before(deadline) {
		js, jerr := evalJS(a.napi, `return JSON.stringify(globalThis.__goqOidbResults||{});`)
		if jerr == nil && js != "" {
			lastJSON = js
			var rm map[string]map[string]any
			if json.Unmarshal([]byte(js), &rm) == nil && len(rm) > 0 {
				allDone := true
				for _, v := range rm {
					if d, _ := v["done"].(bool); !d {
						allDone = false
						break
					}
				}
				if allDone {
					for name, v := range rm {
						if errs, _ := v["err"].(string); errs != "" {
							diagLog(fmt.Sprintf("groupFileUrl fallback %s err=%s", name, truncateRunes(errs, 260)))
							continue
						}
						if to, _ := v["timeout"].(bool); to {
							diagLog(fmt.Sprintf("groupFileUrl fallback %s timeout", name))
							continue
						}
						snap, _ := v["snap"].(map[string]any)
						if snap == nil {
							diagLog(fmt.Sprintf("groupFileUrl fallback %s no-snap", name))
							continue
						}
						rawHex, _ := snap["str"].(string)
						rawB64, _ := snap["b64"].(string)
						var raw []byte
						if rawB64 != "" {
							if b, derr := base64.StdEncoding.DecodeString(rawB64); derr == nil {
								raw = b
							}
						}
						if raw == nil && rawHex != "" {
							if b, derr := hex.DecodeString(strings.TrimSpace(rawHex)); derr == nil {
								raw = b
							}
						}
						diagLog(fmt.Sprintf("groupFileUrl fallback %s result kind=%v result=%v errMsg=%v keys=%v rawLen=%d", name, snap["kind"], snap["result"], snap["errMsg"], snap["keys"], len(raw)))
						if len(raw) > 0 {
							if u, perr := parseGroupFileDownloadURL(raw, fileID); perr == nil {
								diagLog(fmt.Sprintf("groupFileUrl fallback %s ok urlLen=%d", name, len(u)))
								return u, ""
							} else {
								diagLog(fmt.Sprintf("groupFileUrl fallback %s parseErr=%v rawHex=%s", name, perr, hex.EncodeToString(raw[:minInt(len(raw), 96)])))
							}
						}
					}
					return "", js
				}
			}
		}
		time.Sleep(180 * time.Millisecond)
	}
	return "", "timeout " + lastJSON
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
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
