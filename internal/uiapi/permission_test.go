package uiapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"obrt/internal/model"
	"obrt/internal/ui"
)

// doRaw sends a request with explicit headers and returns status plus raw body.
func doRaw(t *testing.T, method, url string, body any, headers map[string]string) (int, string) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

func decodeMap(t *testing.T, raw string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("decode %q: %v", raw, err)
	}
	return out
}

func startPermissionServer(t *testing.T, host ui.Host, mcpToken string) (*Server, *client, string) {
	t.Helper()
	srv := New(Config{
		Host: "127.0.0.1", Port: freePort(t), Token: "tok", Version: "test",
		MCPEnabled: true, MCPToken: mcpToken,
		SetMCPEnabled: func(bool) error { return nil },
	}, host, nil)
	if err := srv.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { _ = srv.Stop(context.Background()) })
	wait(t, srv.Addr())
	base := "http://" + srv.Addr()
	return srv, login(t, base, "tok"), base
}

func newPermissionStub(t *testing.T) (*ui.Stub, *client, string) {
	t.Helper()
	stub := ui.NewStub("test")
	stub.AddInstance("main", 10001, "tester")
	_, c, base := startPermissionServer(t, stub, "mcp-secret-token")
	return stub, c, base
}

func listGroups(t *testing.T, c *client) ([]any, map[string]any) {
	t.Helper()
	code, out := c.do(http.MethodGet, "/api/permissions/groups", nil, false)
	if code != http.StatusOK {
		t.Fatalf("list groups: %d %+v", code, out)
	}
	groups, _ := out["groups"].([]any)
	bindings, _ := out["bindings"].(map[string]any)
	return groups, bindings
}

func findGroup(t *testing.T, groups []any, id string) map[string]any {
	t.Helper()
	for _, item := range groups {
		g, _ := item.(map[string]any)
		if g["id"] == id {
			return g
		}
	}
	t.Fatalf("group %q not found", id)
	return nil
}

func createVipGroup(t *testing.T, c *client, name string) map[string]any {
	t.Helper()
	code, out := c.do(http.MethodPost, "/api/permissions/groups", map[string]any{
		"name": name, "description": "VIP actions",
	}, true)
	if code != http.StatusCreated {
		t.Fatalf("create group: %d %+v", code, out)
	}
	group, _ := out["group"].(map[string]any)
	if group == nil || group["id"] == "default" || group["id"] == "" {
		t.Fatalf("created group: %+v", out)
	}
	return group
}

func createMCPGroup(t *testing.T, c *client, name string) map[string]any {
	t.Helper()
	code, out := c.do(http.MethodPost, "/api/permissions/groups", map[string]any{
		"name": name, "description": "MCP actions", "protocol": "mcp",
	}, true)
	if code != http.StatusCreated {
		t.Fatalf("create mcp group: %d %+v", code, out)
	}
	group, _ := out["group"].(map[string]any)
	if group == nil || group["id"] == "" || group["protocol"] != "mcp" {
		t.Fatalf("created mcp group: %+v", out)
	}
	return group
}

