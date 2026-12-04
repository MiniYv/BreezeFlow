package manager

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"obrt/internal/obs"
	"obrt/internal/ui"
)

func TestInstanceCRUDPersistsToConfiguredPathAndPreservesOtherFields(t *testing.T) {
	root := testRoot(t)
	configPath := filepath.Join(root, "custom-config.json")
	initial := map[string]any{
		"webui": map[string]any{"port": 9420},
		"instances": []any{map[string]any{
			"id": "keep", "enabled": false,
			"qzone":    map[string]any{"enabled": true},
			"source":   map[string]any{"kind": "tcp", "addr": "127.0.0.1:6700"},
			"identity": map[string]any{"uin": 0},
			"onebot":   map[string]any{"http": map[string]any{"enabled": false}, "ws": map[string]any{"enabled": false}},
		}},
	}
	data, _ := json.Marshal(initial)
	if err := os.WriteFile(configPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	m := New(obs.New(obs.Warn, 20, nil), root, "test")
	m.configPath = configPath

	spec := ui.InstanceSpec{ID: "new", Enabled: false, Source: "tcp", HTTPPort: 3100, WSPort: 3101, MessageFormat: "array", ReportSelf: true}
	if err := m.CreateInstance(spec); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	var saved map[string]any
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	instances := saved["instances"].([]any)
	if len(instances) != 2 {
		t.Fatalf("want 2 persisted instances, got %d", len(instances))
	}
	qzone := instances[0].(map[string]any)["qzone"].(map[string]any)
	if qzone["enabled"] != true {
		t.Fatal("unrelated qzone config was lost")
	}

	port := 3200
	if err := m.UpdateInstance("new", ui.InstancePatch{HTTPPort: &port}); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(configPath)
	_ = json.Unmarshal(raw, &saved)
	instances = saved["instances"].([]any)
	var newCfg map[string]any
	for _, item := range instances {
		obj := item.(map[string]any)
		if obj["id"] == "new" {
			newCfg = obj
		}
	}
	if newCfg == nil {
		t.Fatal("updated instance missing")
	}
	onebot := newCfg["onebot"].(map[string]any)
	httpCfg := onebot["http"].(map[string]any)
	if int(httpCfg["port"].(float64)) != port {
		t.Fatalf("persisted HTTP port=%v", httpCfg["port"])
	}

	if err := m.DeleteInstance("new"); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(configPath)
	_ = json.Unmarshal(raw, &saved)
	if got := len(saved["instances"].([]any)); got != 1 {
		t.Fatalf("delete left %d entries", got)
	}
}
