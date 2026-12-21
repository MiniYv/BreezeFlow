package manager

import (
	"context"
	"testing"
)

// BindAccount edits only an unbound QQ instance and never rewrites another
// account's identity.
func TestBindAccountSplitDoesNotOverwriteOther(t *testing.T) {
	root := t.TempDir()
	fileA := writeSplitInstance(t, root, "qq-100001", map[string]any{
		"id": "qq-100001", "enabled": true,
		"identity": map[string]any{"uin": 100001, "nickname": "alpha"},
		"source":   map[string]any{"kind": "qq", "autoInject": false},
	})
	fileB := writeSplitInstance(t, root, "qq-200002", map[string]any{
		"id": "qq-200002", "enabled": true,
		"identity": map[string]any{"uin": 0, "nickname": ""},
		"source":   map[string]any{"kind": "qq", "autoInject": false},
	})
	m := splitManager(t, root)
	t.Cleanup(func() { m.StopAll(context.Background()) })
	if err := m.BindAccount(200002); err != nil {
		t.Fatalf("bind: %v", err)
	}
	a := splitInstanceMap(t, fileA)
	b := splitInstanceMap(t, fileB)
	if got := a["identity"].(map[string]any)["uin"].(float64); int64(got) != 100001 {
		t.Fatalf("other account uin overwritten: %v", got)
	}
	if got := b["identity"].(map[string]any)["uin"].(float64); int64(got) != 200002 {
		t.Fatalf("unbound account uin = %v, want 200002", got)
	}
	if err := m.BindAccount(200002); err != nil {
		t.Fatalf("rebind already bound: %v", err)
	}
}
