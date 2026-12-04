//go:build windows

package qq

import (
	"fmt"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

const processAccess = windows.PROCESS_CREATE_THREAD | windows.PROCESS_QUERY_INFORMATION |
	windows.PROCESS_VM_OPERATION | windows.PROCESS_VM_WRITE | windows.PROCESS_VM_READ

var (
	kernel32              = windows.NewLazySystemDLL("kernel32.dll")
	procVirtualAllocEx    = kernel32.NewProc("VirtualAllocEx")
	procVirtualFreeEx     = kernel32.NewProc("VirtualFreeEx")
	procWriteProcessMemory = kernel32.NewProc("WriteProcessMemory")
	procCreateRemoteThread = kernel32.NewProc("CreateRemoteThread")
	procWaitForSingleObject = kernel32.NewProc("WaitForSingleObject")
	procGetExitCodeThread  = kernel32.NewProc("GetExitCodeThread")
	procLoadLibraryW       = kernel32.NewProc("LoadLibraryW")
)

// Inject loads dllPath into the target process with CreateRemoteThread + LoadLibraryW.
// It blocks until the remote load call returns.
func Inject(pid uint32, dllPath string) error {
	if dllPath == "" {
		return fmt.Errorf("qq: empty hook module path")
	}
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
