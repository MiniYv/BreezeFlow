//go:build windows

package winconsole

import "golang.org/x/sys/windows"

// UTF-8 code page. CP_UTF8 is the only value that makes the console decode
// the bytes we write the same way we wrote them.
const cpUTF8 = 65001

// init switches both console directions to UTF-8.
//
func init() {
	kernel32 := windows.NewLazySystemDLL("kernel32.dll")
	_, _, _ = kernel32.NewProc("SetConsoleOutputCP").Call(cpUTF8)
	_, _, _ = kernel32.NewProc("SetConsoleCP").Call(cpUTF8)
}

// Force re-asserts UTF-8 even if something else changed the code page after
// init. Tools that shell out to other programs, or that run long enough for a
// console host to reset the page, call this explicitly.
func Force() {
	kernel32 := windows.NewLazySystemDLL("kernel32.dll")
	_, _, _ = kernel32.NewProc("SetConsoleOutputCP").Call(cpUTF8)
	_, _, _ = kernel32.NewProc("SetConsoleCP").Call(cpUTF8)
}
