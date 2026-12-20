package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// permGuard is a mutable policy double: toggling it simulates a hot bind change.
type permGuard struct {
	mu      sync.RWMutex
	locked  map[string]bool
	known   map[string]bool
	enabled map[string]bool
}

func newPermGuard() *permGuard {
	return &permGuard{
		locked: map[string]bool{
			"get_login_info": true,
			"get_status":     true,
			"bf_list_actions": true,
		},
		known: map[string]bool{
			"get_login_info": true,
			"get_status":     true,
			"bf_list_actions": true,
			"send_group_msg": true,
			"delete_msg":     true,
		},
		enabled: map[string]bool{
			"send_group_msg": true,
			"delete_msg":     false,
		},
	}
}

func (g *permGuard) Visible(_ context.Context, action string) bool {
	g.mu.RLock()
	defer g.mu.RUnlock()
	if g.locked[action] {
		return true
	}
	return g.known[action] && g.enabled[action]
}

func (g *permGuard) Authorize(_ context.Context, action string) error {
	g.mu.RLock()
	defer g.mu.RUnlock()
	if g.locked[action] {
		return nil
	}
	if !g.known[action] {
		return ErrUnknownTool
	}
	if !g.enabled[action] {
		return errors.New("permission denied: action is not enabled for this endpoint")
	}
	return nil
}

func (g *permGuard) set(action string, on bool) {
	g.mu.Lock()
	g.enabled[action] = on
	g.mu.Unlock()
}

// permExec records action calls and can return a failed execution envelope.
type permExec struct {
	mu       sync.Mutex
	calls    []string
	failures map[string]map[string]any
}

func (e *permExec) ExecuteAction(_ context.Context, _ string, raw []byte) (map[string]any, error) {
	var probe struct {
		Action string `json:"action"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return nil, err
	}
	if probe.Action == "bf_list_actions" {
		return map[string]any{
			"status": "ok", "retcode": 0,
			"data": map[string]any{"actions": []map[string]any{
				catalogRow("get_login_info", "local login info", "info", ""),
				catalogRow("get_status", "local status", "info", ""),
				catalogRow("send_group_msg", "send group message", "message", ""),
				catalogRow("delete_msg", "delete message", "message", ""),
			}},
		}, nil
	}
	e.mu.Lock()
	e.calls = append(e.calls, probe.Action)
	failure := e.failures[probe.Action]
	e.mu.Unlock()
	if failure != nil {
		return failure, nil
	}
	return map[string]any{"status": "ok", "retcode": 0, "data": map[string]any{"action": probe.Action}}, nil
}

func (e *permExec) callCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.calls)
}

func newPermHandler(token string, guard Guard, exec *permExec) *Handler {
	srv := New(NewOneBot(exec, "qq"), "breezeflow", "test").WithGuard(guard)
	return NewHandler(srv, token)
}

func rpcResult(t *testing.T, rec *httptest.ResponseRecorder) (map[string]any, map[string]any) {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d body=%s", rec.Code, rec.Body.String())
	}
	out := decode(t, rec.Body.Bytes())
	if errObj, ok := out["error"].(map[string]any); ok {
		t.Fatalf("unexpected rpc error: %v", errObj)
	}
	result, ok := out["result"].(map[string]any)
	if !ok {
		t.Fatalf("result missing: %s", rec.Body.String())
	}
	return out, result
}

func toolNames(t *testing.T, result map[string]any) []string {
	t.Helper()
	rawTools, _ := result["tools"].([]any)
	names := make([]string, 0, len(rawTools))
	for _, item := range rawTools {
		tool, _ := item.(map[string]any)
		name, _ := tool["name"].(string)
		names = append(names, name)
	}
	return names
}

func TestMCPPermissionInitializeOverRealHandler(t *testing.T) {
	guard := newPermGuard()
	exec := &permExec{}
	handler := newPermHandler("secret-token", guard, exec)
	rec := post(t, handler, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		map[string]string{"Authorization": "Bearer secret-token"})
	_, result := rpcResult(t, rec)
	if result["protocolVersion"] != ProtocolVersion {
		t.Fatalf("protocolVersion: %v", result["protocolVersion"])
	}
	if strings.Contains(rec.Body.String(), "secret-token") {
		t.Fatal("initialize response leaked the token")
	}
}

func TestMCPPermissionToolsListFiltersDisabledAndKeepsLocked(t *testing.T) {
	guard := newPermGuard()
	exec := &permExec{}
	handler := newPermHandler("secret-token", guard, exec)
	rec := post(t, handler, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		map[string]string{"Authorization": "Bearer secret-token"})
	_, result := rpcResult(t, rec)
	names := toolNames(t, result)
	want := []string{"get_login_info", "get_status", "send_group_msg"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("tools/list = %v, want %v", names, want)
	}
	for _, name := range names {
		if name == "delete_msg" {
			t.Fatal("disabled tool must not be listed")
		}
	}
}

func TestMCPPermissionToolsCallAllowedReachesExecutor(t *testing.T) {
	guard := newPermGuard()
	exec := &permExec{}
	handler := newPermHandler("secret-token", guard, exec)
	rec := post(t, handler,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"send_group_msg","arguments":{"group_id":1}}}`,
		map[string]string{"Authorization": "Bearer secret-token"})
	_, result := rpcResult(t, rec)
	if result["isError"] == true {
		t.Fatalf("allowed tool returned error: %s", rec.Body.String())
	}
	if exec.callCount() != 1 {
		t.Fatalf("executor calls = %d, want 1", exec.callCount())
	}
	if strings.Contains(rec.Body.String(), "secret-token") {
		t.Fatal("tool result leaked the token")
	}
}

