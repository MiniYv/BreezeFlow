package onebot

import (
	"context"
	"encoding/json"
	"io"
	"sync"
	"testing"
	"time"

	"obrt/internal/manager/permission"
	"obrt/internal/model"
	"obrt/internal/obs"
)

func newPermService(t *testing.T, wait time.Duration) *permission.Service {
	t.Helper()
	log := obs.New(obs.Debug, 2000, io.Discard)
	svc, err := permission.NewService(permission.Options{Log: log, Wait: wait})
	if err != nil {
		t.Fatalf("new permission service: %v", err)
	}
	return svc
}

func permGroupUpdate(t *testing.T, svc *permission.Service, mutate func(g *model.PermissionGroup)) {
	t.Helper()
	g, ok := svc.Store().Group(permission.DefaultGroupID)
	if !ok {
		t.Fatal("default group missing")
	}
	mutate(&g)
	if _, err := svc.Store().UpdateGroup(permission.DefaultGroupID, g); err != nil {
		t.Fatalf("update default group: %v", err)
	}
}

func newPermEngine(svc *permission.Service, host Host) *Engine {
	e := New(Config{
		InstanceID: "t", MessageFormat: "array", AppVersion: "test",
		CommandTimeout: 2 * time.Second, Permission: svc,
	}, host, nil, nil)
	e.SetLogin(10001, "tester")
	e.SetOnline(true)
	return e
}

func permContext(endpoint, group string) context.Context {
	return model.WithPrincipal(context.Background(), model.Principal{
		Protocol: "onebot", InstanceID: "t", EndpointID: endpoint, PermissionGroupID: group,
	})
}

func sendGroupReq() model.ActionRequest {
	return model.ActionRequest{Action: "send_group_msg", Params: map[string]json.RawMessage{
		"group_id": json.RawMessage(`123`),
		"message":  json.RawMessage(`"hi"`),
	}}
}

type countingHost struct {
	*fakeHost
	mu        sync.Mutex
	sends     int
	histories int
}

func (h *countingHost) Send(ctx context.Context, req model.SendRequest) (model.SendResult, error) {
	h.mu.Lock()
	h.sends++
	h.mu.Unlock()
	return model.SendResult{MessageID: 1, Seq: 1}, nil
}

func (h *countingHost) HistoryPrivate(ctx context.Context, userID int64, count int) ([]model.Event, error) {
	h.mu.Lock()
	h.histories++
	h.mu.Unlock()
	return nil, nil
}

func (h *countingHost) counts() (int, int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.sends, h.histories
}

type blockingHost struct {
	*fakeHost
	mu      sync.Mutex
	calls   int
	started chan struct{}
	release chan struct{}
}

func (h *blockingHost) Send(ctx context.Context, req model.SendRequest) (model.SendResult, error) {
	h.mu.Lock()
	h.calls++
	h.mu.Unlock()
	if h.started != nil {
		select {
		case h.started <- struct{}{}:
		default:
		}
	}
	if h.release != nil {
		select {
		case <-h.release:
		case <-ctx.Done():
			return model.SendResult{}, model.ErrHostTimeout
		}
	}
	return model.SendResult{MessageID: 1, Seq: 1}, nil
}

func (h *blockingHost) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.calls
}

func TestPermissionDeniedHandlerNotCalled(t *testing.T) {
	svc := newPermService(t, 100*time.Millisecond)
	permGroupUpdate(t, svc, func(g *model.PermissionGroup) {
		g.DefaultConcurrency = model.ConcurrencyLimit{Enabled: false}
		g.DefaultLimitEnabled = false
		g.Actions["send_group_msg"] = model.ActionPermission{Enabled: false}
		g.Actions["get_private_msg_history"] = model.ActionPermission{Enabled: false}
	})
	host := &countingHost{fakeHost: &fakeHost{healthy: true}}
	e := newPermEngine(svc, host)
	ctx := permContext("srvA", permission.DefaultGroupID)

	res := e.Execute(ctx, sendGroupReq())
	if res.Retcode != permission.RetPermissionDenied {
		t.Fatalf("disabled action retcode=%d want %d (%+v)", res.Retcode, permission.RetPermissionDenied, res)
	}
	if sends, _ := host.counts(); sends != 0 {
		t.Fatalf("handler was called for denied action: sends=%d", sends)
	}
	// Alias resolves to the canonical action before the permission check.
	res = e.Execute(ctx, model.ActionRequest{Action: "get_friend_msg_history", Params: map[string]json.RawMessage{
		"user_id": json.RawMessage(`1`),
	}})
	if res.Retcode != permission.RetPermissionDenied {
		t.Fatalf("alias of disabled action retcode=%d want %d", res.Retcode, permission.RetPermissionDenied)
	}
	if _, histories := host.counts(); histories != 0 {
		t.Fatalf("handler was called through alias: histories=%d", histories)
	}
	// Case variants are unknown actions, never an allow path.
	res = e.Execute(ctx, model.ActionRequest{Action: "GET_PRIVATE_MSG_HISTORY"})
	if res.Retcode != model.RetUnknownAction {
		t.Fatalf("uppercase action retcode=%d want %d", res.Retcode, model.RetUnknownAction)
	}
	res = e.Execute(ctx, model.ActionRequest{Action: " get_status"})
	if res.Retcode != model.RetUnknownAction {
		t.Fatalf("padded action retcode=%d want %d", res.Retcode, model.RetUnknownAction)
	}
	// Locked actions stay allowed regardless of the group state.
	res = e.Execute(ctx, model.ActionRequest{Action: "get_status"})
	if res.Retcode != 0 {
		t.Fatalf("locked action denied: %+v", res)
	}
	// Unknown group denies ordinary actions.
	missing := permContext("srvA", "no-such-group")
	res = e.Execute(missing, sendGroupReq())
	if res.Retcode != permission.RetPermissionDenied {
		t.Fatalf("missing group retcode=%d want %d", res.Retcode, permission.RetPermissionDenied)
	}
}

