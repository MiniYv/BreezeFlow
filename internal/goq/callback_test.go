package main

// callback_test.go — proves the pure-Go callback event channel and promise
// await logic without cgo or a live QQ. The cgo readEventC/decodeSlot path is
// exercised end-to-end only inside QQ (like the shared-memory submit).

import (
	"errors"
	"testing"
	"time"
)

func TestCreateFunctionRoutesFnAndArgs(t *testing.T) {
	b := &Bridge{
		submit: func(fn BridgeFn, a bridgeArgs) (bridgeRes, error) {
			if fn != FNCreateFunction {
				t.Fatalf("want FNCreateFunction, got %d", fn)
			}
			if a.str != "goq_then" || a.i32 != 7 {
				t.Fatalf("bad args: %+v", a)
			}
			return bridgeRes{status: NapiOK, value: 123}, nil
		},
	}
	v, err := b.createFunction("goq_then", 7)
	if err != nil || v != 123 {
		t.Fatalf("createFunction: v=%d err=%v", v, err)
	}
}

func TestCreateFunctionSurfacesStatusError(t *testing.T) {
	b := &Bridge{
		submit: func(fn BridgeFn, a bridgeArgs) (bridgeRes, error) {
			return bridgeRes{status: NapiGenericFailure}, nil
		},
	}
	if _, err := b.createFunction("x", 0); err == nil {
		t.Fatal("want status error, got nil")
	}
}

func TestCallbackHubRoundTrip(t *testing.T) {
	h := newCallbackHub()
	id, ch := h.register()
	if id != 0 {
		t.Fatalf("first id = %d, want 0", id)
	}

	ev := &CallbackEvent{CallbackID: id, Args: []CallbackArg{{Kind: ArgString, Str: "u"}}}
	h.deliver(ev)
	select {
	case got := <-ch:
		if got != ev {
			t.Fatalf("deliver round-trip mismatch: %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("deliver did not reach waiter")
	}

	// After unregister, deliver must drop instead of blocking or panicking.
	h.unregister(id)
	h.deliver(&CallbackEvent{CallbackID: id})
}

func TestArgToValuePrimitives(t *testing.T) {
	// Objects pass the pinned ref through untouched.
	if v, err := (&Engine{}).argToValue(CallbackArg{Kind: ArgObject, Ref: 99}); err != nil || v != 99 {
		t.Fatalf("object arg: v=%d err=%v", v, err)
	}
	// Primitive re-creation needs a bridge, so without one it must fail fast
	// (ErrNoBridge), not panic or hang.
	if _, err := (&Engine{}).argToValue(CallbackArg{Kind: ArgString, Str: "x"}); err != ErrNoBridge {
		t.Fatalf("string arg: want ErrNoBridge, got %v", err)
	}
}

func TestAwaitPromiseNoBridge(t *testing.T) {
	if _, err := (&Engine{}).AwaitPromise(0); err != ErrNoBridge {
		t.Fatalf("want ErrNoBridge, got %v", err)
	}
}

func TestAwaitPromiseResolve(t *testing.T) {
	var fns []BridgeFn
	b := &Bridge{
		timeout: 2 * time.Second,
		hub:     newCallbackHub(),
		submit: func(fn BridgeFn, a bridgeArgs) (bridgeRes, error) {
			fns = append(fns, fn)
			switch fn {
			case FNCreateFunction:
				if a.str != "goq_then" || a.i32 != 0 {
					t.Fatalf("createFunction bad args: %+v", a)
				}
				return bridgeRes{status: NapiOK, value: 111}, nil
			case FNGetNamedProperty:
				if a.str != "then" {
					t.Fatalf("getNamedProperty want 'then', got %q", a.str)
				}
				return bridgeRes{status: NapiOK, value: 222}, nil
			case FNCallFunction:
				return bridgeRes{status: NapiOK}, nil
			}
			return bridgeRes{}, errors.New("unexpected fn")
		},
	}

	e := NewEngine(0, nil)
	done := make(chan NapiValue, 1)
	go func() {
		v, err := e.awaitPromise(b, NapiValue(50))
		if err != nil {
			t.Errorf("awaitPromise: %v", err)
			done <- 0
			return
		}
		done <- v
	}()

	// Wait for the waiter (callback id 0) to be registered, then deliver the
	// resolve event directly. Polling the hub map keeps this deterministic
	// without a sleep-based race.
	var ch chan *CallbackEvent
	deadline := time.Now().Add(2 * time.Second)
	for {
		b.hub.mu.Lock()
		ch = b.hub.waiters[0]
		b.hub.mu.Unlock()
		if ch != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("waiter never registered")
		}
		time.Sleep(time.Millisecond)
	}
	ch <- &CallbackEvent{CallbackID: 0, Args: []CallbackArg{{Kind: ArgObject, Ref: 999}}}

	select {
	case v := <-done:
		if v != 999 {
			t.Fatalf("want ref 999, got %d", uintptr(v))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("awaitPromise did not resolve")
	}

	// The resolve path must have wired promise.then(cb): create function, look
	// up "then", then call it.
	want := []BridgeFn{FNCreateFunction, FNGetNamedProperty, FNCallFunction}
	if len(fns) != len(want) {
		t.Fatalf("fn sequence = %v, want %v", fns, want)
	}
	for i := range want {
		if fns[i] != want[i] {
			t.Fatalf("fn sequence = %v, want %v", fns, want)
		}
	}
}
