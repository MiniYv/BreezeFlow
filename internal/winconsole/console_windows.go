//go:build windows

package winconsole

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// UTF-8 code page. CP_UTF8 is the only value that makes the console decode
// the bytes we write the same way we wrote them.
const (
	cpUTF8                          = 65001
	enableVirtualTerminalProcessing = 0x0004
)

func configure() {
	kernel32 := windows.NewLazySystemDLL("kernel32.dll")
	_, _, _ = kernel32.NewProc("SetConsoleOutputCP").Call(cpUTF8)
	_, _, _ = kernel32.NewProc("SetConsoleCP").Call(cpUTF8)
	getStdHandle := kernel32.NewProc("GetStdHandle")
	getMode := kernel32.NewProc("GetConsoleMode")
	setMode := kernel32.NewProc("SetConsoleMode")
	const stdoutHandle = ^uintptr(10) // STD_OUTPUT_HANDLE (-11)
	h, _, _ := getStdHandle.Call(stdoutHandle)
	var mode uint32
	if h == 0 {
		goto plain
	}
	if r, _, _ := getMode.Call(h, uintptr(unsafe.Pointer(&mode))); r == 0 {
		goto plain
	}
	if r, _, _ := setMode.Call(h, uintptr(mode|enableVirtualTerminalProcessing)); r == 0 {
		return
	}
plain:
	if os.Getenv("OBRT_PLAIN_CONSOLE") == "" {
		_ = os.Setenv("OBRT_PLAIN_CONSOLE", "1")
	}
}

func init() { configure() }

// Force re-asserts UTF-8 even if something else changed the code page after
// init. Tools that shell out to other programs, or that run long enough for a
// console host to reset the page, call this explicitly.
func Force() {
	kernel32 := windows.NewLazySystemDLL("kernel32.dll")
	_, _, _ = kernel32.NewProc("SetConsoleOutputCP").Call(cpUTF8)
	_, _, _ = kernel32.NewProc("SetConsoleCP").Call(cpUTF8)
}
