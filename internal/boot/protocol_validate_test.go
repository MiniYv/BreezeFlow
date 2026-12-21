package boot

// protocol_validate_test.go -- protocol decides the whole wire shape, so a typo
// has to fail at validation time instead of silently falling back to V11.
//
// Per-account instances now live in config/instances/<id>/instance.json, so the
// checks are exercised through FileConfig.Validate on a merged view.

import (
	"strings"
	"testing"

	"obrt/internal/model"
)

func validBaseConfig() *FileConfig {
	inst := InstanceConfig{ID: "a"}
	inst.Qzone = QzoneConfig{RequestTimeoutMs: 15000, CredentialTtlSec: 300, PollIntervalSec: 60}
	inst.OneBot.HTTP = OneBotHTTP{Host: "127.0.0.1", Port: 3100, Path: "/", MaxBody: 4 << 20}
	inst.OneBot.WS = OneBotWS{Host: "127.0.0.1", Port: 3101, Path: "/", Role: "Universal", MaxPayload: 1 << 20}
	return &FileConfig{
		WebUI:   WebUIConfig{Host: "127.0.0.1", Port: 9420, MCPPermissionGroupID: model.MCPDefaultGroupID},
		DataDir: "data",
		Instances: []InstanceConfig{
			inst,
		},
	}
}

func TestValidateRejectsUnknownProtocol(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*FileConfig)
	}{
		{"http slot", func(c *FileConfig) { c.Instances[0].OneBot.HTTP.Protocol = "13" }},
		{"ws slot", func(c *FileConfig) { c.Instances[0].OneBot.WS.Protocol = "v12" }},
		{"server entry", func(c *FileConfig) {
			c.Instances[0].OneBot.Servers = []ServerConfig{{
				ID: "s1", Kind: "http", Protocol: "V12", PermissionGroupID: model.DefaultGroupID,
			}}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := validBaseConfig()
			tc.mutate(cfg)
			err := cfg.Validate()
			if err == nil {
				t.Fatal("config should have been rejected")
			}
			if !strings.Contains(err.Error(), "protocol") {
				t.Fatalf("error %q should name the protocol field", err)
			}
		})
	}
}

func TestValidateAcceptsV12Slots(t *testing.T) {
	cfg := validBaseConfig()
	cfg.Instances[0].OneBot.HTTP.Protocol = "12"
	cfg.Instances[0].OneBot.WS.Protocol = "12"
	cfg.Instances[0].OneBot.Servers = []ServerConfig{{
		ID: "s1", Kind: "ws-server", Host: "127.0.0.1", Port: 3102,
		Protocol: "12", PermissionGroupID: model.DefaultGroupID,
	}}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("v12 config rejected: %v", err)
	}
}
