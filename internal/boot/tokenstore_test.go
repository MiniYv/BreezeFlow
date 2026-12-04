package boot

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTemporaryTokenRotatesAndStoresPlaintext(t *testing.T) {
	dir := t.TempDir()
	first, custom, err := ensureToken(dir, "", filepath.Join(dir, "obrt.json"))
	if err != nil || custom {
		t.Fatalf("first temporary token: token=%q custom=%v err=%v", first, custom, err)
	}
	stored, err := os.ReadFile(filepath.Join(dir, "webui-token"))
	if err != nil || string(stored) != first {
		t.Fatalf("temporary token file = %q, err=%v", stored, err)
	}
	second, custom, err := ensureToken(dir, "", filepath.Join(dir, "obrt.json"))
	if err != nil || custom || second == first {
		t.Fatalf("second temporary token did not rotate: first=%q second=%q custom=%v err=%v", first, second, custom, err)
	}
}

func TestPermanentTokenIsEncrypted(t *testing.T) {
	dir := t.TempDir()
	plain := "Permanent-Token!42"
	cfg := filepath.Join(dir, "obrt.json")
	if err := os.WriteFile(cfg, []byte(`{"webui":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	got, custom, err := ensureToken(dir, plain, cfg)
	if err != nil || !custom || got != plain {
		t.Fatalf("permanent token: got=%q custom=%v err=%v", got, custom, err)
	}
	stored, err := os.ReadFile(filepath.Join(dir, "webui-token"))
	if err != nil || string(stored) == plain {
		t.Fatalf("permanent token was not encrypted: %q err=%v", stored, err)
	}
}
