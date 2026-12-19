package main

// ipc_test.go — proves the pure-Go half (framing + dispatch + the self atom's
// fallback) works with the stub engine, i.e. without a live QQ or cgo.

import (
	"encoding/json"
	"net"
	"testing"
)

func TestFrameRoundTrip(t *testing.T) {
	cli, srv := net.Pipe()
	defer cli.Close()
	defer srv.Close()

	payload := []byte(`{"v":1,"t":"hello"}`)
	// net.Pipe is synchronous: the write blocks until the read runs, so write
	// from a goroutine.
	go func() {
		_ = newFrameConn(cli).WriteFrame(payload)
	}()
	got, err := newFrameConn(srv).ReadFrame()
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if string(got) != string(payload) {
		t.Fatalf("round-trip mismatch: got %q want %q", got, payload)
	}
}

func TestSelfAtomFallback(t *testing.T) {
	// Stub engine: every napi call fails, so the atom must fall back to the
	// uin the shell handed over.
	a := &selfAtom{napi: NewEngine(0, nil), selfUin: "0"}
	res, err := a.getSelfUin(nil)
	if err != nil {
		t.Fatalf("getSelfUin: %v", err)
	}
	info := res.(SelfInfo)
	if !info.OK || info.Uin != "0" {
		t.Fatalf("want ok uin 0, got %+v", info)
	}
	if want := "https://q1.qlogo.cn/g?b=qq&nk=0&s=100"; info.Avatar != want {
		t.Fatalf("want avatar %q, got %q", want, info.Avatar)
	}
}

func TestServeDispatch(t *testing.T) {
	cli, srv := net.Pipe()
	defer cli.Close()
	defer srv.Close()

	actions := map[string]Action{
		"getSelfUin": (&selfAtom{napi: NewEngine(0, nil), selfUin: "0"}).getSelfUin,
	}

	done := make(chan error, 1)
	go func() { done <- serve(srv, actions) }()

	// The server first writes a hello; read and discard it.
	hc := newFrameConn(cli)
	if _, err := hc.ReadFrame(); err != nil {
		t.Fatalf("read hello: %v", err)
	}

	// Send a command frame.
	body, _ := json.Marshal(commandBody{Action: "getSelfUin"})
	frameBytes, _ := json.Marshal(frame{V: 1, T: tCommand, ID: "r1", Body: body})
	if err := hc.WriteFrame(frameBytes); err != nil {
		t.Fatalf("write command: %v", err)
	}

	raw, err := hc.ReadFrame()
	if err != nil {
		t.Fatalf("read ack: %v", err)
	}
	var f frame
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatalf("unmarshal ack: %v", err)
	}
	var ack ackBody
	if err := json.Unmarshal(f.Body, &ack); err != nil {
		t.Fatalf("unmarshal ack body: %v", err)
	}
	if !ack.OK {
		t.Fatalf("ack not ok: %+v", ack)
	}
	var info SelfInfo
	if err := json.Unmarshal(ack.Data, &info); err != nil {
		t.Fatalf("unmarshal self info: %v", err)
	}
	if info.Uin != "0" {
		t.Fatalf("want uin 0, got %q", info.Uin)
	}

	cli.Close()
	<-done
}
