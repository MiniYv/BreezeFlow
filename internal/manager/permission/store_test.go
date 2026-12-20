package permission

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"obrt/internal/model"
)

func testCatalog() []model.PermissionActionInfo {
	return []model.PermissionActionInfo{
		{Name: "get_status", Category: "info"},
		{Name: "get_login_info", Category: "info"},
		{Name: "bf_list_actions", Category: "bf"},
		{Name: "send_group_msg", Category: "msg"},
		{Name: "delete_msg", Category: "msg"},
	}
}

func TestDefaultGroupAllEnabled(t *testing.T) {
	g := DefaultGroup(testCatalog())
	if !g.Builtin || g.Deletable || g.ID != DefaultGroupID {
		t.Fatalf("default flags wrong: %+v", g)
	}
	if !g.DefaultLimitEnabled || g.DefaultLimit.Count != 60 || g.DefaultLimit.Window != WindowMinute {
		t.Fatalf("default limit wrong: %+v", g.DefaultLimit)
	}
	if !g.DefaultConcurrency.Enabled || g.DefaultConcurrency.Max != 2 {
		t.Fatalf("default concurrency wrong: %+v", g.DefaultConcurrency)
	}
	for _, a := range testCatalog() {
		ap, ok := g.Actions[a.Name]
		if !ok {
			t.Fatalf("action %s missing from default group", a.Name)
		}
		if model.IsLockedAction(a.Name) {
			if !ap.Enabled || ap.LimitEnabled {
				t.Fatalf("locked action %s policy wrong: %+v", a.Name, ap)
			}
			continue
		}
		if !ap.Enabled || !ap.LimitEnabled || !ap.InheritLimit {
			t.Fatalf("action %s not enabled by default: %+v", a.Name, ap)
		}
	}
}

func TestEnsureDefaultActionsSeedsOnce(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "permissions.json")
	st, err := Open(path, nil)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	st.SetActionCatalog(testCatalog)
	if err := st.EnsureDefaultActions(testCatalog()); err != nil {
		t.Fatalf("seed default group: %v", err)
	}
	def, _ := st.Group(DefaultGroupID)
	if _, ok := def.Actions["send_group_msg"]; !ok {
		t.Fatal("a freshly created default group must be seeded with the catalog")
	}
	// A switch the user turned off or removed must never come back.
	delete(def.Actions, "send_group_msg")
	def.Actions["delete_msg"] = model.ActionPermission{Enabled: false, InheritLimit: true, LimitEnabled: false}
	if _, err := st.UpdateGroup(DefaultGroupID, def); err != nil {
		t.Fatalf("trim default group: %v", err)
	}
	if err := st.EnsureDefaultActions(testCatalog()); err != nil {
		t.Fatalf("ensure after trim: %v", err)
	}
	assertTrimmedDefault(t, st)

	// The same contract holds after a restart: the file, not the catalog, wins.
	reopened, err := Open(path, nil)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	reopened.SetActionCatalog(testCatalog)
	if err := reopened.EnsureDefaultActions(testCatalog()); err != nil {
		t.Fatalf("ensure after reopen: %v", err)
	}
	assertTrimmedDefault(t, reopened)

	// An unseeded store waits for the real catalog instead of writing a locked
	// only default group that would deny every action from then on.
	late, err := Open(filepath.Join(dir, "late.json"), nil)
	if err != nil {
		t.Fatalf("open late: %v", err)
	}
	late.SetActionCatalog(testCatalog)
	if err := late.EnsureDefaultActions(nil); err != nil {
		t.Fatalf("ensure empty: %v", err)
	}
	if err := late.EnsureDefaultActions(testCatalog()); err != nil {
		t.Fatalf("ensure late catalog: %v", err)
	}
	lateDef, _ := late.Group(DefaultGroupID)
	for _, a := range testCatalog() {
		if _, ok := lateDef.Actions[a.Name]; !ok {
			t.Fatalf("late seeding dropped action %s", a.Name)
		}
	}
}

func assertTrimmedDefault(t *testing.T, st *Store) {
	t.Helper()
	def, ok := st.Group(DefaultGroupID)
	if !ok {
		t.Fatal("default group missing")
	}
	if _, ok := def.Actions["send_group_msg"]; ok {
		t.Fatal("removed action was resurrected in the default group")
	}
	if ap, ok := def.Actions["delete_msg"]; !ok || ap.Enabled {
		t.Fatalf("disabled action was resurrected: %+v", ap)
	}
	for _, locked := range model.LockedActions() {
		ap, ok := def.Actions[locked]
		if !ok || !ap.Enabled || ap.LimitEnabled {
			t.Fatalf("locked action %s must stay enabled and unlimited: %+v", locked, ap)
		}
	}
}

