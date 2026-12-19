package uiapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"obrt/internal/ratelimit"
	"obrt/internal/ui"
)

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func startServer(t *testing.T) (*Server, *ui.Stub, string) {
	t.Helper()
	stub := ui.NewStub("test")
	stub.AddInstance("main", 10001, "tester")
	stub.AppendLog("main", "info", "hello log")
	srv := New(Config{Host: "127.0.0.1", Port: freePort(t), Token: "tok", Version: "test"}, stub, nil)
	if err := srv.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { _ = srv.Stop(context.Background()) })
	wait(t, srv.Addr())
	return srv, stub, "http://" + srv.Addr()
}

func wait(t *testing.T, addr string) {
	t.Helper()
	for i := 0; i < 100; i++ {
		c, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if err == nil {
			c.Close()
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("server %s not listening", addr)
}

type client struct {
	base    string
	session string
}

func (c *client) do(method, path string, body any, withCSRF bool) (int, map[string]any) {
	var reader io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, c.base+path, reader)
	if err != nil {
		panic(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if c.session != "" {
		req.AddCookie(&http.Cookie{Name: "obrt_session", Value: c.session})
	}
	if withCSRF {
		req.Header.Set("X-OBRT-Token", c.session)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		panic(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func login(t *testing.T, base, token string) *client {
	t.Helper()
	c := &client{base: base}
	code, out := c.do(http.MethodPost, "/api/login", map[string]any{"token": token}, false)
	if code != http.StatusOK {
		t.Fatalf("login: %d %+v", code, out)
	}
	c.session = out["token"].(string)
	return c
}

func TestHealthNeedsNoAuth(t *testing.T) {
	_, _, base := startServer(t)
	c := &client{base: base}
	code, out := c.do(http.MethodGet, "/api/health", nil, false)
	if code != http.StatusOK || out["ok"] != true {
		t.Fatalf("health: %d %+v", code, out)
	}
}

func TestLoginAndGuards(t *testing.T) {
	_, _, base := startServer(t)
	anon := &client{base: base}
	if code, _ := anon.do(http.MethodGet, "/api/state", nil, false); code != http.StatusUnauthorized {
		t.Fatalf("state without session must be 401, got %d", code)
	}
	if code, _ := anon.do(http.MethodPost, "/api/login", map[string]any{"token": "bad"}, false); code != http.StatusUnauthorized {
		t.Fatalf("bad token must be 401, got %d", code)
	}

	c := login(t, base, "tok")
	if code, out := c.do(http.MethodGet, "/api/state", nil, false); code != http.StatusOK || out["version"] != "test" {
		t.Fatalf("state: %d %+v", code, out)
	}
	if code, _ := c.do(http.MethodPost, "/api/instances", map[string]any{"id": "x"}, false); code != http.StatusForbidden {
		t.Fatalf("missing X-OBRT-Token must be 403, got %d", code)
	}
}

func TestInstanceCRUD(t *testing.T) {
	_, _, base := startServer(t)
	c := login(t, base, "tok")

	code, out := c.do(http.MethodGet, "/api/instances", nil, false)
	if code != http.StatusOK {
		t.Fatalf("list: %d %+v", code, out)
	}
	list := out["instances"].([]any)
	if len(list) != 1 {
		t.Fatalf("want 1 instance, got %d", len(list))
	}

	code, _ = c.do(http.MethodPost, "/api/instances", map[string]any{"id": "second", "enabled": true}, true)
	if code != http.StatusCreated {
		t.Fatalf("create: %d", code)
	}
	code, _ = c.do(http.MethodPost, "/api/instances", map[string]any{"id": "second"}, true)
	if code != http.StatusConflict {
		t.Fatalf("duplicate must be 409, got %d", code)
	}

	code, _ = c.do(http.MethodPatch, "/api/instances/second", map[string]any{"enabled": false}, true)
	if code != http.StatusOK {
		t.Fatalf("patch: %d", code)
	}
	code, _ = c.do(http.MethodPatch, "/api/instances/missing", map[string]any{"enabled": false}, true)
	if code != http.StatusNotFound {
		t.Fatalf("patch missing must be 404, got %d", code)
	}
	code, _ = c.do(http.MethodDelete, "/api/instances/second", nil, true)
	if code != http.StatusOK {
		t.Fatalf("delete: %d", code)
	}
	code, _ = c.do(http.MethodDelete, "/api/instances/second", nil, true)
	if code != http.StatusNotFound {
		t.Fatalf("delete missing must be 404, got %d", code)
	}
}

func TestActionDebugger(t *testing.T) {
	_, _, base := startServer(t)
	c := login(t, base, "tok")

	code, out := c.do(http.MethodGet, "/api/instances/main/actions", nil, false)
	if code != http.StatusOK {
		t.Fatalf("actions: %d %+v", code, out)
	}
	names := out["actions"].([]any)
	if len(names) == 0 {
		t.Fatal("no actions listed")
	}

	code, out = c.do(http.MethodPost, "/api/instances/main/action",
		map[string]any{"action": "get_status", "params": map[string]any{}}, true)
	if code != http.StatusOK || out["retcode"].(float64) != 0 {
		t.Fatalf("action debug: %d %+v", code, out)
	}
	data := out["data"].(map[string]any)
	if data["action"] != "get_status" {
		t.Fatalf("stub must echo the action: %+v", data)
	}

	code, _ = c.do(http.MethodPost, "/api/instances/missing/action", map[string]any{"action": "get_status"}, true)
	if code != http.StatusBadRequest {
		t.Fatalf("missing instance must be 400, got %d", code)
	}
}

func TestLogsAndStream(t *testing.T) {
	_, stub, base := startServer(t)
	c := login(t, base, "tok")

	code, out := c.do(http.MethodGet, "/api/instances/main/logs", nil, false)
	if code != http.StatusOK || len(out["logs"].([]any)) == 0 {
		t.Fatalf("logs: %d %+v", code, out)
	}

	req, _ := http.NewRequest(http.MethodGet, base+"/api/instances/main/logs/stream", nil)
	req.AddCookie(&http.Cookie{Name: "obrt_session", Value: c.session})
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("stream: %v", err)
	}
	defer resp.Body.Close()
	stub.AppendLog("main", "warn", "streamed line")

	buf := make([]byte, 4096)
	deadline := time.Now().Add(3 * time.Second)
	var got string
	for time.Now().Before(deadline) && !strings.Contains(got, "streamed line") {
		n, err := resp.Body.Read(buf)
		if err != nil && n == 0 {
			break
		}
		got += string(buf[:n])
	}
	if !strings.Contains(got, "streamed line") {
		t.Fatalf("SSE did not deliver log: %q", got)
	}
}

func TestStaticAssets(t *testing.T) {
	_, _, base := startServer(t)
	resp, err := http.Get(base + "/")
	if err != nil {
		t.Fatalf("get index: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || !bytes.Contains(body, []byte("BreezeFlow")) {
		t.Fatalf("index page: %d %q", resp.StatusCode, string(body[:min(80, len(body))]))
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Fatalf("content type: %q", ct)
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func TestActionNamesCarryTypesAndParams(t *testing.T) {
	_, _, base := startServer(t)
	c := login(t, base, "tok")
	code, out := c.do(http.MethodGet, "/api/instances/main/actions", nil, false)
	if code != http.StatusOK {
		t.Fatalf("actions: %d %v", code, out)
	}
	docs, _ := out["docs"].([]any)
	if len(docs) == 0 {
		t.Fatalf("docs missing: %v", out)
	}
	seen := map[string]string{}
	for _, d := range docs {
		m, _ := d.(map[string]any)
		seen[m["name"].(string)] = m["type"].(string)
	}
	if seen["send_group_msg"] != "onebot" || seen["inject_message"] != "bf" {
		t.Fatalf("types wrong: %v", seen)
	}
	for _, d := range docs {
		m := d.(map[string]any)
		if m["name"] == "send_group_msg" {
			ps, _ := m["params"].([]any)
			if len(ps) == 0 {
				t.Fatal("params missing for send_group_msg")
			}
		}
	}
}

func TestAuthorizationHeaderRequiresBearerPrefix(t *testing.T) {
	store := newSessionStore("secret")
	sess, ok := store.login("secret")
	if !ok {
		t.Fatal("login failed")
	}

	cases := []struct {
		header string
		want   bool
	}{
		{"Bearer " + sess, true},
		{"bearer " + sess, true},
		{"Bearer\t" + sess, true},
		{"Basic " + sess, false},
		{"XXXXXXX" + sess, false},
		{"Bearer" + sess, false},
		{"Bearer ", false},
		{"", false},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, "/api/state", nil)
		if tc.header != "" {
			req.Header.Set("Authorization", tc.header)
		}
		_, got := store.validate(req)
		if got != tc.want {
			t.Fatalf("Authorization=%q: validate=%v, want %v", tc.header, got, tc.want)
		}
	}

	// Non-Bearer Authorization must NOT log out the session.
	badLogout := httptest.NewRequest(http.MethodPost, "/api/logout", nil)
	badLogout.Header.Set("Authorization", "Basic  "+sess)
	store.logout(badLogout)
	check := httptest.NewRequest(http.MethodGet, "/api/state", nil)
	check.Header.Set("Authorization", "Bearer "+sess)
	if _, ok := store.validate(check); !ok {
		t.Fatal("non-Bearer logout unexpectedly revoked session")
	}

	// Proper Bearer logout must revoke the session.
	goodLogout := httptest.NewRequest(http.MethodPost, "/api/logout", nil)
	goodLogout.Header.Set("Authorization", "Bearer "+sess)
	store.logout(goodLogout)
	if _, ok := store.validate(check); ok {
		t.Fatal("Bearer logout did not revoke session")
	}
}

func TestSessionStoreExpiryAndBoundedCapacity(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}

	const maxCap = 4
	store := newSessionStoreWithOptions("tok", time.Minute, maxCap, clock)

	var issued []string
	for i := 0; i < 6; i++ {
		advance(time.Second)
		s, ok := store.login("tok")
		if !ok {
			t.Fatalf("login %d failed", i)
		}
		issued = append(issued, s)
		if store.len() > maxCap {
			t.Fatalf("session count %d exceeded cap %d", store.len(), maxCap)
		}
	}

	// Oldest two sessions must have been evicted; newest four remain valid.
	for i, s := range issued {
		req := httptest.NewRequest(http.MethodGet, "/api/state", nil)
		req.Header.Set("Authorization", "Bearer "+s)
		_, ok := store.validate(req)
		if i < 2 && ok {
			t.Fatalf("oldest session %d should have been evicted", i)
		}
		if i >= 2 && !ok {
			t.Fatalf("recent session %d should still be valid", i)
		}
	}

	// Advance past TTL: all sessions expire and are pruned.
	advance(2 * time.Minute)
	req := httptest.NewRequest(http.MethodGet, "/api/state", nil)
	req.Header.Set("Authorization", "Bearer "+issued[len(issued)-1])
	if _, ok := store.validate(req); ok {
		t.Fatal("expired session should not validate")
	}
	if store.len() != 0 {
		t.Fatalf("expired sessions not cleaned up: len=%d", store.len())
	}
}

func TestTokenModeExplicitFlagNotLengthHeuristic(t *testing.T) {
	stub := ui.NewStub("test")
	longPermanent := "Permanent-Secret-Exceeding-48-Chars-ABCDEFGHIJKLMNOPQRSTUVWXYZ!99"
	if len(longPermanent) < 48 {
		t.Fatalf("test fixture too short: %d", len(longPermanent))
	}

	// Explicit permanent=true on a >=48-char token.
	permTrue := true
	s1 := New(Config{Token: longPermanent, TokenPermanent: &permTrue}, stub, nil)
	t.Cleanup(func() { _ = s1.Stop(context.Background()) })
	if permanent, preview := s1.TokenMode(); !permanent || preview != "...Z!99" {
		t.Fatalf("explicit permanent=true: permanent=%v preview=%q", permanent, preview)
	}

	// Explicit permanent=false on a short token.
	permFalse := false
	s2 := New(Config{Token: "short-temp", TokenPermanent: &permFalse}, stub, nil)
	t.Cleanup(func() { _ = s2.Stop(context.Background()) })
	if permanent, _ := s2.TokenMode(); permanent {
		t.Fatal("explicit permanent=false must not report permanent")
	}

	// AdoptToken with a >=48-char operator secret sets permanent=true and rotates sessions.
	s2.AdoptToken(longPermanent)
	if permanent, preview := s2.TokenMode(); !permanent || preview != "...Z!99" {
		t.Fatalf("post-AdoptToken: permanent=%v preview=%q", permanent, preview)
	}

	// Generated empty token starts temporary.
	s3 := New(Config{Token: ""}, stub, nil)
	t.Cleanup(func() { _ = s3.Stop(context.Background()) })
	if permanent, _ := s3.TokenMode(); permanent {
		t.Fatal("auto-generated token must start temporary")
	}
}

func TestAdoptTokenConcurrentNoRaceAndInvalidatesOldSessions(t *testing.T) {
	_, _, base := startServer(t)
	c := login(t, base, "tok")
	if code, _ := c.do(http.MethodGet, "/api/state", nil, false); code != http.StatusOK {
		t.Fatalf("pre-rotate state: %d", code)
	}

	// Direct server instance test for concurrent AdoptToken + validate/login.
	stub := ui.NewStub("test")
	srv := New(Config{Token: "initial-tok"}, stub, nil)
	t.Cleanup(func() { _ = srv.Stop(context.Background()) })
	oldSess, ok := srv.sess.login("initial-tok")
	if !ok {
		t.Fatal("initial login failed")
	}

	var wg sync.WaitGroup
	for g := 0; g < 6; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 30; i++ {
				srv.AdoptToken(fmt.Sprintf("Rotated-Token-%d-%d-Long-Enough-To-Exceed-48-Characters!", id, i))
				req := httptest.NewRequest(http.MethodGet, "/api/state", nil)
				req.Header.Set("Authorization", "Bearer "+oldSess)
				_, _ = srv.sess.validate(req)
				_, _ = srv.TokenMode()
			}
		}(g)
	}
	wg.Wait()

	// Final AdoptToken establishes known token; old session is invalid, new token logs in.
	finalTok := "Final-Permanent-Secret-Token-Over-48-Characters-Long!2026"
	srv.AdoptToken(finalTok)
	req := httptest.NewRequest(http.MethodGet, "/api/state", nil)
	req.Header.Set("Authorization", "Bearer "+oldSess)
	if _, ok := srv.sess.validate(req); ok {
		t.Fatal("old session must be invalid after AdoptToken")
	}
	if _, ok := srv.sess.login(finalTok); !ok {
		t.Fatal("login with newly adopted token failed")
	}
}

func TestLoginRateLimitPerIP(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}

	lim := ratelimit.New(ratelimit.Options{
		RatePerSecond: 5.0 / 60.0,
		BurstCapacity: 5,
		Jitter:        0,
		NowFunc:       clock,
	})
	defer lim.Close()

	stub := ui.NewStub("test")
	srv := New(Config{Token: "good-secret", LoginLimiter: lim}, stub, nil)
	t.Cleanup(func() { _ = srv.Stop(context.Background()) })

	mux := http.NewServeMux()
	srv.routes(mux)

	postLogin := func(remoteAddr, tok string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]any{"token": tok})
		req := httptest.NewRequest(http.MethodPost, "/api/login", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = remoteAddr
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	// Repeated valid logins from the same IP are refunded and never hit 429.
	for i := 0; i < 10; i++ {
		rec := postLogin("10.0.0.1:1234", "good-secret")
		if rec.Code != http.StatusOK {
			t.Fatalf("valid login %d failed: %d %s", i+1, rec.Code, rec.Body.String())
		}
	}

	// 5 failed logins from 10.0.0.2 return 401; 6th returns 429 + Retry-After.
	for i := 0; i < 5; i++ {
		rec := postLogin("10.0.0.2:4321", "wrong")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("failed login %d: got %d, want 401", i+1, rec.Code)
		}
	}
	rec := postLogin("10.0.0.2:5555", "good-secret")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("6th attempt after 5 failures: got %d, want 429", rec.Code)
	}
	ra := rec.Header().Get("Retry-After")
	sec, err := strconv.Atoi(ra)
	if err != nil || sec < 1 {
		t.Fatalf("expected positive Retry-After header, got %q (err=%v)", ra, err)
	}

	// Independent IP 10.0.0.3 is unaffected.
	if rec3 := postLogin("10.0.0.3:9999", "good-secret"); rec3.Code != http.StatusOK {
		t.Fatalf("other IP should still log in, got %d", rec3.Code)
	}

	// After 15s (> 12s per token refill), 10.0.0.2 recovers.
	advance(15 * time.Second)
	if recRecover := postLogin("10.0.0.2:6666", "good-secret"); recRecover.Code != http.StatusOK {
		t.Fatalf("expected recovery after refill, got %d", recRecover.Code)
	}
}

func TestStopShutsDownServerBeforeClosingLoginLimiter(t *testing.T) {
	stub := ui.NewStub("test")
	srv := New(Config{Host: "127.0.0.1", Port: freePort(t), Token: "tok", Version: "test"}, stub, nil)
	if err := srv.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	wait(t, srv.Addr())

	// Before Stop, login succeeds and owned limiter is open.
	c := login(t, "http://"+srv.Addr(), "tok")
	if c.session == "" {
		t.Fatal("expected session before stop")
	}

	if err := srv.Stop(context.Background()); err != nil {
		t.Fatalf("stop: %v", err)
	}
	// After Stop returns, owned loginLimiter must be closed.
	if srv.loginLimiter.TryAcquire("127.0.0.1", 1) {
		t.Fatal("owned loginLimiter should be closed after Stop completes")
	}
}
