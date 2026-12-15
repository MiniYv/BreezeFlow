package qq

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"obrt/internal/model"
)

// Calls are driven through QQ's own main process: the manager asks the bridge
// to hand an AVApi/open request to the same handler the chat renderer uses, and
// the client then builds the AV window, loads the AVSDK plugin and sends the
// invite. This file never talks to the native AVSDK service directly.
const (
	// DefaultCallTimeout bounds how long a call may stay unconfirmed.
	DefaultCallTimeout = 30 * time.Second
	// callPollInterval/callPolls sample the client for an AV window after the
	// request was accepted.
	callPollInterval = 300 * time.Millisecond
	callPolls        = 10
	// hangupGrace bounds how long the window may take to disappear.
	hangupGrace = 4 * time.Second
)

// uidPattern is QQ's own spelling of a user id: u_ followed by a stable suffix.
var uidPattern = regexp.MustCompile(`^u_[A-Za-z0-9_-]{6,80}$`)

// CallManager owns the call lifecycle: one record per call_id, one active call
// per peer, deadlines and the projection into events.
type CallManager struct {
	svc    *Service
	invoke func(ctx context.Context, name string, args ...any) (map[string]any, error)
	emit   func(model.CallState)
	now    func() time.Time

	mu     sync.Mutex
	active map[string]*callRecord
	byPeer map[int64]string
	next   int64
}

// callRecord is the mutable side; CallState is what leaves the manager.
type callRecord struct {
	state    model.CallState
	options  model.CallOptions
	created  time.Time
	timer    *time.Timer
	finished bool
}

// NewCallManager wires the manager to the bridge service that owns the socket.
func NewCallManager(svc *Service) *CallManager {
	m := &CallManager{
		svc:    svc,
		emit:   func(model.CallState) {},
		now:    time.Now,
		active: map[string]*callRecord{},
		byPeer: map[int64]string{},
	}
	m.invoke = func(ctx context.Context, name string, args ...any) (map[string]any, error) {
		var out map[string]any
		if err := svc.Call(name, args...).Do(ctx, &out); err != nil {
			return nil, err
		}
		return out, nil
	}
	return m
}

// SetEmitter installs the subscriber for every state transition.
func (m *CallManager) SetEmitter(fn func(model.CallState)) {
	if fn == nil {
		fn = func(model.CallState) {}
	}
	m.emit = fn
}

