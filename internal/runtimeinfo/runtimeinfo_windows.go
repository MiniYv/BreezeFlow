//go:build windows

package runtimeinfo

import (
	"fmt"
	"runtime"
	"syscall"
	"unsafe"
)

type filetime struct{ LowDateTime, HighDateTime uint32 }
type memoryStatusEx struct {
	Length                                                                                               uint32
	MemoryLoad                                                                                           uint32
	TotalPhys, AvailPhys, TotalPageFile, AvailPageFile, TotalVirtual, AvailVirtual, AvailExtendedVirtual uint64
}
type processMemoryCounters struct {
	CB                         uint32
	PageFaultCount             uint32
	PeakWorkingSetSize         uintptr
	WorkingSetSize             uintptr
	QuotaPeakPagedPoolUsage    uintptr
	QuotaPagedPoolUsage        uintptr
	QuotaPeakNonPagedPoolUsage uintptr
	QuotaNonPagedPoolUsage     uintptr
	PagefileUsage              uintptr
	PeakPagefileUsage          uintptr
}

func platformSnapshot() (string, uint64, uint64, uint64, uint64) {
	var creation, exit, kernel, user syscall.Filetime
	proc, _ := syscall.GetCurrentProcess()
	_ = syscall.GetProcessTimes(proc, &creation, &exit, &kernel, &user)
	process := filetimeValue(kernel) + filetimeValue(user)
	system := systemTimeValue()
	used, total := memoryStatus(proc)
	return fmt.Sprintf("windows/%s", runtime.GOARCH), process, system, used, total
}

func filetimeValue(v syscall.Filetime) uint64 {
	return uint64(v.HighDateTime)<<32 | uint64(v.LowDateTime)
}

func systemTimeValue() uint64 {
	k := syscall.NewLazyDLL("kernel32.dll")
	p := k.NewProc("GetSystemTimes")
	var idle, kernel, user syscall.Filetime
	if r, _, _ := p.Call(uintptr(unsafe.Pointer(&idle)), uintptr(unsafe.Pointer(&kernel)), uintptr(unsafe.Pointer(&user))); r != 0 {
		return filetimeValue(kernel) + filetimeValue(user)
	}
	return 0
}

func memoryStatus(proc syscall.Handle) (uint64, uint64) {
	k := syscall.NewLazyDLL("kernel32.dll")
	p := k.NewProc("GlobalMemoryStatusEx")
	m := memoryStatusEx{Length: uint32(unsafe.Sizeof(memoryStatusEx{}))}
	r, _, _ := p.Call(uintptr(unsafe.Pointer(&m)))
	if r == 0 {
		return 0, 0
	}
	psapi := syscall.NewLazyDLL("psapi.dll")
	pm := psapi.NewProc("GetProcessMemoryInfo")
	c := processMemoryCounters{CB: uint32(unsafe.Sizeof(processMemoryCounters{}))}
	r, _, _ = pm.Call(uintptr(proc), uintptr(unsafe.Pointer(&c)), uintptr(c.CB))
	if r == 0 {
		return 0, m.TotalPhys
	}
	return uint64(c.WorkingSetSize), m.TotalPhys
}
