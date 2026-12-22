package qq

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strconv"
	"testing"
	"time"

	"obrt/internal/session"
)

// fakeGoq plays the goq side of the pipe: it sends hello, then answers commands
// with a canned ack. It runs on the far end of a net.Pipe so the test needs no
// named pipe or live QQ.
type fakeGoq struct {
	fc  session.Conn
	pid uint32
}

func newFakeGoq(h *goqHub, t *testing.T) *fakeGoq {
	t.Helper()
	goqEnd, obrtdEnd := net.Pipe()
	t.Cleanup(func() { _ = goqEnd.Close() })
	h.attach(session.NewFrameConn(obrtdEnd, "goq-test", goqMaxFrame))
	return &fakeGoq{fc: session.NewFrameConn(goqEnd, "goq-test", goqMaxFrame), pid: 1}
}

// hello writes the wire/1 hello goq sends on connect, carrying uin/pid.
func (f *fakeGoq) hello(uin int64) error {
	body, _ := json.Marshal(goqHello{Protocol: "wire/1", Features: []string{"goq"}, UIN: strconv.FormatInt(uin, 10), PID: f.pid})
	frame, _ := json.Marshal(goqFrame{V: 1, T: goqTHello, Body: body})
	return f.fc.WriteFrame(frame)
}

// ack reads the next command and answers it with a goq ackBody-shaped reply,
// matching what goq's dispatch writes.
func (f *fakeGoq) ack(ok bool, data any, errStr string) error {
	raw, err := f.fc.ReadFrame()
	if err != nil {
		return err
	}
	var frm goqFrame
	if err := json.Unmarshal(raw, &frm); err != nil {
		return err
	}
	ack := goqAck{OK: ok, Err: errStr}
	if data != nil {
		b, err := json.Marshal(data)
		if err != nil {
			return err
		}
		ack.Data = b
	}
	body, _ := json.Marshal(ack)
	reply, _ := json.Marshal(goqFrame{V: 1, T: goqTAck, ID: frm.ID, Body: body})
	return f.fc.WriteFrame(reply)
}

func waitReady(t *testing.T, h *goqHub, uin int64) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for !h.Ready(uin) && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !h.Ready(uin) {
		t.Fatalf("goq client for uin %d never became ready", uin)
	}
}

func TestGoqCallNotConnected(t *testing.T) {
	h := newGoqHub()
	_, err := h.Call(context.Background(), 100001, "getSelfUin", nil)
	if !errors.Is(err, errGoqUnavailable) {
		t.Fatalf("want errGoqUnavailable, got %v", err)
	}
}

func TestGoqCallRoundTrip(t *testing.T) {
	h := newGoqHub()
	f := newFakeGoq(h, t)
	if err := f.hello(100001); err != nil {
		t.Fatalf("hello: %v", err)
	}
	waitReady(t, h, 100001)

	// net.Pipe is synchronous: Call blocks until the fake reads the command, so
	// the fake's read+ack runs in its own goroutine.
	ackErr := make(chan error, 1)
	go func() { ackErr <- f.ack(true, map[string]any{"ok": true, "uin": "100001"}, "") }()

	var out struct {
		OK  bool   `json:"ok"`
		Uin string `json:"uin"`
	}
	data, err := h.Call(context.Background(), 100001, "getSelfUin", nil)
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if err := <-ackErr; err != nil {
		t.Fatalf("fake ack: %v", err)
	}
	if !out.OK || out.Uin != "100001" {
		t.Fatalf("want uin 100001, got %+v", out)
	}
}

func TestGoqCallUnknownAction(t *testing.T) {
	h := newGoqHub()
	f := newFakeGoq(h, t)
	if err := f.hello(100001); err != nil {
		t.Fatalf("hello: %v", err)
	}
	waitReady(t, h, 100001)

	go func() { _ = f.ack(false, nil, "unknown action: sendMsg") }()
	_, err := h.Call(context.Background(), 100001, "sendMsg", nil)
	if err == nil || err.Error() != "sendMsg: unknown action: sendMsg" {
		t.Fatalf("want unknown action error, got %v", err)
	}
}

