//go:build !linux

package boot

import (
	"runtime"
	"testing"
)

func TestDefaultSourceOffLinux(t *testing.T) {
	if runtime.GOOS == "windows" {
		if got := defaultSourceKind(); got != "qq" {
			t.Fatalf("defaultSourceKind() = %q, want qq", got)
		}
		s := defaultSource()
		if s.Kind != "qq" || s.ProcessName != "QQ.exe" || s.DLLPath != `bin\winmm.dll` || s.AutoInject {
			t.Fatalf("defaultSource() = %+v, want qq with bin\\winmm.dll and no auto inject", s)
		}
	} else {
		if got := defaultSourceKind(); got != "tcp" {
			t.Fatalf("defaultSourceKind() = %q, want tcp", got)
		}
		s := defaultSource()
		if s.Kind != "tcp" || s.Addr != "127.0.0.1:6700" {
			t.Fatalf("defaultSource() = %+v, want tcp@127.0.0.1:6700", s)
		}
	}
	if got := defaultInjectMode("qq"); got != "auto" {
		t.Fatalf("defaultInjectMode(qq) = %q, want auto", got)
	}
}
