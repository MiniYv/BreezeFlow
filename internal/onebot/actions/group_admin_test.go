package actions

import (
	"testing"

	"obrt/internal/model"
)

// mustGroup calls one group-admin action and returns what the host received.
func mustGroup(t *testing.T, r *Registry, deps *fakeDeps, action string, params map[string]any) groupCall {
	t.Helper()
	before := len(deps.admin)
	res := call(t, r, action, params)
	if res.Failed() {
		t.Fatalf("%s: %+v", action, res)
	}
	if len(deps.admin) != before+1 {
		t.Fatalf("%s: host call missing, %d calls recorded", action, len(deps.admin))
	}
	got := deps.admin[len(deps.admin)-1]
	if want := adminOp[action]; got.op != want {
		t.Fatalf("%s must call the %s host method, got %s", action, want, got.op)
	}
	return got
}

// adminOp pins each action to the host method it is supposed to reach.
var adminOp = map[string]string{
	"set_group_kick":        "kick",
	"set_group_ban":         "ban",
	"set_group_whole_ban":   "whole_ban",
	"set_group_name":        "rename",
	"set_group_admin":       "admin",
	"set_group_leave":       "leave",
	"set_group_add_request": "request",
}

func TestGroupAdminBadParams(t *testing.T) {
	cases := []struct {
		action string
		params map[string]any
		why    string
	}{
		{"set_group_kick", map[string]any{"user_id": 10002}, "missing group_id"},
		{"set_group_kick", map[string]any{"group_id": 30001}, "missing user_id"},
		{"set_group_kick", map[string]any{"group_id": "abc", "user_id": 10002}, "group_id not a number"},
		{"set_group_ban", map[string]any{"user_id": 10002}, "missing group_id"},
		{"set_group_ban", map[string]any{"group_id": 30001}, "missing user_id"},
		{"set_group_ban", map[string]any{"group_id": 30001, "user_id": 10002, "duration": -5}, "negative duration"},
		{"set_group_whole_ban", map[string]any{}, "missing group_id"},
		{"set_group_whole_ban", map[string]any{"group_id": 30001, "enable": "maybe"}, "enable not a boolean"},
		{"set_group_name", map[string]any{"group_name": "x"}, "missing group_id"},
		{"set_group_name", map[string]any{"group_id": 30001}, "missing group_name"},
		{"set_group_admin", map[string]any{"user_id": 10002, "enable": true}, "missing group_id"},
		{"set_group_admin", map[string]any{"group_id": 30001, "enable": true}, "missing user_id"},
		{"set_group_leave", map[string]any{}, "missing group_id"},
		{"set_group_add_request", map[string]any{"approve": true}, "missing flag"},
		{"set_group_add_request", map[string]any{"flag": "", "approve": true}, "empty flag"},
		{"set_group_add_request", map[string]any{"flag": 12, "approve": true}, "flag not a string"},
	}

	deps := &fakeDeps{online: true}
	r := newRegistry(deps)
	for _, c := range cases {
		res := call(t, r, c.action, c.params)
		if res.Retcode != model.RetBadRequest {
			t.Fatalf("%s (%s): want 1400, got %+v", c.action, c.why, res)
		}
	}
	// A rejected request must never reach QQ, otherwise the wrong member gets hit.
	if len(deps.admin) != 0 {
		t.Fatalf("bad params reached the host: %+v", deps.admin)
	}
}

func TestSetGroupKickParams(t *testing.T) {
	deps := &fakeDeps{online: true}
	r := newRegistry(deps)

	c := mustGroup(t, r, deps, "set_group_kick", map[string]any{"group_id": 30001, "user_id": 10002})
	if c.groupID != 30001 || c.userID != 10002 || c.reject {
		t.Fatalf("default kick: %+v", c)
	}

	c = mustGroup(t, r, deps, "set_group_kick", map[string]any{
		"group_id": 30001, "user_id": 10003, "reject_add_request": true,
	})
	if c.userID != 10003 || !c.reject {
		t.Fatalf("reject_add_request must pass through: %+v", c)
	}
}

