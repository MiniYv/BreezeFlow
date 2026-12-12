package main

// atoms_listener.go — persistent kernel-listener registration and event
// normalization, migrated from bridge.js's tryListener / tryGroupListener /
// tryBuddyListener plus __bf_push.
//
// Each listener is a plain JS object whose methods are native callbacks
// (CreateFunction) bound to persistent callbackHub handlers. The handlers run
// on the pump goroutine for the life of the process, so their callback ids are
// reserved once up front (registerHandler) and reused across registration
// retries, unlike the one-shot promise callbacks.
//
// Serialization reuses msgAtom.serValue, the cycle-safe walk that is the Go
// port of bridge.js's ser(). jsStringify (plain JSON.stringify) is deliberately
// NOT used: QQ's message records are cyclic, so JSON.stringify throws, and the
// callback bridge has no way to clear the pending exception it leaves behind.

import (
	"encoding/json"
	"time"
)

// msgListenerNames are the 17 message-service callbacks bridge.js registered.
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
	// listenerMaxTries matches bridge.js's 120-attempt retry window.
	listenerMaxTries = 120
	listenerRetry    = time.Second
	// listTailScan is how many history records __bf_push walked from the end
	// looking for a revokeElement (a recall's gray tip is always fresh).
	listTailScan = 50
)

// listenerEventBody is the event frame body obrtd reads: the callback name plus
// the JSON-serialized argument array (bridge.js pushLine's "name + ser(args)").
type listenerEventBody struct {
	Name    string          `json:"name"`
	Payload json.RawMessage `json:"payload"`
}

// listenerAtom holds the deps every listener registration needs.
type listenerAtom struct {
	napi   *Engine
	hub    *callbackHub
	events chan<- []byte
	ser    *msgAtom // cycle-safe serValue / jsTag reuse (bridge.js ser())

	msgIDs  map[string]uint32 // reserved handler id per msg callback name
	groupID uint32
	buddyID uint32
}

// installListeners registers the three kernel listeners (msg + group + buddy).
// Registration is attempted immediately and then retried on a timer, exactly
// like bridge.js, because early injection runs before the client builds its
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

	go l.retry(l.tryMsgListener)
	go l.retry(l.tryGroupListener)
	go l.retry(l.tryBuddyListener)
	return nil
}

// retry runs one registration attempt per second until it succeeds or the
// window closes, the same bound bridge.js's setInterval used.
func (l *listenerAtom) retry(try func() bool) {
	for tries := 0; tries < listenerMaxTries; tries++ {
		if try() {
			return
		}
		time.Sleep(listenerRetry)
	}
}

// --- service objects (bridge.js sess()/msgs()/groupService()/buddyService()) ---

func (l *listenerAtom) session() (NapiValue, error) {
	return l.napi.LiveSession()
}

func (l *listenerAtom) msgService() (NapiValue, error) {
	// bridge.js msgs(): prefer the live session's getMsgService(); the captured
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

// --- registration attempts (bridge.js tryListener / tryGroup / tryBuddy) -----

func (l *listenerAtom) tryMsgListener() bool {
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
	for _, name := range msgListenerNames {
		cb, err := l.napi.CreateFunction(name, int32(l.msgIDs[name]))
		if err != nil {
			return false
		}
		if err := l.napi.SetNamedProperty(listener, name, cb); err != nil {
			return false
		}
	}
	ret, err := l.napi.CallMethod(svc, "addKernelMsgListener", listener)
	if err != nil {
		return false
	}
	n, err := l.napi.ReadInt32(ret)
	if err != nil {
		return false
	}
	return n != -1
}

func (l *listenerAtom) tryGroupListener() bool {
	svc, err := l.groupService()
	if err != nil {
		return false
	}
	if l.ser.hasMethod(svc, "addKernelGroupListener") != nil {
		return false
	}
	listener, err := l.napi.Object()
	if err != nil {
		return false
	}
	cb, err := l.napi.CreateFunction("onGroupNotifiesUpdated", int32(l.groupID))
	if err != nil {
		return false
	}
	if err := l.napi.SetNamedProperty(listener, "onGroupNotifiesUpdated", cb); err != nil {
		return false
	}
	ret, err := l.napi.CallMethod(svc, "addKernelGroupListener", listener)
	if err != nil {
		return false
	}
	n, err := l.napi.ReadInt32(ret)
	if err != nil {
		return false
	}
	return n != -1
}

func (l *listenerAtom) tryBuddyListener() bool {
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
	cb, err := l.napi.CreateFunction("onBuddyReqChange", int32(l.buddyID))
	if err != nil {
		return false
	}
	if err := l.napi.SetNamedProperty(listener, "onBuddyReqChange", cb); err != nil {
		return false
	}
	ret, err := l.napi.CallMethod(svc, "addKernelBuddyListener", listener)
	if err != nil {
		return false
	}
	n, err := l.napi.ReadInt32(ret)
	if err != nil {
		return false
	}
	return n != -1
}

// --- handlers (run on the pump goroutine; every napi call goes through the
// thread-safe bridge, so this never races the JS thread) ---------------------

func (l *listenerAtom) msgHandler(name string) func(*CallbackEvent) {
	return func(ev *CallbackEvent) {
		l.routeMsg(name, ev.Args)
	}
}

func (l *listenerAtom) groupHandler() func(*CallbackEvent) {
	return func(ev *CallbackEvent) {
		// onGroupNotifiesUpdated(doubt, notifies): forward only the notifies
		// array (bridge.js pushNotifies → __bf_push('groupNotify', [list])).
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
		if err != nil {
			return
		}
		payload, err := json.Marshal([]json.RawMessage{raw})
		if err != nil {
			return
		}
		l.push("groupNotify", payload)
	}
}

func (l *listenerAtom) buddyHandler() func(*CallbackEvent) {
	return func(ev *CallbackEvent) {
		// onBuddyReqChange(req): bridge.js __bf_push('buddyReqChange', [req]).
		payload, err := l.serializeArgs(ev.Args)
		if err != nil {
			return
		}
		l.push("buddyReqChange", payload)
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
		return
	}
	l.push(name, payload)
}

// routeListUpdate replays history only when its tail carries a recall gray tip:
// scan the last listTailScan records for a revokeElement and forward that one
// record as onRecvMsg, otherwise drop the replay (bridge.js __bf_push).
func (l *listenerAtom) routeListUpdate(args []CallbackArg) {
	if len(args) == 0 {
		return
	}
	list, err := l.napi.argToValue(args[0])
	if err != nil {
		return
	}
	gv, err := l.ser.serValue(list, 0, map[uintptr]bool{})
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
// bridge.js notifyList() tried when the value is a wrapped object.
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
// bridge.js pushLine produced (ser(args)).
func (l *listenerAtom) serializeArgs(args []CallbackArg) (json.RawMessage, error) {
	out := make([]any, 0, len(args))
	for _, a := range args {
		v, err := l.napi.argToValue(a)
		if err != nil {
			return nil, err
		}
		gv, err := l.ser.serValue(v, 0, map[uintptr]bool{})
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
	raw, err := buildEventFrame(name, payload)
	if err != nil {
		return
	}
	select {
	case l.events <- raw:
	default:
	}
}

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
