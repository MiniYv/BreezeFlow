package permission

import (
	"testing"
	"time"

	"obrt/internal/model"
)

func TestRateLimitCapsuleOffUnlimited(t *testing.T) {
	clock := newFakeClock()
	svc, _ := newTestService(t, Options{Now: clock.Now})
	updateGroup(t, svc, DefaultGroupID, func(g *model.PermissionGroup) {
		g.DefaultConcurrency = model.ConcurrencyLimit{Enabled: false}
		g.Actions["get_group_list"] = model.ActionPermission{Enabled: true, LimitEnabled: false}
		g.Actions["send_group_msg"] = model.ActionPermission{Enabled: true, InheritLimit: true, LimitEnabled: true}
		g.Actions["delete_msg"] = model.ActionPermission{Enabled: true, LimitEnabled: false}
	})
	p := externalPrincipal("i1", "s1", DefaultGroupID)
	for i := 0; i < 150; i++ {
		lease, dec := beginWith(t, svc, p, "get_group_list")
		if lease == nil {
			t.Fatalf("capsule off call %d limited: %+v", i, dec)
		}
		lease.Finish(0)
	}
	// Group default capsule off means inherited actions are unlimited.
	updateGroup(t, svc, DefaultGroupID, func(g *model.PermissionGroup) {
		g.DefaultLimitEnabled = false
		g.DefaultConcurrency = model.ConcurrencyLimit{Enabled: false}
	})
	for i := 0; i < 150; i++ {
		lease, dec := beginWith(t, svc, p, "send_group_msg")
		if lease == nil {
			t.Fatalf("inherited action with group capsule off limited: %+v", dec)
		}
		lease.Finish(0)
	}
}

func TestInheritLimitSemantics(t *testing.T) {
	clock := newFakeClock()
	svc, _ := newTestService(t, Options{Now: clock.Now})
	updateGroup(t, svc, DefaultGroupID, func(g *model.PermissionGroup) {
		g.DefaultConcurrency = model.ConcurrencyLimit{Enabled: false}
		g.DefaultLimitEnabled = true
		g.DefaultLimit = model.RateLimit{Count: 5, Window: WindowMinute}
		g.Actions["get_cookies"] = model.ActionPermission{Enabled: true, InheritLimit: true, LimitEnabled: true, Limit: model.RateLimit{Count: 60, Window: WindowMinute}}
		g.Actions["send_group_msg"] = model.ActionPermission{Enabled: true, InheritLimit: false, LimitEnabled: true, Limit: model.RateLimit{Count: 5, Window: WindowMinute}}
	})
	p := externalPrincipal("i1", "s1", DefaultGroupID)
	for i := 0; i < 5; i++ {
		lease, dec := beginWith(t, svc, p, "get_cookies")
		if lease == nil {
			t.Fatalf("inherit call %d denied: %+v", i, dec)
		}
		lease.Finish(0)
	}
	if lease, dec := beginWith(t, svc, p, "get_cookies"); lease != nil || dec.Retcode != RetRateLimited {
		t.Fatalf("expected rate limit on inherited action: lease=%v dec=%+v", lease != nil, dec)
	}
	// A different action keeps its own bucket even when exhausted elsewhere.
	for i := 0; i < 5; i++ {
		lease, dec := beginWith(t, svc, p, "send_group_msg")
		if lease == nil {
			t.Fatalf("custom limit call %d denied: %+v", i, dec)
		}
		lease.Finish(0)
	}
	if lease, dec := beginWith(t, svc, p, "send_group_msg"); lease != nil || dec.Retcode != RetRateLimited {
		t.Fatalf("expected rate limit on custom action: %+v", dec)
	}
	clock.Advance(2 * time.Minute)
	if lease, dec := beginWith(t, svc, p, "get_cookies"); lease == nil {
		t.Fatalf("window did not reset: %+v", dec)
	} else {
		lease.Finish(0)
	}
	// Group default off disables inherited actions, not action-specific limits.
	updateGroup(t, svc, DefaultGroupID, func(g *model.PermissionGroup) {
		g.DefaultLimitEnabled = false
		g.Actions["get_group_list"] = model.ActionPermission{Enabled: true, InheritLimit: true, LimitEnabled: true}
		g.Actions["send_group_msg"] = model.ActionPermission{Enabled: true, InheritLimit: false, LimitEnabled: true, Limit: model.RateLimit{Count: 5, Window: WindowMinute}}
	})
	for i := 0; i < 20; i++ {
		lease, dec := beginWith(t, svc, p, "get_group_list")
		if lease == nil {
			t.Fatalf("group default off should be unlimited: %+v", dec)
		}
		lease.Finish(0)
	}
	newP := externalPrincipal("i1", "s2", DefaultGroupID)
	for i := 0; i < 5; i++ {
		lease, dec := beginWith(t, svc, newP, "send_group_msg")
		if lease == nil {
			t.Fatalf("custom limit with group default off %d denied: %+v", i, dec)
		}
		lease.Finish(0)
	}
	if lease, dec := beginWith(t, svc, newP, "send_group_msg"); lease != nil || dec.Retcode != RetRateLimited {
		t.Fatalf("custom limit must still apply: %+v", dec)
	}
}