func TestCreateGroupCopiesDefaultWithoutResurrecting(t *testing.T) {
	st, err := Open("", nil)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	st.SetActionCatalog(testCatalog)
	if err := st.EnsureDefaultActions(testCatalog()); err != nil {
		t.Fatalf("seed: %v", err)
	}
	def, _ := st.Group(DefaultGroupID)
	def.Actions["delete_msg"] = model.ActionPermission{Enabled: false, InheritLimit: true, LimitEnabled: false}
	delete(def.Actions, "send_group_msg")
	if _, err := st.UpdateGroup(DefaultGroupID, def); err != nil {
		t.Fatalf("trim default: %v", err)
	}
	created, err := st.CreateGroup("copy", "")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, ok := created.Actions["send_group_msg"]; ok {
		t.Fatal("new group resurrected an action the default group dropped")
	}
	if ap, ok := created.Actions["delete_msg"]; !ok || ap.Enabled {
		t.Fatalf("new group must copy the disabled switch: %+v", ap)
	}
}

func TestOpenCreatesAndPersistsGroups(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config", "permissions.json")
	st, err := Open(path, nil)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("permissions file not created: %v", err)
	}
	st.SetActionCatalog(testCatalog)
	if err := st.EnsureDefaultActions(testCatalog()); err != nil {
		t.Fatalf("ensure actions: %v", err)
	}
	def, _ := st.Group("default")
	for _, a := range testCatalog() {
		if ap, ok := def.Actions[a.Name]; !ok || !ap.Enabled {
			t.Fatalf("default action %s not enabled: %+v", a.Name, ap)
		}
	}
	created, err := st.CreateGroup("ops", "operations")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if created.ID == DefaultGroupID || created.Builtin || !created.Deletable || created.Name != "ops" {
		t.Fatalf("created group wrong: %+v", created)
	}
	for _, a := range testCatalog() {
		if ap, ok := created.Actions[a.Name]; !ok || !ap.Enabled {
			t.Fatalf("new group missing action %s: %+v", a.Name, ap)
		}
	}
	created.Name = "ops2"
	created.DefaultLimit = model.RateLimit{Count: 300, Window: WindowHour}
	if _, err := st.UpdateGroup(created.ID, created); err != nil {
		t.Fatalf("update: %v", err)
	}
	reopened, err := Open(path, nil)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	got, ok := reopened.Group(created.ID)
	if !ok || got.Name != "ops2" || got.DefaultLimit.Count != 300 || got.DefaultLimit.Window != WindowHour {
		t.Fatalf("round trip failed: %+v", got)
	}
}

func TestDeleteDefaultGroupRejected(t *testing.T) {
	st, err := Open("", nil)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := st.DeleteGroup(DefaultGroupID, true); !errors.Is(err, ErrDefaultGroup) {
		t.Fatalf("delete default err=%v", err)
	}
	created, err := st.CreateGroup("temp", "")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := st.DeleteGroup(created.ID, false); err != nil {
		t.Fatalf("delete unbound: %v", err)
	}
	if _, ok := st.Group(created.ID); ok {
		t.Fatal("group still present after delete")
	}
}

func TestAllUncheckedGroupSaveAllowed(t *testing.T) {
	svc, _ := newTestService(t, Options{})
	setAction(t, svc, DefaultGroupID, "send_group_msg", model.ActionPermission{Enabled: false, LimitEnabled: false})
	setAction(t, svc, DefaultGroupID, "delete_msg", model.ActionPermission{Enabled: false, LimitEnabled: false})
	p := externalPrincipal("i1", "s1", DefaultGroupID)
	if lease, dec := beginWith(t, svc, p, "send_group_msg"); lease != nil || dec.Retcode != RetPermissionDenied {
		t.Fatalf("disabled action not denied: dec=%+v", dec)
	}
	if lease, dec := beginWith(t, svc, p, "delete_msg"); lease != nil || dec.Retcode != RetPermissionDenied {
		t.Fatalf("disabled action not denied: dec=%+v", dec)
	}
	if lease, dec := beginWith(t, svc, p, "get_status"); lease == nil {
		t.Fatalf("locked action must stay usable: %+v", dec)
	} else {
		lease.Finish(0)
	}
}