func TestPermissionManagementRequiresSessionCSRFAndSameOrigin(t *testing.T) {
	stub := ui.NewStub("test")
	stub.AddInstance("main", 10001, "tester")
	_, c, base := startPermissionServer(t, stub, "mcp-secret-token")

	// No session: every permission management endpoint is closed.
	for _, req := range []struct{ method, path string }{
		{http.MethodGet, "/api/permissions/actions"},
		{http.MethodGet, "/api/permissions/groups"},
		{http.MethodPost, "/api/permissions/groups"},
		{http.MethodPatch, "/api/permissions/groups/default"},
		{http.MethodDelete, "/api/permissions/groups/default"},
	} {
		code, body := doRaw(t, req.method, base+req.path, map[string]any{"name": "x"}, nil)
		if code != http.StatusUnauthorized {
			t.Fatalf("%s %s without session: %d %s", req.method, req.path, code, body)
		}
	}

	// A session cookie alone is not enough for writes when CSRF differs.
	writeHeaders := map[string]string{
		"Cookie":       "obrt_session=" + c.session,
		"X-OBRT-Token": "mcp-secret-token",
	}
	if code, _ := doRaw(t, http.MethodPost, base+"/api/permissions/groups",
		map[string]any{"name": "x"}, writeHeaders); code != http.StatusForbidden {
		t.Fatalf("protocol token as CSRF must be 403, got %d", code)
	}

	// OneBot/MCP tokens are not sessions.
	code, _ := doRaw(t, http.MethodGet, base+"/api/permissions/groups", nil,
		map[string]string{"Authorization": "Bearer mcp-secret-token"})
	if code != http.StatusUnauthorized {
		t.Fatalf("MCP token must not authenticate management API: %d", code)
	}
	code, _ = doRaw(t, http.MethodGet, base+"/api/permissions/groups", nil,
		map[string]string{"X-OBRT-Token": "mcp-secret-token"})
	if code != http.StatusUnauthorized {
		t.Fatalf("token header must not authenticate management API: %d", code)
	}

	// Foreign Origin is rejected even with a valid session and CSRF.
	headers := map[string]string{
		"Cookie":       "obrt_session=" + c.session,
		"X-OBRT-Token": c.session,
		"Origin":       "http://evil.example",
	}
	if code, _ := doRaw(t, http.MethodGet, base+"/api/permissions/groups", nil, headers); code != http.StatusForbidden {
		t.Fatalf("foreign origin GET must be 403, got %d", code)
	}
	if code, _ := doRaw(t, http.MethodPost, base+"/api/permissions/groups",
		map[string]any{"name": "x"}, headers); code != http.StatusForbidden {
		t.Fatalf("foreign origin POST must be 403, got %d", code)
	}
	// Loopback is not a bypass either: no cookie on a loopback request.
	if code, _ := doRaw(t, http.MethodPost, base+"/api/permissions/groups",
		map[string]any{"name": "x"}, map[string]string{"X-OBRT-Token": c.session}); code != http.StatusUnauthorized {
		t.Fatalf("loopback must still need a session: %d", code)
	}
	// A login POST from a foreign origin is rejected before token checks.
	if code, _ := doRaw(t, http.MethodPost, base+"/api/login",
		map[string]any{"token": "tok"}, map[string]string{"Origin": "http://evil.example"}); code != http.StatusForbidden {
		t.Fatalf("foreign origin login must be 403, got %d", code)
	}
	// Same-origin requests keep working.
	sameOrigin := map[string]string{
		"Cookie":       "obrt_session=" + c.session,
		"X-OBRT-Token": c.session,
		"Origin":       base,
	}
	if code, _ := doRaw(t, http.MethodGet, base+"/api/permissions/groups", nil, sameOrigin); code != http.StatusOK {
		t.Fatalf("same origin GET must work, got %d", code)
	}
}

