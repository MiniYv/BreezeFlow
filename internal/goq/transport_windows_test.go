//go:build windows

package main

// transport_windows_test.go — proves a pending Read does not block a Write on
// the overlapped goq pipe client.

import (
	"fmt"
	"io"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestPipeWriteWhileReadPending(t *testing.T) {
	name := fmt.Sprintf(`\\.\pipe\breezeflow-test-%d-%d`, os.Getpid(), time.Now().UnixNano())
	pathp, err := windows.UTF16PtrFromString(name)
	if err != nil {
		t.Fatal(err)
	}
	srvh, err := windows.CreateNamedPipe(pathp,
		windows.PIPE_ACCESS_DUPLEX|windows.FILE_FLAG_OVERLAPPED,
		windows.PIPE_TYPE_BYTE|windows.PIPE_READMODE_BYTE,
		1, 4096, 4096, 0, nil)
	if err != nil {
		t.Skipf("create test pipe: %v", err)
	}

	connected := make(chan error, 1)
	go func() {
		var ov windows.Overlapped
		err := windows.ConnectNamedPipe(srvh, &ov)
		if err == windows.ERROR_IO_PENDING {
			var done uint32
			err = windows.GetOverlappedResult(srvh, &ov, &done, true)
		}
		if err == windows.ERROR_PIPE_CONNECTED {
			err = nil
		}
		connected <- err
	}()

	var cli io.ReadWriteCloser
	for i := 0; i < 100; i++ {
		cli, err = openPipePath(name)
		if err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil {
		_ = windows.CloseHandle(srvh)
		t.Fatalf("dial pipe: %v", err)
	}
	defer cli.Close()
	if err := <-connected; err != nil {
		_ = windows.CloseHandle(srvh)
		t.Fatalf("connect: %v", err)
	}
	srv := os.NewFile(uintptr(srvh), name)
	if srv == nil {
		_ = windows.CloseHandle(srvh)
		t.Fatal("wrap server pipe")
	}
	defer srv.Close()

	// Client starts a blocking Read with nothing to read yet.
	readRes := make(chan []byte, 1)
	readErr := make(chan error, 1)
	go func() {
		buf := make([]byte, 4)
		_, err := io.ReadFull(cli, buf)
		if err != nil {
			readErr <- err
			return
		}
		readRes <- buf
	}()
	time.Sleep(30 * time.Millisecond)

	// The Write must complete while the Read is still pending.
	writeRes := make(chan error, 1)
	go func() {
		_, err := cli.Write([]byte("ping"))
		writeRes <- err
	}()
	select {
	case err := <-writeRes:
		if err != nil {
			t.Fatalf("client write: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("client Write blocked behind pending Read")
	}

	got := make([]byte, 4)
	if _, err := io.ReadFull(srv, got); err != nil || string(got) != "ping" {
		t.Fatalf("server read = %q err=%v", got, err)
	}
	if _, err := srv.Write([]byte("pong")); err != nil {
		t.Fatalf("server write: %v", err)
	}
	select {
	case buf := <-readRes:
		if string(buf) != "pong" {
			t.Fatalf("client read = %q", buf)
		}
	case err := <-readErr:
		t.Fatalf("client read: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("pending Read did not complete after server write")
	}
}
