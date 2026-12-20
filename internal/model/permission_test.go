package model

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
)

func TestLockedActionsContract(t *testing.T) {
	want := []string{
		"get_login_info",
		"get_status",
		"get_version_info",
		"can_send_image",
		"can_send_record",
		"bf_list_actions",
		"bf_api_type",
	}
	got := LockedActions()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("LockedActions() = %v, want %v", got, want)
	}
	got[0] = "mutated"
	if LockedActions()[0] != want[0] {
		t.Fatal("LockedActions returned an alias of the internal list")
	}
	for _, name := range want {
		if !IsLockedAction(name) || !LockedAction(name) {
			t.Fatalf("%s must be locked", name)
		}
	}
	for _, name := range []string{"get_cookies", "send_group_msg", "get_friend_list", "delete_msg", ""} {
		if IsLockedAction(name) {
			t.Fatalf("%s must not be locked", name)
		}
	}
}

func TestPrincipalContextRoundTrip(t *testing.T) {
	p := Principal{
		Protocol:          ProtocolMCP,
		InstanceID:        "main",
		EndpointID:        "mcp",
		PermissionGroupID: "group-a",
		Internal:          true,
	}
	ctx := WithPrincipal(context.Background(), p)
	got, ok := PrincipalFrom(ctx)
	if !ok || got != p {
		t.Fatalf("PrincipalFrom = %+v, %v; want %+v", got, ok, p)
	}
	if _, ok := PrincipalFrom(context.Background()); ok {
		t.Fatal("empty context must not carry a principal")
	}
	if _, ok := PrincipalFrom(nil); ok {
		t.Fatal("nil context must not carry a principal")
	}
	nilCtx := WithPrincipal(nil, Principal{Protocol: ProtocolOneBotHTTP})
	if _, ok := PrincipalFrom(nilCtx); !ok {
		t.Fatal("WithPrincipal(nil, p) must work")
	}

	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatalf("marshal principal: %v", err)
	}
	var decoded Principal
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal principal: %v", err)
	}
	if decoded.Internal {
		t.Fatal("internal flag must never be settable from JSON")
	}
}

func TestPrincipalHelpers(t *testing.T) {
	p := Principal{}
	if p.EffectiveGroupID() != DefaultGroupID {
		t.Fatalf("empty group id = %q", p.EffectiveGroupID())
	}
	p.PermissionGroupID = "custom"
	if p.EffectiveGroupID() != "custom" {
		t.Fatalf("custom group id = %q", p.EffectiveGroupID())
	}
	p.EndpointID = "server-1"
	if got := p.BucketKey("get_cookies"); got != "server-1|get_cookies" {
		t.Fatalf("BucketKey = %q", got)
	}
	p.EndpointID = ""
	p.InstanceID = "main"
	if got := p.BucketKey("get_cookies"); got != "main|get_cookies" {
		t.Fatalf("BucketKey fallback = %q", got)
	}
}

func TestRateLimitBoundsAndValidation(t *testing.T) {
	cases := []struct {
		window        string
		min, max, stp int
	}{
		{WindowMinute, 5, 60, 1},
		{WindowHour, 300, 3600, 60},
		{WindowDay, 7200, 86400, 1440},
	}
	for _, c := range cases {
		min, max, step, ok := RateLimitBounds(c.window)
		if !ok || min != c.min || max != c.max || step != c.stp {
			t.Fatalf("RateLimitBounds(%q) = %d,%d,%d,%v", c.window, min, max, step, ok)
		}
		if got := (RateLimit{Window: c.window}).WindowSeconds(); got == 0 {
			t.Fatalf("WindowSeconds(%q) = 0", c.window)
		}
	}
	if _, _, _, ok := RateLimitBounds("1s"); ok {
		t.Fatal("1s window must be rejected")
	}

	valid := []RateLimit{
		{Count: 5, Window: WindowMinute},
		{Count: 60, Window: WindowMinute},
		{Count: 300, Window: WindowHour},
		{Count: 3600, Window: WindowHour},
		{Count: 7200, Window: WindowDay},
		{Count: 86400, Window: WindowDay},
	}
	for _, l := range valid {
		if err := l.Validate(); err != nil {
			t.Fatalf("valid limit %+v rejected: %v", l, err)
		}
	}
	invalid := []RateLimit{
		{Count: 4, Window: WindowMinute},
		{Count: 61, Window: WindowMinute},
		{Count: 299, Window: WindowHour},
		{Count: 3601, Window: WindowHour},
		{Count: 7199, Window: WindowDay},
		{Count: 86401, Window: WindowDay},
		{Count: 5, Window: "1s"},
		{Count: 5, Window: ""},
		{Count: 0, Window: WindowMinute},
		{Count: -5, Window: WindowMinute},
	}
	for _, l := range invalid {
		if err := l.Validate(); err == nil {
			t.Fatalf("invalid limit %+v accepted", l)
		}
	}
	if got := (RateLimit{}).Normalize(); got.Count != DefaultRateCount || got.Window != DefaultRateWindow {
		t.Fatalf("Normalize zero = %+v", got)
	}
}

