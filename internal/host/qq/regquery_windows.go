package qq

// regquery: minimal registry string read used for QQ path autodetection.

import (
	"fmt"
	"syscall"
	"unsafe"
)

var advapi32 = syscall.NewLazyDLL("advapi32.dll")

var (
	procRegOpenKey   = advapi32.NewProc("RegOpenKeyExW")
	procRegQueryVal  = advapi32.NewProc("RegQueryValueExW")
	procRegEnumKeyEx = advapi32.NewProc("RegEnumKeyExW")
	procRegCloseKey  = advapi32.NewProc("RegCloseKey")
)

// regQueryString reads a REG_SZ value; root is a predefined HKEY uintptr.
func regQueryString(root uintptr, sub, name string) (string, error) {
	subP, _ := syscall.UTF16PtrFromString(sub)
	nameP, _ := syscall.UTF16PtrFromString(name)
	var h uintptr
	r, _, _ := procRegOpenKey.Call(root, uintptr(unsafe.Pointer(subP)), 0, 0x20019, uintptr(unsafe.Pointer(&h)))
	if r != 0 {
		return "", fmt.Errorf("reg open %x", r)
	}
	defer procRegCloseKey.Call(h)
	var size uint32
	r, _, _ = procRegQueryVal.Call(h, uintptr(unsafe.Pointer(nameP)), 0, 0, 0, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&size)))
	if r != 0 {
		return "", fmt.Errorf("reg size %x", r)
	}
	buf := make([]uint16, size/2+1)
	r, _, _ = procRegQueryVal.Call(h, uintptr(unsafe.Pointer(nameP)), 0, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&size)))
	if r != 0 {
		return "", fmt.Errorf("reg read %x", r)
	}
	// syscall.UTF16ToString trims at NUL
	return syscall.UTF16ToString(buf), nil
}

// regSubKeys returns the names of immediate child keys. Enumeration stops at
// the first ERROR_NO_MORE_ITEMS and skips transiently unreadable children.
func regSubKeys(root uintptr, sub string) ([]string, error) {
	subP, _ := syscall.UTF16PtrFromString(sub)
	var h uintptr
	r, _, _ := procRegOpenKey.Call(root, uintptr(unsafe.Pointer(subP)), 0, 0x20019, uintptr(unsafe.Pointer(&h)))
	if r != 0 {
		return nil, fmt.Errorf("reg open %x", r)
	}
	defer procRegCloseKey.Call(h)
	var names []string
	for i := uint32(0); ; i++ {
		buf := make([]uint16, 260)
		n := uint32(len(buf))
		r, _, _ = procRegEnumKeyEx.Call(h, uintptr(i), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n)), 0, 0, 0, 0)
		if r == 259 { // ERROR_NO_MORE_ITEMS
			break
		}
		if r != 0 {
			return names, fmt.Errorf("reg enum %s index %d: %x", sub, i, r)
		}
		names = append(names, syscall.UTF16ToString(buf[:n]))
	}
	return names, nil
}