// Start opens one outbound call. It returns as soon as the request left the
// host, with state "calling" only if the client really opened an AV window.
func (m *CallManager) Start(ctx context.Context, userID int64, opts model.CallOptions) (model.CallState, error) {
	if userID <= 0 {
		return model.CallState{}, errors.New("call: user_id must be positive")
	}
	media := opts.Media
	if media == "" {
		media = "audio"
	}
	if media != "audio" {
		return model.CallState{}, fmt.Errorf("call: media %q is not supported in phase 1 (audio only)", media)
	}
	uid := strings.TrimSpace(opts.UID)
	if uid != "" && !uidPattern.MatchString(uid) {
		return model.CallState{}, fmt.Errorf("call: uid %q is not a QQ user id", uid)
	}
	if uid == "" && m.svc != nil {
		// The host already owns a tested account-to-uid resolver (converter cache,
		// friend list, groups, profile). Reusing it keeps bf_call_start callable
		// with only a user_id, which is the OneBot contract.
		if got, err := m.svc.ResolveUID(strconv.FormatInt(userID, 10)); err == nil {
			uid = got
		}
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultCallTimeout
	}

	m.mu.Lock()
	if old, ok := m.byPeer[userID]; ok {
		m.mu.Unlock()
		return model.CallState{}, fmt.Errorf("call: peer %d already has active call %s", userID, old)
	}
	m.next++
	callID := fmt.Sprintf("bf-%d-%d", userID, m.next)
	state := model.CallState{
		CallID:    callID,
		UserID:    userID,
		Direction: "outgoing",
		State:     model.CallStateDialing,
		Message:   "request queued for QQ",
	}
	rec := &callRecord{state: state, options: opts, created: m.now()}
	m.active[callID] = rec
	m.byPeer[userID] = callID
	m.mu.Unlock()
	m.fire(state)

	payload := map[string]any{
		"call_id":    callID,
		"user_id":    userID,
		"uid":        uid,
		"media":      media,
		"timeout_ms": int64(timeout / time.Millisecond),
	}
	// Register the AVSDK listener so the hangup path (native quit/close) is ready
	// when the peer answers; the service may not be ready on a cold start, so
	// ignore the failure here.
	_, _ = m.invoke(ctx, "avsdkListen", nil)
	out, err := m.invoke(ctx, "bfAvCallStart", payload)
	if err != nil {
		return m.finish(rec, model.CallStateFailed, model.RetCallRefused, "QQ did not accept the call request: "+err.Error()), nil
	}
	if !boolField(out, "dispatched") {
		msg := "QQ main refused the AVApi/open request"
		if extra := stringField(out, "errs"); extra != "" {
			msg += ": " + extra
		}
		return m.finish(rec, model.CallStateFailed, model.RetCallRefused, msg), nil
	}

	// "calling" means the invite went out and the peer is ringing -- it does NOT
	// mean the peer answered. The AV window opening is the observable sign the
	// invite left this client; connected would require an AVSDK media session.
	//
	// The window either opens promptly after the AVApi dispatch or the electron
	// route did not actually open one (the goq build). Wait only a short budget,
	// capped by the caller's timeout, so an unconfirmed invite surfaces as an
	// honest "unverified" state instead of hanging until the HTTP deadline.
	waitBudget := time.Duration(callPolls) * callPollInterval
	if waitBudget <= 0 {
		waitBudget = callPollInterval
	}
	if timeout > 0 && timeout < waitBudget {
		waitBudget = timeout
	}
	probeCtx, cancel := context.WithTimeout(ctx, waitBudget)
	defer cancel()

	window := false
	var last map[string]any
	for {
		probe, perr := m.invoke(probeCtx, "bfAvCallState", nil)
		if perr == nil {
			last = probe
			if boolField(probe, "av_window") && boolField(probe, "visible") {
				window = true
				break
			}
		}
		if probeCtx.Err() != nil {
			break
		}
		select {
		case <-probeCtx.Done():
		case <-time.After(callPollInterval):
		}
	}
	if window {
		state = m.transition(rec, model.CallStateCalling, 0, "voice invite sent; peer ringing")
	} else {
		msg := "AV window did not open; invite not confirmed"
		if last != nil {
			msg += fmt.Sprintf(" (windows=%d)", intField(last, "windows"))
		}
		state = m.transition(rec, model.CallStateUnverified, model.RetCallUnverified, msg)
	}
	rec.timer = time.AfterFunc(timeout, func() { m.expire(callID) })
	return state, nil
}

// Hangup ends a call. It is idempotent: once the record is finished the same
// terminal state is reported back without another native request.
func (m *CallManager) Hangup(ctx context.Context, callID string) (model.CallState, error) {
	m.mu.Lock()
	rec, ok := m.active[callID]
	if !ok {
		m.mu.Unlock()
		return model.CallState{}, fmt.Errorf("call: unknown call_id %q", callID)
	}
	if rec.finished {
		state := rec.state
		m.mu.Unlock()
		return state, nil
	}
	if rec.timer != nil {
		rec.timer.Stop()
	}
	m.mu.Unlock()

	out, err := m.invoke(ctx, "bfAvCallHangup", map[string]any{"call_id": callID})
	msg := "call window quit/cancel dispatched"
	code := 0
	if err != nil {
		code = model.RetCallUnverified
		msg = "hangup could not reach QQ: " + err.Error()
	} else if !boolField(out, "dispatched") {
		code = model.RetCallUnverified
		msg = "no call window was open; nothing left to end"
	} else {
		// A dispatch alone is not an end: the call only counts as ended once the
		// AV window is gone or off screen.
		closed := false
		for i := 0; i < int(hangupGrace/callPollInterval); i++ {
			time.Sleep(callPollInterval)
			probe, perr := m.invoke(ctx, "bfAvCallState", nil)
			if perr != nil {
				continue
			}
			if !boolField(probe, "av_window") || !boolField(probe, "visible") {
				closed = true
				msg = "call window closed; hangup handed to AVSDK"
				break
			}
		}
		if !closed {
			code = model.RetCallUnverified
			msg = "hangup dispatched, but the call window stayed open"
		}
	}
	return m.finish(rec, model.CallStateHangup, code, msg), nil
}

