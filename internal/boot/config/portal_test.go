package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPortalDefaultsDisabled(t *testing.T) {
	c := Default()
	p := c.Portal
	if p.Enabled {
		t.Fatal("portal must default disabled")
	}
	if defaultPortalEndpoint != "https://bf.loyan.me:38443" {
		t.Fatalf("default portal endpoint constant = %q", defaultPortalEndpoint)
	}
	if p.Endpoint != "https://bf.loyan.me:38443" {
		t.Fatalf("portal endpoint = %q", p.Endpoint)
	}
	if p.TimeoutSec != defaultPortalTimeout {
		t.Fatalf("portal timeout = %d", p.TimeoutSec)
	}
	if !p.TicketsEnabled || !p.CommunityEnabled {
		t.Fatalf("portal feature defaults = %+v", p)
	}
	if p.APIKey != "" {
		t.Fatalf("portal apiKey default = %q", p.APIKey)
	}
	if err := c.Validate(); err != nil {
		t.Fatalf("default config invalid: %v", err)
	}
}

func TestPortalLegacyConfigLoadsDisabled(t *testing.T) {
	raw := `{"version":"1.0.0","webui":{"enabled":true,"port":9420},"log":{"level":"info"}}`
	path := filepath.Join(t.TempDir(), ObrtFileName)
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("load legacy config: %v", err)
	}
	if c.Portal.Enabled {
		t.Fatal("legacy config without portal must stay disabled")
	}
	if c.Portal.Endpoint != defaultPortalEndpoint || c.Portal.TimeoutSec != defaultPortalTimeout ||
		!c.Portal.TicketsEnabled || !c.Portal.CommunityEnabled {
		t.Fatalf("legacy portal defaults = %+v", c.Portal)
	}
}

func TestPortalExplicitValuesPreserved(t *testing.T) {
	raw := `{
		"webui": {"port": 9420},
		"portal": {
			"enabled": true,
			"endpoint": "https://portal.example.test/base/",
			"apiKey": "secret-key",
			"timeoutSec": 30,
			"ticketsEnabled": false,
			"communityEnabled": false
		}
	}`
	path := filepath.Join(t.TempDir(), ObrtFileName)
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	p := c.Portal
	if !p.Enabled || p.Endpoint != "https://portal.example.test/base/" || p.APIKey != "secret-key" ||
		p.TimeoutSec != 30 || p.TicketsEnabled || p.CommunityEnabled {
		t.Fatalf("explicit portal lost: %+v", p)
	}
	if err := c.Validate(); err != nil {
		t.Fatalf("explicit config invalid: %v", err)
	}
}

func TestPortalPartialDefaults(t *testing.T) {
	raw := `{"portal":{"enabled":true,"ticketsEnabled":false}}`
	path := filepath.Join(t.TempDir(), ObrtFileName)
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	p := c.Portal
	if !p.Enabled || p.TicketsEnabled {
		t.Fatalf("explicit tickets=false lost: %+v", p)
	}
	if !p.CommunityEnabled {
		t.Fatalf("omitted communityEnabled must default true: %+v", p)
	}
	if p.Endpoint != defaultPortalEndpoint || p.TimeoutSec != defaultPortalTimeout {
		t.Fatalf("missing portal fields not defaulted: %+v", p)
	}
}

func TestPortalSaveRoundTrip(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, ObrtFileName)
	raw := `{
		"customTop": {"keep": true},
		"portal": {
			"enabled": true,
			"endpoint": "https://portal.example.test",
			"apiKey": "k",
			"timeoutSec": 20,
			"ticketsEnabled": true,
			"communityEnabled": false
		}
	}`
	if err := os.WriteFile(in, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(in)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	out := filepath.Join(dir, "roundtrip.json")
	if err := c.Save(out); err != nil {
		t.Fatalf("save: %v", err)
	}
	saved, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(saved, &top); err != nil {
		t.Fatalf("saved config invalid json: %v", err)
	}
	if _, ok := top["portal"]; !ok {
		t.Fatal("saved config dropped portal block")
	}
	if _, ok := top["customTop"]; !ok {
		t.Fatal("saved config dropped unknown top-level field")
	}
	c2, err := Load(out)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if c2.Portal != c.Portal {
		t.Fatalf("portal roundtrip mismatch: %+v vs %+v", c2.Portal, c.Portal)
	}
	// The unexported presence flags are not serialized.
	if strings.Contains(string(saved), "ticketsEnabledSet") {
		t.Fatal("presence flag leaked into saved json")
	}
}

func TestPortalValidation(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{"timeout negative", `{"portal":{"timeoutSec":-1}}`},
		{"timeout too large", `{"portal":{"timeoutSec":999}}`},
		{"endpoint scheme", `{"portal":{"endpoint":"ftp://example.test"}}`},
		{"endpoint missing host", `{"portal":{"endpoint":"http://"}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), ObrtFileName)
			if err := os.WriteFile(path, []byte(tc.raw), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(path); err == nil {
				t.Fatalf("expected validation error for %s", tc.raw)
			}
		})
	}
}
