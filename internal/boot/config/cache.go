package config

import (
	"encoding/json"
	"fmt"
	"os"
)

// Cache refresh coalescing defaults and bounds.
const (
	CacheVersion = 1

	DefaultCacheDebounceMs = 500
	MinCacheDebounceMs     = 100
	MaxCacheDebounceMs     = 5000

	DefaultCacheBackoffInitialMs = 5000
	DefaultCacheBackoffMaxMs     = 60000
	MinCacheBackoffMs            = 100
	MaxCacheBackoffMs            = 600000

	DefaultCacheListMinIntervalSec         = 30
	DefaultCacheGroupMembersMinIntervalSec = 15
	DefaultCacheCookiesMinIntervalSec      = 30
	MinCacheIntervalSec                    = 1
	MaxCacheIntervalSec                    = 86400

	CacheDatasetFriends      = "friends"
	CacheDatasetGroups       = "groups"
	CacheDatasetGroupMembers = "groupMembers"
	CacheDatasetCookies      = "cookies"
)

// CacheDatasetConfig is the per-dataset refresh policy.
type CacheDatasetConfig struct {
	MinIntervalSec int `json:"minIntervalSec"`
}

// CacheBackoffConfig is the refresh failure backoff policy.
type CacheBackoffConfig struct {
	InitialMs int `json:"initialMs"`
	MaxMs     int `json:"maxMs"`
}

// CacheConfig is the schema of config/cache.json.
type CacheConfig struct {
	Version    int                           `json:"version"`
	DebounceMs int                           `json:"debounceMs"`
	Backoff    CacheBackoffConfig            `json:"backoff"`
	Datasets   map[string]CacheDatasetConfig `json:"datasets"`
}

// DefaultCache returns the built-in refresh coalescing policy.
func DefaultCache() *CacheConfig {
	return &CacheConfig{
		Version:    CacheVersion,
		DebounceMs: DefaultCacheDebounceMs,
		Backoff: CacheBackoffConfig{
			InitialMs: DefaultCacheBackoffInitialMs,
			MaxMs:     DefaultCacheBackoffMaxMs,
		},
		Datasets: map[string]CacheDatasetConfig{
			CacheDatasetFriends:      {MinIntervalSec: DefaultCacheListMinIntervalSec},
			CacheDatasetGroups:       {MinIntervalSec: DefaultCacheListMinIntervalSec},
			CacheDatasetGroupMembers: {MinIntervalSec: DefaultCacheGroupMembersMinIntervalSec},
			CacheDatasetCookies:      {MinIntervalSec: DefaultCacheCookiesMinIntervalSec},
		},
	}
}

// Normalize fills missing default fields without overriding explicit values.
func (c *CacheConfig) Normalize() {
	if c == nil {
		return
	}
	if c.Version == 0 {
		c.Version = CacheVersion
	}
	if c.DebounceMs == 0 {
		c.DebounceMs = DefaultCacheDebounceMs
	}
	if c.Backoff.InitialMs == 0 {
		c.Backoff.InitialMs = DefaultCacheBackoffInitialMs
	}
	if c.Backoff.MaxMs == 0 {
		c.Backoff.MaxMs = DefaultCacheBackoffMaxMs
	}
	if c.Datasets == nil {
		c.Datasets = map[string]CacheDatasetConfig{}
	}
	defaults := DefaultCache().Datasets
	for name, def := range defaults {
		if cur, ok := c.Datasets[name]; !ok {
			c.Datasets[name] = def
		} else if cur.MinIntervalSec == 0 {
			c.Datasets[name] = def
		}
	}
}

// Validate checks refresh policy bounds.
func (c *CacheConfig) Validate() error {
	if c == nil {
		return fmt.Errorf("config: cache config is nil")
	}
	if c.Version != CacheVersion {
		return fmt.Errorf("config: unsupported cache version %d", c.Version)
	}
	if c.DebounceMs < MinCacheDebounceMs || c.DebounceMs > MaxCacheDebounceMs {
		return fmt.Errorf("config: cache.debounceMs %d out of range [%d,%d]", c.DebounceMs, MinCacheDebounceMs, MaxCacheDebounceMs)
	}
	if c.Backoff.InitialMs < MinCacheBackoffMs || c.Backoff.InitialMs > MaxCacheBackoffMs {
		return fmt.Errorf("config: cache.backoff.initialMs %d out of range [%d,%d]", c.Backoff.InitialMs, MinCacheBackoffMs, MaxCacheBackoffMs)
	}
	if c.Backoff.MaxMs < c.Backoff.InitialMs || c.Backoff.MaxMs > MaxCacheBackoffMs {
		return fmt.Errorf("config: cache.backoff.maxMs %d out of range [%d,%d]", c.Backoff.MaxMs, c.Backoff.InitialMs, MaxCacheBackoffMs)
	}
	for name, ds := range c.Datasets {
		if name == "" {
			return fmt.Errorf("config: cache dataset name is required")
		}
		if ds.MinIntervalSec < MinCacheIntervalSec || ds.MinIntervalSec > MaxCacheIntervalSec {
			return fmt.Errorf("config: cache.datasets.%s.minIntervalSec %d out of range [%d,%d]", name, ds.MinIntervalSec, MinCacheIntervalSec, MaxCacheIntervalSec)
		}
	}
	return nil
}

// LoadCache reads and validates cache.json; a missing file yields defaults.
func LoadCache(path string) (*CacheConfig, error) {
	raw, err := ReadFileNoSymlink(path)
	if err != nil {
		if os.IsNotExist(err) {
			return DefaultCache(), nil
		}
		return nil, fmt.Errorf("config: read %s: %w", path, err)
	}
	c := &CacheConfig{}
	if err := json.Unmarshal(raw, c); err != nil {
		return nil, fmt.Errorf("config: parse %s: %w", path, err)
	}
	c.Normalize()
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return c, nil
}

// SaveCache normalizes, validates and atomically writes cache.json.
func SaveCache(path string, c *CacheConfig) error {
	if c == nil {
		return fmt.Errorf("config: cache config is nil")
	}
	c.Normalize()
	if err := c.Validate(); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return fmt.Errorf("config: marshal cache: %w", err)
	}
	raw = append(raw, '\n')
	return WriteFileAtomic(path, raw, 0o600)
}
