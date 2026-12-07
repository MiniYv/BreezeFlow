//go:build windows

package qq

import (
	"fmt"
	"os"

	"golang.org/x/sys/windows"

	"obrt/internal/session"
)

// DialPipe connects to the injected module's control pipe. Prefer DialTrustedPipe
// for daemon paths: this function intentionally accepts any pipe owner and is
// only for diagnostics that explicitly select a pipe name.
func DialPipe(pipeName string, maxFrame int) (session.Conn, error) {
	return dialPipe(pipeName, maxFrame, false)
}

// DialTrustedPipe opens the control pipe and checks that its server endpoint is
// owned by the current user or SYSTEM. The pipe name is derived from a PID and
// is therefore predictable, so a local peer could otherwise race the real hook
// and obtain a channel that accepts njs.
func DialTrustedPipe(pipeName string, maxFrame int) (session.Conn, error) {
	return dialPipe(pipeName, maxFrame, true)
}

func dialPipe(pipeName string, maxFrame int, requireTrustedOwner bool) (session.Conn, error) {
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
	// The daemon requires the DLL-owned pipe endpoint to run as the current
	// user or SYSTEM. Standalone diagnostics keep the original DialPipe behavior.
	if requireTrustedOwner {
		owner, err := pipeOwnerSID(h)
		if err != nil {
			_ = windows.CloseHandle(h)
			return nil, err
		}
		if !isTrustedPipeOwner(owner) {
			_ = windows.CloseHandle(h)
			return nil, fmt.Errorf("qq: pipe %s owner is not the current user or SYSTEM", full)
		}
	}
	f := os.NewFile(uintptr(h), full)
	if f == nil {
		_ = windows.CloseHandle(h)
		return nil, fmt.Errorf("qq: wrap pipe handle")
	}
	return session.NewFrameConn(f, full, maxFrame), nil
}

func pipeOwnerSID(h windows.Handle) (*windows.SID, error) {
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return nil, fmt.Errorf("qq: pipe owner: %w", err)
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return nil, fmt.Errorf("qq: pipe owner SID: %w", err)
	}
	return owner, nil
}

func isTrustedPipeOwner(owner *windows.SID) bool {
	current, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err == nil && windows.EqualSid(owner, current.User.Sid) {
		return true
	}
	system, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	return err == nil && windows.EqualSid(owner, system)
}
