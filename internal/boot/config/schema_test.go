package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"obrt/internal/model"
)

func TestDefaultFileConfig(t *testing.T) {
	c := Default()
	if !c.WebUI.Enabled || !c.WebUI.MCPEnabled {
		t.Fatalf("webui defaults = %+v", c.WebUI)
	}
	if c.WebUI.Host != "127.0.0.1" || c.WebUI.Port != 9420 {
		t.Fatalf("webui bind = %s:%d", c.WebUI.Host, c.WebUI.Port)
	}
	if c.WebUI.OpenBrowser {
		t.Fatal("default must not open a browser")
	}
	if c.WebUI.MCPPermissionGroupID != model.MCPDefaultGroupID {
		t.Fatalf("mcp group = %q", c.WebUI.MCPPermissionGroupID)
	}
	if c.WebUI.MCPToken != "" {
		t.Fatalf("default mcpToken = %q, want empty until the operator generates one", c.WebUI.MCPToken)
	}
	if c.Log.Level != "info" || c.Log.RingSize != 2000 {
		t.Fatalf("log defaults = %+v", c.Log)
	}
	if c.DataDir != "data" {
		t.Fatalf("dataDir = %q", c.DataDir)
	}
	if len(c.Instances) != 1 {
		t.Fatalf("instances = %d", len(c.Instances))
	}
	inst := c.Instances[0]
	if inst.ID != "qq" || !inst.Enabled {
		t.Fatalf("default instance = %+v", inst)
	}
	if !inst.OneBot.HTTP.Enabled || !inst.OneBot.WS.Enabled || !inst.OneBot.ReportSelfMessage {
		t.Fatalf("default onebot endpoints = %+v", inst.OneBot)
	}
	if inst.OneBot.HTTP.AccessToken != "" || inst.OneBot.WS.AccessToken != "" {
		t.Fatalf("default onebot tokens must stay empty: http=%q ws=%q",
			inst.OneBot.HTTP.AccessToken, inst.OneBot.WS.AccessToken)
	}
	if !inst.Qzone.Enabled {
		t.Fatalf("qzone must default enabled: %+v", inst.Qzone)
	}
	if !inst.InstanceConcurrency.Enabled || inst.InstanceConcurrency.Max != model.DefaultInstanceConcurrency {
		t.Fatalf("instance concurrency = %+v", inst.InstanceConcurrency)
	}
	switch runtime.GOOS {
	case "linux":
		want := SourceConfig{
			Kind: "qq", InjectMode: "auto", ProcessName: "QQ",
			DLLPath: "bin/breeze-linux-" + runtime.GOARCH + ".so", PipeName: "breezeflow24",
			AutoInject: true, MaxFrameBytes: 1 << 20,
		}
		if inst.Source != want {
			t.Fatalf("linux default source = %+v, want %+v", inst.Source, want)
		}
	case "windows":
		want := SourceConfig{
			Kind: "qq", InjectMode: "auto", ProcessName: "QQ.exe",
			DLLPath: `bin\winmm.dll`, PipeName: "breezeflow24",
			AutoInject: false, MaxFrameBytes: 1 << 20,
		}
		if inst.Source != want {
			t.Fatalf("windows default source = %+v, want %+v", inst.Source, want)
		}
	default:
		if inst.Source.Kind == "" || inst.Source.MaxFrameBytes != 1<<20 {
			t.Fatalf("default source = %+v", inst.Source)
		}
	}
	if inst.Qzone.RequestTimeoutMs != 15000 || inst.Qzone.CredentialTtlSec != 300 || inst.Qzone.PollIntervalSec != 60 {
		t.Fatalf("qzone defaults = %+v", inst.Qzone)
	}
	if err := c.Validate(); err != nil {
		t.Fatalf("default config invalid: %v", err)
	}
}

