package main

// atoms_notify.go — the notification and presence/login atom family.
//
// Each atom translates goq one-for-one: the same parameter shapes, the
// same native call chains (sess -> group/buddy/profile service, msgs(), and the
// login service), the same field mapping and the same reply shape. goq
// answered serialized native replies; goq answers json.RawMessage through
// JSON.stringify so the OneBot layer sees byte-identical JSON.

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

// loginState mirrors goq's module-level LOGIN object. It is the single
// place the login atoms read and write cross-call state, so loginStatus can
// report what the listener callbacks would have recorded without re-running the
// kernel calls. The login listener itself is not migrated yet (persistent napi
// callbacks are a later stage), so most fields stay at their idle defaults.
type loginState struct {
	mu        sync.Mutex
	png       string
	at        int64 // unix milliseconds of the last picture
	expire    int64 // kernel-reported lifetime seconds; 0 unknown
	status    string
	err       string
	tries     []string
	connected bool
	polling   bool
	polled    string
	done      bool
	events    []string
	failArgs  map[string]any
	missing   []string
	cfg       map[string]any
	r         map[string]any
}

// notifyAtom holds the deps the notification/presence atoms share.
type notifyAtom struct {
	napi  *Engine
	login *loginState
	// mcache / fillInFlight hold slow read replies (doubt-friend list) served
	// through the cache+background-fill pattern.
	mcache       sync.Map
	fillInFlight sync.Map
}

// registerNotify wires the family into the action map. boot.go calls it once.
func registerNotify(actions map[string]Action, eng *Engine, ctx *BootCtx) {
	login := &loginState{
		status:  "idle",
		tries:   []string{},
		events:  []string{},
		missing: []string{},
		r:       map[string]any{},
	}
	a := &notifyAtom{napi: eng, login: login}
	actions["operateSysNotify"] = a.operateSysNotify
	actions["handleGroupRequest"] = a.handleGroupRequest
	actions["getSingleScreenNotifies"] = a.getSingleScreenNotifies
	actions["getDoubtBuddyReq"] = a.getDoubtBuddyReq
	actions["approvalDoubtBuddyReq"] = a.approvalDoubtBuddyReq
	actions["loginPicture"] = a.loginPicture
	actions["loginStatus"] = a.loginStatus
	actions["loginPoll"] = a.loginPoll
	actions["loginAbort"] = a.loginAbort
	actions["loginList"] = a.loginList
	actions["quickLogin"] = a.quickLogin
	actions["loginAuto"] = a.loginAuto
	actions["setStatus"] = a.setStatus
	actions["sendShowInputStatusReq"] = a.sendShowInputStatusReq
	actions["setLongNick"] = a.setLongNick
	actions["modifyProfile"] = a.modifyProfile
}

// --- small value helpers ------------------------------------------------

func (a *notifyAtom) str(s string) (NapiValue, error) { return a.napi.String(s) }

func (a *notifyAtom) num(n int) (NapiValue, error) { return a.napi.Int32(int32(n)) }

// boolVal builds a JS boolean as 0/1, which is how the engine models booleans.
func (a *notifyAtom) boolVal(b bool) (NapiValue, error) {
	if b {
		return a.napi.Int32(1)
	}
	return a.napi.Int32(0)
}

// jsValue converts one Go scalar into a napi value for object building.
func (a *notifyAtom) jsValue(x any) (NapiValue, error) {
	switch v := x.(type) {
	case nil:
		return a.napi.Null()
	case string:
		return a.napi.String(v)
	case int:
		return a.napi.Int32(int32(v))
	case int32:
		return a.napi.Int32(v)
	case int64:
		return a.napi.Int32(int32(v))
	case float64:
		return a.napi.Int32(int32(v))
	case float32:
		return a.napi.Int32(int32(v))
	case bool:
		if v {
			return a.napi.Int32(1)
		}
		return a.napi.Int32(0)
	default:
		return 0, fmt.Errorf("unsupported js value type %T", x)
	}
}

// --- params parsing (positional args, the shape obrtd sends) -----------

// parseArgs splits a positional-args params array. goq applied
// fn.apply(null, args); obrtd sends the same array over IPC.
func (a *notifyAtom) parseArgs(params json.RawMessage) ([]json.RawMessage, error) {
	if len(params) == 0 || string(params) == "null" {
		return nil, nil
	}
	var args []json.RawMessage
	if err := json.Unmarshal(params, &args); err != nil {
		return nil, fmt.Errorf("bad params: %v", err)
	}
	return args, nil
}

func (a *notifyAtom) argString(args []json.RawMessage, i int) string {
	if i >= len(args) || len(args[i]) == 0 || string(args[i]) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(args[i], &s) == nil {
		return s
	}
	// number/bool fallback: render verbatim.
	return strings.Trim(string(args[i]), "\"")
}

func (a *notifyAtom) argInt(args []json.RawMessage, i int) int {
	if i >= len(args) {
		return 0
	}
	var n int
	if json.Unmarshal(args[i], &n) == nil {
		return n
	}
	var f float64
	if json.Unmarshal(args[i], &f) == nil {
		return int(f)
	}
	return 0
}

func (a *notifyAtom) argBool(args []json.RawMessage, i int) bool {
	if i >= len(args) {
		return false
	}
	var b bool
	if json.Unmarshal(args[i], &b) == nil {
		return b
	}
	return false
}

