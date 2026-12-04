//go:build windows

package qq

import (
	"encoding/binary"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// amd64 thread context. windows.CONTEXT is not exposed by x/sys for amd64
// queueing reasons, so define the minimal layout we need.
type ctxAMD64 struct {
	P1Home, P2Home, P3Home, P4Home, P5Home, P6Home uint64
	ContextFlags, MxCsr                           uint32
	SegCs, SegDs, SegEs, SegFs, SegGs, SegSs       uint16
	EFlags                                         uint32
	Dr0, Dr1, Dr2, Dr3, Dr6, Dr7                   uint64
	Rax, Rcx, Rdx, Rbx, Rsp, Rbp, Rsi, Rdi        uint64
	R8, R9, R10, R11, R12, R13, R14, R15          uint64
	Rip                                            uint64
	FltSave                                        [512]byte
	VectorRegister                                 [416]byte
	VectorControl, DebugControl                    uint64
	LastBranchToRip, LastBranchFromRip             uint64
	LastExceptionToRip, LastExceptionFromRip       uint64
	Dummy                                          [8]byte // padding to 1232 bytes
}

const ctxAmd64Full = 0x10000B

var (
	modKernel32     = windows.NewLazySystemDLL("kernel32.dll")
	procGetThreadCtx = modKernel32.NewProc("GetThreadContext")
	procSetThreadCtx = modKernel32.NewProc("SetThreadContext")
	procWritePM      = modKernel32.NewProc("WriteProcessMemory")
	procReadPM       = modKernel32.NewProc("ReadProcessMemory")
)

// threadRIP reads the suspended thread's instruction pointer.
func threadRIP(thread windows.Handle) (uint64, uint64, error) {
	var c ctxAMD64
	c.ContextFlags = ctxAmd64Full
	r, _, err := procGetThreadCtx.Call(uintptr(thread), uintptr(unsafe.Pointer(&c)))
	if r == 0 {
		return 0, 0, fmt.Errorf("qq: GetThreadContext: %w", err)
	}
	return c.Rip, c.Rsp, nil
}

// setThreadRIP rewinds RIP to the given address.
func setThreadRIP(thread windows.Handle, rip uint64) error {
	var c ctxAMD64
	c.ContextFlags = ctxAmd64Full
	r, _, err := procGetThreadCtx.Call(uintptr(thread), uintptr(unsafe.Pointer(&c)))
	if r == 0 {
		return fmt.Errorf("qq: GetThreadContext: %w", err)
	}
	c.Rip = rip
	r, _, err = procSetThreadCtx.Call(uintptr(thread), uintptr(unsafe.Pointer(&c)))
	if r == 0 {
		return fmt.Errorf("qq: SetThreadContext: %w", err)
	}
	return nil
}

// ThreadRIP reads the suspended thread's instruction pointer (exported).
func ThreadRIP(thread windows.Handle) (uint64, uint64, error) {
	return threadRIP(thread)
}

// SetThreadRIP points the thread at a new instruction address (exported).
func SetThreadRIP(thread windows.Handle, rip uint64) error {
	return setThreadRIP(thread, rip)
}

// writeMem writes into the target process.
func writeMem(proc windows.Handle, addr uintptr, data []byte) error {
	var n uintptr
	r, _, err := procWritePM.Call(uintptr(proc), addr, uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)), uintptr(unsafe.Pointer(&n)))
	if r == 0 || n != uintptr(len(data)) {
		return fmt.Errorf("qq: WriteProcessMemory at %x: %v (wrote %d/%d)", addr, err, n, len(data))
	}
	return nil
}

// readMem reads from the target process.
func readMem(proc windows.Handle, addr uintptr, buf []byte) error {
	var n uintptr
	r, _, err := procReadPM.Call(uintptr(proc), addr, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), uintptr(unsafe.Pointer(&n)))
	if r == 0 || n != uintptr(len(buf)) {
		return fmt.Errorf("qq: ReadProcessMemory at %x: %v (read %d/%d)", addr, err, n, len(buf))
	}
	return nil
}

