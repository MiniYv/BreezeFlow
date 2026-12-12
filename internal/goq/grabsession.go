package main

// grabsession.go — actively grabs QQ's NT wrapper session
// (NodeIQQNTWrapperSession) and its message service, and stores them as pinned
// napi references for the atoms to read.
//
// The C shell's passive detour captures g_session_ref only when it sees
// getNTWrapperSession run, so an injection that lands after session creation
// misses it and every session-dependent atom (all 83) fails. This file instead
// drives the same lookup bridge.js's __bf_grab used: require wrapper.node, read
// NodeIQQNTWrapperSession.getNTWrapperSession('nt_1'..'nt_5') (falling back to
// .get()), then getMsgService(). Every value the bridge returns is already a
// pinned napi reference (the C side pins get_named_property/call_function
// results), so the session and msgs words stay valid across submits and handle
// scopes once stored.

import (
	"fmt"
	"sync"
	"time"
)

const (
	// grabRetryInterval matches bridge.js's setInterval retry cadence.
	grabRetryInterval = time.Second
	// grabMaxTries matches listenerMaxTries (bridge.js's 120-attempt window).
	grabMaxTries = 120
)

// errGrabPending marks a grabbedSession() read that raced the background grab.
var errGrabPending = fmt.Errorf("goq: session grab not complete")

// grabState holds the actively-grabbed session and msgs refs. Both are pinned
// napi references handed back by the bridge, so they survive any handle-scope
// close. The mutex guards the store so the grab goroutine and a future reader
// never observe a half-written pair.
var grabState = struct {
	mu   sync.Mutex
	sess NapiValue
	msgs NapiValue
	err  error
	done bool
}{}

// grabbedSession returns the actively-grabbed (session, msgs) pinned refs. It
// reports errGrabPending until the background grab finishes, or the grab's own
// error once it gives up.
func grabbedSession() (NapiValue, NapiValue, error) {
	grabState.mu.Lock()
	defer grabState.mu.Unlock()
	if !grabState.done {
		return 0, 0, errGrabPending
	}
	return grabState.sess, grabState.msgs, grabState.err
}

// setGrabbedSession publishes one grab outcome.
func setGrabbedSession(sess, msgs NapiValue, err error) {
	grabState.mu.Lock()
	grabState.sess = sess
	grabState.msgs = msgs
	grabState.err = err
	grabState.done = true
	grabState.mu.Unlock()
}

// startGrabSession runs the grab on a background goroutine so boot never blocks
// on a service that has not appeared yet. It retries once a second and stops on
// the first success, mirroring bridge.js's timer-driven __bf_grab re-invocation.
func startGrabSession(eng *Engine) {
	go func() {
		diagLog("grabSession start")
		var lastErr error
		for tries := 0; tries < grabMaxTries; tries++ {
			sess, msgs, err := tryGrabSession(eng)
			if err == nil {
				setGrabbedSession(sess, msgs, nil)
				diagLog(fmt.Sprintf("grabSession ok tries=%d sess=%d msgs=%d", tries+1, uintptr(sess), uintptr(msgs)))
				return
			}
			lastErr = err
			if tries == 0 || tries%10 == 9 {
				diagLog(fmt.Sprintf("grabSession try=%d err=%v", tries+1, err))
			}
			time.Sleep(grabRetryInterval)
		}
		setGrabbedSession(0, 0, lastErr)
		diagLog(fmt.Sprintf("grabSession exhausted after %d tries err=%v", grabMaxTries, lastErr))
	}()
}

// tryGrabSession runs one full grab chain. It returns the pinned session and
// msgs refs, or a wrapped error naming the stage that failed.
func tryGrabSession(eng *Engine) (NapiValue, NapiValue, error) {
	global, err := eng.GetGlobal()
	if err != nil {
		return 0, 0, fmt.Errorf("global: %w", err)
	}

	base, err := eng.GetWrapperPath()
	diagLog(fmt.Sprintf("grab wrapperPath=%q len=%d err=%v", base, len(base), err))
	if err != nil {
		return 0, 0, err
	}

	fn, recv, err := resolveRequire(eng, global)
	if err != nil {
		return 0, 0, err
	}

	wrapper, err := requireWrapper(eng, fn, recv, base)
	if err != nil {
		return 0, 0, err
	}

	cls, err := eng.GetNamedProperty(wrapper, "NodeIQQNTWrapperSession")
	if err != nil {
		return 0, 0, fmt.Errorf("NodeIQQNTWrapperSession: %w", err)
	}

	return grabSessionAndMsgs(eng, cls)
}