func TestPermissionGroupsCRUDBindingsAndHotApply(t *testing.T) {
	_, c, _ := newPermissionStub(t)

	code, out := c.do(http.MethodGet, "/api/permissions/actions", nil, false)
	if code != http.StatusOK {
		t.Fatalf("actions: %d %+v", code, out)
	}
	actions := out["actions"].([]any)
	lockedCount := 0
	for _, item := range actions {
		a := item.(map[string]any)
		switch a["name"] {
		case "get_login_info":
			if a["locked"] != true {
				t.Fatalf("get_login_info must be locked: %+v", a)
			}
			lockedCount++
		case "send_group_msg":
			if a["locked"] == true {
				t.Fatalf("send_group_msg must not be locked: %+v", a)
			}
		}
	}
	if lockedCount != 1 {
		t.Fatalf("locked action metadata missing")
	}
	for _, locked := range model.LockedActions() {
		found := false
		for _, item := range actions {
			a := item.(map[string]any)
			if a["name"] == locked && a["locked"] == true {
				found = true
			}
		}
		if !found {
			t.Fatalf("locked action %s missing from catalog", locked)
		}
	}

	groups, bindings := listGroups(t, c)
	if len(groups) == 0 {
		t.Fatal("no groups returned")
	}
	def := findGroup(t, groups, "default")
	if def["builtin"] != true || def["deletable"] != false {
		t.Fatalf("default group flags: %+v", def)
	}
	if bindings["mcpPermissionGroupId"] != "mcp-default" {
		t.Fatalf("initial MCP binding: %+v", bindings)
	}
	defActions := def["actions"].(map[string]any)
	if defActions["send_group_msg"].(map[string]any)["enabled"] != true {
		t.Fatalf("default group must enable selectable actions initially: %+v", defActions["send_group_msg"])
	}
	lockedPolicy := defActions["get_login_info"].(map[string]any)
	if lockedPolicy["enabled"] != true || lockedPolicy["limitEnabled"] != false {
		t.Fatalf("locked policy: %+v", lockedPolicy)
	}
	if def["defaultConcurrency"].(map[string]any)["max"].(float64) != 2 {
		t.Fatalf("default endpoint concurrency: %+v", def["defaultConcurrency"])
	}
	if _, exists := def["instanceConcurrency"]; exists {
		t.Fatal("permission group must not carry instanceConcurrency")
	}

	created := createVipGroup(t, c, "VIP")
	vipID := created["id"].(string)
	if created["deletable"] != true || created["builtin"] != false {
		t.Fatalf("new group flags: %+v", created)
	}
	createdActions := created["actions"].(map[string]any)
	if createdActions["send_group_msg"].(map[string]any)["enabled"] != true {
		t.Fatalf("new group must copy all selectable actions enabled: %+v", createdActions["send_group_msg"])
	}
	if createdActions["get_login_info"].(map[string]any)["enabled"] != true {
		t.Fatalf("new group locked action: %+v", createdActions["get_login_info"])
	}

	// PATCH: disable one action, rename, and verify the next GET sees it at once.
	created["name"] = "VIP renamed"
	sa := createdActions["send_group_msg"].(map[string]any)
	sa["enabled"] = false
	code, out = c.do(http.MethodPatch, "/api/permissions/groups/"+vipID, created, true)
	if code != http.StatusOK {
		t.Fatalf("patch group: %d %+v", code, out)
	}
	updated := out["group"].(map[string]any)
	if updated["name"] != "VIP renamed" || updated["actions"].(map[string]any)["send_group_msg"].(map[string]any)["enabled"] != false {
		t.Fatalf("patched group: %+v", updated)
	}
	code, out = c.do(http.MethodGet, "/api/permissions/groups/"+vipID, nil, false)
	if code != http.StatusOK || out["group"].(map[string]any)["actions"].(map[string]any)["send_group_msg"].(map[string]any)["enabled"] != false {
		t.Fatalf("GET after patch: %d %+v", code, out)
	}

	// PATCH rejects attempts to disable a locked action.
	bad := out["group"].(map[string]any)
	badActions := bad["actions"].(map[string]any)
	badActions["get_login_info"].(map[string]any)["enabled"] = false
	code, _ = c.do(http.MethodPatch, "/api/permissions/groups/"+vipID, bad, true)
	if code != http.StatusBadRequest {
		t.Fatalf("disabling locked action must be 400, got %d", code)
	}
	code, out = c.do(http.MethodGet, "/api/permissions/groups/"+vipID, nil, false)
	if out["group"].(map[string]any)["actions"].(map[string]any)["get_login_info"].(map[string]any)["enabled"] != true {
		t.Fatalf("locked action changed despite rejection: %+v", out)
	}

	// PATCH rejects unknown action names.
	unknown := out["group"].(map[string]any)
	unknown["actions"].(map[string]any)["definitely_not_an_action"] = map[string]any{
		"enabled": true, "inheritLimit": true, "limitEnabled": true,
		"limit": map[string]any{"count": 30, "window": "1m"},
	}
	if code, _ = c.do(http.MethodPatch, "/api/permissions/groups/"+vipID, unknown, true); code != http.StatusBadRequest {
		t.Fatalf("unknown action must be 400, got %d", code)
	}

	// PATCH rejects out-of-range rate limits.
	code, out = c.do(http.MethodGet, "/api/permissions/groups/"+vipID, nil, false)
	badLimit := out["group"].(map[string]any)
	badSend := badLimit["actions"].(map[string]any)["send_group_msg"].(map[string]any)
	badSend["enabled"] = true
	badSend["inheritLimit"] = false
	badSend["limitEnabled"] = true
	badSend["limit"] = map[string]any{"count": 1, "window": "1m"}
	if code, _ = c.do(http.MethodPatch, "/api/permissions/groups/"+vipID, badLimit, true); code != http.StatusBadRequest {
		t.Fatalf("out-of-range rate limit must be 400, got %d", code)
	}

	// Empty group name is rejected.
	if code, _ = c.do(http.MethodPost, "/api/permissions/groups", map[string]any{"name": "  "}, true); code != http.StatusBadRequest {
		t.Fatalf("empty name must be 400, got %d", code)
	}

	// Bind one server to the custom group and another with no selection.
	code, out = c.do(http.MethodPost, "/api/instances/main/servers", map[string]any{
		"id": "vip-http", "kind": "http", "host": "127.0.0.1", "port": 3100,
		"enabled": false, "permissionGroupId": vipID,
		"rateLimit": map[string]any{"enabled": true, "count": 30, "window": "1m"},
	}, true)
	if code != http.StatusOK {
		t.Fatalf("create bound server: %d %+v", code, out)
	}
	code, out = c.do(http.MethodPost, "/api/instances/main/servers", map[string]any{
		"id": "plain-http", "kind": "http", "host": "127.0.0.1", "port": 3101, "enabled": false,
	}, true)
	if code != http.StatusOK {
		t.Fatalf("create default server: %d %+v", code, out)
	}
	groups, bindings = listGroups(t, c)
	counts := bindings["serverCounts"].(map[string]any)
	if counts[vipID].(float64) != 1 {
		t.Fatalf("custom group binding count: %+v", counts)
	}
	if counts["default"].(float64) != 1 {
		t.Fatalf("unselected server must bind default: %+v", counts)
	}

	// The bound custom group needs force to delete.
	if code, _ = c.do(http.MethodDelete, "/api/permissions/groups/"+vipID, nil, true); code != http.StatusConflict {
		t.Fatalf("bound group delete without force must be 409, got %d", code)
	}
	code, out = c.do(http.MethodDelete, "/api/permissions/groups/"+vipID+"?force=true", nil, true)
	if code != http.StatusOK {
		t.Fatalf("force delete: %d %+v", code, out)
	}
	if code, _ = c.do(http.MethodGet, "/api/permissions/groups/"+vipID, nil, false); code != http.StatusNotFound {
		t.Fatalf("deleted group must be 404, got %d", code)
	}
	// Default group can never be deleted.
	if code, _ = c.do(http.MethodDelete, "/api/permissions/groups/default?force=true", nil, true); code != http.StatusForbidden {
		t.Fatalf("default group delete must be 403, got %d", code)
	}
	if code, _ = c.do(http.MethodDelete, "/api/permissions/groups/missing?force=true", nil, true); code != http.StatusNotFound {
		t.Fatalf("missing group delete must be 404, got %d", code)
	}
	if code, _ = c.do(http.MethodPatch, "/api/permissions/groups/default", map[string]any{
		"id": "default", "name": "D",
		"defaultLimitEnabled": true, "defaultLimit": map[string]any{"count": 1, "window": "1m"},
		"defaultConcurrency": map[string]any{"enabled": true, "max": 2},
	}, true); code != http.StatusBadRequest {
		t.Fatalf("invalid default group limit patch must be 400, got %d", code)
	}
}

