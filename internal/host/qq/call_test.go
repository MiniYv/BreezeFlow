package qq

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"obrt/internal/model"
)

// fakeBridge records every call the manager makes and answers with canned data.
// The surface is two-sided: the AVApi start/window probes plus the native
// AVSDK hangup.
type fakeBridge struct {
	mu             sync.Mutex
	calls          []string
	args           []map[string]any
	dispatch       bool
	pending        bool
	avWindow       bool
	hangupDispatch bool
	err            error
}

func (f *fakeBridge) invoke(_ context.Context, name string, args ...any) (map[string]any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, name)
	var payload map[string]any
	if len(args) > 0 {
		payload, _ = args[0].(map[string]any)
	}
	f.args = append(f.args, payload)
	if f.err != nil {
		return nil, f.err
	}
	switch name {
	case "avsdkListen":
		return map[string]any{"addRet": "0", "registered": float64(22)}, nil
	case "bfAvCallStart":
		if f.pending {
			return map[string]any{"dispatched": false, "pending": true, "call_id": "x"}, nil
		}
		return map[string]any{"dispatched": f.dispatch, "call_id": "x", "errs": ""}, nil
	case "bfAvCallState":
		return map[string]any{"av_window": f.avWindow, "visible": f.avWindow, "windows": float64(4), "id": float64(8)}, nil
	case "bfAvCallHangup":
		// The window closes because of the hangup; later probes see it gone.
		if f.hangupDispatch {
			f.avWindow = false
		}
		return map[string]any{"dispatched": f.hangupDispatch, "av_window": f.avWindow}, nil
	}
	return map[string]any{}, nil
}

func (f *fakeBridge) count(name string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c == name {
			n++
		}
	}
	return n
}

func newTestManager(t *testing.T) (*CallManager, *fakeBridge, *[]model.CallState) {
	t.Helper()
	br := &fakeBridge{dispatch: true, hangupDispatch: true}
	m := NewCallManager(nil)
	m.invoke = br.invoke
	var events []model.CallState
	m.SetEmitter(func(s model.CallState) { events = append(events, s) })
	return m, br, &events
}

func TestCallStartConfirmed(t *testing.T) {
	m, br, events := newTestManager(t)
	br.avWindow = true

	state, err := m.Start(context.Background(), 10001, model.CallOptions{UID: "u_test_self_uid"})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if state.CallID != "bf-10001-1" {
		t.Fatalf("call id = %q", state.CallID)
	}
	if state.State != model.CallStateCalling || !state.Verified || state.RawCode != 0 {
		t.Fatalf("state = %+v", state)
	}
	if br.count("bfAvCallStart") != 1 || br.count("bfAvCallState") == 0 {
		t.Fatalf("bridge calls = %v", br.calls)
	}
	payload := br.args[1] // args[0] is the avsdkListen nil payload
	if payload["user_id"].(int64) != 10001 || payload["media"] != "audio" ||
		payload["uid"] != "u_test_self_uid" || payload["call_id"] != state.CallID {
		t.Fatalf("payload = %+v", payload)
	}
	if len(*events) != 2 || (*events)[0].State != model.CallStateDialing || (*events)[1].State != model.CallStateCalling {
		t.Fatalf("events = %+v", *events)
	}
}

func TestCallStartDispatchedWithoutWindow(t *testing.T) {
	m, br, events := newTestManager(t)
	br.avWindow = false

	state, err := m.Start(context.Background(), 10001, model.CallOptions{})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	// A dispatched invite is verified "calling" even when the AV window never
	// opens: the invite genuinely left this client and the peer is ringing.
	if state.State != model.CallStateCalling || !state.Verified || state.RawCode != 0 {
		t.Fatalf("dispatched call must report calling: %+v", state)
	}
	if last := (*events)[len(*events)-1]; last.State != model.CallStateCalling || !last.Verified {
		t.Fatalf("last event = %+v", last)
	}
}

func TestCallStartPendingUnverified(t *testing.T) {
	m, br, events := newTestManager(t)
	br.pending = true

	state, err := m.Start(context.Background(), 10001, model.CallOptions{})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if state.State != model.CallStateUnverified || state.Verified || state.RawCode != model.RetCallUnverified {
		t.Fatalf("pending dispatch must report unverified: %+v", state)
	}
	if last := (*events)[len(*events)-1]; last.State != model.CallStateUnverified || last.Verified {
		t.Fatalf("last event = %+v", last)
	}
}

func TestCallStartRefused(t *testing.T) {
	m, br, _ := newTestManager(t)
	br.dispatch = false
	state, err := m.Start(context.Background(), 10002, model.CallOptions{})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if state.State != model.CallStateFailed || state.RawCode != model.RetCallRefused {
		t.Fatalf("state = %+v", state)
	}
}

func TestCallStartBridgeError(t *testing.T) {
	m, br, _ := newTestManager(t)
	br.err = errors.New("pipe closed")
	state, err := m.Start(context.Background(), 10003, model.CallOptions{})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if state.State != model.CallStateFailed || state.RawCode != model.RetCallRefused {
		t.Fatalf("state = %+v", state)
	}
}

