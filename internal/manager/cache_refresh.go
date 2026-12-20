package manager

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"obrt/internal/manager/permission"
	"obrt/internal/obs"
)

// CachePolicy mirrors config/cache.json, the system cache refresh policy.
type CachePolicy struct {
	Version    int                           `json:"version"`
	DebounceMs int                           `json:"debounceMs"`
	Backoff    CacheBackoffPolicy            `json:"backoff"`
	Datasets   map[string]CacheDatasetPolicy `json:"datasets"`
}

// CacheBackoffPolicy is the exponential failure backoff configuration.
type CacheBackoffPolicy struct {
	InitialMs int `json:"initialMs"`
	MaxMs     int `json:"maxMs"`
}

// CacheDatasetPolicy overrides the minimum refresh interval of one dataset.
type CacheDatasetPolicy struct {
	MinIntervalSec int `json:"minIntervalSec"`
}

const (
	cacheDebounceMinMs      = 100
	cacheDebounceMaxMs      = 5000
	cacheBackoffInitialMin  = 100
	cacheBackoffInitialMax  = 600000
	cacheMinIntervalMinSec  = 1
	cacheMinIntervalMaxSec  = 86400
	cacheDefaultMinInterval = 30 * time.Second
)

func defaultCachePolicy() CachePolicy {
	return CachePolicy{
		Version: 1, DebounceMs: 500,
		Backoff: CacheBackoffPolicy{InitialMs: 5000, MaxMs: 60000},
		Datasets: map[string]CacheDatasetPolicy{
			"friends":      {MinIntervalSec: 30},
			"groups":       {MinIntervalSec: 30},
			"groupMembers": {MinIntervalSec: 15},
			"cookies":      {MinIntervalSec: 30},
		},
	}
}

func cacheMs(v int) time.Duration { return time.Duration(v) * time.Millisecond }

// loadCachePolicy reads cache.json beside the main config. Missing files use
// defaults; out-of-range values are ignored so a bad file cannot disable limits.
func loadCachePolicy(configPath string) CachePolicy {
	pol := defaultCachePolicy()
	if configPath == "" {
		return pol
	}
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(configPath), "cache.json"))
	if err != nil {
		return pol
	}
	var file CachePolicy
	if json.Unmarshal(raw, &file) != nil {
		return pol
	}
	if file.DebounceMs >= cacheDebounceMinMs && file.DebounceMs <= cacheDebounceMaxMs {
		pol.DebounceMs = file.DebounceMs
	}
	if file.Backoff.InitialMs >= cacheBackoffInitialMin && file.Backoff.InitialMs <= cacheBackoffInitialMax {
		pol.Backoff.InitialMs = file.Backoff.InitialMs
	}
	if file.Backoff.MaxMs >= pol.Backoff.InitialMs && file.Backoff.MaxMs <= cacheBackoffInitialMax {
		pol.Backoff.MaxMs = file.Backoff.MaxMs
	}
	for key, ds := range file.Datasets {
		if ds.MinIntervalSec < cacheMinIntervalMinSec || ds.MinIntervalSec > cacheMinIntervalMaxSec {
			continue
		}
		pol.Datasets[key] = ds
	}
	return pol
}

// CachePolicy returns the effective cache refresh policy of this manager.
func (m *Manager) CachePolicy() CachePolicy { return loadCachePolicy(m.configPath) }

// NewCacheRefreshCoordinator builds a coordinator using cache.json settings.
// Call Start on the returned coordinator to run its async loop.
func (m *Manager) NewCacheRefreshCoordinator(fetch func(context.Context, string) error) *permission.RefreshCoordinator {
	pol := loadCachePolicy(m.configPath)
	cfg := permission.RefreshConfig{
		Debounce: cacheMs(pol.DebounceMs), MinInterval: cacheDefaultMinInterval,
		BackoffBase: cacheMs(pol.Backoff.InitialMs), BackoffMax: cacheMs(pol.Backoff.MaxMs),
	}
	policies := map[string]permission.RefreshConfig{}
	for key, ds := range pol.Datasets {
		p := cfg
		if ds.MinIntervalSec >= cacheMinIntervalMinSec && ds.MinIntervalSec <= cacheMinIntervalMaxSec {
			p.MinInterval = time.Duration(ds.MinIntervalSec) * time.Second
		}
		policies[key] = p
	}
	var log *obs.Logger
	if m.log != nil {
		log = m.log.Scope("cache")
	}
	return permission.NewRefreshCoordinator(permission.RefreshOptions{
		Config: cfg, Policies: policies, Fetch: fetch, Log: log,
	})
}