const legacyObrtJSON = `{
  "version": "0.4.0",
  "dataDir": "data",
  "customTop": {"keep": true},
  "webui": {
    "enabled": true,
    "host": "127.0.0.1",
    "port": 9420,
    "openBrowser": false,
    "token": "",
    "mcpEnabled": true,
    "mcpToken": "legacy-mcp-token"
  },
  "log": {"level": "info", "ringSize": 2000},
  "instances": [
    {
      "id": "qq",
      "enabled": true,
      "identity": {"uin": 123, "nickname": "tester"},
      "source": {"kind": "tcp", "addr": "127.0.0.1:6700", "maxFrameBytes": 1048576},
      "qzone": {},
      "onebot": {
        "messageFormat": "array",
        "reportSelfMessage": true,
        "commandTimeoutMs": 90000,
        "http": {
          "enabled": false, "host": "127.0.0.1", "port": 3000, "path": "/",
          "accessToken": "legacy-http-token", "maxBodyBytes": 4194304
        },
        "ws": {
          "enabled": false, "host": "127.0.0.1", "port": 3001, "path": "/",
          "accessToken": "legacy-ws-token", "role": "Universal", "maxPayloadBytes": 134217728
        },
        "servers": [
          {
            "id": "srv1", "kind": "http", "host": "127.0.0.1", "port": 3100,
            "path": "/", "enabled": true, "accessToken": "server-token"
          },
          {
            "id": "srv2", "kind": "ws-client", "target": "ws://127.0.0.1:3101/",
            "enabled": true, "permissionGroupId": "ops",
            "rateLimit": {"enabled": true, "count": 300, "window": "1h"},
            "concurrency": {"enabled": false, "max": 2}
          },
          {
            "id": "srv3", "kind": "http", "host": "127.0.0.1", "port": 3102,
            "path": "/", "enabled": true,
            "rateLimit": {"enabled": false},
            "concurrency": {"enabled": true, "max": 4}
          }
        ]
      }
    }
  ]
}`

func TestLoadLegacyConfigDefaultsAndCompatibility(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ObrtFileName)
	if err := os.WriteFile(path, []byte(legacyObrtJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("load legacy: %v", err)
	}
	if c.WebUI.MCPPermissionGroupID != model.MCPDefaultGroupID {
		t.Fatalf("mcp group not defaulted: %q", c.WebUI.MCPPermissionGroupID)
	}
	if c.WebUI.MCPToken != "legacy-mcp-token" {
		t.Fatalf("mcpToken lost: %q", c.WebUI.MCPToken)
	}
	if len(c.Instances) != 1 {
		t.Fatalf("instances = %d", len(c.Instances))
	}
	inst := c.Instances[0]
	if inst.OneBot.HTTP.AccessToken != "legacy-http-token" || inst.OneBot.WS.AccessToken != "legacy-ws-token" {
		t.Fatalf("legacy accessToken lost: %+v %+v", inst.OneBot.HTTP, inst.OneBot.WS)
	}
	if !inst.InstanceConcurrency.Enabled || inst.InstanceConcurrency.Max != model.DefaultInstanceConcurrency {
		t.Fatalf("instance concurrency not defaulted: %+v", inst.InstanceConcurrency)
	}
	if len(inst.OneBot.Servers) != 3 {
		t.Fatalf("servers = %d", len(inst.OneBot.Servers))
	}
	srv1, srv2, srv3 := inst.OneBot.Servers[0], inst.OneBot.Servers[1], inst.OneBot.Servers[2]
	if srv1.PermissionGroupID != model.DefaultGroupID {
		t.Fatalf("srv1 group = %q", srv1.PermissionGroupID)
	}
	if srv1.Token != "server-token" || srv1.RateLimit != nil || srv1.Concurrency != nil {
		t.Fatalf("srv1 = %+v", srv1)
	}
	if srv2.PermissionGroupID != "ops" {
		t.Fatalf("srv2 group = %q", srv2.PermissionGroupID)
	}
	if srv2.RateLimit == nil || !srv2.RateLimit.Enabled || srv2.RateLimit.Count != 300 || srv2.RateLimit.Window != model.WindowHour {
		t.Fatalf("srv2 rateLimit = %+v", srv2.RateLimit)
	}
	if srv2.Concurrency == nil || srv2.Concurrency.Enabled || srv2.Concurrency.Max != 2 {
		t.Fatalf("srv2 concurrency = %+v", srv2.Concurrency)
	}
	if srv3.RateLimit == nil || srv3.RateLimit.Enabled {
		t.Fatalf("srv3 rateLimit = %+v", srv3.RateLimit)
	}
	if srv3.Concurrency == nil || !srv3.Concurrency.Enabled || srv3.Concurrency.Max != 4 {
		t.Fatalf("srv3 concurrency = %+v", srv3.Concurrency)
	}

	out := filepath.Join(dir, "roundtrip.json")
	if err := c.Save(out); err != nil {
		t.Fatalf("save: %v", err)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		t.Fatalf("saved config invalid JSON: %v", err)
	}
	if _, ok := top["customTop"]; !ok {
		t.Fatal("unknown top-level field was dropped")
	}
	if !strings.Contains(string(raw), `"permissionGroupId": "default"`) {
		t.Fatal("saved config missing normalized permissionGroupId")
	}
	if !strings.Contains(string(raw), `"mcpPermissionGroupId": "mcp-default"`) {
		t.Fatal("saved config missing normalized mcpPermissionGroupId")
	}
	if !strings.Contains(string(raw), `"instanceConcurrency"`) {
		t.Fatal("saved config missing instanceConcurrency")
	}

	reloaded, err := Load(out)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if reloaded.WebUI.MCPPermissionGroupID != model.MCPDefaultGroupID ||
		reloaded.Instances[0].OneBot.Servers[1].PermissionGroupID != "ops" ||
		reloaded.Instances[0].InstanceConcurrency.Max != model.DefaultInstanceConcurrency {
		t.Fatalf("round-trip mismatch: %+v", reloaded.Instances[0])
	}
}

