//go:build !linux

package boot

import "testing"

func TestDefaultSourceOffLinux(t *testing.T) {
	if got := defaultSourceKind(); got != "tcp" {
		t.Fatalf("defaultSourceKind() = %q, want tcp", got)
	}
	s := defaultSource()
	if s.Kind != "tcp" || s.Addr != "127.0.0.1:6700" {
		t.Fatalf("defaultSource() = %+v, want tcp@127.0.0.1:6700", s)
	}
	if got := defaultInjectMode("qq"); got != "auto" {
		t.Fatalf("defaultInjectMode(qq) = %q, want auto", got)
	}
}