func TestMCPPermissionGroupSettingPersistsAndValidates(t *testing.T) {
	_, c, base := newPermissionStub(t)

	code, out := c.do(http.MethodGet, "/api/settings/mcp", nil, false)
	if code != http.StatusOK || out["permissionGroupId"] != "mcp-default" {
		t.Fatalf("initial MCP settings: %d %+v", code, out)
	}
	created := createMCPGroup(t, c, "MCP group")
	vipID := created["id"].(string)

	code, out = c.do(http.MethodPost, "/api/settings/mcp", map[string]any{"permissionGroupId": vipID}, true)
	if code != http.StatusOK || out["permissionGroupId"] != vipID {
		t.Fatalf("set MCP group: %d %+v", code, out)
	}
	code, out = c.do(http.MethodGet, "/api/settings/mcp", nil, false)
	if code != http.StatusOK || out["permissionGroupId"] != vipID {
		t.Fatalf("MCP group not persisted: %d %+v", code, out)
	}
	code, _ = c.do(http.MethodPost, "/api/settings/mcp", map[string]any{"permissionGroupId": "missing"}, true)
	if code != http.StatusNotFound {
		t.Fatalf("unknown MCP group must be 404, got %d", code)
	}
	code, out = c.do(http.MethodGet, "/api/settings/mcp", nil, false)
	if out["permissionGroupId"] != vipID {
		t.Fatalf("rejected binding changed state: %+v", out)
	}
	// Empty binding falls back to default.
	code, out = c.do(http.MethodPost, "/api/settings/mcp", map[string]any{"permissionGroupId": ""}, true)
	if code != http.StatusOK || out["permissionGroupId"] != "mcp-default" {
		t.Fatalf("empty MCP group must fall back to mcp-default: %d %+v", code, out)
	}

	// Token state stays preview-only and never appears in settings replies.
	code, out = c.do(http.MethodGet, "/api/settings/mcp-token", nil, false)
	if code != http.StatusOK || out["configured"] != true || out["preview"] != "...oken" {
		t.Fatalf("MCP token preview: %d %+v", code, out)
	}
	for _, path := range []string{"/api/settings/mcp", "/api/settings/mcp-token"} {
		code, body := doRaw(t, http.MethodGet, base+path, nil, map[string]string{
			"Cookie": "obrt_session=" + c.session,
		})
		if code != http.StatusOK || strings.Contains(body, "mcp-secret-token") {
			t.Fatalf("%s leaked token: %d %s", path, code, body)
		}
	}

	// MCP enable toggle still works alongside the permission group field.
	code, out = c.do(http.MethodPost, "/api/settings/mcp", map[string]any{"enabled": false}, true)
	if code != http.StatusOK || out["enabled"] != false {
		t.Fatalf("disable MCP: %d %+v", code, out)
	}
	code, _ = c.do(http.MethodPost, "/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"}, false)
	if code != http.StatusServiceUnavailable {
		t.Fatalf("disabled MCP must be 503, got %d", code)
	}
	code, out = c.do(http.MethodPost, "/api/settings/mcp", map[string]any{"enabled": true}, true)
	if code != http.StatusOK || out["enabled"] != true || out["permissionGroupId"] != "mcp-default" {
		t.Fatalf("enable MCP: %d %+v", code, out)
	}
}