// TestGoqDuplicatePIDPrefersBoundConnection covers the late-injection case
// where one QQ process leaves a pending duplicate hello beside its live bound
// connection. PID routing must pick the bound one instead of the stale half.
func TestGoqDuplicatePIDPrefersBoundConnection(t *testing.T) {
	h := newGoqHub()
	h.SetBinder(func(uin int64) string { return "qq-" + strconv.FormatInt(uin, 10) })

	stale := newFakeGoq(h, t)
	stale.pid = 4242
	if err := stale.hello(0); err != nil {
		t.Fatalf("stale hello: %v", err)
	}
	deadline := time.Now().Add(time.Second)
	for h.connForPID(4242) == nil && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if h.connForPID(4242) == nil {
		t.Fatal("pending duplicate connection was not registered")
	}

	live := newFakeGoq(h, t)
	live.pid = 4242
	if err := live.hello(100001); err != nil {
		t.Fatalf("live hello: %v", err)
	}
	waitReady(t, h, 100001)
	h.mu.Lock()
	bound := h.byUin[100001]
	h.mu.Unlock()
	if bound == nil {
		t.Fatal("live connection not bound")
	}
	if got := h.connForPID(4242); got != bound {
		t.Fatalf("connForPID picked stale connection %p, want bound %p", got, bound)
	}
}

// TestGoqMultiConnectionBindByUin binds two fake accounts to two instances and
// proves commands route independently, never cross-binding.
func TestGoqMultiConnectionBindByUin(t *testing.T) {
	h := newGoqHub()
	h.SetBinder(func(uin int64) string {
		switch uin {
		case 100001:
			return "qq-100001"
		case 200002:
			return "qq-200002"
		}
		return ""
	})

	f1 := newFakeGoq(h, t)
	if err := f1.hello(100001); err != nil {
		t.Fatalf("f1 hello: %v", err)
	}
	f2 := newFakeGoq(h, t)
	if err := f2.hello(200002); err != nil {
		t.Fatalf("f2 hello: %v", err)
	}
	waitReady(t, h, 100001)
	waitReady(t, h, 200002)

	if got := h.BoundInstance(100001); got != "qq-100001" {
		t.Fatalf("uin 100001 bound to %q, want qq-100001", got)
	}
	if got := h.BoundInstance(200002); got != "qq-200002" {
		t.Fatalf("uin 200002 bound to %q, want qq-200002", got)
	}

	// Each account answers its own command with its own uin.
	a1 := make(chan error, 1)
	go func() { a1 <- f1.ack(true, map[string]any{"uin": "100001"}, "") }()
	var out1 struct {
		Uin string `json:"uin"`
	}
	if _, err := h.Call(context.Background(), 100001, "getSelfUin", nil); err != nil {
		t.Fatalf("call uin 100001: %v", err)
	}
	_ = out1
	if err := <-a1; err != nil {
		t.Fatalf("f1 ack: %v", err)
	}

	a2 := make(chan error, 1)
	go func() { a2 <- f2.ack(true, map[string]any{"uin": "200002"}, "") }()
	var out2 struct {
		Uin string `json:"uin"`
	}
	data, err := h.Call(context.Background(), 200002, "getSelfUin", nil)
	if err != nil {
		t.Fatalf("call uin 200002: %v", err)
	}
	_ = json.Unmarshal(data, &out2)
	if err := <-a2; err != nil {
		t.Fatalf("f2 ack: %v", err)
	}
	if out2.Uin != "200002" {
		t.Fatalf("want uin 200002 on its own conn, got %q", out2.Uin)
	}
}

// TestGoqPendingThenBind covers uin==0 stays pending, then binds once a uin
// appears through BindByPID.
func TestGoqPendingThenBind(t *testing.T) {
	h := newGoqHub()
	h.SetBinder(func(uin int64) string { return "qq-" + strconv.FormatInt(uin, 10) })

	f := newFakeGoq(h, t)
	f.pid = 42
	if err := f.hello(0); err != nil {
		t.Fatalf("hello uin=0: %v", err)
	}
	// Give the serve loop a moment to record the pending connection.
	time.Sleep(20 * time.Millisecond)
	if h.Ready(100001) {
		t.Fatal("connection must not be ready before a uin is bound")
	}

	instance, err := h.BindByPID(42, 100001)
	if err != nil {
		t.Fatalf("BindByPID: %v", err)
	}
	if instance != "qq-100001" {
		t.Fatalf("bound instance %q, want qq-100001", instance)
	}
	waitReady(t, h, 100001)

	ackErr := make(chan error, 1)
	go func() { ackErr <- f.ack(true, map[string]any{"ok": true}, "") }()
	if _, err := h.Call(context.Background(), 100001, "status", nil); err != nil {
		t.Fatalf("call after bind: %v", err)
	}
	if err := <-ackErr; err != nil {
		t.Fatalf("ack: %v", err)
	}
}

