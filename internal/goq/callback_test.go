package main

// callback_test.go — proves the pure-Go callback event channel and promise
// await logic without cgo or a live QQ. The cgo readEventC/decodeSlot path is
// exercised end-to-end only inside QQ (like the shared-memory submit).

import (
	"errors"
	"sync/atomic"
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
			case FNAwait:
				if a.v0 != 50 || a.i32 != 0 {
					t.Fatalf("await bad args: %+v", a)
				}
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

	// The resolve path now wires promise.then(resolveCb, rejectCb) in a single
	// FNAwait bridge call.
	want := []BridgeFn{FNAwait}
	if len(fns) != len(want) {
		t.Fatalf("fn sequence = %v, want %v", fns, want)
	}
	for i := range want {
		if fns[i] != want[i] {
			t.Fatalf("fn sequence = %v, want %v", fns, want)
		}
	}
}

func TestAwaitPromiseReattachesAfterMissedCallback(t *testing.T) {
	old := awaitRetryInterval
	awaitRetryInterval = 30 * time.Millisecond
	t.Cleanup(func() { awaitRetryInterval = old })

	var attaches atomic.Int32
	b := &Bridge{
		timeout: 2 * time.Second,
		hub:     newCallbackHub(),
		submit: func(fn BridgeFn, a bridgeArgs) (bridgeRes, error) {
			if fn != FNAwait {
				return bridgeRes{}, errors.New("unexpected fn")
			}
			attaches.Add(1)
			return bridgeRes{status: NapiOK}, nil
		},
	}
	e := NewEngine(0, nil)
	done := make(chan NapiValue, 1)
	go func() {
		v, err := e.awaitPromise(b, NapiValue(50))
		if err != nil {
			done <- 0
			return
		}
		done <- v
	}()
	deadline := time.Now().Add(2 * time.Second)
	for attaches.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if attaches.Load() < 2 {
		t.Fatalf("await did not re-attach .then, attaches=%d", attaches.Load())
	}
	b.hub.mu.Lock()
	ch := b.hub.waiters[0]
	b.hub.mu.Unlock()
	if ch == nil {
		t.Fatal("waiter missing")
	}
	ch <- &CallbackEvent{CallbackID: 0, Args: []CallbackArg{{Kind: ArgObject, Ref: 777}}}
	select {
	case v := <-done:
		if v != 777 {
			t.Fatalf("want ref 777, got %d", uintptr(v))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("awaitPromise did not resolve after re-attach")
	}
}

func TestAwaitPromiseRetriesFailedAttach(t *testing.T) {
	var attaches atomic.Int32
	b := &Bridge{
		timeout: 2 * time.Second,
		hub:     newCallbackHub(),
		submit: func(fn BridgeFn, a bridgeArgs) (bridgeRes, error) {
			if fn != FNAwait {
				return bridgeRes{}, errors.New("unexpected fn")
			}
			if attaches.Add(1) == 1 {
				return bridgeRes{status: NapiGenericFailure}, nil
			}
			return bridgeRes{status: NapiOK}, nil
		},
	}
	e := NewEngine(0, nil)
	done := make(chan NapiValue, 1)
	go func() {
		v, err := e.awaitPromise(b, NapiValue(60))
		if err != nil {
			done <- 0
			return
		}
		done <- v
	}()
	deadline := time.Now().Add(2 * time.Second)
	for attaches.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if attaches.Load() < 2 {
		t.Fatalf("failed attach was not retried, attaches=%d", attaches.Load())
	}
	b.hub.mu.Lock()
	ch := b.hub.waiters[0]
	b.hub.mu.Unlock()
	if ch == nil {
		t.Fatal("waiter missing")
	}
	ch <- &CallbackEvent{CallbackID: 0, Args: []CallbackArg{{Kind: ArgObject, Ref: 888}}}
	select {
	case v := <-done:
		if v != 888 {
			t.Fatalf("want ref 888, got %d", uintptr(v))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("awaitPromise did not resolve after attach retry")
	}
}

func TestAwaitPromiseTimeoutOverride(t *testing.T) {
	old := awaitRetryInterval
	awaitRetryInterval = 20 * time.Millisecond
	t.Cleanup(func() { awaitRetryInterval = old })

	b := &Bridge{
		timeout: 5 * time.Second,
		hub:     newCallbackHub(),
		submit: func(fn BridgeFn, a bridgeArgs) (bridgeRes, error) {
			return bridgeRes{status: NapiOK}, nil
		},
	}
	e := NewEngine(0, nil)
	start := time.Now()
	if _, err := e.awaitPromiseTimeout(b, NapiValue(52), 150*time.Millisecond); err != errBridgeTimeout {
		t.Fatalf("want timeout, got %v", err)
	}
	if d := time.Since(start); d > 700*time.Millisecond {
		t.Fatalf("per-await timeout ignored: %v", d)
	}
}

func TestAwaitPromiseRetryHonorsDeadline(t *testing.T) {
	old := awaitRetryInterval
	awaitRetryInterval = 20 * time.Millisecond
	t.Cleanup(func() { awaitRetryInterval = old })

	var attaches atomic.Int32
	b := &Bridge{
		timeout: 200 * time.Millisecond,
		hub:     newCallbackHub(),
		submit: func(fn BridgeFn, a bridgeArgs) (bridgeRes, error) {
			attaches.Add(1)
			return bridgeRes{status: NapiOK}, nil
		},
	}
	e := NewEngine(0, nil)
	start := time.Now()
	if _, err := e.awaitPromise(b, NapiValue(51)); err != errBridgeTimeout {
		t.Fatalf("want timeout, got %v", err)
	}
	if d := time.Since(start); d > 700*time.Millisecond {
		t.Fatalf("retry loop exceeded deadline: %v", d)
	}
	if attaches.Load() < 2 {
		t.Fatalf("expected retries, attaches=%d", attaches.Load())
	}
}
