package boot

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestTokenCustomOmittedFromJSON(t *testing.T) {
	cfg := Default()
	cfg.WebUI.TokenCustom = true
	cfg.WebUI.TokenPersistent = true

	dir := t.TempDir()
	path := filepath.Join(dir, "obrt.json")
	if err := cfg.Save(path); err != nil {
		t.Fatalf("Save: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if strings.Contains(string(raw), "TokenCustom") || strings.Contains(string(raw), "TokenPersistent") {
		t.Fatalf("internal token flags leaked into config JSON:\n%s", string(raw))
	}
}

func TestAtomicWriteRetryAndEXDEVFallback(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "obrt.json")

	// 1. Transient Windows/POSIX lock errors succeed after retries with exact backoff schedule.
	origRename := atomicRenameFn
	origSleep := atomicSleepFn
	t.Cleanup(func() {
		atomicRenameFn = origRename
		atomicSleepFn = origSleep
	})

	var sleeps []time.Duration
	attempts := 0
	atomicSleepFn = func(d time.Duration) { sleeps = append(sleeps, d) }
	atomicRenameFn = func(oldpath, newpath string) error {
		attempts++
		if attempts <= 2 {
			return syscall.EACCES
		}
		return os.Rename(oldpath, newpath)
	}

	payload := []byte(`{"version":"1"}`)
	if err := AtomicWriteFileWithFsync(target, payload, 0o600); err != nil {
		t.Fatalf("expected retry success, got: %v", err)
	}
	if attempts != 3 {
		t.Fatalf("attempts=%d, want 3", attempts)
	}
	if len(sleeps) != 2 || sleeps[0] != 15*time.Millisecond || sleeps[1] != 35*time.Millisecond {
		t.Fatalf("unexpected retry sleeps: %v", sleeps)
	}
	got, _ := os.ReadFile(target)
	if string(got) != string(payload) {
		t.Fatalf("got %q, want %q", got, payload)
	}
	assertNoTempFiles(t, dir)

	// 2. Docker single-file bind mount EXDEV falls back to in-place write + cleanup tmp.
	atomicRenameFn = func(oldpath, newpath string) error {
		return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: syscall.EXDEV}
	}
	payload2 := []byte(`{"version":"2"}`)
	if err := AtomicWriteFileWithFsync(target, payload2, 0o600); err != nil {
		t.Fatalf("EXDEV fallback failed: %v", err)
	}
	got, _ = os.ReadFile(target)
	if string(got) != string(payload2) {
		t.Fatalf("EXDEV fallback content=%q, want %q", got, payload2)
	}
	assertNoTempFiles(t, dir)

	// 3. Persistent EBUSY falls back to in-place write after exhausting retries.
	sleeps = nil
	atomicRenameFn = func(oldpath, newpath string) error {
		return syscall.EBUSY
	}
	payload3 := []byte(`{"version":"3"}`)
	if err := AtomicWriteFileWithFsync(target, payload3, 0o600); err != nil {
		t.Fatalf("EBUSY fallback failed: %v", err)
	}
	if len(sleeps) != 4 {
		t.Fatalf("EBUSY should retry 4 times before fallback, got %d sleeps", len(sleeps))
	}
	got, _ = os.ReadFile(target)
	if string(got) != string(payload3) {
		t.Fatalf("EBUSY fallback content=%q, want %q", got, payload3)
	}
	assertNoTempFiles(t, dir)

	// 4. Unrecoverable rename error cleans up temp file and returns error.
	atomicRenameFn = func(oldpath, newpath string) error {
		return errors.New("boom")
	}
	if err := AtomicWriteFileWithFsync(target, []byte(`{"version":"4"}`), 0o600); err == nil {
		t.Fatal("expected error for unrecoverable rename failure")
	}
	assertNoTempFiles(t, dir)
}

func assertNoTempFiles(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp-") {
			t.Fatalf("stray temp file left behind: %s", e.Name())
		}
	}
}

func TestConfigBackupZeroByteSelfHealAndReadOnlyInspect(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "obrt.json")

	cfg := Default()
	cfg.Version = "0.3.99"
	cfg.WebUI.Port = 9555
	if err := cfg.Save(path); err != nil {
		t.Fatalf("first Save: %v", err)
	}
	// Second save rotates first snapshot to .bak and updates primary.
	cfg.WebUI.Port = 9556
	if err := cfg.Save(path); err != nil {
		t.Fatalf("second Save: %v", err)
	}
	// Third save rotates 9556 into .bak.
	cfg.WebUI.Port = 9557
	if err := cfg.Save(path); err != nil {
		t.Fatalf("third Save: %v", err)
	}

	// Simulate 0-byte power-loss truncation of primary file.
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatalf("truncate: %v", err)
	}

	// Read-only diagnostic inspect must recover from .bak WITHOUT touching disk.
	inspected, recovered, err := InspectReadOnly(path)
	if err != nil {
		t.Fatalf("InspectReadOnly: %v", err)
	}
	if !recovered {
		t.Fatal("expected RecoveredFromBackup=true in InspectReadOnly")
	}
	if inspected.WebUI.Port != 9556 {
		t.Fatalf("inspected port=%d, want 9556 (from .bak)", inspected.WebUI.Port)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat primary: %v", err)
	}
	if info.Size() != 0 {
		t.Fatalf("InspectReadOnly modified 0-byte primary file on disk: size=%d", info.Size())
	}

	// Formal Load must recover from .bak AND atomically repair primary file on disk.
	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load with recovery: %v", err)
	}
	if loaded.WebUI.Port != 9556 {
		t.Fatalf("loaded port=%d, want 9556", loaded.WebUI.Port)
	}
	repaired, err := os.ReadFile(path)
	if err != nil || len(repaired) == 0 {
		t.Fatalf("primary file was not repaired on disk: len=%d err=%v", len(repaired), err)
	}
	var obj map[string]any
	if err := json.Unmarshal(repaired, &obj); err != nil {
		t.Fatalf("repaired primary is not valid JSON: %v", err)
	}

	// Both primary and .bak corrupted/empty must return clear diagnostic error.
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".bak", []byte("not-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("expected error when both primary and backup are unusable")
	}
}