func TestHotUpdateAndInternalAdminBypass(t *testing.T) {
	svc := newPermService(t, 100*time.Millisecond)
	permGroupUpdate(t, svc, func(g *model.PermissionGroup) {
		g.DefaultConcurrency = model.ConcurrencyLimit{Enabled: false}
		g.DefaultLimitEnabled = false
		g.Actions["send_group_msg"] = model.ActionPermission{Enabled: false}
	})
	host := &countingHost{fakeHost: &fakeHost{healthy: true}}
	e := newPermEngine(svc, host)
	external := permContext("srvA", permission.DefaultGroupID)

	if res := e.Execute(external, sendGroupReq()); res.Retcode != permission.RetPermissionDenied {
		t.Fatalf("expected denial: %+v", res)
	}
	// System internal call bypasses the disabled action.
	internalCtx := permission.InternalContext(context.Background(), "t")
	if res := e.Execute(internalCtx, sendGroupReq()); res.Retcode != 0 {
		t.Fatalf("internal call failed: %+v", res)
	}
	// Panel/admin path has no external principal and stays usable.
	if res := e.Execute(context.Background(), sendGroupReq()); res.Retcode != 0 {
		t.Fatalf("admin call failed: %+v", res)
	}
	if sends, _ := host.counts(); sends != 2 {
		t.Fatalf("expected 2 handler calls before enabling, got %d", sends)
	}
	// Hot update applies to the very next external request.
	permGroupUpdate(t, svc, func(g *model.PermissionGroup) {
		g.Actions["send_group_msg"] = model.ActionPermission{Enabled: true, LimitEnabled: false}
	})
	if res := e.Execute(external, sendGroupReq()); res.Retcode != 0 {
		t.Fatalf("hot enable did not apply: %+v", res)
	}
	if sends, _ := host.counts(); sends != 3 {
		t.Fatalf("expected 3 handler calls after enabling, got %d", sends)
	}
}

func TestLockedActionsAlwaysAllowedUnlimited(t *testing.T) {
	svc := newPermService(t, 50*time.Millisecond)
	host := &countingHost{fakeHost: &fakeHost{healthy: true}}
	e := newPermEngine(svc, host)
	ctx := permContext("srvA", permission.DefaultGroupID)
	locked := model.LockedActions()
	if len(locked) == 0 {
		t.Fatal("locked action list is empty")
	}
	for _, name := range locked {
		req := model.ActionRequest{Action: name}
		if name == "bf_api_type" {
			req.Params = map[string]json.RawMessage{"action": json.RawMessage(`"get_status"`)}
		}
		for i := 0; i < 30; i++ {
			res := e.Execute(ctx, req)
			if res.Retcode != 0 {
				t.Fatalf("locked action %s call %d failed: %+v", name, i, res)
			}
		}
	}
	// An ordinary action absent from the group is still denied.
	permGroupUpdate(t, svc, func(g *model.PermissionGroup) {
		delete(g.Actions, "send_group_msg")
	})
	if res := e.Execute(ctx, sendGroupReq()); res.Retcode != permission.RetPermissionDenied {
		t.Fatalf("absent action not denied: %+v", res)
	}
}