func TestSliderBoundsAndWindowValidation(t *testing.T) {
	cases := []struct {
		limit model.RateLimit
		ok    bool
	}{
		{model.RateLimit{Count: 4, Window: "1m"}, false},
		{model.RateLimit{Count: 5, Window: "1m"}, true},
		{model.RateLimit{Count: 60, Window: "1m"}, true},
		{model.RateLimit{Count: 61, Window: "1m"}, false},
		{model.RateLimit{Count: 299, Window: "1h"}, false},
		{model.RateLimit{Count: 300, Window: "1h"}, true},
		{model.RateLimit{Count: 3600, Window: "1h"}, true},
		{model.RateLimit{Count: 3601, Window: "1h"}, false},
		{model.RateLimit{Count: 7199, Window: "1d"}, false},
		{model.RateLimit{Count: 7200, Window: "1d"}, true},
		{model.RateLimit{Count: 86400, Window: "1d"}, true},
		{model.RateLimit{Count: 86401, Window: "1d"}, false},
		{model.RateLimit{Count: 30, Window: "1s"}, false},
		{model.RateLimit{Count: 30, Window: "2m"}, false},
		{model.RateLimit{Count: 30, Window: ""}, false},
	}
	for _, tc := range cases {
		err := ValidateLimit(tc.limit)
		if (err == nil) != tc.ok {
			t.Fatalf("ValidateLimit(%+v) err=%v want ok=%v", tc.limit, err, tc.ok)
		}
	}
	if err := ValidateRateLimitOverride(&model.RateLimitOverride{Enabled: false}); err != nil {
		t.Fatalf("disabled override must be allowed: %v", err)
	}
	if err := ValidateRateLimitOverride(&model.RateLimitOverride{Enabled: true, Count: 61, Window: "1m"}); err == nil {
		t.Fatal("enabled invalid override must fail")
	}
	if err := ValidateRateLimitOverride(&model.RateLimitOverride{Enabled: true, Count: 60, Window: "1m"}); err != nil {
		t.Fatalf("valid override: %v", err)
	}
	for _, c := range []model.ConcurrencyLimit{{Enabled: true, Max: 0}, {Enabled: true, Max: 5}} {
		if err := ValidateConcurrency(c); err == nil {
			t.Fatalf("invalid endpoint concurrency %+v accepted", c)
		}
	}
	for _, c := range []model.ConcurrencyLimit{{Enabled: true, Max: 1}, {Enabled: true, Max: 4}, {Enabled: false}} {
		if err := ValidateConcurrency(c); err != nil {
			t.Fatalf("valid endpoint concurrency %+v: %v", c, err)
		}
	}
	for _, c := range []model.ConcurrencyLimit{{Enabled: true, Max: 0}, {Enabled: true, Max: 9}} {
		if err := ValidateInstanceConcurrency(c); err == nil {
			t.Fatalf("invalid instance concurrency %+v accepted", c)
		}
	}
	for _, c := range []model.ConcurrencyLimit{{Enabled: true, Max: 1}, {Enabled: true, Max: 8}, {Enabled: false}} {
		if err := ValidateInstanceConcurrency(c); err != nil {
			t.Fatalf("valid instance concurrency %+v: %v", c, err)
		}
	}
}