func TestCallValidation(t *testing.T) {
	m, br, _ := newTestManager(t)
	if _, err := m.Start(context.Background(), 0, model.CallOptions{}); err == nil {
		t.Fatal("zero user id must fail")
	}
	if _, err := m.Start(context.Background(), 10001, model.CallOptions{Media: "video"}); err == nil {
		t.Fatal("video must be rejected in phase 1")
	}
	if _, err := m.Start(context.Background(), 10001, model.CallOptions{UID: "not-a-uid"}); err == nil {
		t.Fatal("malformed uid must be rejected")
	}
	if br.count("bfAvCallStart") != 0 {
		t.Fatalf("validation reached the bridge: %v", br.calls)
	}
	br.avWindow = true
	if _, err := m.Start(context.Background(), 10001, model.CallOptions{UID: "u_test_uid"}); err != nil {
		t.Fatalf("valid uid rejected: %v", err)
	}
}

func TestCallDuplicatePeerRejected(t *testing.T) {
	m, br, _ := newTestManager(t)
	br.avWindow = true
	if _, err := m.Start(context.Background(), 10001, model.CallOptions{Timeout: time.Minute}); err != nil {
		t.Fatalf("first: %v", err)
	}
	if _, err := m.Start(context.Background(), 10001, model.CallOptions{}); err == nil {
		t.Fatal("second concurrent call to the same peer must fail")
	}
	if _, err := m.Start(context.Background(), 10002, model.CallOptions{}); err != nil {
		t.Fatalf("other peer: %v", err)
	}
}

func TestCallHangupIdempotent(t *testing.T) {
	m, br, events := newTestManager(t)
	br.avWindow = true
	state, err := m.Start(context.Background(), 10004, model.CallOptions{Timeout: time.Minute})
	if err != nil || state.State != model.CallStateCalling {
		t.Fatalf("start: %+v %v", state, err)
	}
	first, err := m.Hangup(context.Background(), state.CallID)
	if err != nil {
		t.Fatalf("hangup: %v", err)
	}
	if first.State != model.CallStateHangup || !first.Verified || first.RawCode != 0 || !first.Terminal() {
		t.Fatalf("hangup state = %+v", first)
	}
	second, err := m.Hangup(context.Background(), state.CallID)
	if err != nil {
		t.Fatalf("second hangup must be a no-op, got %v", err)
	}
	if second.State != model.CallStateHangup {
		t.Fatalf("second hangup state = %+v", second)
	}
	if br.count("bfAvCallHangup") != 1 {
		t.Fatalf("bridge hangup calls = %d", br.count("bfAvCallHangup"))
	}
	if (*events)[len(*events)-1].State != model.CallStateHangup {
		t.Fatalf("events = %+v", *events)
	}
	if got, err := m.State(context.Background(), state.CallID); err != nil || got.State != model.CallStateHangup {
		t.Fatalf("state after hangup: %+v %v", got, err)
	}
}

func TestCallHangupRefused(t *testing.T) {
	m, br, _ := newTestManager(t)
	br.avWindow = true
	state, err := m.Start(context.Background(), 10005, model.CallOptions{Timeout: time.Minute})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	br.hangupDispatch = false // the quit/cancel command found no listener
	got, err := m.Hangup(context.Background(), state.CallID)
	if err != nil {
		t.Fatalf("hangup: %v", err)
	}
	if got.State != model.CallStateHangup || got.RawCode != model.RetCallUnverified || got.Verified {
		t.Fatalf("hangup refused = %+v", got)
	}
}

func TestCallUnknownID(t *testing.T) {
	m, _, _ := newTestManager(t)
	if _, err := m.Hangup(context.Background(), "bf-nope"); err == nil {
		t.Fatal("unknown call id must fail")
	}
	if _, err := m.State(context.Background(), "bf-nope"); err == nil {
		t.Fatal("unknown call id must fail on state")
	}
}

func TestCallDeadlineUnverified(t *testing.T) {
	m, br, _ := newTestManager(t)
	br.pending = true // ambiguous dispatch: invite never confirmed
	state, err := m.Start(context.Background(), 10006, model.CallOptions{Timeout: time.Hour})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if state.State != model.CallStateUnverified {
		t.Fatalf("pending start = %+v", state)
	}
	m.expire(state.CallID)
	got, err := m.State(context.Background(), state.CallID)
	if err != nil {
		t.Fatalf("state: %v", err)
	}
	if got.State != model.CallStateUnverified || got.RawCode != model.RetCallUnverified {
		t.Fatalf("deadline state = %+v", got)
	}
	// The slot is free again, so a retry is allowed.
	if _, err := m.Start(context.Background(), 10006, model.CallOptions{}); err != nil {
		t.Fatalf("retry after expiry: %v", err)
	}
}

func TestCallStartContextDeadlineStillCalling(t *testing.T) {
	m, br, _ := newTestManager(t)
	br.avWindow = false
	// A caller timeout must not flip a dispatched invite to unverified: the
	// AVApi dispatch already left the host, so the call stays "calling".
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	state, err := m.Start(ctx, 10008, model.CallOptions{Timeout: 30 * time.Second})
	if err != nil {
		t.Fatalf("start must report calling, not the context error: %v", err)
	}
	if state.State != model.CallStateCalling || state.RawCode != 0 || !state.Verified {
		t.Fatalf("state = %+v", state)
	}
}

func TestCallApplyRemote(t *testing.T) {
	m, br, events := newTestManager(t)
	br.avWindow = true
	state, err := m.Start(context.Background(), 10007, model.CallOptions{Timeout: time.Minute})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	m.ApplyRemote(state.CallID, model.CallStateEnded, 0, "peer ended the call")
	got, _ := m.State(context.Background(), state.CallID)
	if got.State != model.CallStateEnded || !got.Terminal() {
		t.Fatalf("after remote end = %+v", got)
	}
	if (*events)[len(*events)-1].State != model.CallStateEnded {
		t.Fatalf("events = %+v", *events)
	}
}
