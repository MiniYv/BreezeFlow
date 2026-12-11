package tests

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"obrt/internal/model"
	"obrt/internal/onebot/actions"
)

// friendFake satisfies Deps via an embedded nil Deps and overrides only the
// friend capabilities; other methods would panic, so use it for friend actions.
type friendFake struct {
	actions.Deps
	calls []friendCall
	cats  []map[string]any
	err   error
}

type friendCall struct {
	op      string
	userID  int64
	uid     string
	flag    string
	approve bool
	remark  string
}

func (f *friendFake) HandleFriendRequest(_ context.Context, flag string, approve bool, remark string) error {
	f.calls = append(f.calls, friendCall{op: "request", flag: flag, approve: approve, remark: remark})
	return f.err
}

func (f *friendFake) DeleteFriend(_ context.Context, userID int64, uid string) error {
	f.calls = append(f.calls, friendCall{op: "delete", userID: userID, uid: uid})
	return f.err
}

func (f *friendFake) SetFriendRemark(_ context.Context, userID int64, remark string) error {
	f.calls = append(f.calls, friendCall{op: "remark", userID: userID, remark: remark})
	return f.err
}

func (f *friendFake) FriendsWithCategory(_ context.Context) ([]map[string]any, error) {
	return f.cats, f.err
}

func execFriend(t *testing.T, r *actions.Registry, name string, params map[string]any) model.ActionResult {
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

func TestFriendActionsRegistered(t *testing.T) {
	r := actions.Build(nil)
	for _, name := range []string{
		"set_friend_add_request", "delete_friend",
		"get_friends_with_category", "set_friend_remark",
	} {
		if _, ok := r.Resolve(name); !ok {
			t.Fatalf("action %s not registered", name)
		}
	}
}

func TestFriendActionsBadParams(t *testing.T) {
	r := actions.Build(nil)
	cases := []struct {
		action string
		params map[string]any
	}{
		{"set_friend_add_request", map[string]any{"approve": true}},
		{"set_friend_add_request", map[string]any{"flag": "abc"}},
		{"set_friend_add_request", map[string]any{"flag": 12, "approve": true}},
		{"set_friend_add_request", map[string]any{"flag": "abc", "approve": "yes"}},
		{"delete_friend", map[string]any{}},
		{"delete_friend", map[string]any{"user_id": 0}},
		{"delete_friend", map[string]any{"user_id": -1}},
		{"delete_friend", map[string]any{"uid": ""}},
		{"set_friend_remark", map[string]any{"user_id": 10002}},
		{"set_friend_remark", map[string]any{"remark": "x"}},
		{"set_friend_remark", map[string]any{"user_id": "abc", "remark": "x"}},
	}
	for _, c := range cases {
		if res := execFriend(t, r, c.action, c.params); res.Retcode != model.RetBadRequest {
			t.Fatalf("%s %v: want 1400, got %+v", c.action, c.params, res)
		}
	}
}

func TestFriendActionsWithoutCapability(t *testing.T) {
	r := actions.Build(nil)
	cases := []struct {
		action string
		params map[string]any
	}{
		{"set_friend_add_request", map[string]any{"flag": "abc", "approve": true}},
		{"delete_friend", map[string]any{"user_id": 10002}},
		{"get_friends_with_category", nil},
		{"set_friend_remark", map[string]any{"user_id": 10002, "remark": "x"}},
	}
	for _, c := range cases {
		if res := execFriend(t, r, c.action, c.params); res.Retcode != model.RetFailed {
			t.Fatalf("%s: want RetFailed (no capability), got %+v", c.action, res)
		}
	}
}

func TestFriendActionsCallHost(t *testing.T) {
	f := &friendFake{}
	r := actions.Build(f)

	res := execFriend(t, r, "set_friend_add_request", map[string]any{
		"flag": "f1", "approve": true, "remark": "hi",
	})
	if res.Retcode != model.RetOK || len(f.calls) != 1 {
		t.Fatalf("add request: %+v calls=%+v", res, f.calls)
	}
	if c := f.calls[0]; c.op != "request" || c.flag != "f1" || !c.approve || c.remark != "hi" {
		t.Fatalf("add request args: %+v", c)
	}

	f.calls = nil
	res = execFriend(t, r, "delete_friend", map[string]any{"user_id": 10002})
	if res.Retcode != model.RetOK || len(f.calls) != 1 {
		t.Fatalf("delete: %+v calls=%+v", res, f.calls)
	}
	if c := f.calls[0]; c.op != "delete" || c.userID != 10002 || c.uid != "" {
		t.Fatalf("delete args: %+v", c)
	}

	f.calls = nil
	res = execFriend(t, r, "delete_friend", map[string]any{"uid": "u_abc"})
	if res.Retcode != model.RetOK || len(f.calls) != 1 {
		t.Fatalf("delete by uid: %+v calls=%+v", res, f.calls)
	}
	if c := f.calls[0]; c.op != "delete" || c.userID != 0 || c.uid != "u_abc" {
		t.Fatalf("delete by uid args: %+v", c)
	}

	f.calls = nil
	res = execFriend(t, r, "set_friend_remark", map[string]any{"user_id": 10003, "remark": "boss"})
	if res.Retcode != model.RetOK || len(f.calls) != 1 {
		t.Fatalf("remark: %+v calls=%+v", res, f.calls)
	}
	if c := f.calls[0]; c.op != "remark" || c.userID != 10003 || c.remark != "boss" {
		t.Fatalf("remark args: %+v", c)
	}

	f.cats = []map[string]any{
		{
			"category_id": int64(1), "category_name": "默认分组",
			"friends": []map[string]any{{"user_id": int64(10002), "nickname": "bob", "remark": "friend"}},
		},
		{"category_id": int64(2), "category_name": "同事", "friends": []map[string]any{}},
	}
	res = execFriend(t, r, "get_friends_with_category", nil)
	if res.Retcode != model.RetOK {
		t.Fatalf("friends with category: %+v", res)
	}
	out, ok := res.Data.([]map[string]any)
	if !ok || len(out) != 2 {
		t.Fatalf("friends payload shape: %+v", res.Data)
	}
	if out[0]["category_id"] != int64(1) || out[0]["category_name"] != "默认分组" {
		t.Fatalf("category 0: %+v", out[0])
	}
	friends, _ := out[0]["friends"].([]map[string]any)
	if len(friends) != 1 || friends[0]["user_id"] != int64(10002) ||
		friends[0]["nickname"] != "bob" || friends[0]["remark"] != "friend" {
		t.Fatalf("friend 0: %+v", friends)
	}
	if empty, _ := out[1]["friends"].([]map[string]any); len(empty) != 0 {
		t.Fatalf("empty category: %+v", out[1])
	}
}

func TestFriendHostError(t *testing.T) {
	f := &friendFake{err: errors.New("boom")}
	r := actions.Build(f)
	if res := execFriend(t, r, "delete_friend", map[string]any{"user_id": 10002}); res.Retcode != model.RetFailed {
		t.Fatalf("host error must map to RetFailed: %+v", res)
	}
}
