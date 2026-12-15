package main

// callback.go — the Go half of the napi callback event channel.
//
// A native callback (napi_create_function) runs on the JS thread whenever QQ
// invokes it. The C shell serializes the callback's arguments into the shared
// goq_evt_chan ring and bumps write_seq. Go drains that ring on one pump
// goroutine and routes each event to the waiter that registered the callback
// id. Promise await uses one waiter per pending promise; the 17 listener
// callbacks reuse the same channel with persistent handlers in a later stage.

import (
	"fmt"
	"sync"
	"time"
)

// ArgKind tags one serialized callback argument.
type ArgKind uint32

const (
	ArgUndefined ArgKind = iota
	ArgNull
	ArgBool
	ArgNumber
	ArgString
	ArgObject
	ArgFunction
)

// CallbackArg is one decoded callback argument. Which field is live depends on
// Kind: Ref for object/function, Str for string, I32 for bool/number. A
// primitive is NOT pinned as a reference (the C side inlines its bytes); only
// objects and functions carry a Ref so they survive the detour's handle scope.
type CallbackArg struct {
	Kind ArgKind
	Ref  NapiValue // pinned napi_ref for object/function
	I32  int32     // bool (0/1) or integral number
	Str  string    // string value
}

// CallbackEvent is one decoded callback invocation.
type CallbackEvent struct {
	CallbackID uint32
	Args       []CallbackArg
}

// callbackHub routes callback events to the waiters that registered their
// callback id. There is one hub per bridge (one napi_env per process). Two
// kinds of registrant: one-shot waiters (Promise await) and persistent
// handlers (the 17 msg listeners, group/buddy notify listeners) that run on
// every invocation for the life of the process.
type callbackHub struct {
	mu         sync.Mutex
	waiters    map[uint32]chan *CallbackEvent
	handlers   map[uint32]func(*CallbackEvent)
	nextID     uint32
	listenerCh chan *CallbackEvent // serialized listener handler queue
}

func newCallbackHub() *callbackHub {
	h := &callbackHub{
		waiters:    make(map[uint32]chan *CallbackEvent),
		handlers:   make(map[uint32]func(*CallbackEvent)),
		listenerCh: make(chan *CallbackEvent, 256),
	}
	go h.listenerLoop()
	return h
}

// listenerLoop runs every persistent handler on one goroutine, serialized so
// handlers that bridge napi calls never fan out into concurrent submits that
// would queue on the single bridge slot and time out. It never waits for atom
// dispatches: long atom awaits must not delay the event stream.
func (h *callbackHub) listenerLoop() {
	for ev := range h.listenerCh {
		h.mu.Lock()
		fn := h.handlers[ev.CallbackID]
		h.mu.Unlock()
		if fn != nil {
			fn(ev)
		}
	}
}

// registerHandler reserves a fresh callback id bound to a persistent handler.
// The id is the value the C shell stores as the napi callback's user-data
// pointer; it must be unique for the life of the process and is never released.
func (h *callbackHub) registerHandler(fn func(*CallbackEvent)) uint32 {
	h.mu.Lock()
	defer h.mu.Unlock()
	id := h.nextID
	h.nextID++
	h.handlers[id] = fn
	return id
}

// register reserves a fresh callback id and returns its wait channel. The id is
// the value the C shell stores as the napi callback's user-data pointer, so it
// must be unique for the life of the process.
func (h *callbackHub) register() (uint32, chan *CallbackEvent) {
	h.mu.Lock()
	defer h.mu.Unlock()
	id := h.nextID
	h.nextID++
	ch := make(chan *CallbackEvent, 1)
	h.waiters[id] = ch
	return id, ch
}

func (h *callbackHub) unregister(id uint32) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.waiters, id)
}

