package permission

import (
	"context"
	"testing"
	"time"

	"obrt/internal/model"
)

func TestExternalPrincipalIsNotInternal(t *testing.T) {
	p := externalPrincipal("i1", "s1", DefaultGroupID)
	if p.Internal {
		t.Fatal("external principal must not be internal")
	}
	ctx := model.WithPrincipal(context.Background(), p)
	got, ok := model.PrincipalFrom(ctx)
	if !ok || got != p || got.Internal {
		t.Fatalf("principal round trip wrong: %+v ok=%v", got, ok)
	}
	if _, ok := model.PrincipalFrom(context.Background()); ok {
		t.Fatal("background context must not carry a principal")
	}
	internalCtx := InternalContext(context.Background(), "i1")
	ip, ok := model.PrincipalFrom(internalCtx)
	if !ok || !ip.Internal || ip.Protocol != "internal" {
		t.Fatalf("internal principal wrong: %+v", ip)
	}
}

func TestInternalAndLockedBypassWithoutConsumingBuckets(t *testing.T) {
	clock := newFakeClock()
	svc, _ := newTestService(t, Options{Now: clock.Now, Wait: 60 * time.Millisecond})
	updateGroup(t, svc, DefaultGroupID, func(g *model.PermissionGroup) {
		g.DefaultLimitEnabled = true
		g.DefaultLimit = model.RateLimit{Count: 5, Window: WindowMinute}
		g.DefaultConcurrency = model.ConcurrencyLimit{Enabled: true, Max: 1}
		g.Actions["get_group_list"] = model.ActionPermission{Enabled: false}
		g.Actions["delete_msg"] = model.ActionPermission{Enabled: false}
		g.Actions["send_group_msg"] = model.ActionPermission{Enabled: true, InheritLimit: false, LimitEnabled: true, Limit: model.RateLimit{Count: 5, Window: WindowMinute}}
	})
	p := externalPrincipal("i1", "s1", DefaultGroupID)

	// External callers are denied on disabled actions.
	if lease, dec := beginWith(t, svc, p, "get_group_list"); lease != nil || dec.Retcode != RetPermissionDenied {
		t.Fatalf("external disabled action not denied: %+v", dec)
	}

	// Internal refresh bypasses disabled actions and never touches external buckets.
	internalCtx := InternalContext(context.Background(), "i1")
	ip, _ := model.PrincipalFrom(internalCtx)
	for i := 0; i < 20; i++ {
		lease, dec := svc.Begin(internalCtx, Request{Principal: ip, HasPrincipal: true, InstanceID: "i1", Action: "get_group_list"})
		if lease == nil {
			t.Fatalf("internal call %d denied: %+v", i, dec)
		}
		lease.Finish(0)
	}

	// Hold the only endpoint + instance slot with an external call.
	held, dec := beginWith(t, svc, p, "send_group_msg")
	if held == nil {
		t.Fatalf("hold lease denied: %+v", dec)
	}
	// Locked actions are allowed regardless of disabled groups, limits and slots.
	for i := 0; i < 25; i++ {
		lease, dec := beginWith(t, svc, p, "get_status")
		if lease == nil {
			t.Fatalf("locked call %d denied: %+v", i, dec)
		}
		lease.Finish(0)
	}
	// Internal calls bypass full concurrency slots explicitly.
	lease, dec := svc.Begin(internalCtx, Request{Principal: ip, HasPrincipal: true, InstanceID: "i1", Action: "delete_msg"})
	if lease == nil {
		t.Fatalf("internal call blocked by concurrency: %+v", dec)
	}
	lease.Finish(0)
	// Admin/panel calls without a principal are unaffected.
	if lease, dec := svc.Begin(context.Background(), Request{InstanceID: "i1", Action: "delete_msg"}); lease == nil {
		t.Fatalf("admin call blocked: %+v", dec)
	} else {
		lease.Finish(0)
	}
	// The held lease consumed one of five; bypassing calls consumed none.
	held.Finish(0)
	for i := 0; i < 4; i++ {
		lease, dec := beginWith(t, svc, p, "send_group_msg")
		if lease == nil {
			t.Fatalf("bucket was consumed by bypassing calls, call %d denied: %+v", i, dec)
		}
		lease.Finish(0)
	}
	if lease, dec := beginWith(t, svc, p, "send_group_msg"); lease != nil || dec.Retcode != RetRateLimited {
		t.Fatalf("expected external rate limit after five calls: %+v", dec)
	}
}

func TestGroupNotFoundAndDefaultActionPolicy(t *testing.T) {
	svc, _ := newTestService(t, Options{})
	missing := externalPrincipal("i1", "s1", "missing-group")
	if lease, dec := beginWith(t, svc, missing, "get_group_list"); lease != nil || dec.Retcode != RetPermissionDenied || dec.Wording != WordingGroupNotFound {
		t.Fatalf("missing group wrong decision: %+v", dec)
	}
	// An action absent from the group map is denied, not silently allowed.
	p := externalPrincipal("i1", "s1", DefaultGroupID)
	if lease, dec := beginWith(t, svc, p, "brand_new_action"); lease != nil || dec.Retcode != RetPermissionDenied {
		t.Fatalf("unlisted action must be denied: %+v", dec)
	}
	// The catalog seeds a freshly created default group once.
	svc.Store().SetActionCatalog(func() []model.PermissionActionInfo {
		return []model.PermissionActionInfo{{Name: "brand_new_action"}}
	})
	if err := svc.Store().EnsureDefaultActions([]model.PermissionActionInfo{{Name: "brand_new_action"}}); err != nil {
		t.Fatalf("ensure default actions: %v", err)
	}
	lease, dec := beginWith(t, svc, p, "brand_new_action")
	if lease == nil {
		t.Fatalf("seeded catalog action should be enabled in the default group: %+v", dec)
	}
	lease.Finish(0)
	// Once seeded, a removal sticks: later syncs never re-enable it.
	setAction(t, svc, DefaultGroupID, "brand_new_action", model.ActionPermission{Enabled: false})
	if err := svc.Store().EnsureDefaultActions([]model.PermissionActionInfo{{Name: "brand_new_action"}}); err != nil {
		t.Fatalf("ensure after removal: %v", err)
	}
	if lease, dec := beginWith(t, svc, p, "brand_new_action"); lease != nil || dec.Retcode != RetPermissionDenied {
		t.Fatalf("removed action was resurrected: %+v", dec)
	}
}