// recordingHost captures the Principal the MCP executor passes to the action layer.
type recordingHost struct {
	*ui.Stub
	mu         sync.Mutex
	listPrins  []model.Principal
	callPrins  []model.Principal
	callNames  []string
}

func (h *recordingHost) ExecuteAction(ctx context.Context, instanceID string, raw []byte) (map[string]any, error) {
	var probe struct {
		Action string `json:"action"`
	}
	_ = json.Unmarshal(raw, &probe)
	principal, _ := model.PrincipalFrom(ctx)
	h.mu.Lock()
	if probe.Action == "bf_list_actions" {
		h.listPrins = append(h.listPrins, principal)
	} else {
		h.callPrins = append(h.callPrins, principal)
		h.callNames = append(h.callNames, probe.Action)
	}
	h.mu.Unlock()
	return h.Stub.Action(instanceID, raw)
}

func (h *recordingHost) snapshot() (lists []model.Principal, calls []model.Principal, names []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]model.Principal(nil), h.listPrins...),
		append([]model.Principal(nil), h.callPrins...),
		append([]string(nil), h.callNames...)
}

func rpcRaw(t *testing.T, base, token, body string) (int, string) {
	t.Helper()
	return doRaw(t, http.MethodPost, base+"/mcp", json.RawMessage(body),
		map[string]string{"Authorization": "Bearer " + token})
}