// deliver runs one event: a persistent handler (listener) runs on the pump
// goroutine; otherwise the event goes to a one-shot waiter (Promise await). It
// never blocks: a waiter whose buffer already holds an event drops the delivery.
func (h *callbackHub) deliver(ev *CallbackEvent) {
	h.mu.Lock()
	fn := h.handlers[ev.CallbackID]
	ch := h.waiters[ev.CallbackID]
	diagLog(fmt.Sprintf("deliver cb_id=%d fn=%v ch=%v", ev.CallbackID, fn != nil, ch != nil))
	h.mu.Unlock()
	if fn != nil {
		// Queue for the serialized listener worker: never block the pump, and
		// never fan out into concurrent bridge submits.
		select {
		case h.listenerCh <- ev:
		default:
		}
		return
	}
	if ch == nil {
		return
	}
	select {
	case ch <- ev:
		diagLog(fmt.Sprintf("deliver sent cb_id=%d to waiter", ev.CallbackID))
	default:
		diagLog(fmt.Sprintf("deliver dropped cb_id=%d (waiter buffer full)", ev.CallbackID))
	}
}

// startPump drains the shared event channel on one goroutine. It is started
// once when the bridge is handed over; the loop exits only when readEvent
// returns an error (bridge torn down, or the !cgo build with no readEvent).
func (b *Bridge) startPump() {
	if b.readEvent == nil || b.hub == nil {
		return
	}
	go func() {
		for {
			ev, err := b.readEvent()
			if err != nil {
				return
			}
			b.hub.deliver(ev)
		}
	}()
}

// AwaitPromise resolves a promise by wiring promise.then(cb) with a fresh
// callback and blocking until the callback fires. It returns the resolve value
// as a NapiValue: for an object that is the pinned reference straight out of
// the event; for a primitive it is a freshly re-created reference, so the
// caller keeps reading through the bridge unchanged. Rejection is not wired in
// this stage, so a rejected promise surfaces as a timeout.
func (e *Engine) AwaitPromise(promise NapiValue) (NapiValue, error) {
	br := currentBridge()
	if br == nil || br.submit == nil || br.readEvent == nil || br.hub == nil {
		return 0, ErrNoBridge
	}
	return e.awaitPromise(br, promise)
}

// AwaitPromiseTimeout bounds one promise await by timeout instead of the
// bridge-wide default, so a fill loop can keep a short budget.
func (e *Engine) AwaitPromiseTimeout(promise NapiValue, timeout time.Duration) (NapiValue, error) {
	br := currentBridge()
	if br == nil || br.submit == nil || br.readEvent == nil || br.hub == nil {
		return 0, ErrNoBridge
	}
	return e.awaitPromiseTimeout(br, promise, timeout)
}

// awaitRetryInterval re-attaches .then while waiting. A promise that settled
// while its reaction was queued fires the new reaction immediately.
var awaitRetryInterval = 2 * time.Second

func (e *Engine) awaitPromise(br *Bridge, promise NapiValue) (NapiValue, error) {
	return e.awaitPromiseTimeout(br, promise, br.timeout)
}

