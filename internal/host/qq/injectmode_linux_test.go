//go:build linux

package qq

import "testing"

func TestIsExternalInjectModeLinux(t *testing.T) {
	for _, mode := range []string{"", "auto", "external", "preload", "gdb", " AUTO ", "GDB"} {
		if !IsExternalInjectMode(mode) {
			t.Errorf("IsExternalInjectMode(%q) = false, want true", mode)
		}
	}
	for _, mode := range []string{"spawn", "attach", "proxy", "unknown"} {
		if IsExternalInjectMode(mode) {
			t.Errorf("IsExternalInjectMode(%q) = true, want false", mode)
		}
	}
}
