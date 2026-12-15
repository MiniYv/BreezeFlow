package main

// atoms_av.go — the voice/AV-call atom family, migrated to goq.
//
// The AVSDK service (sess.getAVSDKService) is the one napi-reachable half of
// goq's AV support: the call atoms drive it through setActionFromAVSDK +
// startGroupVideoCmdRequestFromAVSDK exactly like the JS did. The AV-window
// atoms (bfAvCallState/Start/Hangup) and bfCallEvidence's window enumeration
// reach Electron (BrowserWindow/ipcMain/app) through the hook's injected __bf_rq
// require, the same route qzoneCookies and loginService use.

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

// AVSDK action ids transcribed from goq's command table (start/quit/close).
const (
	bfActionStart = 4
	bfActionQuit  = 8
	bfActionClose = 10
)

// avCallRec is one in-flight call record (goq globalThis.__bf_calls value).
type avCallRec struct {
	CallID   string `json:"call_id"`
	UserID   int64  `json:"user_id"`
	UID      string `json:"uid"`
	State    string `json:"state"`
	Verified bool   `json:"verified"`
	RawCode  int    `json:"raw_code"`
	Message  string `json:"message"`
	Native   any    `json:"native"`
}

// avLast mirrors globalThis.__bf_avsdkLast: the last AVSDK listener callback.
type avLast struct {
	Name string `json:"name"`
	T    int64  `json:"t"`
	Argc int    `json:"argc"`
}

// avsdkListenerNames are the 22 AVSDK callbacks goq registered.
var avsdkListenerNames = []string{
	"onActionToAVSDK", "OnInviteActionToAVSDK", "OnGroupVideoActionToAVSDK",
	"onPushInviteMemberEvent", "onPushInvitedToSpeak", "onPushAVRoomOptChange",
	"OnModifyInviteStatus", "onPushAudioChannelUserEnter", "onPushAudioChannelUserExit",
	"onPushAudioChannelUserPlatSwitch", "onPushAVChannelAppMsg", "OnPushAVChannelConfigUpdate",
	"onPushAVChannelPlayListChange", "OnPushAVHeartbeatRsp", "onPushAVUserStateChange",
	"onPushKickOutAudioChannel", "OnPushLeaveChannel", "onUserAVStateResetNotifyForAll",
	"onUserLeaveListNotifyForAll", "onGroupVideoInviteMemberUpdate",
	"OnGroupVideoServerPushToAVSDK", "enterRoomReply",
}

// avAtom holds the deps the AV atoms share plus the cross-call state goq
// kept on globalThis (__bf_calls, __bf_avsdkEvents, __bf_avsdkLast, the
// listener). Field ownership: calls map and listener* are touched only by the
// serve goroutine; avsdkEvents/avsdkLast and a call record's state fields are
// also written by the callback goroutines, so those are guarded by mu.
type avAtom struct {
	napi *Engine
	ser  *msgAtom // goToJS / jsStringify / hasMethod (goq helpers)

	mu          sync.Mutex
	calls       map[string]*avCallRec
	listener    NapiValue // pinned JS listener object for removeKernelAVSDKListener
	listenerOK  bool
	listenerIDs []uint32 // reserved callback ids, reused across re-register
	avsdkEvents int64
	avsdkLast   *avLast
	noopReply   NapiValue // pinned no-op fn for the synthetic ipc event.reply

	// mcache / fillInFlight serve slow AV setup (listener registration, call
	// dispatch) through the cache+background-fill pattern.
	mcache       sync.Map
	fillInFlight sync.Map
}

// registerAv wires the AV family into the action table. boot.go calls it once;
// the summary wiring keeps this file free of boot.go edits.
func registerAv(actions map[string]Action, eng *Engine, ctx *BootCtx) {
	a := &avAtom{napi: eng, ser: &msgAtom{napi: eng}}
	actions["bfAvCallState"] = a.bfAvCallState
	actions["bfAvCallStart"] = a.bfAvCallStart
	actions["bfAvCallHangup"] = a.bfAvCallHangup
	actions["avsdkListen"] = a.avsdkListen
	actions["avsdkUnlisten"] = a.avsdkUnlisten
	actions["bfCallStart"] = a.bfCallStart
	actions["bfCallHangup"] = a.bfCallHangup
	actions["bfCallEvidence"] = a.bfCallEvidence
	actions["bfCallState"] = a.bfCallState
}

// --- service objects --------------------------------------------------------

func (a *avAtom) sess() (NapiValue, error) {
	return a.napi.LiveSession()
}

// avsdkService looks the AVSDK service up on every call, like goq did,
// because QQ rebuilds it on relogin and a cached object answers on a dead session.
func (a *avAtom) avsdkService() (NapiValue, error) {
	s, err := a.sess()
	if err != nil {
		return 0, fmt.Errorf("session not ready")
	}
	if a.ser.hasMethod(s, "getAVSDKService") != nil {
		return 0, fmt.Errorf("getAVSDKService missing")
	}
	svc, err := a.napi.CallMethod(s, "getAVSDKService")
	if err != nil || svc == 0 {
		return 0, fmt.Errorf("AVSDK service not ready")
	}
	switch a.ser.jsTag(svc) {
	case "[object Null]", "[object Undefined]":
		release(svc)
		return 0, fmt.Errorf("AVSDK service not ready")
	}
	return svc, nil
}

func (a *avAtom) hub() *callbackHub {
	br := currentBridge()
	if br == nil {
		return nil
	}
	return br.hub
}

func (a *avAtom) selfUidGlobal() string {
	g, err := a.napi.GetGlobal()
	if err != nil {
		return ""
	}
	defer release(g)
	v, err := a.napi.GetNamedProperty(g, "__bf_selfUid")
	if err != nil {
		return ""
	}
	defer release(v)
	s, _ := a.napi.ReadString(v)
	return s
}

// --- value helpers ----------------------------------------------------------

// strOf reproduces String(x): a string passes through, a number renders as its
// decimal form, everything unreadable answers "" (goq's "undefined").
func (a *avAtom) strOf(v NapiValue) string {
	if v == 0 {
		return ""
	}
	if s, err := a.napi.ReadString(v); err == nil {
		return s
	}
	if n, err := a.napi.ReadInt32(v); err == nil {
		return strconv.Itoa(int(n))
	}
	return ""
}

