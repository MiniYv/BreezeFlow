package uiapi

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"obrt/internal/ui"
)

func TestMCPRuntimeToggle(t *testing.T) {
	stub := ui.NewStub("test")
	stub.AddInstance("main", 10001, "tester")
	enabled := true
	mcpToken := ""
	srv := New(Config{
		Host: "127.0.0.1", Port: freePort(t), Token: "tok", Version: "test", MCPEnabled: true,
		SetMCPEnabled: func(next bool) error { enabled = next; return nil },
		SetMCPToken:   func(next string) error { mcpToken = next; return nil },
	}, stub, nil)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Stop(context.Background()) })
	wait(t, srv.Addr())
	base := "http://" + srv.Addr()
	c := login(t, base, "tok")

	code, out := c.do(http.MethodGet, "/api/settings/mcp-token", nil, false)
	if code != http.StatusOK || out["configured"] != false {
		t.Fatalf("initial MCP token state: %d %+v", code, out)
	}
	code, out = c.do(http.MethodPost, "/api/settings/mcp-token", map[string]any{"token": "Mcp-Secret!42"}, true)
	if code != http.StatusOK || out["configured"] != true || out["preview"] != "...t!42" || strings.Contains(fmt.Sprint(out), "Mcp-Secret!42") || mcpToken != "Mcp-Secret!42" {
		t.Fatalf("set MCP token: %d %+v token=%q", code, out, mcpToken)
	}
	code, out = c.do(http.MethodGet, "/api/settings/mcp", nil, false)
	if code != http.StatusOK || out["enabled"] != true {
		t.Fatalf("initial MCP state: %d %+v", code, out)
	}
	code, out = c.do(http.MethodPost, "/api/settings/mcp", map[string]any{"enabled": false}, true)
	if code != http.StatusOK || out["enabled"] != false || enabled {
		t.Fatalf("stop MCP: %d %+v enabled=%v", code, out, enabled)
	}
	code, _ = c.do(http.MethodPost, "/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"}, false)
	if code != http.StatusServiceUnavailable {
		t.Fatalf("stopped MCP status: %d", code)
	}
	code, out = c.do(http.MethodPost, "/api/settings/mcp", map[string]any{"enabled": true}, true)
	if code != http.StatusOK || out["enabled"] != true || !enabled {
		t.Fatalf("start MCP: %d %+v enabled=%v", code, out, enabled)
	}
}