func TestRateLimitOverride(t *testing.T) {
	valid := []RateLimitOverride{
		{Enabled: true, Count: 60, Window: WindowMinute},
		{Enabled: true, Count: 300, Window: WindowHour},
		{Enabled: false},
		{Enabled: false, Count: 60, Window: WindowMinute},
	}
	for _, o := range valid {
		if err := o.Validate(); err != nil {
			t.Fatalf("valid override %+v rejected: %v", o, err)
		}
	}
	invalid := []RateLimitOverride{
		{Enabled: true, Count: 4, Window: WindowMinute},
		{Enabled: true, Count: 5, Window: "1s"},
		{Enabled: true, Count: -1, Window: WindowMinute},
		{Enabled: false, Count: 4, Window: WindowMinute},
		{Enabled: false, Count: -1},
	}
	for _, o := range invalid {
		if err := o.Validate(); err == nil {
			t.Fatalf("invalid override %+v accepted", o)
		}
	}
	if limit, ok := (RateLimitOverride{Enabled: false, Count: 60, Window: WindowMinute}).Effective(); ok {
		t.Fatalf("disabled override produced limit %+v", limit)
	}
	limit, ok := (RateLimitOverride{Enabled: true, Count: 300, Window: WindowHour}).Effective()
	if !ok || limit.Count != 300 || limit.Window != WindowHour {
		t.Fatalf("enabled override = %+v, %v", limit, ok)
	}
}

func TestConcurrencyLimits(t *testing.T) {
	for _, c := range []ConcurrencyLimit{
		{Enabled: true, Max: 1},
		{Enabled: true, Max: DefaultEndpointConcurrency},
		{Enabled: true, Max: MaxEndpointConcurrency},
		{Enabled: false},
		{Enabled: false, Max: 2},
	} {
		if err := c.ValidateEndpoint(); err != nil {
			t.Fatalf("valid endpoint concurrency %+v rejected: %v", c, err)
		}
	}
	for _, c := range []ConcurrencyLimit{
		{Enabled: true, Max: 0},
		{Enabled: true, Max: 5},
		{Enabled: false, Max: 5},
		{Enabled: true, Max: -1},
	} {
		if err := c.ValidateEndpoint(); err == nil {
			t.Fatalf("invalid endpoint concurrency %+v accepted", c)
		}
	}
	for _, c := range []ConcurrencyLimit{
		{Enabled: true, Max: 1},
		{Enabled: true, Max: DefaultInstanceConcurrency},
		{Enabled: true, Max: MaxInstanceConcurrency},
		{Enabled: false, Max: MaxInstanceConcurrency},
	} {
		if err := c.ValidateInstance(); err != nil {
			t.Fatalf("valid instance concurrency %+v rejected: %v", c, err)
		}
	}
	for _, c := range []ConcurrencyLimit{
		{Enabled: true, Max: 0},
		{Enabled: true, Max: 9},
		{Enabled: false, Max: 9},
	} {
		if err := c.ValidateInstance(); err == nil {
			t.Fatalf("invalid instance concurrency %+v accepted", c)
		}
	}
}

