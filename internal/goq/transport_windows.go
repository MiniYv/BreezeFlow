//go:build windows

package main

// transport_windows.go — open the IPC stream by name on Windows.
//
// dialPipe opens the obrtd named pipe with CreateFile and wraps the HANDLE as
// a winPipe (io.ReadWriteCloser), so ipc.go's wire/1 framing and dispatch stay
// platform-free. The pipe name is a cross-process contract between goq (loaded
// inside QQ) and obrtd (standalone): one well-known server, no pid suffix.

import (
	"fmt"
	"io"

	"golang.org/x/sys/windows"
)

// pipeName is the fixed named-pipe path goq dials. It is the wire contract
// with obrtd and deliberately has no pid suffix.
const pipeName = `\\.\pipe\breezeflow-goq`

// winPipe adapts a synchronous pipe HANDLE to io.ReadWriteCloser.
type winPipe struct {
	h windows.Handle
}

func dialPipe(name string) (io.ReadWriteCloser, error) {
	// The command pipe is the fixed contract name, NOT the shell-supplied
	// name (that one is the C hook's event pipe, a different channel). Ignore
	// the argument and dial the well-known goq pipe obrtd serves.
	_ = name
	path, err := windows.UTF16PtrFromString(pipeName)
	if err != nil {
		return nil, fmt.Errorf("goq: encode pipe name %q: %w", pipeName, err)
	}
	// dwShareMode 0, no FILE_FLAG_OVERLAPPED: blocking I/O, matching the
	// synchronous ReadFile/WriteFile calls below.
	h, err := windows.CreateFile(path,
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return nil, fmt.Errorf("goq: dial %q: %w", name, err)
	}
	return &winPipe{h: h}, nil
}

// Read blocks on the pipe. ERROR_BROKEN_PIPE / ERROR_PIPE_NOT_CONNECTED mean
// the server went away, so they are surfaced as io.EOF; a raw error would still
// end ipc.go's read loop, but io.EOF is the idiomatic close for a stream.
func (w *winPipe) Read(p []byte) (int, error) {
	var n uint32
	diagLog(fmt.Sprintf("winPipe.Read enter h=%v len=%d", w.h, len(p)))
	err := windows.ReadFile(w.h, p, &n, nil)
	diagLog(fmt.Sprintf("winPipe.Read exit n=%d err=%v", n, err))
	if err != nil {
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