func (e *Engine) awaitPromiseTimeout(br *Bridge, promise NapiValue, timeout time.Duration) (NapiValue, error) {
	resID, resCh := br.hub.register()
	defer br.hub.unregister(resID)
	rejID, rejCh := br.hub.register()
	defer br.hub.unregister(rejID)

	var attachRef NapiValue
	defer func() { release(attachRef) }()
	attach := func() error {
		// One bridge call does resolve/reject CreateFunction + then lookup +
		// then call (FNAwait), so an await attach is one submitC. Keep the
		// derived promise ref alive until the next attach or return.
		r, err := br.submitOne(FNAwait, bridgeArgs{v0: promise, i32: int32(resID), v1: NapiValue(rejID)})
		if err != nil {
			return err
		}
		if attachRef != 0 {
			release(attachRef)
		}
		attachRef = r.value
		if r.status != NapiOK {
			return fmt.Errorf("attach status=%d", int(r.status))
		}
		return nil
	}
	t0 := time.Now()
	deadline := t0.Add(timeout)
	attachErrs := 0
	for {
		err := attach()
		if err == nil {
			break
		}
		attachErrs++
		if attachErrs <= 3 || attachErrs%10 == 0 {
			diagLog(fmt.Sprintf("awaitPromise id=%d attach err=%v n=%d", resID, err, attachErrs))
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			diagLog(fmt.Sprintf("awaitPromise id=%d timeout after=%dms retries=0 attach_errs=%d", resID, time.Since(t0).Milliseconds(), attachErrs))
			return 0, errBridgeTimeout
		}
		if timeout > submitTimeout+500*time.Millisecond && remaining <= submitTimeout+500*time.Millisecond {
			time.Sleep(remaining)
			diagLog(fmt.Sprintf("awaitPromise id=%d timeout after=%dms retries=0 attach_errs=%d", resID, time.Since(t0).Milliseconds(), attachErrs))
			return 0, errBridgeTimeout
		}
		time.Sleep(100 * time.Millisecond)
	}
	diagLog(fmt.Sprintf("awaitPromise id=%d then registered, waiting", resID))

	var ev *CallbackEvent
	attempt := 0
	for ev == nil {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			diagLog(fmt.Sprintf("awaitPromise id=%d timeout after=%dms retries=%d", resID, time.Since(t0).Milliseconds(), attempt))
			return 0, errBridgeTimeout
		}
		wait := remaining
		if wait > awaitRetryInterval {
			wait = awaitRetryInterval
		}
		timer := time.NewTimer(wait)
		select {
		case ev = <-resCh:
			timer.Stop()
			continue
		case ev = <-rejCh:
			timer.Stop()
			if len(ev.Args) > 0 {
				if rv, rerr := e.argToValue(ev.Args[0]); rerr == nil && rv != 0 {
					release(rv)
				}
			}
			diagLog(fmt.Sprintf("awaitPromise id=%d rejected after=%dms retries=%d", resID, time.Since(t0).Milliseconds(), attempt))
			return 0, errPromiseRejected
		case <-timer.C:
		}
		remaining = time.Until(deadline)
		// Keep the total wait bounded: only re-attach when another submit
		// plus margin still fits before the deadline (short test timeouts
		// have no room for the margin, so they retry while time remains).
		if timeout > submitTimeout+500*time.Millisecond &&
			remaining <= submitTimeout+500*time.Millisecond {
			continue
		}
		attempt++
		diagLog(fmt.Sprintf("awaitPromise id=%d retry=%d after=%dms", resID, attempt, time.Since(t0).Milliseconds()))
		if err := attach(); err != nil {
			diagLog(fmt.Sprintf("awaitPromise id=%d retry err=%v", resID, err))
		}
	}

	diagLog(fmt.Sprintf("awaitPromise id=%d got event argc=%d after=%dms retries=%d", resID, len(ev.Args), time.Since(t0).Milliseconds(), attempt))
	if len(ev.Args) == 0 {
		return e.Undefined()
	}
	v, err := e.argToValue(ev.Args[0])
	diagLog(fmt.Sprintf("awaitPromise id=%d argToValue done err=%v", resID, err))
	return v, err
}

// argToValue turns a decoded callback argument back into a napi value usable
// through the bridge. Objects/functions already carry a pinned ref; primitives
// are re-created (strings and numbers are value types, so an equivalent fresh
// value is indistinguishable to the caller).
func (e *Engine) argToValue(a CallbackArg) (NapiValue, error) {
	switch a.Kind {
	case ArgObject, ArgFunction:
		return a.Ref, nil
	case ArgString:
		return e.String(a.Str)
	case ArgNumber:
		return e.Int32(a.I32)
	case ArgBool:
		if a.I32 != 0 {
			return e.Int32(1)
		}
		return e.Int32(0)
	case ArgNull:
		return e.Null()
	default: // ArgUndefined
		return e.Undefined()
	}
}
