//go:build windows

package qq

// goqipc_windows_test.go — exercises a real named pipe (not net.Pipe) with a
// unique name. It proves the overlapped server handle (os.File, matching
// acceptGoqPipe) round-trips frames in both directions, and that concurrent
// read + write on the same handle no longer deadlocks.

import (
	"fmt"
	"io"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"obrt/internal/session"
)

func testGoqPipeName(t *testing.T) string {
	return fmt.Sprintf(`\\.\pipe\breezeflow-goq-test-%d`, os.Getpid())
}

// winPipe is the synchronous client wrapper goq uses. It plays the far end of
// the pipe in these tests and does not need the runtime poller.
type winPipe struct {
	h windows.Handle
}

func (w *winPipe) Read(p []byte) (int, error) {
	var n uint32
	if err := windows.ReadFile(w.h, p, &n, nil); err != nil {
		if err == windows.ERROR_BROKEN_PIPE || err == windows.ERROR_PIPE_NOT_CONNECTED {
			return int(n), io.EOF
		}
		return int(n), err
	}
	return int(n), nil
}

func (w *winPipe) Write(p []byte) (int, error) {
	var n uint32
	err := windows.WriteFile(w.h, p, &n, nil)
	return int(n), err
}

func (w *winPipe) Close() error {
	if w.h == 0 || w.h == windows.InvalidHandle {
		return nil
	}
	h := w.h
	w.h = windows.InvalidHandle
	return windows.CloseHandle(h)
}

// acceptTestPipe starts the overlapped server accept for the given path and
// returns its conn once connected, mirroring acceptGoqPipe.
func acceptTestPipe(path *uint16, out chan<- session.Conn, errc chan<- error) {
	h, err := windows.CreateNamedPipe(path,
		windows.PIPE_ACCESS_DUPLEX|windows.FILE_FLAG_OVERLAPPED,
		windows.PIPE_TYPE_BYTE|windows.PIPE_READMODE_BYTE,
		windows.PIPE_UNLIMITED_INSTANCES,
		4096, 4096, 0, nil)
	if err != nil {
		errc <- fmt.Errorf("CreateNamedPipe: %w", err)
		return
	}
	var ov windows.Overlapped
	err = windows.ConnectNamedPipe(h, &ov)
	if err == windows.ERROR_IO_PENDING {
		var done uint32
		err = windows.GetOverlappedResult(h, &ov, &done, true)
	}
	if err != nil && err != windows.ERROR_PIPE_CONNECTED {
		windows.CloseHandle(h)
		errc <- fmt.Errorf("ConnectNamedPipe: %w", err)
		return
	}
	out <- session.NewFrameConn(os.NewFile(uintptr(h), "goq-srv"), "goq-srv", goqMaxFrame)
}

// dialTestPipe connects a synchronous client, retrying while the server creates
// the pipe.
func dialTestPipe(t *testing.T, path *uint16) windows.Handle {
	t.Helper()
	var h windows.Handle
	deadline := time.Now().Add(3 * time.Second)
	for {
		var err error
		h, err = windows.CreateFile(path,
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			0, nil, windows.OPEN_EXISTING, 0, 0)
		if err == nil {
			return h
		}
		if err != windows.ERROR_FILE_NOT_FOUND && err != windows.ERROR_PIPE_BUSY {
			t.Fatalf("client CreateFile: %v", err)
		}
		if time.Now().After(deadline) {
			t.Fatalf("client CreateFile never succeeded: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestGoqRealPipeFrameRoundTrip(t *testing.T) {
	path, err := windows.UTF16PtrFromString(testGoqPipeName(t))
	if err != nil {
		t.Fatalf("encode pipe name: %v", err)
	}
	out := make(chan session.Conn, 1)
	errc := make(chan error, 1)
	go acceptTestPipe(path, out, errc)

	h := dialTestPipe(t, path)
	defer windows.CloseHandle(h)

	var srv session.Conn
	select {
	case srv = <-out:
	case err := <-errc:
		t.Fatalf("server accept: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("server accept did not return")
	}
	defer srv.Close()

	cli := session.NewFrameConn(&winPipe{h: h}, "goq-cli", goqMaxFrame)

	// client -> server
	cliWrite := make(chan error, 1)
	go func() { cliWrite <- cli.WriteFrame([]byte("hello")) }()
	raw, err := srv.ReadFrame()
	if err != nil {
		t.Fatalf("server read: %v", err)
	}
	if string(raw) != "hello" {
		t.Fatalf("server read %q, want hello", raw)
	}
	if err := <-cliWrite; err != nil {
		t.Fatalf("client write: %v", err)
	}

	// server -> client
	cliRead := make(chan error, 1)
	go func() {
		raw, err := cli.ReadFrame()
		if err != nil {
			cliRead <- err
			return
		}
		if string(raw) != "world" {
			cliRead <- fmt.Errorf("client read %q, want world", raw)
			return
		}
		cliRead <- nil
	}()
	if err := srv.WriteFrame([]byte("world")); err != nil {
		t.Fatalf("server write: %v", err)
	}
	select {
	case err := <-cliRead:
		if err != nil {
			t.Fatalf("client read: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("server->client frame did not arrive within 3s")
	}
}

// TestGoqRealPipeConcurrentReadWrite reproduces the production obrtd side: the
// serve loop reads on the same handle while send writes on it. With a
// synchronous handle this deadlocks; the overlapped handle must not.
func TestGoqRealPipeConcurrentReadWrite(t *testing.T) {
	path, err := windows.UTF16PtrFromString(testGoqPipeName(t))
	if err != nil {
		t.Fatalf("encode pipe name: %v", err)
	}
	out := make(chan session.Conn, 1)
	errc := make(chan error, 1)
	go acceptTestPipe(path, out, errc)

	h := dialTestPipe(t, path)
	defer windows.CloseHandle(h)

	var srv session.Conn
	select {
	case srv = <-out:
	case err := <-errc:
		t.Fatalf("server accept: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("server accept did not return")
	}
	defer srv.Close()

	cli := session.NewFrameConn(&winPipe{h: h}, "goq-cli", goqMaxFrame)

	// The server reads (like serve) and, concurrently, writes (like send) on
	// the same handle.
	serverRead := make(chan error, 1)
	go func() {
		raw, err := srv.ReadFrame()
		if err != nil {
			serverRead <- err
			return
		}
		if string(raw) != "next" {
			serverRead <- fmt.Errorf("server read %q, want next", raw)
			return
		}
		serverRead <- nil
	}()

	serverWrite := make(chan error, 1)
	go func() { serverWrite <- srv.WriteFrame([]byte("world")) }()

	// The client reads the server's write, then writes to unblock the server's
	// pending read. Both must complete.
	raw, err := cli.ReadFrame()
	if err != nil {
		t.Fatalf("client read: %v", err)
	}
	if string(raw) != "world" {
		t.Fatalf("client read %q, want world", raw)
	}
	if err := cli.WriteFrame([]byte("next")); err != nil {
		t.Fatalf("client write: %v", err)
	}
	select {
	case err := <-serverRead:
		if err != nil {
			t.Fatalf("server read: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("server read did not complete")
	}
	select {
	case err := <-serverWrite:
		if err != nil {
			t.Fatalf("server write: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("server write did not complete")
	}
}