func (a *avAtom) readStrField(obj NapiValue, name string) string {
	if obj == 0 {
		return ""
	}
	pv, err := a.napi.GetNamedProperty(obj, name)
	if err != nil {
		return ""
	}
	defer release(pv)
	if s, err := a.napi.ReadString(pv); err == nil {
		return s
	}
	if n, err := a.napi.ReadInt32(pv); err == nil {
		return strconv.Itoa(int(n))
	}
	return ""
}

// bufferFromString builds Buffer.from(s, 'utf8'), the payload the AVSDK methods
// expect (goq bfCallBuf's B.from(JSON.stringify(obj), 'utf8')).
func (a *avAtom) bufferFromString(s string) (NapiValue, error) {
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
	sv, err := a.napi.String(s)
	if err != nil {
		return 0, err
	}
	defer release(sv)
	enc, err := a.napi.String("utf8")
	if err != nil {
		return 0, err
	}
	defer release(enc)
	return a.napi.CallMethod(bufCtor, "from", sv, enc)
}

// --- call store + view ------------------------------------------------------

func (a *avAtom) putCall(id string, rec *avCallRec) {
	a.mu.Lock()
	if a.calls == nil {
		a.calls = map[string]*avCallRec{}
	}
	a.calls[id] = rec
	a.mu.Unlock()
}

func (a *avAtom) getCall(id string) *avCallRec {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.calls[id]
}

