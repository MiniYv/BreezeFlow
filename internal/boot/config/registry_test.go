package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRegistryCRUD(t *testing.T) {
	r := NewRegistry()
	if r.Version != RegistryVersion || len(r.Accounts) != 0 {
		t.Fatalf("new registry = %+v", r)
	}
	if err := r.Add(Account{UIN: 100001, InstanceID: "qq-100001", AutoInject: false}); err != nil {
		t.Fatalf("add: %v", err)
	}
	if err := r.Add(Account{UIN: 200002, InstanceID: "qq-200002", AutoInject: true}); err != nil {
		t.Fatalf("add: %v", err)
	}
	// Duplicate uin must be rejected, not silently merged.
	if err := r.Add(Account{UIN: 100001, InstanceID: "qq-100001-dup"}); err == nil {
		t.Fatal("duplicate uin accepted")
	}
	if _, ok := r.FindByUIN(100001); !ok {
		t.Fatal("FindByUIN missed an added account")
	}
	if _, ok := r.FindByInstanceID("qq-200002"); !ok {
		t.Fatal("FindByInstanceID missed an added account")
	}
	if _, ok := r.FindByUIN(999999999); ok {
		t.Fatal("FindByUIN returned an absent account")
	}
	if !r.Update(Account{UIN: 100001, InstanceID: "qq-100001", AutoInject: true, Nickname: "alpha"}) {
		t.Fatal("Update missed an existing uin")
	}
	acc, _ := r.FindByUIN(100001)
	if !acc.AutoInject || acc.Nickname != "alpha" {
		t.Fatalf("updated account = %+v", acc)
	}
	if r.Update(Account{UIN: 999999999}) {
		t.Fatal("Update claimed to replace an absent uin")
	}
	if !r.Remove(100001) || len(r.Accounts) != 1 {
		t.Fatalf("remove left %+v", r.Accounts)
	}
	if r.Remove(100001) {
		t.Fatal("second remove of the same uin must return false")
	}
}

func TestRegistryRejectsZeroUIN(t *testing.T) {
	r := NewRegistry()
	if err := r.Add(Account{UIN: 0, InstanceID: "qq-0"}); err == nil {
		t.Fatal("zero uin accepted")
	}
}

func TestRegistryLoadSaveRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "registry.json")

	r, err := LoadRegistry(path)
	if err != nil || r.Version != RegistryVersion || len(r.Accounts) != 0 {
		t.Fatalf("missing load = %+v, %v", r, err)
	}
	// A missing load must not create the file.
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("missing LoadRegistry wrote the file")
	}

	// An empty file is an empty registry, not an error.
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadRegistry(path); err != nil {
		t.Fatalf("empty file load: %v", err)
	}

	r = NewRegistry()
	if err := r.Add(Account{UIN: 100001, InstanceID: "qq-100001", ProfileDir: "C:\\p\\a", AutoInject: false, Nickname: "alpha"}); err != nil {
		t.Fatal(err)
	}
	if err := SaveRegistry(path, r); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, err := LoadRegistry(path)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	acc, ok := got.FindByUIN(100001)
	if !ok || acc.InstanceID != "qq-100001" || acc.Nickname != "alpha" || acc.ProfileDir != "C:\\p\\a" {
		t.Fatalf("round-trip account = %+v", acc)
	}

	if err := os.WriteFile(path, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadRegistry(path); err == nil {
		t.Fatal("corrupt registry accepted")
	}
}

func TestRegistryLoadDedupsByUIN(t *testing.T) {
	path := filepath.Join(t.TempDir(), "registry.json")
	raw := `{"version":1,"accounts":[
	  {"uin":100001,"instanceId":"qq-100001","nickname":"first"},
	  {"uin":100001,"instanceId":"qq-100001-dup","nickname":"second"},
	  {"uin":200002,"instanceId":"qq-200002"}
	]}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := LoadRegistry(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(r.Accounts) != 2 {
		t.Fatalf("accounts = %+v", r.Accounts)
	}
	acc, ok := r.FindByUIN(100001)
	if !ok || acc.Nickname != "first" || acc.InstanceID != "qq-100001" {
		t.Fatalf("first row must win: %+v", acc)
	}
	if _, ok := r.FindByUIN(200002); !ok {
		t.Fatal("second unique row dropped")
	}
}

func TestRegistrySavePreservesIndentStyle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "registry.json")
	if err := SaveRegistry(path, NewRegistry()); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"accounts": []`) {
		t.Fatalf("registry content = %s", raw)
	}
}
