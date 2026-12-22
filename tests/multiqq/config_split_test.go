// Package multiqq holds black-box tests for the multi-account config split and
// discovery registration, exercising only the exported config API.
package multiqq

import (
	"os"
	"strings"
	"testing"

	"obrt/internal/boot/config"
)

const legacyConfig = `{
  "version": "0.5.0",
  "dataDir": "data",
  "webui": {"enabled": true, "host": "127.0.0.1", "port": 9420},
  "instances": [
    {
      "id": "qq",
      "enabled": true,
      "identity": {"uin": 100001, "nickname": "alpha"},
      "source": {"kind": "qq", "profileDir": "prof-a", "autoInject": true},
      "store": {"path": "data/qq.db"},
      "onebot": {
        "http": {"enabled": true, "host": "127.0.0.1", "port": 3000, "path": "/", "permissionGroupId": "ops"},
        "ws": {"enabled": true, "host": "127.0.0.1", "port": 3001, "path": "/", "role": "Universal"},
        "servers": [{"id": "s1", "kind": "http", "enabled": true, "permissionGroupId": "vip"}]
      }
    }
  ]
}`

func TestConfigSplitEndToEnd(t *testing.T) {
	root := t.TempDir()
	paths := config.For(root)
	if err := config.EnsureDir(paths.Dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths.Obrt, []byte(legacyConfig), 0o600); err != nil {
		t.Fatal(err)
	}

	res, err := config.Ensure(paths)
	if err != nil {
		t.Fatalf("ensure: %v", err)
	}
	if !res.MigratedInstances {
		t.Fatalf("ensure result = %+v", res)
	}
	if _, err := os.Stat(paths.Obrt + ".bak"); err != nil {
		t.Fatalf("backup missing: %v", err)
	}

	view, err := config.LoadView(paths)
	if err != nil {
		t.Fatalf("load view: %v", err)
	}
	if len(view.Instances) != 1 || view.Instances[0].ID != "qq-100001" {
		t.Fatalf("view = %+v", view.Instances)
	}
	if view.Instances[0].OneBot.HTTP.PermissionGroupID != "ops" ||
		view.Instances[0].OneBot.Servers[0].PermissionGroupID != "vip" {
		t.Fatalf("bindings lost: %+v", view.Instances[0])
	}

	reg, err := config.LoadRegistry(paths.Registry)
	if err != nil {
		t.Fatalf("registry: %v", err)
	}
	acc, ok := reg.FindByUIN(100001)
	if !ok || acc.InstanceID != "qq-100001" || acc.ProfileDir != "prof-a" {
		t.Fatalf("registry row = %+v", acc)
	}
	raw, _ := os.ReadFile(paths.Obrt)
	if strings.Contains(string(raw), `"instances"`) {
		t.Fatalf("obrt.json still carries instances: %s", raw)
	}

	// Discovery of a brand-new uin registers without auto-injecting.
	acc2, created, err := config.UpsertAccount(paths, 200002, "beta", "prof-b")
	if err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if !created || acc2.AutoInject || acc2.InstanceID != "qq-200002" {
		t.Fatalf("new account = %+v", acc2)
	}

	// Rediscovering an existing uin must not move it to another profile and
	// must not store a fetched nickname: identity.nickname is manual only.
	acc3, created3, err := config.UpsertAccount(paths, 100001, "alpha-renamed", "prof-a2")
	if err != nil {
		t.Fatalf("re-upsert: %v", err)
	}
	if created3 || acc3.Nickname != "" || acc3.ProfileDir != "prof-a" {
		t.Fatalf("refreshed account = %+v", acc3)
	}
	reg, _ = config.LoadRegistry(paths.Registry)
	if len(reg.Accounts) != 2 {
		t.Fatalf("registry duplicated: %+v", reg.Accounts)
	}
}
