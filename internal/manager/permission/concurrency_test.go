package permission

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"obrt/internal/model"
)

func setupConcurrencyGroup(t *testing.T, svc *Service, endpoint model.ConcurrencyLimit) {
	t.Helper()
	updateGroup(t, svc, DefaultGroupID, func(g *model.PermissionGroup) {
		g.DefaultLimitEnabled = false
		g.DefaultConcurrency = endpoint
		g.Actions["send_group_msg"] = model.ActionPermission{Enabled: true, LimitEnabled: false}
		g.Actions["get_group_list"] = model.ActionPermission{Enabled: true, LimitEnabled: false}
	})
}

func TestConcurrencyEndpointWaitTimeoutAndRelease(t *testing.T) {
	svc, _ := newTestService(t, Options{Wait: 70 * time.Millisecond})
	setupConcurrencyGroup(t, svc, model.ConcurrencyLimit{Enabled: true, Max: 1})
	p := externalPrincipal("i1", "s1", DefaultGroupID)
	first, dec := beginWith(t, svc, p, "send_group_msg")
	if first == nil {
		t.Fatalf("first call denied: %+v", dec)
	}
	start := time.Now()
	second, dec := beginWith(t, svc, p, "send_group_msg")
	elapsed := time.Since(start)
	if second != nil || dec.Retcode != RetConcurrencyLimited || dec.Wording != WordingConcurrencyLimited {
		t.Fatalf("second call should time out on concurrency: lease=%v dec=%+v", second != nil, dec)
	}
	if elapsed < 40*time.Millisecond {
		t.Fatalf("concurrency reject returned too early: %v", elapsed)
	}
	first.Finish(0)
	third, dec := beginWith(t, svc, p, "send_group_msg")
	if third == nil {
		t.Fatalf("slot not released: %+v", dec)
	}
	third.Finish(0)
}

func TestConcurrencyWaiterGetsReleasedSlot(t *testing.T) {
	svc, _ := newTestService(t, Options{Wait: 800 * time.Millisecond})
	setupConcurrencyGroup(t, svc, model.ConcurrencyLimit{Enabled: true, Max: 1})
	p := externalPrincipal("i1", "s1", DefaultGroupID)
	first, dec := beginWith(t, svc, p, "send_group_msg")
	if first == nil {
		t.Fatalf("first call denied: %+v", dec)
	}
	type result struct {
		lease *Lease
		dec   Decision
	}
	ch := make(chan result, 1)
	go func() {
		lease, d := beginWith(t, svc, p, "send_group_msg")
		ch <- result{lease: lease, dec: d}
	}()
	select {
	case r := <-ch:
		t.Fatalf("second call did not wait: lease=%v dec=%+v", r.lease != nil, r.dec)
	case <-time.After(30 * time.Millisecond):
	}
	first.Finish(0)
	select {
	case r := <-ch:
		if r.lease == nil {
			t.Fatalf("waiter was not granted the released slot: %+v", r.dec)
		}
		r.lease.Finish(0)
	case <-time.After(time.Second):
		t.Fatal("waiter never acquired the released slot")
	}
}

func TestConcurrencyInstanceTotalAndSeparateInstances(t *testing.T) {
	svc, _ := newTestService(t, Options{Wait: 70 * time.Millisecond})
	setupConcurrencyGroup(t, svc, model.ConcurrencyLimit{Enabled: false})
	if err := svc.SetInstanceConcurrency("i1", model.ConcurrencyLimit{Enabled: true, Max: 2}); err != nil {
		t.Fatalf("set instance concurrency: %v", err)
	}
	a := externalPrincipal("i1", "srv-a", DefaultGroupID)
	b := externalPrincipal("i1", "srv-b", DefaultGroupID)
	other := externalPrincipal("i2", "srv-a", DefaultGroupID)
	l1, dec := beginWith(t, svc, a, "send_group_msg")
	if l1 == nil {
		t.Fatalf("instance slot 1 denied: %+v", dec)
	}
	l2, dec := beginWith(t, svc, a, "send_group_msg")
	if l2 == nil {
		t.Fatalf("instance slot 2 denied: %+v", dec)
	}
	if l3, dec := beginWith(t, svc, a, "send_group_msg"); l3 != nil || dec.Retcode != RetConcurrencyLimited {
		t.Fatalf("third call on full instance should be limited: %+v", dec)
	}
	if lb, dec := beginWith(t, svc, b, "send_group_msg"); lb != nil || dec.Retcode != RetConcurrencyLimited {
		t.Fatalf("other endpoint on full instance should be limited: %+v", dec)
	}
	if lo, dec := beginWith(t, svc, other, "send_group_msg"); lo == nil {
		t.Fatalf("separate instance must not share the cap: %+v", dec)
	} else {
		lo.Finish(0)
	}
	l1.Finish(0)
	if lb, dec := beginWith(t, svc, b, "send_group_msg"); lb == nil {
		t.Fatalf("slot should be free after release: %+v", dec)
	} else {
		lb.Finish(0)
	}
	l2.Finish(0)
}

