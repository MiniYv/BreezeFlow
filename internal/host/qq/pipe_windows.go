//go:build windows

package qq

import (
	"fmt"
	"os"

	"golang.org/x/sys/windows"

	"obrt/internal/session"
)

// DialPipe connects to the injected module's control pipe and returns a framed connection.
func DialPipe(pipeName string, maxFrame int) (session.Conn, error) {
	full := PipePrefix + pipeName
	path, err := windows.UTF16PtrFromString(full)
	if err != nil {
		return nil, fmt.Errorf("qq: encode pipe name: %w", err)
	}
	h, err := windows.CreateFile(path,
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return nil, fmt.Errorf("qq: open pipe %s: %w", full, err)
	}
	f := os.NewFile(uintptr(h), full)
	if f == nil {
		_ = windows.CloseHandle(h)
		return nil, fmt.Errorf("qq: wrap pipe handle")
	}
	return session.NewFrameConn(f, full, maxFrame), nil
}