// callView maps a record to the JSON goq bfCallView produced. The record's
// state fields are shared with the async reply goroutine, so they are snapshotted
// under mu.
func (a *avAtom) callView(rec *avCallRec) map[string]any {
	if rec == nil {
		return map[string]any{"found": false}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	native := rec.Native
	if native == nil {
		native = map[string]any{}
	}
	return map[string]any{
		"found":     true,
		"call_id":   rec.CallID,
		"user_id":   rec.UserID,
		"uid":       rec.UID,
		"direction": "outgoing",
		"state":     rec.State,
		"verified":  rec.Verified,
		"raw_code":  rec.RawCode,
		"message":   truncateRunes(rec.Message, 400),
		"native":    native,
	}
}

// --- AVSDK native command channel -------------------------------------------

// callSend runs both native entry points and remembers what each said, exactly
// like goq bfCallSend. It returns an error only when the AVSDK service or
// the payload buffer cannot be built; the per-method failures are captured as
// "missing"/"err:..." strings in rec.native like the JS did.
func (a *avAtom) callSend(rec *avCallRec, actionID int, payload any, cmdType int) error {
	svc, err := a.avsdkService()
	if err != nil {
		return err
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	buf, err := a.bufferFromString(string(raw))
	if err != nil {
		return err
	}
	out := map[string]any{"action": nil, "cmd": nil}

	if a.ser.hasMethod(svc, "setActionFromAVSDK") == nil {
		act, err := a.napi.Int32(int32(actionID))
		if err != nil {
			out["action"] = "err:" + truncateRunes(err.Error(), 160)
		} else if r, cerr := a.napi.CallMethod(svc, "setActionFromAVSDK", act, buf); cerr == nil {
			out["action"] = a.strOf(r)
		} else {
			out["action"] = "err:" + truncateRunes(cerr.Error(), 160)
		}
	} else {
		out["action"] = "missing"
	}

	if a.ser.hasMethod(svc, "startGroupVideoCmdRequestFromAVSDK") == nil {
		if r, cerr := a.callCmdRequest(svc, rec, cmdType, buf); cerr == nil {
			out["cmd"] = a.strOf(r)
		} else {
			out["cmd"] = "err:" + truncateRunes(cerr.Error(), 160)
		}
	} else {
		out["cmd"] = "missing"
	}

	a.mu.Lock()
	rec.Native = out
	a.mu.Unlock()
	return nil
}

// callCmdRequest wires the {cmd_type, pb_buf} request and its reply callback. The
// reply arrives asynchronously through the callback channel, so it is handled on
// its own goroutine (goq's closure did the same via __bf_push).
func (a *avAtom) callCmdRequest(svc NapiValue, rec *avCallRec, cmdType int, buf NapiValue) (NapiValue, error) {
	argObj, err := a.napi.Object()
	if err != nil {
		return 0, err
	}
	ct, err := a.napi.Int32(int32(cmdType))
	if err != nil {
		return 0, err
	}
	if err := a.napi.SetNamedProperty(argObj, "cmd_type", ct); err != nil {
		return 0, err
	}
	if err := a.napi.SetNamedProperty(argObj, "pb_buf", buf); err != nil {
		return 0, err
	}
	hub := a.hub()
	if hub == nil {
		return 0, ErrNoBridge
	}
	id, ch := hub.register()
	cb, err := a.napi.CreateFunction("avCallRsp", int32(id))
	if err != nil {
		hub.unregister(id)
		return 0, err
	}
	r, err := a.napi.CallMethod(svc, "startGroupVideoCmdRequestFromAVSDK", argObj, cb)
	if err != nil {
		hub.unregister(id)
		return 0, err
	}
	go a.applyCallRsp(hub, id, ch, rec)
	return r, nil
}

// applyCallRsp applies the async command reply to the record, mirroring the JS
// callback closure (raw_code, message, state=failed). The avsdk:callRsp event the
// closure also pushed is skipped because no outbound event channel is wired into
// the atom family yet.
func (a *avAtom) applyCallRsp(hub *callbackHub, id uint32, ch chan *CallbackEvent, rec *avCallRec) {
	defer hub.unregister(id)
	select {
	case ev := <-ch:
		code := 0
		msg := ""
		if len(ev.Args) > 0 {
			code = avArgInt(ev.Args[0])
		}
		if len(ev.Args) > 1 {
			msg = avArgStr(ev.Args[1])
		}
		a.mu.Lock()
		rec.RawCode = code
		rec.Message = truncateRunes(msg, 300)
		rec.State = "failed"
		a.mu.Unlock()
	case <-time.After(30 * time.Second):
		// No native reply; keep the record in its requested state.
	}
}

// --- uid lookups (goq's buddy/profile best-effort reads) --------------

func (a *avAtom) lookupBuddyUid(uin int64) (string, string) {
	s, err := a.sess()
	if err != nil {
		return "", "session not ready"
	}
	if a.ser.hasMethod(s, "getBuddyService") != nil {
		return "", "getBuddyService missing"
	}
	bud, err := a.napi.CallMethod(s, "getBuddyService")
	if err != nil || bud == 0 {
		return "", "getBuddyService failed"
	}
	if a.ser.hasMethod(bud, "getBuddy") != nil {
		return "", "getBuddy missing"
	}
	uinV, err := a.napi.String(strconv.FormatInt(uin, 10))
	if err != nil {
		return "", err.Error()
	}
	b, err := a.napi.CallMethod(bud, "getBuddy", uinV)
	if err != nil {
		return "", err.Error()
	}
	return a.readStrField(b, "uid"), ""
}

func (a *avAtom) lookupProfileUid(uin int64) (string, []any) {
	s, err := a.sess()
	if err != nil {
		return "", []any{"uid lookup: session not ready"}
	}
	if a.ser.hasMethod(s, "getProfileService") != nil {
		return "", []any{"uid lookup: getProfileService missing"}
	}
	ps, err := a.napi.CallMethod(s, "getProfileService")
	if err != nil || ps == 0 {
		return "", []any{"uid lookup: getProfileService failed"}
	}
	uinV, err := a.napi.Int32(int32(uin))
	if err != nil {
		return "", []any{"uid lookup: " + truncateRunes(err.Error(), 140)}
	}
	if a.ser.hasMethod(ps, "getUserDetailInfoByUin") == nil {
		det, err := a.napi.CallMethod(ps, "getUserDetailInfoByUin", uinV)
		if err == nil {
			defer release(det)
			info := det
			if sub, serr := a.napi.GetNamedProperty(det, "info"); serr == nil {
				info = sub
				defer release(sub)
			}
			if uid := a.readStrField(info, "uid"); uid != "" {
				return uid, nil
			}
		}
	}
	if a.ser.hasMethod(ps, "getUserSimpleInfo") == nil {
		simp, err := a.napi.CallMethod(ps, "getUserSimpleInfo", uinV)
		if err == nil {
			defer release(simp)
			sinfo := simp
			if sub, serr := a.napi.GetNamedProperty(simp, "info"); serr == nil {
				sinfo = sub
				defer release(sub)
			}
			if uid := a.readStrField(sinfo, "uid"); uid != "" {
				return uid, nil
			}
		}
	}
	return "", nil
}

// --- AVSDK listener ---------------------------------------------------------

// avsdkHandler builds one persistent AVSDK callback handler. goq's closure
// counted the event and recorded the last name/timestamp/argc, then pushed
// 'avsdk:'+name; goq keeps the counters (what bfCallEvidence reports) and skips
// the push because no outbound event channel is wired yet.
func (a *avAtom) avsdkHandler(nm string) func(*CallbackEvent) {
	return func(ev *CallbackEvent) {
		a.mu.Lock()
		a.avsdkEvents++
		a.avsdkLast = &avLast{Name: nm, T: time.Now().UnixMilli(), Argc: len(ev.Args)}
		a.mu.Unlock()
	}
}

// avsdkListen registers the 22 AVSDK event callbacks on the kernel listener,
// mirroring goq's avsdkListen: one native callback per name, all bound to
// persistent handlers reserved once and reused across re-registration.
func (a *avAtom) avsdkListen(params json.RawMessage) (any, error) {
	const key = "avsdkListen"
	if v := asyncCache(&a.mcache, &a.fillInFlight, key, func() any { return a.avsdkListenSync() }); v != nil {
		return v, nil
	}
	return map[string]any{"addRet": "", "registered": 0, "pending": true}, nil
}

func (a *avAtom) avsdkListenSync() any {
	svc, err := a.avsdkService()
	if err != nil {
		return nil
	}
	if a.ser.hasMethod(svc, "addKernelAVSDKListener") != nil {
		return nil
	}
	hub := a.hub()
	if hub == nil {
		return nil
	}
	if len(a.listenerIDs) != len(avsdkListenerNames) {
		ids := make([]uint32, len(avsdkListenerNames))
		for i, nm := range avsdkListenerNames {
			ids[i] = hub.registerHandler(a.avsdkHandler(nm))
		}
		a.listenerIDs = ids
	}
	listener, err := a.napi.Object()
	if err != nil {
		return nil
	}
	for i, nm := range avsdkListenerNames {
		// Anonymous fn name like goq's L[nm] = function() {}; a non-empty
		// utf8name can make addKernelAVSDKListener reject the object (status 1).
		cb, err := a.napi.CreateFunction("", int32(a.listenerIDs[i]))
		if err != nil {
			return nil
		}
		if err := a.napi.SetNamedProperty(listener, nm, cb); err != nil {
			release(cb)
			return nil
		}
		release(cb)
	}
	r, err := a.napi.CallMethod(svc, "addKernelAVSDKListener", listener)
	if err != nil {
		return nil
	}
	addRet := a.strOf(r)
	release(r)
	a.listener = listener
	a.listenerOK = true
	return map[string]any{"addRet": addRet, "registered": len(avsdkListenerNames)}
}

// avsdkUnlisten removes the AVSDK listener object registered by avsdkListen.
func (a *avAtom) avsdkUnlisten(params json.RawMessage) (any, error) {
	svc, err := a.avsdkService()
	if err != nil {
		return nil, err
	}
	if !a.listenerOK || a.listener == 0 || a.ser.hasMethod(svc, "removeKernelAVSDKListener") != nil {
		return map[string]any{"removed": false}, nil
	}
	r, err := a.napi.CallMethod(svc, "removeKernelAVSDKListener", a.listener)
	if err != nil {
		return map[string]any{"removed": false}, nil
	}
	a.listener = 0
	a.listenerOK = false
	return map[string]any{"removed": true, "ret": a.strOf(r)}, nil
}

// --- call atoms -------------------------------------------------------------

// tryTrpc delegates to globalThis.__bfCallTrpc.<method>(p) when the flag is
// installed, mirroring goq's feature-flag branch. It reports handled=false
// when the flag is absent or the delegation fails so the caller falls through to
// the native AVSDK path.
func (a *avAtom) tryTrpc(method string, p map[string]any) (bool, any) {
	g, err := a.napi.GetGlobal()
	if err != nil {
		return false, nil
	}
	trpc, err := a.napi.GetNamedProperty(g, "__bfCallTrpc")
	if err != nil {
		return false, nil
	}
	defer release(trpc)
	if a.ser.hasMethod(trpc, method) != nil {
		return false, nil
	}
	pv, err := a.ser.goToJS(p)
	if err != nil {
		return false, nil
	}
	defer release(pv)
	r, err := a.napi.CallMethod(trpc, method, pv)
	if err != nil {
		return false, nil
	}
	defer release(r)
	raw, err := a.ser.jsStringify(r)
	if err != nil || raw == "" || raw == "undefined" {
		return true, nil
	}
	return true, json.RawMessage(raw)
}

// bfCallStart invites one private friend to a voice call through the native
// AVSDK command channel (setActionFromAVSDK).
func (a *avAtom) bfCallStart(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	p := argMap(args, 0)
	if p == nil {
		p = map[string]any{}
	}
	if ok, res := a.tryTrpc("start", p); ok {
		return res, nil
	}
	uin := int64(argUintField(p, "user_id"))
	callID := strings.TrimSpace(argStringField(p, "call_id"))
	if callID == "" {
		callID = fmt.Sprintf("bf-%d-%d", uin, time.Now().UnixMilli())
	}
	rec := &avCallRec{
		CallID: callID,
		UserID: uin,
		UID:    strings.TrimSpace(argStringField(p, "uid")),
		State:  "calling",
	}
	a.putCall(callID, rec)
	if rec.UID == "" {
		if uid, msg := a.lookupBuddyUid(uin); uid != "" {
			a.mu.Lock()
			rec.UID = uid
			a.mu.Unlock()
		} else if msg != "" {
			a.mu.Lock()
			rec.Message = "uid lookup: " + truncateRunes(msg, 140)
			a.mu.Unlock()
		}
	}
	payload := map[string]any{
		"scene": 1, "relation_id": strconv.FormatInt(uin, 10), "peer_uid": rec.UID,
		"business_type": 1, "invite_count": 1, "invite_uids": []any{strconv.FormatInt(uin, 10)},
		"self_uid": a.selfUidGlobal(), "audio_scene": 0, "use_ntrtc_dsp": 0,
		"ntrtc_ai_denoise_update_model": 0, "invite_reason": 0, "invite_original": 0,
		"sub_business_type": 0,
		"c2c_params": map[string]any{
			"chat_type": 1, "temp_id": 0, "temp_uin": 0, "sign": "", "sign_length": 0,
			"interesting_chat_buf": "", "interesting_chat_buf_len": 0,
			"bind_id": "", "bind_type": 0, "dc_report_buf": "", "dc_report_buf_len": 0,
			"sub_service_type": 0, "session_id": "", "open_id": "", "open_key": "",
		},
	}
	if err := a.callSend(rec, bfActionStart, payload, bfActionStart); err != nil {
		a.mu.Lock()
		rec.State = "failed"
		rec.RawCode = -1
		rec.Message = truncateRunes(err.Error(), 300)
		a.mu.Unlock()
	} else {
		a.mu.Lock()
		rec.State = "requested"
		rec.Verified = false
		action, cmd := "", ""
		if m, ok := rec.Native.(map[string]any); ok {
			action, _ = m["action"].(string)
			cmd, _ = m["cmd"].(string)
		}
		rec.Message = fmt.Sprintf("native action=%s cmd=%s; unverified", action, cmd)
		a.mu.Unlock()
	}
	return a.callView(rec), nil
}

// bfCallHangup ends a call through the native AVSDK quit/close commands.
func (a *avAtom) bfCallHangup(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	p := argMap(args, 0)
	if p == nil {
		p = map[string]any{}
	}
	if ok, res := a.tryTrpc("hangup", p); ok {
		return res, nil
	}
	callID := strings.TrimSpace(argStringField(p, "call_id"))
	rec := a.getCall(callID)
	if rec == nil {
		return map[string]any{"found": false, "call_id": callID}, nil
	}
	a.mu.Lock()
	terminal := rec.State == "hangup" || rec.State == "ended" || rec.State == "failed"
	userID := rec.UserID
	uid := rec.UID
	a.mu.Unlock()
	if terminal {
		return a.callView(rec), nil
	}
	payload := map[string]any{
		"scene": 1, "scene_id": 0,
		"relation_id": strconv.FormatInt(userID, 10),
		"peer_uid":    uid, "reason": 0,
	}
	if err := a.callSend(rec, bfActionQuit, payload, bfActionQuit); err != nil {
		a.mu.Lock()
		rec.Message = truncateRunes(err.Error(), 300)
		a.mu.Unlock()
	} else if err := a.callSend(rec, bfActionClose, payload, bfActionClose); err != nil {
		a.mu.Lock()
		rec.Message = truncateRunes(err.Error(), 300)
		a.mu.Unlock()
	} else {
		a.mu.Lock()
		rec.State = "hangup"
		rec.Verified = false
		action, cmd := "", ""
		if m, ok := rec.Native.(map[string]any); ok {
			action, _ = m["action"].(string)
			cmd, _ = m["cmd"].(string)
		}
		rec.Message = fmt.Sprintf("native action=%s cmd=%s; unverified", action, cmd)
		a.mu.Unlock()
	}
	return a.callView(rec), nil
}

// bfCallState reports one call record by id.
func (a *avAtom) bfCallState(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	p := argMap(args, 0)
	if p == nil {
		p = map[string]any{}
	}
	return a.callView(a.getCall(strings.TrimSpace(argStringField(p, "call_id")))), nil
}

// --- evidence + AV-window atoms ---------------------------------------------
//
// These four atoms reach Electron (BrowserWindow / ipcMain / app) through the
// hook's injected __bf_rq require, the same route qzoneCookies and loginService
// use. goq did the same via __rq('electron'); there is no napi primitive
// for require, array iteration, or executeJavaScript, so each is spelled out
// below with the primitives the engine does expose (GetNamedProperty /
// CallFunction / index-keyed array reads / AwaitPromise).

// requireModule resolves a node/electron module in the main process. goq's
// __bf_rq require bridge is only injected by the n_js script runner, which this
// napi-bridge build never drives, so a fresh realm has no __bf_rq; the
// process.mainModule.require route is what actually resolves electron here.
func (a *avAtom) requireModule(name string) (NapiValue, error) {
	g, err := a.napi.GetGlobal()
	if err != nil {
		return 0, err
	}
	defer release(g)
	// Prefer the injected bridge when it really is a function; otherwise the
	// bare CallFunction below would answer napi_call_function status 1.
	if rq, rerr := a.napi.GetNamedProperty(g, "__bf_rq"); rerr == nil {
		if a.ser.isFunction(rq) {
			defer release(rq)
			if mod, merr := a.napi.String(name); merr == nil {
				defer release(mod)
				if v, cerr := a.napi.CallFunction(g, rq, []NapiValue{mod}); cerr == nil && v != 0 {
					return v, nil
				}
			}
		} else {
			release(rq)
		}
	}
	proc, err := a.napi.GetNamedProperty(g, "process")
	if err != nil {
		return 0, fmt.Errorf("require %s: process missing", name)
	}
	defer release(proc)
	mm, err := a.napi.GetNamedProperty(proc, "mainModule")
	if err != nil {
		return 0, fmt.Errorf("require %s: process.mainModule missing", name)
	}
	defer release(mm)
	req, err := a.napi.GetNamedProperty(mm, "require")
	if err != nil {
		return 0, fmt.Errorf("require %s: mainModule.require missing", name)
	}
	defer release(req)
	if !a.ser.isFunction(req) {
		return 0, fmt.Errorf("require %s: mainModule.require not callable", name)
	}
	mod, err := a.napi.String(name)
	if err != nil {
		return 0, err
	}
	defer release(mod)
	return a.napi.CallFunction(mm, req, []NapiValue{mod})
}

// electron requires the Electron module.
func (a *avAtom) electron() (NapiValue, error) {
	return a.requireModule("electron")
}

// arrayElems iterates a JS array by reading length then each index as a named
// property (there is no napi_get_element in the VTable).
func (a *avAtom) arrayElems(arr NapiValue) ([]NapiValue, error) {
	if arr == 0 {
		return nil, nil
	}
	lv, err := a.napi.GetNamedProperty(arr, "length")
	if err != nil {
		return nil, err
	}
	n, err := a.napi.ReadInt32(lv)
	release(lv)
	if err != nil {
		return nil, err
	}
	out := make([]NapiValue, 0, n)
	for i := int32(0); i < n; i++ {
		el, err := a.napi.GetNamedProperty(arr, strconv.Itoa(int(i)))
		if err != nil {
			continue
		}
		out = append(out, el)
	}
	return out, nil
}

// browserWindows runs BrowserWindow.getAllWindows() and returns the elements.
func (a *avAtom) browserWindows() ([]NapiValue, error) {
	E, err := a.electron()
	if err != nil {
		return nil, err
	}
	bw, err := a.napi.GetNamedProperty(E, "BrowserWindow")
	if err != nil {
		return nil, err
	}
	defer release(bw)
	if a.ser.hasMethod(bw, "getAllWindows") != nil {
		return nil, fmt.Errorf("BrowserWindow.getAllWindows missing")
	}
	arr, err := a.napi.CallMethod(bw, "getAllWindows")
	if err != nil {
		return nil, err
	}
	defer release(arr)
	return a.arrayElems(arr)
}

// windowWebContents reads win.webContents.
func (a *avAtom) windowWebContents(w NapiValue) NapiValue {
	wc, err := a.napi.GetNamedProperty(w, "webContents")
	if err != nil {
		return 0
	}
	return wc
}

// wcID reads wc.id.
func (a *avAtom) wcID(wc NapiValue) int64 {
	v, err := a.napi.GetNamedProperty(wc, "id")
	if err != nil {
		return 0
	}
	defer release(v)
	n, err := a.napi.ReadInt32(v)
	if err != nil {
		return 0
	}
	return int64(n)
}

// windowURL reads w.webContents.getURL().
func (a *avAtom) windowURL(w NapiValue) string {
	wc := a.windowWebContents(w)
	if wc == 0 || a.ser.hasMethod(wc, "getURL") != nil {
		return ""
	}
	defer release(wc)
	u, err := a.napi.CallMethod(wc, "getURL")
	if err != nil {
		return ""
	}
	defer release(u)
	return a.strOf(u)
}

// windowVisible reads !!w.isVisible().
func (a *avAtom) windowVisible(w NapiValue) bool {
	if a.ser.hasMethod(w, "isVisible") != nil {
		return false
	}
	v, err := a.napi.CallMethod(w, "isVisible")
	if err != nil {
		return false
	}
	defer release(v)
	n, err := a.napi.ReadInt32(v)
	return err == nil && n != 0
}

// windowID reads w.id.
func (a *avAtom) windowID(w NapiValue) int64 {
	v, err := a.napi.GetNamedProperty(w, "id")
	if err != nil {
		return 0
	}
	defer release(v)
	n, err := a.napi.ReadInt32(v)
	if err != nil {
		return 0
	}
	return int64(n)
}

// windowWCID reads w.webContents.id.
func (a *avAtom) windowWCID(w NapiValue) int64 {
	return a.wcID(a.windowWebContents(w))
}

// avWins mirrors goq bfAvWins: windows whose URL contains "#/av".
func (a *avAtom) avWins() ([]NapiValue, error) {
	wins, err := a.browserWindows()
	if err != nil {
		return nil, err
	}
	var out []NapiValue
	for _, w := range wins {
		if strings.Contains(a.windowURL(w), "#/av") {
			out = append(out, w)
		}
	}
	return out, nil
}

// avWinAny mirrors bfAvWinAny: the last matching AV window, else nil.
func (a *avAtom) avWinAny() (NapiValue, error) {
	all, err := a.avWins()
	if err != nil {
		return 0, err
	}
	if len(all) == 0 {
		return 0, nil
	}
	return all[len(all)-1], nil
}

// avChatWin mirrors bfAvChatWin: the main message window, else the chat window.
func (a *avAtom) avChatWin() (NapiValue, error) {
	wins, err := a.browserWindows()
	if err != nil {
		return 0, err
	}
	var fallback NapiValue
	for _, w := range wins {
		url := a.windowURL(w)
		if strings.Contains(url, "#/main/message") {
			return w, nil
		}
		if fallback == 0 && strings.Contains(url, "#/chat") {
			fallback = w
		}
	}
	return fallback, nil
}

// selfUid / selfUin / selfName read authData then the __bf_selfUid/Uin globals,
// like goq's auth.uid || globalThis.__bf_selfUid fallback chain.
func (a *avAtom) selfUid() string {
	g, err := a.napi.GetGlobal()
	if err != nil {
		return ""
	}
	defer release(g)
	if auth, err := a.napi.GetNamedProperty(g, "authData"); err == nil && auth != 0 {
		defer release(auth)
		if s := a.readStrField(auth, "uid"); s != "" {
			return s
		}
	}
	if v, err := a.napi.GetNamedProperty(g, "__bf_selfUid"); err == nil {
		defer release(v)
		return a.strOf(v)
	}
	return ""
}

func (a *avAtom) selfUin() string {
	g, err := a.napi.GetGlobal()
	if err != nil {
		return ""
	}
	defer release(g)
	if auth, err := a.napi.GetNamedProperty(g, "authData"); err == nil && auth != 0 {
		defer release(auth)
		if s := a.readStrField(auth, "uin"); s != "" {
			return s
		}
	}
	if v, err := a.napi.GetNamedProperty(g, "__bf_selfUin"); err == nil {
		defer release(v)
		return a.strOf(v)
	}
	return ""
}

func (a *avAtom) selfName() string {
	g, err := a.napi.GetGlobal()
	if err != nil {
		return ""
	}
	defer release(g)
	if auth, err := a.napi.GetNamedProperty(g, "authData"); err == nil && auth != 0 {
		defer release(auth)
		if s := a.readStrField(auth, "nickName"); s != "" {
			return s
		}
	}
	return "我"
}

// avDispatchResult is goq bfAvDispatch's out shape (channel/listeners/called/errs).
type avDispatchResult struct {
	Channel   string
	Listeners int
	Called    int
	Errs      []any
}

// replyFunc lazily builds the pinned no-op function goq used as
// event.reply inside the synthetic ipc event; one per process, not per call.
func (a *avAtom) replyFunc() (NapiValue, error) {
	if a.noopReply != 0 {
		return a.noopReply, nil
	}
	if hub := a.hub(); hub != nil {
		id := hub.registerHandler(func(*CallbackEvent) {})
		fn, err := a.napi.CreateFunction("goq_av_reply", int32(id))
		if err == nil {
			a.noopReply = fn
		}
		return fn, err
	}
	return a.napi.Undefined()
}

// buildIpcEvent reproduces the synthetic ipcMain event goq handed to the
// RM_IPCFROM_RENDERER handler: sender/senderFrame/processId + a no-op reply.
func (a *avAtom) buildIpcEvent(wc NapiValue) (NapiValue, error) {
	ev, err := a.napi.Object()
	if err != nil {
		return 0, err
	}
	if err := a.napi.SetNamedProperty(ev, "sender", wc); err != nil {
		return 0, err
	}
	if mf, err := a.napi.GetNamedProperty(wc, "mainFrame"); err == nil {
		_ = a.napi.SetNamedProperty(ev, "senderFrame", mf)
	}
	if z, err := a.napi.Int32(0); err == nil {
		_ = a.napi.SetNamedProperty(ev, "frameId", z)
	}
	if a.ser.hasMethod(wc, "getOSProcessId") == nil {
		if pidv, err := a.napi.CallMethod(wc, "getOSProcessId"); err == nil {
			_ = a.napi.SetNamedProperty(ev, "processId", pidv)
		}
	}
	if reply, err := a.replyFunc(); err == nil {
		_ = a.napi.SetNamedProperty(ev, "reply", reply)
	}
	if u, err := a.napi.Undefined(); err == nil {
		_ = a.napi.SetNamedProperty(ev, "returnValue", u)
	}
	if ports, err := a.napi.Array(0); err == nil {
		_ = a.napi.SetNamedProperty(ev, "ports", ports)
	}
	return ev, nil
}

// buildIpcMeta reproduces goq's synthetic ipc meta:
// {type:'request', callbackId:'bf'+now, eventName, peerId:wc.id}.
func (a *avAtom) buildIpcMeta(wcid int64, eventName string) (NapiValue, error) {
	meta, err := a.napi.Object()
	if err != nil {
		return 0, err
	}
	set := func(k string, v any) error {
		jv, jerr := a.ser.goToJS(v)
		if jerr != nil {
			return jerr
		}
		defer release(jv)
		return a.napi.SetNamedProperty(meta, k, jv)
	}
	if err := set("type", "request"); err != nil {
		return 0, err
	}
	if err := set("callbackId", fmt.Sprintf("bf%d", time.Now().UnixMilli())); err != nil {
		return 0, err
	}
	if err := set("eventName", eventName); err != nil {
		return 0, err
	}
	if err := set("peerId", wcid); err != nil {
		return 0, err
	}
	return meta, nil
}

// avDispatch reproduces goq bfAvDispatch: find the ipcMain listener on
// channel RM_IPCFROM_RENDERER+wc.id and call it with the synthetic event/meta/body.
func (a *avAtom) avDispatch(win NapiValue, eventName string, body map[string]any) avDispatchResult {
	out := avDispatchResult{}
	fail := func(step string, err error) {
		diagLog(fmt.Sprintf("avDispatch %s err=%v", step, err))
		out.Errs = append(out.Errs, truncateRunes(err.Error(), 160))
	}
	if win == 0 {
		diagLog("avDispatch no window")
		out.Errs = append(out.Errs, "no window")
		return out
	}
	wc := a.windowWebContents(win)
	if wc == 0 {
		diagLog("avDispatch windowWebContents=0")
		out.Errs = append(out.Errs, "no webContents")
		return out
	}
	wcid := a.wcID(wc)
	out.Channel = fmt.Sprintf("RM_IPCFROM_RENDERER%d", wcid)
	E, err := a.electron()
	if err != nil {
		fail("electron", err)
		return out
	}
	defer release(E)
	ipcMain, err := a.napi.GetNamedProperty(E, "ipcMain")
	if err != nil {
		fail("ipcMain", err)
		return out
	}
	defer release(ipcMain)
	events, err := a.napi.GetNamedProperty(ipcMain, "_events")
	if err != nil {
		fail("_events", err)
		return out
	}
	defer release(events)
	var entry []NapiValue
	if ev, err := a.napi.GetNamedProperty(events, out.Channel); err == nil && ev != 0 {
		defer release(ev)
		switch {
		case a.ser.isFunction(ev):
			entry = []NapiValue{ev}
		case a.ser.jsTag(ev) == "[object Array]":
			entry, _ = a.arrayElems(ev)
		}
	}
	diagLog(fmt.Sprintf("avDispatch channel=%s listeners=%d", out.Channel, len(entry)))
	out.Listeners = len(entry)
	evObj, err := a.buildIpcEvent(wc)
	if err != nil {
		fail("buildIpcEvent", err)
		return out
	}
	meta, err := a.buildIpcMeta(wcid, eventName)
	if err != nil {
		fail("buildIpcMeta", err)
		return out
	}
	bodyV, err := a.ser.goToJS(body)
	if err != nil {
		fail("goToJS", err)
		return out
	}
	undef, _ := a.napi.Undefined()
	for _, fn := range entry {
		if _, cerr := a.napi.CallFunction(undef, fn, []NapiValue{evObj, meta, bodyV}); cerr != nil {
			fail("CallFunction", cerr)
		} else {
			out.Called++
		}
	}
	return out
}

// appMetrics runs app.getAppMetrics() and returns the metric objects.
func (a *avAtom) appMetrics() ([]NapiValue, error) {
	E, err := a.electron()
	if err != nil {
		return nil, err
	}
	defer release(E)
	app, err := a.napi.GetNamedProperty(E, "app")
	if err != nil {
		return nil, err
	}
	defer release(app)
	if a.ser.hasMethod(app, "getAppMetrics") != nil {
		return nil, fmt.Errorf("getAppMetrics missing")
	}
	arr, err := a.napi.CallMethod(app, "getAppMetrics")
	if err != nil {
		return nil, err
	}
	defer release(arr)
	return a.arrayElems(arr)
}

// metricKind reads a metric's type (falling back to name), lowercased, matching
// goq's String(m.type || m.name || '').toLowerCase().
func (a *avAtom) metricKind(m NapiValue) string {
	s := a.readStrField(m, "type")
	if s == "" {
		s = a.readStrField(m, "name")
	}
	return strings.ToLower(s)
}

// avWindowText runs executeJavaScript on the AV window to scrape the visible
// body text. goq did this fire-and-forget and reported the previous call's
// value; goq awaits the promise so the current text lands on this call.
func (a *avAtom) avWindowText(win NapiValue) string {
	wc := a.windowWebContents(win)
	if wc == 0 || a.ser.hasMethod(wc, "executeJavaScript") != nil {
		return ""
	}
	code := `JSON.stringify({t:(document.body.innerText||'').replace(/\n+/g,' | ').slice(0,200)})`
	cv, err := a.napi.String(code)
	if err != nil {
		return ""
	}
	gesture, err := a.ser.jsBool(true)
	if err != nil {
		return ""
	}
	p, err := a.napi.CallMethod(wc, "executeJavaScript", cv, gesture)
	if err != nil {
		return ""
	}
	v, err := a.napi.AwaitPromise(p)
	if err != nil {
		release(p)
		return ""
	}
	defer release(v)
	return a.strOf(v)
}

// bfCallEvidence reports every locally observable sign a call is on the wire:
// the AV window list, a pepper/ppapi child process, and the AVSDK listener count.
func (a *avAtom) bfCallEvidence(params json.RawMessage) (any, error) {
	out := map[string]any{
		"windows":     []any{},
		"hasAvWindow": false,
		"pepper":      0,
		"avsdkEvents": int64(0),
		"checkDeps":   "",
		"errs":        []any{},
	}
	errs := []any{}
	windows := []any{}
	hasAv := false
	if wins, err := a.browserWindows(); err == nil {
		for i, w := range wins {
			if i >= 32 {
				break
			}
			url := a.windowURL(w)
			windows = append(windows, map[string]any{
				"id":      a.windowID(w),
				"url":     truncateRunes(url, 200),
				"visible": a.windowVisible(w),
			})
			if strings.Contains(url, "/av?") || strings.Contains(url, "/av#") ||
				strings.Contains(url, "/av/") || strings.Contains(url, "avWindow") ||
				strings.Contains(url, "#/av") {
				hasAv = true
			}
		}
	} else {
		errs = append(errs, "win:"+truncateRunes(err.Error(), 80))
	}
	pepper := 0
	if metrics, err := a.appMetrics(); err == nil {
		for _, m := range metrics {
			kind := a.metricKind(m)
			if strings.Contains(kind, "pepper") || strings.Contains(kind, "plugin") ||
				strings.Contains(kind, "ppapi") {
				pepper++
			}
		}
	} else {
		errs = append(errs, "metric:"+truncateRunes(err.Error(), 80))
	}
	out["windows"] = windows
	out["hasAvWindow"] = hasAv
	out["pepper"] = pepper
	a.mu.Lock()
	out["avsdkEvents"] = a.avsdkEvents
	a.mu.Unlock()
	if svc, err := a.avsdkService(); err == nil {
		if a.ser.hasMethod(svc, "checkDependencies") == nil {
			if r, cerr := a.napi.CallMethod(svc, "checkDependencies"); cerr == nil {
				out["checkDeps"] = a.strOf(r)
			} else {
				errs = append(errs, "dep:"+truncateRunes(cerr.Error(), 80))
			}
		}
	} else {
		errs = append(errs, "dep:"+truncateRunes(err.Error(), 80))
	}
	out["errs"] = errs
	return out, nil
}

// bfAvCallState reports whether QQ opened the AV call window: it enumerates all
// BrowserWindows for the count, picks the visible (else last) #/av window, and
// scrapes its visible body text via executeJavaScript.
func (a *avAtom) bfAvCallState(params json.RawMessage) (any, error) {
	out := map[string]any{
		"av_window": false, "active": false, "windows": 0, "id": int64(0), "wcid": int64(0),
		"url": "", "visible": false, "text": "",
		"errs": []any{},
	}
	errs := []any{}
	wins, err := a.browserWindows()
	if err != nil {
		errs = append(errs, truncateRunes(err.Error(), 160))
		out["errs"] = errs
		return out, nil
	}
	out["windows"] = len(wins)
	avs, err := a.avWins()
	if err != nil {
		errs = append(errs, truncateRunes(err.Error(), 160))
	}
	var av NapiValue
	for _, w := range avs {
		if a.windowVisible(w) {
			av = w
			break
		}
	}
	if av == 0 && len(avs) > 0 {
		av = avs[len(avs)-1]
	}
	if av == 0 {
		out["errs"] = errs
		return out, nil
	}
	out["av_window"] = true
	out["visible"] = a.windowVisible(av)
	out["active"] = out["visible"]
	out["id"] = a.windowID(av)
	out["wcid"] = a.windowWCID(av)
	out["url"] = truncateRunes(a.windowURL(av), 200)
	out["text"] = a.avWindowText(av)
	out["errs"] = errs
	return out, nil
}

// bfAvCallStart resolves the peer uid (the napi-reachable prefix goq did),
// records the call, then dispatches an AVApi/open command to the chat window's
// main process over ipcMain, returning the real dispatch result. The whole walk
// (uid lookup + window list + dispatch) is slow, so it runs in the background.
func (a *avAtom) bfAvCallStart(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	p := argMap(args, 0)
	if p == nil {
		p = map[string]any{}
	}
	callID := argStringField(p, "call_id")
	key := "avcall:" + callID
	if v := asyncCache(&a.mcache, &a.fillInFlight, key, func() any { return a.avCallStartSync(p, callID) }); v != nil {
		return v, nil
	}
	return map[string]any{"call_id": callID, "dispatched": false, "pending": true}, nil
}

func (a *avAtom) avCallStartSync(p map[string]any, callID string) any {
	uin := int64(argUintField(p, "user_id"))
	uid := strings.TrimSpace(argStringField(p, "uid"))
	media := argStringField(p, "media")
	if media == "" {
		media = "audio"
	}
	out := map[string]any{
		"call_id": callID, "dispatched": false, "errs": []any{}, "av_window": false,
	}
	errs := []any{}
	if uid == "" {
		var lookupErrs []any
		uid, lookupErrs = a.lookupProfileUid(uin)
		errs = append(errs, lookupErrs...)
	}
	if uid == "" {
		errs = append(errs, "peer uid unknown")
		out["errs"] = errs
		return out
	}
	me := map[string]any{
		"uid": a.selfUid(), "uin": a.selfUin(), "name": a.selfName(),
		"isSelf": true, "isInviter": true, "memberRole": 2,
	}
	peerName := argStringField(p, "peer_name")
	if peerName == "" {
		peerName = "好友"
	}
	peer := map[string]any{
		"uid": uid, "uin": strconv.FormatInt(uin, 10), "name": peerName,
		"memberRole": 2, "isQiDianUser": false, "chatType": 1,
	}
	typ := "audio"
	if media == "video" {
		typ = "video"
	}
	payload := map[string]any{
		"checkInCall": true,
		"userList":    []any{me, peer},
		"type":        typ,
		"callType":    "calling",
	}
	body := map[string]any{
		"cmdName": "open", "cmdType": "invoke", "payload": []any{payload},
	}
	rec := a.getCall(callID)
	if rec == nil {
		rec = &avCallRec{CallID: callID, UserID: uin, UID: uid, State: "dialing"}
		a.putCall(callID, rec)
	}
	chat, err := a.avChatWin()
	if err != nil {
		diagLog(fmt.Sprintf("avCallStartSync avChatWin err=%v", err))
		errs = append(errs, truncateRunes(err.Error(), 200))
		out["errs"] = errs
		return out
	}
	if chat == 0 {
		diagLog("avCallStartSync no chat window")
		errs = append(errs, "no chat window")
		out["errs"] = errs
		return out
	}
	d := a.avDispatch(chat, "AVApi", body)
	diagLog(fmt.Sprintf("avCallStartSync dispatch channel=%s listeners=%d called=%d errs=%d", d.Channel, d.Listeners, d.Called, len(d.Errs)))
	out["dispatched"] = d.Called > 0
	out["channel"] = d.Channel
	out["listeners"] = d.Listeners
	out["called"] = d.Called
	if len(d.Errs) > 0 {
		errs = append(errs, d.Errs...)
	}
	a.mu.Lock()
	if d.Called > 0 {
		rec.State = "requested"
		rec.Message = "AVApi/open handed to QQ main; waiting for AV window"
		rec.RawCode = 0
	} else {
		rec.State = "failed"
		rec.Message = "no AVApi listener on " + d.Channel
		rec.RawCode = -1
	}
	rec.Verified = false
	a.mu.Unlock()
	out["errs"] = errs
	return out
}

// bfAvCallHangup ends a call through its own AV window: it dispatches an
// AVApi/hide command to that window's main process over ipcMain, falling back to
// the "no window" branch when none is open.
func (a *avAtom) bfAvCallHangup(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	p := argMap(args, 0)
	if p == nil {
		p = map[string]any{}
	}
	callID := argStringField(p, "call_id")
	rec := a.getCall(callID)
	out := map[string]any{
		"call_id": callID, "dispatched": false, "av_window": false, "visible": false,
		"channel": "", "listeners": 0, "called": 0, "fallback": "",
		"errs": []any{},
	}
	errs := []any{}
	av, err := a.avWinAny()
	if err != nil {
		errs = append(errs, truncateRunes(err.Error(), 200))
		out["errs"] = errs
		return out, nil
	}
	if av == 0 {
		errs = append(errs, "no av window")
		if rec != nil {
			a.mu.Lock()
			rec.Message = "no call window is open"
			a.mu.Unlock()
		}
		out["errs"] = errs
		return out, nil
	}
	out["av_window"] = true
	out["visible"] = a.windowVisible(av)
	out["wcid"] = a.windowWCID(av)
	d := a.avDispatch(av, "AVApi", map[string]any{"cmdName": "hide", "cmdType": "invoke", "payload": []any{}})
	out["channel"] = d.Channel
	out["listeners"] = d.Listeners
	out["called"] = d.Called
	out["cmdName"] = ""
	if len(d.Errs) > 0 {
		errs = append(errs, d.Errs...)
	}
	if d.Called == 0 {
		errs = append(errs, "no listener on "+d.Channel)
	}
	out["dispatched"] = d.Called > 0
	if rec != nil {
		a.mu.Lock()
		rec.State = "hangup"
		rec.Verified = d.Called > 0
		if d.Called > 0 {
			rec.RawCode = 0
			// goq reads d.cmdName (undefined in bfAvDispatch), so the
			// message renders "AVApi/" — reproduced faithfully here.
			rec.Message = "AVApi/ dispatched to the call window"
		} else {
			rec.RawCode = -1
			rec.Message = "no AVApi listener for the call window"
		}
		a.mu.Unlock()
	}
	out["errs"] = errs
	return out, nil
}

// --- package-level small helpers --------------------------------------------

// truncateRunes slices a string to at most n runes (goq's String().slice),
// keeping valid UTF-8 in the reply.
func truncateRunes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// avArgInt converts one callback argument to Number(x)|0.
func avArgInt(c CallbackArg) int {
	switch c.Kind {
	case ArgNumber, ArgBool:
		return int(c.I32)
	case ArgString:
		n, _ := strconv.Atoi(c.Str)
		return n
	}
	return 0
}

// avArgStr converts one callback argument to String(x||'').
func avArgStr(c CallbackArg) string {
	switch c.Kind {
	case ArgString:
		return c.Str
	case ArgNumber:
		return strconv.Itoa(int(c.I32))
	case ArgBool:
		if c.I32 != 0 {
			return "true"
		}
		return "false"
	}
	return ""
}
