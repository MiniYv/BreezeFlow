package permission

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"obrt/internal/model"
	"obrt/internal/obs"
)

func auditEntries(log *obs.Logger) []obs.Entry {
	var out []obs.Entry
	for _, e := range log.Recent(0, obs.Debug, 4000) {
		if strings.Contains(e.Scope, "audit") {
			out = append(out, e)
		}
	}
	return out
}

func findAudit(log *obs.Logger, action, result string) (obs.Entry, bool) {
	entries := auditEntries(log)
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		if e.Fields["action"] == action && e.Fields["result"] == result {
			return e, true
		}
	}
	return obs.Entry{}, false
}

func assertNoSecret(t *testing.T, log *obs.Logger, secret string) {
	t.Helper()
	for _, e := range log.Recent(0, obs.Debug, 4000) {
		if strings.Contains(e.Msg, secret) || strings.Contains(e.Line, secret) {
			t.Fatalf("secret leaked in log line: %q", e.Msg)
		}
		for k, v := range e.Fields {
			if strings.Contains(v, secret) {
				t.Fatalf("secret leaked in field %s: %q", k, v)
			}
		}
	}
}

func TestAuditRecordsAllOutcomesWithoutToken(t *testing.T) {
	clock := newFakeClock()
	log := obs.New(obs.Debug, 4000, io.Discard)
	svc, _ := newTestService(t, Options{Log: log, Now: clock.Now, Wait: 60 * time.Millisecond})
	updateGroup(t, svc, DefaultGroupID, func(g *model.PermissionGroup) {
		g.DefaultConcurrency = model.ConcurrencyLimit{Enabled: false}
		g.DefaultLimitEnabled = true
		g.DefaultLimit = model.RateLimit{Count: 5, Window: WindowMinute}
		g.Actions["send_group_msg"] = model.ActionPermission{Enabled: false}
		g.Actions["get_group_list"] = model.ActionPermission{Enabled: true, InheritLimit: true, LimitEnabled: true}
	})
	p := externalPrincipal("inst-a", "srv-a", DefaultGroupID)
	params := map[string]json.RawMessage{
		"access_token": json.RawMessage(`"supersecret-token-value"`),
		"token":        json.RawMessage(`"another-secret"`),
		"message":      json.RawMessage(`"` + strings.Repeat("x", 300) + `"`),
		"group_id":     json.RawMessage(`123`),
	}
	ctx := model.WithPrincipal(context.Background(), p)
	if lease, dec := svc.Begin(ctx, Request{Principal: p, HasPrincipal: true, InstanceID: "inst-a", Action: "send_group_msg", Params: params}); lease != nil {
		t.Fatalf("disabled action allowed: %+v", dec)
	}
	e, ok := findAudit(log, "send_group_msg", OutcomeDenied)
	if !ok {
		t.Fatalf("denied audit missing: %+v", auditEntries(log))
	}
	if e.Fields["retcode"] != "1403" || e.Fields["protocol"] != "onebot" ||
		e.Fields["instance"] != "inst-a" || e.Fields["endpoint"] != "srv-a" ||
		e.Fields["group"] != DefaultGroupID {
		t.Fatalf("audit fields wrong: %+v", e.Fields)
	}
	if strings.Contains(e.Fields["params"], "supersecret-token-value") || strings.Contains(e.Fields["params"], "another-secret") {
		t.Fatalf("token leaked in audit params: %s", e.Fields["params"])
	}
	if !strings.Contains(e.Fields["params"], "<redacted>") {
		t.Fatalf("sensitive key not marked redacted: %s", e.Fields["params"])
	}
	if strings.Contains(e.Fields["params"], strings.Repeat("x", 150)) {
		t.Fatalf("long message body not truncated: %s", e.Fields["params"])
	}
	lease, dec := beginWith(t, svc, p, "get_status")
	if lease == nil {
		t.Fatalf("locked action denied: %+v", dec)
	}
	lease.Finish(0)
	e, ok = findAudit(log, "get_status", OutcomeAllowed)
	if !ok || e.Fields["retcode"] != "0" {
		t.Fatalf("allowed audit missing: %+v", e.Fields)
	}
	for i := 0; i < 5; i++ {
		lease, dec := beginWith(t, svc, p, "get_group_list")
		if lease == nil {
			t.Fatalf("call %d denied: %+v", i, dec)
		}
		lease.Finish(0)
	}
	if lease, dec := beginWith(t, svc, p, "get_group_list"); lease != nil {
		t.Fatalf("expected rate limit: %+v", dec)
	}
	e, ok = findAudit(log, "get_group_list", OutcomeRateLimited)
	if !ok || e.Fields["retcode"] != "1429" {
		t.Fatalf("rate limited audit missing: %+v", e.Fields)
	}
	// Concurrency outcome uses its own result and retcode.
	updateGroup(t, svc, DefaultGroupID, func(g *model.PermissionGroup) {
		g.DefaultConcurrency = model.ConcurrencyLimit{Enabled: true, Max: 1}
		g.Actions["get_group_list"] = model.ActionPermission{Enabled: true, LimitEnabled: false}
	})
	held, dec := beginWith(t, svc, p, "get_group_list")
	if held == nil {
		t.Fatalf("hold lease: %+v", dec)
	}
	if lease, dec := beginWith(t, svc, p, "get_group_list"); lease != nil {
		t.Fatalf("expected concurrency limit: %+v", dec)
	}
	e, ok = findAudit(log, "get_group_list", OutcomeConcurrencyLimited)
	if !ok || e.Fields["retcode"] != "1430" {
		t.Fatalf("concurrency audit missing: %+v", e.Fields)
	}
	held.Finish(0)
	assertNoSecret(t, log, "supersecret-token-value")
	assertNoSecret(t, log, "another-secret")
}