// intArg reads a JSON-number field from a decoded map.
func (a *notifyAtom) intArg(x any) int {
	switch v := x.(type) {
	case float64:
		return int(v)
	case int:
		return v
	case json.Number:
		n, _ := v.Int64()
		return int(n)
	case string:
		n, _ := strconv.Atoi(v)
		return n
	}
	return 0
}

// typeArg maps the type field the way goq did: ”/null -> 0, numbers
// through Number().
func (a *notifyAtom) typeArg(x any) int {
	switch v := x.(type) {
	case nil:
		return 0
	case string:
		if v == "" {
			return 0
		}
		n, _ := strconv.Atoi(v)
		return n
	default:
		return a.intArg(x)
	}
}

func (a *notifyAtom) stringArg(x any) string {
	if x == nil {
		return ""
	}
	if s, ok := x.(string); ok {
		return s
	}
	return fmt.Sprint(x)
}

// --- service objects (same chain goq used) ------------------------

func (a *notifyAtom) sess() (NapiValue, error) {
	return a.napi.LiveSession()
}

func (a *notifyAtom) service(getter string) (NapiValue, error) {
	s, err := a.sess()
	if err != nil {
		return 0, fmt.Errorf("%s: session not ready: %v", getter, err)
	}
	svc, err := a.napi.CallMethod(s, getter)
	if err != nil {
		return 0, fmt.Errorf("%s: %v", getter, err)
	}
	return svc, nil
}

func (a *notifyAtom) groupService() (NapiValue, error)   { return a.service("getGroupService") }
func (a *notifyAtom) buddyService() (NapiValue, error)   { return a.service("getBuddyService") }
func (a *notifyAtom) profileService() (NapiValue, error) { return a.service("getProfileService") }

// msgs returns the message service: the live instance getMsgService() returns,
// with the captured __bf_msgs as the fallback (goq's msgs() chain).
func (a *notifyAtom) msgs() (NapiValue, error) {
	if s, err := a.sess(); err == nil {
		if m, merr := a.napi.CallMethod(s, "getMsgService"); merr == nil {
			return m, nil
		}
	}
	return a.napi.LiveMsgs()
}

// --- reply serialization / promise handling -----------------------------

// jsonOf serializes a napi value through JSON.stringify, the same normalisation
// goq ser() applied before answering. undefined/void stringify to the
// empty reply (nil) so void success answers acceptance, not a literal
// "undefined". Note JSON.stringify throws on cyclic objects where goq
// ser() cut cycles; the notify/login replies are kernel data, not message
// objects, so they stringify cleanly.
func (a *notifyAtom) jsonOf(v NapiValue) (json.RawMessage, error) {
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

// awaitReply awaits a native reply that may be a promise or a bare value. The
// engine has no typeof primitive, so a bare value is detected by the then-call
// failing (a status error) and is returned unchanged; a genuine promise that
// never settles surfaces as errBridgeTimeout for the caller to decide on.
func (a *notifyAtom) awaitReply(v NapiValue) (NapiValue, error) {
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

// setReply runs a fire-and-forget set-call: await the reply and answer its JSON,
// or acceptance when the reply never settles or is void (goq's accepted
// fallback — the side effect already ran).
func (a *notifyAtom) setReply(v NapiValue) (any, error) {
	r, err := a.awaitReply(v)
	if err != nil {
		if errors.Is(err, errBridgeTimeout) {
			release(v)
			return map[string]any{"result": 0, "accepted": true}, nil
		}
		release(v)
		return nil, err
	}
	defer release(r)
	raw, err := a.jsonOf(r)
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return map[string]any{"result": 0, "accepted": true}, nil
	}
	return raw, nil
}

// promiseResolve wraps a value in Promise.resolve so a sync native return is
// normalised to a thenable, exactly like goq's Promise.resolve(...).then.
func (a *notifyAtom) promiseResolve(v NapiValue) (NapiValue, error) {
	g, err := a.napi.GetGlobal()
	if err != nil {
		return 0, err
	}
	promiseCtor, err := a.napi.GetNamedProperty(g, "Promise")
	if err != nil {
		return 0, err
	}
	return a.napi.CallMethod(promiseCtor, "resolve", v)
}

// checkedSet runs a presence/profile set-call: normalise through Promise.resolve,
// await, and reject a non-zero result code (the rule goq applied in
// setStatus/setLongNick/modifyProfile).
func (a *notifyAtom) checkedSet(v NapiValue) (any, error) {
	p, err := a.promiseResolve(v)
	if err != nil {
		return nil, err
	}
	r, err := a.awaitReply(p)
	if err != nil {
		release(p)
		return nil, err
	}
	defer release(r)
	if rv, rerr := a.napi.GetNamedProperty(r, "result"); rerr == nil {
		if n, nerr := a.napi.ReadInt32(rv); nerr == nil && n != 0 {
			msg := ""
			if m, merr := a.napi.GetPropertyString(r, "errMsg"); merr == nil {
				msg = m
			}
			if msg == "" {
				msg = fmt.Sprintf("result=%d", n)
			}
			return nil, fmt.Errorf("QQ rejected: %s", msg)
		}
	}
	raw, err := a.jsonOf(r)
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, nil
	}
	return raw, nil
}

// --- notification atoms -------------------------------------------------