func TestSetGroupBanParams(t *testing.T) {
	deps := &fakeDeps{online: true}
	r := newRegistry(deps)

	c := mustGroup(t, r, deps, "set_group_ban", map[string]any{
		"group_id": 30001, "user_id": 10002, "duration": 600,
	})
	if c.groupID != 30001 || c.userID != 10002 || c.duration != 600 {
		t.Fatalf("ban: %+v", c)
	}

	// Zero means lift the ban, so it must survive as zero and not be defaulted.
	c = mustGroup(t, r, deps, "set_group_ban", map[string]any{
		"group_id": 30001, "user_id": 10002, "duration": 0,
	})
	if c.duration != 0 {
		t.Fatalf("zero duration must lift the ban: %+v", c)
	}
}

func TestSetGroupWholeBanParams(t *testing.T) {
	deps := &fakeDeps{online: true}
	r := newRegistry(deps)

	if c := mustGroup(t, r, deps, "set_group_whole_ban", map[string]any{
		"group_id": 30001, "enable": true,
	}); c.groupID != 30001 || !c.enable {
		t.Fatalf("whole ban on: %+v", c)
	}
	if c := mustGroup(t, r, deps, "set_group_whole_ban", map[string]any{
		"group_id": 30001, "enable": false,
	}); c.enable {
		t.Fatalf("whole ban off: %+v", c)
	}
}

func TestSetGroupNameParams(t *testing.T) {
	deps := &fakeDeps{online: true}
	r := newRegistry(deps)

	c := mustGroup(t, r, deps, "set_group_name", map[string]any{"group_id": 30001, "group_name": "renamed-group"})
	if c.groupID != 30001 || c.name != "renamed-group" {
		t.Fatalf("rename: %+v", c)
	}
}

func TestSetGroupAdminParams(t *testing.T) {
	deps := &fakeDeps{online: true}
	r := newRegistry(deps)

	c := mustGroup(t, r, deps, "set_group_admin", map[string]any{
		"group_id": 30001, "user_id": 10002, "enable": true,
	})
	if c.groupID != 30001 || c.userID != 10002 || !c.enable {
		t.Fatalf("grant admin: %+v", c)
	}

	c = mustGroup(t, r, deps, "set_group_admin", map[string]any{
		"group_id": 30001, "user_id": 10002, "enable": false,
	})
	if c.enable {
		t.Fatalf("revoke admin: %+v", c)
	}
}

func TestSetGroupLeaveParams(t *testing.T) {
	deps := &fakeDeps{online: true}
	r := newRegistry(deps)

	if c := mustGroup(t, r, deps, "set_group_leave", map[string]any{"group_id": 30001}); c.dismiss {
		t.Fatalf("leave defaults to quit: %+v", c)
	}
	if c := mustGroup(t, r, deps, "set_group_leave", map[string]any{
		"group_id": 30001, "is_dismiss": true,
	}); !c.dismiss {
		t.Fatalf("is_dismiss must map to dismiss: %+v", c)
	}
}

func TestSetGroupAddRequestParams(t *testing.T) {
	deps := &fakeDeps{online: true}
	r := newRegistry(deps)

	const flag = "10003|147|1"
	c := mustGroup(t, r, deps, "set_group_add_request", map[string]any{
		"flag": flag, "approve": true, "reason": "welcome",
	})
	if c.flag != flag || !c.enable || c.reason != "welcome" {
		t.Fatalf("approve: %+v", c)
	}

	// A rejection without a reason still has to reach QQ with an empty postscript.
	c = mustGroup(t, r, deps, "set_group_add_request", map[string]any{"flag": flag, "approve": false})
	if c.flag != flag || c.enable || c.reason != "" {
		t.Fatalf("reject: %+v", c)
	}
}
