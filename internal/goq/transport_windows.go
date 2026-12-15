//go:build windows

package main

// transport_windows.go — open the IPC stream by name on Windows.
//
// The pipe is opened with FILE_FLAG_OVERLAPPED and wrapped in os.File so the
// runtime poller can keep a pending Read while another goroutine Writes. A
// synchronous PIPE_WAIT handle serializes concurrent read/write, so the read
// loop's pending ReadFile would block every ack/event WriteFile until the
// next command arrives.

import (
	"fmt"
	"io"
	"os"

	"golang.org/x/sys/windows"
)

// pipeName is the fixed named-pipe path goq dials. It is the wire contract
// with obrtd and deliberately has no pid suffix.
const pipeName = `\\.\pipe\breezeflow-goq`

func dialPipe(name string) (io.ReadWriteCloser, error) {
	// The command pipe is the fixed contract name, NOT the shell-supplied
	// name (that one is the C hook's event pipe, a different channel). Ignore
	// the argument and dial the well-known goq pipe obrtd serves.
	_ = name
	return openPipePath(pipeName)
}

// openPipePath dials one overlapped pipe path for concurrent read/write.
func openPipePath(path string) (io.ReadWriteCloser, error) {
	pathp, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, fmt.Errorf("goq: encode pipe name %q: %w", path, err)
	}
	h, err := windows.CreateFile(pathp,
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		0, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OVERLAPPED, 0)
	if err != nil {
		return nil, fmt.Errorf("goq: dial %q: %w", path, err)
	}
	f := os.NewFile(uintptr(h), path)
	if f == nil {
		_ = windows.CloseHandle(h)
		return nil, fmt.Errorf("goq: wrap pipe handle %q", path)
	}
	return f, nil
}
