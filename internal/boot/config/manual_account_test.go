package config

import (
	"path/filepath"
	"testing"
)

func TestManualAccountWritesCompatibleRegistryAndInstance(t *testing.T) {
	root := t.TempDir()
	paths := For(root)
	if err := EnsureDir(paths.Dir); err != nil {
		t.Fatal(err)
	}
	profile := filepath.Join(root, "qq-profiles", "qq-300003")
	acc, created, err := UpsertAccount(paths, 300003, "gamma", profile)
	if err != nil || !created {
		t.Fatalf("upsert: created=%v err=%v", created, err)
	}
	if acc.InstanceID != "qq-300003" || acc.ProfileDir != profile || acc.AutoInject {
		t.Fatalf("unexpected registry account: %+v", acc)
	}
	reg, err := LoadRegistry(paths.Registry)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := reg.FindByUIN(300003); !ok || got.InstanceID != acc.InstanceID || got.ProfileDir != profile {
		t.Fatalf("registry missing manual account: %+v %v", got, ok)
	}
	inst, err := LoadInstanceFile(paths.InstanceFile(acc.InstanceID))
	if err != nil {
		t.Fatal(err)
	}
	if inst.ID != acc.InstanceID || inst.Identity.UIN != 300003 || inst.Source.Kind != "qq" {
		t.Fatalf("unexpected instance file: %+v", inst)
	}
	if inst.Source.ProfileDir != profile || inst.Source.AutoInject {
		t.Fatalf("unexpected source: %+v", inst.Source)
	}
	if inst.OneBot.HTTP.Port != 0 || inst.OneBot.WS.Port != 0 || inst.OneBot.HTTP.Enabled || inst.OneBot.WS.Enabled {
		t.Fatalf("manual account must start with empty disabled ports: %+v %+v", inst.OneBot.HTTP, inst.OneBot.WS)
	}
	// Adding the same uin refreshes instead of creating a duplicate.
	if _, created2, err := UpsertAccount(paths, 300003, "gamma2", profile); err != nil || created2 {
		t.Fatalf("second upsert: created=%v err=%v", created2, err)
	}
}