func TestActionPermissionEffectiveLimit(t *testing.T) {
	groupLimit := RateLimit{Count: 60, Window: WindowMinute}
	serverOverride := &RateLimitOverride{Enabled: true, Count: 300, Window: WindowHour}
	serverOff := &RateLimitOverride{Enabled: false}

	cases := []struct {
		name             string
		ap               ActionPermission
		groupEnabled     bool
		override         *RateLimitOverride
		wantEnabled      bool
		wantCount        int
		wantWindow       string
	}{
		{
			name:        "limit disabled is unlimited",
			ap:          ActionPermission{Enabled: true, LimitEnabled: false, InheritLimit: false, Limit: groupLimit},
			groupEnabled: true,
			override:    serverOverride,
			wantEnabled: false,
		},
		{
			name:        "custom beats override",
			ap:          ActionPermission{Enabled: true, LimitEnabled: true, InheritLimit: false, Limit: RateLimit{Count: 10, Window: WindowMinute}},
			groupEnabled: true,
			override:    serverOverride,
			wantEnabled: true,
			wantCount:   10,
			wantWindow:  WindowMinute,
		},
		{
			name:        "inherit uses group default",
			ap:          ActionPermission{Enabled: true, LimitEnabled: true, InheritLimit: true},
			groupEnabled: true,
			wantEnabled: true,
			wantCount:   60,
			wantWindow:  WindowMinute,
		},
		{
			name:        "inherit with group default disabled is unlimited",
			ap:          ActionPermission{Enabled: true, LimitEnabled: true, InheritLimit: true},
			groupEnabled: false,
			wantEnabled: false,
		},
		{
			name:        "inherit uses enabled server override",
			ap:          ActionPermission{Enabled: true, LimitEnabled: true, InheritLimit: true},
			groupEnabled: true,
			override:    serverOverride,
			wantEnabled: true,
			wantCount:   300,
			wantWindow:  WindowHour,
		},
		{
			name:        "inherit with server unlimited override",
			ap:          ActionPermission{Enabled: true, LimitEnabled: true, InheritLimit: true},
			groupEnabled: true,
			override:    serverOff,
			wantEnabled: false,
		},
	}
	for _, c := range cases {
		limit, enabled := c.ap.EffectiveLimit(c.groupEnabled, groupLimit, c.override)
		if enabled != c.wantEnabled || limit.Count != c.wantCount || limit.Window != c.wantWindow {
			t.Fatalf("%s: got %+v,%v want count=%d window=%q enabled=%v", c.name, limit, enabled, c.wantCount, c.wantWindow, c.wantEnabled)
		}
	}
}

func TestActionPermissionValidate(t *testing.T) {
	valid := []ActionPermission{
		{Enabled: true, LimitEnabled: false},
		{Enabled: true, LimitEnabled: true, InheritLimit: true},
		{Enabled: true, LimitEnabled: true, InheritLimit: true, Limit: RateLimit{Count: 30, Window: WindowMinute}},
		{Enabled: true, LimitEnabled: true, InheritLimit: false, Limit: RateLimit{Count: 30, Window: WindowMinute}},
	}
	for _, ap := range valid {
		if err := ap.Validate(); err != nil {
			t.Fatalf("valid action permission %+v rejected: %v", ap, err)
		}
	}
	invalid := []ActionPermission{
		{LimitEnabled: true, InheritLimit: false},
		{LimitEnabled: true, InheritLimit: false, Limit: RateLimit{Count: 4, Window: WindowMinute}},
		{LimitEnabled: true, InheritLimit: true, Limit: RateLimit{Count: 4, Window: WindowMinute}},
		{LimitEnabled: false, Limit: RateLimit{Count: -1, Window: WindowMinute}},
	}
	for _, ap := range invalid {
		if err := ap.Validate(); err == nil {
			t.Fatalf("invalid action permission %+v accepted", ap)
		}
	}
}

