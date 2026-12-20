package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"obrt/internal/model"
)

func TestDefaultPermissions(t *testing.T) {
	f := DefaultPermissions()
	if f.Version != PermissionsVersion {
		t.Fatalf("version = %d", f.Version)
	}
	if len(f.Groups) != 2 {
		t.Fatalf("groups = %d, want 2 protocol defaults", len(f.Groups))
	}
	g := f.Groups[0]
	if g.ID != model.DefaultGroupID || !g.Builtin || g.Deletable {
		t.Fatalf("default group header = %+v", g)
	}
	if g.Name != model.DefaultGroupName {
		t.Fatalf("default group name = %q", g.Name)
	}
	if !g.DefaultLimitEnabled || g.DefaultLimit.Count != model.DefaultRateCount || g.DefaultLimit.Window != model.DefaultRateWindow {
		t.Fatalf("default limit = %v %+v", g.DefaultLimitEnabled, g.DefaultLimit)
	}
	if !g.DefaultConcurrency.Enabled || g.DefaultConcurrency.Max != model.DefaultEndpointConcurrency {
		t.Fatalf("default concurrency = %+v", g.DefaultConcurrency)
	}

	known := KnownActionNames()
	if len(g.Actions) != len(known) {
		t.Fatalf("default actions = %d, known = %d", len(g.Actions), len(known))
	}
	locked := map[string]bool{}
	for _, name := range model.LockedActions() {
		locked[name] = true
		if _, ok := g.Actions[name]; !ok {
			t.Fatalf("locked action %q missing from default group", name)
		}
	}
	for name := range known {
		ap, ok := g.Actions[name]
		if !ok {
			t.Fatalf("known action %q missing from default group", name)
		}
		if !ap.Enabled {
			t.Fatalf("action %q must be enabled in the default group", name)
		}
		if locked[name] {
			if ap.LimitEnabled || ap.InheritLimit {
				t.Fatalf("locked action %q must be unlimited: %+v", name, ap)
			}
			continue
		}
		if !ap.LimitEnabled || !ap.InheritLimit {
			t.Fatalf("selectable action %q must inherit the group limit: %+v", name, ap)
		}
	}
	if err := f.Validate(); err != nil {
		t.Fatalf("default permissions invalid: %v", err)
	}
}