// operateSysNotifyCall builds the targetMsg and calls operateSysNotify, then
// answers the fire-and-forget reply. seq/typ pass through with their original Go
// type so the native call sees the same shape goq sent.
func (a *notifyAtom) operateSysNotifyCall(doubt bool, operateType int, seq, typ any, groupCode, postscript string) (any, error) {
	if postscript == "" {
		postscript = " "
	}
	g, err := a.groupService()
	if err != nil {
		return nil, err
	}
	defer release(g)
	tm, err := a.napi.Object()
	if err != nil {
		return nil, err
	}
	defer release(tm)
	for name, val := range map[string]any{"seq": seq, "type": typ} {
		v, err := a.jsValue(val)
		if err != nil {
			return nil, err
		}
		if err := a.napi.SetNamedProperty(tm, name, v); err != nil {
			release(v)
			return nil, err
		}
		release(v)
	}
	gcv, _ := a.str(groupCode)
	_ = a.napi.SetNamedProperty(tm, "groupCode", gcv)
	release(gcv)
	psv, _ := a.str(postscript)
	_ = a.napi.SetNamedProperty(tm, "postscript", psv)
	release(psv)

	arg, err := a.napi.Object()
	if err != nil {
		return nil, err
	}
	defer release(arg)
	otv, _ := a.num(operateType)
	_ = a.napi.SetNamedProperty(arg, "operateType", otv)
	release(otv)
	_ = a.napi.SetNamedProperty(arg, "targetMsg", tm)

	dv, _ := a.boolVal(doubt)
	defer release(dv)
	v, err := a.napi.CallMethod(g, "operateSysNotify", dv, arg)
	if err != nil {
		return nil, err
	}
	a.invalidateNotifies()
	return a.setReply(v)
}

// invalidateNotifies drops cached get_group_system_msg replies so an
// approve/reject is reflected on the next read.
func (a *notifyAtom) invalidateNotifies() {
	a.mcache.Range(func(k, _ any) bool {
		if s, ok := k.(string); ok && strings.HasPrefix(s, "notifies:") {
			a.mcache.Delete(k)
		}
		return true
	})
}

// operateSysNotify answers one group system notice. An empty postscript defaults
// to one space because QQ rejects an empty postscript.
func (a *notifyAtom) operateSysNotify(params json.RawMessage) (any, error) {
	args, err := a.parseArgs(params)
	if err != nil {
		return nil, err
	}
	doubt := a.argBool(args, 0)
	var body map[string]any
	if len(args) > 1 {
		if err := json.Unmarshal(args[1], &body); err != nil {
			return nil, fmt.Errorf("operateSysNotify: bad body: %v", err)
		}
	}
	tm, _ := body["targetMsg"].(map[string]any)
	return a.operateSysNotifyCall(
		doubt,
		a.intArg(body["operateType"]),
		tm["seq"],
		a.typeArg(tm["type"]),
		a.stringArg(tm["groupCode"]),
		a.stringArg(tm["postscript"]),
	)
}

// handleGroupRequest resolves the notice from the kernel list, then answers it
// with operateSysNotify. QQ rejects a hand-built targetMsg, so its own
// type/groupCode are reused verbatim.
func (a *notifyAtom) handleGroupRequest(params json.RawMessage) (any, error) {
	args, err := a.parseArgs(params)
	if err != nil {
		return nil, err
	}
	seq := a.argString(args, 0)
	approve := a.argBool(args, 1)
	reason := a.argString(args, 2)

	raw, ok := a.singleNotifiesSync(false, "0", 100).(json.RawMessage)
	if !ok {
		return nil, fmt.Errorf("no pending request for seq %s", seq)
	}
	list, err := a.notifyListJSON(raw)
	if err != nil {
		return nil, err
	}
	var found map[string]any
	for _, item := range list {
		if fmt.Sprint(item["seq"]) == seq {
			found = item
			break
		}
	}
	if found == nil {
		return nil, fmt.Errorf("no pending request for seq %s", seq)
	}
	operateType := 2
	if approve {
		operateType = 1
	}
	return a.operateSysNotifyCall(false, operateType, found["seq"], found["type"], a.groupCodeOf(found), reason)
}

// getSingleScreenNotifies pulls the pending system notices. The reply is a bare
// notify array (the callback payload is unwrapped to its notifies list).
func (a *notifyAtom) getSingleScreenNotifies(params json.RawMessage) (any, error) {
	args, err := a.parseArgs(params)
	if err != nil {
		return nil, err
	}
	doubt := a.argBool(args, 0)
	startSeq := a.argString(args, 1)
	count := a.argInt(args, 2)
	key := fmt.Sprintf("notifies:%v:%s:%d", doubt, startSeq, count)
	if v := asyncCache(&a.mcache, &a.fillInFlight, key, func() any { return a.singleNotifiesSync(doubt, startSeq, count) }); v != nil {
		return v, nil
	}
	return map[string]any{"notifies": []any{}, "err": "pending"}, nil
}