func rpcTools(t *testing.T, base, token string, id int) []string {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": "tools/list"})
	code, raw := rpcRaw(t, base, token, string(body))
	if code != http.StatusOK {
		t.Fatalf("tools/list status %d body=%s", code, raw)
	}
	out := decodeMap(t, raw)
	result, ok := out["result"].(map[string]any)
	if !ok {
		t.Fatalf("tools/list result missing: %s", raw)
	}
	items, _ := result["tools"].([]any)
	names := make([]string, 0, len(items))
	for _, item := range items {
		tool := item.(map[string]any)
		name, _ := tool["name"].(string)
		names = append(names, name)
	}
	return names
}

func rpcCall(t *testing.T, base, token, tool string, id int) (bool, string, string) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": id, "method": "tools/call",
		"params": map[string]any{"name": tool, "arguments": map[string]any{}},
	})
	code, raw := rpcRaw(t, base, token, string(body))
	if code != http.StatusOK {
		t.Fatalf("tools/call status %d body=%s", code, raw)
	}
	out := decodeMap(t, raw)
	result, ok := out["result"].(map[string]any)
	if !ok {
		t.Fatalf("tools/call result missing: %s", raw)
	}
	isError, _ := result["isError"].(bool)
	text := ""
	if content, ok := result["content"].([]any); ok && len(content) > 0 {
		text, _ = content[0].(map[string]any)["text"].(string)
	}
	return isError, text, raw
}

func hasTool(names []string, want string) bool {
	for _, name := range names {
		if name == want {
			return true
		}
	}
	return false
}