func TestDetectPortConflictsMatrix(t *testing.T) {
	cases := []struct {
		name     string
		a, b     ListenEndpoint
		conflict bool
	}{
		{
			name:     "exact ipv4 match",
			a:        ListenEndpoint{Name: "a", Host: "127.0.0.1", Port: 3000, Enabled: true},
			b:        ListenEndpoint{Name: "b", Host: "127.0.0.1", Port: 3000, Enabled: true},
			conflict: true,
		},
		{
			name:     "localhost vs 127.0.0.1",
			a:        ListenEndpoint{Name: "a", Host: "localhost", Port: 3000, Enabled: true},
			b:        ListenEndpoint{Name: "b", Host: "127.0.0.1", Port: 3000, Enabled: true},
			conflict: true,
		},
		{
			name:     "ipv4 vs 0.0.0.0 wildcard",
			a:        ListenEndpoint{Name: "a", Host: "127.0.0.1", Port: 3000, Enabled: true},
			b:        ListenEndpoint{Name: "b", Host: "0.0.0.0", Port: 3000, Enabled: true},
			conflict: true,
		},
		{
			name:     "ipv4 vs :: any wildcard",
			a:        ListenEndpoint{Name: "a", Host: "127.0.0.1", Port: 3000, Enabled: true},
			b:        ListenEndpoint{Name: "b", Host: "::", Port: 3000, Enabled: true},
			conflict: true,
		},
		{
			name:     "ipv6 loopback vs :: any wildcard",
			a:        ListenEndpoint{Name: "a", Host: "::1", Port: 3000, Enabled: true},
			b:        ListenEndpoint{Name: "b", Host: "[::]", Port: 3000, Enabled: true},
			conflict: true,
		},
		{
			name:     "0.0.0.0 vs :: wildcard",
			a:        ListenEndpoint{Name: "a", Host: "0.0.0.0", Port: 3000, Enabled: true},
			b:        ListenEndpoint{Name: "b", Host: "0:0:0:0:0:0:0:0", Port: 3000, Enabled: true},
			conflict: true,
		},
		{
			name:     "ipv4 loopback vs ipv6 loopback no conflict",
			a:        ListenEndpoint{Name: "a", Host: "127.0.0.1", Port: 3000, Enabled: true},
			b:        ListenEndpoint{Name: "b", Host: "::1", Port: 3000, Enabled: true},
			conflict: false,
		},
		{
			name:     "ipv6 loopback vs ipv4 wildcard no conflict",
			a:        ListenEndpoint{Name: "a", Host: "::1", Port: 3000, Enabled: true},
			b:        ListenEndpoint{Name: "b", Host: "0.0.0.0", Port: 3000, Enabled: true},
			conflict: false,
		},
		{
			name:     "different ipv4 loopback addresses no conflict",
			a:        ListenEndpoint{Name: "a", Host: "127.0.0.1", Port: 3000, Enabled: true},
			b:        ListenEndpoint{Name: "b", Host: "127.0.0.2", Port: 3000, Enabled: true},
			conflict: false,
		},
		{
			name:     "port 0 dynamic never conflicts",
			a:        ListenEndpoint{Name: "a", Host: "0.0.0.0", Port: 0, Enabled: true},
			b:        ListenEndpoint{Name: "b", Host: "0.0.0.0", Port: 0, Enabled: true},
			conflict: false,
		},
		{
			name:     "disabled listener never conflicts",
			a:        ListenEndpoint{Name: "a", Host: "0.0.0.0", Port: 3000, Enabled: true},
			b:        ListenEndpoint{Name: "b", Host: "127.0.0.1", Port: 3000, Enabled: false},
			conflict: false,
		},
		{
			name:     "different ports no conflict",
			a:        ListenEndpoint{Name: "a", Host: "0.0.0.0", Port: 3000, Enabled: true},
			b:        ListenEndpoint{Name: "b", Host: "0.0.0.0", Port: 3001, Enabled: true},
			conflict: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := DetectPortConflicts([]ListenEndpoint{tc.a, tc.b})
			if tc.conflict && len(got) == 0 {
				t.Fatalf("expected conflict between %+v and %+v", tc.a, tc.b)
			}
			if !tc.conflict && len(got) > 0 {
				t.Fatalf("unexpected conflict: %v", got)
			}
		})
	}
}

func TestConfigValidatePortConflictsAndServerDedupe(t *testing.T) {
	// Primary HTTP mirrored in Servers["http"] must NOT self-conflict.
	cfg := Default()
	cfg.Instances[0].OneBot.HTTP = OneBotHTTP{Enabled: true, Host: "127.0.0.1", Port: 3000, Path: "/"}
	cfg.Instances[0].OneBot.Servers = []ServerConfig{
		{ID: "http", Kind: "http", Host: "127.0.0.1", Port: 3000, Enabled: true},
		{ID: "wh", Kind: "http-client", Host: "127.0.0.1", Port: 3000, Enabled: true, Target: "http://127.0.0.1:8080"},
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("expected valid config without false self-conflict, got: %v", err)
	}

	// WebUI on 0.0.0.0:9420 conflicts with enabled HTTP on 127.0.0.1:9420.
	cfg.Instances[0].OneBot.Servers[0].Port = 9420
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected conflict between webui (0.0.0.0:9420) and instance http (127.0.0.1:9420)")
	}
}
