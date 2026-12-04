package uiapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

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
