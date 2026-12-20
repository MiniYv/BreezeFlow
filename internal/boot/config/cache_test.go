package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultCache(t *testing.T) {
	c := DefaultCache()
	if c.Version != CacheVersion {
		t.Fatalf("version = %d", c.Version)
	}
	if c.DebounceMs != DefaultCacheDebounceMs {
		t.Fatalf("debounce = %d", c.DebounceMs)
	}
	if c.Backoff.InitialMs != DefaultCacheBackoffInitialMs || c.Backoff.MaxMs != DefaultCacheBackoffMaxMs {
		t.Fatalf("backoff = %+v", c.Backoff)
	}
	want := map[string]int{
		CacheDatasetFriends:      DefaultCacheListMinIntervalSec,
		CacheDatasetGroups:       DefaultCacheListMinIntervalSec,
		CacheDatasetGroupMembers: DefaultCacheGroupMembersMinIntervalSec,
		CacheDatasetCookies:      DefaultCacheCookiesMinIntervalSec,
	}
	for name, interval := range want {
		ds, ok := c.Datasets[name]
		if !ok || ds.MinIntervalSec != interval {
			t.Fatalf("dataset %s = %+v, want %d", name, ds, interval)
		}
	}
	if err := c.Validate(); err != nil {
		t.Fatalf("default cache invalid: %v", err)
	}
}

func TestCacheNormalizeAndValidate(t *testing.T) {
	empty := &CacheConfig{}
	empty.Normalize()
	if err := empty.Validate(); err != nil {
		t.Fatalf("empty cache not defaulted: %v", err)
	}
	if empty.DebounceMs != DefaultCacheDebounceMs || len(empty.Datasets) != 4 {
		t.Fatalf("normalized cache = %+v", empty)
	}

	partial := &CacheConfig{Datasets: map[string]CacheDatasetConfig{
		"custom": {MinIntervalSec: 5},
	}}
	partial.Normalize()
	if partial.Datasets["custom"].MinIntervalSec != 5 {
		t.Fatalf("custom dataset lost: %+v", partial.Datasets)
	}
	if partial.Datasets[CacheDatasetFriends].MinIntervalSec != DefaultCacheListMinIntervalSec {
		t.Fatalf("friends default not filled: %+v", partial.Datasets)
	}
	if err := partial.Validate(); err != nil {
		t.Fatalf("partial cache invalid: %v", err)
	}

	invalid := []struct {
		name   string
		mutate func(*CacheConfig)
	}{
		{"debounce too small", func(c *CacheConfig) { c.DebounceMs = MinCacheDebounceMs - 1 }},
		{"debounce too large", func(c *CacheConfig) { c.DebounceMs = MaxCacheDebounceMs + 1 }},
		{"backoff initial too small", func(c *CacheConfig) { c.Backoff.InitialMs = MinCacheBackoffMs - 1 }},
		{"backoff max below initial", func(c *CacheConfig) { c.Backoff = CacheBackoffConfig{InitialMs: 5000, MaxMs: 1000} }},
		{"backoff max too large", func(c *CacheConfig) { c.Backoff = CacheBackoffConfig{InitialMs: 5000, MaxMs: MaxCacheBackoffMs + 1} }},
		{"dataset interval zero", func(c *CacheConfig) { c.Datasets["custom"] = CacheDatasetConfig{MinIntervalSec: 0} }},
		{"dataset interval negative", func(c *CacheConfig) { c.Datasets["custom"] = CacheDatasetConfig{MinIntervalSec: -1} }},
		{"dataset interval too large", func(c *CacheConfig) { c.Datasets["custom"] = CacheDatasetConfig{MinIntervalSec: MaxCacheIntervalSec + 1} }},
		{"unsupported version", func(c *CacheConfig) { c.Version = 2 }},
	}
	for _, tc := range invalid {
		c := DefaultCache()
		tc.mutate(c)
		if err := c.Validate(); err == nil {
			t.Fatalf("%s: invalid cache accepted", tc.name)
		}
	}

	var nilCache *CacheConfig
	if err := nilCache.Validate(); err == nil {
		t.Fatal("nil cache accepted")
	}
}

func TestCacheRoundTrip(t *testing.T) {
	c := DefaultCache()
	c.DebounceMs = 1000
	c.Backoff = CacheBackoffConfig{InitialMs: 10000, MaxMs: 120000}
	c.Datasets[CacheDatasetFriends] = CacheDatasetConfig{MinIntervalSec: 60}
	c.Datasets["custom"] = CacheDatasetConfig{MinIntervalSec: 5}

	path := filepath.Join(t.TempDir(), CacheFileName)
	if err := SaveCache(path, c); err != nil {
		t.Fatalf("save: %v", err)
	}
	loaded, err := LoadCache(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if loaded.DebounceMs != 1000 || loaded.Backoff.InitialMs != 10000 || loaded.Backoff.MaxMs != 120000 {
		t.Fatalf("loaded cache = %+v", loaded)
	}
	if loaded.Datasets[CacheDatasetFriends].MinIntervalSec != 60 {
		t.Fatalf("friends interval = %+v", loaded.Datasets[CacheDatasetFriends])
	}
	if loaded.Datasets["custom"].MinIntervalSec != 5 {
		t.Fatalf("custom interval = %+v", loaded.Datasets["custom"])
	}
	if loaded.Datasets[CacheDatasetGroups].MinIntervalSec != DefaultCacheListMinIntervalSec {
		t.Fatalf("groups default missing: %+v", loaded.Datasets)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) == 0 || raw[len(raw)-1] != '\n' {
		t.Fatal("saved cache must end with newline")
	}
}

func TestLoadCacheMissingAndMalformed(t *testing.T) {
	missing := filepath.Join(t.TempDir(), CacheFileName)
	c, err := LoadCache(missing)
	if err != nil {
		t.Fatalf("missing cache: %v", err)
	}
	if c.DebounceMs != DefaultCacheDebounceMs {
		t.Fatalf("missing cache defaults = %+v", c)
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatal("LoadCache must not create the file")
	}
	bad := filepath.Join(t.TempDir(), CacheFileName)
	if err := os.WriteFile(bad, []byte("[]"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadCache(bad); err == nil {
		t.Fatal("malformed cache accepted")
	}
}
