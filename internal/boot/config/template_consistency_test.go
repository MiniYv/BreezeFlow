package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestConfigTemplatesMatchDefaults guards the project-wide template invariant:
// every shipped config template keeps OneBot listeners disabled with empty
// ports and carries the same Qzone defaults as defaultInstance().
func TestConfigTemplatesMatchDefaults(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	files := []struct {
		path string
		subs map[string]string
	}{
		{filepath.Join(root, "obrt.example.json"), nil},
		{filepath.Join(root, "docker", "obrt.json.template"), map[string]string{
			"${DATA_DIR}":    "/opt/breezeflow/data",
			"${WEBUI_HOST}":  "0.0.0.0",
			"${WEBUI_PORT}":  "9420",
			"${LOG_LEVEL}":   "info",
		}},
	}
	want := defaultInstance()
	normalizeInstance(&want, 0)
	for _, f := range files {
		raw, err := os.ReadFile(f.path)
		if err != nil {
			t.Fatalf("read %s: %v", f.path, err)
		}
		s := string(raw)
		for k, v := range f.subs {
			s = strings.ReplaceAll(s, k, v)
		}
		var probe struct {
			Version   string           `json:"version"`
			DataDir   string           `json:"dataDir"`
			WebUI     WebUIConfig      `json:"webui"`
			Log       LogConfig        `json:"log"`
			Instances []InstanceConfig `json:"instances"`
		}
		if err := json.Unmarshal([]byte(s), &probe); err != nil {
			t.Fatalf("parse %s: %v", f.path, err)
		}
		if probe.DataDir == "" || probe.WebUI.Port == 0 {
			t.Fatalf("%s: incomplete top-level config", f.path)
		}
		if len(probe.Instances) != 1 {
			t.Fatalf("%s: instances=%d, want 1", f.path, len(probe.Instances))
		}
		inst := probe.Instances[0]
		if inst.OneBot.HTTP.Enabled || inst.OneBot.HTTP.Port != 0 ||
			inst.OneBot.WS.Enabled || inst.OneBot.WS.Port != 0 {
			t.Fatalf("%s: OneBot must be disabled with empty ports: %+v", f.path, inst.OneBot)
		}
		if inst.Qzone != want.Qzone {
			t.Fatalf("%s: qzone=%+v, want %+v", f.path, inst.Qzone, want.Qzone)
		}
		if inst.OneBot.MessageFormat != want.OneBot.MessageFormat ||
			inst.OneBot.ReportSelfMessage != want.OneBot.ReportSelfMessage ||
			inst.OneBot.CommandTimeoutMs != want.OneBot.CommandTimeoutMs {
			t.Fatalf("%s: onebot defaults diverge from defaultInstance", f.path)
		}
	}
}

func TestApplyEnvWebUI(t *testing.T) {
	t.Setenv("OBRT_WEBUI_HOST", "0.0.0.0")
	t.Setenv("OBRT_WEBUI_TOKEN", "Docker-Env!42")
	c := Default()
	applyEnv(c)
	if c.WebUI.Host != "0.0.0.0" || c.WebUI.Token != "Docker-Env!42" {
		t.Fatalf("webui env override = %+v", c.WebUI)
	}
}