func TestConcurrencyEndpointCapOverrides(t *testing.T) {
	svc, _ := newTestService(t, Options{Wait: 70 * time.Millisecond})
	setupConcurrencyGroup(t, svc, model.ConcurrencyLimit{Enabled: true, Max: 2})
	p := externalPrincipal("i1", "s1", DefaultGroupID)
	one := model.ConcurrencyLimit{Enabled: true, Max: 1}
	svc.SetEndpointPolicy("onebot", "i1", "s1", EndpointPolicy{GroupID: DefaultGroupID, Concurrency: &one})
	l1, dec := beginWith(t, svc, p, "send_group_msg")
	if l1 == nil {
		t.Fatalf("first denied: %+v", dec)
	}
	if l2, dec := beginWith(t, svc, p, "send_group_msg"); l2 != nil || dec.Retcode != RetConcurrencyLimited {
		t.Fatalf("override cap 1 not enforced: %+v", dec)
	}
	l1.Finish(0)
	// The endpoint override is unlimited here, so lift the QQ instance total cap
	// as well; otherwise it still bounds the endpoint to 2 concurrent calls.
	svc.SetInstanceConcurrency("i1", model.ConcurrencyLimit{Enabled: false})
	unlimited := model.ConcurrencyLimit{Enabled: false}
	svc.SetEndpointPolicy("onebot", "i1", "s1", EndpointPolicy{GroupID: DefaultGroupID, Concurrency: &unlimited})
	held := make([]*Lease, 0, 6)
	for i := 0; i < 6; i++ {
		lease, _ := beginWith(t, svc, p, "send_group_msg")
		if lease == nil {
			t.Fatalf("unlimited override call %d denied: %+v", i, dec)
		}
		held = append(held, lease)
	}
	for _, l := range held {
		l.Finish(0)
	}
}

func TestConcurrencyLockedAndInternalBypass(t *testing.T) {
	svc, _ := newTestService(t, Options{Wait: 70 * time.Millisecond})
	setupConcurrencyGroup(t, svc, model.ConcurrencyLimit{Enabled: true, Max: 1})
	if err := svc.SetInstanceConcurrency("i1", model.ConcurrencyLimit{Enabled: true, Max: 1}); err != nil {
		t.Fatalf("set instance concurrency: %v", err)
	}
	updateGroup(t, svc, DefaultGroupID, func(g *model.PermissionGroup) {
		g.Actions["get_group_list"] = model.ActionPermission{Enabled: false}
	})
	p := externalPrincipal("i1", "s1", DefaultGroupID)
	held, dec := beginWith(t, svc, p, "send_group_msg")
	if held == nil {
		t.Fatalf("hold slot: %+v", dec)
	}
	if lease, dec := beginWith(t, svc, p, "get_group_list"); lease != nil || dec.Retcode != RetPermissionDenied {
		t.Fatalf("external disabled action should be denied before concurrency: %+v", dec)
	}
	// Locked local actions never take a slot.
	if lease, dec := beginWith(t, svc, p, "get_status"); lease == nil {
		t.Fatalf("locked action blocked by concurrency: %+v", dec)
	} else {
		lease.Finish(0)
	}
	// Internal system calls bypass permission and concurrency.
	internalCtx := InternalContext(context.Background(), "i1")
	ip, ok := model.PrincipalFrom(internalCtx)
	if !ok || !ip.Internal {
		t.Fatalf("internal principal not attached: %+v ok=%v", ip, ok)
	}
	if lease, dec := svc.Begin(internalCtx, Request{
		Principal: ip, HasPrincipal: true, InstanceID: "i1", Action: "get_group_list",
	}); lease == nil {
		t.Fatalf("internal call bypass failed: %+v", dec)
	} else {
		lease.Finish(0)
	}
	// Panel/admin calls (no external principal) are unaffected.
	if lease, dec := svc.Begin(context.Background(), Request{InstanceID: "i1", Action: "send_group_msg"}); lease == nil {
		t.Fatalf("admin call blocked: %+v", dec)
	} else {
		lease.Finish(0)
	}
	held.Finish(0)
}