func TestMCPToolsFollowMCPBindingHotAndPassPrincipal(t *testing.T) {
	stub := ui.NewStub("test")
	stub.AddInstance("main", 10001, "tester")
	host := &recordingHost{Stub: stub}
	_, c, base := startPermissionServer(t, host, "mcp-secret")

	// Initially bound to default: selectable action visible and callable.
	names := rpcTools(t, base, "mcp-secret", 1)
	if !hasTool(names, "send_group_msg") || !hasTool(names, "get_login_info") {
		t.Fatalf("default MCP tools: %v", names)
	}
	if _, text, raw := rpcCall(t, base, "mcp-secret", "send_group_msg", 2); strings.Contains(text, "permission_denied") || strings.Contains(raw, "mcp-secret") {
		t.Fatalf("default MCP call: %s", raw)
	}
	lists, calls, callNames := host.snapshot()
	if len(lists) == 0 || len(calls) == 0 {
		t.Fatalf("executor not reached: lists=%d calls=%d", len(lists), len(calls))
	}
	last := calls[len(calls)-1]
	if last.Protocol != model.ProtocolMCP || last.EndpointID != "mcp" || last.PermissionGroupID != "mcp-default" || last.InstanceID != "main" {
		t.Fatalf("MCP principal: %+v", last)
	}
	if callNames[len(callNames)-1] != "send_group_msg" {
		t.Fatalf("executed actions: %v", callNames)
	}

	// Create a group that disables send_group_msg, bind MCP to it.
	created := createMCPGroup(t, c, "MCP limited")
	vipID := created["id"].(string)
	actions := created["actions"].(map[string]any)
	actions["send_group_msg"].(map[string]any)["enabled"] = false
	if code, out := c.do(http.MethodPatch, "/api/permissions/groups/"+vipID, created, true); code != http.StatusOK {
		t.Fatalf("patch limited group: %d %+v", code, out)
	}
	if code, out := c.do(http.MethodPost, "/api/settings/mcp", map[string]any{"permissionGroupId": vipID}, true); code != http.StatusOK {
		t.Fatalf("bind MCP group: %d %+v", code, out)
	}

	// Next request uses the new binding without any restart.
	names = rpcTools(t, base, "mcp-secret", 3)
	if hasTool(names, "send_group_msg") {
		t.Fatalf("disabled action listed after hot binding: %v", names)
	}
	if !hasTool(names, "get_login_info") || !hasTool(names, "bf_list_actions") {
		t.Fatalf("locked actions must always be listed: %v", names)
	}

	// Direct call bypass of the hidden tool must fail before execution.
	_, _, beforeNames := host.snapshot()
	isError, text, raw := rpcCall(t, base, "mcp-secret", "send_group_msg", 4)
	if !isError || !strings.Contains(text, "permission_denied") {
		t.Fatalf("hidden tool direct call: isError=%v text=%s raw=%s", isError, text, raw)
	}
	if strings.Contains(raw, "mcp-secret") {
		t.Fatalf("rejection leaked token: %s", raw)
	}
	_, _, afterNames := host.snapshot()
	if len(afterNames) != len(beforeNames) {
		t.Fatalf("denied tool reached executor: before=%v after=%v", beforeNames, afterNames)
	}

	// Locked action still works under the limited group with the MCP principal.
	isError, text, raw = rpcCall(t, base, "mcp-secret", "get_login_info", 5)
	if isError {
		t.Fatalf("locked MCP call must pass: %s", raw)
	}
	_, calls, callNames = host.snapshot()
	last = calls[len(calls)-1]
	if last.Protocol != model.ProtocolMCP || last.PermissionGroupID != vipID || last.EndpointID != "mcp" {
		t.Fatalf("MCP principal after binding change: %+v", last)
	}
	if callNames[len(callNames)-1] != "get_login_info" {
		t.Fatalf("locked call not executed: %v", callNames)
	}

	// MCP group edits apply to the next request while bound.
	code, out := c.do(http.MethodGet, "/api/permissions/groups/"+vipID, nil, false)
	if code != http.StatusOK {
		t.Fatalf("get limited group: %d", code)
	}
	live := out["group"].(map[string]any)
	live["actions"].(map[string]any)["send_group_msg"].(map[string]any)["enabled"] = true
	if code, out = c.do(http.MethodPatch, "/api/permissions/groups/"+vipID, live, true); code != http.StatusOK {
		t.Fatalf("re-enable send_group_msg: %d %+v", code, out)
	}
	names = rpcTools(t, base, "mcp-secret", 6)
	if !hasTool(names, "send_group_msg") {
		t.Fatalf("hot group edit not applied to MCP tools: %v", names)
	}

	// Binding MCP back to default does not change the custom group policy.
	if code, out := c.do(http.MethodPost, "/api/settings/mcp", map[string]any{"permissionGroupId": "mcp-default"}, true); code != http.StatusOK {
		t.Fatalf("rebind MCP default: %d %+v", code, out)
	}
	names = rpcTools(t, base, "mcp-secret", 7)
	if !hasTool(names, "send_group_msg") {
		t.Fatalf("default group tools after rebind: %v", names)
	}

	// Revoked/wrong token still gets 401 after all handler wiring.
	if code, _ := rpcRaw(t, base, "wrong-token", `{"jsonrpc":"2.0","id":8,"method":"tools/list"}`); code != http.StatusUnauthorized {
		t.Fatalf("wrong MCP token must be 401, got %d", code)
	}
}

func TestMCPUnknownToolAndLockedBypassOverHTTP(t *testing.T) {
	stub := ui.NewStub("test")
	stub.AddInstance("main", 10001, "tester")
	host := &recordingHost{Stub: stub}
	_, _, base := startPermissionServer(t, host, "mcp-secret")

	for _, tool := range []string{"no_such_tool", "send_group_msg ", "SEND_GROUP_MSG"} {
		isError, text, raw := rpcCall(t, base, "mcp-secret", tool, 1)
		if !isError || !strings.Contains(text, "unknown_tool") {
			t.Fatalf("unknown tool %q: isError=%v text=%s raw=%s", tool, isError, text, raw)
		}
	}
	_, calls, _ := host.snapshot()
	if len(calls) != 0 {
		t.Fatalf("unknown tools reached executor: %v", calls)
	}
	// Locked actions reach the executor without any group entry check.
	isError, _, raw := rpcCall(t, base, "mcp-secret", "bf_api_type", 2)
	if isError {
		t.Fatalf("locked bf_api_type must pass: %s", raw)
	}
	_, calls, _ = host.snapshot()
	if len(calls) != 1 {
		t.Fatalf("locked call count: %v", calls)
	}
}