func TestLockedActionTamperImmunity(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "permissions.json")
	raw := map[string]any{
		"version": 1,
		"groups": []map[string]any{{
			"id": "default", "name": "default", "builtin": true, "deletable": false,
			"actions": map[string]any{
				"get_status":     map[string]any{"enabled": false, "inheritLimit": false, "limitEnabled": true, "limit": map[string]any{"count": 5, "window": "1m"}},
				"get_login_info": map[string]any{"enabled": false},
				"send_group_msg": map[string]any{"enabled": true, "inheritLimit": false, "limitEnabled": false},
			},
			"defaultLimitEnabled": true,
			"defaultLimit":        map[string]any{"count": 60, "window": "1m"},
			"defaultConcurrency":  map[string]any{"enabled": true, "max": 2},
		}},
	}
	data, _ := json.Marshal(raw)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write tampered config: %v", err)
	}
	svc, _ := newTestService(t, Options{Path: path})
	g, ok := svc.Store().Group(DefaultGroupID)
	if !ok {
		t.Fatal("default group missing")
	}
	if ap := g.Actions["get_status"]; !ap.Enabled || ap.LimitEnabled {
		t.Fatalf("tampered locked policy was not normalized: %+v", ap)
	}
	if ap := g.Actions["get_login_info"]; !ap.Enabled || ap.LimitEnabled {
		t.Fatalf("tampered locked policy was not normalized: %+v", ap)
	}
	p := externalPrincipal("i1", "s1", DefaultGroupID)
	for i := 0; i < 50; i++ {
		lease, dec := beginWith(t, svc, p, "get_status")
		if lease == nil {
			t.Fatalf("locked action denied after tamper: %+v", dec)
		}
		lease.Finish(0)
	}
	if lease, dec := beginWith(t, svc, p, "get_login_info"); lease == nil {
		t.Fatalf("locked action denied after tamper: %+v", dec)
	} else {
		lease.Finish(0)
	}
	// Locked actions must not consume the shared rate bucket.
	updateGroup(t, svc, DefaultGroupID, func(g *model.PermissionGroup) {
		g.Actions["send_group_msg"] = model.ActionPermission{Enabled: true, LimitEnabled: true, InheritLimit: false, Limit: model.RateLimit{Count: 5, Window: WindowMinute}}
	})
	for i := 0; i < 5; i++ {
		lease, dec := beginWith(t, svc, p, "send_group_msg")
		if lease == nil {
			t.Fatalf("send %d denied: %+v", i, dec)
		}
		lease.Finish(0)
	}
	if lease, dec := beginWith(t, svc, p, "send_group_msg"); lease != nil || dec.Retcode != RetRateLimited {
		t.Fatalf("expected rate limited, got lease=%v dec=%+v", lease != nil, dec)
	}

	// API attempts to disable or limit locked actions are rejected.
	g, _ = svc.Store().Group(DefaultGroupID)
	g.Actions["get_status"] = model.ActionPermission{Enabled: false, LimitEnabled: false}
	if _, err := svc.Store().UpdateGroup(DefaultGroupID, g); !errors.Is(err, ErrLockedAction) {
		t.Fatalf("disable locked action err=%v", err)
	}
	g, _ = svc.Store().Group(DefaultGroupID)
	g.Actions["get_status"] = model.ActionPermission{Enabled: true, LimitEnabled: true, Limit: model.RateLimit{Count: 5, Window: WindowMinute}}
	if _, err := svc.Store().UpdateGroup(DefaultGroupID, g); !errors.Is(err, ErrLockedAction) {
		t.Fatalf("limit locked action err=%v", err)
	}
}

