package qq

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestSameProfileDir(t *testing.T) {
	base := filepath.Join(t.TempDir(), "qq-profile-2")
	other := strings.ToUpper(base) + string(filepath.Separator)
	if !SameProfileDir(base, other) {
		t.Fatal("expected case/separator-insensitive match")
	}
	if SameProfileDir(filepath.Join(t.TempDir(), "QQ"), base) {
		t.Fatal("different profiles must not match")
	}
	if SameProfileDir("", base) {
		t.Fatal("empty profile must not match")
	}
}

func TestManagedProfileDirIsUnderDataDir(t *testing.T) {
	root := t.TempDir()
	got := ManagedProfileDir(root, 1410605214)
	want := filepath.Join(root, "qq-profiles", "qq-1410605214")
	if got != want {
		t.Fatalf("managed profile = %q, want %q", got, want)
	}
	if ManagedProfileDir(root, 0) != "" {
		t.Fatal("zero uin must not produce a profile path")
	}
}