func TestInstanceConcurrencyPatchValidatesAndPersists(t *testing.T) {
	_, c, _ := newPermissionStub(t)
	code, out := c.do(http.MethodGet, "/api/instances", nil, false)
	if code != http.StatusOK {
		t.Fatalf("instances: %d %+v", code, out)
	}
	inst := out["instances"].([]any)[0].(map[string]any)
	concurrency := inst["instanceConcurrency"].(map[string]any)
	if concurrency["enabled"] != true || concurrency["max"].(float64) != 4 {
		t.Fatalf("default instance concurrency: %+v", concurrency)
	}

	if code, out = c.do(http.MethodPatch, "/api/instances/main", map[string]any{
		"instanceConcurrency": map[string]any{"enabled": true, "max": 6},
	}, true); code != http.StatusOK {
		t.Fatalf("patch instance concurrency: %d %+v", code, out)
	}
	code, out = c.do(http.MethodGet, "/api/instances", nil, false)
	concurrency = out["instances"].([]any)[0].(map[string]any)["instanceConcurrency"].(map[string]any)
	if concurrency["enabled"] != true || concurrency["max"].(float64) != 6 {
		t.Fatalf("updated instance concurrency: %+v", concurrency)
	}

	// Out-of-range must be rejected, not silently stored.
	if code, _ = c.do(http.MethodPatch, "/api/instances/main", map[string]any{
		"instanceConcurrency": map[string]any{"enabled": true, "max": 9},
	}, true); code != http.StatusBadRequest {
		t.Fatalf("instance concurrency 9 must be 400, got %d", code)
	}
	if code, _ = c.do(http.MethodPatch, "/api/instances/main", map[string]any{
		"instanceConcurrency": map[string]any{"enabled": true, "max": 0},
	}, true); code != http.StatusBadRequest {
		t.Fatalf("instance concurrency 0 must be 400, got %d", code)
	}
	if code, out = c.do(http.MethodPatch, "/api/instances/main", map[string]any{
		"instanceConcurrency": map[string]any{"enabled": false, "max": 0},
	}, true); code != http.StatusOK {
		t.Fatalf("disable instance concurrency: %d %+v", code, out)
	}
	code, out = c.do(http.MethodGet, "/api/instances", nil, false)
	concurrency = out["instances"].([]any)[0].(map[string]any)["instanceConcurrency"].(map[string]any)
	if concurrency["enabled"] != false {
		t.Fatalf("disabled instance concurrency: %+v", concurrency)
	}
}

func TestPermissionGroupDeleteRebindsMCP(t *testing.T) {
	_, c, _ := newPermissionStub(t)
	created := createMCPGroup(t, c, "Temporary")
	vipID := created["id"].(string)
	if code, out := c.do(http.MethodPost, "/api/settings/mcp", map[string]any{"permissionGroupId": vipID}, true); code != http.StatusOK {
		t.Fatalf("bind mcp: %d %+v", code, out)
	}
	// Force delete because MCP is bound; MCP must fall back to default.
	code, out := c.do(http.MethodDelete, "/api/permissions/groups/"+vipID+"?force=true", nil, true)
	if code != http.StatusOK {
		t.Fatalf("delete mcp-bound group: %d %+v", code, out)
	}
	bindings := out["bindings"].(map[string]any)
	if bindings["mcpPermissionGroupId"] != "mcp-default" {
		t.Fatalf("MCP binding after delete: %+v", bindings)
	}
	if _, ok := bindings["serverCounts"].(map[string]any)[vipID]; ok {
		t.Fatalf("deleted group still in bindings: %+v", bindings)
	}
}
