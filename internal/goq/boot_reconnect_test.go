package main

// boot_reconnect_test.go — proves the reconnect loop hands the NEWLY dialed
// connection to serve after a drop, so the second hello write succeeds.

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"testing"
	"time"
)

func TestServeReconnectHandsNewConn(t *testing.T) {
	cli1, srv1 := net.Pipe()
	cli2, srv2 := net.Pipe()

	queue := []io.ReadWriteCloser{cli1, cli2}
	open := func() (io.ReadWriteCloser, error) {
		if len(queue) == 0 {
			return nil, nil // stop after both connections are served
		}
		c := queue[0]
		queue = queue[1:]
		return c, nil
	}

	done := make(chan struct{})
	go func() {
		serveReconnect(nil, map[string]Action{}, nil, open)
		close(done)
	}()

	// First connection: read its hello, then drop it so serve returns.
	assertHello(t, srv1)
	_ = srv1.Close()

	// Second connection: the loop must serve the NEW conn, not the stale one.
	assertHello(t, srv2)
	_ = srv2.Close()

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("reconnect loop did not stop after opener returned nil")
	}
}

func TestServeReconnectRetriesInitialOpenError(t *testing.T) {
	cli, srv := net.Pipe()
	calls := 0
	open := func() (io.ReadWriteCloser, error) {
		calls++
		switch calls {
		case 1:
			return nil, errors.New("pipe absent")
		case 2:
			return cli, nil
		default:
			return nil, nil
		}
	}
	done := make(chan struct{})
	go func() {
		serveReconnect(nil, map[string]Action{}, nil, open)
		close(done)
	}()

	// The first dial fails; the loop must keep retrying and serve the second.
	assertHello(t, srv)
	_ = srv.Close()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("reconnect loop did not stop after opener returned nil")
	}
	if calls < 2 {
		t.Fatalf("opener calls=%d, want at least 2", calls)
	}
}

func assertHello(t *testing.T, srv net.Conn) {
	t.Helper()
	raw, err := newFrameConn(srv).ReadFrame()
	if err != nil {
		t.Fatalf("read hello: %v", err)
	}
	var f frame
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatalf("unmarshal hello: %v", err)
	}
	if f.T != tHello {
		t.Fatalf("want hello frame, got %q", f.T)
	}
}

func TestServeReconnectDoesNotLeaveStaleEventWriter(t *testing.T) {
	events := make(chan []byte, 4)
	cli1, srv1 := net.Pipe()
	cli2, srv2 := net.Pipe()
	queue := []io.ReadWriteCloser{cli1, cli2}
	open := func() (io.ReadWriteCloser, error) {
		if len(queue) == 0 {
			return nil, nil
		}
		c := queue[0]
		queue = queue[1:]
		return c, nil
	}
	done := make(chan struct{})
	go func() {
		serveReconnect(nil, map[string]Action{}, events, open)
		close(done)
	}()
	assertHello(t, srv1)
	_ = srv1.Close()
	assertHello(t, srv2)
	// Old writer from connection 1 must have exited; this event belongs to
	// connection 2 and must not be swallowed by a stale goroutine.
	events <- []byte(`{"v":1,"t":"event","body":{"name":"onRecvMsg","payload":[]}}`)
	_ = srv2.SetReadDeadline(time.Now().Add(3 * time.Second))
	raw, err := newFrameConn(srv2).ReadFrame()
	if err != nil {
		t.Fatalf("new connection read event: %v", err)
	}
	var f frame
	if err := json.Unmarshal(raw, &f); err != nil || f.T != tEvent {
		t.Fatalf("want event frame, got %q err=%v", f.T, err)
	}
	_ = srv2.Close()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("reconnect loop did not stop")
	}
}
