package manager

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"obrt/internal/obs"
	"obrt/internal/ui"
)

func writeSplitInstance(t *testing.T, root, id string, obj map[string]any) string {
	t.Helper()
	file := filepath.Join(root, "config", "instances", id, "instance.json")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	raw, err := json.MarshalIndent(obj, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	// The split layout keeps the global config beside instances/ but without a
	// legacy top-level instances array.
	obrt := filepath.Join(root, "config", "obrt.json")
	if _, err := os.Stat(obrt); os.IsNotExist(err) {
		if err := os.WriteFile(obrt, []byte(`{"webui":{"enabled":true}}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return file
}

func splitManager(t *testing.T, root string) *Manager {
	t.Helper()
	m := New(obs.New(obs.Warn, 50, nil), root, "test")
	m.configPath = filepath.Join(root, "config", "obrt.json")
	return m
}

func loadSplitQQ(t *testing.T, m *Manager, root, id string) Config {
	t.Helper()
	cfg := testConfig(id, freePort(t), freePort(t), filepath.Join(root, "data", id+".db"))
	cfg.Source = SourceConfig{Kind: "fake", AutoInject: true, ProfileDir: `C:\prof\a`}
	cfg.UIN = 100001
	cfg.Nickname = "alpha"
	if errs := m.Load(context.Background(), []Config{cfg}); len(errs) > 0 {
		t.Fatalf("load: %v", errs)
	}
	t.Cleanup(func() { m.StopAll(context.Background()) })
	return cfg
}

func splitInstanceMap(t *testing.T, file string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatal(err)
	}
	return obj
}

func TestUpdateInstancePersistsAutoInjectInSplitConfig(t *testing.T) {
	root := testRoot(t)
	const id = "qq-100001"
	file := writeSplitInstance(t, root, id, map[string]any{
		"id":       id,
		"enabled":  true,
		"identity": map[string]any{"uin": 100001, "nickname": "alpha"},
		"source": map[string]any{
			"kind": "fake", "autoInject": true, "profileDir": `C:\prof\a`,
		},
		"onebot": map[string]any{
			"http": map[string]any{"enabled": true, "host": "127.0.0.1", "port": 0, "path": "/"},
			"ws":   map[string]any{"enabled": true, "host": "127.0.0.1", "port": 0, "path": "/", "role": "Universal"},
		},
		"store": map[string]any{"path": filepath.Join(root, "data", id+".db")},
		// Unknown fields must survive a panel write.
		"custom": map[string]any{"keep": true},
	})
	m := splitManager(t, root)
	loadSplitQQ(t, m, root, id)

	views := m.Instances()
	if len(views) != 1 {
		t.Fatalf("want 1 instance, got %d", len(views))
	}
	if views[0].ProfileDir != `C:\prof\a` || !views[0].AutoInject {
		t.Fatalf("view profileDir/autoInject = %q/%v", views[0].ProfileDir, views[0].AutoInject)
	}

	disable := false
	if err := m.UpdateInstance(id, ui.InstancePatch{Enabled: &disable, AutoInject: &disable}); err != nil {
		t.Fatalf("disable: %v", err)
	}
	obj := splitInstanceMap(t, file)
	if obj["enabled"] != false {
		t.Fatalf("persisted enabled = %v", obj["enabled"])
	}
	src := obj["source"].(map[string]any)
	if src["autoInject"] != false {
		t.Fatalf("persisted autoInject = %v", src["autoInject"])
	}
	if src["profileDir"] != `C:\prof\a` {
		t.Fatalf("profileDir lost: %v", src["profileDir"])
	}
	if obj["custom"] == nil {
		t.Fatal("unrelated instance fields were dropped")
	}
	views = m.Instances()
	if views[0].Enabled || views[0].AutoInject || views[0].Online {
		t.Fatalf("view after disable = %+v", views[0])
	}

	enable := true
	if err := m.UpdateInstance(id, ui.InstancePatch{Enabled: &enable, AutoInject: &enable}); err != nil {
		t.Fatalf("enable: %v", err)
	}
	obj = splitInstanceMap(t, file)
	if obj["enabled"] != true || obj["source"].(map[string]any)["autoInject"] != true {
		t.Fatalf("persisted after enable = %+v", obj)
	}
	views = m.Instances()
	if !views[0].Enabled || !views[0].AutoInject {
		t.Fatalf("view after enable = %+v", views[0])
	}
}

func TestServerInstanceBindingPersistsInSplitConfig(t *testing.T) {
	root := testRoot(t)
	const id = "qq-100001"
	file := writeSplitInstance(t, root, id, map[string]any{
		"id":       id,
		"enabled":  true,
		"identity": map[string]any{"uin": 100001, "nickname": "alpha"},
		"source": map[string]any{
			"kind": "fake", "autoInject": true, "profileDir": `C:\prof\a`,
		},
		"onebot": map[string]any{
			"http": map[string]any{"enabled": true, "host": "127.0.0.1", "port": 0, "path": "/"},
			"ws":   map[string]any{"enabled": true, "host": "127.0.0.1", "port": 0, "path": "/", "role": "Universal"},
		},
		"store": map[string]any{"path": filepath.Join(root, "data", id+".db")},
	})
	m := splitManager(t, root)
	loadSplitQQ(t, m, root, id)

	spec := ui.ServerSpec{
		Kind: "http", Name: "bound", Host: "127.0.0.1", Port: freePort(t), Path: "/",
		Enabled: false, InstanceID: "qq-200002", PermissionGroupID: "default",
	}
	if err := m.CreateServer(id, spec); err != nil {
		t.Fatalf("create server: %v", err)
	}
	obj := splitInstanceMap(t, file)
	onebot := obj["onebot"].(map[string]any)
	servers := onebot["servers"].([]any)
	if len(servers) != 1 {
		t.Fatalf("persisted servers = %v", servers)
	}
	first := servers[0].(map[string]any)
	if first["instanceId"] != "qq-100001" {
		t.Fatalf("persisted instanceId = %v, want owning instance", first["instanceId"])
	}
	// Pre-existing source fields must survive the server list rewrite.
	if obj["source"].(map[string]any)["profileDir"] != `C:\prof\a` {
		t.Fatalf("source lost after server persist: %v", obj["source"])
	}

	views, err := m.Servers(id)
	if err != nil || len(views) == 0 {
		t.Fatalf("servers view: %v %v", views, err)
	}
	bound := views[0]
	for _, v := range views {
		if v.ID == "srv-1" {
			bound = v
		}
	}
	if bound.InstanceID != "qq-100001" {
		t.Fatalf("bound servers view instanceId = %q, want owning instance", bound.InstanceID)
	}

	// A cross-instance request cannot detach the server from its owner.
	spec.InstanceID = "qq-200002"
	spec.ID = bound.ID
	if err := m.UpdateServer(id, spec.ID, spec); err != nil {
		t.Fatalf("update server: %v", err)
	}
	obj = splitInstanceMap(t, file)
	servers = obj["onebot"].(map[string]any)["servers"].([]any)
	first = servers[0].(map[string]any)
	if first["instanceId"] != "qq-100001" {
		t.Fatalf("persisted instanceId after update = %v, want owning instance", first["instanceId"])
	}
	views, _ = m.Servers(id)
	for _, v := range views {
		if v.ID == bound.ID && v.InstanceID != "qq-100001" {
			t.Fatalf("servers view after update = %+v", v)
		}
	}
}
