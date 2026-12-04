package manager

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMediaCacheCleanupExpiresAndBoundsIndexedFiles(t *testing.T) {
	root := t.TempDir()
	cache := newMediaCache(root)
	if err := os.MkdirAll(cache.root, 0o755); err != nil {
		t.Fatal(err)
	}
	oldPath := filepath.Join(cache.root, "old.bin")
	newPath := filepath.Join(cache.root, "new.bin")
	outside := filepath.Join(root, "..", "outside.bin")
	if err := os.WriteFile(oldPath, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newPath, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outside, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	yesterday := time.Now().Add(-8 * 24 * time.Hour)
	if err := os.Chtimes(oldPath, yesterday, yesterday); err != nil {
		t.Fatal(err)
	}
	cache.index["old"] = oldPath
	cache.index["new"] = newPath
	cache.index["outside"] = outside
	cache.cleanupWithLimits(time.Now(), 7*24*time.Hour, 1)
	if _, err := os.Stat(oldPath); !os.IsNotExist(err) {
		t.Fatalf("expired file remains: %v", err)
	}
	if _, err := os.Stat(newPath); !os.IsNotExist(err) {
		t.Fatalf("size overflow file remains: %v", err)
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatalf("outside file removed: %v", err)
	}
	if _, ok := cache.index["outside"]; ok {
		t.Fatal("outside index entry remains")
	}
}
