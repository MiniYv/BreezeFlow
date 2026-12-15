//go:build windows

package main

// tick_windows.go — GetTickCount64 (ms since boot) so the grab timestamp is on
// the same clock the C shell's SESSOBJ tick uses.

import "golang.org/x/sys/windows"

var procTickCount = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetTickCount64")

func tickCount() uint64 {
	r, _, _ := procTickCount.Call()
	return uint64(r)
}