func TestLoadPreservesExplicitValues(t *testing.T) {
	raw := `{
	  "webui": {"enabled": false, "mcpEnabled": false, "mcpPermissionGroupId": "mcp-group"},
	  "instances": [{
	    "id": "qq",
	    "instanceConcurrency": {"enabled": true, "max": 6},
	    "onebot": {"servers": [{"id": "s", "kind": "http", "permissionGroupId": "ops"}]}
	  }]
	}`
	path := filepath.Join(t.TempDir(), ObrtFileName)
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if c.WebUI.Enabled || c.WebUI.MCPEnabled {
		t.Fatalf("explicit webui flags lost: %+v", c.WebUI)
	}
	if c.WebUI.MCPPermissionGroupID != "mcp-group" {
		t.Fatalf("mcp group = %q", c.WebUI.MCPPermissionGroupID)
	}
	inst := c.Instances[0]
	if !inst.InstanceConcurrency.Enabled || inst.InstanceConcurrency.Max != 6 {
		t.Fatalf("explicit instance concurrency lost: %+v", inst.InstanceConcurrency)
	}
	if inst.OneBot.Servers[0].PermissionGroupID != "ops" {
		t.Fatalf("explicit server group lost: %+v", inst.OneBot.Servers[0])
	}
}

func TestInstanceConcurrencyValidation(t *testing.T) {
	valid := []model.ConcurrencyLimit{
		{Enabled: true, Max: 1},
		{Enabled: true, Max: 4},
		{Enabled: true, Max: 8},
		{Enabled: false, Max: 4},
	}
	for _, v := range valid {
		c := Default()
		c.Instances[0].InstanceConcurrency = v
		if err := c.Validate(); err != nil {
			t.Fatalf("valid instance concurrency %+v rejected: %v", v, err)
		}
	}
	invalid := []model.ConcurrencyLimit{
		{Enabled: true, Max: 0},
		{Enabled: true, Max: 9},
		{Enabled: false, Max: 9},
		{Enabled: true, Max: -1},
	}
	for _, v := range invalid {
		c := Default()
		c.Instances[0].InstanceConcurrency = v
		if err := c.Validate(); err == nil {
			t.Fatalf("invalid instance concurrency %+v accepted", v)
		}
	}
}

