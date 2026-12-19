package manager

import (
	"crypto/hmac"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"obrt/internal/session"
	"obrt/internal/ui"
)

func setupManagerWithConfig(t *testing.T) (*Manager, string) {
	t.Helper()
	m, ctx := newManager(t)
	dir := testRoot(t)
	cfgPath := filepath.Join(dir, "obrt.json")
	rawCfg := `{"instances":[{"id":"a","onebot":{"servers":[]}}]}`
	if err := os.WriteFile(cfgPath, []byte(rawCfg), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	m.SetConfigPath(cfgPath)

	httpPort, wsPort := freePort(t), freePort(t)
	cfg := testConfig("a", httpPort, wsPort, filepath.Join(dir, "a.db"))
	cfg.ConfigPath = cfgPath
	if errs := m.Load(ctx, []Config{cfg}); len(errs) > 0 {
		t.Fatalf("load: %v", errs)
	}
	return m, "a"
}

func TestServersHTTPClientWebhookLifecycleAndLiveStatus(t *testing.T) {
	type delivery struct {
		sig    string
		selfID string
		body   []byte
	}
	gotCh := make(chan delivery, 8)
	var failMode atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if failMode.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		gotCh <- delivery{
			sig:    r.Header.Get("X-Signature"),
			selfID: r.Header.Get("X-Self-ID"),
			body:   body,
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	m, instID := setupManagerWithConfig(t)

	fake := mustFake(t, m, instID)
	host, server := session.NewPipePair("wh")
	if err := fake.Push(server); err != nil {
		t.Fatalf("push: %v", err)
	}
	writeFrame(t, host, map[string]any{
		"v": 1, "t": "hello",
		"body": map[string]any{"uin": 54321, "nickname": "wh-bot"},
	})
	waitFor(t, "online", func() bool { return m.Instances()[0].Online })

	secret := "mgr-webhook-token"
	err := m.CreateServer(instID, ui.ServerSpec{
		ID:      "wh-1",
		Kind:    "http-client",
		Name:    "test-webhook",
		Target:  srv.URL + "/events",
		Token:   secret,
		Enabled: true,
	})
	if err != nil {
		t.Fatalf("CreateServer http-client: %v", err)
	}

	findServer := func(id string) ui.ServerView {
		t.Helper()
		list, err := m.Servers(instID)
		if err != nil {
			t.Fatalf("Servers: %v", err)
		}
		for _, s := range list {
			if s.ID == id {
				return s
			}
		}
		t.Fatalf("server %q not found", id)
		return ui.ServerView{}
	}

	// Must be live "ok", never stuck at "pending".
	sv := findServer("wh-1")
	if sv.Status != "ok" {
		t.Fatalf("expected http-client status=ok, got %+v", sv)
	}

	// Emit a message event and verify delivery + HMAC-SHA1 signature + X-Self-ID.
	writeFrame(t, host, map[string]any{
		"v": 1, "t": "event",
		"body": map[string]any{
			"kind":   "friend_message",
			"sender": map[string]any{"uin": 77777, "nick": "bob"},
			"peer":   map[string]any{"uin": 77777},
			"seq":    1,
			"elements": []any{
				map[string]any{"type": "text", "text": "hello webhook"},
			},
		},
	})

	select {
	case d := <-gotCh:
		if d.selfID != "54321" {
			t.Fatalf("X-Self-ID=%q want 54321", d.selfID)
		}
		mac := hmac.New(sha1.New, []byte(secret))
		mac.Write(d.body)
		wantSig := "sha1=" + hex.EncodeToString(mac.Sum(nil))
		if d.sig != wantSig {
			t.Fatalf("X-Signature=%q want %q", d.sig, wantSig)
		}
		var ev map[string]any
		if err := json.Unmarshal(d.body, &ev); err != nil {
			t.Fatalf("unmarshal event: %v", err)
		}
		if ev["post_type"] != "message" {
			t.Fatalf("unexpected event: %+v", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("webhook never received message event")
	}

	// Verify live status transition to "down" on HTTP 500 and recovery to "ok".
	failMode.Store(true)
	writeFrame(t, host, map[string]any{
		"v": 1, "t": "event",
		"body": map[string]any{
			"kind":   "friend_message",
			"sender": map[string]any{"uin": 77777, "nick": "bob"},
			"peer":   map[string]any{"uin": 77777},
			"seq":    2,
			"elements": []any{
				map[string]any{"type": "text", "text": "trigger failure"},
			},
		},
	})
	waitFor(t, "webhook live status down", func() bool {
		return findServer("wh-1").Status == "down"
	})

	failMode.Store(false)
	writeFrame(t, host, map[string]any{
		"v": 1, "t": "event",
		"body": map[string]any{
			"kind":   "friend_message",
			"sender": map[string]any{"uin": 77777, "nick": "bob"},
			"peer":   map[string]any{"uin": 77777},
			"seq":    3,
			"elements": []any{
				map[string]any{"type": "text", "text": "recover"},
			},
		},
	})
	select {
	case <-gotCh:
	case <-time.After(5 * time.Second):
		t.Fatal("recovery delivery timed out")
	}
	waitFor(t, "webhook live status ok", func() bool {
		return findServer("wh-1").Status == "ok"
	})

	// DeleteServer stops the webhook cleanly.
	if err := m.DeleteServer(instID, "wh-1"); err != nil {
		t.Fatalf("DeleteServer: %v", err)
	}
}

func TestServersWSClientReportsLiveStatusInsteadOfStaticPending(t *testing.T) {
	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	connCh := make(chan *websocket.Conn, 4)
	wsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		connCh <- c
		for {
			if _, _, err := c.ReadMessage(); err != nil {
				return
			}
		}
	}))
	defer wsSrv.Close()

	m, instID := setupManagerWithConfig(t)

	wsURL := "ws" + strings.TrimPrefix(wsSrv.URL, "http")
	err := m.CreateServer(instID, ui.ServerSpec{
		ID:          "rws-1",
		Kind:        "ws-client",
		Name:        "reverse-ws",
		Target:      wsURL,
		RetrySecond: 1,
		Enabled:     true,
	})
	if err != nil {
		t.Fatalf("CreateServer ws-client: %v", err)
	}
	defer func() { _ = m.DeleteServer(instID, "rws-1") }()

	// Wait until remote WS server accepts the connection.
	var peer *websocket.Conn
	select {
	case peer = <-connCh:
	case <-time.After(5 * time.Second):
		t.Fatal("ws-client did not dial")
	}

	// Servers() must reflect live "ok" status rather than stale startup "pending".
	waitFor(t, "ws-client live status ok", func() bool {
		list, err := m.Servers(instID)
		if err != nil {
			return false
		}
		for _, sv := range list {
			if sv.ID == "rws-1" && sv.Status == "ok" && strings.Contains(sv.Detail, "connected") {
				return true
			}
		}
		return false
	})

	// Close the remote server and verify Servers() reflects "down".
	_ = peer.Close()
	wsSrv.Close()
	waitFor(t, "ws-client live status down", func() bool {
		list, err := m.Servers(instID)
		if err != nil {
			return false
		}
		for _, sv := range list {
			if sv.ID == "rws-1" && sv.Status == "down" {
				return true
			}
		}
		return false
	})
}