func TestRateLimitedReturns1429WithoutHandlerCall(t *testing.T) {
	svc := newPermService(t, 100*time.Millisecond)
	permGroupUpdate(t, svc, func(g *model.PermissionGroup) {
		g.DefaultConcurrency = model.ConcurrencyLimit{Enabled: false}
		g.Actions["send_group_msg"] = model.ActionPermission{
			Enabled: true, InheritLimit: false, LimitEnabled: true,
			Limit: model.RateLimit{Count: 5, Window: permission.WindowMinute},
		}
	})
	host := &countingHost{fakeHost: &fakeHost{healthy: true}}
	e := newPermEngine(svc, host)
	ctx := permContext("srvA", permission.DefaultGroupID)
	for i := 0; i < 5; i++ {
		res := e.Execute(ctx, sendGroupReq())
		if res.Retcode != 0 {
			t.Fatalf("call %d failed: %+v", i, res)
		}
	}
	if sends, _ := host.counts(); sends != 5 {
		t.Fatalf("handler calls=%d want 5", sends)
	}
	res := e.Execute(ctx, sendGroupReq())
	if res.Retcode != permission.RetRateLimited {
		t.Fatalf("rate limited retcode=%d want %d (%+v)", res.Retcode, permission.RetRateLimited, res)
	}
	if res.Wording != permission.WordingRateLimited {
		t.Fatalf("rate limit wording=%q", res.Wording)
	}
	if res.Retcode == permission.RetPermissionDenied || res.Wording == permission.WordingPermissionDenied {
		t.Fatalf("rate limit must be distinct from permission denial: %+v", res)
	}
	if sends, _ := host.counts(); sends != 5 {
		t.Fatalf("handler called while rate limited: sends=%d", sends)
	}
	// Another endpoint keeps an independent bucket.
	other := permContext("srvB", permission.DefaultGroupID)
	if res := e.Execute(other, sendGroupReq()); res.Retcode != 0 {
		t.Fatalf("independent server bucket failed: %+v", res)
	}
}

func TestConcurrencyLimitedReturns1430WithoutHandlerCall(t *testing.T) {
	svc := newPermService(t, 60*time.Millisecond)
	permGroupUpdate(t, svc, func(g *model.PermissionGroup) {
		g.DefaultConcurrency = model.ConcurrencyLimit{Enabled: true, Max: 1}
		g.DefaultLimitEnabled = false
		g.Actions["send_group_msg"] = model.ActionPermission{Enabled: true, LimitEnabled: false}
	})
	host := &blockingHost{fakeHost: &fakeHost{healthy: true}, started: make(chan struct{}, 4), release: make(chan struct{})}
	e := newPermEngine(svc, host)
	ctx := permContext("srvA", permission.DefaultGroupID)

	firstCh := make(chan model.ActionResult, 1)
	go func() { firstCh <- e.Execute(ctx, sendGroupReq()) }()
	select {
	case <-host.started:
	case <-time.After(time.Second):
		t.Fatal("first handler did not start")
	}
	start := time.Now()
	res := e.Execute(ctx, sendGroupReq())
	elapsed := time.Since(start)
	if res.Retcode != permission.RetConcurrencyLimited {
		t.Fatalf("concurrency retcode=%d want %d (%+v)", res.Retcode, permission.RetConcurrencyLimited, res)
	}
	if res.Wording != permission.WordingConcurrencyLimited {
		t.Fatalf("concurrency wording=%q", res.Wording)
	}
	if elapsed < 30*time.Millisecond {
		t.Fatalf("concurrency rejection did not wait: %v", elapsed)
	}
	if host.count() != 1 {
		t.Fatalf("handler called while concurrency limited: calls=%d", host.count())
	}
	close(host.release)
	select {
	case first := <-firstCh:
		if first.Retcode != 0 {
			t.Fatalf("first request failed: %+v", first)
		}
	case <-time.After(time.Second):
		t.Fatal("first request did not finish after release")
	}
	if res := e.Execute(ctx, sendGroupReq()); res.Retcode != 0 {
		t.Fatalf("slot not released after handler: %+v", res)
	}
	if host.count() != 2 {
		t.Fatalf("handler calls=%d want 2", host.count())
	}
}

func TestInstanceTotalConcurrencyThroughEngine(t *testing.T) {
	svc := newPermService(t, 60*time.Millisecond)
	if err := svc.SetInstanceConcurrency("t", model.ConcurrencyLimit{Enabled: true, Max: 1}); err != nil {
		t.Fatalf("set instance concurrency: %v", err)
	}
	permGroupUpdate(t, svc, func(g *model.PermissionGroup) {
		g.DefaultConcurrency = model.ConcurrencyLimit{Enabled: true, Max: 4}
		g.DefaultLimitEnabled = false
		g.Actions["send_group_msg"] = model.ActionPermission{Enabled: true, LimitEnabled: false}
	})
	host := &blockingHost{fakeHost: &fakeHost{healthy: true}, started: make(chan struct{}, 4), release: make(chan struct{})}
	e := newPermEngine(svc, host)
	a := permContext("srvA", permission.DefaultGroupID)
	b := permContext("srvB", permission.DefaultGroupID)
	firstCh := make(chan model.ActionResult, 1)
	go func() { firstCh <- e.Execute(a, sendGroupReq()) }()
	select {
	case <-host.started:
	case <-time.After(time.Second):
		t.Fatal("first handler did not start")
	}
	res := e.Execute(b, sendGroupReq())
	if res.Retcode != permission.RetConcurrencyLimited {
		t.Fatalf("instance total cap not enforced: %+v", res)
	}
	if host.count() != 1 {
		t.Fatalf("handler called on full instance: calls=%d", host.count())
	}
	close(host.release)
	select {
	case <-firstCh:
	case <-time.After(time.Second):
		t.Fatal("first request did not finish")
	}
	if res := e.Execute(b, sendGroupReq()); res.Retcode != 0 {
		t.Fatalf("instance slot not released: %+v", res)
	}
}
