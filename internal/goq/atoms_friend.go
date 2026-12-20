package main

// atoms_friend.go — the uid + friend atom family, migrated to goq.
//
// The five uid resolvers answer one string (uid or uin) with the same
// map-shaped service replies goq read. The buddy-service calls answer the
// raw native reply via callAndSer. The two list calls reshape getBuddyListV2
// into flat uid + category arrays, and coreInfo unwraps a JS Map into
// {key, value} pairs because JSON.stringify renders a Map as {}.

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// friendAtom carries the deps the uid + friend atoms share. ser reuses the
// msgAtom helpers (goToJS / jsBool / serValue / hasMethod / callAndSer) so this
// family does not reimplement serialization.
type friendAtom struct {
	napi *Engine
	ser  *msgAtom
	// profileCache is keyed by the comma-joined uid batch and holds the
	// [{key,value}] reply. coreInfo fills it in the background and returns the
	// cached entry, so the slow QQ getter walk never blocks the caller.
	profileCache sync.Map
	// fillInFlight dedups concurrent background fills for the same key, so a
	// repeated command does not pile up goroutines (and napi refs) that leak.
	fillInFlight sync.Map
	// buddyDirtyUntil is a unixnano deadline armed by cache invalidation; list
	// fetches during it force a server pull because QQ fires the change
	// notification before its local list is refreshed.
	buddyDirtyUntil atomic.Int64
	// buddyDirtyGen increments on every invalidation so a pull=false fill that
	// raced an invalidation drops its pre-change result instead of re-caching it.
	buddyDirtyGen atomic.Uint64
	// services caches the session service getters (getBuddyService etc). They
	// are long-lived session objects; a per-call lookup costs submit round-trips
	// that queue when QQ's JS thread is busy. The cached refs are never released
	// (same as the C-held session/msgs refs).
	services sync.Map
	// detailCache holds full profiles filled in the background; detailQueue is
	// a single sequential worker so native calls never pile up on the bridge.
	detailCache    sync.Map
	detailMiss     sync.Map
	detailInFlight sync.Map
	detailQueue    chan detailJob
	detailOnce     sync.Once
	// loginCache holds OIDB login-day counts filled in the background.
	loginCache    sync.Map
	loginMiss     sync.Map
	loginInFlight sync.Map
	loginQueue    chan loginJob
	loginOnce     sync.Once
}

type detailJob struct {
	key    string
	uids   []string
	source int
}

type loginJob struct {
	key  string
	uins []string
}

type detailCacheEntry struct {
	value map[string]any
	exp   int64
}

type loginCacheEntry struct {
	days int32
	exp  int64
}

// fillSem limits concurrent background fills. The bridge is single-slot, so
// unbounded concurrent fills only contend and stall each other; a bounded
// semaphore keeps each fill fast without a global mutex deadlock. It covers
// list/atom fills (groupList, recentMsgs, ...); profile fills use their own
// serialized semaphore below so they cannot starve get_group_list.
var fillSem = make(chan struct{}, 6)

// profileFillSem serializes profile batch fills. Each getCoreAndBaseInfo call
// runs heavy synchronous work on QQ's JS thread, so even a few concurrent
// batches stretch every napi primitive to ~1s and starve list atoms. One at a
// time keeps the bridge responsive; fills start on demand from coreInfo only.
var profileFillSem = make(chan struct{}, 1)

// profileCollectFn caches the __goqCollectProfileEvents JS helper so KSERVER
// profile fills poll it without re-running the Function constructor.
var (
	profileCollectOnce sync.Once
	profileCollectFn   NapiValue
	profileCollectErr  error
)

// friendCacheInvalidate drops the buddyList/coreInfo caches when QQ reports a
// buddy-list change. registerFriend wires it to the friendAtom; the buddy
// listener (atoms_listener.go) calls it from onBuddyListChange so the next
// get_friend_list reflects an added/removed friend.
var friendCacheInvalidate func()

