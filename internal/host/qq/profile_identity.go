package qq

import (
	"fmt"
	"path/filepath"
	"strings"
)

// ManagedProfileDir is the single place that places profiles we create under
// the runtime data directory on every OS. Existing discovered profiles keep
// their own configured path and are never moved implicitly.
func ManagedProfileDir(dataDir string, uin int64) string {
	if dataDir == "" || uin <= 0 {
		return ""
	}
	return filepath.Join(dataDir, "qq-profiles", fmt.Sprintf("qq-%d", uin))
}

// ProcessProfileDir returns the effective --user-data-dir of a QQ process,
// falling back to the platform default when the client was started without one.
func ProcessProfileDir(pid uint32) (string, error) {
	args, err := ProcessArgs(pid)
	if err != nil {
		return "", fmt.Errorf("qq: read command line for pid %d: %w", pid, err)
	}
	dir := ExtractUserDataDir(args)
	if dir == "" {
		dir = DefaultProfileDir()
	}
	if dir == "" {
		return "", fmt.Errorf("qq: profile for pid %d cannot be resolved", pid)
	}
	return dir, nil
}

// SameProfileDir compares two profile directories the way Windows does.
func SameProfileDir(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

// VerifyProcessProfile rejects a PID whose profile does not match the account
// this instance is configured for. Empty configured profile skips the check.
func VerifyProcessProfile(pid uint32, profile string) error {
	if profile == "" {
		return nil
	}
	actual, err := ProcessProfileDir(pid)
	if err != nil {
		return err
	}
	if !SameProfileDir(profile, actual) {
		return fmt.Errorf("qq: pid %d belongs to profile %q, not configured profile %q", pid, actual, profile)
	}
	return nil
}