// singleNotifiesSync fetches pending group notices through a temporary group
// listener: the Promise only answers {result,errMsg}, the data arrives async.
func (a *notifyAtom) singleNotifiesSync(doubt bool, startSeq string, count int) any {
	svc, err := a.groupService()
	if err != nil {
		return nil
	}
	defer release(svc)
	if startSeq == "0" {
		startSeq = ""
	}

	// JS-realm listener (same machinery getDoubtBuddyReq uses): native callback
	// objects don't survive QQ's synchronous dispatch, so the handler stores its
	// arguments as live JS objects in __goqObjQueue.
	listener, err := makeJSListenerObj(a.napi, "onGroupSingleScreenNotifies")
	if err != nil || listener == 0 {
		release(listener)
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

	dv, _ := a.boolVal(doubt)
	defer release(dv)
	sv, _ := a.str(startSeq)
	defer release(sv)
	nv, _ := a.num(count)
	defer release(nv)
	// Native signature is (force, startSeq, num); the data arrives async on
	// onGroupSingleScreenNotifies, so the Promise return is ignored below.

	clearJSObjectQueue(a.napi)
	rr, cerr := a.napi.CallMethod(svc, "getSingleScreenNotifies", dv, sv, nv)
	if cerr != nil {
		release(rr)
		diagLog(fmt.Sprintf("singleNotifies getSingleScreenNotifies err=%v", cerr))
		return nil
	}
	diagLog(fmt.Sprintf("singleNotifies getSingleScreenNotifies tag=%s", objectTag(a.napi, rr)))
	// The Promise resolves to {result,errMsg} with no data; ignore it and wait
	// for the listener (the same pattern getDoubtBuddyReq uses).
	if isPromiseValue(a.napi, rr) {
		diagLog("singleNotifies getSingleScreenNotifies returned Promise; waiting for listener")
		release(rr)
	} else {
		raw, jerr := a.jsonOf(rr)
		release(rr)
		if jerr == nil {
			if out, ok := a.notifyListRaw(raw); ok {
				diagLog("singleNotifies direct return")
				return out
			}
		}
	}
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		method, args, releaseArgs, ok := popJSObjectEvent(a.napi)
		if ok {
			diagLog(fmt.Sprintf("singleNotifies event method=%q args=%d", method, len(args)))
			if method == "onGroupSingleScreenNotifies" && len(args) > 2 {
				b1, _ := a.jsonOf(args[1])
				b2, _ := a.jsonOf(args[2])
				diagLog(fmt.Sprintf("singleNotifies args1=%s args2=%s", string(b1), string(b2)))
				raw, jerr := a.jsonOf(args[2])
				releaseArgs()
				if jerr != nil || len(raw) == 0 {
					diagLog(fmt.Sprintf("singleNotifies event json err=%v", jerr))
					continue
				}
				diagLog(fmt.Sprintf("singleNotifies raw=%s", string(raw)))
				out, ok := a.notifyListRaw(raw)
				if !ok {
					diagLog("singleNotifies event unwrap failed")
					continue
				}
				return out
			}
			releaseArgs()
		}
		time.Sleep(80 * time.Millisecond)
	}
	diagLog("singleNotifies timeout no event -> empty list")
	return json.RawMessage("[]")
}

// getDoubtBuddyReq collects doubt-friend requests through a temporary buddy
// listener (the reply arrives on a callback, not the return value), then removes
// the listener. A 4s deadline mirrors goq's setTimeout.
func (a *notifyAtom) getDoubtBuddyReq(params json.RawMessage) (any, error) {
	args, err := a.parseArgs(params)
	if err != nil {
		return nil, err
	}
	count := a.argInt(args, 0)
	if count == 0 {
		count = 20
	}
	key := fmt.Sprintf("doubt:%d", count)
	if v := asyncCache(&a.mcache, &a.fillInFlight, key, func() any { return a.doubtSync(count) }); v != nil {
		return v, nil
	}
	return map[string]any{"doubtList": []any{}, "err": "pending"}, nil
}