func TestPermissionGroupNormalize(t *testing.T) {
	g := PermissionGroup{
		ID:         DefaultGroupID,
		Deletable:  true,
		Actions:    nil,
		DefaultConcurrency: ConcurrencyLimit{Enabled: true, Max: 2},
	}
	g.Normalize()
	if !g.Builtin || g.Deletable {
		t.Fatalf("default group flags not enforced: %+v", g)
	}
	if g.Actions == nil {
		t.Fatal("actions map must be initialized")
	}
	if g.DefaultLimit.Count != DefaultRateCount || g.DefaultLimit.Window != DefaultRateWindow {
		t.Fatalf("default limit not filled: %+v", g.DefaultLimit)
	}
	if g.DefaultConcurrency.Enabled != true || g.DefaultConcurrency.Max != 2 {
		t.Fatalf("explicit concurrency changed: %+v", g.DefaultConcurrency)
	}

	h := PermissionGroup{ID: "custom", Actions: map[string]ActionPermission{
		"get_login_info": {Enabled: false, InheritLimit: true, LimitEnabled: true, Limit: RateLimit{Count: 60, Window: WindowMinute}},
	}}
	h.Normalize()
	ap := h.Actions["get_login_info"]
	if !ap.Enabled || ap.LimitEnabled || ap.InheritLimit {
		t.Fatalf("locked action not forced unlimited: %+v", ap)
	}
	if h.DefaultConcurrency.Enabled != true || h.DefaultConcurrency.Max != DefaultEndpointConcurrency {
		t.Fatalf("zero concurrency not defaulted: %+v", h.DefaultConcurrency)
	}

	k := PermissionGroup{ID: "disabled-concurrency", DefaultConcurrency: ConcurrencyLimit{Enabled: false, Max: 2}}
	k.Normalize()
	if k.DefaultConcurrency.Enabled || k.DefaultConcurrency.Max != 2 {
		t.Fatalf("explicit disabled concurrency changed: %+v", k.DefaultConcurrency)
	}
}

func TestDefaultPermissionGroup(t *testing.T) {
	names := []string{"get_login_info", "get_cookies", "send_group_msg", "get_cookies", "", "bf_list_actions"}
	g := NewDefaultPermissionGroup(names)
	if g.ID != DefaultGroupID || !g.Builtin || g.Deletable {
		t.Fatalf("bad default group header: %+v", g)
	}
	if !g.DefaultLimitEnabled || g.DefaultLimit.Count != DefaultRateCount {
		t.Fatalf("bad default limit: %+v", g)
	}
	if !g.DefaultConcurrency.Enabled || g.DefaultConcurrency.Max != DefaultEndpointConcurrency {
		t.Fatalf("bad default concurrency: %+v", g.DefaultConcurrency)
	}
	if len(g.Actions) != 4 {
		t.Fatalf("action count = %d, want 4", len(g.Actions))
	}
	for _, name := range []string{"get_login_info", "get_cookies", "send_group_msg", "bf_list_actions"} {
		ap, ok := g.Actions[name]
		if !ok || !ap.Enabled {
			t.Fatalf("action %s not enabled: %+v", name, ap)
		}
	}
	for _, name := range []string{"get_login_info", "bf_list_actions"} {
		ap := g.Actions[name]
		if ap.LimitEnabled || ap.InheritLimit {
			t.Fatalf("locked action %s must be unlimited: %+v", name, ap)
		}
	}
	for _, name := range []string{"get_cookies", "send_group_msg"} {
		ap := g.Actions[name]
		if !ap.LimitEnabled || !ap.InheritLimit {
			t.Fatalf("selectable action %s must inherit group limit: %+v", name, ap)
		}
	}
	if err := g.Validate(); err != nil {
		t.Fatalf("default group invalid: %v", err)
	}
}

