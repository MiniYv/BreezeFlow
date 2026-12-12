package qq

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"testing"
	"time"

	"obrt/internal/session"
)

// fakeGoq plays the goq side of the pipe: it sends hello, then answers one
// command with a canned ack. It runs on the far end of a net.Pipe so the test
// needs no named pipe or live QQ.
type fakeGoq struct {
	fc session.Conn
}

func newFakeGoq(g *goqClient, t *testing.T) *fakeGoq {
	t.Helper()
	goqEnd, obrtdEnd := net.Pipe()
	t.Cleanup(func() { _ = goqEnd.Close() })
	g.attach(session.NewFrameConn(obrtdEnd, "goq-test", goqMaxFrame))
	return &fakeGoq{fc: session.NewFrameConn(goqEnd, "goq-test", goqMaxFrame)}
}

// hello writes the wire/1 hello goq sends on connect.
func (f *fakeGoq) hello() error {
	body, _ := json.Marshal(map[string]any{"protocol": "wire/1", "features": []string{"goq"}})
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

func waitReady(t *testing.T, g *goqClient) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for !g.Ready() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !g.Ready() {
		t.Fatal("goq client never became ready")
	}
}

func TestGoqCallNotConnected(t *testing.T) {
	g := newGoqClient()
	_, err := g.Call(context.Background(), "getSelfUin", nil)
	if !errors.Is(err, errGoqUnavailable) {
		t.Fatalf("want errGoqUnavailable, got %v", err)
	}
}

func TestGoqCallRoundTrip(t *testing.T) {
	g := newGoqClient()
	f := newFakeGoq(g, t)
	if err := f.hello(); err != nil {
		t.Fatalf("hello: %v", err)
	}
	waitReady(t, g)

	// net.Pipe is synchronous: g.Call blocks until the fake reads the command,
	// so the fake's read+ack runs in its own goroutine.
	ackErr := make(chan error, 1)
	go func() { ackErr <- f.ack(true, map[string]any{"ok": true, "uin": "0"}, "") }()

	var out struct {
		OK  bool   `json:"ok"`
		Uin string `json:"uin"`
	}
	data, err := g.Call(context.Background(), "getSelfUin", nil)
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if err := <-ackErr; err != nil {
		t.Fatalf("fake ack: %v", err)
	}
	if !out.OK || out.Uin != "0" {
		t.Fatalf("want uin 0, got %+v", out)
	}
}

func TestGoqCallUnknownAction(t *testing.T) {
	g := newGoqClient()
	f := newFakeGoq(g, t)
	if err := f.hello(); err != nil {
		t.Fatalf("hello: %v", err)
	}
	waitReady(t, g)

	go func() { _ = f.ack(false, nil, "unknown action: sendMsg") }()
	_, err := g.Call(context.Background(), "sendMsg", nil)
	if err == nil || err.Error() != "sendMsg: unknown action: sendMsg" {
		t.Fatalf("want unknown action error, got %v", err)
	}
}

func TestGoqAttachSwapsConnection(t *testing.T) {
	g := newGoqClient()
	f1 := newFakeGoq(g, t)
	if err := f1.hello(); err != nil {
		t.Fatalf("f1 hello: %v", err)
	}
	waitReady(t, g)

	// A second goq connects: attach must retire f1's connection and reset ready.
	f2 := newFakeGoq(g, t)
	if g.Ready() {
		t.Fatal("ready must reset when the connection is swapped")
	}
	// The retired connection is closed, so the fake goq end cannot write.
	if err := f1.fc.WriteFrame([]byte(`{}`)); err == nil {
		t.Fatal("retired connection should be closed")
	}

	// A send after the swap targets the new connection.
	if err := f2.hello(); err != nil {
		t.Fatalf("f2 hello: %v", err)
	}
	waitReady(t, g)
	ackErr := make(chan error, 1)
	go func() { ackErr <- f2.ack(true, map[string]any{"ok": true, "uin": "2"}, "") }()
	data, err := g.Call(context.Background(), "getSelfUin", nil)
	if err != nil {
		t.Fatalf("call after swap: %v", err)
	}
	if err := <-ackErr; err != nil {
		t.Fatalf("f2 ack: %v", err)
	}
	var out struct {
		Uin string `json:"uin"`
	}
	if err := json.Unmarshal(data, &out); err != nil || out.Uin != "2" {
		t.Fatalf("want uin 2, got %q err=%v", out.Uin, err)
	}
}

func TestGoqAttachFailsPending(t *testing.T) {
	g := newGoqClient()
	f := newFakeGoq(g, t)
	if err := f.hello(); err != nil {
		t.Fatalf("hello: %v", err)
	}
	waitReady(t, g)

	// Send a command whose frame the fake reads (unblocking the write) but never
	// acks, so it stays pending when the connection is swapped.
	readErr := make(chan error, 1)
	go func() { _, err := f.fc.ReadFrame(); readErr <- err }()
	id, ch, err := g.send("getSelfUin", nil)
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if id == "" {
		t.Fatal("empty command id")
	}

	// The swap must fail the pending command, not leave it hanging.
	_ = newFakeGoq(g, t)
	select {
	case ack := <-ch:
		if ack.OK || ack.Err != errGoqUnavailable.Error() {
			t.Fatalf("pending command must fail on swap, got ok=%v err=%q", ack.OK, ack.Err)
		}
	case <-time.After(time.Second):
		t.Fatal("pending command was not failed on swap")
	}
	if err := <-readErr; err != nil {
		t.Fatalf("fake read: %v", err)
	}
}
