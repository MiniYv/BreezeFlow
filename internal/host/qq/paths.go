package qq

// paths.go resolves the runtime directories at startup instead of naming a drive.
//
// A build has to run from a copied directory, on any drive, on Windows or Linux,
// so the order is fixed: environment, then configuration, then <exe>/data. A
// relative configuration entry is resolved against the executable, not the
// current directory, because a copied tree is often started from elsewhere.

import (
	"sync"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// DataDirEnv overrides both the configuration and the default.
const DataDirEnv = "BREEZEFLOW_DATA_DIR"

var (
	// RPCDir holds the job files the file RPC answers with. Installing the goq
	// bridge fails without it, so it is created eagerly.
	RPCDir string
	// UIDCachePath holds the account-number to uid pairs learned from events.
	UIDCachePath string
	// GroupNamesPath holds the group-code to title cache, learned from events.
	GroupNamesPath string
	// TempDir holds media downloaded or decoded for sending.
	TempDir string

	configDataDir string
	pathsReady    bool
	// pathsMu serializes EnsurePaths: the capture bridge and the RPC client are
	// started from different goroutines, and both resolve these globals.
	pathsMu sync.Mutex
)

// InitPaths resolves and creates the runtime directories.
//
// Called by the composition root before any QQ traffic: without these
// directories the bridge cannot be installed and no action works.
func InitPaths(dataDir string) error {
	configDataDir = strings.TrimSpace(dataDir)
	return EnsurePaths()
}

// ensurePaths is idempotent, and the standalone tools rely on that: they never
// call InitPaths and still need a usable RPC directory.
func EnsurePaths() error {
	pathsMu.Lock()
	defer pathsMu.Unlock()
	if pathsReady {
		return nil
	}
	root, err := dataRoot()
	if err != nil {
		return err
	}
	RPCDir = filepath.Join(root, "rpc")
	UIDCachePath = filepath.Join(root, "uid-cache.json")
	GroupNamesPath = filepath.Join(root, "group-names.json")
	TempDir = filepath.Join(root, "tmp")
	for _, dir := range []string{root, RPCDir, TempDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("qq: create %s: %w", dir, err)
		}
	}
	pathsReady = true
	return nil
}

// uidCacheFile returns the resolved UID cache path under the paths lock so a
// reader never observes the write EnsurePaths performs.
func uidCacheFile() string {
	pathsMu.Lock()
	defer pathsMu.Unlock()
	return UIDCachePath
}

// dataRoot applies the documented order.
func dataRoot() (string, error) {
	if v := strings.TrimSpace(os.Getenv(DataDirEnv)); v != "" {
		return filepath.Abs(v)
	}
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("qq: locate executable: %w", err)
	}
	base := filepath.Dir(exe)
	if configDataDir != "" {
		if filepath.IsAbs(configDataDir) {
			return configDataDir, nil
		}
		return filepath.Join(base, configDataDir), nil
	}
	return filepath.Join(base, "data"), nil
}