func TestAuditUnknownActionRecorded(t *testing.T) {
	log := obs.New(obs.Debug, 1000, io.Discard)
	svc, _ := newTestService(t, Options{Log: log})
	p := externalPrincipal("i1", "s1", DefaultGroupID)
	ctx := model.WithPrincipal(context.Background(), p)
	svc.AuditUnknown(ctx, "i1", "no_such_action", map[string]json.RawMessage{"bot_token": json.RawMessage(`"hidden"`)})
	e, ok := findAudit(log, "no_such_action", OutcomeDenied)
	if !ok || e.Fields["retcode"] != "1404" {
		t.Fatalf("unknown audit missing: %+v", e.Fields)
	}
	if strings.Contains(e.Fields["params"], "hidden") {
		t.Fatalf("token leaked: %s", e.Fields["params"])
	}
}


func TestAuditUnknownActionWordingDoesNotSayGroupDisabled(t *testing.T) {
	log := obs.New(obs.Debug, 4000, io.Discard)
	svc, _ := newTestService(t, Options{Log: log, Now: newFakeClock().Now, Wait: 60 * time.Millisecond})
	ctx := model.WithPrincipal(context.Background(), externalPrincipal("i1", "ws", DefaultGroupID))
	svc.AuditUnknown(ctx, "i1", "fetch_sys_faces", map[string]json.RawMessage{})
	entries := auditEntries(log)
	if len(entries) == 0 {
		t.Fatal("no audit entry recorded")
	}
	last := entries[len(entries)-1]
	if !strings.Contains(last.Msg, "未知动作") {
		t.Fatalf("unknown action wording missing: %q", last.Msg)
	}
	if strings.Contains(last.Msg, "未启用") {
		t.Fatalf("unknown action wrongly reported as disabled-in-group: %q", last.Msg)
	}
	if last.Fields["retcode"] != "1404" {
		t.Fatalf("unknown action retcode = %q", last.Fields["retcode"])
	}
}