func (a *notifyAtom) doubtSync(count int) any {
	svc, err := a.buddyService()
	if err != nil {
		return doubtResult{DoubtList: json.RawMessage("[]"), Err: err.Error()}
	}
	defer release(svc)
	reqID := fmt.Sprintf("%d-%d", time.Now().UnixMilli(), time.Now().UnixNano()%1e6)

	// JS-realm listener: native callback objects don't survive QQ's synchronous
	// listener dispatch, and addKernelBuddyListener returns a String lid on this
	// build. The handler stores its arguments as live JS objects in __goqObjQueue.
	listener, err := makeJSListenerObj(a.napi, "onDoubtBuddyReqChange")
	if err != nil || listener == 0 {
		release(listener)
		return doubtResult{DoubtList: json.RawMessage("[]"), Err: fmt.Sprintf("listener: %v", err)}
	}
	defer release(listener)
	lidV, err := a.napi.CallMethod(svc, "addKernelBuddyListener", listener)
	if err != nil || lidV == 0 {
		release(lidV)
		return doubtResult{DoubtList: json.RawMessage("[]"), Err: fmt.Sprintf("addKernelBuddyListener: %v", err)}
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
			r, _ := a.napi.CallMethod(svc, "removeKernelBuddyListener", arg)
			release(arg)
			release(r)
		}
	}()

	reqIDV, _ := a.str(reqID)
	defer release(reqIDV)
	countV, _ := a.num(count)
	defer release(countV)
	emptyV, _ := a.str("")
	defer release(emptyV)
	clearJSObjectQueue(a.napi)
	rr, cerr := a.napi.CallMethod(svc, "getDoubtBuddyReq", reqIDV, countV, emptyV)
	if cerr != nil {
		release(rr)
		diagLog(fmt.Sprintf("doubtSync getDoubtBuddyReq err=%v", cerr))
		return doubtResult{DoubtList: json.RawMessage("[]"), Err: cerr.Error()}
	}
	diagLog(fmt.Sprintf("doubtSync getDoubtBuddyReq lid=%q tag=%s", lidStr, objectTag(a.napi, rr)))
	tryDirect := func(v NapiValue) (doubtResult, bool) {
		if v == 0 {
			return doubtResult{}, false
		}
		raw, jerr := a.jsonOf(v)
		if jerr != nil || len(raw) == 0 {
			return doubtResult{}, false
		}
		diagLog(fmt.Sprintf("doubtSync getDoubtBuddyReq return json=%s", truncateRunes(string(raw), 240)))
		return parseDoubtReply(raw)
	}
	// The native getDoubtBuddyReq Promise never settles when the list is empty
	// (or on this build at all); awaiting it blocks the bridge for the full
	// timeout. Like the old bridge.js, ignore the Promise and rely on the
	// onDoubtBuddyReqChange listener with reqId matching.
	if isPromiseValue(a.napi, rr) {
		diagLog("doubtSync getDoubtBuddyReq returned Promise; waiting for listener")
		release(rr)
	} else {
		if res, ok := tryDirect(rr); ok {
			release(rr)
			return res
		}
		release(rr)
	}
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		method, args, releaseArgs, ok := popJSObjectEvent(a.napi)
		if ok {
			diagLog(fmt.Sprintf("doubtSync event method=%q args=%d", method, len(args)))
			if method == "onDoubtBuddyReqChange" && len(args) > 0 {
				raw, jerr := a.jsonOf(args[0])
				releaseArgs()
				if jerr != nil || len(raw) == 0 {
					diagLog(fmt.Sprintf("doubtSync event json err=%v", jerr))
					continue
				}
				var m map[string]json.RawMessage
				if uerr := json.Unmarshal(raw, &m); uerr != nil {
					diagLog(fmt.Sprintf("doubtSync event unmarshal err=%v", uerr))
					continue
				}
				rid := strings.Trim(string(m["reqId"]), `"`)
				dl := m["doubtList"]
				diagLog(fmt.Sprintf("doubtSync event reqId=%q want=%q doubtLen=%d", rid, reqID, len(dl)))
				if rid != "" && rid != reqID {
					continue
				}
				if len(dl) == 0 || string(dl) == "null" {
					dl = json.RawMessage("[]")
				}
				return doubtResult{DoubtList: dl}
			}
			releaseArgs()
		}
		time.Sleep(80 * time.Millisecond)
	}
	// An empty friend-request list on this build does not dispatch the listener
	// callback; a registered listener that stays silent means no requests.
	diagLog(fmt.Sprintf("doubtSync timeout no event reqId=%s lid=%q -> empty list", reqID, lidStr))
	return doubtResult{DoubtList: json.RawMessage("[]")}
}

// parseDoubtReply extracts {doubtList} from a direct getDoubtBuddyReq promise
// result; ok is false when the payload is not a doubt-list shape.
func parseDoubtReply(raw []byte) (doubtResult, bool) {
	var payload struct {
		DoubtList json.RawMessage `json:"doubtList"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return doubtResult{}, false
	}
	if payload.DoubtList == nil {
		return doubtResult{}, false
	}
	if len(payload.DoubtList) == 0 || string(payload.DoubtList) == "null" {
		payload.DoubtList = json.RawMessage("[]")
	}
	return doubtResult{DoubtList: payload.DoubtList}, true
}

// doubtReply decodes the doubt-friend callback payload into the {doubtList, err}
// shape the OneBot layer reads.
func (a *notifyAtom) doubtReply(ev *CallbackEvent) (any, error) {
	if ev == nil || len(ev.Args) == 0 {
		return doubtResult{Err: "no data"}, nil
	}
	data, err := a.napi.argToValue(ev.Args[0])
	if err != nil {
		return doubtResult{Err: err.Error()}, nil
	}
	defer release(data)
	raw, err := a.jsonOf(data)
	if err != nil || len(raw) == 0 {
		return doubtResult{Err: "no data"}, nil
	}
	var payload struct {
		DoubtList json.RawMessage `json:"doubtList"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return doubtResult{Err: err.Error()}, nil
	}
	if len(payload.DoubtList) == 0 || string(payload.DoubtList) == "null" {
		payload.DoubtList = json.RawMessage("[]")
	}
	return doubtResult{DoubtList: payload.DoubtList}, nil
}

// doubtResult is the getDoubtBuddyReq reply shape; DoubtList is raw so the
// native element shape passes through untouched.
type doubtResult struct {
	DoubtList json.RawMessage `json:"doubtList"`
	Err       string          `json:"err,omitempty"`
}

// approvalDoubtBuddyReq approves one doubt-friend request. The native API has no
// reject path, so a false approve is the Go layer's decision.
func (a *notifyAtom) approvalDoubtBuddyReq(params json.RawMessage) (any, error) {
	args, err := a.parseArgs(params)
	if err != nil {
		return nil, err
	}
	uid := a.argString(args, 0)
	str1 := a.argString(args, 1)
	str2 := a.argString(args, 2)

	b, err := a.buddyService()
	if err != nil {
		return nil, err
	}
	uv, _ := a.str(uid)
	s1v, _ := a.str(str1)
	s2v, _ := a.str(str2)
	v, err := a.napi.CallMethod(b, "approvalDoubtBuddyReq", uv, s1v, s2v)
	release(uv)
	release(s1v)
	release(s2v)
	if err != nil {
		return nil, err
	}
	release(v)
	return map[string]any{"result": 0, "accepted": true}, nil
}