func TestPermissionsRoundTripMultipleGroups(t *testing.T) {
	f := DefaultPermissions()
	custom := model.PermissionGroup{
		ID:                  "ops",
		Name:                "Ops",
		Description:         "operations",
		Protocol:            model.GroupProtocolOneBot,
		Builtin:             false,
		Deletable:           true,
		DefaultLimitEnabled: false,
		DefaultLimit:        model.RateLimit{Count: 300, Window: model.WindowHour},
		DefaultConcurrency:  model.ConcurrencyLimit{Enabled: false, Max: 2},
		Actions: map[string]model.ActionPermission{
			"get_cookies": {
				Enabled: true, InheritLimit: false, LimitEnabled: true,
				Limit: model.RateLimit{Count: 10, Window: model.WindowMinute},
			},
			"send_group_msg": {
				Enabled: false, InheritLimit: true, LimitEnabled: false,
				Limit: model.RateLimit{Count: 60, Window: model.WindowMinute},
			},
			"get_friend_list": {
				Enabled: true, InheritLimit: true, LimitEnabled: true,
				Limit: model.RateLimit{Count: 30, Window: model.WindowMinute},
			},
			"get_login_info": {
				Enabled: true, InheritLimit: false, LimitEnabled: false,
				Limit: model.RateLimit{Count: 60, Window: model.WindowMinute},
			},
		},
	}
	f.Groups = append(f.Groups, custom)
	if err := f.Validate(); err != nil {
		t.Fatalf("multi-group file invalid: %v", err)
	}

	path := filepath.Join(t.TempDir(), PermissionsFileName)
	if err := SavePermissions(path, f); err != nil {
		t.Fatalf("save: %v", err)
	}
	loaded, err := LoadPermissions(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if !reflect.DeepEqual(loaded, f) {
		t.Fatalf("round-trip mismatch:\n got %+v\nwant %+v", loaded, f)
	}
	g, ok := loaded.Group("ops")
	if !ok {
		t.Fatal("ops group missing after load")
	}
	if ap := g.Actions["get_cookies"]; !ap.LimitEnabled || ap.InheritLimit || ap.Limit.Count != 10 {
		t.Fatalf("custom limit not preserved: %+v", ap)
	}
	if ap := g.Actions["send_group_msg"]; ap.Enabled || !ap.InheritLimit || ap.LimitEnabled {
		t.Fatalf("disabled/inherit action not preserved: %+v", ap)
	}
	if ap := g.Actions["get_friend_list"]; !ap.Enabled || !ap.InheritLimit || !ap.LimitEnabled {
		t.Fatalf("inherit action not preserved: %+v", ap)
	}
	if ap := g.Actions["get_login_info"]; !ap.Enabled || ap.InheritLimit || ap.LimitEnabled {
		t.Fatalf("locked entry not preserved: %+v", ap)
	}
	if loaded.DefaultGroup() == nil {
		t.Fatal("DefaultGroup lookup failed")
	}
	if _, ok := loaded.Group("missing"); ok {
		t.Fatal("missing group reported present")
	}

	clone := loaded.Clone()
	clone.Groups[1].Actions["get_cookies"] = model.ActionPermission{Enabled: true, LimitEnabled: false}
	if loaded.Groups[1].Actions["get_cookies"].LimitEnabled != true {
		t.Fatal("Clone shares the actions map")
	}
}

func TestPermissionsValidationRejects(t *testing.T) {
	setAction := func(f *PermissionsFile, name string, ap model.ActionPermission) {
		f.Groups[0].Actions[name] = ap
	}
	cases := []struct {
		name   string
		mutate func(*PermissionsFile)
	}{
		{"unsupported version", func(f *PermissionsFile) { f.Version = 2 }},
		{"default missing", func(f *PermissionsFile) {
			f.Groups[0].ID = "other"
			f.Groups[0].Deletable = true
		}},
		{"duplicate group", func(f *PermissionsFile) {
			f.Groups = append(f.Groups, *f.DefaultGroup())
		}},
		{"default not builtin", func(f *PermissionsFile) { f.Groups[0].Builtin = false }},
		{"default deletable", func(f *PermissionsFile) { f.Groups[0].Deletable = true }},
		{"default invalid limit", func(f *PermissionsFile) {
			f.Groups[0].DefaultLimit = model.RateLimit{Count: 4, Window: model.WindowMinute}
		}},
		{"default invalid concurrency", func(f *PermissionsFile) {
			f.Groups[0].DefaultConcurrency = model.ConcurrencyLimit{Enabled: true, Max: 5}
		}},
		{"locked disabled", func(f *PermissionsFile) {
			ap := f.Groups[0].Actions["get_login_info"]
			ap.Enabled = false
			setAction(f, "get_login_info", ap)
		}},
		{"locked limit enabled", func(f *PermissionsFile) {
			setAction(f, "get_login_info", model.ActionPermission{Enabled: true, LimitEnabled: true, Limit: model.RateLimit{Count: 60, Window: model.WindowMinute}})
		}},
		{"unknown action", func(f *PermissionsFile) {
			setAction(f, "not_a_real_action", model.ActionPermission{Enabled: true, LimitEnabled: false})
		}},
		{"invalid window", func(f *PermissionsFile) {
			setAction(f, "get_cookies", model.ActionPermission{Enabled: true, InheritLimit: false, LimitEnabled: true, Limit: model.RateLimit{Count: 30, Window: "1s"}})
		}},
		{"negative count", func(f *PermissionsFile) {
			setAction(f, "get_cookies", model.ActionPermission{Enabled: true, InheritLimit: false, LimitEnabled: true, Limit: model.RateLimit{Count: -5, Window: model.WindowMinute}})
		}},
		{"below minute minimum", func(f *PermissionsFile) {
			setAction(f, "get_cookies", model.ActionPermission{Enabled: true, InheritLimit: false, LimitEnabled: true, Limit: model.RateLimit{Count: 4, Window: model.WindowMinute}})
		}},
		{"above hour maximum", func(f *PermissionsFile) {
			setAction(f, "get_cookies", model.ActionPermission{Enabled: true, InheritLimit: false, LimitEnabled: true, Limit: model.RateLimit{Count: 3601, Window: model.WindowHour}})
		}},
		{"custom limit missing", func(f *PermissionsFile) {
			setAction(f, "get_cookies", model.ActionPermission{Enabled: true, InheritLimit: false, LimitEnabled: true})
		}},
	}
	for _, c := range cases {
		f := DefaultPermissions()
		c.mutate(f)
		if err := f.Validate(); err == nil {
			t.Fatalf("%s: invalid permissions accepted", c.name)
		}
	}

	// All selectable actions disabled is still valid; the UI warns instead.
	f := DefaultPermissions()
	for name, ap := range f.Groups[0].Actions {
		if model.IsLockedAction(name) {
			continue
		}
		ap.Enabled = false
		f.Groups[0].Actions[name] = ap
	}
	if err := f.Validate(); err != nil {
		t.Fatalf("all-unchecked group must validate: %v", err)
	}

	// Disabled group default limit with zero limit is valid.
	g := DefaultPermissions()
	g.Groups[0].DefaultLimitEnabled = false
	g.Groups[0].DefaultLimit = model.RateLimit{}
	if err := g.Validate(); err != nil {
		t.Fatalf("disabled group default limit invalid: %v", err)
	}

	var nilFile *PermissionsFile
	if err := nilFile.Validate(); err == nil {
		t.Fatal("nil permissions file accepted")
	}
	if nilFile.Clone() != nil {
		t.Fatal("nil clone must stay nil")
	}
}

func TestLoadPermissionsTamperedLockedActionIsForced(t *testing.T) {
	f := DefaultPermissions()
	g := &f.Groups[0]
	g.Builtin = false
	g.Deletable = true
	ap := g.Actions["get_login_info"]
	ap.Enabled = false
	ap.InheritLimit = true
	ap.LimitEnabled = true
	ap.Limit = model.RateLimit{Count: 5, Window: model.WindowMinute}
	g.Actions["get_login_info"] = ap

	raw, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), PermissionsFileName)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadPermissions(path)
	if err != nil {
		t.Fatalf("tampered locked action must load: %v", err)
	}
	lg := loaded.DefaultGroup()
	if lg == nil || !lg.Builtin || lg.Deletable {
		t.Fatalf("default group flags not restored: %+v", lg)
	}
	lap := lg.Actions["get_login_info"]
	if !lap.Enabled || lap.InheritLimit || lap.LimitEnabled {
		t.Fatalf("locked action not restored: %+v", lap)
	}
	if !loaded.Groups[0].ActionEnabled("get_login_info") {
		t.Fatal("locked action must stay enabled")
	}
}

func TestLoadPermissionsMissingAndMalformed(t *testing.T) {
	missing := filepath.Join(t.TempDir(), PermissionsFileName)
	f, err := LoadPermissions(missing)
	if err != nil {
		t.Fatalf("missing file: %v", err)
	}
	if f.DefaultGroup() == nil {
		t.Fatal("missing file did not yield default group")
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatal("LoadPermissions must not create the file")
	}

	bad := filepath.Join(t.TempDir(), PermissionsFileName)
	if err := os.WriteFile(bad, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadPermissions(bad); err == nil {
		t.Fatal("malformed permissions file accepted")
	}
	unknown := DefaultPermissions()
	unknown.Groups[0].Actions["bogus_action"] = model.ActionPermission{Enabled: true, LimitEnabled: false}
	raw, err := json.Marshal(unknown)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bad, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadPermissions(bad); err == nil {
		t.Fatal("unknown action accepted on load")
	}
}
