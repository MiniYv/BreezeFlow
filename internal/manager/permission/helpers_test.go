package permission

import (
	"context"
	"io"
	"sync"
	"testing"
	"time"

	"obrt/internal/model"
	"obrt/internal/obs"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func newTestService(t *testing.T, opts Options) (*Service, *obs.Logger) {
	t.Helper()
	log := opts.Log
	if log == nil {
		log = obs.New(obs.Debug, 4000, io.Discard)
		opts.Log = log
	}
	if opts.Wait <= 0 {
		opts.Wait = 150 * time.Millisecond
	}
	svc, err := NewService(opts)
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	return svc, log
}

func updateGroup(t *testing.T, svc *Service, id string, mutate func(g *model.PermissionGroup)) {
	t.Helper()
	g, ok := svc.Store().Group(id)
	if !ok {
		t.Fatalf("group %s missing", id)
	}
	mutate(&g)
	if _, err := svc.Store().UpdateGroup(id, g); err != nil {
		t.Fatalf("update group %s: %v", id, err)
	}
}

func setAction(t *testing.T, svc *Service, groupID, action string, ap model.ActionPermission) {
	t.Helper()
	updateGroup(t, svc, groupID, func(g *model.PermissionGroup) {
		g.Actions[action] = ap
	})
}

func allowAction(action string) model.ActionPermission {
	return model.ActionPermission{Enabled: true, InheritLimit: false, LimitEnabled: true, Limit: model.RateLimit{Count: 5, Window: WindowMinute}}
}

func enabledUnlimited(action string) model.ActionPermission {
	return model.ActionPermission{Enabled: true, LimitEnabled: false}
}

func externalPrincipal(instanceID, endpointID, groupID string) model.Principal {
	return model.Principal{
		Protocol: "onebot", InstanceID: instanceID, EndpointID: endpointID,
		PermissionGroupID: groupID,
	}
}

func beginWith(t *testing.T, svc *Service, p model.Principal, action string) (*Lease, Decision) {
	t.Helper()
	ctx := model.WithPrincipal(context.Background(), p)
	return svc.Begin(ctx, Request{Principal: p, HasPrincipal: true, InstanceID: p.InstanceID, Action: action})
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", what)
}
