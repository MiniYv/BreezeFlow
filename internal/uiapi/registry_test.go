package uiapi

import (
	"context"
	"net/http"
	"testing"

	"obrt/internal/boot/config"
	"obrt/internal/ui"
)

// TestRegistryAutoInjectSyncsRuntime checks that PATCHing the registry flips
// autoInject in the running manager (not only in the JSON files).
func TestRegistryAutoInjectSyncsRuntime(t *testing.T) {
	root := t.TempDir()
	paths := config.For(root)
	if err := config.EnsureDir(paths.Dir); err != nil {
		t.Fatal(err)
	}
	stub := ui.NewStub("test")
	stub.AddInstance("qq-100001", 100001, "alpha")
	srv := New(Config{Host: "127.0.0.1", Port: freePort(t), Token: "tok", Version: "test", ConfigPath: paths.Obrt}, stub, nil)
	if err := srv.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { _ = srv.Stop(context.Background()) })
	wait(t, srv.Addr())
	base := "http://" + srv.Addr()
	c := login(t, base, "tok")

	if _, _, err := config.UpsertAccount(paths, 100001, "alpha", `C:\prof\a`); err != nil {
		t.Fatalf("seed account: %v", err)
	}
	code, out := c.do(http.MethodPatch, "/api/registry/accounts/100001",
		map[string]any{"autoInject": true}, true)
	if code != http.StatusOK {
		t.Fatalf("patch: %d %+v", code, out)
	}
	views := stub.Instances()
	if len(views) != 1 || !views[0].AutoInject {
		t.Fatalf("runtime autoInject not synced: %+v", views)
	}
}
