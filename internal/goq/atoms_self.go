package main

// atoms_self.go — the self-identity atom. This is the stage-0 probe: prove the
// napi engine can round-trip one real value out of QQ and back to obrtd.

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"sync"
	"time"
)

// selfAtom holds the deps the self-identity atom needs.
type selfAtom struct {
	napi *Engine
	// selfUin is the logged-in uin the C shell captured; it is the fallback when
	// neither the session object nor the global string is readable.
	selfUin string

	// profile cache: readProfileSelf walks getUserDetailInfoByUin, an await that
	// takes ~2.4s. Probing it on every getSelfUin call (the liveness probe used
	// to fire it on each hello) stalls the channel long enough for the other
	// side to close the pipe, feeding a reconnect/EOF loop. Cache the resolved
	// nick/avatar so the slow walk runs once and later calls answer in-process.
	profileMu   sync.Mutex
	profileDone bool
	profileNick string
	profileAv   string
}

// getSelfUin returns the logged-in account's uin.
//
// The C shell now reads the real uin (from g_session_ref) and hands it over as
// the selfUin boot argument, so that is the primary source. The __bf_sess
// global-read path stays as a fallback for when selfUin is still empty.
func (a *selfAtom) getSelfUin(params json.RawMessage) (any, error) {
	// authData is the authoritative login identity (uin); the profile store fills
	// nickname/avatar when authData leaves them empty. readProfileSelf awaits
	// getUserDetailInfoByUin, which is fast now that the 10ms heartbeat removes
	// the submitC stall that once made it a 15s timeout.
	for i := 0; i < 10; i++ {
		if uin, nick, avatar := a.readAuthData(); uin != "" {
			if nick == "" || avatar == "" {
				// Fill the empty fields from the cached profile walk so the slow
				// getUserDetailInfoByUin await only runs once, not on every probe.
				if n, av := a.cachedProfile(uin); n != "" || av != "" {
					if nick == "" {
						nick = n
					}
					if avatar == "" {
						avatar = av
					}
				}
			}
			finalAvatar := avatarOrQlogo(uin, avatar)
			diagLog(fmt.Sprintf("getSelfUin: uin=%s nick=%q avatar=%q (resolved=%q)", uin, nick, avatar, finalAvatar))
			return SelfInfo{OK: true, Uin: uin, Nickname: nick, Avatar: finalAvatar}, nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	if a.selfUin != "" {
		return SelfInfo{OK: true, Uin: a.selfUin, Avatar: avatarOrQlogo(a.selfUin, "")}, nil
	}
	uin := ""
	if g, gerr := a.napi.GetGlobal(); gerr == nil {
		defer release(g)
		if v, err := a.napi.GetNamedProperty(g, "__bf_selfUin"); err == nil {
			defer release(v)
			if s, err := a.napi.ReadString(v); err == nil && s != "" {
				uin = s
			}
		}
	}
	return SelfInfo{OK: uin != "", Uin: uin, Avatar: avatarOrQlogo(uin, "")}, nil
}

// avatarOrQlogo returns avatar, or the public qlogo CDN URL when uin is known.
// The CDN URL matches the panel's avatar route (routes_avatar.go): the same
// q1.qlogo.cn/g?b=qq&nk=<uin> endpoint the WebUI fetches, so a self avatar is
// always available from the uin alone and never depends on a profile field name.
func avatarOrQlogo(uin, avatar string) string {
	if avatar != "" || uin == "" {
		return avatar
	}
	return "https://q1.qlogo.cn/g?b=qq&nk=" + url.QueryEscape(uin) + "&s=100"
}

// readAuthData reads the QQ login identity from globalThis.authData.
func (a *selfAtom) readAuthData() (uin, nick, avatar string) {
	g, err := a.napi.GetGlobal()
	if err != nil {
		return
	}
	defer release(g)
	auth, err := a.napi.GetNamedProperty(g, "authData")
	if err != nil || auth == 0 {
		return
	}
	defer release(auth)
	uin = a.readAnyStr(auth, "uin", "Uin", "uinStr")
	nick = a.readAnyStr(auth, "nick", "nickName", "nickname", "name")
	avatar = a.readAnyStr(auth, "avatar", "faceUrl", "avatarUrl", "header", "headUrl", "face", "profilePhoto")
	return
}

func (a *selfAtom) readAnyStr(o NapiValue, names ...string) string {
	for _, n := range names {
		if s := a.readStr(o, n); s != "" {
			return s
		}
	}
	return ""
}

// cachedProfile returns the cached self nick/avatar, resolving the slow profile
// walk once it has produced a non-empty result. An empty result (profile store
// not ready) is NOT latched: the next call retries the walk. The sync.Once only
// guards against concurrent re-entry so the ~2.4s await is not duplicated across
// goroutines.
func (a *selfAtom) cachedProfile(uin string) (nick, avatar string) {
	a.profileMu.Lock()
	defer a.profileMu.Unlock()
	if a.profileNick == "" && a.profileAv == "" && !a.profileDone {
		a.profileNick, a.profileAv = a.readProfileSelf(uin)
		if a.profileNick != "" || a.profileAv != "" {
			a.profileDone = true
		}
	}
	return a.profileNick, a.profileAv
}

// readProfileSelf fills nickname/avatar from the profile store. getUserDetailInfoByUin
// takes a uin (not a uid) and returns detail.simpleInfo.{coreInfo,baseInfo}, the
// same shape normStranger walks; getCoreAndBaseInfo wanted a uid and answered an
// empty Map for a uin.
func (a *selfAtom) readProfileSelf(uin string) (nick, avatar string) {
	diagLog(fmt.Sprintf("readProfileSelf start uin=%s", uin))
	// globalThis.__bf_sess is an obsolete Windows-only global the Linux shell never
	// sets; the grabbed/C-held session lives behind LiveSession() for every other
	// atom, so read it there instead of the dead global.
	sess, err := a.napi.LiveSession()
	if err != nil || sess == 0 {
		diagLog(fmt.Sprintf("readProfileSelf: no live session err=%v", err))
		return
	}
	ps, err := a.napi.CallMethod(sess, "getProfileService")
	if err != nil || ps == 0 {
		diagLog(fmt.Sprintf("readProfileSelf: getProfileService err=%v", err))
		return
	}
	defer release(ps)
	uv, err := a.napi.String(uin)
	if err != nil {
		return
	}
	defer release(uv)
	r, err := a.napi.CallMethod(ps, "getUserDetailInfoByUin", uv)
	if err != nil || r == 0 {
		diagLog(fmt.Sprintf("readProfileSelf: getUserDetailInfoByUin err=%v", err))
		return
	}
	// AwaitPromise hands back a fresh ref to the resolved value; drop the promise
	// ref once resolved and keep the value for the walk below.
	if rv, aerr := a.napi.AwaitPromise(r); aerr == nil && rv != 0 {
		release(r)
		r = rv
	}
	defer release(r)
	diagLog(fmt.Sprintf("readProfileSelf: result value=%d", uintptr(r)))
	// Wide scan, not a fixed path: the avatar field has moved across builds and
	// the historical refactor that pinned it to detail.simpleInfo.baseInfo lost
	// it. Walk the root and every candidate sub-object for both nick and avatar,
	// stopping at the first non-empty hit. Candidate names mirror the original
	// (working) scan plus the extra wrappers QQ has used since.
	cands := []NapiValue{r}
	for _, name := range []string{
		"detail", "simpleInfo", "coreInfo", "baseInfo",
		"coreInfoAndBaseInfo", "userDetailInfo", "detailInfo",
	} {
		if c, err := a.napi.GetNamedProperty(r, name); err == nil && c != 0 {
			cands = append(cands, c)
			defer release(c)
		}
	}
	for _, o := range cands {
		if nick == "" {
			nick = a.readNick(o)
		}
		if avatar == "" {
			avatar = a.readAvatar(o)
		}
	}
	if nick == "" || avatar == "" {
		a.dumpSelfJSON("readProfileSelf: empty-field result", r)
		if avatar == "" {
			// Full, untruncated dump so the real avatar field name is visible:
			// every historical dump cut to 300 runes and never reached the field,
			// so its name has never actually been seen.
			a.dumpSelfJSONFull("readProfileSelf: full result", r)
		}
	}
	diagLog(fmt.Sprintf("readProfileSelf: done nick=%q avatar=%q", nick, avatar))
	return
}

// readNick/readAvatar read the self nickname/avatar from any of the field names
// QQ uses across Windows/Linux builds.
func (a *selfAtom) readNick(o NapiValue) string {
	return a.readAnyStr(o, "nick", "nickName", "nickname", "name")
}

func (a *selfAtom) readAvatar(o NapiValue) string {
	return a.readAnyStr(o, "avatar", "faceUrl", "avatarUrl", "header", "headUrl", "face", "profilePhoto")
}

// dumpSelfJSON serializes a value and logs its head so the real field names are
// visible in a BF_GOQ_DIAG run. Prefers the C shell's __bf_ser (cycle-safe), but
// the Linux shell installs no __bf_ser, so fall back to plain JSON.stringify.
func (a *selfAtom) dumpSelfJSON(label string, v NapiValue) {
	a.dumpSelfJSONN(label, v, 300)
}

// dumpSelfJSONFull serializes a value and logs it whole (no rune truncation), so
// a field hiding past the historical 300-rune cut is finally visible.
func (a *selfAtom) dumpSelfJSONFull(label string, v NapiValue) {
	a.dumpSelfJSONN(label, v, 0)
}

func (a *selfAtom) dumpSelfJSONN(label string, v NapiValue, maxRunes int) {
	g, err := a.napi.GetGlobal()
	if err != nil {
		return
	}
	defer release(g)
	if ser, serr := a.napi.GetNamedProperty(g, "__bf_ser"); serr == nil && ser != 0 {
		if r, cerr := a.napi.CallFunction(ser, ser, []NapiValue{v}); cerr == nil && r != 0 {
			if s, rerr := a.napi.ReadString(r); rerr == nil {
				release(r)
				release(ser)
				if maxRunes > 0 {
					s = truncateRunes(s, maxRunes)
				}
				diagLog(fmt.Sprintf("%s len=%d head=%s", label, len(s), s))
				return
			} else {
				release(r)
			}
		}
		release(ser)
	}
	jsonObj, err := a.napi.GetNamedProperty(g, "JSON")
	if err != nil || jsonObj == 0 {
		return
	}
	defer release(jsonObj)
	stringify, err := a.napi.GetNamedProperty(jsonObj, "stringify")
	if err != nil || stringify == 0 {
		return
	}
	defer release(stringify)
	r, err := a.napi.CallFunction(jsonObj, stringify, []NapiValue{v})
	if err != nil || r == 0 {
		return
	}
	defer release(r)
	s, err := a.napi.ReadString(r)
	if err != nil {
		return
	}
	if maxRunes > 0 {
		s = truncateRunes(s, maxRunes)
	}
	diagLog(fmt.Sprintf("%s len=%d head=%s", label, len(s), s))
}

func (a *selfAtom) readStr(o NapiValue, name string) string {
	if o == 0 {
		return ""
	}
	v, err := a.napi.GetNamedProperty(o, name)
	if err != nil || v == 0 {
		return ""
	}
	s, err := a.napi.ReadString(v)
	release(v)
	if err != nil {
		return ""
	}
	return s
}

// readSessionUin pulls the logged-in uin from a session object, trying the
// synchronous methods in order and stopping at the first that yields a value.
func (a *selfAtom) readSessionUin(sess NapiValue) string {
	// session.getSelfUin can lag behind the grab at boot and can resolve via a
	// promise; retry briefly and await the promise before reading the value.
	for i := 0; i < 10; i++ {
		v, err := a.napi.CallMethod(sess, "getSelfUin")
		if err == nil {
			if s := a.readUinValue(v); s != "" {
				return s
			}
			if rv, aerr := a.napi.AwaitPromise(v); aerr == nil {
				if s := a.readUinValue(rv); s != "" {
					return s
				}
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if ps, err := a.napi.CallMethod(sess, "getProfileService"); err == nil {
		diagLog("getSelfUin: getProfileService() ok")
		if v, err := a.napi.CallMethod(ps, "getSelfUin"); err == nil {
			diagLog("getSelfUin: profileService.getSelfUin() ok")
			if s := a.readUinValue(v); s != "" {
				return s
			}
			diagLog(fmt.Sprintf("getSelfUin: profileService.getSelfUin() empty value=%d", uintptr(v)))
		} else {
			diagLog(fmt.Sprintf("getSelfUin: profileService.getSelfUin() err=%v", err))
		}
	} else {
		diagLog(fmt.Sprintf("getSelfUin: getProfileService() err=%v", err))
	}
	return ""
}

// readUinValue converts a napi value (string or number) into the uin string.
// ReadString is tried first: QQ uins are strings here, and a 10-digit uin can
// overflow int32, which ReadInt32 would truncate. ReadInt32 is the fallback for
// a numeric return.
func (a *selfAtom) readUinValue(v NapiValue) string {
	if s, err := a.napi.ReadString(v); err == nil && s != "" {
		diagLog(fmt.Sprintf("getSelfUin: ReadString ok len=%d", len(s)))
		return s
	} else if err != nil {
		diagLog(fmt.Sprintf("getSelfUin: ReadString err=%v", err))
	}
	if n, err := a.napi.ReadInt32(v); err == nil && n > 0 {
		diagLog(fmt.Sprintf("getSelfUin: ReadInt32 ok n=%d", n))
		return strconv.FormatInt(int64(n), 10)
	} else if err != nil {
		diagLog(fmt.Sprintf("getSelfUin: ReadInt32 err=%v", err))
	}
	diagLog(fmt.Sprintf("getSelfUin: readUinValue gave up value=%d", uintptr(v)))
	return ""
}
