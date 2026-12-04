//go:build windows

package qq

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"
)

var procGetSystemDirectoryW = syscall.NewLazyDLL("kernel32.dll").NewProc("GetSystemDirectoryW")

func needsProxySidecar(mode string) bool {
	return mode == "" || mode == "auto" || mode == "proxy" || mode == "attach" || mode == "spawn"
}

func systemDirectory() (string, error) {
	buf := make([]uint16, 32768)
	r, _, err := procGetSystemDirectoryW.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if r == 0 {
		return "", err
	}
	if r >= uintptr(len(buf)) {
		return "", fmt.Errorf("system directory path too long")
	}
	return syscall.UTF16ToString(buf[:r]), nil
}

// prepareProxySidecar creates the real system winmm under the alternate name
// consumed by the proxy. Existing files are never overwritten or removed.
func prepareProxySidecar(qqPath string) (func() bool, string, error) {
	if qqPath == "" {
		return nil, "", fmt.Errorf("qq: empty path for proxy sidecar")
	}
	systemDir, err := systemDirectory()
	if err != nil {
		return nil, "", fmt.Errorf("qq: locate Windows system directory: %w", err)
	}
	src := filepath.Join(systemDir, "winmm.dll")
	dst := filepath.Join(filepath.Dir(qqPath), "bfwinmm.dll")
	if _, err := os.Stat(dst); err == nil {
		return nil, filepath.Dir(qqPath), nil
	} else if !os.IsNotExist(err) {
		return nil, "", fmt.Errorf("qq: inspect %s: %w", dst, err)
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return nil, "", fmt.Errorf("qq: read system winmm.dll: %w", err)
	}
	f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return nil, "", fmt.Errorf("qq: create temporary %s: %w", dst, err)
	}
	if _, err = f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(dst)
		return nil, "", fmt.Errorf("qq: write temporary %s: %w", dst, err)
	}
	if err = f.Close(); err != nil {
		_ = os.Remove(dst)
		return nil, "", fmt.Errorf("qq: close temporary %s: %w", dst, err)
	}
	removed := false
	return func() bool {
		if removed {
			return true
		}
		if err := os.Remove(dst); err != nil {
			return false
		}
		removed = true
		return true
	}, filepath.Dir(qqPath), nil
}
