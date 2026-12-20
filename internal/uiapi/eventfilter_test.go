package uiapi

import (
	"net/http"
	"testing"

	"obrt/internal/ui"
)

func TestEventFilterRequiresSessionAndCSRF(t *testing.T) {
	stub := ui.NewStub("test")
	stub.AddInstance("main", 10001, "tester")
	_, c, base := startPermissionServer(t, stub, "mcp-secret-token")

	for _, req := range []struct{ method, path string }{
		{http.MethodGet, "/api/event-filter"},
		{http.MethodPut, "/api/event-filter"},
		{http.MethodPost, "/api/event-filter/entries"},
		{http.MethodDelete, "/api/event-filter/entries/private/123"},
		{http.MethodPost, "/api/event-filter/refresh"},
	} {
		code, _ := doRaw(t, req.method, base+req.path, map[string]any{"kind": "private"}, nil)
		if code != http.StatusUnauthorized {
			t.Fatalf("%s %s without session = %d, want 401", req.method, req.path, code)
		}
	}
	// Logged in but without the CSRF header is rejected on writes.
	code, _ := c.do(http.MethodPut, "/api/event-filter", map[string]any{"enabled": true}, false)
	if code != http.StatusForbidden {
		t.Fatalf("PUT without CSRF = %d, want 403", code)
	}
	// The MCP token is not a management credential.
	code, _ = doRaw(t, http.MethodGet, base+"/api/event-filter", nil, map[string]string{
		"Authorization": "Bearer mcp-secret-token",
	})
	if code != http.StatusUnauthorized {
		t.Fatalf("MCP token opened event filter = %d, want 401", code)
	}
}

func TestEventFilterEntriesCrudAndMode(t *testing.T) {
	stub := ui.NewStub("test")
	stub.AddInstance("main", 10001, "tester")
	_, c, _ := startPermissionServer(t, stub, "mcp-secret-token")

	code, out := c.do(http.MethodGet, "/api/event-filter", nil, false)
	if code != http.StatusOK || out["enabled"] != false || out["mode"] != "blacklist" {
		t.Fatalf("initial filter: %d %+v", code, out)
	}

	code, out = c.do(http.MethodPost, "/api/event-filter/entries", map[string]any{
		"kind": "private", "raw": "100001, 100001, abc, 0",
	}, true)
	if code != http.StatusOK {
		t.Fatalf("add entries: %d %+v", code, out)
	}
	filter := out["filter"].(map[string]any)
	entries := filter["entries"].([]any)
	if len(entries) != 1 {
		t.Fatalf("entries = %+v", entries)
	}
	first := entries[0].(map[string]any)
	if first["kind"] != "private" || first["uin"].(float64) != 100001 {
		t.Fatalf("entry = %+v", first)
	}
	invalid := out["invalid"].([]any)
	if len(invalid) != 2 {
		t.Fatalf("invalid tokens = %+v", invalid)
	}

	// Duplicate add is skipped, a group entry is accepted.
	code, out = c.do(http.MethodPost, "/api/event-filter/entries", map[string]any{
		"kind": "group", "raw": "200002",
	}, true)
	if code != http.StatusOK {
		t.Fatalf("add group: %d %+v", code, out)
	}
	code, _ = c.do(http.MethodPost, "/api/event-filter/entries", map[string]any{
		"kind": "bogus", "raw": "1",
	}, true)
	if code != http.StatusBadRequest {
		t.Fatalf("invalid kind = %d, want 400", code)
	}

	// Rename sets a manual name that refresh will not overwrite.
	code, out = c.do(http.MethodPatch, "/api/event-filter/entries/private/100001", map[string]any{
		"name": "好友甲",
	}, true)
	if code != http.StatusOK {
		t.Fatalf("rename: %d %+v", code, out)
	}

	code, out = c.do(http.MethodPut, "/api/event-filter", map[string]any{
		"enabled": true, "mode": "whitelist",
	}, true)
	if code != http.StatusOK || out["enabled"] != true || out["mode"] != "whitelist" {
		t.Fatalf("set mode: %d %+v", code, out)
	}
	code, _ = c.do(http.MethodPut, "/api/event-filter", map[string]any{"mode": "bogus"}, true)
	if code != http.StatusBadRequest {
		t.Fatalf("invalid mode = %d, want 400", code)
	}

	code, out = c.do(http.MethodDelete, "/api/event-filter/entries/group/200002", nil, true)
	if code != http.StatusOK {
		t.Fatalf("delete: %d %+v", code, out)
	}
	if len(out["entries"].([]any)) != 1 {
		t.Fatalf("entries after delete = %+v", out["entries"])
	}

	code, out = c.do(http.MethodPost, "/api/event-filter/refresh", map[string]any{}, true)
	if code != http.StatusOK {
		t.Fatalf("refresh: %d %+v", code, out)
	}
}
