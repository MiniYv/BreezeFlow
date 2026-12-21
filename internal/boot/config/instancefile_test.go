package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"obrt/internal/model"
)

func TestAllocPortsPicksFreePair(t *testing.T) {
	paths := AtDir(t.TempDir())
	reg := &Registry{Version: RegistryVersion, Accounts: []Account{{UIN: 100001, InstanceID: "qq-100001"}}}
	inst := defaultInstance()
	inst.ID = "qq-100001"
	inst.OneBot.HTTP.Port = 3000
	inst.OneBot.WS.Port = 3001
	if err := SaveInstanceFile(paths.InstanceFile("qq-100001"), &inst); err != nil {
		t.Fatal(err)
	}
	hp, wp := allocPorts(paths, reg)
	if hp != 3002 || wp != 3003 {
		t.Fatalf("ports = %d/%d, want 3002/3003", hp, wp)
	}
}

func TestUpsertAccountAllocatesFreePorts(t *testing.T) {
	paths := AtDir(t.TempDir())
	if err := SaveRegistry(paths.Registry, NewRegistry()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := UpsertAccount(paths, 100001, "alpha", `C:\a`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := UpsertAccount(paths, 200002, "beta", `C:\b`); err != nil {
		t.Fatal(err)
	}
	inst, err := LoadInstanceFile(paths.InstanceFile("qq-200002"))
	if err != nil {
		t.Fatal(err)
	}
	if inst.OneBot.HTTP.Port != 3002 || inst.OneBot.WS.Port != 3003 {
		t.Fatalf("second account ports = %d/%d, want 3002/3003", inst.OneBot.HTTP.Port, inst.OneBot.WS.Port)
	}
}

func TestInstanceFileRoundTrip(t *testing.T) {
	dir := t.TempDir()
	inst := defaultInstance()
	inst.ID = "qq-100001"
	inst.Identity = IdentityConfig{UIN: 100001, Nickname: "alpha"}
	inst.Source.ProfileDir = "C:\\prof\\a"
	inst.Source.AutoInject = true
	inst.OneBot.HTTP.PermissionGroupID = "ops"
	inst.OneBot.Servers = []ServerConfig{{ID: "s1", Kind: "http", Enabled: true, PermissionGroupID: "vip"}}

	path := filepath.Join(dir, "instance.json")
	if err := SaveInstanceFile(path, &inst); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, err := LoadInstanceFile(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if got.ID != "qq-100001" || got.Identity.UIN != 100001 || got.Identity.Nickname != "alpha" {
		t.Fatalf("identity = %+v", got.Identity)
	}
	if got.Source.ProfileDir != "C:\\prof\\a" || !got.Source.AutoInject {
		t.Fatalf("source = %+v", got.Source)
	}
	if got.OneBot.HTTP.PermissionGroupID != "ops" || got.OneBot.Servers[0].PermissionGroupID != "vip" {
		t.Fatalf("bindings = %+v %+v", got.OneBot.HTTP, got.OneBot.Servers)
	}
}

func TestInstanceFileExplicitDisabledConcurrencySurvives(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "instance.json")
	raw := `{"id":"qq-100001","instanceConcurrency":{"enabled":false,"max":0}}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	inst, err := LoadInstanceFile(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if inst.InstanceConcurrency.Enabled || inst.InstanceConcurrency.Max != 0 {
		t.Fatalf("explicit disabled converted: %+v", inst.InstanceConcurrency)
	}
	// Omitted key must still receive the documented default.
	missing := filepath.Join(dir, "missing.json")
	if err := os.WriteFile(missing, []byte(`{"id":"qq-100001"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	inst, err = LoadInstanceFile(missing)
	if err != nil {
		t.Fatalf("load omitted: %v", err)
	}
	if !inst.InstanceConcurrency.Enabled || inst.InstanceConcurrency.Max != model.DefaultInstanceConcurrency {
		t.Fatalf("omitted concurrency = %+v", inst.InstanceConcurrency)
	}
}

const legacyMultiInstanceObrt = `{
  "version": "0.5.0",
  "dataDir": "data",
  "webui": {"enabled": true, "host": "127.0.0.1", "port": 9420},
  "log": {"level": "info", "ringSize": 2000},
  "instances": [
    {
      "id": "qq",
      "enabled": true,
      "identity": {"uin": 100001, "nickname": "alpha"},
      "source": {"kind": "qq", "profileDir": "C:\\prof\\a", "autoInject": false},
      "store": {"path": "data/qq.db"},
      "onebot": {
        "http": {"enabled": true, "host": "127.0.0.1", "port": 3000, "path": "/", "permissionGroupId": "ops"},
        "ws": {"enabled": true, "host": "127.0.0.1", "port": 3001, "path": "/", "role": "Universal"},
        "servers": [{"id": "s1", "kind": "http", "enabled": true, "permissionGroupId": "vip"}]
      }
    },
    {
      "id": "qq2",
      "enabled": true,
      "identity": {"uin": 200002, "nickname": "beta"},
      "source": {"kind": "qq", "profileDir": "C:\\prof\\b", "autoInject": true}
    }
  ]
}`

func TestMigrateLegacyInstances(t *testing.T) {
	root := t.TempDir()
	paths := For(root)
	if err := EnsureDir(paths.Dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths.Obrt, []byte(legacyMultiInstanceObrt), 0o600); err != nil {
		t.Fatal(err)
	}

	res, err := MigrateLegacyInstances(paths)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if !res.Migrated {
		t.Fatal("migration reported no-op")
	}
	if res.BackupPath == "" {
		t.Fatal("backup path empty")
	}
	if _, err := os.Stat(res.BackupPath); err != nil {
		t.Fatalf("backup file missing: %v", err)
	}
	backupRaw, _ := os.ReadFile(res.BackupPath)
	if string(backupRaw) != legacyMultiInstanceObrt {
		t.Fatal("backup content differs from the pre-migration obrt.json")
	}

	// obrt.json must keep global fields and drop the instances array.
	obrtRaw, err := os.ReadFile(paths.Obrt)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(obrtRaw), `"instances"`) {
		t.Fatalf("obrt.json still carries instances: %s", obrtRaw)
	}

	// Both accounts became instance files with the new ids.
	instA, err := LoadInstanceFile(paths.InstanceFile("qq-100001"))
	if err != nil {
		t.Fatalf("load qq-100001: %v", err)
	}
	if instA.ID != "qq-100001" || instA.Identity.UIN != 100001 {
		t.Fatalf("instance A = %+v", instA)
	}
	instB, err := LoadInstanceFile(paths.InstanceFile("qq-200002"))
	if err != nil {
		t.Fatalf("load qq-200002: %v", err)
	}
	if instB.ID != "qq-200002" || !instB.Source.AutoInject {
		t.Fatalf("instance B = %+v", instB)
	}

	// permissionGroupId bindings carried over.
	if instA.OneBot.HTTP.PermissionGroupID != "ops" || instA.OneBot.Servers[0].PermissionGroupID != "vip" {
		t.Fatalf("bindings lost: %+v %+v", instA.OneBot.HTTP, instA.OneBot.Servers)
	}

	// store paths relocated to the new ids and recorded for the physical move.
	if instA.Store.Path != filepath.Join("data", "qq-100001.db") {
		t.Fatalf("instance A store = %q", instA.Store.Path)
	}
	if len(res.StoreMoves) != 2 {
		t.Fatalf("store moves = %+v", res.StoreMoves)
	}
	move := res.StoreMoves[0]
	if move.From != filepath.Join("data", "qq.db") || move.To != filepath.Join("data", "qq-100001.db") {
		t.Fatalf("store move = %+v", move)
	}

	// registry rows match.
	reg, err := LoadRegistry(paths.Registry)
	if err != nil {
		t.Fatalf("registry: %v", err)
	}
	if len(reg.Accounts) != 2 {
		t.Fatalf("registry = %+v", reg.Accounts)
	}
	acc, ok := reg.FindByUIN(100001)
	if !ok || acc.InstanceID != "qq-100001" || acc.ProfileDir != "C:\\prof\\a" {
		t.Fatalf("account A = %+v", acc)
	}
	accB, ok := reg.FindByUIN(200002)
	if !ok || !accB.AutoInject || accB.InstanceID != "qq-200002" {
		t.Fatalf("account B = %+v", accB)
	}
}

func TestMigrateLegacyKeepsIDWithoutUIN(t *testing.T) {
	root := t.TempDir()
	paths := For(root)
	if err := EnsureDir(paths.Dir); err != nil {
		t.Fatal(err)
	}
	legacy := `{"instances":[{"id":"qq","enabled":true,"source":{"kind":"tcp","addr":"127.0.0.1:6700"}}]}`
	if err := os.WriteFile(paths.Obrt, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := MigrateLegacyInstances(paths)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if !res.Migrated || len(res.Accounts) != 0 {
		t.Fatalf("result = %+v", res)
	}
	inst, err := LoadInstanceFile(paths.InstanceFile("qq"))
	if err != nil {
		t.Fatalf("instance without uin must keep id qq: %v", err)
	}
	if inst.ID != "qq" {
		t.Fatalf("id = %q", inst.ID)
	}
	reg, _ := LoadRegistry(paths.Registry)
	if len(reg.Accounts) != 0 {
		t.Fatalf("no-uin instance must not register: %+v", reg.Accounts)
	}
}

func TestMigrateLegacyNoop(t *testing.T) {
	root := t.TempDir()
	paths := For(root)
	if err := EnsureDir(paths.Dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths.Obrt, []byte(`{"version":"x","webui":{"enabled":true}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := MigrateLegacyInstances(paths)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if res.Migrated || res.BackupPath != "" {
		t.Fatalf("result = %+v", res)
	}
}

func TestUpsertAccountUnknownThenKnown(t *testing.T) {
	root := t.TempDir()
	paths := For(root)

	acc, created, err := UpsertAccount(paths, 100001, "alpha", "C:\\prof\\a")
	if err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if !created || acc.InstanceID != "qq-100001" || acc.AutoInject {
		t.Fatalf("created account = %+v", acc)
	}
	inst, err := LoadInstanceFile(paths.InstanceFile("qq-100001"))
	if err != nil {
		t.Fatalf("instance file: %v", err)
	}
	if inst.ID != "qq-100001" || inst.Identity.UIN != 100001 || inst.Source.ProfileDir != "C:\\prof\\a" || inst.Source.AutoInject {
		t.Fatalf("instance = %+v", inst)
	}

	// A second discovery of the same uin refreshes nickname/profileDir only.
	acc2, created2, err := UpsertAccount(paths, 100001, "alpha-renamed", "C:\\prof\\new")
	if err != nil {
		t.Fatalf("re-upsert: %v", err)
	}
	if created2 {
		t.Fatal("known uin was duplicated")
	}
	if acc2.Nickname != "alpha-renamed" || acc2.ProfileDir != "C:\\prof\\new" || acc2.InstanceID != "qq-100001" {
		t.Fatalf("refreshed account = %+v", acc2)
	}
	reg, err := LoadRegistry(paths.Registry)
	if err != nil {
		t.Fatalf("registry: %v", err)
	}
	if len(reg.Accounts) != 1 {
		t.Fatalf("registry duplicated: %+v", reg.Accounts)
	}
	inst, err = LoadInstanceFile(paths.InstanceFile("qq-100001"))
	if err != nil {
		t.Fatal(err)
	}
	if inst.Source.ProfileDir != "C:\\prof\\new" || inst.Identity.Nickname != "alpha-renamed" {
		t.Fatalf("instance not refreshed: %+v", inst)
	}
}

// allocPorts counts ports declared by an instance file on disk even when no
// registry row mentions it (orphan file from an earlier attempt).
func TestAllocPortsScansDiskOrphans(t *testing.T) {
	paths := AtDir(t.TempDir())
	reg := NewRegistry()
	inst := defaultInstance()
	inst.ID = "qq-100001"
	inst.OneBot.HTTP.Port = 3000
	inst.OneBot.WS.Port = 3001
	if err := SaveInstanceFile(paths.InstanceFile("qq-100001"), &inst); err != nil {
		t.Fatal(err)
	}
	hp, wp := allocPorts(paths, reg)
	if hp != 3002 || wp != 3003 {
		t.Fatalf("ports = %d/%d, want 3002/3003", hp, wp)
	}
}

// allocPorts counts a disk file even when the registry row points at a
// different instance id that has no file on disk.
func TestAllocPortsIgnoresMissingRowTarget(t *testing.T) {
	paths := AtDir(t.TempDir())
	reg := &Registry{Version: RegistryVersion, Accounts: []Account{{UIN: 100001, InstanceID: "qq-ghost"}}}
	inst := defaultInstance()
	inst.ID = "qq-200002"
	inst.OneBot.HTTP.Port = 3000
	inst.OneBot.WS.Port = 3001
	if err := SaveInstanceFile(paths.InstanceFile("qq-200002"), &inst); err != nil {
		t.Fatal(err)
	}
	hp, wp := allocPorts(paths, reg)
	if hp != 3002 || wp != 3003 {
		t.Fatalf("ports = %d/%d, want 3002/3003", hp, wp)
	}
}

// UpsertAccount never leaves a fresh instance on a pair taken by a file that
// exists on disk but is not (yet) in the registry.
func TestUpsertAccountAvoidsTakenPorts(t *testing.T) {
	paths := AtDir(t.TempDir())
	if err := SaveRegistry(paths.Registry, NewRegistry()); err != nil {
		t.Fatal(err)
	}
	existing := defaultInstance()
	existing.ID = "qq-100001"
	existing.OneBot.HTTP.Port = 3000
	existing.OneBot.WS.Port = 3001
	if err := SaveInstanceFile(paths.InstanceFile("qq-100001"), &existing); err != nil {
		t.Fatal(err)
	}
	acc, _, err := UpsertAccount(paths, 200002, "beta", `C:\b`)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := LoadInstanceFile(paths.InstanceFile(acc.InstanceID))
	if err != nil {
		t.Fatal(err)
	}
	if inst.OneBot.HTTP.Port != 3002 || inst.OneBot.WS.Port != 3003 {
		t.Fatalf("ports = %d/%d, want 3002/3003", inst.OneBot.HTTP.Port, inst.OneBot.WS.Port)
	}
}

// Fresh accounts take pairs in steps of 2 across several registrations.
func TestUpsertAccountTakesNextPairs(t *testing.T) {
	paths := AtDir(t.TempDir())
	if err := SaveRegistry(paths.Registry, NewRegistry()); err != nil {
		t.Fatal(err)
	}
	want := [][2]int{{3000, 3001}, {3002, 3003}, {3004, 3005}}
	for i, uin := range []int64{100001, 200002, 999999999} {
		acc, created, err := UpsertAccount(paths, uin, fmt.Sprintf("nick-%d", uin), fmt.Sprintf(`C:\prof\%d`, uin))
		if err != nil {
			t.Fatalf("upsert uin=%d: %v", uin, err)
		}
		if !created {
			t.Fatalf("uin=%d was not created", uin)
		}
		inst, err := LoadInstanceFile(paths.InstanceFile(acc.InstanceID))
		if err != nil {
			t.Fatal(err)
		}
		if inst.Source.AutoInject {
			t.Fatalf("uin=%d must not auto-inject", uin)
		}
		if inst.OneBot.HTTP.Port != want[i][0] || inst.OneBot.WS.Port != want[i][1] {
			t.Fatalf("uin=%d ports = %d/%d, want %d/%d", uin, inst.OneBot.HTTP.Port, inst.OneBot.WS.Port, want[i][0], want[i][1])
		}
	}
}
