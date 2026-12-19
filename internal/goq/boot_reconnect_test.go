package main

// boot_reconnect_test.go — proves the reconnect loop hands the NEWLY dialed
// connection to serve after a drop, so the second hello write succeeds.

import (
	"encoding/json"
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
