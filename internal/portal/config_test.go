package portal

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"testing"
)

func TestLoadConfigDefaultsAndKeyResolution(t *testing.T) {
	t.Setenv("PORTAL_LISTEN", "")
	t.Setenv("PORTAL_MASTER_KEY", "")
	cfg := LoadConfig()
	if cfg.Listen != "127.0.0.1:8090" {
		t.Fatalf("default listen=%q", cfg.Listen)
	}
	if len(cfg.MasterKey) != 32 || !cfg.MasterKeyIsDevFallback {
		t.Fatalf("dev fallback key not used: len=%d fallback=%v", len(cfg.MasterKey), cfg.MasterKeyIsDevFallback)
	}

	key := bytes.Repeat([]byte{0x7f}, 32)
	for _, raw := range []string{hex.EncodeToString(key), base64.StdEncoding.EncodeToString(key), base64.RawURLEncoding.EncodeToString(key), string(key)} {
		t.Setenv("PORTAL_MASTER_KEY", raw)
		c := LoadConfig()
		if c.MasterKeyIsDevFallback || !bytes.Equal(c.MasterKey, key) {
			t.Fatalf("key encoding %q not parsed", raw)
		}
	}
}
