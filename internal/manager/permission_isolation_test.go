package manager

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"obrt/internal/manager/permission"
	"obrt/internal/model"
	"obrt/internal/ui"
)

// TestPerAccountPermissionGroupIsolation proves each account's onebot endpoints
// bind an independent, reusable permission group. Groups A and B share the same
// action catalog but flip send_group_msg differently, so one account is denied
// while the other is allowed.
func TestPerAccountPermissionGroupIsolation(t *testing.T) {
	m, _ := newManager(t)
	dir := testRoot(t)

	load := func(id, group string) {
		cfg := Config{
			ID: id, Enabled: false, Source: SourceConfig{Kind: "fake"},
			StorePath: filepath.Join(dir, id+".db"), AppVersion: "test",
			HTTP: HTTPConfig{Enabled: true, Host: "127.0.0.1", Path: "/", PermissionGroupID: group},
			WS:   WSConfig{Enabled: true, Host: "127.0.0.1", Path: "/", Role: "Universal", PermissionGroupID: group},
		}
		if errs := m.Load(context.Background(), []Config{cfg}); len(errs) > 0 {
			t.Fatalf("load %s: %v", id, errs)
		}
	}

	// Loading an instance first seeds the default group with the live action
	// catalog; a group created before any instance exists would clone an empty
	// default and reject every ordinary action.
	load("qq-999999", "")

	grpA, err := m.CreatePermissionGroup("grp-a", "")
	if err != nil {
		t.Fatalf("create grp-a: %v", err)
	}
	grpB, err := m.CreatePermissionGroup("grp-b", "")
	if err != nil {
		t.Fatalf("create grp-b: %v", err)
	}

	// Disable send_group_msg in grp-a only; grp-b keeps the default enable-all.
	g, ok := m.PermissionGroup(grpA.ID)
	if !ok {
		t.Fatal("grp-a not found")
	}
	for name, ap := range g.Actions {
		if model.IsLockedAction(name) || name != "send_group_msg" {
			continue
		}
		ap.Enabled = false
		ap.LimitEnabled = false
		g.Actions[name] = ap
	}
	if _, err := m.UpdatePermissionGroup(grpA.ID, g); err != nil {
		t.Fatalf("update grp-a: %v", err)
	}

	load("qq-100001", grpA.ID)
	load("qq-200002", grpB.ID)

	raw := []byte(`{"action":"send_group_msg","params":{"group_id":1,"message":"hi"}}`)
	exec := func(id string) int {
		p := model.Principal{Protocol: "onebot", InstanceID: id, EndpointID: "http"}
		res, err := m.ExecuteAction(model.WithPrincipal(context.Background(), p), id, raw)
		if err != nil {
			t.Fatalf("execute %s: %v", id, err)
		}
		return retcodeOf(t, res)
	}

	if code := exec("qq-100001"); code != permission.RetPermissionDenied {
		t.Fatalf("grp-a must deny send_group_msg, retcode=%d", code)
	}
	if code := exec("qq-200002"); code == permission.RetPermissionDenied {
		t.Fatalf("grp-b must allow send_group_msg, retcode=%d", code)
	}
	if code := exec("qq-999999"); code == permission.RetPermissionDenied {
		t.Fatalf("default group must allow send_group_msg, retcode=%d", code)
	}
}

// TestUpdateInstanceRebindsPermissionGroup covers the per-account group edit
// path: changing a group is validated and takes effect without cross-talk.
func TestUpdateInstanceRebindsPermissionGroup(t *testing.T) {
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

	grpA, err := m.CreatePermissionGroup("grp-a", "")
	if err != nil {
		t.Fatalf("create grp-a: %v", err)
	}
	cfg := Config{
		ID: "qq-100001", Enabled: false, Source: SourceConfig{Kind: "fake"},
		StorePath: filepath.Join(dir, "qq-100001.db"), AppVersion: "test",
		HTTP: HTTPConfig{Enabled: true, Host: "127.0.0.1", Path: "/"},
		WS:   WSConfig{Enabled: true, Host: "127.0.0.1", Path: "/", Role: "Universal"},
	}
	if errs := m.Load(context.Background(), []Config{cfg}); len(errs) > 0 {
		t.Fatalf("load: %v", errs)
	}

	// A group from the MCP unit must be rejected for a OneBot endpoint.
	if err := m.UpdateInstance("qq-100001", ui.InstancePatch{HTTPPermissionGroupID: strPtr(model.MCPDefaultGroupID)}); err == nil {
		t.Fatal("binding an MCP group to a onebot endpoint must be rejected")
	}

	// A valid OneBot group binds.
	if err := m.UpdateInstance("qq-100001", ui.InstancePatch{HTTPPermissionGroupID: strPtr(grpA.ID)}); err != nil {
		t.Fatalf("bind onebot group: %v", err)
	}
	inst, err := m.lookup("qq-100001")
	if err != nil {
		t.Fatalf("lookup: %v", err)
	}
	inst.mu.RLock()
	got := inst.cfg.HTTP.PermissionGroupID
	inst.mu.RUnlock()
	if got != grpA.ID {
		t.Fatalf("http group = %q, want %q", got, grpA.ID)
	}
}

func strPtr(s string) *string { return &s }
