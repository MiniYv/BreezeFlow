package uiapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"obrt/internal/ui"
)

func startPortalServer(t *testing.T, portal PortalConfig) (*Server, string) {
	t.Helper()
	stub := ui.NewStub("test")
	stub.AddInstance("main", 10001, "tester")
	srv := New(Config{Host: "127.0.0.1", Port: freePort(t), Token: "tok", Version: "test", Portal: portal}, stub, nil)
	if err := srv.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { _ = srv.Stop(context.Background()) })
	wait(t, srv.Addr())
	return srv, "http://" + srv.Addr()
}

// rawDo sends an arbitrary request through the panel client and returns the
// raw response so tests can inspect headers, status and streamed bodies.
func rawDo(t *testing.T, c *client, method, path string, body io.Reader, csrf bool, headers map[string]string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, c.base+path, body)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if c.session != "" {
		req.AddCookie(&http.Cookie{Name: "obrt_session", Value: c.session})
	}
	if csrf {
		req.Header.Set("X-OBRT-Token", c.session)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	return resp
}

func decodeBody(t *testing.T, resp *http.Response) map[string]any {
	t.Helper()
	defer resp.Body.Close()
	var out map[string]any
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("body is not json: %q (%v)", string(raw), err)
	}
	return out
}

func TestPortalConfigDisabledNoUpstreamCalls(t *testing.T) {
	var hits atomic.Int32
	portalSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer portalSrv.Close()

	// Endpoint is configured on purpose: disabled alone must stop all traffic.
	_, base := startPortalServer(t, PortalConfig{
		Enabled: false, Endpoint: portalSrv.URL, TicketsEnabled: true, CommunityEnabled: true,
	})
	c := login(t, base, "tok")

	resp := rawDo(t, c, http.MethodGet, "/api/portal/config", nil, false, nil)
	cfg := decodeBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("config status = %d", resp.StatusCode)
	}
	if cfg["enabled"] != false || cfg["ticketsEnabled"] != false ||
		cfg["communityEnabled"] != false || cfg["communityWsUrl"] != "" {
		t.Fatalf("disabled config = %+v", cfg)
	}

	checks := []struct {
		method string
		path   string
		csrf   bool
		body   io.Reader
	}{
		{http.MethodPost, "/api/tickets", true, bytes.NewReader([]byte(`{"id":"x"}`))},
		{http.MethodGet, "/api/tickets/abcdef0123456789abcdef0123456789", false, nil},
		{http.MethodGet, "/api/community/channels", false, nil},
		{http.MethodPost, "/api/community/posts", true, bytes.NewReader([]byte(`{}`))},
	}
	for _, ck := range checks {
		resp := rawDo(t, c, ck.method, ck.path, ck.body, ck.csrf, nil)
		out := decodeBody(t, resp)
		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("%s %s status = %d", ck.method, ck.path, resp.StatusCode)
		}
		if out["error"] != "portal is disabled" || out["detail"] != "" {
			t.Fatalf("%s %s error = %+v", ck.method, ck.path, out)
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("disabled portal received %d upstream calls", hits.Load())
	}
}

func TestPortalConfigWSURLDerivation(t *testing.T) {
	cases := []struct {
		endpoint string
		want     string
	}{
		{"http://portal.example.test", "ws://portal.example.test/api/v1/community/ws"},
		{"https://bf.loyan.me:38443", "wss://bf.loyan.me:38443/api/v1/community/ws"},
		{"https://portal.example.test", "wss://portal.example.test/api/v1/community/ws"},
		{"https://portal.example.test/base/", "wss://portal.example.test/base/api/v1/community/ws"},
		{"ftp://bad.test", ""},
		{"", ""},
	}
	for _, tc := range cases {
		got := (PortalConfig{Endpoint: tc.endpoint}).communityWSURL()
		if got != tc.want {
			t.Fatalf("ws url for %q = %q, want %q", tc.endpoint, got, tc.want)
		}
	}
	// Query string (community token) is preserved on the upstream URL.
	up, ok := (PortalConfig{Endpoint: "https://bf.loyan.me:38443"}).communityWSUpstream("token=abc&x=1")
	if !ok || up != "wss://bf.loyan.me:38443/api/v1/community/ws?token=abc&x=1" {
		t.Fatalf("upstream ws url = %q ok=%v", up, ok)
	}
	// Upstream Origin uses the endpoint scheme+host so the portal accepts it.
	if got := (PortalConfig{Endpoint: "https://bf.loyan.me:38443/base/"}).origin(); got != "https://bf.loyan.me:38443" {
		t.Fatalf("origin = %q", got)
	}
}

func TestPortalConfigEnabledResponse(t *testing.T) {
	portalSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer portalSrv.Close()

	_, base := startPortalServer(t, PortalConfig{
		Enabled: true, Endpoint: portalSrv.URL, TimeoutSec: 3,
		TicketsEnabled: true, CommunityEnabled: true,
	})
	c := login(t, base, "tok")
	resp := rawDo(t, c, http.MethodGet, "/api/portal/config", nil, false, nil)
	out := decodeBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("config status = %d", resp.StatusCode)
	}
	if out["enabled"] != true || out["ticketsEnabled"] != true || out["communityEnabled"] != true {
		t.Fatalf("enabled config = %+v", out)
	}
	if out["communityWsUrl"] != "/api/community/ws" {
		t.Fatalf("communityWsUrl = %v, want same-origin /api/community/ws", out["communityWsUrl"])
	}

	// Feature switches are reported independently.
	_, base2 := startPortalServer(t, PortalConfig{
		Enabled: true, Endpoint: portalSrv.URL, TimeoutSec: 3,
		TicketsEnabled: false, CommunityEnabled: true,
	})
	c2 := login(t, base2, "tok")
	resp2 := rawDo(t, c2, http.MethodGet, "/api/portal/config", nil, false, nil)
	out2 := decodeBody(t, resp2)
	if out2["enabled"] != true || out2["ticketsEnabled"] != false || out2["communityEnabled"] != true {
		t.Fatalf("feature switches = %+v", out2)
	}
}

func TestPortalConfigRequiresSession(t *testing.T) {
	_, base := startPortalServer(t, PortalConfig{Enabled: false})
	anon := &client{base: base}
	code, out := anon.do(http.MethodGet, "/api/portal/config", nil, false)
	if code != http.StatusUnauthorized || out["error"] != "unauthorized" {
		t.Fatalf("anon config = %d %+v", code, out)
	}
}
