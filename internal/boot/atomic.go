package boot

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"time"
)

var (
	renameRetryDelays = []time.Duration{
		15 * time.Millisecond,
		35 * time.Millisecond,
		75 * time.Millisecond,
		140 * time.Millisecond,
	}
	// Test hooks for deterministic fault injection.
	atomicRenameFn = os.Rename
	atomicSleepFn  = time.Sleep
)

// ConfigLoadResult describes raw config bytes obtained during load/inspect.
type ConfigLoadResult struct {
	Raw                 []byte
	RecoveredFromBackup bool
	Missing             bool
}

func randomHexSuffix(nBytes int) string {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

func isRetryableRenameErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EBUSY) || errors.Is(err, os.ErrPermission) {
		return true
	}
	if runtime.GOOS == "windows" {
		var errno syscall.Errno
		if errors.As(err, &errno) {
			// ERROR_ACCESS_DENIED (5), ERROR_SHARING_VIOLATION (32), ERROR_LOCK_VIOLATION (33).
			return errno == 5 || errno == 32 || errno == 33
		}
	}
	return false
}

func isCrossDeviceOrBusyErr(err error) bool {
	return errors.Is(err, syscall.EXDEV) || errors.Is(err, syscall.EBUSY)
}

func writeInPlaceWithFsync(target string, data []byte, perm os.FileMode) error {
	f, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// AtomicWriteFileWithFsync writes data to a uniquely named O_EXCL temp file in
// target's directory, fsyncs and closes it, then renames it into place with
// Windows lock retry backoff [15,35,75,140]ms and Docker EXDEV/EBUSY fallback.
// It never leaves behind stray .tmp-* files.
func AtomicWriteFileWithFsync(target string, data []byte, perm os.FileMode) error {
	if perm == 0 {
		perm = 0o600
	}
	if dir := filepath.Dir(target); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("boot: create parent dir: %w", err)
		}
	}

	var tmpPath string
	var f *os.File
	var openErr error
	pid := os.Getpid()
	for attempt := 0; attempt < 5; attempt++ {
		tmpPath = fmt.Sprintf("%s.tmp-%d-%s", target, pid, randomHexSuffix(8))
		f, openErr = os.OpenFile(tmpPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
		if openErr == nil {
			break
		}
		if !os.IsExist(openErr) {
			return fmt.Errorf("boot: create temp file: %w", openErr)
		}
	}
	if openErr != nil {
		return fmt.Errorf("boot: create unique temp file: %w", openErr)
	}

	cleanupTmp := true
	defer func() {
		if cleanupTmp && tmpPath != "" {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return fmt.Errorf("boot: write temp file: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("boot: sync temp file: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("boot: close temp file: %w", err)
	}

	var renameErr error
	for attempt := 0; attempt <= len(renameRetryDelays); attempt++ {
		renameErr = atomicRenameFn(tmpPath, target)
		if renameErr == nil {
			cleanupTmp = false
			return nil
		}
		if errors.Is(renameErr, syscall.EXDEV) {
			break
		}
		if attempt < len(renameRetryDelays) && isRetryableRenameErr(renameErr) {
			atomicSleepFn(renameRetryDelays[attempt])
			continue
		}
		break
	}

	// Docker single-file bind mounts fail rename with EXDEV or EBUSY; fall back
	// to in-place truncate+fsync and let defer remove the temp file.
	if isCrossDeviceOrBusyErr(renameErr) {
		if err := writeInPlaceWithFsync(target, data, perm); err != nil {
			return fmt.Errorf("boot: fallback in-place write %s: %w (after rename: %v)", target, err, renameErr)
		}
		return nil
	}

	return fmt.Errorf("boot: replace %s: %w", target, renameErr)
}

func isValidJSONObject(raw []byte) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return false
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return false
	}
	return obj != nil
}

// WriteConfigWithBackup updates <path>.bak with the previous valid JSON object
// before atomically writing data to path, and seeds <path>.bak if absent.
func WriteConfigWithBackup(path string, data []byte) error {
	bakPath := path + ".bak"
	if existing, err := os.ReadFile(path); err == nil && isValidJSONObject(existing) {
		if err := AtomicWriteFileWithFsync(bakPath, existing, 0o600); err != nil {
			return fmt.Errorf("boot: write backup %s: %w", bakPath, err)
		}
	}
	if err := AtomicWriteFileWithFsync(path, data, 0o600); err != nil {
		return err
	}
	if _, err := os.Stat(bakPath); os.IsNotExist(err) && isValidJSONObject(data) {
		_ = AtomicWriteFileWithFsync(bakPath, data, 0o600)
	}
	return nil
}

// LoadConfigWithRecovery reads path and self-heals a 0-byte/whitespace-only
// primary file from <path>.bak (writing the recovered JSON atomically back to path).
func LoadConfigWithRecovery(path string) (ConfigLoadResult, error) {
	return loadConfigRaw(path, false)
}

// InspectConfigReadOnly inspects path without writing to disk. When path is
// 0-byte/empty and <path>.bak holds a valid JSON object, it returns the backup
// content with RecoveredFromBackup=true while leaving path untouched.
func InspectConfigReadOnly(path string) (ConfigLoadResult, error) {
	return loadConfigRaw(path, true)
}

func loadConfigRaw(path string, readOnly bool) (ConfigLoadResult, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return ConfigLoadResult{Missing: true}, nil
		}
		return ConfigLoadResult{}, fmt.Errorf("boot: read %s: %w", path, err)
	}
	if len(bytes.TrimSpace(raw)) > 0 {
		return ConfigLoadResult{Raw: raw}, nil
	}

	// Primary config exists on disk but is empty (e.g. 0-byte power-loss truncation).
	bakPath := path + ".bak"
	bakRaw, bakErr := os.ReadFile(bakPath)
	if bakErr != nil || !isValidJSONObject(bakRaw) {
		return ConfigLoadResult{}, fmt.Errorf("boot: config %s is empty/corrupted and backup %s is missing or invalid", path, bakPath)
	}
	if !readOnly {
		if err := AtomicWriteFileWithFsync(path, bakRaw, 0o600); err != nil {
			return ConfigLoadResult{}, fmt.Errorf("boot: restore %s from %s: %w", path, bakPath, err)
		}
	}
	return ConfigLoadResult{Raw: bakRaw, RecoveredFromBackup: true}, nil
}
