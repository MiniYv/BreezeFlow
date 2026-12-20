package manager

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"obrt/internal/manager/permission"
	"obrt/internal/model"
	"obrt/internal/ui"
)

func retcodeOf(t *testing.T, res map[string]any) int {
	t.Helper()
	switch v := res["retcode"].(type) {
	case int:
		return v
	case float64:
		return int(v)
	}
	t.Fatalf("unexpected retcode type: %T %v", res["retcode"], res["retcode"])
	return 0
}

func TestManagerPermissionAPIAndEnforcement(t *testing.T) {
	m, _ := newManager(t)
	dir := testRoot(t)
	cfgDir := filepath.Join(dir, "config")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	cfgPath := filepath.Join(cfgDir, "obrt.json")
	if err := os.WriteFile(cfgPath, []byte(`{"webui":{"enabled":true},"instances":[]}`), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	m.SetConfigPath(cfgPath)

	groups := m.PermissionGroups()
	if len(groups) == 0 || groups[0].ID != permission.DefaultGroupID {
		t.Fatalf("default group missing: %+v", groups)
	}
	def := groups[0]
	for _, a := range model.LockedActions() {
		ap, ok := def.Actions[a]
		if !ok || !ap.Enabled || ap.LimitEnabled {
			t.Fatalf("locked action %s not enabled/unlimited: %+v", a, ap)
		}
	}
	if err := m.DeletePermissionGroup(permission.DefaultGroupID, true); !errors.Is(err, permission.ErrDefaultGroup) {
		t.Fatalf("default delete err=%v", err)
	}

	created, err := m.CreatePermissionGroup("ops", "desc")
	if err != nil {
		t.Fatalf("create group: %v", err)
	}
	g, ok := m.PermissionGroup(created.ID)
	if !ok {
		t.Fatal("created group not found")
	}
	for name, ap := range g.Actions {
		if model.IsLockedAction(name) {
			continue
		}
		ap.Enabled = false
		ap.LimitEnabled = false
		g.Actions[name] = ap
	}
	g.DefaultConcurrency = model.ConcurrencyLimit{Enabled: false}
	if _, err := m.UpdatePermissionGroup(created.ID, g); err != nil {
		t.Fatalf("update group: %v", err)
	}

	cfg := Config{
		ID: "i1", Enabled: false, Source: SourceConfig{Kind: "fake"},
		StorePath: filepath.Join(dir, "i1.db"), AppVersion: "test",
	}
	if errs := m.Load(context.Background(), []Config{cfg}); len(errs) > 0 {
		t.Fatalf("load instance: %v", errs)
	}
	actions, err := m.PermissionActions()
	if err != nil || len(actions) == 0 {
		t.Fatalf("permission actions=%d err=%v", len(actions), err)
	}
	foundSend := false
	for _, a := range actions {
		if a.Name == "send_group_msg" {
			foundSend = true
			if a.Locked {
				t.Fatal("send_group_msg must not be locked")
			}
		}
		if model.IsLockedAction(a.Name) && !a.Locked {
			t.Fatalf("locked action metadata missing for %s", a.Name)
		}
	}
	if !foundSend {
		t.Fatal("send_group_msg missing from action catalog")
	}

	if err := m.CreateServer("i1", ui.ServerSpec{
		ID: "s1", Kind: "http", Enabled: false, PermissionGroupID: created.ID,
	}); err != nil {
		t.Fatalf("create server: %v", err)
	}
	bindings := m.PermissionBindings()
	if bindings.ServerCounts[created.ID] != 1 {
		t.Fatalf("server binding not counted: %+v", bindings.ServerCounts)
	}
	if err := m.CreateServer("i1", ui.ServerSpec{
		ID: "bad", Kind: "http", Enabled: false, PermissionGroupID: "no-such-group",
	}); err == nil {
		t.Fatal("server bound to missing group was accepted")
	}
	if err := m.CreateServer("i1", ui.ServerSpec{
		ID: "bad2", Kind: "http", Enabled: false,
		RateLimit: &model.RateLimitOverride{Enabled: true, Count: 61, Window: "1m"},
	}); err == nil {
		t.Fatal("server with invalid rate override was accepted")
	}

	raw := []byte(`{"action":"send_group_msg","params":{"group_id":1,"message":"hi"}}`)
	p := model.Principal{Protocol: "onebot", InstanceID: "i1", EndpointID: "s1", PermissionGroupID: created.ID}
	ctx := model.WithPrincipal(context.Background(), p)
	res, err := m.ExecuteAction(ctx, "i1", raw)
	if err != nil {
		t.Fatalf("execute denied action: %v", err)
	}
	if code := retcodeOf(t, res); code != permission.RetPermissionDenied {
		t.Fatalf("disabled action retcode=%d want %d res=%v", code, permission.RetPermissionDenied, res)
	}
	// Locked actions stay available to external endpoints.
	res, err = m.ExecuteAction(ctx, "i1", []byte(`{"action":"get_status"}`))
	if err != nil {
		t.Fatalf("execute locked action: %v", err)
	}
	if code := retcodeOf(t, res); code != 0 {
		t.Fatalf("locked action retcode=%d res=%v", code, res)
	}
	// Panel/admin path without a principal is not restricted by the group.
	res, err = m.ExecuteAction(context.Background(), "i1", raw)
	if err != nil {
		t.Fatalf("execute admin action: %v", err)
	}
	if code := retcodeOf(t, res); code == permission.RetPermissionDenied {
		t.Fatalf("admin action denied by external group: %v", res)
	}

	// Hot update: enabling the action takes effect on the next request.
	g, _ = m.PermissionGroup(created.ID)
	ap := g.Actions["send_group_msg"]
	ap.Enabled = true
	ap.LimitEnabled = false
	g.Actions["send_group_msg"] = ap
	if _, err := m.UpdatePermissionGroup(created.ID, g); err != nil {
		t.Fatalf("hot enable: %v", err)
	}
	res, err = m.ExecuteAction(ctx, "i1", raw)
	if err != nil {
		t.Fatalf("execute enabled action: %v", err)
	}
	if code := retcodeOf(t, res); code == permission.RetPermissionDenied {
		t.Fatalf("hot enable did not apply: %v", res)
	}

	// Bound group deletion is protected unless forced.
	if err := m.DeletePermissionGroup(created.ID, false); !errors.Is(err, permission.ErrGroupInUse) {
		t.Fatalf("bound delete err=%v", err)
	}
	if err := m.DeletePermissionGroup(created.ID, true); err != nil {
		t.Fatalf("force delete: %v", err)
	}
	if count := m.PermissionBindings().ServerCounts[created.ID]; count != 0 {
		t.Fatalf("deleted group still reported as bound: %d", count)
	}
	if count := m.PermissionBindings().ServerCounts[permission.DefaultGroupID]; count != 1 {
		t.Fatalf("server was not rebound to default after force delete: %+v", m.PermissionBindings().ServerCounts)
	}
	views, err := m.Servers("i1")
	if err != nil {
		t.Fatalf("list servers: %v", err)
	}
	rebound := false
	for _, v := range views {
		if v.ID == "s1" {
			rebound = v.PermissionGroupID == permission.DefaultGroupID
		}
	}
	if !rebound {
		t.Fatalf("server spec still points at deleted group: %+v", views)
	}
	// The rebound endpoint now follows the default group (which enables send).
	res, err = m.ExecuteAction(model.WithPrincipal(context.Background(), model.Principal{
		Protocol: "onebot", InstanceID: "i1", EndpointID: "s1", PermissionGroupID: permission.DefaultGroupID,
	}), "i1", raw)
	if err != nil {
		t.Fatalf("execute after rebind: %v", err)
	}
	if code := retcodeOf(t, res); code == permission.RetPermissionDenied {
		t.Fatalf("rebound server still denied by dead group: %v", res)
	}
	if err := m.DeleteServer("i1", "s1"); err != nil {
		t.Fatalf("delete server: %v", err)
	}

	// MCP binding is stored and persisted to obrt.json.
	mcpGroup, err := m.CreatePermissionGroupFor(model.GroupProtocolMCP, "mcp", "")
	if err != nil {
		t.Fatalf("create mcp group: %v", err)
	}
	if err := m.SetMCPPermissionGroup(mcpGroup.ID); err != nil {
		t.Fatalf("set mcp group: %v", err)
	}
	if got := m.PermissionBindings().MCPPermissionGroupID; got != mcpGroup.ID {
		t.Fatalf("mcp binding=%q want %q", got, mcpGroup.ID)
	}
	rawCfg, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	var cfgMap map[string]any
	if err := json.Unmarshal(rawCfg, &cfgMap); err != nil {
		t.Fatalf("parse config: %v", err)
	}
	webui, _ := cfgMap["webui"].(map[string]any)
	if webui == nil || webui["mcpPermissionGroupId"] != mcpGroup.ID {
		t.Fatalf("mcp binding not persisted: %v", cfgMap["webui"])
	}
	if err := m.SetMCPPermissionGroup("no-such-group"); !errors.Is(err, permission.ErrGroupNotFound) {
		t.Fatalf("missing mcp group err=%v", err)
	}
	// Force-deleting the MCP group rebinds MCP back to default.
	if err := m.DeletePermissionGroup(mcpGroup.ID, true); err != nil {
		t.Fatalf("force delete mcp group: %v", err)
	}
	if got := m.PermissionBindings().MCPPermissionGroupID; got != model.MCPDefaultGroupID {
		t.Fatalf("mcp binding after force delete=%q want mcp-default", got)
	}
}

func TestForceDeleteRebindsPrimaryHTTPAndWS(t *testing.T) {
	dir := testRoot(t)
	cfgDir := filepath.Join(dir, "config")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	cfgPath := filepath.Join(cfgDir, "obrt.json")
	if err := os.WriteFile(cfgPath, []byte(`{"webui":{"enabled":true},"instances":[]}`), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	m, _ := newManager(t)
	m.SetConfigPath(cfgPath)

	group, err := m.CreatePermissionGroup("primary", "")
	if err != nil {
		t.Fatalf("create group: %v", err)
	}
	// The config file must already describe the instance, otherwise there is no
	// stored onebot block to rewrite when the group is deleted.
	fileCfg := map[string]any{
		"webui": map[string]any{"enabled": true},
		"instances": []any{map[string]any{
			"id": "i2", "enabled": false,
			"source": map[string]any{"kind": "fake"},
			"onebot": map[string]any{
				"http": map[string]any{
					"enabled": true, "host": "127.0.0.1", "port": 0, "path": "/",
					"permissionGroupId": group.ID,
				},
				"ws": map[string]any{
					"enabled": true, "host": "127.0.0.1", "port": 0, "path": "/", "role": "Universal",
					"permissionGroupId": group.ID,
				},
				"servers": []any{},
			},
		}},
	}
	rawCfg, err := json.Marshal(fileCfg)
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	if err := os.WriteFile(cfgPath, rawCfg, 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	cfg := Config{
		ID: "i2", Enabled: false, Source: SourceConfig{Kind: "fake"},
		StorePath: filepath.Join(dir, "i2.db"), AppVersion: "test",
		HTTP: HTTPConfig{Enabled: true, Host: "127.0.0.1", Path: "/", PermissionGroupID: group.ID},
		WS:   WSConfig{Enabled: true, Host: "127.0.0.1", Path: "/", Role: "Universal", PermissionGroupID: group.ID},
	}
	if errs := m.Load(context.Background(), []Config{cfg}); len(errs) > 0 {
		t.Fatalf("load instance: %v", errs)
	}
	if err := m.DeletePermissionGroup(group.ID, true); err != nil {
		t.Fatalf("force delete: %v", err)
	}

	inst, err := m.lookup("i2")
	if err != nil {
		t.Fatalf("lookup: %v", err)
	}
	inst.mu.RLock()
	httpGroup, wsGroup := inst.cfg.HTTP.PermissionGroupID, inst.cfg.WS.PermissionGroupID
	inst.mu.RUnlock()
	if httpGroup != permission.DefaultGroupID || wsGroup != permission.DefaultGroupID {
		t.Fatalf("primary slots still bound to the deleted group: http=%q ws=%q", httpGroup, wsGroup)
	}
	// The live adapters must follow, or requests keep using the dead group until
	// the process restarts.
	if inst.http == nil || inst.http.PermissionGroup() != permission.DefaultGroupID {
		t.Fatalf("live http endpoint not rebound: %v", inst.http)
	}
	if inst.ws == nil || inst.ws.PermissionGroup() != permission.DefaultGroupID {
		t.Fatalf("live ws endpoint not rebound: %v", inst.ws)
	}

	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	var saved map[string]any
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatalf("parse config: %v", err)
	}
	instances, _ := saved["instances"].([]any)
	if len(instances) != 1 {
		t.Fatalf("unexpected instances: %v", saved["instances"])
	}
	onebot, _ := instances[0].(map[string]any)["onebot"].(map[string]any)
	for _, key := range []string{"http", "ws"} {
		slot, _ := onebot[key].(map[string]any)
		if slot == nil || slot["permissionGroupId"] != permission.DefaultGroupID {
			t.Fatalf("persisted onebot.%s not rebound: %v", key, onebot[key])
		}
	}
	if counts := m.PermissionBindings().ServerCounts; counts[group.ID] != 0 {
		t.Fatalf("deleted group still counted as bound: %v", counts)
	}
}

func TestInstanceConcurrencyHelpers(t *testing.T) {
	if got := instanceConcurrencyOf(nil); !got.Enabled || got.Max != 4 {
		t.Fatalf("default instance concurrency=%+v", got)
	}
	disabled := model.ConcurrencyLimit{Enabled: false}
	if got := instanceConcurrencyOf(&disabled); got.Enabled {
		t.Fatalf("disabled instance concurrency=%+v", got)
	}
	tooHigh := model.ConcurrencyLimit{Enabled: true, Max: 9}
	if got := instanceConcurrencyOf(&tooHigh); !got.Enabled || got.Max != 4 {
		t.Fatalf("invalid instance concurrency should fall back to 4: %+v", got)
	}
	valid := model.ConcurrencyLimit{Enabled: true, Max: 2}
	if got := instanceConcurrencyView(&valid); !got.Enabled || got.Max != 2 {
		t.Fatalf("valid view=%+v", got)
	}
	if got := instanceConcurrencyView(&tooHigh); !got.Enabled || got.Max != 4 {
		t.Fatalf("invalid view should report default: %+v", got)
	}
	if err := permission.ValidateInstanceConcurrency(tooHigh); err == nil {
		t.Fatal("instance concurrency 9 must be rejected")
	}
	if err := permission.ValidateInstanceConcurrency(valid); err != nil {
		t.Fatalf("instance concurrency 2 rejected: %v", err)
	}
	zero := model.ConcurrencyLimit{Enabled: true, Max: 0}
	if err := permission.ValidateInstanceConcurrency(zero); err == nil {
		t.Fatal("enabled instance concurrency 0 must be rejected")
	}
}
