package actions

import (
	"context"
	"reflect"
	"testing"

	"obrt/internal/model"
)

func TestLockedActionsMatchRegistry(t *testing.T) {
	want := []string{
		"get_login_info",
		"get_status",
		"get_version_info",
		"can_send_image",
		"can_send_record",
		"bf_list_actions",
		"bf_api_type",
	}
	got := LockedActionNames()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("LockedActionNames() = %v, want %v", got, want)
	}
	if !reflect.DeepEqual(got, model.LockedActions()) {
		t.Fatal("actions and model locked lists diverged")
	}
	got[0] = "mutated"
	if LockedActionNames()[0] != want[0] {
		t.Fatal("LockedActionNames returned an alias of the internal list")
	}

	registered := make(map[string]bool)
	for _, d := range DescribeAll() {
		registered[d.Name] = true
	}
	for _, name := range want {
		if !registered[name] {
			t.Fatalf("locked action %q is not registered", name)
		}
		if !IsLockedAction(name) {
			t.Fatalf("IsLockedAction(%q) = false", name)
		}
	}
	for _, name := range []string{"get_cookies", "send_group_msg", "get_friend_list", "delete_msg"} {
		if !registered[name] {
			t.Fatalf("expected action %q to be registered", name)
		}
		if IsLockedAction(name) {
			t.Fatalf("action %q must not be locked", name)
		}
	}
}

func TestActionCatalogPermissionMetadata(t *testing.T) {
	docs := DescribeAll()
	catalog := annotateActionCatalog(actionCatalog(docDeps{}))
	if len(catalog) != len(docs) {
		t.Fatalf("catalog has %d entries, docs %d", len(catalog), len(docs))
	}
	seen := make(map[string]bool, len(catalog))
	lockedCount := 0
	for _, entry := range catalog {
		name, ok := entry["name"].(string)
		if !ok || name == "" {
			t.Fatalf("catalog entry missing name: %+v", entry)
		}
		if seen[name] {
			t.Fatalf("duplicate catalog entry %q", name)
		}
		seen[name] = true
		locked, ok := entry["locked"].(bool)
		if !ok {
			t.Fatalf("catalog entry %q missing locked metadata", name)
		}
		selectable, ok := entry["selectable"].(bool)
		if !ok {
			t.Fatalf("catalog entry %q missing selectable metadata", name)
		}
		if want := model.IsLockedAction(name); locked != want {
			t.Fatalf("catalog entry %q locked=%v want %v", name, locked, want)
		}
		if selectable == locked {
			t.Fatalf("catalog entry %q selectable=%v locked=%v", name, selectable, locked)
		}
		if locked {
			lockedCount++
		}
	}
	for _, d := range docs {
		if !seen[d.Name] {
			t.Fatalf("registered action %q missing from catalog", d.Name)
		}
	}
	if lockedCount != len(model.LockedActions()) {
		t.Fatalf("catalog locked count = %d, want %d", lockedCount, len(model.LockedActions()))
	}
}

func TestBfListActionsReturnsPermissionMetadata(t *testing.T) {
	reg := Build(docDeps{})
	entry, ok := reg.Resolve("bf_list_actions")
	if !ok {
		t.Fatal("bf_list_actions is not registered")
	}
	res := entry.Handler(context.Background(), nil)
	if res.Failed() {
		t.Fatalf("bf_list_actions failed: %+v", res)
	}
	data, ok := res.Data.(map[string]any)
	if !ok {
		t.Fatalf("bf_list_actions data type = %T", res.Data)
	}
	entries, ok := data["actions"].([]map[string]any)
	if !ok {
		t.Fatalf("bf_list_actions actions type = %T", data["actions"])
	}
	if len(entries) != len(DescribeAll()) {
		t.Fatalf("bf_list_actions returned %d actions, want %d", len(entries), len(DescribeAll()))
	}
	for _, entry := range entries {
		name, _ := entry["name"].(string)
		locked, ok := entry["locked"].(bool)
		if !ok || locked != model.IsLockedAction(name) {
			t.Fatalf("bf_list_actions entry %q locked = %v, %v", name, entry["locked"], ok)
		}
		if _, ok := entry["selectable"].(bool); !ok {
			t.Fatalf("bf_list_actions entry %q missing selectable", name)
		}
	}
}

func TestDescribePermissionActions(t *testing.T) {
	docs := DescribeAll()
	infos := DescribePermissionActions()
	if len(infos) != len(docs) {
		t.Fatalf("DescribePermissionActions = %d, docs = %d", len(infos), len(docs))
	}
	for i, info := range infos {
		d := docs[i]
		if info.Name != d.Name || info.Category != d.Category || info.Summary != d.Summary {
			t.Fatalf("info[%d] = %+v, doc = %+v", i, info, d)
		}
		if info.Locked != model.IsLockedAction(d.Name) {
			t.Fatalf("info[%d] locked mismatch for %s", i, d.Name)
		}
	}
	if ActionPermissionInfo(Doc{Name: "get_status"}).Locked != true {
		t.Fatal("get_status must report locked")
	}
	if ActionPermissionInfo(Doc{Name: "get_cookies"}).Locked != false {
		t.Fatal("get_cookies must not report locked")
	}
}

func TestNoHandWrittenPermissionParams(t *testing.T) {
	forbidden := map[string]bool{
		"confirm":           true,
		"requireConfirm":    true,
		"permissionGroupId": true,
		"rateLimit":         true,
		"limitEnabled":      true,
		"inheritLimit":      true,
	}
	for _, d := range DescribeAll() {
		for _, p := range d.Params {
			if forbidden[p.Name] {
				t.Fatalf("action %q declares permission parameter %q", d.Name, p.Name)
			}
		}
	}
}
