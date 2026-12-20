//go:build windows

package qq

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const processAccess = windows.PROCESS_CREATE_THREAD | windows.PROCESS_QUERY_INFORMATION |
	windows.PROCESS_VM_OPERATION | windows.PROCESS_VM_WRITE | windows.PROCESS_VM_READ

var (
	kernel32                = windows.NewLazySystemDLL("kernel32.dll")
	procVirtualAllocEx      = kernel32.NewProc("VirtualAllocEx")
	procVirtualFreeEx       = kernel32.NewProc("VirtualFreeEx")
	procWriteProcessMemory  = kernel32.NewProc("WriteProcessMemory")
	procCreateRemoteThread  = kernel32.NewProc("CreateRemoteThread")
	procWaitForSingleObject = kernel32.NewProc("WaitForSingleObject")
	procGetExitCodeThread   = kernel32.NewProc("GetExitCodeThread")
	procLoadLibraryW        = kernel32.NewProc("LoadLibraryW")
)

// enableDebugPrivilege best-effort enables SeDebugPrivilege so an already-running
// client can be opened for injection. It is a no-op when the token lacks it.
func enableDebugPrivilege() {
	var tok windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(),
		windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &tok); err != nil {
		return
	}
	defer tok.Close()
	var luid windows.LUID
	if err := windows.LookupPrivilegeValue(nil,
		windows.StringToUTF16Ptr("SeDebugPrivilege"), &luid); err != nil {
		return
	}
	priv := windows.Tokenprivileges{PrivilegeCount: 1}
	priv.Privileges[0].Luid = luid
	priv.Privileges[0].Attributes = windows.SE_PRIVILEGE_ENABLED
	_ = windows.AdjustTokenPrivileges(tok, false, &priv, 0, nil, nil)
}

// InjectAttach loads a uniquely named copy of dllPath into an already-running
// client. A running QQ already has winmm.dll loaded (system or proxy), and
// LoadLibraryW on another winmm.dll returns that existing module without
// running our DllMain. The copy keeps the code and exports under a fresh
// basename so DllMain executes in the target.
func InjectAttach(pid uint32, dllPath string) error {
	if dllPath == "" {
		return fmt.Errorf("qq: empty hook module path")
	}
	abs, err := filepath.Abs(dllPath)
	if err != nil {
		return fmt.Errorf("qq: resolve module path: %w", err)
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return fmt.Errorf("qq: read hook module: %w", err)
	}
	dir := filepath.Join(os.TempDir(), "breezeflow-hook")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("qq: create hook temp dir: %w", err)
	}
	dst := filepath.Join(dir, fmt.Sprintf("bfhook-%d-%d.dll", pid, time.Now().UnixNano()))
	if err := os.WriteFile(dst, data, 0o600); err != nil {
		return fmt.Errorf("qq: stage hook module: %w", err)
	}
	if err := Inject(pid, dst); err != nil {
		_ = os.Remove(dst)
		return err
	}
	// LoadLibrary locks the image; remove when the loader allows it.
	_ = os.Remove(dst)
	return nil
}

// Inject loads dllPath into the target process with CreateRemoteThread + LoadLibraryW.
// It blocks until the remote load call returns.
func Inject(pid uint32, dllPath string) error {
	if dllPath == "" {
		return fmt.Errorf("qq: empty hook module path")
	}
	enableDebugPrivilege()
	abs, err := filepath.Abs(dllPath)
	if err != nil {
		return fmt.Errorf("qq: resolve module path: %w", err)
	}
	dllPath = abs
	proc, err := windows.OpenProcess(processAccess, false, pid)
	if err != nil {
		return fmt.Errorf("qq: open process %d: %w", pid, err)
	}
	defer windows.CloseHandle(proc)

	wide, werr := windows.UTF16FromString(dllPath)
	if werr != nil {
		return fmt.Errorf("qq: encode module path: %w", werr)
	}
	size := uintptr(len(wide) * 2)
	addr, _, callErr := procVirtualAllocEx.Call(uintptr(proc), 0, size,
		uintptr(windows.MEM_COMMIT|windows.MEM_RESERVE), uintptr(windows.PAGE_READWRITE))
	if addr == 0 {
		return fmt.Errorf("qq: VirtualAllocEx: %v", callErr)
	}
	defer procVirtualFreeEx.Call(uintptr(proc), addr, 0, uintptr(windows.MEM_RELEASE))

	var written uintptr
	ok, _, callErr := procWriteProcessMemory.Call(uintptr(proc), addr,
		uintptr(unsafe.Pointer(&wide[0])), size, uintptr(unsafe.Pointer(&written)))
	if ok == 0 {
		return fmt.Errorf("qq: WriteProcessMemory: %v", callErr)
	}

	remote := procLoadLibraryW.Addr()
	if remote == 0 {
		return fmt.Errorf("qq: resolve LoadLibraryW address")
	}

	thread, _, callErr := procCreateRemoteThread.Call(uintptr(proc), 0, 0, remote, addr, 0, 0)
	if thread == 0 {
		return fmt.Errorf("qq: CreateRemoteThread: %v", callErr)
	}
	defer windows.CloseHandle(windows.Handle(thread))

	if wait, _, _ := procWaitForSingleObject.Call(thread, 10000); wait == 0xFFFFFFFF {
		return fmt.Errorf("qq: WaitForSingleObject failed")
	}
	var exitCode uint32
	if r, _, callErr := procGetExitCodeThread.Call(thread, uintptr(unsafe.Pointer(&exitCode))); r == 0 {
		return fmt.Errorf("qq: GetExitCodeThread: %v", callErr)
	}
	if exitCode == 0 {
		return fmt.Errorf("qq: LoadLibraryW returned NULL (module rejected)")
	}
	return nil
}