func TestPermissionGroupValidate(t *testing.T) {
	base := NewDefaultPermissionGroup([]string{"get_login_info", "get_cookies"})
	if err := base.Validate(); err != nil {
		t.Fatalf("base group invalid: %v", err)
	}

	cases := []struct {
		name   string
		mutate func(*PermissionGroup)
	}{
		{"missing id", func(g *PermissionGroup) { g.ID = "" }},
		{"space padded id", func(g *PermissionGroup) { g.ID = " default" }},
		{"default not builtin", func(g *PermissionGroup) { g.Builtin = false }},
		{"default deletable", func(g *PermissionGroup) { g.Deletable = true }},
		{"default limit invalid", func(g *PermissionGroup) { g.DefaultLimit = RateLimit{Count: 4, Window: WindowMinute} }},
		{"default limit 1s", func(g *PermissionGroup) { g.DefaultLimit = RateLimit{Count: 5, Window: "1s"} }},
		{"default concurrency too high", func(g *PermissionGroup) { g.DefaultConcurrency = ConcurrencyLimit{Enabled: true, Max: 5} }},
		{"default concurrency zero", func(g *PermissionGroup) { g.DefaultConcurrency = ConcurrencyLimit{Enabled: true, Max: 0} }},
		{"locked disabled", func(g *PermissionGroup) {
			ap := g.Actions["get_login_info"]
			ap.Enabled = false
			g.Actions["get_login_info"] = ap
		}},
		{"locked limited", func(g *PermissionGroup) {
			ap := g.Actions["get_login_info"]
			ap.LimitEnabled = true
			g.Actions["get_login_info"] = ap
		}},
		{"action invalid window", func(g *PermissionGroup) {
			ap := g.Actions["get_cookies"]
			ap.LimitEnabled = true
			ap.InheritLimit = false
			ap.Limit = RateLimit{Count: 30, Window: "1s"}
			g.Actions["get_cookies"] = ap
		}},
		{"action negative count", func(g *PermissionGroup) {
			ap := g.Actions["get_cookies"]
			ap.LimitEnabled = true
			ap.InheritLimit = false
			ap.Limit = RateLimit{Count: -30, Window: WindowMinute}
			g.Actions["get_cookies"] = ap
		}},
		{"action custom limit missing", func(g *PermissionGroup) {
			ap := g.Actions["get_cookies"]
			ap.LimitEnabled = true
			ap.InheritLimit = false
			ap.Limit = RateLimit{}
			g.Actions["get_cookies"] = ap
		}},
	}
	for _, c := range cases {
		g := NewDefaultPermissionGroup([]string{"get_login_info", "get_cookies"})
		c.mutate(&g)
		if err := g.Validate(); err == nil {
			t.Fatalf("%s: invalid group accepted", c.name)
		}
	}

	unlimited := NewDefaultPermissionGroup([]string{"get_cookies"})
	unlimited.DefaultLimitEnabled = false
	unlimited.DefaultLimit = RateLimit{}
	if err := unlimited.Validate(); err != nil {
		t.Fatalf("disabled group default limit must be valid: %v", err)
	}
}

func TestPermissionGroupMethods(t *testing.T) {
	g := NewDefaultPermissionGroup([]string{"get_login_info", "get_cookies", "send_group_msg"})
	ap, ok := g.Action("get_cookies")
	if !ok || !ap.Enabled {
		t.Fatalf("Action(get_cookies) = %+v, %v", ap, ok)
	}
	if _, ok := g.Action("missing"); ok {
		t.Fatal("missing action reported present")
	}
	if !g.ActionEnabled("get_login_info") {
		t.Fatal("locked action must always be enabled")
	}
	if !g.ActionEnabled("get_cookies") {
		t.Fatal("enabled action reported disabled")
	}
	ap.Enabled = false
	g.Actions["get_cookies"] = ap
	if g.ActionEnabled("get_cookies") || g.ActionEnabled("missing") {
		t.Fatal("disabled or missing action reported enabled")
	}
	if !g.ActionEnabled("bf_api_type") {
		t.Fatal("locked action absent from map must be enabled")
	}

	if limit, enabled := g.EffectiveLimit("get_login_info", nil); enabled || limit != (RateLimit{}) {
		t.Fatalf("locked limit = %+v, %v", limit, enabled)
	}
	if _, enabled := g.EffectiveLimit("get_cookies", nil); enabled {
		t.Fatal("disabled action should not expose a limit")
	}
	if limit, enabled := g.EffectiveLimit("send_group_msg", nil); !enabled || limit.Count != DefaultRateCount {
		t.Fatalf("inherited limit = %+v, %v", limit, enabled)
	}
	override := &RateLimitOverride{Enabled: true, Count: 300, Window: WindowHour}
	if limit, enabled := g.EffectiveLimit("send_group_msg", override); !enabled || limit.Count != 300 || limit.Window != WindowHour {
		t.Fatalf("override limit = %+v, %v", limit, enabled)
	}

	c := g.EffectiveConcurrency(nil)
	if !c.Enabled || c.Max != DefaultEndpointConcurrency {
		t.Fatalf("group concurrency = %+v", c)
	}
	off := &ConcurrencyLimit{Enabled: false}
	if c := g.EffectiveConcurrency(off); c.Enabled || c.Unlimited() == false {
		t.Fatalf("override concurrency = %+v", c)
	}
}