// TestGoqBindByPIDUnknownPID fails cleanly when no pending connection matches.
func TestGoqBindByPIDUnknownPID(t *testing.T) {
	h := newGoqHub()
	if _, err := h.BindByPID(1234, 100001); err == nil {
		t.Fatal("want error for unknown pid")
	}
}

// TestGoqLoginSwitchRebind covers a connection whose hello later announces a
// different uin: the binding must move, never keep the old uin.
func TestGoqLoginSwitchRebind(t *testing.T) {
	h := newGoqHub()
	h.SetBinder(func(uin int64) string { return "qq-" + strconv.FormatInt(uin, 10) })

	f := newFakeGoq(h, t)
	if err := f.hello(100001); err != nil {
		t.Fatalf("first hello: %v", err)
	}
	waitReady(t, h, 100001)
	if got := h.BoundInstance(100001); got != "qq-100001" {
		t.Fatalf("first bind %q", got)
	}

	// The same connection re-announces a different uin after a login switch.
	if err := f.hello(200002); err != nil {
		t.Fatalf("second hello: %v", err)
	}
	waitReady(t, h, 200002)
	if got := h.BoundInstance(200002); got != "qq-200002" {
		t.Fatalf("rebind instance %q, want qq-200002", got)
	}
	if h.BoundInstance(100001) != "" {
		t.Fatal("old uin must be unbound after a login switch")
	}
}

// TestGoqDuplicateConnectionTakesOver documents the same-uin policy: the newest
// connection wins and the stale one is retired, never cross-binding.
func TestGoqDuplicateConnectionTakesOver(t *testing.T) {
	h := newGoqHub()
	f1 := newFakeGoq(h, t)
	if err := f1.hello(100001); err != nil {
		t.Fatalf("f1 hello: %v", err)
	}
	waitReady(t, h, 100001)

	// Remember the first connection so the test can wait for its retirement
	// below; a live net.Pipe closes asynchronously from the bound side.
	h.mu.Lock()
	var f1conn *goqConn
	for c := range h.conns {
		f1conn = c
	}
	h.mu.Unlock()
	if f1conn == nil {
		t.Fatal("no connection bound after first hello")
	}

	// A second connection announces the same uin; it must take over.
	f2 := newFakeGoq(h, t)
	if err := f2.hello(100001); err != nil {
		t.Fatalf("f2 hello: %v", err)
	}
	waitReady(t, h, 100001)

	// The retired connection is closed before its write side reports failure.
	select {
	case <-f1conn.done:
	case <-time.After(time.Second):
		t.Fatal("retired connection was never closed")
	}
	if err := f1.fc.WriteFrame([]byte(`{}`)); err == nil {
		t.Fatal("retired connection should be closed")
	}

	// Commands now target the new connection.
	ackErr := make(chan error, 1)
	go func() { ackErr <- f2.ack(true, map[string]any{"ok": true}, "") }()
	if _, err := h.Call(context.Background(), 100001, "status", nil); err != nil {
		t.Fatalf("call after takeover: %v", err)
	}
	if err := <-ackErr; err != nil {
		t.Fatalf("f2 ack: %v", err)
	}
}

// TestGoqTakeoverFailsPending proves a same-uin takeover fails the stale
// connection's in-flight commands instead of leaving them hanging.
func TestGoqTakeoverFailsPending(t *testing.T) {
	h := newGoqHub()
	f1 := newFakeGoq(h, t)
	if err := f1.hello(100001); err != nil {
		t.Fatalf("hello: %v", err)
	}
	waitReady(t, h, 100001)

	// Send a command whose frame the fake reads (unblocking the write) but never
	// acks, so it stays pending when the connection is taken over.
	readErr := make(chan error, 1)
	go func() { _, err := f1.fc.ReadFrame(); readErr <- err }()
	conn := h.connForUin(100001)
	if conn == nil {
		t.Fatal("no connection bound to uin 100001")
	}
	id, ch, err := conn.send("getSelfUin", nil)
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if id == "" {
		t.Fatal("empty command id")
	}

	// A second connection for the same uin takes over and fails the pending one.
	f2 := newFakeGoq(h, t)
	if err := f2.hello(100001); err != nil {
		t.Fatalf("f2 hello: %v", err)
	}

	select {
	case ack := <-ch:
		if ack.OK || ack.Err != errGoqUnavailable.Error() {
			t.Fatalf("pending command must fail on takeover, got ok=%v err=%q", ack.OK, ack.Err)
		}
	case <-time.After(time.Second):
		t.Fatal("pending command was not failed on takeover")
	}
	if err := <-readErr; err != nil {
		t.Fatalf("fake read: %v", err)
	}
}
