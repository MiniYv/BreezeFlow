package manager

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"obrt/internal/host/qq"
	"obrt/internal/session"
	"obrt/internal/ui"
)

func TestInstanceIntegrationMediaInfoAndCleanCache(t *testing.T) {
	m, ctx := newManager(t)
	dir := testRoot(t)
	dataDir := filepath.Join(dir, "data")

	// Seed a regular file into mediaCache before the instance loads so the
	// instance's sharedCache adopts the persisted media-index.json.
	seedCache := newMediaCache(dataDir)
	src := filepath.Join(dir, "sample.png")
	payload := []byte("\x89PNG\r\n\x1a\nfake-png-body")
	if err := os.WriteFile(src, payload, 0o600); err != nil {
		t.Fatalf("write sample: %v", err)
	}
	const key = "a1b2c3d4e5f60708"
	cachedPath := seedCache.Adopt(key, src, "sample.png")
	if cachedPath == src {
		t.Fatalf("expected file to be copied into cache, got %q", cachedPath)
	}

	cfg := testConfig("media-int", freePort(t), freePort(t), filepath.Join(dir, "media.db"))
	cfg.DataDir = dataDir
	if errs := m.Load(ctx, []Config{cfg}); len(errs) > 0 {
		t.Fatalf("load: %v", errs)
	}

	raw, _ := json.Marshal(map[string]any{
		"action": "get_image",
		"params": map[string]any{"file": key},
	})
	resp, err := m.Action("media-int", raw)
	if err != nil {
		t.Fatalf("get_image action error: %v", err)
	}
	if resp["status"] != "ok" {
		t.Fatalf("get_image failed: %+v", resp)
	}
	data, ok := resp["data"].(map[string]any)
	if !ok {
		t.Fatalf("get_image data not map: %T (%+v)", resp["data"], resp)
	}
	if data["file"] == "" || data["url"] == "" {
		t.Fatalf("get_image missing file/url: %+v", data)
	}

	cleanReq, _ := json.Marshal(map[string]any{
		"action": "clean_cache",
		"params": map[string]any{},
	})
	cleanResp, err := m.Action("media-int", cleanReq)
	if err != nil {
		t.Fatalf("clean_cache action error: %v", err)
	}
	if cleanResp["status"] != "ok" {
		t.Fatalf("clean_cache failed: %+v", cleanResp)
	}
}

func TestInstanceIntegrationWebhookLiveViewAndStop(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	m, ctx := newManager(t)
	dir := testRoot(t)
	cfg := testConfig("wh-int", freePort(t), freePort(t), filepath.Join(dir, "wh.db"))
	cfg.Servers = []ui.ServerSpec{
		{
			ID:      "wh-1",
			Kind:    "http-client",
			Name:    "test-webhook",
			Enabled: true,
			Target:  srv.URL,
		},
	}
	if errs := m.Load(ctx, []Config{cfg}); len(errs) > 0 {
		t.Fatalf("load: %v", errs)
	}

	views := m.Instances()
	if len(views) != 1 {
		t.Fatalf("want 1 instance, got %d", len(views))
	}
	var whView *ui.AdapterView
	for idx := range views[0].Adapters {
		if views[0].Adapters[idx].Name == "test-webhook" {
			whView = &views[0].Adapters[idx]
			break
		}
	}
	if whView == nil {
		t.Fatalf("webhook adapter missing in view: %+v", views[0].Adapters)
	}
	if whView.Status != "ok" {
		t.Fatalf("want live webhook status ok, got %q (%q)", whView.Status, whView.Detail)
	}

	fake := mustFake(t, m, "wh-int")
	host, server := session.NewPipePair("wh-pipe")
	if err := fake.Push(server); err != nil {
		t.Fatalf("push: %v", err)
	}
	writeFrame(t, host, map[string]any{"v": 1, "t": "hello", "body": map[string]any{"uin": 10001, "nickname": "bot"}})
	writeFrame(t, host, map[string]any{
		"v": 1, "t": "event",
		"body": map[string]any{
			"kind":     "friend_message",
			"sender":   map[string]any{"uin": 20002, "nick": "alice"},
			"peer":     map[string]any{"uin": 20002},
			"seq":      1,
			"elements": []any{map[string]any{"type": "text", "text": "ping"}},
		},
	})
	waitFor(t, "webhook delivered", func() bool { return hits.Load() > 0 })

	inst, err := m.lookup("wh-int")
	if err != nil {
		t.Fatalf("lookup: %v", err)
	}
	if err := inst.Stop(context.Background()); err != nil {
		t.Fatalf("stop: %v", err)
	}

	inst.mu.RLock()
	var whEntry *serverEntry
	for _, entry := range inst.servers {
		if entry.spec.ID == "wh-1" {
			whEntry = entry
			break
		}
	}
	stoppedNil := whEntry != nil && whEntry.webhook == nil && whEntry.status == "stopped"
	inst.mu.RUnlock()
	if !stoppedNil {
		t.Fatalf("expected webhook adapter to be stopped and cleared on instance Stop")
	}

	// Ensure no stale goroutine keeps delivering events after Stop.
	before := hits.Load()
	time.Sleep(100 * time.Millisecond)
	if after := hits.Load(); after != before {
		t.Fatalf("unexpected webhook deliveries after Stop: before=%d after=%d", before, after)
	}
}

func TestBridgeVersionBumped(t *testing.T) {
	if qq.BridgeVersion < 81 {
		t.Fatalf("want BridgeVersion >= 81, got %d", qq.BridgeVersion)
	}
}
