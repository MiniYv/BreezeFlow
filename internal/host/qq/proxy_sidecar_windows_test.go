//go:build windows

package qq

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestProxySidecarTracksLoadedSystemWinMM(t *testing.T) {
	root := t.TempDir()
	qqExe := filepath.Join(root, "QQ.exe")
	if err := os.WriteFile(qqExe, []byte("test"), 0o600); err != nil {
		t.Fatal(err)
	}
	cleanup, dir, err := prepareProxySidecar(qqExe)
	if err != nil {
		t.Fatal(err)
	}
	if cleanup == nil {
		t.Fatal("expected this test to create a sidecar")
	}
	sidecar := filepath.Join(dir, "bfwinmm.dll")
	if _, err := os.Stat(sidecar); err != nil {
		t.Fatalf("sidecar missing: %v", err)
	}
	dll, err := syscall.LoadDLL(sidecar)
	if err != nil {
		t.Fatalf("load alternate-name system winmm: %v", err)
	}
	if cleanup() {
		t.Fatal("cleanup unexpectedly removed a loaded DLL")
	}
	if err := dll.Release(); err != nil {
		t.Fatal(err)
	}
	if !cleanup() {
		t.Fatal("cleanup failed after DLL unload")
	}
	if _, err := os.Stat(sidecar); !os.IsNotExist(err) {
		t.Fatalf("sidecar remains after cleanup: %v", err)
	}
}