// notifyListJSON unwraps a notify reply into its array, the keys goq
// notifyList() tried (notifies/notifyList/list/infos/data) when the reply is a
// wrapped object rather than a bare array.
func (a *notifyAtom) notifyListJSON(raw json.RawMessage) ([]map[string]any, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var arr []map[string]any
	if err := json.Unmarshal(raw, &arr); err == nil {
		return arr, nil
	}
	var wrapped map[string]json.RawMessage
	if err := json.Unmarshal(raw, &wrapped); err != nil {
		return nil, err
	}
	for _, k := range []string{"notifies", "notifyList", "list", "infos", "data"} {
		if sub, ok := wrapped[k]; ok {
			var subArr []map[string]any
			if err := json.Unmarshal(sub, &subArr); err == nil {
				return subArr, nil
			}
		}
	}
	return nil, nil
}

// notifyListRaw unwraps a notify reply into the bare notify array (raw JSON),
// accepting a bare array or a wrapped object carrying the list under a known key.
func (a *notifyAtom) notifyListRaw(raw json.RawMessage) (json.RawMessage, bool) {
	if len(raw) == 0 {
		return nil, false
	}
	var arr []json.RawMessage
	if err := json.Unmarshal(raw, &arr); err == nil {
		if arr == nil {
			return json.RawMessage("[]"), true
		}
		return raw, true
	}
	var wrapped map[string]json.RawMessage
	if err := json.Unmarshal(raw, &wrapped); err != nil {
		return nil, false
	}
	for _, k := range []string{"notifies", "notifyList", "list", "infos", "data"} {
		sub, ok := wrapped[k]
		if !ok || len(sub) == 0 {
			continue
		}
		if string(sub) == "null" {
			return json.RawMessage("[]"), true
		}
		var subArr []json.RawMessage
		if err := json.Unmarshal(sub, &subArr); err == nil {
			return sub, true
		}
	}
	return nil, false
}

// groupCodeOf reads a notify row's groupCode, preferring the nested group object.
func (a *notifyAtom) groupCodeOf(row map[string]any) string {
	if g, ok := row["group"].(map[string]any); ok {
		if gc, ok := g["groupCode"]; ok {
			return fmt.Sprint(gc)
		}
	}
	if gc, ok := row["groupCode"]; ok {
		return fmt.Sprint(gc)
	}
	return ""
}

// --- login atoms --------------------------------------------------------

// loginService resolves the kernel login service. goq reached it through
// findWrapper (a require-cache scan) and its NodeIKernelLoginService class; the
// napi engine cannot walk the require cache, so the only engine-reachable path
// is the one the hook also uses: the injected __bf_rq require function plus the
// __bf_wrapper_path of the already-loaded wrapper module. Requiring that path
// returns the cached module (Node caches by path), so no second wrapper is ever
// registered.
func (a *notifyAtom) loginService() (NapiValue, error) {
	g, err := a.napi.GetGlobal()
	if err != nil {
		return 0, err
	}
	defer release(g)
	rq, err := a.napi.GetNamedProperty(g, "__bf_rq")
	if err != nil {
		return 0, fmt.Errorf("login service: __bf_rq not injected: %v", err)
	}
	defer release(rq)
	pathV, err := a.napi.GetNamedProperty(g, "__bf_wrapper_path")
	if err != nil {
		return 0, fmt.Errorf("login service: __bf_wrapper_path not injected: %v", err)
	}
	defer release(pathV)
	path, err := a.napi.ReadString(pathV)
	if err != nil || path == "" {
		return 0, errors.New("login service: wrapper path not resolvable")
	}
	pathStr, err := a.napi.String(path)
	if err != nil {
		return 0, err
	}
	defer release(pathStr)
	w, err := a.napi.CallFunction(g, rq, []NapiValue{pathStr})
	if err != nil {
		return 0, fmt.Errorf("login service: require(wrapper) failed: %v", err)
	}
	defer release(w)
	cls, err := a.napi.GetNamedProperty(w, "NodeIKernelLoginService")
	if err != nil {
		return 0, fmt.Errorf("login service: NodeIKernelLoginService missing: %v", err)
	}
	defer release(cls)
	svc, err := a.napi.CallMethod(cls, "get")
	if err != nil {
		return 0, fmt.Errorf("login service: NodeIKernelLoginService.get() failed: %v", err)
	}
	return svc, nil
}