func TestMCPPermissionToolsCallLockedActionAlwaysAllowed(t *testing.T) {
	guard := newPermGuard()
	exec := &permExec{}
	handler := newPermHandler("secret-token", guard, exec)
	rec := post(t, handler,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"get_login_info","arguments":{}}}`,
		map[string]string{"Authorization": "Bearer secret-token"})
	_, result := rpcResult(t, rec)
	if result["isError"] == true {
		t.Fatalf("locked tool rejected: %s", rec.Body.String())
	}
	if exec.callCount() != 1 {
		t.Fatalf("locked action must execute: calls=%d", exec.callCount())
	}
}

func TestMCPPermissionDirectCallOfHiddenToolIsRejectedWithoutExecution(t *testing.T) {
	guard := newPermGuard()
	exec := &permExec{}
	handler := newPermHandler("secret-token", guard, exec)
	// tools/list hides delete_msg; calling it directly must still be rejected.
	rec := post(t, handler,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"delete_msg","arguments":{"message_id":1}}}`,
		map[string]string{"Authorization": "Bearer secret-token"})
	_, result := rpcResult(t, rec)
	if result["isError"] != true {
		t.Fatalf("direct bypass must be an isError result: %s", rec.Body.String())
	}
	text := result["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(text, "permission_denied") {
		t.Fatalf("denial body: %s", text)
	}
	if exec.callCount() != 0 {
		t.Fatalf("denied action reached executor: calls=%d", exec.callCount())
	}
}

func TestMCPPermissionUnknownToolIsRejectedWithoutExecution(t *testing.T) {
	guard := newPermGuard()
	exec := &permExec{}
	handler := newPermHandler("secret-token", guard, exec)
	for _, name := range []string{"no_such_tool", "SEND_GROUP_MSG", "bf_list_actions "} {
		body, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "id": 6, "method": "tools/call",
			"params": map[string]any{"name": name, "arguments": map[string]any{}},
		})
		rec := post(t, handler, string(body), map[string]string{"Authorization": "Bearer secret-token"})
		_, result := rpcResult(t, rec)
		if result["isError"] != true {
			t.Fatalf("unknown/alias tool %q must be isError: %s", name, rec.Body.String())
		}
		text := result["content"].([]any)[0].(map[string]any)["text"].(string)
		if !strings.Contains(text, "unknown_tool") {
			t.Fatalf("unknown tool %q body: %s", name, text)
		}
	}
	if exec.callCount() != 0 {
		t.Fatalf("unknown tools reached executor: calls=%d", exec.callCount())
	}
}

func TestMCPPermissionExecutionLayerFailuresAreErrorResults(t *testing.T) {
	for _, failure := range []map[string]any{
		{"status": "failed", "retcode": 1403, "wording": "permission denied: action is not enabled for this endpoint"},
		{"status": "failed", "retcode": 1429, "wording": "rate limited: action exceeded its rate limit"},
		{"status": "failed", "retcode": 1430, "wording": "concurrency limited: too many concurrent actions"},
	} {
		guard := newPermGuard()
		exec := &permExec{failures: map[string]map[string]any{"send_group_msg": failure}}
		handler := newPermHandler("secret-token", guard, exec)
		rec := post(t, handler,
			`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"send_group_msg","arguments":{}}}`,
			map[string]string{"Authorization": "Bearer secret-token"})
		_, result := rpcResult(t, rec)
		if result["isError"] != true {
			t.Fatalf("execution failure %v must map to isError: %s", failure["retcode"], rec.Body.String())
		}
		text := result["content"].([]any)[0].(map[string]any)["text"].(string)
		if !strings.Contains(text, failure["wording"].(string)) {
			t.Fatalf("failure wording lost: %s", text)
		}
		if exec.callCount() != 1 {
			t.Fatalf("failure must come from the execution layer: calls=%d", exec.callCount())
		}
	}
}

