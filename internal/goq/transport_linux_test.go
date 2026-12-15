//go:build linux

package main

// transport_linux_test.go — proves dialPipe connects to a unix socket and that
// wire/1 framing round-trips over it. The socket lives under t.TempDir so the
// test never touches the fixed /tmp path used in production.

import (
	"net"
	"path/filepath"
	"testing"
)

func TestDialPipeUnixSocket(t *testing.T) {
	path := filepath.Join(t.TempDir(), "goq.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	type result struct {
		c   net.Conn
		err error
	}
	accepted := make(chan result, 1)
	go func() {
		c, aerr := ln.Accept()
		accepted <- result{c: c, err: aerr}
	}()

	cli, err := dialPipe(path)
	if err != nil {
		t.Fatalf("dialPipe: %v", err)
	}
	defer cli.Close()

	r := <-accepted
	if r.err != nil {
		t.Fatalf("accept: %v", r.err)
	}
	defer r.c.Close()

	// wire/1 round-trip: client writes a frame, the server reads it back.
	writeErr := make(chan error, 1)
	go func() { writeErr <- newFrameConn(cli).WriteFrame([]byte(`{"v":1,"t":"hello"}`)) }()
	got, err := newFrameConn(r.c).ReadFrame()
	if err != nil {
		t.Fatalf("server read: %v", err)
	}
	if string(got) != `{"v":1,"t":"hello"}` {
		t.Fatalf("round-trip mismatch: got %q", got)
	}
	if err := <-writeErr; err != nil {
		t.Fatalf("client write: %v", err)
	}
}