func TestBindingsMCPAndDeleteProtection(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "permissions.json")
	st, err := Open(path, nil)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	g, err := st.CreateGroupFor(model.GroupProtocolMCP, "bound", "")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := st.SetMCPPermissionGroup(g.ID); err != nil {
		t.Fatalf("set mcp group: %v", err)
	}
	st.ReplaceInstanceBindings("i1", map[string]string{"s1": g.ID, "s2": g.ID})
	st.ReplaceInstanceBindings("i2", map[string]string{"s3": g.ID})
	if got := st.BindingCount(g.ID); got != 4 {
		t.Fatalf("binding count=%d want 4", got)
	}
	if counts := st.ServerCounts(); counts[g.ID] != 3 {
		t.Fatalf("server counts=%v", counts)
	}
	if bindings := st.Bindings(g.ID); len(bindings) != 4 {
		t.Fatalf("bindings=%v", bindings)
	}
	if err := st.DeleteGroup(g.ID, false); !errors.Is(err, ErrGroupInUse) {
		t.Fatalf("bound delete err=%v", err)
	}
	if err := st.DeleteGroup(g.ID, true); err != nil {
		t.Fatalf("forced delete: %v", err)
	}
	if _, ok := st.Group(g.ID); ok {
		t.Fatal("group still present")
	}
	if st.MCPPermissionGroup() != g.ID {
		t.Fatalf("mcp binding changed unexpectedly: %q", st.MCPPermissionGroup())
	}
	if err := st.SetMCPPermissionGroup("does-not-exist"); !errors.Is(err, ErrGroupNotFound) {
		t.Fatalf("missing group err=%v", err)
	}
	if err := st.SetMCPPermissionGroup(""); err != nil {
		t.Fatalf("reset mcp group: %v", err)
	}
	if st.MCPPermissionGroup() != model.MCPDefaultGroupID {
		t.Fatalf("empty mcp group should reset to default, got %q", st.MCPPermissionGroup())
	}
	// Instance replacement removes old keys of that instance only.
	st.ReplaceInstanceBindings("i1", map[string]string{"s9": DefaultGroupID})
	if counts := st.ServerCounts(); counts[g.ID] != 1 || counts[DefaultGroupID] != 1 {
		t.Fatalf("counts after replace=%v", counts)
	}
	st.RemoveInstanceBindings("i2")
	if counts := st.ServerCounts(); counts[g.ID] != 0 || counts[DefaultGroupID] != 1 {
		t.Fatalf("counts after remove=%v", counts)
	}
}

func TestStoreRejectsInvalidLimits(t *testing.T) {
	st, err := Open("", nil)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	g, _ := st.Group(DefaultGroupID)
	g.Actions["send_group_msg"] = model.ActionPermission{Enabled: true, LimitEnabled: true, InheritLimit: false, Limit: model.RateLimit{Count: 61, Window: WindowMinute}}
	if _, err := st.UpdateGroup(DefaultGroupID, g); !errors.Is(err, ErrInvalidGroup) {
		t.Fatalf("61/min err=%v", err)
	}
	g, _ = st.Group(DefaultGroupID)
	g.Actions["send_group_msg"] = model.ActionPermission{Enabled: true, LimitEnabled: true, InheritLimit: false, Limit: model.RateLimit{Count: 1, Window: "1s"}}
	if _, err := st.UpdateGroup(DefaultGroupID, g); !errors.Is(err, ErrInvalidGroup) {
		t.Fatalf("1s window err=%v", err)
	}
	g, _ = st.Group(DefaultGroupID)
	g.DefaultConcurrency = model.ConcurrencyLimit{Enabled: true, Max: 5}
	if _, err := st.UpdateGroup(DefaultGroupID, g); !errors.Is(err, ErrInvalidGroup) {
		t.Fatalf("concurrency 5 err=%v", err)
	}
	if _, err := st.UpdateGroup("missing", g); !errors.Is(err, ErrGroupNotFound) {
		t.Fatalf("missing group err=%v", err)
	}
	if _, err := st.CreateGroup("", ""); !errors.Is(err, ErrInvalidGroup) {
		t.Fatalf("empty name err=%v", err)
	}
}

func TestStoreConcurrentUpdatesAndReads(t *testing.T) {
	svc, _ := newTestService(t, Options{})
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				g, ok := svc.Store().Group(DefaultGroupID)
				if !ok {
					t.Errorf("default group missing")
					return
				}
				g.Description = "rev"
				g.Actions["send_group_msg"] = model.ActionPermission{
					Enabled: j%2 == 0, LimitEnabled: false,
				}
				if _, err := svc.Store().UpdateGroup(DefaultGroupID, g); err != nil {
					t.Errorf("concurrent update: %v", err)
					return
				}
				_ = svc.Store().Groups()
				_ = svc.Store().Enabled(DefaultGroupID, "send_group_msg")
			}
		}(i)
	}
	wg.Wait()
}
