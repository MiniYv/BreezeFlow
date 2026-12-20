//go:build !linux

package qq

import "testing"

func TestIsExternalInjectModeOther(t *testing.T) {
	if !IsExternalInjectMode("external") || !IsExternalInjectMode(" EXTERNAL ") {
		t.Fatal("external mode must be recognized off Linux")
	}
	for _, mode := range []string{"", "auto", "preload", "gdb", "spawn", "attach", "proxy"} {
		if IsExternalInjectMode(mode) {
			t.Errorf("IsExternalInjectMode(%q) = true off Linux, want false", mode)
		}
	}
}
