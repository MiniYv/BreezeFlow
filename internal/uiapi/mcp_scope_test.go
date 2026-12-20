package uiapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"obrt/internal/ui"
)

func newMCPScopeServer(t *testing.T) (*Server, *ui.Stub) {
	t.Helper()
	stub := ui.NewStub("test")
	stub.AddInstance("qq-100001", 100001, "one")
	stub.AddInstance("qq-200002", 200002, "two")
	srv := New(Config{
		Host: "127.0.0.1", Port: freePort(t), Token: "tok", Version: "test",
		MCPEnabled: true,
	}, stub, nil)
	if err := srv.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { _ = srv.Stop(context.Background()) })
	wait(t, srv.Addr())
	return srv, stub
}

func mcpPost(t *testing.T, srv *Server, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	srv.mcpHandler().ServeHTTP(rec, req)
	return rec
}

func mcpResultText(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var out struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v (%s)", err, rec.Body.String())
	}
	if len(out.Result.Content) == 0 {
		t.Fatalf("no content: %s", rec.Body.String())
	}
	return out.Result.Content[0].Text
}

// TestMCPScopeInstanceIdInBody routes the call to the instance named in the body.
func TestMCPScopeInstanceIdInBody(t *testing.T) {
	srv, _ := newMCPScopeServer(t)
	rec := mcpPost(t, srv, `{"jsonrpc":"2.0","id":1,"method":"tools/call",
		"params":{"name":"get_login_info","arguments":{}},
		"instanceId":"qq-100001"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status: %d body=%s", rec.Code, rec.Body.String())
	}
	if got := mcpResultText(t, rec); !strings.Contains(got, "qq-100001") {
		t.Fatalf("call must target qq-100001, got %s", got)
	}
}

// TestMCPScopeOmittedUsesCurrent falls back to the panel's selected instance.
func TestMCPScopeOmittedUsesCurrent(t *testing.T) {
	srv, _ := newMCPScopeServer(t)
	if err := srv.SetCurrentInstance("qq-200002"); err != nil {
		t.Fatalf("set current: %v", err)
	}
	rec := mcpPost(t, srv, `{"jsonrpc":"2.0","id":1,"method":"tools/call",
		"params":{"name":"get_login_info","arguments":{}}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status: %d body=%s", rec.Code, rec.Body.String())
	}
	if got := mcpResultText(t, rec); !strings.Contains(got, "qq-200002") {
		t.Fatalf("call must fall back to qq-200002, got %s", got)
	}
}

// TestMCPScopeOmittedNoCurrentErrors refuses a scoped call with no instance.
func TestMCPScopeOmittedNoCurrentErrors(t *testing.T) {
	srv, _ := newMCPScopeServer(t)
	rec := mcpPost(t, srv, `{"jsonrpc":"2.0","id":1,"method":"tools/call",
		"params":{"name":"get_login_info","arguments":{}}}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status: %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "instance not specified") {
		t.Fatalf("want clear error, got %s", rec.Body.String())
	}
}

// TestMCPScopeUnknownInstance reports a clear error for a missing instance.
func TestMCPScopeUnknownInstance(t *testing.T) {
	srv, _ := newMCPScopeServer(t)
	rec := mcpPost(t, srv, `{"jsonrpc":"2.0","id":1,"method":"tools/call",
		"params":{"name":"get_login_info","arguments":{}},
		"instanceId":"qq-999999"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status: %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "not found") {
		t.Fatalf("want not-found error, got %s", rec.Body.String())
	}
}

// TestScopeEndpoints round-trips the panel's selected instance.
func TestScopeEndpoints(t *testing.T) {
	srv, _ := newMCPScopeServer(t)
	c := login(t, "http://"+srv.Addr(), "tok")

	code, out := c.do(http.MethodGet, "/api/scope/instance", nil, false)
	if code != http.StatusOK || out["instanceId"] != "" {
		t.Fatalf("initial scope: %d %+v", code, out)
	}
	code, out = c.do(http.MethodPost, "/api/scope/instance", map[string]any{"instanceId": "qq-100001"}, true)
	if code != http.StatusOK || out["instanceId"] != "qq-100001" {
		t.Fatalf("set scope: %d %+v", code, out)
	}
	code, _ = c.do(http.MethodPost, "/api/scope/instance", map[string]any{"instanceId": "qq-999999"}, true)
	if code != http.StatusNotFound {
		t.Fatalf("unknown scope must be 404, got %d", code)
	}
}
