//go:build windows

package qq

import (
	"encoding/binary"
	"fmt"

	"golang.org/x/sys/windows"
)

// HijackInjectAPC queues a user APC onto the main thread; the stub calls
// LoadLibraryA at the first alertable wait, after the process loader is
// initialised. No remote thread is created.
func HijackInjectAPC(pid uint32, dllPath string) error {
	proc, err := windows.OpenProcess(
		windows.PROCESS_QUERY_INFORMATION|windows.PROCESS_VM_OPERATION|
			windows.PROCESS_VM_WRITE|windows.PROCESS_VM_READ,
		false, pid)
	if err != nil {
		return fmt.Errorf("qq: open process %d: %w", pid, err)
	}
	defer windows.CloseHandle(proc)

	thread, err := firstThread(pid)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(thread)

	// stub: sub rsp,0x28; lea rcx,[rip+path]; mov rax,LoadLibraryA; call rax; add rsp,0x28; ret
	code := []byte{
		0x48, 0x83, 0xEC, 0x28, // sub rsp,0x28
		0x48, 0x8D, 0x0D, 0x00, 0x00, 0x00, 0x00, // lea rcx,[rip+X]
		0x48, 0xB8, 0, 0, 0, 0, 0, 0, 0, 0, // mov rax, LoadLibraryA
		0xFF, 0xD0, // call rax
		0x48, 0x83, 0xC4, 0x28, // add rsp,0x28
		0xC3, // ret
	}
	const stubLen = 25
	binary.LittleEndian.PutUint32(code[7:], uint32(stubLen-11))
	k32 := windows.NewLazySystemDLL("kernel32.dll")
	binary.LittleEndian.PutUint64(code[13:], uint64(k32.NewProc("LoadLibraryA").Addr()))

	path := append([]byte(dllPath), 0)
	block := append(code, path...)

	slot, err := allocMem(proc, len(block)+16)
	if err != nil {
		return err
	}
	if err := writeMem(proc, slot, block); err != nil {
		return err
	}

	kernel32 := windows.NewLazySystemDLL("kernel32.dll")
	q := kernel32.NewProc("QueueUserAPC")
	st, _, cerr := q.Call(uintptr(slot), uintptr(thread), 0)
	if st == 0 {
		return fmt.Errorf("qq: QueueUserAPC: %v", cerr)
	}
	return nil
}
