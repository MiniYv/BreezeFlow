package archcheck

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot resolve caller")
	}
	return filepath.Join(filepath.Dir(file), "..", "..")
}

func TestLayering(t *testing.T) {
	root := repoRoot(t)
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("repo root not found: %v", err)
	}
	vs, err := LayeringViolations(root)
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	for _, v := range vs {
		t.Error(v)
	}
}


func TestSDKIsolation(t *testing.T) {
	vs, err := SDKViolations(repoRoot(t))
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	for _, v := range vs {
		t.Error(v)
	}
}