func TestNormalizePermissionBindings(t *testing.T) {
	c := Default()
	c.WebUI.MCPPermissionGroupID = "deleted-group"
	inst := &c.Instances[0]
	inst.OneBot.HTTP.PermissionGroupID = "deleted-group"
	inst.OneBot.WS.PermissionGroupID = ""
	inst.OneBot.Servers = []ServerConfig{
		{ID: "s1", Kind: "http", PermissionGroupID: "deleted-group"},
		{ID: "s2", Kind: "http", PermissionGroupID: "vip"},
		{ID: "s3", Kind: "http", PermissionGroupID: ""},
	}
	groups := []model.PermissionGroup{{ID: model.DefaultGroupID, Protocol: model.GroupProtocolOneBot}, {ID: "vip", Protocol: model.GroupProtocolOneBot}, {ID: model.MCPDefaultGroupID, Protocol: model.GroupProtocolMCP}}
	c.NormalizePermissionBindings(groups)
	if c.WebUI.MCPPermissionGroupID != model.MCPDefaultGroupID {
		t.Fatalf("mcp group = %q", c.WebUI.MCPPermissionGroupID)
	}
	if inst.OneBot.HTTP.PermissionGroupID != model.DefaultGroupID || inst.OneBot.WS.PermissionGroupID != model.DefaultGroupID {
		t.Fatalf("primary bindings = %q %q", inst.OneBot.HTTP.PermissionGroupID, inst.OneBot.WS.PermissionGroupID)
	}
	if inst.OneBot.Servers[0].PermissionGroupID != model.DefaultGroupID ||
		inst.OneBot.Servers[1].PermissionGroupID != "vip" ||
		inst.OneBot.Servers[2].PermissionGroupID != model.DefaultGroupID {
		t.Fatalf("server bindings = %+v", inst.OneBot.Servers)
	}
	var nilCfg *FileConfig
	nilCfg.NormalizePermissionBindings(groups)
}

