// Package config owns runtime configuration files under config/: paths,
// schema defaults, validation, atomic writes and legacy migration.
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	DirName             = "config"
	ObrtFileName        = "obrt.json"
	PermissionsFileName = "permissions.json"
	CacheFileName       = "cache.json"
	EventFilterFileName = "event-filter.json"
	InstancesDirName    = "instances"
	RegistryFileName    = "registry.json"
	InstanceFileName    = "instance.json"
)

// Paths are the runtime configuration file locations.
type Paths struct {
	Dir          string
	Obrt         string
	Permissions  string
	Cache        string
	EventFilter  string
	InstancesDir string
	Registry     string
}

// AtDir returns the file layout inside an existing config directory.
func AtDir(dir string) Paths {
	dir = filepath.Clean(dir)
	return Paths{
		Dir:          dir,
		Obrt:         filepath.Join(dir, ObrtFileName),
		Permissions:  filepath.Join(dir, PermissionsFileName),
		Cache:        filepath.Join(dir, CacheFileName),
		EventFilter:  filepath.Join(dir, EventFilterFileName),
		InstancesDir: filepath.Join(dir, InstancesDirName),
		Registry:     filepath.Join(dir, InstancesDirName, RegistryFileName),
	}
}

// InstanceDir returns the per-account directory for one instance id.
func (p Paths) InstanceDir(id string) string {
	return filepath.Join(p.InstancesDir, id)
}

// InstanceFile returns the per-account instance.json for one instance id.
func (p Paths) InstanceFile(id string) string {
	return filepath.Join(p.InstanceDir(id), InstanceFileName)
}

// For returns the config/ layout rooted at runtimeDir.
func For(runtimeDir string) Paths {
	if strings.TrimSpace(runtimeDir) == "" {
		runtimeDir = "."
	}
	return AtDir(filepath.Join(runtimeDir, DirName))
}

// LegacyObrt returns the pre-config-layout root obrt.json path, if known.
func (p Paths) LegacyObrt() string {
	clean := filepath.Clean(p.Dir)
	if filepath.Base(clean) != DirName {
		return ""
	}
	return filepath.Join(filepath.Dir(clean), ObrtFileName)
}

// Resolve turns an optional -config value into the runtime file layout.
// Empty values auto-detect beside the executable, then the working directory.
// A legacy root obrt.json path maps to the sibling config/ directory.
func Resolve(explicit string) (Paths, error) {
	if strings.TrimSpace(explicit) == "" {
		return For(detectRuntimeDir()), nil
	}
	clean := filepath.Clean(explicit)
	if info, err := os.Stat(clean); err == nil && info.IsDir() {
		if filepath.Base(clean) == DirName {
			return AtDir(clean), nil
		}
		return For(clean), nil
	}
	base := filepath.Base(clean)
	parent := filepath.Dir(clean)
	if base == ObrtFileName && filepath.Base(parent) != DirName {
		return For(parent), nil
	}
	if filepath.Base(parent) == DirName {
		paths := AtDir(parent)
		if base != ObrtFileName {
			paths.Obrt = clean
		}
		return paths, nil
	}
	// Custom config file paths keep sibling runtime files beside them.
	return Paths{
		Dir:          parent,
		Obrt:         clean,
		Permissions:  filepath.Join(parent, PermissionsFileName),
		Cache:        filepath.Join(parent, CacheFileName),
		EventFilter:  filepath.Join(parent, EventFilterFileName),
		InstancesDir: filepath.Join(parent, InstancesDirName),
		Registry:     filepath.Join(parent, InstancesDirName, RegistryFileName),
	}, nil
}

func detectRuntimeDir() string {
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		if hasRuntimeConfig(dir) {
			return dir
		}
	}
	return "."
}

func hasRuntimeConfig(dir string) bool {
	for _, p := range []string{
		filepath.Join(dir, DirName, ObrtFileName),
		filepath.Join(dir, ObrtFileName),
	} {
		if _, err := os.Lstat(p); err == nil {
			return true
		}
	}
	return false
}

func fileExists(path string) (bool, error) {
	if _, err := os.Lstat(path); err == nil {
		return true, nil
	} else if os.IsNotExist(err) {
		return false, nil
	} else {
		return false, err
	}
}

// EnsureDir creates dir with owner-only permissions and rejects symlinks.
func EnsureDir(dir string) error {
	if strings.TrimSpace(dir) == "" {
		return fmt.Errorf("config: empty config directory")
	}
	info, err := os.Lstat(dir)
	if err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("config: directory %s must not be a symlink", dir)
		}
		if !info.IsDir() {
			return fmt.Errorf("config: %s is not a directory", dir)
		}
		if filepath.Base(filepath.Clean(dir)) == DirName {
			_ = os.Chmod(dir, 0o700)
		}
		return nil
	}
	if !os.IsNotExist(err) {
		return fmt.Errorf("config: stat %s: %w", dir, err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("config: create %s: %w", dir, err)
	}
	_ = os.Chmod(dir, 0o700)
	return nil
}

// ReadFileNoSymlink reads a regular config file and rejects symlink targets.
func ReadFileNoSymlink(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("config: %s must not be a symlink", path)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("config: %s is a directory", path)
	}
	return os.ReadFile(path)
}

// WriteFileAtomic replaces path through a same-directory temp file and rename.
func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("config: empty config path")
	}
	dir := filepath.Dir(path)
	if err := EnsureDir(dir); err != nil {
		return err
	}
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("config: %s must not be a symlink", path)
		}
		if info.IsDir() {
			return fmt.Errorf("config: %s is a directory", path)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("config: stat %s: %w", path, err)
	}

	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("config: create temp for %s: %w", path, err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("config: write temp for %s: %w", path, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("config: sync temp for %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("config: close temp for %s: %w", path, err)
	}
	if err := os.Chmod(tmpName, perm); err != nil {
		return fmt.Errorf("config: chmod temp for %s: %w", path, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("config: replace %s: %w", path, err)
	}
	cleanup = false
	return nil
}