// allocMem reserves RWX memory in the target.
func allocMem(proc windows.Handle, size int) (uintptr, error) {
	k32 := windows.NewLazySystemDLL("kernel32.dll")
	procVA := k32.NewProc("VirtualAllocEx")
	addr, _, err := procVA.Call(uintptr(proc), 0, uintptr(size), 0x3000, 0x40)
	if addr == 0 {
		return 0, fmt.Errorf("qq: VirtualAllocEx(%d): %w", size, err)
	}
	return addr, nil
}

// HijackInject performs manual-map style injection without CreateRemoteThread:
// it copies a tiny bootstrap into the target, points the suspended main thread
func HijackInject(pid uint32, dllPath string) error {
	dll, err := windows.UTF16PtrFromString(dllPath)
	if err != nil {
		return fmt.Errorf("qq: encode path: %w", err)
	}

	proc, err := windows.OpenProcess(
		windows.PROCESS_CREATE_THREAD|windows.PROCESS_QUERY_INFORMATION|
			windows.PROCESS_VM_OPERATION|windows.PROCESS_VM_WRITE|windows.PROCESS_VM_READ,
		false, pid)
	if err != nil {
		return fmt.Errorf("qq: open process %d: %w", pid, err)
	}
	defer windows.CloseHandle(proc)

	// suspended child's main thread: reuse the thread handle from the spawn by
	// enumerating threads of the target.
	thread, err := firstThread(pid)
	if err != nil {
		return fmt.Errorf("qq: find main thread: %w", err)
	}
	defer windows.CloseHandle(thread)

	rip, _, err := threadRIP(thread)
	if err != nil {
		return err
	}

	// remote LoadLibraryW address via our own module (same system DLL).
	k32 := windows.NewLazySystemDLL("kernel32.dll")
	loadLib := k32.NewProc("LoadLibraryW").Addr()

	// bootstrap bytes
	code := []byte{
		0x48, 0x83, 0xEC, 0x28, // sub rsp,0x28
		0x48, 0x8D, 0x0D, 0x22, 0x00, 0x00, 0x00, // lea rcx,[rip+0x22] -> path at code+34? calc below
		0x48, 0xB8, 0, 0, 0, 0, 0, 0, 0, 0, // mov rax, loadLib
		0xFF, 0xD0, // call rax
		0x48, 0x83, 0xC4, 0x28, // add rsp,0x28
		0x48, 0xB8, 0, 0, 0, 0, 0, 0, 0, 0, // mov rax, original RIP
		0xFF, 0xE0, // jmp rax
	}
	// fix lea offset: instruction at 4, length 7, next=11; target path offset = 34
	binary.LittleEndian.PutUint32(code[7:], uint32(34-11))
	binary.LittleEndian.PutUint64(code[13:], uint64(loadLib))
	binary.LittleEndian.PutUint64(code[26:], rip)

	// path bytes
	pathBytes := (*[1 << 16]uint16)(unsafe.Pointer(dll))
	path := make([]byte, 0, 64)
	for i := 0; pathBytes[i] != 0; i++ {
		path = binary.LittleEndian.AppendUint16(path, pathBytes[i])
	}
	path = append(path, 0, 0)

	block := append(code, path...)
	slot, err := allocMem(proc, len(block)+16)
	if err != nil {
		return err
	}
	if err := writeMem(proc, slot, block); err != nil {
		return err
	}
	if err := setThreadRIP(thread, uint64(slot)); err != nil {
		return err
	}
	return nil
}

// firstThread returns a handle to the first thread of the process.
func firstThread(pid uint32) (windows.Handle, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(snap)
	var te windows.ThreadEntry32
	te.Size = uint32(unsafe.Sizeof(te))
	err = windows.Thread32First(snap, &te)
	for err == nil {
		if te.OwnerProcessID == pid {
			const threadAll = 0x1FFFFF
			return windows.OpenThread(threadAll, false, te.ThreadID)
		}
		err = windows.Thread32Next(snap, &te)
	}
	return 0, fmt.Errorf("no thread for pid %d", pid)
}
