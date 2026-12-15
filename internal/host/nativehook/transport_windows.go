//go:build windows

package nativehook

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	pipePrefix     = `\\.\pipe\`
	pipeWaitMillis = 3000
)

var (
	kernel32                = windows.NewLazySystemDLL("kernel32.dll")
	procWaitNamedPipeW      = kernel32.NewProc("WaitNamedPipeW")
	procVirtualAllocEx      = kernel32.NewProc("VirtualAllocEx")
	procVirtualFreeEx       = kernel32.NewProc("VirtualFreeEx")
	procWriteProcessMemory  = kernel32.NewProc("WriteProcessMemory")
	procCreateRemoteThread  = kernel32.NewProc("CreateRemoteThread")
	procWaitForSingleObject = kernel32.NewProc("WaitForSingleObject")
	procGetExitCodeThread   = kernel32.NewProc("GetExitCodeThread")
	procLoadLibraryW        = kernel32.NewProc("LoadLibraryW")
)

// ChannelAddress returns the Windows named pipe path for pid and channel.
func ChannelAddress(pid uint32, channel, _ string) string {
	return fmt.Sprintf(`%smojo.%d.%s`, pipePrefix, pid, channel)
}

func dialChannel(ctx context.Context, pid uint32, channel, _ string) (io.ReadWriteCloser, error) {
	full := ChannelAddress(pid, channel, "")
	wname, err := windows.UTF16PtrFromString(full)
	if err != nil {
		return nil, err
	}

	deadline := time.Now().Add(5 * time.Second)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}

	var handle windows.Handle
	for {
		h, cerr := windows.CreateFile(
			wname,
			windows.GENERIC_READ|windows.GENERIC_WRITE|windows.READ_CONTROL,
			0,
			nil,
			windows.OPEN_EXISTING,
			windows.SECURITY_SQOS_PRESENT|windows.SECURITY_ANONYMOUS,
			0,
		)
		if cerr == nil {
			handle = h
			break
		}
		if cerr == windows.ERROR_PIPE_BUSY {
			_, _, _ = procWaitNamedPipeW.Call(uintptr(unsafe.Pointer(wname)), pipeWaitMillis)
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("open pipe %s: %w", full, cerr)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}

	// Verify the named pipe server is owned by the current user or SYSTEM
	// to prevent local pipe squatting by untrusted accounts.
	if err := verifyPipeOwner(handle); err != nil {
		_ = windows.CloseHandle(handle)
		return nil, fmt.Errorf("untrusted pipe %s: %w", full, err)
	}

	return os.NewFile(uintptr(handle), full), nil
}

func verifyPipeOwner(handle windows.Handle) error {
	sd, err := windows.GetSecurityInfo(handle, windows.SE_KERNEL_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("read pipe owner SID: %w", err)
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return fmt.Errorf("extract pipe owner SID: %w", err)
	}

	var tok windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &tok); err != nil {
		return fmt.Errorf("open process token: %w", err)
	}
	defer tok.Close()

	tu, err := tok.GetTokenUser()
	if err != nil || tu == nil || tu.User.Sid == nil {
		return fmt.Errorf("query token user SID: %w", err)
	}
	if owner.Equals(tu.User.Sid) {
		return nil
	}
	if sysSID, serr := windows.CreateWellKnownSid(windows.WinLocalSystemSid); serr == nil && owner.Equals(sysSID) {
		return nil
	}
	if adminSID, aerr := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid); aerr == nil && owner.Equals(adminSID) {
		return nil
	}
	return fmt.Errorf("pipe owner SID %s does not match current user or SYSTEM", owner.String())
}

// ListLivePIDs enumerates PIDs that currently expose a mojo.<pid>.control pipe.
func ListLivePIDs(_ string) ([]uint32, error) {
	entries, err := os.ReadDir(pipePrefix)
	if err != nil {
		return nil, err
	}
	var pids []uint32
	for _, e := range entries {
		name := strings.ToLower(e.Name())
		if !strings.HasPrefix(name, "mojo.") || !strings.HasSuffix(name, ".control") {
			continue
		}
		mid := strings.TrimSuffix(strings.TrimPrefix(name, "mojo."), ".control")
		n, perr := strconv.ParseUint(mid, 10, 32)
		if perr == nil && n > 0 {
			pids = append(pids, uint32(n))
		}
	}
	return pids, nil
}

// ProbePID reports whether the mojo.<pid>.control pipe currently exists.
func ProbePID(pid uint32, _ string) bool {
	pids, err := ListLivePIDs("")
	if err != nil {
		return false
	}
	for _, p := range pids {
		if p == pid {
			return true
		}
	}
	return false
}

// ListLoaderPIDs is Linux-only (LD_PRELOAD loader socket); Windows uses LoadLibraryW.
func ListLoaderPIDs(_ string) ([]uint32, error) { return nil, nil }

// ActivateLoader is Linux-only.
func ActivateLoader(_ context.Context, _ uint32, _, _ string) (uint64, error) {
	return 0, fmt.Errorf("nativehook: loader socket is Linux-only")
}

// DeactivateLoader is Linux-only.
func DeactivateLoader(_ context.Context, _ uint32, _ uint64, _ string) error { return nil }

// InjectDLL loads the native MSF hook DLL into the target QQ PID using LoadLibraryW.
// resident-next.dll must sit in the same directory as dllPath.
func InjectDLL(pid uint32, dllPath string) error {
	if pid == 0 {
		return fmt.Errorf("nativehook: invalid pid 0")
	}
	if strings.TrimSpace(dllPath) == "" {
		return fmt.Errorf("nativehook: empty hook DLL path")
	}
	abs, err := filepath.Abs(dllPath)
	if err != nil {
		return fmt.Errorf("nativehook: resolve DLL path: %w", err)
	}
	if _, err := os.Stat(abs); err != nil {
		return fmt.Errorf("nativehook: hook DLL missing at %s: %w", abs, err)
	}
	resident := filepath.Join(filepath.Dir(abs), "resident-next.dll")
	if _, err := os.Stat(resident); err != nil {
		return fmt.Errorf("nativehook: companion resident-next.dll missing beside %s: %w", abs, err)
	}

	const access = windows.PROCESS_CREATE_THREAD | windows.PROCESS_QUERY_INFORMATION |
		windows.PROCESS_VM_OPERATION | windows.PROCESS_VM_WRITE | windows.PROCESS_VM_READ
	proc, err := windows.OpenProcess(access, false, pid)
	if err != nil {
		return fmt.Errorf("nativehook: open process %d: %w", pid, err)
	}
	defer windows.CloseHandle(proc)

	wide, err := windows.UTF16FromString(abs)
	if err != nil {
		return fmt.Errorf("nativehook: encode DLL path: %w", err)
	}
	size := uintptr(len(wide) * 2)
	addr, _, callErr := procVirtualAllocEx.Call(uintptr(proc), 0, size,
		uintptr(windows.MEM_COMMIT|windows.MEM_RESERVE), uintptr(windows.PAGE_READWRITE))
	if addr == 0 {
		return fmt.Errorf("nativehook: VirtualAllocEx: %v", callErr)
	}
	defer procVirtualFreeEx.Call(uintptr(proc), addr, 0, uintptr(windows.MEM_RELEASE))

	var written uintptr
	ok, _, callErr := procWriteProcessMemory.Call(uintptr(proc), addr,
		uintptr(unsafe.Pointer(&wide[0])), size, uintptr(unsafe.Pointer(&written)))
	if ok == 0 {
		return fmt.Errorf("nativehook: WriteProcessMemory: %v", callErr)
	}

	remote := procLoadLibraryW.Addr()
	if remote == 0 {
		return fmt.Errorf("nativehook: resolve LoadLibraryW")
	}
	thread, _, callErr := procCreateRemoteThread.Call(uintptr(proc), 0, 0, remote, addr, 0, 0)
	if thread == 0 {
		return fmt.Errorf("nativehook: CreateRemoteThread: %v", callErr)
	}
	defer windows.CloseHandle(windows.Handle(thread))

	if wait, _, _ := procWaitForSingleObject.Call(thread, 15000); wait == 0xFFFFFFFF {
		return fmt.Errorf("nativehook: WaitForSingleObject failed")
	}
	var exitCode uint32
	if r, _, callErr := procGetExitCodeThread.Call(thread, uintptr(unsafe.Pointer(&exitCode))); r == 0 {
		return fmt.Errorf("nativehook: GetExitCodeThread: %v", callErr)
	}
	if exitCode == 0 {
		return fmt.Errorf("nativehook: LoadLibraryW returned NULL")
	}
	return nil
}
