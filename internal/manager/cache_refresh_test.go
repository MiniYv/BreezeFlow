package manager

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"obrt/internal/obs"
)

func TestLoadCachePolicyAndCoordinator(t *testing.T) {
	dir := t.TempDir()
	cfgDir := filepath.Join(dir, "config")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	cfgPath := filepath.Join(cfgDir, "obrt.json")
	if err := os.WriteFile(cfgPath, []byte(`{"webui":{"enabled":true},"instances":[]}`), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	log := obs.New(obs.Warn, 50, io.Discard)
	m := New(log, dir, "test")
	t.Cleanup(func() { m.StopAll(context.Background()) })
	m.configPath = cfgPath

	def := m.CachePolicy()
	if def.Version != 1 || def.DebounceMs != 500 || def.Backoff.InitialMs != 5000 || def.Backoff.MaxMs != 60000 {
		t.Fatalf("unexpected defaults: %+v", def)
	}
	if def.Datasets["friends"].MinIntervalSec != 30 || def.Datasets["groups"].MinIntervalSec != 30 ||
		def.Datasets["groupMembers"].MinIntervalSec != 15 || def.Datasets["cookies"].MinIntervalSec != 30 {
		t.Fatalf("default dataset intervals wrong: %+v", def.Datasets)
	}

	cacheJSON := `{"version":1,"debounceMs":20,"backoff":{"initialMs":50,"maxMs":200},"datasets":{"friends":{"minIntervalSec":2},"groupMembers":{"minIntervalSec":1}}}`
	if err := os.WriteFile(filepath.Join(cfgDir, "cache.json"), []byte(cacheJSON), 0o600); err != nil {
		t.Fatalf("write cache policy: %v", err)
	}
	// Out-of-range debounce (20ms) and backoff initial (50ms) fall back to the
	// defaults; the max below the effective initial also falls back.
	pol := loadCachePolicy(cfgPath)
	if pol.DebounceMs != 500 || pol.Backoff.InitialMs != 5000 || pol.Backoff.MaxMs != 60000 {
		t.Fatalf("out-of-range values were not ignored: %+v", pol)
	}
	if pol.Datasets["friends"].MinIntervalSec != 2 || pol.Datasets["groupMembers"].MinIntervalSec != 1 {
		t.Fatalf("dataset overrides wrong: %+v", pol.Datasets)
	}
	if pol.Datasets["cookies"].MinIntervalSec != 30 {
		t.Fatalf("default dataset missing: %+v", pol.Datasets)
	}

	validJSON := `{"version":1,"debounceMs":100,"backoff":{"initialMs":100,"maxMs":300},"datasets":{"friends":{"minIntervalSec":1},"groupMembers":{"minIntervalSec":2}}}`
	if err := os.WriteFile(filepath.Join(cfgDir, "cache.json"), []byte(validJSON), 0o600); err != nil {
		t.Fatalf("write valid cache policy: %v", err)
	}
	valid := m.CachePolicy()
	if valid.DebounceMs != 100 || valid.Backoff.InitialMs != 100 || valid.Backoff.MaxMs != 300 {
		t.Fatalf("valid policy not read: %+v", valid)
	}

	var calls atomic.Int32
	started := make(chan string, 8)
	coord := m.NewCacheRefreshCoordinator(func(ctx context.Context, key string) error {
		calls.Add(1)
		started <- key
		return nil
	})
	coord.Start()
	defer coord.Close()
	coord.Trigger("friends")
	coord.Trigger("friends")
	coord.Trigger("friends")
	select {
	case key := <-started:
		if key != "friends" {
			t.Fatalf("unexpected refresh key %q", key)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("coordinator did not run the debounced refresh")
	}
	time.Sleep(80 * time.Millisecond)
	if calls.Load() != 1 {
		t.Fatalf("burst was not coalesced: calls=%d", calls.Load())
	}
}