func TestConcurrencyRaceCapIsNeverExceeded(t *testing.T) {
	svc, _ := newTestService(t, Options{Wait: 2 * time.Second})
	setupConcurrencyGroup(t, svc, model.ConcurrencyLimit{Enabled: true, Max: 2})
	p := externalPrincipal("i1", "s1", DefaultGroupID)
	var active, peak, denied atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			lease, _ := beginWith(t, svc, p, "send_group_msg")
			if lease == nil {
				denied.Add(1)
				return
			}
			n := active.Add(1)
			for {
				m := peak.Load()
				if n <= m || peak.CompareAndSwap(m, n) {
					break
				}
			}
			time.Sleep(5 * time.Millisecond)
			active.Add(-1)
			lease.Finish(0)
		}()
	}
	wg.Wait()
	if denied.Load() != 0 {
		t.Fatalf("unexpected concurrency denials: %d", denied.Load())
	}
	if peak.Load() > 2 {
		t.Fatalf("endpoint cap exceeded: peak=%d", peak.Load())
	}
}

func TestConcurrencyRateOverrideOnInheritedAction(t *testing.T) {
	clock := newFakeClock()
	svc, _ := newTestService(t, Options{Now: clock.Now, Wait: 70 * time.Millisecond})
	updateGroup(t, svc, DefaultGroupID, func(g *model.PermissionGroup) {
		g.DefaultConcurrency = model.ConcurrencyLimit{Enabled: false}
		g.DefaultLimitEnabled = false
		g.Actions["get_group_list"] = model.ActionPermission{Enabled: true, InheritLimit: true, LimitEnabled: true}
		g.Actions["send_group_msg"] = model.ActionPermission{Enabled: true, InheritLimit: false, LimitEnabled: true, Limit: model.RateLimit{Count: 5, Window: WindowMinute}}
	})
	p := externalPrincipal("i1", "s1", DefaultGroupID)
	override := model.RateLimitOverride{Enabled: true, Count: 5, Window: WindowMinute}
	svc.SetEndpointPolicy("onebot", "i1", "s1", EndpointPolicy{GroupID: DefaultGroupID, RateLimit: &override})
	for i := 0; i < 5; i++ {
		lease, dec := beginWith(t, svc, p, "get_group_list")
		if lease == nil {
			t.Fatalf("override call %d denied: %+v", i, dec)
		}
		lease.Finish(0)
	}
	if lease, dec := beginWith(t, svc, p, "get_group_list"); lease != nil || dec.Retcode != RetRateLimited {
		t.Fatalf("server override limit not enforced: %+v", dec)
	}
	// The override must not replace an action-specific custom limit.
	svc.SetEndpointPolicy("onebot", "i1", "s1", EndpointPolicy{GroupID: DefaultGroupID, RateLimit: &model.RateLimitOverride{Enabled: true, Count: 30, Window: WindowMinute}})
	for i := 0; i < 5; i++ {
		lease, dec := beginWith(t, svc, p, "send_group_msg")
		if lease == nil {
			t.Fatalf("custom action call %d denied: %+v", i, dec)
		}
		lease.Finish(0)
	}
	if lease, dec := beginWith(t, svc, p, "send_group_msg"); lease != nil || dec.Retcode != RetRateLimited {
		t.Fatalf("server override must not bypass action custom limit: %+v", dec)
	}
	// A disabled override means unlimited for inherited actions.
	svc.SetEndpointPolicy("onebot", "i1", "s1", EndpointPolicy{GroupID: DefaultGroupID, RateLimit: &model.RateLimitOverride{Enabled: false}})
	for i := 0; i < 30; i++ {
		lease, dec := beginWith(t, svc, p, "get_group_list")
		if lease == nil {
			t.Fatalf("disabled override should be unlimited: %+v", dec)
		}
		lease.Finish(0)
	}
}