// registerFriend wires the uid + friend family into the action table. boot.go
// calls it once (or the summary wiring does); this file never edits boot.go.
func registerFriend(actions map[string]Action, eng *Engine, ctx *BootCtx) {
	a := &friendAtom{napi: eng, ser: &msgAtom{napi: eng}}
	friendCacheInvalidate = a.invalidateBuddyCaches
	actions["uidFromConverter"] = a.uidFromConverter
	actions["uidFromFriends"] = a.uidFromFriends
	actions["uidFromGroups"] = a.uidFromGroups
	actions["uidFromDetail"] = a.uidFromDetail
	actions["uinFromUid"] = a.uinFromUid
	actions["buddyList"] = a.buddyList
	actions["coreInfo"] = a.coreInfo
	actions["profileDetails"] = a.profileDetails
	actions["loginDays"] = a.loginDays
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

// service looks a session service up once and caches it. QQ rebuilds services
// on relogin, but a full relogin also re-boots goq (fresh friendAtom + empty
// cache), so a per-process cache is safe and avoids the per-call submit round
// trips that queue when QQ's JS thread is busy.
func (a *friendAtom) service(getter string) (NapiValue, error) {
	if v, ok := a.services.Load(getter); ok {
		return v.(NapiValue), nil
	}
	for i := 0; i < 10; i++ {
		s, err := a.sess()
		if err == nil {
			if svc, cerr := a.napi.CallMethod(s, getter); cerr == nil && svc != 0 {
				a.services.Store(getter, svc)
				return svc, nil
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	return 0, fmt.Errorf("%s missing", getter)
}

func (a *friendAtom) buddyService() (NapiValue, error)   { return a.service("getBuddyService") }
func (a *friendAtom) profileService() (NapiValue, error) { return a.service("getProfileService") }
func (a *friendAtom) groupService() (NapiValue, error)   { return a.service("getGroupService") }
func (a *friendAtom) profileLikeService() (NapiValue, error) {
	return a.service("getProfileLikeService")
}
func (a *friendAtom) uixConvertService() (NapiValue, error) { return a.service("getUixConvertService") }

// --- map + array reads ------------------------------------------------------

// mapGet reads one entry from a JS Map the way goq's mapGet did: empty
// string when the map or the key is missing, String(value) otherwise.
func (a *friendAtom) mapGet(m NapiValue, key string) string {
	if m == 0 {
		return ""
	}
	kv, err := a.napi.String(key)
	if err != nil {
		return ""
	}
	defer release(kv)
	// CallMethod's own lookup reports a missing "get" as an error, so the
	// hasMethod guard is redundant (and costs a submit round-trip).
	v, err := a.napi.CallMethod(m, "get", kv)
	if err != nil || v == 0 {
		return ""
	}
	defer release(v)
	// ReadString answers an error/empty for a null/undefined value, so the jsTag
	// null check is redundant (and costs a CallFunction + ReadString).
	s, err := a.napi.ReadString(v)
	if err != nil {
		return ""
	}
	return s
}

// mapToArray flattens a JS Map into [{key, value}] pairs. It drives Array.from
// (which yields [key, value] entries) instead of goq's forEach callback,
// so no JS callback object has to cross the bridge.
func (a *friendAtom) mapToArray(m NapiValue) ([]any, error) {
	diagLog(fmt.Sprintf("mapToArray enter m=%d", uintptr(m)))
	if m == 0 || a.ser.hasMethod(m, "forEach") != nil {
		diagLog("mapToArray early return (m==0 or no forEach)")
		return nil, nil
	}
	diagLog("mapToArray forEach ok")
	g, err := a.napi.GetGlobal()
	if err != nil {
		return nil, err
	}
	defer release(g)
	arrCtor, err := a.napi.GetNamedProperty(g, "Array")
	if err != nil {
		return nil, err
	}
	defer release(arrCtor)
	fromFn, err := a.napi.GetNamedProperty(arrCtor, "from")
	if err != nil {
		return nil, err
	}
	defer release(fromFn)
	r, err := a.napi.CallFunction(arrCtor, fromFn, []NapiValue{m})
	if err != nil {
		return nil, err
	}
	defer release(r)
	// Prefer the profile picker: it keeps baseInfo/vasInfo/commonExt fields
	// that the lightweight __bf_pick helper drops.
	if err := ensureJSQueue(a.napi); err == nil {
		if s, perr := a.jsPickProfileList(r); perr == nil && s != "" {
			var picked []any
			if json.Unmarshal([]byte(s), &picked) == nil {
				return picked, nil
			}
		}
	}
	// Fall back to __bf_pick when the profile picker is unavailable.
	if s, perr := a.jsPick(r); perr == nil && s != "" {
		var picked []any
		if json.Unmarshal([]byte(s), &picked) == nil {
			return picked, nil
		}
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

// jsPick runs the C shell's __bf_pick (field-extract + serialize in JS) over v.
func (a *friendAtom) jsPick(v NapiValue) (string, error) {
	g, err := a.napi.GetGlobal()
	if err != nil {
		return "", err
	}
	defer release(g)
	pick, err := a.napi.GetNamedProperty(g, "__bf_pick")
	if err != nil || pick == 0 {
		return "", fmt.Errorf("__bf_pick missing")
	}
	defer release(pick)
	r, err := a.napi.CallFunction(pick, pick, []NapiValue{v})
	if err != nil {
		return "", err
	}
	defer release(r)
	return a.napi.ReadString(r)
}

// jsPickProfileList runs the JS profile picker over the [key,value] array.
func (a *friendAtom) jsPickProfileList(v NapiValue) (string, error) {
	g, err := a.napi.GetGlobal()
	if err != nil {
		return "", err
	}
	defer release(g)
	fn, err := a.napi.GetNamedProperty(g, "__goqPickProfileList")
	if err != nil || fn == 0 || isNullishValue(a.napi, fn) {
		release(fn)
		return "", fmt.Errorf("__goqPickProfileList missing")
	}
	return callJSString(a.napi, fn, v)
}

// jsPickProfileOne serializes one native profile object through the JS picker.
func (a *friendAtom) jsPickProfileOne(v NapiValue) (map[string]any, error) {
	if err := ensureJSQueue(a.napi); err != nil {
		return nil, err
	}
	g, err := a.napi.GetGlobal()
	if err != nil {
		return nil, err
	}
	defer release(g)
	fn, err := a.napi.GetNamedProperty(g, "__goqPickProfileOne")
	if err != nil || fn == 0 || isNullishValue(a.napi, fn) {
		release(fn)
		return nil, fmt.Errorf("__goqPickProfileOne missing")
	}
	s, err := callJSString(a.napi, fn, v)
	if err != nil || s == "" {
		return nil, fmt.Errorf("profile picker empty")
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(s), &out); err != nil {
		return nil, err
	}
	return out, nil
}

// jsPickBuddy runs the JS buddy-list picker, falling back to __bf_pickBuddy.
func (a *friendAtom) jsPickBuddy(v NapiValue) (string, error) {
	g, err := a.napi.GetGlobal()
	if err != nil {
		diagLog(fmt.Sprintf("jsPickBuddy GetGlobal err=%v", err))
		return "", err
	}
	defer release(g)
	if err := ensureJSQueue(a.napi); err == nil {
		if full, ferr := a.napi.GetNamedProperty(g, "__goqPickBuddyFull"); ferr == nil && full != 0 && !isNullishValue(a.napi, full) {
			s, serr := callJSString(a.napi, full, v)
			release(full)
			if serr == nil && s != "" {
				return s, nil
			}
		} else {
			release(full)
		}
	}
	pick, err := a.napi.GetNamedProperty(g, "__bf_pickBuddy")
	if err != nil || pick == 0 {
		diagLog(fmt.Sprintf("jsPickBuddy __bf_pickBuddy missing err=%v", err))
		return "", fmt.Errorf("__bf_pickBuddy missing")
	}
	defer release(pick)
	r, err := a.napi.CallFunction(pick, pick, []NapiValue{v})
	if err != nil {
		diagLog(fmt.Sprintf("jsPickBuddy call err=%v", err))
		return "", err
	}
	defer release(r)
	s, err := a.napi.ReadString(r)
	if err != nil {
		diagLog(fmt.Sprintf("jsPickBuddy ReadString err=%v", err))
		return "", err
	}
	diagLog(fmt.Sprintf("jsPickBuddy ok len=%d head=%s", len(s), truncateRunes(s, 120)))
	return s, nil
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
	release(pv)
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
	out := a.strArray(pv)
	release(pv)
	return out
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
	release(lv)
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
		release(ev)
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
		promise := r
		r, err = a.napi.AwaitPromise(promise)
		release(promise)
		if err != nil {
			return "", err
		}
	}
	defer release(r)
	m := r
	if prop != "" {
		m, err = a.napi.GetNamedProperty(r, prop)
		if err != nil {
			return "", nil
		}
		defer release(m)
	}
	return a.mapGet(m, key), nil
}

// asyncString serves a string answer through the cache+background-fill pattern:
// a cache hit returns immediately, a miss starts one deduped background fill and
// returns "" (the caller treats "" as "not resolved yet"). The fill stores the
// first non-empty result.
func (a *friendAtom) asyncString(key string, fill func() string) string {
	if v, ok := a.profileCache.Load(key); ok {
		s, _ := v.(string)
		return s
	}
	if _, loaded := a.fillInFlight.LoadOrStore(key, true); !loaded {
		go func() {
			fillSem <- struct{}{}
			defer func() { <-fillSem }()
			defer a.fillInFlight.Delete(key)
			if s := fill(); s != "" {
				a.profileCache.Store(key, s)
			}
		}()
	}
	return ""
}

func (a *friendAtom) uidFromConverter(params json.RawMessage) (any, error) {
	args, _ := parseArgs(params)
	uin := argString(args, 0)
	return a.asyncString("uidConv:"+uin, func() string {
		c, err := a.uixConvertService()
		if err != nil {
			return ""
		}
		s, _ := a.resolveUid(c, "getUid", uin, "uidInfo", "")
		return s
	}), nil
}

func (a *friendAtom) uidFromFriends(params json.RawMessage) (any, error) {
	args, _ := parseArgs(params)
	uin := argString(args, 0)
	return a.asyncString("uidFriends:"+uin, func() string {
		p, err := a.profileService()
		if err != nil {
			return ""
		}
		s, _ := a.resolveUid(p, "getUidByUin", uin, "", "FriendsServiceImpl")
		return s
	}), nil
}

func (a *friendAtom) uidFromGroups(params json.RawMessage) (any, error) {
	args, _ := parseArgs(params)
	uin := argString(args, 0)
	return a.asyncString("uidGroups:"+uin, func() string {
		g, err := a.groupService()
		if err != nil {
			return ""
		}
		s, _ := a.resolveUid(g, "getUidByUins", uin, "uids", "")
		return s
	}), nil
}

// uidFromDetail reads d.detail.uid directly (a plain string, not a Map).
func (a *friendAtom) uidFromDetail(params json.RawMessage) (any, error) {
	args, _ := parseArgs(params)
	uin := argString(args, 0)
	return a.asyncString("uidDetail:"+uin, func() string {
		p, err := a.profileService()
		if err != nil {
			return ""
		}
		uv, err := a.napi.String(uin)
		if err != nil {
			return ""
		}
		r, err := a.napi.CallMethod(p, "getUserDetailInfoByUin", uv)
		if err != nil {
			return ""
		}
		if a.ser.isPromise(r) {
			promise := r
			r, err = a.napi.AwaitPromise(promise)
			release(promise)
			if err != nil {
				return ""
			}
		}
		defer release(r)
		return a.ser.readStringField(a.objField(r, "detail"), "uid")
	}), nil
}

func (a *friendAtom) uinFromUid(params json.RawMessage) (any, error) {
	args, _ := parseArgs(params)
	uid := argString(args, 0)
	// Resolve synchronously. This used to go through asyncString, which
	// answers "" on a cache miss and fills in the background; ResolveUin took
	// that empty string as "no account number", so the first get_friend_list
	// after boot reported user_id 0 for every uid not already warm. One bridge
	// round-trip per uid is fine (the converter answers from its own cache).
	key := "uin:" + uid
	if v, ok := a.profileCache.Load(key); ok {
		if s, _ := v.(string); s != "" {
			return s, nil
		}
	}
	c, err := a.uixConvertService()
	if err != nil {
		return "", nil
	}
	arr, err := a.ser.goToJS([]string{uid})
	if err != nil {
		return "", nil
	}
	r, err := a.napi.CallMethod(c, "getUin", arr)
	if err != nil {
		return "", nil
	}
	if a.ser.isPromise(r) {
		promise := r
		r, err = a.napi.AwaitPromise(promise)
		release(promise)
		if err != nil {
			return "", nil
		}
	}
	m, err := a.napi.GetNamedProperty(r, "uinInfo")
	if err != nil {
		m, err = a.napi.GetNamedProperty(r, "uidInfo")
		if err != nil {
			release(r)
			return "", nil
		}
	}
	release(r)
	s := a.mapGet(m, uid)
	release(m)
	if s != "" {
		a.profileCache.Store(key, s)
	}
	return s, nil
}

// --- buddy list -------------------------------------------------------------

// reshapeBuddyList turns a getBuddyListV2 reply into goq's shape. flat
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
	// Fast path: __bf_pickBuddy extracts only result/errMsg/categories in one JS
	// pass (no 128 cap, no whole-object serialization).
	if s, err := a.jsPickBuddy(v); err == nil && s != "" {
		var raw struct {
			Result     int    `json:"result"`
			ErrMsg     string `json:"errMsg"`
			Categories []struct {
				ID          any      `json:"id"`
				Name        string   `json:"name"`
				Count       int      `json:"count"`
				SortID      any      `json:"sortId"`
				OnlineCount int      `json:"onlineCount"`
				Uids        []string `json:"uids"`
			} `json:"categories"`
		}
		if json.Unmarshal([]byte(s), &raw) == nil {
			out["result"] = raw.Result
			out["errMsg"] = raw.ErrMsg
			var flatUids []any
			cats := make([]any, 0, len(raw.Categories))
			for _, c := range raw.Categories {
				uids := c.Uids
				cat := map[string]any{"id": c.ID, "name": c.Name, "sortId": c.SortID, "onlineCount": c.OnlineCount}
				count := c.Count
				if count == 0 {
					count = len(uids)
				}
				cat["count"] = count
				if flat {
					// Keep uids per category so the host can map names and ids.
					cat["uids"] = uids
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
	}
	// Fallback: __bf_ser (128 cap) when __bf_pickBuddy is not yet defined.
	if s, err := a.ser.jsStringify(v); err == nil && s != "" && s != "{}" {
		var raw map[string]any
		if json.Unmarshal([]byte(s), &raw) == nil {
			if r, ok := raw["result"].(float64); ok {
				out["result"] = int(r)
			}
			if em, ok := raw["errMsg"].(string); ok {
				out["errMsg"] = em
			}
			if data, ok := raw["data"].([]any); ok {
				var flatUids []any
				cats := make([]any, 0, len(data))
				for _, dc := range data {
					cm, _ := dc.(map[string]any)
					if cm == nil {
						continue
					}
					uids := anyStrings(cm["buddyUids"])
					cat := map[string]any{"id": cm["categoryId"], "name": strOf(cm["categroyName"])}
					if flat {
						cat["count"] = len(uids)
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
			}
			return out
		}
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

// anyStrings converts a JSON-decoded array into []string, and strOf coerces one
// decoded value to its string form for the reshaped reply.
func anyStrings(v any) []string {
	arr, _ := v.([]any)
	out := make([]string, 0, len(arr))
	for _, e := range arr {
		out = append(out, strOf(e))
	}
	return out
}

func strOf(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	if f, ok := v.(float64); ok {
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	return ""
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
	key := fmt.Sprintf("buddy:%v:%d", pull, reqType)
	fill := a.listFill(pull, func(p bool) (any, bool) { return a.buddyListSync(p, reqType) })
	if v := asyncCache(&a.profileCache, &a.fillInFlight, key, fill); v != nil {
		return v, nil
	}
	return map[string]any{"result": -1, "errMsg": "", "categories": []any{}, "buddyUids": []any{}}, nil
}

func (a *friendAtom) buddyListSync(pull bool, reqType int) (any, bool) {
	diagLog(fmt.Sprintf("buddyListSync start pull=%v", pull))
	b, err := a.buddyService()
	if err != nil {
		diagLog(fmt.Sprintf("buddyListSync buddyService err=%v", err))
		return nil, false
	}
	zero, err := a.napi.String("0")
	if err != nil {
		return nil, false
	}
	defer release(zero)
	pullV, err := a.ser.jsBool(pull)
	if err != nil {
		return nil, false
	}
	defer release(pullV)
	rtV, err := a.napi.Int32(int32(reqType))
	if err != nil {
		return nil, false
	}
	defer release(rtV)

	// NOTE: the temporary onBuddyListChange listener is registered inside
	// buddyListFromEvent (the Linux fallback path) instead of here. Registering
	// it before getBuddyListV2 made the Windows Promise path call
	// addKernelBuddyListener first, which left the buddy service in a state
	// where getBuddyListV2 threw "Cannot convert undefined or null to object"
	// and returned undefined — the empty friend list regression. Windows
	// delivers the list on the getBuddyListV2 Promise, so it never needs the
	// listener; Linux only needs it when the Promise fails to settle.

	r, err := a.napi.CallMethod(b, "getBuddyListV2", zero, pullV, rtV)
	if err != nil {
		diagLog(fmt.Sprintf("buddyListSync getBuddyListV2 err=%v", err))
		return nil, false
	}
	// getBuddyListV2 can answer undefined (not a Promise) while the kernel
	// buddy service is still warming up — reshaped, that becomes an empty list
	// that asyncCache would store and then serve forever. Treat a nullish/empty
	// reply as "not ready": return nil so the fill does not cache it and the
	// next get_friend_list retries.
	if isNullishValue(a.napi, r) {
		release(r)
		diagLog("buddyListSync getBuddyListV2 returned nullish, retrying later")
		return nil, false
	}
	if !a.ser.isPromise(r) {
		out := a.reshapeBuddyList(r, true)
		release(r)
		n := len(out["buddyUids"].([]any))
		if res, _ := out["result"].(int); res != 0 && n == 0 {
			diagLog(fmt.Sprintf("buddyListSync sync empty result=%d uids=%d, retrying later", res, n))
			return nil, false
		}
		diagLog(fmt.Sprintf("buddyListSync sync uids=%d", n))
		return out, false
	}
	promise := r
	r, err = a.napi.AwaitPromise(promise)
	release(promise)
	if err != nil {
		diagLog(fmt.Sprintf("buddyListSync await err=%v", err))
		if out := a.buddyListFromEvent(b, zero, reqType); out != nil {
			if m, ok := out.(map[string]any); ok {
				diagLog(fmt.Sprintf("buddyListSync listener uids=%d", len(m["buddyUids"].([]any))))
			}
			return out, true
		}
		return nil, false
	}
	out := a.reshapeBuddyList(r, true)
	release(r)
	// Do not prewarm coreInfo here: one fill per 20 friends saturates QQ's JS
	// thread at boot and starves get_group_list. coreInfo starts fills on demand.
	n := len(out["buddyUids"].([]any))
	if res, _ := out["result"].(int); res != 0 && n == 0 {
		diagLog(fmt.Sprintf("buddyListSync done empty result=%d uids=%d, retrying later", res, n))
		return nil, false
	}
	diagLog(fmt.Sprintf("buddyListSync done uids=%d", n))
	return out, false
}

// installBuddyListener registers a one-shot onBuddyListChange listener that
// queues the callback args as live JS objects. remove removes the listener; the
// caller owns and releases the returned listener ref.
func (a *friendAtom) installBuddyListener(b NapiValue) (NapiValue, func()) {
	if err := ensureJSQueue(a.napi); err != nil {
		return 0, nil
	}
	listener, err := makeJSListenerObj(a.napi, "onBuddyListChange")
	if err != nil || listener == 0 {
		release(listener)
		return 0, nil
	}
	lidV, err := a.napi.CallMethod(b, "addKernelBuddyListener", listener)
	if err != nil || lidV == 0 {
		release(lidV)
		release(listener)
		return 0, nil
	}
	lidStr := ""
	if s, serr := a.napi.ReadString(lidV); serr == nil {
		lidStr = s
	}
	lidNum, _ := a.napi.ReadInt32(lidV)
	release(lidV)
	clearJSObjectQueue(a.napi)
	return listener, func() {
		var arg NapiValue
		var e error
		if lidStr != "" {
			arg, e = a.napi.String(lidStr)
		} else {
			arg, e = a.napi.Int32(lidNum)
		}
		if e == nil {
			r, _ := a.napi.CallMethod(b, "removeKernelBuddyListener", arg)
			release(arg)
			release(r)
		}
	}
}

// buddyListFromEvent forces a server pull and collects the full list from the
// onBuddyListChange callback (the Linux delivery path), then reshapes it.
func (a *friendAtom) buddyListFromEvent(b, zero NapiValue, reqType int) any {
	// Register the onBuddyListChange listener here (the Linux fallback path),
	// not in buddyListSync: on Windows the Promise settles normally and must
	// not be disturbed by addKernelBuddyListener before getBuddyListV2.
	listener, remove := a.installBuddyListener(b)
	if remove != nil {
		defer remove()
	}
	if listener != 0 {
		defer release(listener)
	}
	trueV, err := a.ser.jsBool(true)
	if err != nil {
		return nil
	}
	defer release(trueV)
	rtV, err := a.napi.Int32(int32(reqType))
	if err != nil {
		return nil
	}
	defer release(rtV)
	r, cerr := a.napi.CallMethod(b, "getBuddyListV2", zero, trueV, rtV)
	if cerr != nil {
		release(r)
		diagLog(fmt.Sprintf("buddyListFromEvent getBuddyListV2(true) err=%v", cerr))
		return nil
	}
	release(r) // the Promise never settles here; the list arrives on the callback
	deadline := time.Now().Add(buddyListenerWait)
	for time.Now().Before(deadline) {
		method, args, releaseArgs, ok := popJSObjectEvent(a.napi)
		if !ok {
			time.Sleep(80 * time.Millisecond)
			continue
		}
		if method == "onBuddyListChange" && len(args) > 0 {
			out := a.buddyListFromPickArg(args[0])
			releaseArgs()
			if out != nil {
				return out
			}
			continue
		}
		releaseArgs()
	}
	diagLog("buddyListFromEvent timeout no onBuddyListChange")
	return nil
}

// buddyListFromPickArg serializes the onBuddyListChange arg through the compact
// JS picker (the raw list is too large to cross the bridge) and reshapes it.
func (a *friendAtom) buddyListFromPickArg(v NapiValue) any {
	g, err := a.napi.GetGlobal()
	if err != nil {
		return nil
	}
	defer release(g)
	fn, err := a.napi.GetNamedProperty(g, "__goqPickBuddyList")
	if err != nil || fn == 0 || isNullishValue(a.napi, fn) {
		release(fn)
		return nil
	}
	defer release(fn)
	s, err := callJSString(a.napi, fn, v)
	if err != nil || s == "" {
		return nil
	}
	var raw struct {
		Result     int      `json:"result"`
		ErrMsg     string   `json:"errMsg"`
		BuddyUids  []string `json:"buddyUids"`
		Categories []struct {
			ID          any      `json:"id"`
			Name        string   `json:"name"`
			Count       int      `json:"count"`
			SortID      any      `json:"sortId"`
			OnlineCount int      `json:"onlineCount"`
			Uids        []string `json:"uids"`
		} `json:"categories"`
	}
	if json.Unmarshal([]byte(s), &raw) != nil {
		return nil
	}
	if len(raw.Categories) == 0 && len(raw.BuddyUids) == 0 {
		return nil
	}
	out := map[string]any{"result": raw.Result, "errMsg": raw.ErrMsg, "categories": []any{}}
	var flatUids []any
	cats := make([]any, 0, len(raw.Categories))
	for _, c := range raw.Categories {
		count := c.Count
		if count == 0 {
			count = len(c.Uids)
		}
		cat := map[string]any{"id": c.ID, "name": c.Name, "sortId": c.SortID, "onlineCount": c.OnlineCount, "count": count, "uids": c.Uids}
		cats = append(cats, cat)
		for _, u := range c.Uids {
			flatUids = append(flatUids, u)
		}
	}
	out["categories"] = cats
	out["buddyUids"] = flatUids
	return out
}

func (a *friendAtom) friendsWithCategory(params json.RawMessage) (any, error) {
	args, _ := parseArgs(params)
	pull := argBool(args, 0)
	key := fmt.Sprintf("friendsCat:%v", pull)
	fill := a.listFill(pull, func(p bool) (any, bool) { return a.friendsCatSync(p) })
	if v := asyncCache(&a.profileCache, &a.fillInFlight, key, fill); v != nil {
		return v, nil
	}
	return map[string]any{"categories": []any{}}, nil
}

func (a *friendAtom) friendsCatSync(pull bool) (any, bool) {
	b, err := a.buddyService()
	if err != nil {
		return nil, false
	}
	zero, err := a.napi.String("0")
	if err != nil {
		return nil, false
	}
	pullV, err := a.ser.jsBool(pull)
	if err != nil {
		return nil, false
	}
	rtV, err := a.napi.Int32(0)
	if err != nil {
		return nil, false
	}
	r, err := a.napi.CallMethod(b, "getBuddyListV2", zero, pullV, rtV)
	if err != nil {
		return nil, false
	}
	if a.ser.isPromise(r) {
		promise := r
		r, err = a.napi.AwaitPromise(promise)
		release(promise)
		if err != nil {
			return nil, false
		}
	}
	out := a.reshapeBuddyList(r, false)
	release(r)
	return out, false
}

// --- profile ----------------------------------------------------------------

// buddyListenerWait bounds how long the onBuddyListChange fallback polls for
// the callback after the getBuddyListV2 Promise fails to settle.
const buddyListenerWait = 4 * time.Second

// coreInfoWait bounds how long coreInfo blocks for its background fill before
// answering empty. The fill's getter walk takes seconds; the wait lets the first
// caller get real nicknames instead of a placeholder, without hanging dispatch.
const coreInfoWait = 12 * time.Second

func (a *friendAtom) coreInfo(params json.RawMessage) (any, error) {
	args, _ := parseArgs(params)
	uids := argStrings(args, 0)
	key := strings.Join(uids, ",")
	if v, ok := a.profileCache.Load(key); ok {
		return v.([]any), nil
	}
	a.startProfileFill(key, uids)
	// Wait for the fill to finish so the first caller (get_friend_list) sees
	// real nick/remark instead of an empty reply. A fill that failed stores no
	// cache entry and is no longer in flight, so the wait ends early rather than
	// burning the whole deadline.
	deadline := time.Now().Add(coreInfoWait)
	for {
		if v, ok := a.profileCache.Load(key); ok {
			return v.([]any), nil
		}
		if _, inFlight := a.fillInFlight.Load(key); !inFlight {
			return []any{}, nil
		}
		if time.Now().After(deadline) {
			return []any{}, nil
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// startProfileFill begins one deduped background coreInfo fill for the given uid
// batch. coreInfo blocks on it and starts fills on demand.
func (a *friendAtom) startProfileFill(key string, uids []string) {
	if _, loaded := a.fillInFlight.LoadOrStore(key, true); !loaded {
		go func() {
			diagLog(fmt.Sprintf("profileFill waiting sem n=%d", len(uids)))
			t0 := time.Now()
			profileFillSem <- struct{}{}
			diagLog(fmt.Sprintf("profileFill got sem n=%d waited=%v", len(uids), time.Since(t0)))
			defer func() { <-profileFillSem }()
			defer a.fillInFlight.Delete(key)
			a.fillProfile(key, uids)
			diagLog(fmt.Sprintf("profileFill done key=%s", key))
		}()
	}
}

// buddyDirtyWindow bounds how long a list fetch after an invalidation forces a
// server pull. QQ notifies the change before its local list catches up, so a
// local pull during this window can return the pre-change list.
const buddyDirtyWindow = 30 * time.Second

// markBuddyDirty arms the forced-pull window; call it before clearing caches so
// a fill racing the invalidation is still caught by the generation check.
func (a *friendAtom) markBuddyDirty(now time.Time) {
	a.buddyDirtyUntil.Store(now.Add(buddyDirtyWindow).UnixNano())
	a.buddyDirtyGen.Add(1)
}

// effectivePull keeps an explicit pull=true and upgrades pull=false to a server
// pull while the post-invalidation window is open.
func (a *friendAtom) effectivePull(requested bool, now time.Time) bool {
	return requested || now.UnixNano() < a.buddyDirtyUntil.Load()
}

// listFill builds the asyncCache fill closure for a buddy list read. The
// effective pull is chosen when the fill actually runs, and a pull=false result
// that raced an invalidation is dropped so it cannot re-cache stale data. A
// forced result (listener path) is fresh and always kept.
func (a *friendAtom) listFill(requested bool, sync func(bool) (any, bool)) func() any {
	return func() any {
		pull := a.effectivePull(requested, time.Now())
		gen := a.buddyDirtyGen.Load()
		out, forced := sync(pull)
		if !pull && !forced && a.buddyDirtyGen.Load() != gen {
			return nil
		}
		return out
	}
}

// invalidateBuddyCaches drops the buddyList, category and coreInfo entries so
// the next get_friend_list re-fetches after a buddy add/delete.
func (a *friendAtom) invalidateBuddyCaches() {
	a.markBuddyDirty(time.Now())
	a.profileCache.Range(func(k, _ any) bool {
		key, _ := k.(string)
		if strings.HasPrefix(key, "buddy:") || strings.HasPrefix(key, "friendsCat:") || strings.HasPrefix(key, "u_") {
			a.profileCache.Delete(k)
		}
		return true
	})
}

// invalidateFriendUid drops caches whose coreInfo batch contains uid, plus the
// buddy/category lists, so get_friend_list sees a new remark immediately.
func (a *friendAtom) invalidateFriendUid(uid string) {
	if uid == "" {
		return
	}
	a.markBuddyDirty(time.Now())
	a.profileCache.Range(func(k, _ any) bool {
		key, _ := k.(string)
		if strings.HasPrefix(key, "buddy:") || strings.HasPrefix(key, "friendsCat:") {
			a.profileCache.Delete(k)
			return true
		}
		if strings.HasPrefix(key, "u_") {
			for _, part := range strings.Split(key, ",") {
				if part == uid {
					a.profileCache.Delete(k)
					break
				}
			}
		}
		return true
	})
}

func (a *friendAtom) fillProfile(key string, uids []string) {
	diagLog(fmt.Sprintf("fillProfile start key=%s n=%d", key, len(uids)))
	p, err := a.profileService()
	if err != nil {
		diagLog(fmt.Sprintf("fillProfile profileService err=%v", err))
		return
	}
	store, err := a.napi.String("nodeStore")
	if err != nil {
		return
	}
	defer release(store)
	arr, err := a.ser.goToJS(uids)
	if err != nil {
		diagLog(fmt.Sprintf("fillProfile goToJS err=%v", err))
		return
	}
	defer release(arr)
	r, err := a.napi.CallMethod(p, "getCoreAndBaseInfo", store, arr)
	if err != nil {
		diagLog(fmt.Sprintf("fillProfile getCoreAndBaseInfo err=%v", err))
		return
	}
	if a.ser.isPromise(r) {
		promise := r
		r, err = a.napi.AwaitPromise(promise)
		release(promise)
		if err != nil {
			diagLog(fmt.Sprintf("fillProfile await err=%v", err))
			return
		}
	}
	out, err := a.mapToArray(r)
	release(r)
	if err != nil {
		diagLog(fmt.Sprintf("fillProfile mapToArray err=%v", err))
	}
	if len(out) > 0 {
		if b, jerr := json.Marshal(out[0]); jerr == nil {
			diagLog(fmt.Sprintf("fillProfile out[0]=%s", string(b)))
		}
	}
	if out == nil {
		out = []any{}
	}
	a.profileCache.Store(key, out)
	diagLog(fmt.Sprintf("fillProfile done n=%d", len(out)))
}

func (a *friendAtom) strangerProfile(params json.RawMessage) (any, error) {
	args, _ := parseArgs(params)
	key := "stranger:" + argString(args, 0)
	if v := asyncCache(&a.profileCache, &a.fillInFlight, key, func() any { return a.strangerProfileSync(args) }); v != nil {
		return v, nil
	}
	return map[string]any{}, nil
}

// hashKey builds a short stable property key for pending native fills.
func hashKey(prefix string, parts ...string) string {
	h := fnv.New64a()
	for _, p := range parts {
		_, _ = h.Write([]byte(p))
		_, _ = h.Write([]byte{0})
	}
	return fmt.Sprintf("%s%x", prefix, h.Sum64())
}

// readGlobalMapString reads a string value from globalThis[mapName][key].
func readGlobalMapString(eng *Engine, mapName, key string) string {
	g, err := eng.GetGlobal()
	if err != nil || g == 0 {
		release(g)
		return ""
	}
	defer release(g)
	m, err := eng.GetNamedProperty(g, mapName)
	if err != nil || m == 0 || isNullishValue(eng, m) {
		release(m)
		return ""
	}
	defer release(m)
	v, err := eng.GetNamedProperty(m, key)
	if err != nil || v == 0 {
		release(v)
		return ""
	}
	defer release(v)
	if isNullishValue(eng, v) {
		return ""
	}
	s, err := eng.ReadString(v)
	if err != nil {
		return ""
	}
	return s
}

const (
	detailFillBudget        = 3 * time.Second
	kserverDetailFillBudget = 8 * time.Second
	kserverDetailChunk      = 5
	detailMissTTL           = 60 * time.Second
	detailTTL               = 30 * time.Minute
	loginFillBudget         = 3 * time.Second
	loginMissTTL            = 60 * time.Second
	loginTTL                = 30 * time.Minute
	loginSSOTimeout         = 8 * time.Second
)

// profileDetails returns cached full profiles and schedules missing uids for a
// single background worker; the hot path never waits on native promises.
func (a *friendAtom) profileDetails(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	uids := argStrings(args, 0)
	source := argInt(args, 1)
	out := make([]any, 0, len(uids))
	missing := make([]string, 0)
	now := time.Now().Unix()
	for _, uid := range uids {
		if uid == "" {
			continue
		}
		if v, ok := a.detailCache.Load(uid); ok {
			if ent, ok := v.(detailCacheEntry); ok && now < ent.exp {
				out = append(out, map[string]any{"key": uid, "value": ent.value})
				continue
			}
			a.detailCache.Delete(uid)
		}
		missing = append(missing, uid)
	}
	if len(missing) > 0 && a.napi != nil {
		a.enqueueDetail(missing, source)
	}
	return out, nil
}

func (a *friendAtom) enqueueDetail(uids []string, source int) {
	parts := make([]string, 0, len(uids)+1)
	parts = append(parts, strconv.Itoa(source))
	parts = append(parts, uids...)
	key := hashKey("d", parts...)
	if exp, ok := a.detailMiss.Load(key); ok {
		if t, ok := exp.(int64); ok && time.Now().Unix() < t {
			return
		}
	}
	if _, loaded := a.detailInFlight.LoadOrStore(key, true); loaded {
		return
	}
	a.detailOnce.Do(func() {
		a.detailQueue = make(chan detailJob, 256)
		go a.detailLoop()
		go a.detailLoop()
	})
	select {
	case a.detailQueue <- detailJob{key: key, uids: uids, source: source}:
	default:
		a.detailInFlight.Delete(key)
	}
}

func (a *friendAtom) detailLoop() {
	for job := range a.detailQueue {
		a.runDetailJob(job)
	}
}

func (a *friendAtom) markDetailMiss(key string) {
	a.detailMiss.Store(key, time.Now().Add(detailMissTTL).Unix())
	diagLog(fmt.Sprintf("profileDetails miss key=%s", key))
}

func (a *friendAtom) runDetailJob(job detailJob) {
	defer a.detailInFlight.Delete(job.key)
	if a.napi == nil {
		a.markDetailMiss(job.key)
		return
	}
	p, err := a.profileService()
	if err != nil {
		a.markDetailMiss(job.key)
		return
	}
	// profileService is a cached pinned ref; never release it.
	if err := ensureJSQueue(a.napi); err != nil {
		a.markDetailMiss(job.key)
		return
	}
	g, err := a.napi.GetGlobal()
	if err != nil {
		a.markDetailMiss(job.key)
		return
	}
	fn, err := a.napi.GetNamedProperty(g, "__goqRequestDetail")
	if err != nil || fn == 0 || isNullishValue(a.napi, fn) {
		release(fn)
		release(g)
		a.markDetailMiss(job.key)
		return
	}
	uidsV, err := a.ser.goToJS(job.uids)
	if err != nil {
		release(fn)
		release(g)
		a.markDetailMiss(job.key)
		return
	}
	srcV, err := a.napi.Int32(int32(job.source))
	if err != nil {
		release(uidsV)
		release(fn)
		release(g)
		a.markDetailMiss(job.key)
		return
	}
	keyV, err := a.napi.String(job.key)
	if err != nil {
		release(uidsV)
		release(srcV)
		release(fn)
		release(g)
		a.markDetailMiss(job.key)
		return
	}
	res, cerr := a.napi.CallFunction(g, fn, []NapiValue{p, uidsV, srcV, keyV})
	release(res)
	release(uidsV)
	release(srcV)
	release(keyV)
	release(fn)
	release(g)
	if cerr != nil {
		diagLog(fmt.Sprintf("profileDetails request err=%v", cerr))
		a.markDetailMiss(job.key)
		return
	}
	if job.source == 1 {
		a.runDetailServer(job)
		return
	}
	deadline := time.Now().Add(detailFillBudget)
	for time.Now().Before(deadline) {
		if es := readGlobalMapString(a.napi, "__goqDetailErr", job.key); es != "" {
			diagLog(fmt.Sprintf("profileDetails js err=%s", truncateRunes(es, 160)))
			a.markDetailMiss(job.key)
			return
		}
		if rs := readGlobalMapString(a.napi, "__goqDetailRes", job.key); rs != "" {
			var parsed map[string]any
			if json.Unmarshal([]byte(rs), &parsed) == nil {
				exp := time.Now().Add(detailTTL).Unix()
				seen := make(map[string]bool, len(parsed))
				stored := 0
				for uid, v := range parsed {
					if m, ok := v.(map[string]any); ok && len(m) > 0 {
						a.detailCache.Store(uid, detailCacheEntry{value: m, exp: exp})
						seen[uid] = true
						stored++
					}
				}
				if stored > 0 {
					var missing []string
					for _, uid := range job.uids {
						if !seen[uid] {
							missing = append(missing, uid)
						}
					}
					if len(missing) > 0 {
						if job.source == 0 {
							// Local store answered only part of the batch; ask the
							// server source for the rest in small chunks so each
							// server fetch settles within one fill budget.
							for start := 0; start < len(missing); start += kserverDetailChunk {
								end := start + kserverDetailChunk
								if end > len(missing) {
									end = len(missing)
								}
								a.enqueueDetail(missing[start:end], 1)
							}
						} else {
							mkeyParts := append([]string{"1"}, missing...)
							a.detailMiss.Store(hashKey("d", mkeyParts...), time.Now().Add(detailMissTTL).Unix())
						}
					}
					diagLog(fmt.Sprintf("profileDetails stored=%d missing=%d source=%d", stored, len(missing), job.source))
					return
				}
			}
			a.markDetailMiss(job.key)
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	a.markDetailMiss(job.key)
}

// collectDetailEvents snapshots the KSERVER profile events the JS listener
// queued for this job, returning matched {uid: profile} JSON or "" when none.
func (a *friendAtom) collectDetailEvents(key string) (string, error) {
	profileCollectOnce.Do(func() {
		if err := ensureJSQueue(a.napi); err != nil {
			profileCollectErr = err
			return
		}
		g, err := a.napi.GetGlobal()
		if err != nil {
			profileCollectErr = err
			return
		}
		defer release(g)
		fn, err := a.napi.GetNamedProperty(g, "__goqCollectProfileEvents")
		if err != nil || fn == 0 || isNullishValue(a.napi, fn) {
			release(fn)
			profileCollectErr = fmt.Errorf("__goqCollectProfileEvents missing")
			return
		}
		protectRef(fn)
		profileCollectFn = fn
	})
	if profileCollectErr != nil {
		return "", profileCollectErr
	}
	keyV, err := a.napi.String(key)
	if err != nil {
		return "", err
	}
	defer release(keyV)
	return callJSString(a.napi, profileCollectFn, keyV)
}

// runDetailServer collects KSERVER profiles from onUserDetailInfoChanged events;
// the server source delivers data via the profile listener, not the promise.
func (a *friendAtom) runDetailServer(job detailJob) {
	exp := time.Now().Add(detailTTL).Unix()
	seen := make(map[string]bool, len(job.uids))
	deadline := time.Now().Add(kserverDetailFillBudget)
	for time.Now().Before(deadline) {
		s, err := a.collectDetailEvents(job.key)
		if err == nil && s != "" {
			var parsed map[string]any
			if json.Unmarshal([]byte(s), &parsed) == nil {
				for uid, v := range parsed {
					if m, ok := v.(map[string]any); ok && len(m) > 0 {
						a.detailCache.Store(uid, detailCacheEntry{value: m, exp: exp})
						seen[uid] = true
					}
				}
			}
		}
		if len(seen) >= len(job.uids) {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	missing := 0
	for _, uid := range job.uids {
		if !seen[uid] {
			missing++
		}
	}
	fired := readGlobalMapString(a.napi, "__goqProfileFired", job.key)
	diagLog(fmt.Sprintf("profileDetails stored=%d missing=%d source=%d fired=%s", len(seen), missing, job.source, truncateRunes(fired, 60)))
	if len(seen) == 0 {
		a.markDetailMiss(job.key)
	}
}

// msgService resolves the live message service for raw SSO requests.
func (a *friendAtom) msgService() (NapiValue, error) {
	if s, err := a.sess(); err == nil && s != 0 {
		if m, merr := a.napi.CallMethod(s, "getMsgService"); merr == nil && m != 0 {
			switch a.ser.jsTag(m) {
			case "[object Null]", "[object Undefined]":
				release(m)
			default:
				return m, nil
			}
		}
	}
	if m, err := a.napi.LiveMsgs(); err == nil && m != 0 {
		return m, nil
	}
	return 0, fmt.Errorf("msg service unavailable")
}

// loginDaysJSON finds the embedded JSON string in either a raw reply or an OIDB envelope.
func loginDaysJSON(raw []byte) string {
	var walk func(map[uint64]any, int) string
	walk = func(m map[uint64]any, depth int) string {
		if depth > 3 {
			return ""
		}
		for _, v := range m {
			if b, ok := v.([]byte); ok {
				s := strings.TrimSpace(string(b))
				if strings.HasPrefix(s, "{") && strings.Contains(s, "msg_rsp_basic_info") {
					return s
				}
			}
		}
		for _, v := range m {
			if b, ok := v.([]byte); ok && len(b) > 0 {
				if s := walk(pbDecode(b), depth+1); s != "" {
					return s
				}
			}
		}
		return ""
	}
	return walk(pbDecode(raw), 0)
}

// extractLoginDays walks arbitrary response JSON for uin/login-day entries.
func extractLoginDays(v any, out map[string]int32) {
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			extractLoginDays(e, out)
		}
	case map[string]any:
		var uin string
		for _, k := range []string{"uint64_uin", "uin", "uint64_request_uin"} {
			if u, ok := x[k]; ok && u != nil {
				uin = strAny(u)
				if uin != "" {
					break
				}
			}
		}
		var days int32
		hasDays := false
		for _, k := range []string{"uint32_login_days", "login_days", "uint32_login_day"} {
			if d, ok := x[k]; ok && d != nil {
				switch n := d.(type) {
				case json.Number:
					if i, err := n.Int64(); err == nil {
						days = int32(i)
						hasDays = true
					}
				default:
					days = int32Any(n)
					hasDays = true
				}
				break
			}
		}
		if uin != "" && hasDays {
			out[uin] = days
		}
		for _, e := range x {
			extractLoginDays(e, out)
		}
	}
}

// loginDays returns cached login-day counts and schedules missing uins.
func (a *friendAtom) loginDays(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	uins := argStrings(args, 0)
	out := make(map[string]any, len(uins))
	missing := make([]string, 0)
	now := time.Now().Unix()
	for _, u := range uins {
		d := digitsOnly(u)
		if d == "" {
			continue
		}
		if v, ok := a.loginCache.Load(d); ok {
			if ent, ok := v.(loginCacheEntry); ok && now < ent.exp {
				out[d] = ent.days
				continue
			}
		}
			missing = append(missing, d)
	}
	diagLog(fmt.Sprintf("loginDays req=%d cacheHit=%d missing=%d napiNil=%v", len(uins), len(uins)-len(missing), len(missing), a.napi == nil))
	if len(missing) > 0 && a.napi != nil {
		a.enqueueLogin(missing)
	}
	return out, nil
}

func (a *friendAtom) enqueueLogin(uins []string) {
	key := hashKey("l", uins...)
	if exp, ok := a.loginMiss.Load(key); ok {
		if t, ok := exp.(int64); ok && time.Now().Unix() < t {
			diagLog(fmt.Sprintf("loginDays enqueue skip missCached key=%s", key))
			return
		}
	}
	if _, loaded := a.loginInFlight.LoadOrStore(key, true); loaded {
		diagLog(fmt.Sprintf("loginDays enqueue skip inFlight key=%s", key))
		return
	}
	a.loginOnce.Do(func() {
		a.loginQueue = make(chan loginJob, 128)
		go a.loginLoop()
	})
	select {
	case a.loginQueue <- loginJob{key: key, uins: uins}:
		diagLog(fmt.Sprintf("loginDays enqueue ok key=%s n=%d", key, len(uins)))
	default:
		diagLog(fmt.Sprintf("loginDays enqueue queueFull key=%s", key))
		a.loginInFlight.Delete(key)
	}
}

func (a *friendAtom) loginLoop() {
	for job := range a.loginQueue {
		a.runLoginJob(job)
	}
}

func (a *friendAtom) markLoginMiss(key string) {
	a.loginMiss.Store(key, time.Now().Add(loginMissTTL).Unix())
	diagLog(fmt.Sprintf("loginDays miss key=%s", key))
}

// loginDaysRespBytes reads the SSO response body from whichever field the build
// put it in; the group-file reader's proven list plus the native rspbuffer name.
func (a *friendAtom) loginDaysRespBytes(v NapiValue) ([]byte, bool) {
	for _, name := range []string{"rspbuffer", "respBuf", "resp", "data", "pbContent", "responseData", "rspBuf", "rsp_buffer", "respBuffer", "resp_buffer", "responseBuf", "rsp", "pb", "payload", "body"} {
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

// resolveLoginCmdName asks QQ's routing table for the 0xdef SSO command and
// logs the raw result, so the real spelling (trpc vs web) is visible instead
// of silently hard-coding the web transport.
func (a *friendAtom) resolveLoginCmdName() string {
	js := `return (function(){try{
		var w=globalThis.__goqWrapperFound;
		var u=w&&w.NodeQQNTWrapperUtil;
		if(!u) return "T:no-util";
		if(typeof u.getSsoCmdOfOidbReq!=="function") return "T:no-fn";
		var r=u.getSsoCmdOfOidbReq(0xdef,1);
		if(typeof r==="string") return "S:"+r;
		if(r&&typeof r==="object"){ if(typeof r.cmd==="string") return "S:"+r.cmd; try{return "O:"+JSON.stringify(r).slice(0,200);}catch(e){return "O:?";} }
		if(r!==undefined&&r!==null) return "V:"+String(r);
		return "E:empty";
	}catch(e){return "X:"+String(e).slice(0,120);}})()`
	raw, err := evalJS(a.napi, js)
	if err != nil {
		diagLog(fmt.Sprintf("loginDays resolveCmd evalErr=%v", err))
		return "MQUpdateSvc_com_qq_ti.web.OidbSvc.0xdef_1"
	}
	diagLog(fmt.Sprintf("loginDays resolveCmd raw=%q", truncateRunes(raw, 220)))
	if strings.HasPrefix(raw, "S:") && len(raw) > 2 {
		return raw[2:]
	}
	return "MQUpdateSvc_com_qq_ti.web.OidbSvc.0xdef_1"
}

func (a *friendAtom) runLoginJob(job loginJob) {
	defer a.loginInFlight.Delete(job.key)
	diagLog(fmt.Sprintf("loginDays worker start key=%s n=%d napiNil=%v", job.key, len(job.uins), a.napi == nil))
	if a.napi == nil {
		a.markLoginMiss(job.key)
		return
	}
	p, err := a.profileService()
	if err != nil {
		a.markLoginMiss(job.key)
		return
	}
	exp := time.Now().Add(loginTTL).Unix()
	stored := 0
	for _, u := range job.uins {
		d := digitsOnly(u)
		if d == "" {
			continue
		}
		days := a.fetchLoginDays(p, d)
		if days <= 0 {
			continue
		}
		a.loginCache.Store(d, loginCacheEntry{days: days, exp: exp})
		stored++
	}
	diagLog(fmt.Sprintf("loginDays stored=%d requested=%d", stored, len(job.uins)))
	if stored == 0 {
		a.markLoginMiss(job.key)
	}
}

// fetchLoginDays reads the friend login-day count from the profile detail via
// getUserDetailInfoByUin; the JS profile picker already exposes loginDays.
func (a *friendAtom) fetchLoginDays(p NapiValue, uin string) int32 {
	uv, err := a.napi.String(uin)
	if err != nil {
		return 0
	}
	defer release(uv)
	r, err := a.napi.CallMethod(p, "getUserDetailInfoByUin", uv)
	if err != nil {
		return 0
	}
	if a.ser.isPromise(r) {
		promise := r
		r, err = a.napi.AwaitPromiseTimeout(promise, loginSSOTimeout)
		release(promise)
		if err != nil {
			return 0
		}
	}
	defer release(r)
	picked, err := a.jsPickProfileOne(r)
	if err != nil {
		return 0
	}
	return int32Any(picked["loginDays"])
}

func (a *friendAtom) strangerProfileSync(args []any) any {
	p, err := a.profileService()
	if err != nil {
		return nil
	}
	uv, err := a.napi.String(argString(args, 0))
	if err != nil {
		return nil
	}
	defer release(uv)
	r, err := a.napi.CallMethod(p, "getUserDetailInfoByUin", uv)
	if err != nil {
		return nil
	}
	if a.ser.isPromise(r) {
		promise := r
		r, err = a.napi.AwaitPromise(promise)
		release(promise)
		if err != nil {
			return nil
		}
	}
	if raw, serr := a.ser.serValue(r, 0, map[uintptr]bool{}); serr == nil {
		diagLog(fmt.Sprintf("strangerProfileSync raw uin=%s %s", argString(args, 0), truncateRunes(fmt.Sprintf("%v", raw), 2000)))
	}
	out := a.normStranger(r)
	release(r)
	return out
}

func mapAny(v any) map[string]any {
	m, _ := v.(map[string]any)
	if m == nil {
		return map[string]any{}
	}
	return m
}

func strAny(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	if v == nil {
		return ""
	}
	return scalarStr(v)
}

func int32Any(v any) int32 {
	switch x := v.(type) {
	case float64:
		return int32(x)
	case int:
		return int32(x)
	case int32:
		return x
	case int64:
		return int32(x)
	case uint64:
		return int32(x)
	case string:
		n, _ := strconv.ParseInt(strings.TrimSpace(x), 10, 64)
		return int32(n)
	case json.Number:
		n, _ := x.Int64()
		return int32(n)
	}
	return 0
}

func int64Any(v any) int64 {
	switch x := v.(type) {
	case float64:
		return int64(x)
	case int:
		return int64(x)
	case int32:
		return int64(x)
	case int64:
		return x
	case uint64:
		return int64(x)
	case string:
		n, _ := strconv.ParseInt(strings.TrimSpace(x), 10, 64)
		return n
	case json.Number:
		n, _ := x.Int64()
		return n
	}
	return 0
}

func boolAny(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case float64:
		return x != 0
	case int:
		return x != 0
	case int32:
		return x != 0
	case string:
		return x == "true" || x == "1"
	}
	return false
}

func int32Map(m map[string]any, k string) int32 { return int32Any(m[k]) }

// qqLevelOf computes QQ's numeric level from the native icon counters.
func qqLevelOf(m map[string]any) int32 {
	return int32Map(m, "penguinNum")*256 + int32Map(m, "crownNum")*64 +
		int32Map(m, "sunNum")*16 + int32Map(m, "moonNum")*4 + int32Map(m, "starNum")
}

// flattenProfile turns the normalized native profile object into the flat keys
// the host decodes for stranger info.
func flattenProfile(picked map[string]any) map[string]any {
	core := mapAny(picked["coreInfo"])
	base := mapAny(picked["baseInfo"])
	vas := mapAny(picked["vasInfo"])
	ce := mapAny(picked["commonExt"])
	ql := mapAny(picked["qqLevel"])
	level := qqLevelOf(ql)
	if level == 0 {
		level = qqLevelOf(mapAny(ce["qqLevel"]))
	}
	nick := firstStr(strAny(core["nick"]), strAny(picked["nick"]))
	sex := int32Any(base["sex"])
	if sex == 0 {
		sex = int32Any(picked["sex"])
	}
	age := int32Any(base["age"])
	if age == 0 {
		age = int32Any(picked["age"])
	}
	return map[string]any{
		"uid":            firstStr(strAny(picked["uid"]), strAny(core["uid"])),
		"uin":            firstStr(strAny(picked["uin"]), strAny(core["uin"])),
		"nick":           nick,
		"sex":            sex,
		"age":            age,
		"qid":            strAny(base["qid"]),
		"remark":         strAny(core["remark"]),
		"long_nick":      strAny(base["longNick"]),
		"level":          level,
		"qq_level":       level,
		"qqLevel":        level,
		"reg_time":       int64Any(ce["regTime"]),
		"birthday_year":  int32Any(base["birthday_year"]),
		"birthday_month": int32Any(base["birthday_month"]),
		"birthday_day":   int32Any(base["birthday_day"]),
		"is_qq_vip":      boolAny(vas["vipFlag"]),
		"is_vip":         boolAny(vas["svipFlag"]),
		"is_years_vip":   boolAny(vas["yearVipFlag"]),
		"vip_level":      int32Any(vas["vipLevel"]),
		"country":        strAny(ce["country"]),
		"province":       strAny(ce["province"]),
		"city":           strAny(ce["city"]),
		"login_days":     int32Any(picked["loginDays"]),
	}
}

// normStranger flattens the native detail profile, falling back to the old
// minimal nick/sex/age extraction when the JS picker is unavailable.
func (a *friendAtom) normStranger(v NapiValue) map[string]any {
	if picked, err := a.jsPickProfileOne(v); err == nil && len(picked) > 0 {
		out := flattenProfile(picked)
		if out["nick"] != "" || out["uid"] != "" || out["qid"] != "" {
			return out
		}
	}
	d := a.objField(v, "detail")
	if d == 0 {
		d = v
	} else {
		defer release(d)
	}
	si := a.objField(d, "simpleInfo")
	defer release(si)
	core := a.objField(si, "coreInfo")
	defer release(core)
	base := a.objField(si, "baseInfo")
	defer release(base)
	info := a.objField(v, "info")
	defer release(info)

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
		"tempBlock":   argBool(args, 1),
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
	res, err := a.ser.callAndSer(b, "setBuddyRemark", obj)
	uid := argString(args, 0)
	diagLog(fmt.Sprintf("setBuddyRemark uid=%s remark=%q result=%v err=%v", uid, argString(args, 1), res, err))
	if err == nil {
		a.invalidateFriendUid(uid)
	}
	return res, err
}

func (a *friendAtom) buddyLike(params json.RawMessage) (any, error) {
	t0 := time.Now()
	args, _ := parseArgs(params)
	count := argInt(args, 1)
	if count == 0 {
		count = 1
	}
	friendUid := argString(args, 0)
	pl, err := a.profileLikeService()
	diagLog(fmt.Sprintf("buddyLike service cost=%dms", time.Since(t0).Milliseconds()))
	if err != nil {
		return nil, err
	}
	if pl == 0 {
		return nil, fmt.Errorf("buddyLike: profileLikeService is nil")
	}
	if friendUid == "" {
		return nil, fmt.Errorf("buddyLike: empty friendUid (target uid not resolved)")
	}
	t1 := time.Now()
	// Build the flat argument object with native napi setters instead of
	// fromJSON: the Linux injection SO does not define the __bf_fromJSON helper
	// (Windows's breeze-v8.c does), and fromJSON would fail with status 1 there.
	obj, err := a.ser.napi.Object()
	if err != nil {
		return nil, err
	}
	// No defer release here: callAndSer releases its argv (which is obj), so a
	// second release would double-free the reference.
	if err := a.ser.setStr(obj, "friendUid", friendUid); err != nil {
		release(obj)
		return nil, err
	}
	if err := a.ser.setInt(obj, "sourceId", 71); err != nil {
		release(obj)
		return nil, err
	}
	if err := a.ser.setInt(obj, "doLikeCount", count); err != nil {
		release(obj)
		return nil, err
	}
	if err := a.ser.setInt(obj, "doLikeTollCount", 0); err != nil {
		release(obj)
		return nil, err
	}
	diagLog(fmt.Sprintf("buddyLike buildObj cost=%dms", time.Since(t1).Milliseconds()))
	t2 := time.Now()
	// setBuddyProfileLike answers {result, errMsg, succCounts} synchronously; the
	// 10ms heartbeat + FNAwait removed the submitC stall that once made this
	// await hang 34s, so await it to surface the real like count and the daily
	// limit errMsg (instead of fire-and-forget's constant succCounts=0).
	r, rerr := a.ser.callAndSer(pl, "setBuddyProfileLike", obj)
	if rerr != nil {
		return nil, fmt.Errorf("buddyLike: callAndSer(pl=%d obj=%d uid=%q): %w", uintptr(pl), uintptr(obj), friendUid, rerr)
	}
	if b, jerr := json.Marshal(r); jerr == nil {
		diagLog(fmt.Sprintf("buddyLike callAndSer result=%s", string(b)))
	}
	diagLog(fmt.Sprintf("buddyLike callAndSer cost=%dms", time.Since(t2).Milliseconds()))
	return r, nil
}
