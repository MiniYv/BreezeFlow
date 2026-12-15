package tests

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"obrt/internal/model"
	"obrt/internal/onebot/actions"
)

// requestQueueFake satisfies the full Deps interface through an embedded nil
// Deps, and overrides only the request-queue capabilities the actions call.
type requestQueueFake struct {
	actions.Deps
	groupMsgs    map[string]any
	doubts       []map[string]any
	groupStatus  string
	groupCount   int32
	groupID      int64
	onlyPending  bool
	doubtCount   int32
	calls        []doubtCall
	err          error
}

type doubtCall struct {
	flag    string
	approve bool
	remark  string
}

func (f *requestQueueFake) GroupSystemMsg(_ context.Context, status string, count int32, groupID int64, onlyPending bool) (map[string]any, error) {
	f.groupStatus = status
	f.groupCount = count
	f.groupID = groupID
	f.onlyPending = onlyPending
	return f.groupMsgs, f.err
}

func (f *requestQueueFake) DoubtFriendsAddRequest(_ context.Context, count int32) ([]map[string]any, error) {
	f.doubtCount = count
	return f.doubts, f.err
}

func (f *requestQueueFake) SetDoubtFriendsAddRequest(_ context.Context, flag string, approve bool, remark string) error {
	f.calls = append(f.calls, doubtCall{flag: flag, approve: approve, remark: remark})
	return f.err
}

func execRequestQueue(t *testing.T, r *actions.Registry, name string, params map[string]any) model.ActionResult {
	t.Helper()
	raw := map[string]json.RawMessage{}
	for k, v := range params {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("marshal %s: %v", k, err)
		}
		raw[k] = b
	}
	entry, ok := r.Resolve(name)
	if !ok {
		t.Fatalf("action %s not registered", name)
	}
	return r.Execute(context.Background(), entry, raw)
}

func TestRequestQueueActionsRegistered(t *testing.T) {
	r := actions.Build(nil)
	for _, name := range []string{
		"get_group_system_msg", "get_doubt_friends_add_request", "set_doubt_friends_add_request",
	} {
		if _, ok := r.Resolve(name); !ok {
			t.Fatalf("action %s not registered", name)
		}
	}
}

func TestRequestQueueBadParams(t *testing.T) {
	r := actions.Build(nil)
	cases := []struct {
		action string
		params map[string]any
	}{
		{"get_group_system_msg", map[string]any{"status": "bogus"}},
		{"get_group_system_msg", map[string]any{"count": 0}},
		{"get_group_system_msg", map[string]any{"count": 101}},
		{"get_group_system_msg", map[string]any{"count": "abc"}},
		{"get_doubt_friends_add_request", map[string]any{"count": -1}},
		{"get_doubt_friends_add_request", map[string]any{"count": 200}},
		{"set_doubt_friends_add_request", map[string]any{"approve": true}},
		{"set_doubt_friends_add_request", map[string]any{"flag": "u_abc"}},
		{"set_doubt_friends_add_request", map[string]any{"flag": "u_abc", "approve": "yes"}},
		{"set_doubt_friends_add_request", map[string]any{"flag": "", "approve": true}},
		{"set_doubt_friends_add_request", map[string]any{"flag": 12, "approve": true}},
	}
	for _, c := range cases {
		if res := execRequestQueue(t, r, c.action, c.params); res.Retcode != model.RetBadRequest {
			t.Fatalf("%s %v: want 1400, got %+v", c.action, c.params, res)
		}
	}
}

func TestRequestQueueWithoutCapability(t *testing.T) {
	r := actions.Build(nil)
	cases := []struct {
		action string
		params map[string]any
	}{
		{"get_group_system_msg", nil},
		{"get_doubt_friends_add_request", nil},
		{"set_doubt_friends_add_request", map[string]any{"flag": "u_abc", "approve": true}},
	}
	for _, c := range cases {
		if res := execRequestQueue(t, r, c.action, c.params); res.Retcode != model.RetFailed {
			t.Fatalf("%s: want RetFailed (no capability), got %+v", c.action, res)
		}
	}
}

func TestRequestQueueGetGroupSystemMsg(t *testing.T) {
	f := &requestQueueFake{
		groupMsgs: map[string]any{
			"invited_requests": []map[string]any{},
			"join_requests": []map[string]any{
				{"request_id": 1, "requester_uin": 10002},
			},
		},
	}
	r := actions.Build(f)

	res := execRequestQueue(t, r, "get_group_system_msg", map[string]any{"status": "pending", "count": 50})
	if res.Retcode != model.RetOK {
		t.Fatalf("get_group_system_msg: %+v", res)
	}
	if f.groupStatus != "pending" || f.groupCount != 50 {
		t.Fatalf("group args: status=%q count=%d", f.groupStatus, f.groupCount)
	}
	out, ok := res.Data.(map[string]any)
	if !ok || len(out["join_requests"].([]map[string]any)) != 1 {
		t.Fatalf("group payload shape: %+v", res.Data)
	}
}

func TestRequestQueueGetDoubtFriends(t *testing.T) {
	f := &requestQueueFake{
		doubts: []map[string]any{
			{"flag": "u_abc", "nick": "bob", "type": "doubt"},
		},
	}
	r := actions.Build(f)

	res := execRequestQueue(t, r, "get_doubt_friends_add_request", map[string]any{"count": 10})
	if res.Retcode != model.RetOK {
		t.Fatalf("get_doubt_friends_add_request: %+v", res)
	}
	if f.doubtCount != 10 {
		t.Fatalf("doubt count: %d", f.doubtCount)
	}
	out, ok := res.Data.([]map[string]any)
	if !ok || len(out) != 1 || out[0]["flag"] != "u_abc" {
		t.Fatalf("doubt payload shape: %+v", res.Data)
	}
}

func TestRequestQueueSetDoubtFriends(t *testing.T) {
	f := &requestQueueFake{}
	r := actions.Build(f)

	res := execRequestQueue(t, r, "set_doubt_friends_add_request", map[string]any{
		"flag": "u_abc", "approve": true, "remark": "hi",
	})
	if res.Retcode != model.RetOK || len(f.calls) != 1 {
		t.Fatalf("set doubt: %+v calls=%+v", res, f.calls)
	}
	if c := f.calls[0]; c.flag != "u_abc" || !c.approve || c.remark != "hi" {
		t.Fatalf("set doubt args: %+v", c)
	}
}

func TestRequestQueueHostError(t *testing.T) {
	f := &requestQueueFake{err: errors.New("boom")}
	r := actions.Build(f)
	if res := execRequestQueue(t, r, "get_group_system_msg", nil); res.Retcode != model.RetFailed {
		t.Fatalf("host error must map to RetFailed: %+v", res)
	}
}
