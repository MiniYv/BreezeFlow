package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// looksLikeHexBlock mirrors the legacy MCP token ciphertext probe in boot.
func looksLikeHexBlock(s string) bool {
	if len(s) < 32 || len(s)%2 != 0 {
		return false
	}
	for _, ch := range s {
		if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F')) {
			return false
		}
	}
	return true
}

func TestNewTokenShapeAndUniqueness(t *testing.T) {
	first := NewToken()
	second := NewToken()
	if first == second {
		t.Fatal("NewToken returned the same value twice")
	}
	for _, tok := range []string{first, second} {
		if len(tok) < 32 {
			t.Fatalf("token %q is too short", tok)
		}
		if strings.TrimSpace(tok) != tok || strings.ContainsAny(tok, " \t\r\n") {
			t.Fatalf("token %q contains whitespace", tok)
		}
		if looksLikeHexBlock(tok) {
			t.Fatalf("token %q must not look like legacy hex ciphertext", tok)
		}
	}
}

func TestDefaultTokensStayEmpty(t *testing.T) {
	c := Default()
	inst := c.Instances[0]
	if c.WebUI.MCPToken != "" || inst.OneBot.HTTP.AccessToken != "" || inst.OneBot.WS.AccessToken != "" {
		t.Fatalf("default tokens must stay empty until the operator generates one: mcp=%q http=%q ws=%q",
			c.WebUI.MCPToken, inst.OneBot.HTTP.AccessToken, inst.OneBot.WS.AccessToken)
	}
}

const tokenlessConfigJSON = `{
  "webui": {"enabled": true, "host": "127.0.0.1", "port": 9420, "mcpToken": ""},
  "instances": [{
    "id": "qq",
    "onebot": {
      "http": {"enabled": true, "host": "127.0.0.1", "port": 3000, "path": "/", "accessToken": ""},
      "ws": {"enabled": true, "host": "127.0.0.1", "port": 3001, "path": "/", "role": "Universal", "accessToken": ""}
    }
  }]
}`

func TestLoadKeepsEmptyTokensEmpty(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ObrtFileName)
	if err := os.WriteFile(path, []byte(tokenlessConfigJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	inst := c.Instances[0]
	if c.WebUI.MCPToken != "" || inst.OneBot.HTTP.AccessToken != "" || inst.OneBot.WS.AccessToken != "" {
		t.Fatalf("empty legacy tokens must stay empty, not auto-generated: mcp=%q http=%q ws=%q",
			c.WebUI.MCPToken, inst.OneBot.HTTP.AccessToken, inst.OneBot.WS.AccessToken)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != tokenlessConfigJSON {
		t.Fatal("loading a tokenless config must not rewrite the file")
	}
}

func TestLoadKeepsAbsentTokensEmpty(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ObrtFileName)
	raw := `{"instances":[{"id":"qq"}]}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	inst := c.Instances[0]
	if c.WebUI.MCPToken != "" || inst.OneBot.HTTP.AccessToken != "" || inst.OneBot.WS.AccessToken != "" {
		t.Fatalf("absent tokens must stay empty, not auto-generated: mcp=%q http=%q ws=%q",
			c.WebUI.MCPToken, inst.OneBot.HTTP.AccessToken, inst.OneBot.WS.AccessToken)
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(saved) != raw {
		t.Fatal("loading a config without tokens must not rewrite the file")
	}
}

func TestLoadPreservesExistingTokensAndExplicitHost(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ObrtFileName)
	raw := `{
	  "webui": {"enabled": true, "host": "0.0.0.0", "port": 9420, "mcpToken": "Mcp-Keep!42"},
	  "instances": [{
	    "id": "qq",
	    "onebot": {
	      "http": {"enabled": true, "host": "127.0.0.1", "port": 3000, "path": "/", "accessToken": "Http-Keep!42"},
	      "ws": {"enabled": true, "host": "127.0.0.1", "port": 3001, "path": "/", "role": "Universal", "accessToken": "Ws-Keep!42"}
	    }
	  }]
	}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if c.WebUI.Host != "0.0.0.0" {
		t.Fatalf("explicit remote webui host changed: %q", c.WebUI.Host)
	}
	if c.WebUI.MCPToken != "Mcp-Keep!42" ||
		c.Instances[0].OneBot.HTTP.AccessToken != "Http-Keep!42" ||
		c.Instances[0].OneBot.WS.AccessToken != "Ws-Keep!42" {
		t.Fatalf("existing tokens overwritten: mcp=%q http=%q ws=%q",
			c.WebUI.MCPToken, c.Instances[0].OneBot.HTTP.AccessToken, c.Instances[0].OneBot.WS.AccessToken)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != raw {
		t.Fatal("config with complete tokens must not be rewritten on load")
	}
}
