package config

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestForAndAtDir(t *testing.T) {
	runtimeDir := filepath.Join("root", "runtime")
	p := For(runtimeDir)
	wantDir := filepath.Join(runtimeDir, DirName)
	if p.Dir != wantDir {
		t.Fatalf("Dir = %q, want %q", p.Dir, wantDir)
	}
	if p.Obrt != filepath.Join(wantDir, ObrtFileName) ||
		p.Permissions != filepath.Join(wantDir, PermissionsFileName) ||
		p.Cache != filepath.Join(wantDir, CacheFileName) {
		t.Fatalf("unexpected layout: %+v", p)
	}
	if p.InstancesDir != filepath.Join(wantDir, InstancesDirName) ||
		p.Registry != filepath.Join(wantDir, InstancesDirName, RegistryFileName) {
		t.Fatalf("unexpected instance layout: %+v", p)
	}
	if got := p.InstanceFile("qq-100001"); got != filepath.Join(wantDir, InstancesDirName, "qq-100001", InstanceFileName) {
		t.Fatalf("InstanceFile = %q", got)
	}
	if got := p.LegacyObrt(); got != filepath.Join(runtimeDir, ObrtFileName) {
		t.Fatalf("LegacyObrt = %q", got)
	}
	custom := AtDir(filepath.Join("elsewhere", "cfg"))
	if custom.LegacyObrt() != "" {
		t.Fatalf("custom dir must not report legacy path: %q", custom.LegacyObrt())
	}
}

func TestResolvePathVariants(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, DirName)
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		t.Fatal(err)
	}

	legacy := filepath.Join(root, ObrtFileName)
	p, err := Resolve(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if p.Dir != configDir || p.Obrt != filepath.Join(configDir, ObrtFileName) {
		t.Fatalf("legacy resolve = %+v", p)
	}
	if p.LegacyObrt() != legacy {
		t.Fatalf("legacy path = %q", p.LegacyObrt())
	}

	p, err = Resolve(filepath.Join(configDir, ObrtFileName))
	if err != nil {
		t.Fatal(err)
	}
	if p.Obrt != filepath.Join(configDir, ObrtFileName) || p.Permissions != filepath.Join(configDir, PermissionsFileName) {
		t.Fatalf("config file resolve = %+v", p)
	}

	p, err = Resolve(configDir)
	if err != nil {
		t.Fatal(err)
	}
	if p.Dir != configDir {
		t.Fatalf("config dir resolve = %+v", p)
	}

	p, err = Resolve(root)
	if err != nil {
		t.Fatal(err)
	}
	if p.Dir != configDir {
		t.Fatalf("runtime dir resolve = %+v", p)
	}

	custom := filepath.Join(root, "custom.json")
	p, err = Resolve(custom)
	if err != nil {
		t.Fatal(err)
	}
	if p.Obrt != custom || p.Dir != root || p.Permissions != filepath.Join(root, PermissionsFileName) {
		t.Fatalf("custom file resolve = %+v", p)
	}

	customInConfig := filepath.Join(configDir, "custom.json")
	p, err = Resolve(customInConfig)
	if err != nil {
		t.Fatal(err)
	}
	if p.Obrt != customInConfig || p.Dir != configDir {
		t.Fatalf("custom config file resolve = %+v", p)
	}
}

func TestEmptyResolveEndsInConfig(t *testing.T) {
	p, err := Resolve("")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(p.Dir) != DirName || filepath.Base(p.Obrt) != ObrtFileName {
		t.Fatalf("empty resolve = %+v", p)
	}
}

func TestWriteFileAtomicAndPermissions(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, DirName, ObrtFileName)
	first := []byte(`{"version":"one"}`)
	if err := WriteFileAtomic(path, first, 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(first) {
		t.Fatalf("content = %q", got)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != ObrtFileName {
		t.Fatalf("temp files left behind: %v", entries)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("file mode = %o", info.Mode().Perm())
		}
		dirInfo, err := os.Stat(filepath.Dir(path))
		if err != nil {
			t.Fatal(err)
		}
		if dirInfo.Mode().Perm() != 0o700 {
			t.Fatalf("dir mode = %o", dirInfo.Mode().Perm())
		}
	}

	second := []byte(`{"version":"two"}`)
	if err := WriteFileAtomic(path, second, 0o600); err != nil {
		t.Fatalf("overwrite: %v", err)
	}
	got, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(second) {
		t.Fatalf("overwritten content = %q", got)
	}
}

func TestEnsureDirRejectsNonDirectory(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "not-dir")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := EnsureDir(file); err == nil {
		t.Fatal("EnsureDir accepted a regular file")
	}
	if err := EnsureDir(""); err == nil {
		t.Fatal("EnsureDir accepted an empty path")
	}
}

func TestSymlinkTargetsRejected(t *testing.T) {
	root := t.TempDir()
	realDir := filepath.Join(root, "real")
	if err := os.MkdirAll(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(root, DirName)
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if err := EnsureDir(linkDir); err == nil {
		t.Fatal("EnsureDir accepted a symlinked config dir")
	}
	if err := WriteFileAtomic(filepath.Join(linkDir, ObrtFileName), []byte("{}"), 0o600); err == nil {
		t.Fatal("WriteFileAtomic accepted a symlinked config dir")
	}

	plain := filepath.Join(root, "plain")
	if err := os.MkdirAll(plain, 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(plain, "target.json")
	if err := os.WriteFile(target, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(plain, "link.json")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("file symlink unavailable: %v", err)
	}
	if _, err := ReadFileNoSymlink(link); err == nil {
		t.Fatal("ReadFileNoSymlink read a symlink")
	}
	if err := WriteFileAtomic(link, []byte("{}"), 0o600); err == nil {
		t.Fatal("WriteFileAtomic wrote through a symlink")
	}
}
