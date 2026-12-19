package main

// atoms_listener.go — persistent kernel-listener registration and event
// normalization, migrated to goq's tryListener / tryGroupListener /
// tryBuddyListener plus __bf_push.
//
// Each listener is a plain JS object whose methods are native callbacks
// (CreateFunction) bound to persistent callbackHub handlers. The handlers run
// on the pump goroutine for the life of the process, so their callback ids are
// reserved once up front (registerHandler) and reused across registration
// retries, unlike the one-shot promise callbacks.
//
// Serialization reuses msgAtom.serValue, the cycle-safe walk that is the Go
// port of goq's ser(). jsStringify (plain JSON.stringify) is deliberately
// NOT used: QQ's message records are cyclic, so JSON.stringify throws, and the
// callback bridge has no way to clear the pending exception it leaves behind.

import (
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

// gListenerAtom holds the singleton listenerAtom so the group listener can be
// started lazily (on the first get_group_list) instead of at boot, which would
// touch getGroupService while QQ's C++ kernel is still initialising.
var gListenerAtom *listenerAtom
var gGroupListenerOnce sync.Once

// ensureGroupListener starts the group-notify listener (onGroupNotifiesUpdated)
// once login is observed. It is not started at boot: tryGroupListener calls getGroupService,
// and touching it at boot drains it through the bridge while the kernel is still
// initialising, creating the IKernelGroupService prematurely as a NULL shell.
func ensureGroupListener() {
	if gListenerAtom == nil {
		return
	}
	gGroupListenerOnce.Do(func() {
		go gListenerAtom.retry(gListenerAtom.tryGroupListener)
	})
}

// msgListenerNames are the 17 message-service callbacks goq registered.
// onMsgInfoListUpdate / onMsgInfoListAdd replay the whole history, so __bf_push
// scanned only their tail for a recall's gray tip instead of forwarding it all.
var msgListenerNames = []string{
	"onRecvMsg",
	"onRecvSysMsg",
	"onMsgInfoListUpdate",
	"onMsgInfoListAdd",
	"onAddSendMsg",
	"onMsgRecall",
	"onMsgDelete",
	"onMsgBoxChanged",
	"onMsgAbstractUpdate",
	"onKickedOffLine",
	"onRecvOnlineFileMsg",
	"onRichMediaDownloadComplete",
	"onGroupFileInfoUpdate",
	"onContactUnreadCntUpdate",
	"onInputStatusPush",
	"onUserOnlineStatusChanged",
	"onLineDev",
}

const (
	// listenerMaxTries matches goq's 120-attempt retry window.
	listenerMaxTries = 120
	listenerRetry    = time.Second
	// listTailScan is how many history records __bf_push walked from the end
	// looking for a revokeElement (a recall's gray tip is always fresh).
	listTailScan = 50
)

// listenerEventBody is the event frame body obrtd reads: the callback name plus
// the JSON-serialized argument array (goq pushLine's "name + ser(args)").
type listenerEventBody struct {
	Name    string          `json:"name"`
	Payload json.RawMessage `json:"payload"`
}

// listenerAtom holds the deps every listener registration needs.
type listenerAtom struct {
	napi   *Engine
	hub    *callbackHub
	events chan<- []byte
	ser    *msgAtom // cycle-safe serValue / jsTag reuse (goq ser())

	msgIDs  map[string]uint32 // reserved handler id per msg callback name
	groupID uint32
	buddyID uint32
	loginID uint32
	// buddyListID handles onBuddyListChange(/V2): invalidate the friend caches.
	buddyListID uint32
	// Registered flags make each try idempotent: a successful registration ends
	// the retry, and a later call cannot add a duplicate listener.
	msgDone   atomic.Bool
	groupDone atomic.Bool
	buddyDone atomic.Bool
	loginDone atomic.Bool
}

// acceptedRet decodes addKernel*Listener's return value. Builds differ: the
// message/buddy APIs answer an int32, the group API answers a JS String id,
// and login may answer undefined/object. A non-nullish value other than -1 is
// accepted so a listener is never re-registered just because the type differs.
func (l *listenerAtom) acceptedRet(ret NapiValue, tag string) bool {
	if ret == 0 {
		diagLog(fmt.Sprintf("%s ret zero", tag))
		return false
	}
	if n, err := l.napi.ReadInt32(ret); err == nil {
		diagLog(fmt.Sprintf("%s ret=%d", tag, n))
		return n != -1
	}
	if s, err := l.napi.ReadString(ret); err == nil && s != "" {
		diagLog(fmt.Sprintf("%s ret=%q", tag, s))
		return s != "-1"
	}
	jt := l.ser.jsTag(ret)
	diagLog(fmt.Sprintf("%s ret tag=%s", tag, jt))
	return jt != "[object Undefined]" && jt != "[object Null]"
}

// installListeners registers the three kernel listeners (msg + group + buddy).
// Registration is attempted immediately and then retried on a timer, exactly
// like goq, because early injection runs before the client builds its
// services. It returns immediately: the retries run on their own goroutines so
// boot never blocks on a service that has not appeared yet.
func installListeners(eng *Engine, hub *callbackHub, events chan<- []byte) error {
	if hub == nil {
		return ErrNoBridge
	}
	l := &listenerAtom{
		napi:   eng,
		hub:    hub,
		events: events,
		ser:    &msgAtom{napi: eng},
		msgIDs: make(map[string]uint32, len(msgListenerNames)),
	}
	for _, name := range msgListenerNames {
		l.msgIDs[name] = hub.registerHandler(l.msgHandler(name))
	}
	l.groupID = hub.registerHandler(l.groupHandler())
	l.buddyID = hub.registerHandler(l.buddyHandler())
	l.buddyListID = hub.registerHandler(l.buddyListHandler())
	l.loginID = hub.registerHandler(l.loginHandler())
	gListenerAtom = l

	go l.retry(l.tryMsgListener)
	go l.retry(l.tryBuddyListener)
	go l.retry(l.tryLoginListener)
	// The group listener touches getGroupService, which throws before login, so
	// it must not be registered at boot. Wait for the login identity (the same
	// gate the session grab uses) and only then start it, so a cold call never
	// builds a NULL shell or contends with a group-list lookup.
	go func() {
		for i := 0; i < listenerMaxTries; i++ {
			if loggedInGlobal(l.napi) {
				ensureGroupListener()
				return
			}
			time.Sleep(listenerRetry)
		}
	}()
	return nil
}

// retry runs one registration attempt per second until it succeeds or the
// window closes, the same bound goq's setInterval used.
func (l *listenerAtom) retry(try func() bool) {
	wait := listenerRetry
	for tries := 0; tries < listenerMaxTries; tries++ {
		if try() {
			return
		}
		time.Sleep(wait)
		if wait < 5*time.Second {
			wait += time.Second
		}
	}
}

// --- service objects (goq sess()/msgs()/groupService()/buddyService()) ---

func (l *listenerAtom) session() (NapiValue, error) {
	return l.napi.LiveSession()
}

func (l *listenerAtom) msgService() (NapiValue, error) {
	// goq msgs(): prefer the live session's getMsgService(); the captured
	// __bf_msgs may be the startup instance, which rejects a listener.
	if s, err := l.session(); err == nil {
		if m, merr := l.napi.CallMethod(s, "getMsgService"); merr == nil {
			return m, nil
		}
	}
	return l.napi.LiveMsgs()
}

func (l *listenerAtom) groupService() (NapiValue, error) {
	s, err := l.session()
	if err != nil {
		return 0, err
	}
	return l.napi.CallMethod(s, "getGroupService")
}

func (l *listenerAtom) buddyService() (NapiValue, error) {
	s, err := l.session()
	if err != nil {
		return 0, err
	}
	return l.napi.CallMethod(s, "getBuddyService")
}

// loginService resolves the kernel login service via the wrapper module's
// NodeIKernelLoginService class (the session has no getLoginService getter).
// It reuses the grab path's resolveRequire + requireWrapper (the __bf_rq global
// can be undefined in the goq C shell), which already require wrapper.node
// successfully.
func (l *listenerAtom) loginService() (NapiValue, error) {
	g, err := l.napi.GetGlobal()
	if err != nil {
		return 0, err
	}
	defer release(g)
	fn, recv, err := resolveRequire(l.napi, g)
	if err != nil {
		return 0, fmt.Errorf("login service: require: %v", err)
	}
	base, err := l.napi.GetWrapperPath()
	if err != nil || base == "" {
		return 0, fmt.Errorf("login service: wrapper path: %v", err)
	}
	diagLog(fmt.Sprintf("loginService wrapperPath=%q", base))
	w, err := requireWrapperCandidate(l.napi, fn, recv, base)
	if err != nil {
		return 0, fmt.Errorf("login service: require(wrapper) failed: %v", err)
	}
	defer release(w)
	cls, err := l.napi.GetNamedProperty(w, "NodeIKernelLoginService")
	if err != nil {
		return 0, fmt.Errorf("login service: NodeIKernelLoginService missing: %v", err)
	}
	defer release(cls)
	svc, err := l.napi.CallMethod(cls, "get")
	if err != nil {
		return 0, fmt.Errorf("login service: NodeIKernelLoginService.get() failed: %v", err)
	}
	return svc, nil
}

// loginHandler re-grabs the session when login completes: the C++ kernel group
// service (IKernelGroupService) is created only after login, so the shell
// session grabbed at boot must be replaced once onLoginFinish fires.
func (l *listenerAtom) loginHandler() func(*CallbackEvent) {
	return func(ev *CallbackEvent) {
		diagLog("loginHandler: onLoginFinish, re-grab session")
		if _, err := reGrabSession(l.napi); err != nil {
			diagLog(fmt.Sprintf("loginHandler re-grab err=%v", err))
		}
	}
}

// --- registration attempts (goq tryListener / tryGroup / tryBuddy) -----

func (l *listenerAtom) tryMsgListener() bool {
	if l.msgDone.Load() {
		return true
	}
	svc, err := l.msgService()
	if err != nil {
		return false
	}
	if l.ser.hasMethod(svc, "addKernelMsgListener") != nil {
		return false
	}
	listener, err := l.napi.Object()
	if err != nil {
		return false
	}
	defer release(listener)
	for _, name := range msgListenerNames {
		cb, err := l.napi.CreateFunction(name, int32(l.msgIDs[name]))
		if err != nil {
			return false
		}
		if err := l.napi.SetNamedProperty(listener, name, cb); err != nil {
			release(cb)
			return false
		}
		release(cb)
	}
	ret, err := l.napi.CallMethod(svc, "addKernelMsgListener", listener)
	if err != nil {
		return false
	}
	defer release(ret)
	if !l.acceptedRet(ret, "tryMsgListener") {
		return false
	}
	l.msgDone.Store(true)
	return true
}

func (l *listenerAtom) tryGroupListener() bool {
	if l.groupDone.Load() {
		return true
	}
	svc, err := l.groupService()
	if err != nil {
		diagLog(fmt.Sprintf("tryGroupListener groupService err=%v", err))
		return false
	}
	if l.ser.hasMethod(svc, "addKernelGroupListener") != nil {
		diagLog(fmt.Sprintf("tryGroupListener svc=%d tag=%q hasMethod addKernelGroupListener failed", uintptr(svc), l.ser.jsTag(svc)))
		return false
	}
	listener, err := l.napi.Object()
	if err != nil {
		diagLog(fmt.Sprintf("tryGroupListener Object err=%v", err))
		return false
	}
	defer release(listener)
	cb, err := l.napi.CreateFunction("onGroupNotifiesUpdated", int32(l.groupID))
	if err != nil {
		diagLog(fmt.Sprintf("tryGroupListener CreateFunction err=%v", err))
		return false
	}
	if err := l.napi.SetNamedProperty(listener, "onGroupNotifiesUpdated", cb); err != nil {
		release(cb)
		diagLog(fmt.Sprintf("tryGroupListener SetNamedProperty err=%v", err))
		return false
	}
	release(cb)
	ret, err := l.napi.CallMethod(svc, "addKernelGroupListener", listener)
	if err != nil {
		diagLog(fmt.Sprintf("tryGroupListener addKernelGroupListener err=%v", err))
		return false
	}
	defer release(ret)
	if !l.acceptedRet(ret, "tryGroupListener") {
		return false
	}
	l.groupDone.Store(true)
	return true
}

func (l *listenerAtom) tryBuddyListener() bool {
	if l.buddyDone.Load() {
		return true
	}
	svc, err := l.buddyService()
	if err != nil {
		return false
	}
	if l.ser.hasMethod(svc, "addKernelBuddyListener") != nil {
		return false
	}
	listener, err := l.napi.Object()
	if err != nil {
		return false
	}
	defer release(listener)
	cb, err := l.napi.CreateFunction("onBuddyReqChange", int32(l.buddyID))
	if err != nil {
		return false
	}
	if err := l.napi.SetNamedProperty(listener, "onBuddyReqChange", cb); err != nil {
		release(cb)
		return false
	}
	release(cb)
	// onBuddyListChange(/V2) is how the kernel reports a friend add/delete; both
	// names are registered because builds differ on which one they fire.
	for _, name := range []string{"onBuddyListChange", "onBuddyListChangeV2"} {
		cb, err := l.napi.CreateFunction(name, int32(l.buddyListID))
		if err != nil {
			return false
		}
		if err := l.napi.SetNamedProperty(listener, name, cb); err != nil {
			release(cb)
			return false
		}
		release(cb)
	}
	ret, err := l.napi.CallMethod(svc, "addKernelBuddyListener", listener)
	if err != nil {
		return false
	}
	defer release(ret)
	if !l.acceptedRet(ret, "tryBuddyListener") {
		return false
	}
	l.buddyDone.Store(true)
	return true
}

func (l *listenerAtom) tryLoginListener() bool {
	if l.loginDone.Load() {
		return true
	}
	diagLog("tryLoginListener enter")
	svc, err := l.loginService()
	if err != nil {
		diagLog(fmt.Sprintf("tryLoginListener loginService err=%v", err))
		return false
	}
	diagLog(fmt.Sprintf("tryLoginListener svc=%d", uintptr(svc)))
	if l.ser.hasMethod(svc, "addKernelLoginListener") != nil {
		diagLog("tryLoginListener hasMethod addKernelLoginListener failed")
		return false
	}
	listener, err := l.napi.Object()
	if err != nil {
		diagLog(fmt.Sprintf("tryLoginListener Object err=%v", err))
		return false
	}
	defer release(listener)
	cb, err := l.napi.CreateFunction("onLoginFinish", int32(l.loginID))
	if err != nil {
		diagLog(fmt.Sprintf("tryLoginListener CreateFunction err=%v", err))
		return false
	}
	if err := l.napi.SetNamedProperty(listener, "onLoginFinish", cb); err != nil {
		release(cb)
		diagLog(fmt.Sprintf("tryLoginListener SetNamedProperty err=%v", err))
		return false
	}
	release(cb)
	diagLog("tryLoginListener calling addKernelLoginListener")
	ret, err := l.napi.CallMethod(svc, "addKernelLoginListener", listener)
	if err != nil {
		diagLog(fmt.Sprintf("tryLoginListener addKernelLoginListener err=%v", err))
		return false
	}
	defer release(ret)
	// The call itself succeeding means the listener was accepted. This build
	// answers undefined for addKernelLoginListener; logging the shape is enough,
	// and login re-grab is handled by the session monitor, not this retry loop.
	_ = l.acceptedRet(ret, "tryLoginListener")
	diagLog(fmt.Sprintf("tryLoginListener registered ret tag=%s", l.ser.jsTag(ret)))
	l.loginDone.Store(true)
	return true
}

// isLoggedIn reports whether the client is already logged in. The shell session
// has no getSelfUin (status 1), and neither does getProfileService; the uin the
// selfAtom reads comes from globalThis.authData (the login identity), so probe
// that instead.
func (l *listenerAtom) isLoggedIn() bool {
	g, err := l.napi.GetGlobal()
	if err != nil {
		diagLog(fmt.Sprintf("isLoggedIn global err=%v", err))
		return false
	}
	defer release(g)
	auth, err := l.napi.GetNamedProperty(g, "authData")
	if err != nil || auth == 0 {
		diagLog(fmt.Sprintf("isLoggedIn authData err=%v", err))
		return false
	}
	defer release(auth)
	for _, name := range []string{"uin", "Uin", "uinStr"} {
		v, err := l.napi.GetNamedProperty(auth, name)
		if err != nil || v == 0 {
			continue
		}
		s, err := l.napi.ReadString(v)
		release(v)
		if err == nil && s != "" {
			diagLog(fmt.Sprintf("isLoggedIn authData.%s=%q", name, s))
			return true
		}
	}
	diagLog("isLoggedIn authData has no uin")
	return false
}

// --- handlers (run on the pump goroutine; every napi call goes through the
// thread-safe bridge, so this never races the JS thread) ---------------------

// groupFileEvtSubs fans the persistent msg listener's onGroupFileInfoUpdate
// payload out to in-flight groupFileSync waiters. QQ only dispatches this
// callback to the persistent native listener, so a temporary listener never
// receives it.
var (
	groupFileEvtMu   sync.Mutex
	groupFileEvtSubs = map[int]chan json.RawMessage{}
	groupFileEvtSeq  int
)

func subscribeGroupFileEvent() (int, chan json.RawMessage) {
	ch := make(chan json.RawMessage, 4)
	groupFileEvtMu.Lock()
	groupFileEvtSeq++
	id := groupFileEvtSeq
	groupFileEvtSubs[id] = ch
	groupFileEvtMu.Unlock()
	return id, ch
}

func unsubscribeGroupFileEvent(id int) {
	groupFileEvtMu.Lock()
	delete(groupFileEvtSubs, id)
	groupFileEvtMu.Unlock()
}

func publishGroupFileEvent(payload json.RawMessage) {
	groupFileEvtMu.Lock()
	for _, ch := range groupFileEvtSubs {
		select {
		case ch <- payload:
		default:
		}
	}
	groupFileEvtMu.Unlock()
}

func (l *listenerAtom) msgHandler(name string) func(*CallbackEvent) {
	return func(ev *CallbackEvent) {
		if name == "onGroupFileInfoUpdate" {
			payload, err := l.serializeArgs(ev.Args)
			if err == nil {
				diagLog(fmt.Sprintf("groupFile event persistent args=%d payloadLen=%d", len(ev.Args), len(payload)))
				l.push(name, payload)
				publishGroupFileEvent(payload)
				return
			}
			diagLog(fmt.Sprintf("groupFile event serialize err=%v", err))
		}
		l.routeMsg(name, ev.Args)
	}
}

func (l *listenerAtom) groupHandler() func(*CallbackEvent) {
	return func(ev *CallbackEvent) {
		// onGroupNotifiesUpdated(doubt, notifies): forward only the notifies
		// array (goq pushNotifies → __bf_push('groupNotify', [list])).
		if len(ev.Args) < 2 {
			return
		}
		list, err := l.napi.argToValue(ev.Args[1])
		if err != nil {
			return
		}
		list = l.notifyList(list)
		if list == 0 {
			return
		}
		raw, err := l.serializeValue(list)
		release(list)
		if err != nil {
			return
		}
		// A notify may be a join/leave/roster change: drop the cached group list
		// and the affected group's member cache so the next list call is fresh.
		l.invalidateGroupCaches(raw)
		payload, err := json.Marshal([]json.RawMessage{raw})
		if err != nil {
			return
		}
		l.push("groupNotify", payload)
	}
}

// invalidateGroupCaches drops the group-list cache on any notify and the member
// cache of each group named in the notify list, so a join/leave/notify shows up
// in the next get_group_list / get_group_member_list without a restart.
func (l *listenerAtom) invalidateGroupCaches(raw json.RawMessage) {
	if groupListCacheInvalidate != nil {
		groupListCacheInvalidate()
	}
	if groupMemberCacheInvalidate == nil {
		return
	}
	var items []map[string]any
	if json.Unmarshal(raw, &items) != nil {
		return
	}
	seen := map[string]bool{}
	for _, it := range items {
		code := notifyGroupCode(it)
		if code != "" && !seen[code] {
			seen[code] = true
			groupMemberCacheInvalidate(code)
		}
	}
}

// notifyGroupCode extracts the group code from one serialized notify entry; QQ
// puts it at groupCode or inside group.groupCode.
func notifyGroupCode(t map[string]any) string {
	if c := strOf(t["groupCode"]); c != "" {
		return c
	}
	if g, ok := t["group"].(map[string]any); ok {
		return strOf(g["groupCode"])
	}
	return ""
}

func (l *listenerAtom) buddyHandler() func(*CallbackEvent) {
	return func(ev *CallbackEvent) {
		// onBuddyReqChange(req): goq __bf_push('buddyReqChange', [req]).
		payload, err := l.serializeArgs(ev.Args)
		if err != nil {
			return
		}
		l.push("buddyReqChange", payload)
	}
}

func (l *listenerAtom) buddyListHandler() func(*CallbackEvent) {
	return func(ev *CallbackEvent) {
		// onBuddyListChange(/V2): drop the friend-list caches so the next
		// get_friend_list reflects an added/removed friend.
		if friendCacheInvalidate != nil {
			friendCacheInvalidate()
		}
	}
}

// routeMsg applies the __bf_push normalization rules to a message callback.
func (l *listenerAtom) routeMsg(name string, args []CallbackArg) {
	if name == "onMsgBoxChanged" || name == "onMsgAbstractUpdate" {
		return
	}
	if name == "onMsgInfoListUpdate" || name == "onMsgInfoListAdd" {
		l.routeListUpdate(args)
		return
	}
	payload, err := l.serializeArgs(args)
	if err != nil {
		if n := listenerSerFails.Add(1); n == 1 || n%100 == 0 {
			diagLog(fmt.Sprintf("listener serialize failed %s: %v (total=%d)", name, err, n))
		}
		return
	}
	l.push(name, payload)
}

// routeListUpdate replays history only when its tail carries a recall gray tip:
// scan the last listTailScan records for a revokeElement and forward that one
// record as onRecvMsg, otherwise drop the replay (goq __bf_push).
func (l *listenerAtom) routeListUpdate(args []CallbackArg) {
	if len(args) == 0 {
		return
	}
	list, err := l.napi.argToValue(args[0])
	if err != nil {
		return
	}
	gv, err := l.ser.serValue(list, 0, map[uintptr]bool{})
	release(list)
	if err != nil {
		return
	}
	items, ok := gv.([]any)
	if !ok {
		return
	}
	rec := findRevoke(items)
	if rec == nil {
		return
	}
	payload, err := json.Marshal([]any{rec})
	if err != nil {
		return
	}
	l.push("onRecvMsg", payload)
}

// notifyList unwraps a group-notify reply into its array, the same keys
// goq notifyList() tried when the value is a wrapped object.
func (l *listenerAtom) notifyList(v NapiValue) NapiValue {
	if l.ser.jsTag(v) == "[object Array]" {
		return v
	}
	for _, k := range []string{"notifies", "notifyList", "list", "infos", "data"} {
		sub, err := l.napi.GetNamedProperty(v, k)
		if err != nil {
			continue
		}
		if l.ser.jsTag(sub) == "[object Array]" {
			return sub
		}
	}
	return 0
}

// serializeArgs turns one callback's argument array into its JSON, the shape
// goq pushLine produced (ser(args)).
func (l *listenerAtom) serializeArgs(args []CallbackArg) (json.RawMessage, error) {
	out := make([]any, 0, len(args))
	for _, a := range args {
		v, err := l.napi.argToValue(a)
		if err != nil {
			return nil, err
		}
		gv, err := l.ser.serValue(v, 0, map[uintptr]bool{})
		release(v)
		if err != nil {
			return nil, err
		}
		out = append(out, gv)
	}
	return json.Marshal(out)
}

// serializeValue serializes one napi value (an array of records) to JSON.
func (l *listenerAtom) serializeValue(v NapiValue) (json.RawMessage, error) {
	gv, err := l.ser.serValue(v, 0, map[uintptr]bool{})
	if err != nil {
		return nil, err
	}
	return json.Marshal(gv)
}

// push builds one event frame and enqueues it. The send is non-blocking so a
// slow obrtd reader can never stall the pump goroutine (which would also delay
// promise awaits); a full queue drops the event, the same loss the ring already
// tolerates.
func (l *listenerAtom) push(name string, payload json.RawMessage) {
	diagLog("push " + name)
	raw, err := buildEventFrame(name, payload)
	if err != nil {
		return
	}
	select {
	case l.events <- raw:
	default:
		// Queue full: the event is dropped by design, but never silently.
		if n := listenerDrops.Add(1); n == 1 || n%100 == 0 {
			diagLog(fmt.Sprintf("listener queue full: dropped %s (total=%d)", name, n))
		}
	}
}

// listenerDrops counts events dropped because l.events was full.
var listenerDrops atomic.Int64

// listenerSerFails counts callback events dropped because serialization failed.
var listenerSerFails atomic.Int64

// buildEventFrame marshals the wire envelope for one pushed event.
func buildEventFrame(name string, payload json.RawMessage) ([]byte, error) {
	body, err := json.Marshal(listenerEventBody{Name: name, Payload: payload})
	if err != nil {
		return nil, err
	}
	return json.Marshal(frame{V: 1, T: tEvent, Body: body})
}

// findRevoke scans the tail of a serialized history list for the first record
// whose elements carry a revokeElement (a recall's gray tip).
func findRevoke(list []any) map[string]any {
	limit := len(list)
	if limit > listTailScan {
		limit = listTailScan
	}
	for i := len(list) - 1; i >= len(list)-limit; i-- {
		rec, ok := list[i].(map[string]any)
		if !ok {
			continue
		}
		if hasRevokeElement(rec) {
			return rec
		}
	}
	return nil
}

// hasRevokeElement reports whether one record has elements.grayTipElement.
// revokeElement set to a truthy (non-null) value.
func hasRevokeElement(rec map[string]any) bool {
	els, ok := rec["elements"].([]any)
	if !ok {
		return false
	}
	for _, el := range els {
		g, ok := el.(map[string]any)
		if !ok {
			continue
		}
		gte, ok := g["grayTipElement"].(map[string]any)
		if !ok {
			continue
		}
		if rev, ok := gte["revokeElement"]; ok && rev != nil {
			return true
		}
	}
	return false
}