func TestInstanceConcurrencyDisabledRoundTrip(t *testing.T) {
	dir := t.TempDir()
	raw := `{"instances":[{"id":"qq","instanceConcurrency":{"enabled":false,"max":0}}]}`
	path := filepath.Join(dir, ObrtFileName)
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("load disabled concurrency: %v", err)
	}
	if c.Instances[0].InstanceConcurrency.Enabled || c.Instances[0].InstanceConcurrency.Max != 0 {
		t.Fatalf("explicit disabled converted: %+v", c.Instances[0].InstanceConcurrency)
	}
	saved := filepath.Join(dir, "saved.json")
	if err := c.Save(saved); err != nil {
		t.Fatal(err)
	}
	reloaded, err := Load(saved)
	if err != nil {
		t.Fatalf("reload disabled concurrency: %v", err)
	}
	if reloaded.Instances[0].InstanceConcurrency.Enabled || reloaded.Instances[0].InstanceConcurrency.Max != 0 {
		t.Fatalf("disabled concurrency lost on round-trip: %+v", reloaded.Instances[0].InstanceConcurrency)
	}

	// Omitted key must receive the documented default.
	missing := filepath.Join(dir, "missing.json")
	if err := os.WriteFile(missing, []byte(`{"instances":[{"id":"qq"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err = Load(missing)
	if err != nil {
		t.Fatalf("load omitted concurrency: %v", err)
	}
	if !c.Instances[0].InstanceConcurrency.Enabled || c.Instances[0].InstanceConcurrency.Max != model.DefaultInstanceConcurrency {
		t.Fatalf("omitted concurrency not defaulted: %+v", c.Instances[0].InstanceConcurrency)
	}
}

func TestServerOverrideValidation(t *testing.T) {
	baseServer := ServerConfig{ID: "s1", Kind: "http", Enabled: true, PermissionGroupID: model.DefaultGroupID}

	valid := []ServerConfig{
		baseServer,
		func() ServerConfig { s := baseServer; s.RateLimit = &model.RateLimitOverride{Enabled: false}; return s }(),
		func() ServerConfig { s := baseServer; s.RateLimit = &model.RateLimitOverride{Enabled: true, Count: 5, Window: model.WindowMinute}; return s }(),
		func() ServerConfig { s := baseServer; s.RateLimit = &model.RateLimitOverride{Enabled: false, Count: 60, Window: model.WindowMinute}; return s }(),
		func() ServerConfig { s := baseServer; s.Concurrency = &model.ConcurrencyLimit{Enabled: false}; return s }(),
		func() ServerConfig { s := baseServer; s.Concurrency = &model.ConcurrencyLimit{Enabled: true, Max: 4}; return s }(),
	}
	for i, srv := range valid {
		c := Default()
		c.Instances[0].OneBot.Servers = []ServerConfig{srv}
		if err := c.Validate(); err != nil {
			t.Fatalf("valid server[%d] %+v rejected: %v", i, srv, err)
		}
	}

	invalid := []ServerConfig{
		func() ServerConfig { s := baseServer; s.PermissionGroupID = ""; return s }(),
		func() ServerConfig { s := baseServer; s.PermissionGroupID = " default"; return s }(),
		func() ServerConfig { s := baseServer; s.RateLimit = &model.RateLimitOverride{Enabled: true, Count: 4, Window: model.WindowMinute}; return s }(),
		func() ServerConfig { s := baseServer; s.RateLimit = &model.RateLimitOverride{Enabled: true, Count: 5, Window: "1s"}; return s }(),
		func() ServerConfig { s := baseServer; s.RateLimit = &model.RateLimitOverride{Enabled: false, Count: 4, Window: model.WindowMinute}; return s }(),
		func() ServerConfig { s := baseServer; s.Concurrency = &model.ConcurrencyLimit{Enabled: true, Max: 5}; return s }(),
		func() ServerConfig { s := baseServer; s.Concurrency = &model.ConcurrencyLimit{Enabled: true, Max: 0}; return s }(),
		func() ServerConfig { s := baseServer; s.Concurrency = &model.ConcurrencyLimit{Enabled: false, Max: 5}; return s }(),
	}
	for i, srv := range invalid {
		c := Default()
		c.Instances[0].OneBot.Servers = []ServerConfig{srv}
		if err := c.Validate(); err == nil {
			t.Fatalf("invalid server[%d] %+v accepted", i, srv)
		}
	}

	c := Default()
	c.WebUI.MCPPermissionGroupID = ""
	if err := c.Validate(); err == nil {
		t.Fatal("empty mcpPermissionGroupId accepted")
	}
}

func TestPrimaryEndpointPermissionFields(t *testing.T) {
	c := Default()
	inst := &c.Instances[0]
	inst.OneBot.HTTP.PermissionGroupID = "ops"
	inst.OneBot.HTTP.RateLimit = &model.RateLimitOverride{Enabled: true, Count: 300, Window: model.WindowHour}
	inst.OneBot.HTTP.Concurrency = &model.ConcurrencyLimit{Enabled: true, Max: 3}
	inst.OneBot.WS.PermissionGroupID = "ops"
	inst.OneBot.WS.RateLimit = &model.RateLimitOverride{Enabled: false}
	inst.OneBot.WS.Concurrency = &model.ConcurrencyLimit{Enabled: false, Max: 2}
	if err := c.Validate(); err != nil {
		t.Fatalf("valid primary endpoint overrides rejected: %v", err)
	}

	bad := Default()
	bad.Instances[0].OneBot.HTTP.RateLimit = &model.RateLimitOverride{Enabled: true, Count: 4, Window: model.WindowMinute}
	if err := bad.Validate(); err == nil {
		t.Fatal("invalid http rateLimit accepted")
	}
	bad = Default()
	bad.Instances[0].OneBot.WS.Concurrency = &model.ConcurrencyLimit{Enabled: true, Max: 5}
	if err := bad.Validate(); err == nil {
		t.Fatal("invalid ws concurrency accepted")
	}
	bad = Default()
	bad.Instances[0].OneBot.HTTP.PermissionGroupID = " ops"
	if err := bad.Validate(); err == nil {
		t.Fatal("padded http permissionGroupId accepted")
	}
}

func TestLoadMissingMalformedAndNil(t *testing.T) {
	missing := filepath.Join(t.TempDir(), ObrtFileName)
	c, err := Load(missing)
	if err != nil {
		t.Fatalf("missing config: %v", err)
	}
	if err := c.Validate(); err != nil {
		t.Fatalf("default config invalid: %v", err)
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatal("Load must not create a missing file")
	}

	bad := filepath.Join(t.TempDir(), ObrtFileName)
	if err := os.WriteFile(bad, []byte("{oops"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(bad); err == nil {
		t.Fatal("malformed config accepted")
	}

	var nilCfg *FileConfig
	if err := nilCfg.Validate(); err == nil {
		t.Fatal("nil config Validate must not succeed")
	}
}