func TestMCPPermissionHotBindingChangeAppliesToNextRequest(t *testing.T) {
	guard := newPermGuard()
	exec := &permExec{}
	handler := newPermHandler("secret-token", guard, exec)
	headers := map[string]string{"Authorization": "Bearer secret-token"}

	rec := post(t, handler, `{"jsonrpc":"2.0","id":8,"method":"tools/list"}`, headers)
	_, result := rpcResult(t, rec)
	if strings.Join(toolNames(t, result), ",") != "get_login_info,get_status,send_group_msg" {
		t.Fatalf("initial tools: %v", toolNames(t, result))
	}

	guard.set("delete_msg", true)
	rec = post(t, handler, `{"jsonrpc":"2.0","id":9,"method":"tools/list"}`, headers)
	_, result = rpcResult(t, rec)
	if strings.Join(toolNames(t, result), ",") != "get_login_info,get_status,send_group_msg,delete_msg" {
		t.Fatalf("tools after enable: %v", toolNames(t, result))
	}

	rec = post(t, handler,
		`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"delete_msg","arguments":{"message_id":1}}}`,
		headers)
	_, result = rpcResult(t, rec)
	if result["isError"] == true || exec.callCount() != 1 {
		t.Fatalf("newly enabled tool must execute: %s calls=%d", rec.Body.String(), exec.callCount())
	}

	guard.set("delete_msg", false)
	rec = post(t, handler,
		`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"delete_msg","arguments":{"message_id":1}}}`,
		headers)
	_, result = rpcResult(t, rec)
	if result["isError"] != true || exec.callCount() != 1 {
		t.Fatalf("disabled tool must be rejected without execution: %s calls=%d", rec.Body.String(), exec.callCount())
	}
}

func TestMCPPermissionRevokedTokenIsRejected(t *testing.T) {
	guard := newPermGuard()
	exec := &permExec{}
	oldHandler := newPermHandler("old-token", guard, exec)
	rec := post(t, oldHandler, `{"jsonrpc":"2.0","id":12,"method":"tools/list"}`,
		map[string]string{"Authorization": "Bearer old-token"})
	rpcResult(t, rec)

	// Rotation builds a fresh handler, matching the uiapi wiring per request.
	rotated := newPermHandler("new-token", guard, exec)
	for _, headers := range []map[string]string{
		{"Authorization": "Bearer old-token"},
		{"X-OBRT-Token": "old-token"},
		{},
	} {
		rec = post(t, rotated, `{"jsonrpc":"2.0","id":13,"method":"tools/list"}`, headers)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("old token must be rejected, got %d %s", rec.Code, rec.Body.String())
		}
	}
	rec = post(t, rotated, `{"jsonrpc":"2.0","id":14,"method":"tools/list"}`,
		map[string]string{"Authorization": "Bearer new-token"})
	rpcResult(t, rec)
}

func TestMCPPermissionAuthHeadersAndQueryToken(t *testing.T) {
	guard := newPermGuard()
	exec := &permExec{}
	handler := newPermHandler("secret-token", guard, exec)
	body := `{"jsonrpc":"2.0","id":15,"method":"tools/list"}`

	for _, headers := range []map[string]string{
		{"Authorization": "Bearer secret-token"},
		{"X-OBRT-Token": "secret-token"},
		{"Authorization": "Bearer wrong-token"},
	} {
		rec := post(t, handler, body, headers)
		if headers["Authorization"] == "Bearer wrong-token" {
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("wrong token accepted: %d", rec.Code)
			}
			continue
		}
		rpcResult(t, rec)
	}

	req := httptest.NewRequest(http.MethodPost, "/mcp?token=secret-token", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	rpcResult(t, rec)
}

func TestMCPPermissionNoTokenInSchemasResultsOrErrors(t *testing.T) {
	const token = "very-secret-mcp-token"
	guard := newPermGuard()
	exec := &permExec{failures: map[string]map[string]any{
		"send_group_msg": {"status": "failed", "retcode": 1429, "wording": "rate limited: action exceeded its rate limit"},
	}}
	handler := newPermHandler(token, guard, exec)
	headers := map[string]string{"Authorization": "Bearer " + token}
	bodies := []string{
		`{"jsonrpc":"2.0","id":16,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","id":17,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":18,"method":"tools/call","params":{"name":"delete_msg","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":19,"method":"tools/call","params":{"name":"send_group_msg","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":20,"method":"tools/call","params":{"name":"missing","arguments":{}}}`,
	}
	for _, body := range bodies {
		rec := post(t, handler, body, headers)
		if strings.Contains(rec.Body.String(), token) {
			t.Fatalf("response leaked token: %s", rec.Body.String())
		}
	}
}
