package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func newHandler(token string) *Handler {
	h := &host{tools: []Tool{ToolFromDoc("get_login_info", "account", "info", "", nil)}}
	return NewHandler(New(h, "test", "0.0.1"), token)
}

func post(t *testing.T, h *Handler, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestTransportRoundTrip(t *testing.T) {
	t.Parallel()
	rec := post(t, newHandler(""), `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status: %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("content type: %s", ct)
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("body: %v (%s)", err, rec.Body.String())
	}
	if _, ok := out["result"]; !ok {
		t.Fatalf("no result: %v", out)
	}
}

func TestTransportRejectsAnonymousWhenTokenSet(t *testing.T) {
	t.Parallel()
	rec := post(t, newHandler("secret"), `{"jsonrpc":"2.0","id":1,"method":"ping"}`, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status: %d", rec.Code)
	}
}

func TestTransportAcceptsBearerToken(t *testing.T) {
	t.Parallel()
	rec := post(t, newHandler("secret"), `{"jsonrpc":"2.0","id":1,"method":"ping"}`,
		map[string]string{"Authorization": "Bearer secret"})
	if rec.Code != http.StatusOK {
		t.Fatalf("status: %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestTransportAcceptsHeaderToken(t *testing.T) {
	t.Parallel()
	rec := post(t, newHandler("secret"), `{"jsonrpc":"2.0","id":1,"method":"ping"}`,
		map[string]string{"X-OBRT-Token": "secret"})
	if rec.Code != http.StatusOK {
		t.Fatalf("status: %d", rec.Code)
	}
}

func TestTransportNotificationIsAcceptedWithoutBody(t *testing.T) {
	t.Parallel()
	rec := post(t, newHandler(""), `{"jsonrpc":"2.0","method":"notifications/initialized"}`, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status: %d", rec.Code)
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("notification must not carry a body: %s", rec.Body.String())
	}
}

func TestTransportRejectsOversizedBody(t *testing.T) {
	h := newHandler("")
	h.maxBody = 32
	rec := post(t, h, `{"jsonrpc":"2.0","id":1,"method":"ping"}`+strings.Repeat(" ", 32), nil)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status: %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestTransportRejectsEmptyBody(t *testing.T) {
	t.Parallel()
	rec := post(t, newHandler(""), "", nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status: %d", rec.Code)
	}
}

func TestTransportRejectsOtherMethods(t *testing.T) {
	t.Parallel()
	req := httptest.NewRequest(http.MethodDelete, "/mcp", nil)
	rec := httptest.NewRecorder()
	newHandler("").ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status: %d", rec.Code)
	}
	if allow := rec.Header().Get("Allow"); !strings.Contains(allow, "POST") {
		t.Fatalf("allow: %s", allow)
	}
}

// GET must be refused, not answered with an empty stream: a 200 would make a
// client block waiting for pushes the server never sends.
func TestTransportGetIsMethodNotAllowed(t *testing.T) {
	t.Parallel()
	req := httptest.NewRequest(http.MethodGet, "/mcp", nil)
	rec := httptest.NewRecorder()
	newHandler("").ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status: %d", rec.Code)
	}
	if allow := rec.Header().Get("Allow"); allow != "POST" {
		t.Fatalf("allow: %q", allow)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("content type: %q", ct)
	}
}

func TestTransportTimeoutIsBounded(t *testing.T) {
	t.Parallel()
	h := &host{delay: 300_000_000} // 300ms
	srv := New(h, "test", "0.0.1")
	handler := NewHandler(srv, "")
	handler.timeout = 30 * 1000 * 1000 // 30ms
	rec := post(t, handler, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"slow","arguments":{}}}`, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status: %d", rec.Code)
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("body: %v", err)
	}
	result, ok := out["result"].(map[string]any)
	if !ok || result["isError"] != true {
		t.Fatalf("a timed-out call must answer an error result: %v", out)
	}
}

func TestTransportConcurrentClients(t *testing.T) {
	t.Parallel()
	handler := newHandler("")
	done := make(chan int, 16)
	for i := 0; i < 16; i++ {
		go func() {
			rec := post(t, handler, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, nil)
			done <- rec.Code
		}()
	}
	for i := 0; i < 16; i++ {
		if code := <-done; code != http.StatusOK {
			t.Fatalf("concurrent status: %d", code)
		}
	}
}

func TestTransportCanceledContext(t *testing.T) {
	t.Parallel()
	h := &host{delay: 500_000_000}
	handler := NewHandler(New(h, "test", "0.0.1"), "")
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodPost, "/mcp",
		bytes.NewBufferString(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"slow","arguments":{}}}`)).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	cancel()
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status: %d", rec.Code)
	}
}

func TestTransportConstantTimeAuthAndSecurityHeaders(t *testing.T) {
	t.Parallel()
	h := newHandler("s3cr3t-token-value")

	// Security headers on both authorized and unauthorized responses.
	unauth := post(t, h, `{"jsonrpc":"2.0","id":1,"method":"ping"}`, map[string]string{
		"Authorization": "Bearer wrong",
	})
	if unauth.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token status: %d", unauth.Code)
	}
	if unauth.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing nosniff header: %v", unauth.Header())
	}
	if unauth.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("missing no-store header: %v", unauth.Header())
	}

	// Case-insensitive Bearer / Token / bare / query token.
	validHeaders := []map[string]string{
		{"Authorization": "bearer s3cr3t-token-value"},
		{"Authorization": "Token s3cr3t-token-value"},
		{"Authorization": "s3cr3t-token-value"},
		{"X-OBRT-Token": "s3cr3t-token-value"},
	}
	for _, hdr := range validHeaders {
		rec := post(t, h, `{"jsonrpc":"2.0","id":1,"method":"ping"}`, hdr)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 for headers %v, got %d", hdr, rec.Code)
		}
	}

	req := httptest.NewRequest(http.MethodPost, "/mcp?token=s3cr3t-token-value",
		bytes.NewBufferString(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("query token expected 200, got %d", rec.Code)
	}

	// Same-length and different-length wrong tokens must both be rejected.
	for _, bad := range []string{"s3cr3t-token-valuX", "short", "much-longer-wrong-token-value"} {
		r := post(t, h, `{"jsonrpc":"2.0","id":1,"method":"ping"}`, map[string]string{
			"Authorization": "Bearer " + bad,
		})
		if r.Code != http.StatusUnauthorized {
			t.Fatalf("bad token %q must return 401, got %d", bad, r.Code)
		}
	}
}