func TestIndependentBucketsPerServer(t *testing.T) {
	clock := newFakeClock()
	svc, _ := newTestService(t, Options{Now: clock.Now})
	updateGroup(t, svc, DefaultGroupID, func(g *model.PermissionGroup) {
		g.DefaultConcurrency = model.ConcurrencyLimit{Enabled: false}
		g.DefaultLimitEnabled = true
		g.DefaultLimit = model.RateLimit{Count: 5, Window: WindowMinute}
		g.Actions["get_group_list"] = model.ActionPermission{Enabled: true, InheritLimit: true, LimitEnabled: true}
	})
	a := externalPrincipal("i1", "server-a", DefaultGroupID)
	b := externalPrincipal("i1", "server-b", DefaultGroupID)
	mcp := model.Principal{Protocol: "mcp", InstanceID: "i1", EndpointID: "mcp", PermissionGroupID: DefaultGroupID}
	for i := 0; i < 5; i++ {
		lease, dec := beginWith(t, svc, a, "get_group_list")
		if lease == nil {
			t.Fatalf("server a call %d denied: %+v", i, dec)
		}
		lease.Finish(0)
	}
	if lease, dec := beginWith(t, svc, a, "get_group_list"); lease != nil || dec.Retcode != RetRateLimited {
		t.Fatalf("server a should be limited: %+v", dec)
	}
	for i := 0; i < 5; i++ {
		lease, dec := beginWith(t, svc, b, "get_group_list")
		if lease == nil {
			t.Fatalf("server b call %d denied: %+v", i, dec)
		}
		lease.Finish(0)
	}
	for i := 0; i < 5; i++ {
		lease, dec := beginWith(t, svc, mcp, "get_group_list")
		if lease == nil {
			t.Fatalf("mcp call %d denied: %+v", i, dec)
		}
		lease.Finish(0)
	}
}

func TestHotUpdateReplacesBucket(t *testing.T) {
	clock := newFakeClock()
	svc, _ := newTestService(t, Options{Now: clock.Now})
	updateGroup(t, svc, DefaultGroupID, func(g *model.PermissionGroup) {
		g.DefaultConcurrency = model.ConcurrencyLimit{Enabled: false}
		g.Actions["get_group_list"] = model.ActionPermission{Enabled: true, InheritLimit: false, LimitEnabled: true, Limit: model.RateLimit{Count: 5, Window: WindowMinute}}
	})
	p := externalPrincipal("i1", "s1", DefaultGroupID)
	for i := 0; i < 5; i++ {
		lease, dec := beginWith(t, svc, p, "get_group_list")
		if lease == nil {
			t.Fatalf("call %d denied: %+v", i, dec)
		}
		lease.Finish(0)
	}
	if lease, dec := beginWith(t, svc, p, "get_group_list"); lease != nil || dec.Retcode != RetRateLimited {
		t.Fatalf("expected limit: %+v", dec)
	}
	setAction(t, svc, DefaultGroupID, "get_group_list", model.ActionPermission{Enabled: true, InheritLimit: false, LimitEnabled: true, Limit: model.RateLimit{Count: 10, Window: WindowMinute}})
	for i := 0; i < 10; i++ {
		lease, dec := beginWith(t, svc, p, "get_group_list")
		if lease == nil {
			t.Fatalf("post-update call %d denied: %+v", i, dec)
		}
		lease.Finish(0)
	}
	if lease, dec := beginWith(t, svc, p, "get_group_list"); lease != nil || dec.Retcode != RetRateLimited {
		t.Fatalf("expected limit after 10: %+v", dec)
	}
	setAction(t, svc, DefaultGroupID, "get_group_list", model.ActionPermission{Enabled: true, InheritLimit: false, LimitEnabled: true, Limit: model.RateLimit{Count: 5, Window: WindowMinute}})
	if lease, dec := beginWith(t, svc, p, "get_group_list"); lease == nil {
		t.Fatalf("limit change must replace bucket immediately: %+v", dec)
	} else {
		lease.Finish(0)
	}
}

func TestRateLimiterSlidingWindow(t *testing.T) {
	r := newRateLimiter()
	t0 := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	limit := model.RateLimit{Count: 5, Window: WindowMinute}
	for i := 0; i < 5; i++ {
		if !r.allow("k", limit, t0) {
			t.Fatalf("call %d should pass", i)
		}
	}
	if r.allow("k", limit, t0) {
		t.Fatal("6th call in same instant must fail")
	}
	if r.allow("k", limit, t0.Add(30*time.Second)) {
		t.Fatal("call inside the same window must fail")
	}
	if r.allow("k", limit, t0.Add(time.Minute)) {
		t.Fatal("sliding window must still hold previous count at boundary")
	}
	if !r.allow("k", limit, t0.Add(time.Minute+time.Second)) {
		t.Fatal("sliding window should decay after the boundary")
	}
	if !r.allow("k", limit, t0.Add(24*time.Hour)) {
		t.Fatal("far future should reset the bucket and allow a call")
	}
}