// State returns the latest projection of one call.
func (m *CallManager) State(_ context.Context, callID string) (model.CallState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.active[callID]
	if !ok {
		return model.CallState{}, fmt.Errorf("call: unknown call_id %q", callID)
	}
	return rec.state, nil
}

// ApplyRemote folds a transition observed outside this host into the record.
func (m *CallManager) ApplyRemote(callID, state string, rawCode int, message string) {
	m.mu.Lock()
	rec, ok := m.active[callID]
	finished := rec != nil && rec.finished
	m.mu.Unlock()
	if !ok || finished {
		return
	}
	transitioned := m.transition(rec, state, rawCode, message)
	if transitioned.Terminal() {
		m.release(callID, rec)
	}
}

// transition updates the record and emits the event for a state change.
func (m *CallManager) transition(rec *callRecord, state string, code int, message string) model.CallState {
	m.mu.Lock()
	rec.state.State = state
	rec.state.RawCode = code
	rec.state.Message = message
	rec.state.Verified = state == model.CallStateCalling || state == model.CallStateConnected ||
		state == model.CallStateRinging
	out := rec.state
	m.mu.Unlock()
	m.fire(out)
	return out
}

// expire is the deadline watchdog: no native session before the deadline means
// the call stays unverified, and the peer slot is released for a retry.
func (m *CallManager) expire(callID string) {
	m.mu.Lock()
	rec, ok := m.active[callID]
	if !ok || rec.finished {
		m.mu.Unlock()
		return
	}
	if rec.state.State == model.CallStateCalling || rec.state.State == model.CallStateConnected {
		m.mu.Unlock()
		return
	}
	m.mu.Unlock()
	m.transition(rec, model.CallStateUnverified, model.RetCallUnverified,
		"no native call session was observed before the deadline")
	m.release(callID, rec)
}

// finish records a terminal state, stops its deadline and frees the peer slot.
func (m *CallManager) finish(rec *callRecord, state string, code int, message string) model.CallState {
	m.mu.Lock()
	if rec.finished {
		out := rec.state
		m.mu.Unlock()
		return out
	}
	if rec.timer != nil {
		rec.timer.Stop()
	}
	rec.state.State = state
	rec.state.RawCode = code
	rec.state.Message = message
	rec.state.Verified = code == 0 && (state == model.CallStateHangup || state == model.CallStateCalling || state == model.CallStateConnected)
	out := rec.state
	rec.finished = true
	delete(m.byPeer, out.UserID)
	m.mu.Unlock()
	m.fire(out)
	return out
}

// state reads a record without locking assumptions.
func (m *CallManager) state(rec *callRecord) model.CallState {
	m.mu.Lock()
	defer m.mu.Unlock()
	return rec.state
}

// release frees the peer slot but keeps the record for later State queries.
func (m *CallManager) release(callID string, rec *callRecord) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if rec == nil {
		return
	}
	if m.byPeer[rec.state.UserID] == callID {
		delete(m.byPeer, rec.state.UserID)
	}
}

// fire publishes one state to whoever subscribed (events projection).
func (m *CallManager) fire(state model.CallState) {
	if m.emit != nil {
		m.emit(state)
	}
}

// stringField reads one string field from a bridge answer.
func stringField(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

// boolField reads one boolean field from a bridge answer.
func boolField(m map[string]any, key string) bool {
	if m == nil {
		return false
	}
	switch v := m[key].(type) {
	case bool:
		return v
	case float64:
		return v != 0
	case int:
		return v != 0
	case int64:
		return v != 0
	case string:
		return v == "true" || v == "1"
	}
	return false
}

// intField reads one integer field from a bridge answer.
func intField(m map[string]any, key string) int {
	if m == nil {
		return 0
	}
	switch v := m[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case int64:
		return int(v)
	}
	return 0
}
