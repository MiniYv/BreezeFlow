package config

// config_validate_test.go — the validation added here is the difference between
// "the instance fails to start halfway through" and "the config key is named in
// the error". Each case is one field that used to pass silently.

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

// instanceFromJSON decodes one instance body the way the per-account loader
// does, then applies the same defaults, so the case under test is the only
// difference from a real instance.json.
func instanceFromJSON(t *testing.T, body string) InstanceConfig {
	t.Helper()
	// Start from the canonical template so platform defaults (source.dllPath,
	// qzone windows, concurrency) are present, then overlay the case body.
	inst := defaultInstance()
	if err := json.Unmarshal([]byte(body), &inst); err != nil {
		t.Fatalf("decode instance: %v", err)
	}
	normalizeInstance(&inst, 0)
	return inst
}

func validateOne(t *testing.T, body string, tweak func(*FileConfig)) error {
	t.Helper()
	cfg := Default()
	cfg.WebUI.Enabled = false
	if tweak != nil {
		tweak(cfg)
	}
	cfg.Instances = []InstanceConfig{instanceFromJSON(t, body)}
	return cfg.Validate()
}

func TestValidateRejectsBadConfigs(t *testing.T) {
	cases := []struct {
		name  string
		body  string
		tweak func(*FileConfig)
		want  string
	}{
		{
			"unknown source kind",
			`{"id":"a","source":{"kind":"carrier-pigeon"}}`,
			nil, "source.kind",
		},
		{
			"qq without dllPath",
			`{"id":"a","source":{"kind":"qq","dllPath":""}}`,
			nil, "source.dllPath",
		},
		{
			"unknown server kind",
			`{"id":"a","onebot":{"servers":[{"id":"s1","kind":"udp"}]}}`,
			nil, "kind",
		},
		{
			"duplicate server id",
			`{"id":"a","onebot":{"servers":[{"id":"s1","kind":"http"},{"id":"s1","kind":"http"}]}}`,
			nil, "duplicate server id",
		},
		{
			"ws-client without target",
			`{"id":"a","onebot":{"servers":[{"id":"c1","kind":"ws-client","enabled":true}]}}`,
			nil, "requires target",
		},
		{
			"http and ws on one address",
			`{"id":"a","onebot":{"http":{"enabled":true,"host":"127.0.0.1","port":3100},"ws":{"enabled":true,"host":"127.0.0.1","port":3100}}}`,
			nil, "both bind",
		},
		{
			"server clashes with primary slot",
			`{"id":"a","onebot":{"http":{"enabled":true,"host":"127.0.0.1","port":3100},"servers":[{"id":"s1","kind":"http","enabled":true,"host":"127.0.0.1","port":3100}]}}`,
			nil, "both bind",
		},
		{
			"wildcard host covers loopback",
			`{"id":"a","onebot":{"http":{"enabled":true,"host":"0.0.0.0","port":3100},"servers":[{"id":"s1","kind":"http","enabled":true,"host":"127.0.0.1","port":3100}]}}`,
			nil, "both bind",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := validateOne(t, c.body, c.tweak)
			if err == nil {
				t.Fatalf("config should have been rejected")
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error %q should mention %q", err, c.want)
			}
		})
	}
}

func TestValidateRejectsBadGlobalFields(t *testing.T) {
	cfg := Default()
	cfg.WebUI.Enabled = false
	cfg.Log.Level = "verbose"
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "log.level") {
		t.Fatalf("unknown log level should be rejected, got %v", err)
	}
}

// The panel and an instance endpoint must not fight over one address; the same
// check keeps a panel bound to 0.0.0.0 from hiding an instance clash.
func TestValidateRejectsPanelClash(t *testing.T) {
	err := validateOne(t,
		`{"id":"a","onebot":{"http":{"enabled":true,"host":"127.0.0.1","port":3100}}}`,
		func(c *FileConfig) {
			c.WebUI.Enabled = true
			c.WebUI.Host = "127.0.0.1"
			c.WebUI.Port = 3100
		})
	if err == nil || !strings.Contains(err.Error(), "both bind") {
		t.Fatalf("panel clash should be rejected, got %v", err)
	}
}

func TestValidateAcceptsWorkableConfigs(t *testing.T) {
	cases := []struct {
		name   string
		bodies []string
	}{
		{
			"different hosts may share a port",
			[]string{
				`{"id":"a","onebot":{"http":{"enabled":true,"host":"127.0.0.1","port":3100}}}`,
				`{"id":"b","onebot":{"http":{"enabled":true,"host":"192.168.1.5","port":3100}}}`,
			},
		},
		{
			"disabled slot does not hold its port",
			[]string{`{"id":"a","onebot":{"http":{"enabled":false,"host":"127.0.0.1","port":3100},"ws":{"enabled":true,"host":"127.0.0.1","port":3100}}}`},
		},
		{
			"mirrored primary entry is not a second listener",
			[]string{`{"id":"a","onebot":{"ws":{"enabled":true,"host":"127.0.0.1","port":3100},
				"servers":[{"id":"ws","kind":"ws-server","enabled":true,"host":"127.0.0.1","port":3100}]}}`},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg := Default()
			cfg.WebUI.Enabled = false
			for i, body := range c.bodies {
				inst := instanceFromJSON(t, body)
				normalizeInstance(&inst, i)
				cfg.Instances = append(cfg.Instances, inst)
			}
			if err := cfg.Validate(); err != nil {
				t.Fatalf("config should be accepted: %v", err)
			}
		})
	}
}

// The template that ships in the repository must stay loadable: it is what a
// fresh install starts from.
func TestValidateAcceptsShippedExample(t *testing.T) {
	if _, err := Load(filepath.Join("..", "..", "obrt.example.json")); err != nil {
		t.Fatalf("obrt.example.json rejected: %v", err)
	}
}