func TestEvaluatePermission(t *testing.T) {
	g := NewDefaultPermissionGroup([]string{"get_login_info", "get_cookies", "send_group_msg"})
	ap := g.Actions["get_cookies"]
	ap.Enabled = false
	g.Actions["get_cookies"] = ap

	if d := EvaluatePermission(Principal{Protocol: ProtocolOneBotHTTP}, &g, "get_login_info"); !d.Allowed || d.Outcome != PermissionLocked || !d.Locked || d.LimitEnabled {
		t.Fatalf("locked decision = %+v", d)
	}
	// A tampered group cannot disable or limit a locked action.
	tampered := PermissionGroup{Actions: map[string]ActionPermission{
		"get_status": {Enabled: false, LimitEnabled: true, InheritLimit: false, Limit: RateLimit{Count: 5, Window: WindowMinute}},
	}}
	if d := EvaluatePermission(Principal{}, &tampered, "get_status"); !d.Allowed || !d.Locked || d.LimitEnabled {
		t.Fatalf("tampered locked decision = %+v", d)
	}
	if d := EvaluatePermission(Principal{Internal: true}, nil, "send_group_msg"); !d.Allowed || d.Outcome != PermissionInternal {
		t.Fatalf("internal decision = %+v", d)
	}
	if d := EvaluatePermission(Principal{Protocol: ProtocolPanel}, nil, "send_group_msg"); !d.Allowed {
		t.Fatalf("panel decision = %+v", d)
	}
	if d := EvaluatePermission(Principal{}, nil, "send_group_msg"); d.Allowed || d.Outcome != PermissionGroupNotFound {
		t.Fatalf("nil group decision = %+v", d)
	}
	if d := EvaluatePermission(Principal{}, &g, "missing_action"); d.Allowed || d.Outcome != PermissionNotConfigured {
		t.Fatalf("missing action decision = %+v", d)
	}
	if d := EvaluatePermission(Principal{}, &g, "get_cookies"); d.Allowed || d.Outcome != PermissionDenied {
		t.Fatalf("disabled action decision = %+v", d)
	}
	d := EvaluatePermission(Principal{}, &g, "send_group_msg")
	if !d.Allowed || d.Outcome != PermissionAllowed || !d.LimitEnabled || d.Limit.Count != DefaultRateCount {
		t.Fatalf("allowed decision = %+v", d)
	}
	g.DefaultLimitEnabled = false
	d = EvaluatePermission(Principal{}, &g, "send_group_msg")
	if !d.Allowed || d.LimitEnabled {
		t.Fatalf("group default disabled decision = %+v", d)
	}
}

func TestPrincipalInternalFlagComparable(t *testing.T) {
	// Principal is used as a context value and compared in tests; keep it plain data.
	p := Principal{Protocol: ProtocolInternal, Internal: true}
	if p != (Principal{Protocol: ProtocolInternal, Internal: true}) {
		t.Fatal("principal comparison failed")
	}
}