// loginPicture requests a fresh QR picture and reports the cached state. The
// picture arrives via the login listener (not migrated yet), so the png cache
// stays empty until that listener lands; getQRCodePicture only requests a code.
func (a *notifyAtom) loginPicture(params json.RawMessage) (any, error) {
	args, _ := a.parseArgs(params)
	_ = a.argBool(args, 0) // force: a fresh fetch is requested below either way
	svc, err := a.loginService()
	if err != nil {
		return nil, err
	}
	if rr, err := a.napi.CallMethod(svc, "getQRCodePicture"); err != nil {
		// Requesting a picture is best-effort; report the cache regardless.
	} else {
		release(rr)
	}
	a.login.mu.Lock()
	png := a.login.png
	status := a.login.status
	at := a.login.at
	expire := a.login.expire
	errMsg := a.login.err
	a.login.mu.Unlock()
	if status == "" {
		status = "idle"
	}
	var pngVal any
	if png != "" {
		pngVal = png
	}
	return map[string]any{
		"png":    pngVal,
		"status": status,
		"at":     at,
		"expire": expire,
		"err":    errMsg,
	}, nil
}

// loginStatus reports the LOGIN cache, the same fields goq loginStatus()
// returned.
func (a *notifyAtom) loginStatus(params json.RawMessage) (any, error) {
	a.login.mu.Lock()
	defer a.login.mu.Unlock()
	var age int64
	if a.login.png != "" {
		age = time.Now().UnixMilli() - a.login.at
	}
	failArgs := a.login.failArgs
	if failArgs == nil {
		failArgs = map[string]any{}
	}
	return map[string]any{
		"status":    a.login.status,
		"hasPng":    a.login.png != "",
		"age":       age,
		"expire":    a.login.expire,
		"err":       a.login.err,
		"tries":     a.login.tries,
		"cfg":       a.login.cfg,
		"polling":   a.login.polling,
		"polled":    a.login.polled,
		"connected": a.login.connected,
		"events":    a.login.events,
		"failArgs":  failArgs,
		"missing":   a.login.missing,
		"r":         a.login.r,
	}, nil
}

// loginPoll starts the kernel result watcher. The async settle only records
// polling state, so it is answered optimistically (goq returned {ok,async}
// without waiting either). loginInit/loginListener are not migrated yet.
func (a *notifyAtom) loginPoll(params json.RawMessage) (any, error) {
	svc, err := a.loginService()
	if err != nil {
		return nil, err
	}
	out := map[string]any{"ok": false}
	if rr, err := a.napi.CallMethod(svc, "startPolling"); err != nil {
		out["err"] = err.Error()
		return out, nil
	} else {
		release(rr)
	}
	a.login.mu.Lock()
	a.login.polling = true
	a.login.polled = "sync"
	a.login.mu.Unlock()
	out["ok"] = true
	out["ret"] = "sync"
	return out, nil
}

// loginAbort stops the result watcher.
func (a *notifyAtom) loginAbort(params json.RawMessage) (any, error) {
	svc, err := a.loginService()
	if err != nil {
		return nil, err
	}
	out := map[string]any{"ok": false}
	if rr, err := a.napi.CallMethod(svc, "abortPolling"); err != nil {
		out["err"] = err.Error()
		return out, nil
	} else {
		release(rr)
	}
	a.login.mu.Lock()
	a.login.polling = false
	a.login.mu.Unlock()
	out["ok"] = true
	return out, nil
}

// loginList returns the remembered-login accounts. A bare array answers
// directly; an object wrapping it is unwrapped under the keys goq tried.
func (a *notifyAtom) loginList(params json.RawMessage) (any, error) {
	svc, err := a.loginService()
	if err != nil {
		return nil, err
	}
	v, err := a.napi.CallMethod(svc, "getLoginList")
	if err != nil {
		return nil, err
	}
	r, err := a.awaitReply(v)
	if err != nil {
		release(v)
		return nil, err
	}
	defer release(r)
	raw, err := a.jsonOf(r)
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return []any{}, nil
	}
	var arr []json.RawMessage
	if json.Unmarshal(raw, &arr) == nil {
		return arr, nil
	}
	var wrapped map[string]json.RawMessage
	if err := json.Unmarshal(raw, &wrapped); err == nil {
		for _, k := range []string{"localLoginInfoList", "loginList", "list", "accounts"} {
			if sub, ok := wrapped[k]; ok {
				return sub, nil
			}
		}
	}
	return []any{}, nil
}

// quickLogin logs in from a remembered session by plain uin.
func (a *notifyAtom) quickLogin(params json.RawMessage) (any, error) {
	args, err := a.parseArgs(params)
	if err != nil {
		return nil, err
	}
	uin := a.argString(args, 0)
	svc, err := a.loginService()
	if err != nil {
		return nil, err
	}
	uv, _ := a.str(uin)
	v, err := a.napi.CallMethod(svc, "quickLoginWithUin", uv)
	if err != nil {
		return nil, err
	}
	r, err := a.awaitReply(v)
	if err != nil {
		release(v)
		return nil, err
	}
	defer release(r)
	return a.jsonOf(r)
}

// loginAuto turns the client's own auto-login and remember-password switches on
// or off, so the next start can quick-login.
func (a *notifyAtom) loginAuto(params json.RawMessage) (any, error) {
	args, err := a.parseArgs(params)
	if err != nil {
		return nil, err
	}
	on := a.argBool(args, 0)
	svc, err := a.loginService()
	if err != nil {
		return nil, err
	}
	out := map[string]any{"auto": nil, "remember": nil}
	bv, _ := a.boolVal(on)
	if av, aerr := a.napi.CallMethod(svc, "setAutoLogin", bv); aerr == nil {
		if raw, serr := a.jsonOf(av); serr == nil && len(raw) > 0 {
			out["auto"] = raw
		}
	} else {
		out["autoErr"] = aerr.Error()
	}
	if rv, rerr := a.napi.CallMethod(svc, "setRemerberPwd", bv); rerr == nil {
		if raw, serr := a.jsonOf(rv); serr == nil && len(raw) > 0 {
			out["remember"] = raw
		}
	} else {
		out["rememberErr"] = rerr.Error()
	}
	return out, nil
}