func TestSharedEndpointPolicyMatchesInstancePrincipal(t *testing.T) {
	clock := newFakeClock()
	svc, _ := newTestService(t, Options{Now: clock.Now, Wait: 60 * time.Millisecond})
	setAction(t, svc, DefaultGroupID, "send_group_msg", allowAction("send_group_msg"))
	mcp := model.Principal{
		Protocol: model.ProtocolMCP, InstanceID: "i1", EndpointID: MCPEndpointID,
		PermissionGroupID: DefaultGroupID,
	}
	if lease, dec := beginWith(t, svc, mcp, "send_group_msg"); lease == nil {
		t.Fatalf("default MCP binding must allow: %+v", dec)
	} else {
		lease.Finish(0)
	}
	limited, err := svc.Store().CreateGroup("mcp-limited", "")
	if err != nil {
		t.Fatalf("create group: %v", err)
	}
	updateGroup(t, svc, limited.ID, func(g *model.PermissionGroup) {
		g.DefaultConcurrency = model.ConcurrencyLimit{Enabled: false}
		g.Actions["send_group_msg"] = model.ActionPermission{Enabled: false}
	})
	// Registered once without an instance id, exactly like the MCP service.
	svc.SetSharedEndpointPolicy(model.ProtocolMCP, MCPEndpointID, EndpointPolicy{GroupID: limited.ID})
	if lease, dec := beginWith(t, svc, mcp, "send_group_msg"); lease != nil || dec.Retcode != RetPermissionDenied || dec.GroupID != limited.ID {
		t.Fatalf("shared endpoint policy not applied to the real principal: lease=%v dec=%+v", lease != nil, dec)
	}
	// The principal keeps its live instance, so the QQ instance total cap still
	// applies to the shared endpoint.
	updateGroup(t, svc, limited.ID, func(g *model.PermissionGroup) {
		g.Actions["send_group_msg"] = allowAction("send_group_msg")
	})
	if err := svc.SetInstanceConcurrency("i1", model.ConcurrencyLimit{Enabled: true, Max: 1}); err != nil {
		t.Fatalf("set instance concurrency: %v", err)
	}
	held, dec := beginWith(t, svc, externalPrincipal("i1", "s1", DefaultGroupID), "send_group_msg")
	if held == nil {
		t.Fatalf("hold instance slot: %+v", dec)
	}
	if lease, dec := beginWith(t, svc, mcp, "send_group_msg"); lease != nil || dec.Retcode != RetConcurrencyLimited {
		t.Fatalf("instance cap not enforced for the shared endpoint: lease=%v dec=%+v", lease != nil, dec)
	}
	held.Finish(0)
	if lease, dec := beginWith(t, svc, mcp, "send_group_msg"); lease == nil {
		t.Fatalf("slot not released for the shared endpoint: %+v", dec)
	} else {
		lease.Finish(0)
	}
}

func TestEndpointPolicyHotGroupChange(t *testing.T) {
	svc, _ := newTestService(t, Options{Now: newFakeClock().Now, Wait: 60 * time.Millisecond})
	setAction(t, svc, DefaultGroupID, "send_group_msg", model.ActionPermission{Enabled: false})
	p := externalPrincipal("i1", "s1", DefaultGroupID)
	if lease, dec := beginWith(t, svc, p, "send_group_msg"); lease != nil || dec.Retcode != RetPermissionDenied {
		t.Fatalf("disabled action allowed: %+v", dec)
	}
	// Rebinding the endpoint to another group takes effect on the next request.
	created, err := svc.Store().CreateGroup("writers", "")
	if err != nil {
		t.Fatalf("create group: %v", err)
	}
	updateGroup(t, svc, created.ID, func(g *model.PermissionGroup) {
		g.Actions["send_group_msg"] = enabledUnlimited("send_group_msg")
	})
	svc.SetEndpointPolicy("onebot", "i1", "s1", EndpointPolicy{GroupID: created.ID})
	lease, dec := beginWith(t, svc, p, "send_group_msg")
	if lease == nil {
		t.Fatalf("rebound group should allow action: %+v", dec)
	}
	lease.Finish(0)
	// Group content edits also apply immediately.
	updateGroup(t, svc, created.ID, func(g *model.PermissionGroup) {
		ap := g.Actions["send_group_msg"]
		ap.Enabled = false
		g.Actions["send_group_msg"] = ap
	})
	if lease, dec := beginWith(t, svc, p, "send_group_msg"); lease != nil || dec.Retcode != RetPermissionDenied {
		t.Fatalf("hot disable not applied: %+v", dec)
	}
}
