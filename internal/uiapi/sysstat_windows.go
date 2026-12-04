//go:build windows

package uiapi

// sysstat_windows.go -- kernel32 counters, no cgo and no extra module.

import (
	"fmt"
	"syscall"
	"unsafe"
)

var (
	k32                = syscall.NewLazyDLL("kernel32.dll")
	ntdll              = syscall.NewLazyDLL("ntdll.dll")
	procGetSystemTimes = k32.NewProc("GetSystemTimes")
	procGlobalMemory   = k32.NewProc("GlobalMemoryStatusEx")
	procDiskFree       = k32.NewProc("GetDiskFreeSpaceExW")
	procRtlGetVersion  = ntdll.NewProc("RtlGetVersion")
)

type memoryStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

type osVersionInfoEx struct {
	OSVersionInfoSize uint32
	MajorVersion      uint32
	MinorVersion      uint32
	BuildNumber       uint32
	PlatformID        uint32
	CSDVersion        [128]uint16
}

type fileTime struct{ Low, High uint32 }

func (f fileTime) u64() uint64 { return uint64(f.High)<<32 | uint64(f.Low) }

// platformCPU sums kernel+user and subtracts idle, all in 100ns units.
func platformCPU() (idle, total uint64, err error) {
	var i, k, u fileTime
	r, _, e := procGetSystemTimes.Call(uintptr(unsafe.Pointer(&i)), uintptr(unsafe.Pointer(&k)), uintptr(unsafe.Pointer(&u)))
	if r == 0 {
		return 0, 0, e
	}
	idle = i.u64()
	total = k.u64() + u.u64()
	return idle, total, nil
}

// platformMem reports physical memory and treats the page file beyond RAM as swap.
func platformMem() (memUsed, memTotal, swapUsed, swapTotal uint64, err error) {
	var m memoryStatusEx
	m.Length = uint32(unsafe.Sizeof(m))
	r, _, e := procGlobalMemory.Call(uintptr(unsafe.Pointer(&m)))
	if r == 0 {
		return 0, 0, 0, 0, e
	}
	memTotal, memUsed = m.TotalPhys, m.TotalPhys-m.AvailPhys
	if m.TotalPageFile > m.TotalPhys {
		swapTotal = m.TotalPageFile - m.TotalPhys
		swapUsed = swapTotal - (m.AvailPageFile - m.AvailPhys)
	}
	return
}

// platformDisk reports the volume holding the current directory.
func platformDisk() (used, total uint64, err error) {
	root, err := syscall.UTF16PtrFromString("C:\\")
	if err != nil {
		return
	}
	var freeAvail, totalBytes, freeTotal uint64
	r, _, e := procDiskFree.Call(
		uintptr(unsafe.Pointer(root)),
		uintptr(unsafe.Pointer(&freeAvail)),
		uintptr(unsafe.Pointer(&totalBytes)),
		uintptr(unsafe.Pointer(&freeTotal)),
	)
	if r == 0 {
		return 0, 0, e
	}
	total = totalBytes
	if totalBytes >= freeTotal {
		used = totalBytes - freeTotal
	}
	return
}

// platformCPUName reads ProcessorNameString from the registry.
func platformCPUName() string {
	const hklm = 0x80000002
	const rrfRTSZ = 2
	advapi := syscall.NewLazyDLL("advapi32.dll")
	proc := advapi.NewProc("RegGetValueW")
	sub, _ := syscall.UTF16PtrFromString(`HARDWARE\DESCRIPTION\System\CentralProcessor\0`)
	val, _ := syscall.UTF16PtrFromString("ProcessorNameString")
	buf := make([]uint16, 256)
	size := uint32(len(buf) * 2)
	r, _, _ := proc.Call(
		uintptr(hklm),
		uintptr(unsafe.Pointer(sub)),
		uintptr(unsafe.Pointer(val)),
		uintptr(rrfRTSZ),
		0,
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&size)),
	)
	if r != 0 {
		return ""
	}
	return syscall.UTF16ToString(buf)
}

// platformOSName asks the kernel for its marketing version.
func platformOSName() string {
	var v osVersionInfoEx
	v.OSVersionInfoSize = uint32(unsafe.Sizeof(v))
	r, _, _ := procRtlGetVersion.Call(uintptr(unsafe.Pointer(&v)))
	if r != 0 {
		return "Windows"
	}
	return fmt.Sprintf("Windows %d.%d (build %d)", v.MajorVersion, v.MinorVersion, v.BuildNumber)
}
