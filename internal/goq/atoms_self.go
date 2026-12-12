package main

// atoms_self.go — the self-identity atom. This is the stage-0 probe: prove the
// napi engine can round-trip one real value out of QQ and back to obrtd.

import (
	"encoding/json"
	"fmt"
	"strconv"
)

// selfAtom holds the deps the self-identity atom needs.
type selfAtom struct {
	napi *Engine
	// selfUin is the logged-in uin the C shell captured; it is the fallback when
	// neither the session object nor the global string is readable.
	selfUin string
}

// getSelfUin returns the logged-in account's uin.
//
// The C shell now reads the real uin (from g_session_ref) and hands it over as
// the selfUin boot argument, so that is the primary source. The __bf_sess
// global-read path stays as a fallback for when selfUin is still empty.
func (a *selfAtom) getSelfUin(params json.RawMessage) (any, error) {
	if a.selfUin != "" {
		diagLog(fmt.Sprintf("getSelfUin: selfUin param=%q", a.selfUin))
		return SelfInfo{OK: true, Uin: a.selfUin}, nil
	}
	uin := ""
	g, gerr := a.napi.GetGlobal()
	if gerr != nil {
		diagLog(fmt.Sprintf("getSelfUin: GetGlobal err=%v", gerr))
	} else {
		diagLog("getSelfUin: global ok")
	}
	if gerr == nil {
		sess, err := a.napi.GetNamedProperty(g, "__bf_sess")
		diagLog(fmt.Sprintf("getSelfUin: __bf_sess err=%v sess=%d", err, uintptr(sess)))
		if err == nil {
			uin = a.readSessionUin(sess)
		}
	}
	diagLog(fmt.Sprintf("getSelfUin: session path uin=%q", uin))
	if uin == "" {
		uin = a.selfUin
		if gerr == nil {
			if v, err := a.napi.GetNamedProperty(g, "__bf_selfUin"); err == nil {
				if s, err := a.napi.ReadString(v); err == nil && s != "" {
					uin = s
				}
			}
		}
	}
	diagLog(fmt.Sprintf("getSelfUin: final uin=%q ok=%v", uin, uin != ""))
	return SelfInfo{OK: uin != "", Uin: uin}, nil
}

// readSessionUin pulls the logged-in uin from a session object, trying the
// synchronous methods in order and stopping at the first that yields a value.
func (a *selfAtom) readSessionUin(sess NapiValue) string {
	if v, err := a.napi.CallMethod(sess, "getSelfUin"); err == nil {
		diagLog("getSelfUin: session.getSelfUin() ok")
		if s := a.readUinValue(v); s != "" {
			return s
		}
		diagLog(fmt.Sprintf("getSelfUin: session.getSelfUin() empty value=%d", uintptr(v)))
	} else {
		diagLog(fmt.Sprintf("getSelfUin: session.getSelfUin() err=%v", err))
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
