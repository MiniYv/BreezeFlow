//go:build linux

package qq

// goqipc_linux_test.go — exercises a real unix socket (not net.Pipe) under a
// temp dir. It proves acceptGoqPipe round-trips wire/1 frames in both
// directions, matching the goq side's dial.

import (
	"net"
	"path/filepath"
	"testing"
	"time"

	"obrt/internal/session"
)

func TestGoqUnixSocketFrameRoundTrip(t *testing.T) {
	// Pin the socket path under t.TempDir so the test never touches the fixed
	// /tmp path and cannot collide with a live obrtd.
	t.Setenv("BF_GOQ_SOCK", filepath.Join(t.TempDir(), "goq.sock"))

	out := make(chan session.Conn, 1)
	errc := make(chan error, 1)
	go func() {
		conn, err := acceptGoqPipe()
		if err != nil {
			errc <- err
			return
		}
		out <- conn
	}()

	var cli net.Conn
	var err error
	deadline := time.Now().Add(3 * time.Second)
	for {
		cli, err = net.Dial("unix", goqPipePath())
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("dial %s: %v", goqPipePath(), err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	defer cli.Close()

	var srv session.Conn
	select {
	case srv = <-out:
	case e := <-errc:
		t.Fatalf("accept: %v", e)
	case <-time.After(3 * time.Second):
		t.Fatal("accept did not return")
	}
	defer srv.Close()

	cf := session.NewFrameConn(cli, "goq-cli", goqMaxFrame)

	// client -> server
	go func() { _ = cf.WriteFrame([]byte("hello")) }()
	raw, err := srv.ReadFrame()
	if err != nil {
		t.Fatalf("server read: %v", err)
	}
	if string(raw) != "hello" {
		t.Fatalf("server read %q, want hello", raw)
	}

	// server -> client
	go func() { _ = srv.WriteFrame([]byte("world")) }()
	raw, err = cf.ReadFrame()
	if err != nil {
		t.Fatalf("client read: %v", err)
	}
	if string(raw) != "world" {
		t.Fatalf("client read %q, want world", raw)
	}
}