// resourcesPath reads process.resourcesPath, the directory wrapper.node lives
// under as <resourcesPath>/app/wrapper.node (major.node is the fallback name).
func resourcesPath(eng *Engine, global NapiValue) (string, error) {
	proc, err := eng.GetNamedProperty(global, "process")
	diagLog(fmt.Sprintf("resourcesPath proc=%d err=%v", uintptr(proc), err))
	if err != nil {
		return "", fmt.Errorf("process: %w", err)
	}
	v, err := eng.GetNamedProperty(proc, "resourcesPath")
	if err != nil {
		return "", fmt.Errorf("process.resourcesPath: %w", err)
	}
	s, err := eng.ReadString(v)
	if err != nil {
		return "", fmt.Errorf("resourcesPath read: %w", err)
	}
	if s == "" {
		return "", fmt.Errorf("resourcesPath empty")
	}
	return s, nil
}

// resolveRequire returns the require function and its receiver (this). It tries
// global.require first, then process.mainModule.require — the proven route
// bridge.js fell back to on Linux Electron, where require is module-scoped and
// not on the global.
func resolveRequire(eng *Engine, global NapiValue) (fn, recv NapiValue, err error) {
	if req, gerr := eng.GetNamedProperty(global, "require"); gerr == nil && isFunctionValue(eng, req) {
		return req, global, nil
	}
	proc, perr := eng.GetNamedProperty(global, "process")
	if perr != nil {
		return 0, 0, fmt.Errorf("require: process unavailable: %w", perr)
	}
	mm, merr := eng.GetNamedProperty(proc, "mainModule")
	if merr != nil {
		return 0, 0, fmt.Errorf("require: mainModule unavailable: %w", merr)
	}
	req, rerr := eng.GetNamedProperty(mm, "require")
	if rerr != nil {
		return 0, 0, fmt.Errorf("require: mainModule.require unavailable: %w", rerr)
	}
	return req, mm, nil
}

// requireWrapper loads the wrapper module: require("<path>"), where path is the
// absolute wrapper.node path the C shell resolved from its module handle. node
// caches the module, so a later retry is a cheap cache hit, not a reload.
func requireWrapper(eng *Engine, fn, recv NapiValue, wpath string) (NapiValue, error) {
	arg, err := eng.String(wpath)
	if err != nil {
		return 0, fmt.Errorf("wrapper.node path string: %w", err)
	}
	w, cerr := eng.CallFunction(recv, fn, []NapiValue{arg})
	if cerr != nil || w == 0 {
		return 0, fmt.Errorf("wrapper.node require failed (%q): %v", wpath, cerr)
	}
	return w, nil
}

// grabSessionAndMsgs walks the session candidates in bridge.js's order and
// returns the first whose getMsgService() yields a live service.
// getNTWrapperSession may return null or throw before the startup session
// exists, so each candidate is only accepted once its message service resolves.
func grabSessionAndMsgs(eng *Engine, cls NapiValue) (NapiValue, NapiValue, error) {
	if getter, err := eng.GetNamedProperty(cls, "getNTWrapperSession"); err == nil {
		for _, name := range []string{"nt_1", "nt_2", "nt_3", "nt_4", "nt_5"} {
			arg, aerr := eng.String(name)
			if aerr != nil {
				continue
			}
			sess, cerr := eng.CallFunction(cls, getter, []NapiValue{arg})
			if cerr != nil || sess == 0 {
				continue
			}
			if msgs, merr := eng.CallMethod(sess, "getMsgService"); merr == nil && msgs != 0 {
				return sess, msgs, nil
			}
		}
	}
	if getFn, err := eng.GetNamedProperty(cls, "get"); err == nil {
		if sess, cerr := eng.CallFunction(cls, getFn, nil); cerr == nil && sess != 0 {
			if msgs, merr := eng.CallMethod(sess, "getMsgService"); merr == nil && msgs != 0 {
				return sess, msgs, nil
			}
		}
	}
	return 0, 0, fmt.Errorf("no live session (getNTWrapperSession/get yielded none with a message service)")
}

// isFunctionValue reports whether v is a JS function via Object.prototype.toString,
// the cheapest type check reachable through the bridge (no typeof primitive).
func isFunctionValue(eng *Engine, v NapiValue) bool {
	g, err := eng.GetGlobal()
	if err != nil {
		return false
	}
	objCtor, err := eng.GetNamedProperty(g, "Object")
	if err != nil {
		return false
	}
	proto, err := eng.GetNamedProperty(objCtor, "prototype")
	if err != nil {
		return false
	}
	toStr, err := eng.GetNamedProperty(proto, "toString")
	if err != nil {
		return false
	}
	r, err := eng.CallFunction(v, toStr, nil)
	if err != nil {
		return false
	}
	s, err := eng.ReadString(r)
	if err != nil {
		return false
	}
	return s == "[object Function]"
}