// --- presence / profile atoms -------------------------------------------

// setStatus sets the presence status (10 online, 40 invisible, ...).
func (a *notifyAtom) setStatus(params json.RawMessage) (any, error) {
	args, err := a.parseArgs(params)
	if err != nil {
		return nil, err
	}
	status := a.argInt(args, 0)
	extStatus := a.argInt(args, 1)
	batteryStatus := a.argInt(args, 2)

	m, err := a.msgs()
	if err != nil {
		return nil, err
	}
	obj, err := a.napi.Object()
	if err != nil {
		return nil, err
	}
	defer release(obj)
	sv, _ := a.num(status)
	_ = a.napi.SetNamedProperty(obj, "status", sv)
	release(sv)
	ev, _ := a.num(extStatus)
	_ = a.napi.SetNamedProperty(obj, "extStatus", ev)
	release(ev)
	bv, _ := a.num(batteryStatus)
	_ = a.napi.SetNamedProperty(obj, "batteryStatus", bv)
	release(bv)
	v, err := a.napi.CallMethod(m, "setStatus", obj)
	if err != nil {
		return nil, err
	}
	return a.checkedSet(v)
}

// sendShowInputStatusReq shows or clears a typing hint; fire-and-forget.
func (a *notifyAtom) sendShowInputStatusReq(params json.RawMessage) (any, error) {
	args, err := a.parseArgs(params)
	if err != nil {
		return nil, err
	}
	chatType := a.argInt(args, 0)
	eventType := a.argInt(args, 1)
	if eventType == 0 {
		eventType = 1
	}
	peerUID := a.argString(args, 2)

	m, err := a.msgs()
	if err != nil {
		return nil, err
	}
	ctv, _ := a.num(chatType)
	etv, _ := a.num(eventType)
	puv, _ := a.str(peerUID)
	v, err := a.napi.CallMethod(m, "sendShowInputStatusReq", ctv, etv, puv)
	if err != nil {
		return nil, err
	}
	return a.setReply(v)
}

// setLongNick updates the personal signature.
func (a *notifyAtom) setLongNick(params json.RawMessage) (any, error) {
	args, err := a.parseArgs(params)
	if err != nil {
		return nil, err
	}
	longNick := a.argString(args, 0)

	p, err := a.profileService()
	if err != nil {
		return nil, err
	}
	nv, _ := a.str(longNick)
	v, err := a.napi.CallMethod(p, "setLongNick", nv)
	if err != nil {
		return nil, err
	}
	return a.checkedSet(v)
}

// modifyProfile forwards the changed fields to modifyDesktopMiniProfile. Only
// fields actually set are passed, because modifyDesktopMiniProfile rejects an
// empty longNick; the birthday sub-message uses snake_case string keys.
func (a *notifyAtom) modifyProfile(params json.RawMessage) (any, error) {
	args, err := a.parseArgs(params)
	if err != nil {
		return nil, err
	}
	var in struct {
		Nick     string `json:"nick"`
		LongNick string `json:"longNick"`
		Sex      int    `json:"sex"`
		Birthday struct {
			Year  string `json:"year"`
			Month string `json:"month"`
			Day   string `json:"day"`
		} `json:"birthday"`
	}
	if len(args) > 0 {
		if err := json.Unmarshal(args[0], &in); err != nil {
			return nil, fmt.Errorf("modifyProfile: bad arg: %v", err)
		}
	}

	p, err := a.profileService()
	if err != nil {
		return nil, err
	}
	defer release(p)
	param, err := a.napi.Object()
	if err != nil {
		return nil, err
	}
	defer release(param)
	if in.Nick != "" {
		v, _ := a.str(in.Nick)
		_ = a.napi.SetNamedProperty(param, "nick", v)
		release(v)
	}
	if in.LongNick != "" {
		v, _ := a.str(in.LongNick)
		_ = a.napi.SetNamedProperty(param, "longNick", v)
		release(v)
	}
	if in.Sex != 0 {
		v, _ := a.num(in.Sex)
		_ = a.napi.SetNamedProperty(param, "sex", v)
		release(v)
	}
	if in.Birthday.Year != "" || in.Birthday.Month != "" || in.Birthday.Day != "" {
		bd, _ := a.napi.Object()
		defer release(bd)
		yv, _ := a.str(in.Birthday.Year)
		_ = a.napi.SetNamedProperty(bd, "birthday_year", yv)
		release(yv)
		mv, _ := a.str(in.Birthday.Month)
		_ = a.napi.SetNamedProperty(bd, "birthday_month", mv)
		release(mv)
		dv, _ := a.str(in.Birthday.Day)
		_ = a.napi.SetNamedProperty(bd, "birthday_day", dv)
		release(dv)
		_ = a.napi.SetNamedProperty(param, "birthday", bd)
	}
	v, err := a.napi.CallMethod(p, "modifyDesktopMiniProfile", param)
	if err != nil {
		return nil, err
	}
	return a.checkedSet(v)
}
