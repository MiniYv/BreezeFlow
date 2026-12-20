//go:build linux

package boot

import "testing"

func TestDefaultSourceLinux(t *testing.T) {
	if got := defaultSourceKind(); got != "qq" {
		t.Fatalf("defaultSourceKind() = %q, want qq", got)
	}
	s := defaultSource()
	if s.Kind != "qq" || s.InjectMode != "auto" || !s.AutoInject || s.ProcessName != "QQ" {
		t.Fatalf("defaultSource() = %+v, want qq/auto/autoInject/QQ", s)
	}
	if s.PipeName != "breezeflow24" {
		t.Fatalf("defaultSource() pipeName = %q, want breezeflow24", s.PipeName)
	}
	if got := defaultInjectMode("qq"); got != "auto" {
		t.Fatalf("defaultInjectMode(qq) = %q, want auto", got)
	}
	if got := defaultSourceAddr(); got != "" {
		t.Fatalf("defaultSourceAddr() = %q, want empty (goq socket path comes from BF_GOQ_SOCK)", got)
	}
}
