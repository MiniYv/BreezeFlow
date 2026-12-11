package qq

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
)

// friendHostTransport records every bridge call and answers with a canned body,
// so the arg marshalling and result shaping are checked without a live bridge.
type friendHostTransport struct {
	mu     sync.Mutex
	calls  []friendHostCall
	routes map[string]any
}

type friendHostCall struct {
	name string
	args []json.RawMessage
}

func (t *friendHostTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	var req struct {
		Name string            `json:"name"`
		Args []json.RawMessage `json:"args"`
	}
	body, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(body, &req)
	t.mu.Lock()
	t.calls = append(t.calls, friendHostCall{name: req.Name, args: req.Args})
	t.mu.Unlock()
	result, ok := t.routes[req.Name]
	if !ok {
		result = nil
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(bridgeBody(result))),
		Header:     make(http.Header),
	}, nil
}

func (t *friendHostTransport) callsFor(name string) [][]json.RawMessage {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out [][]json.RawMessage
	for _, c := range t.calls {
		if c.name == name {
			out = append(out, c.args)
		}
	}
	return out
}

// bridgeBody renders a result the way the real bridge server does: the value is
// JSON-serialised, then embedded as a JSON string under "json".
func bridgeBody(result any) string {
	inner, _ := json.Marshal(result)
	body, _ := json.Marshal(map[string]any{"ok": true, "json": string(inner)})
	return string(body)
}

func newFriendHostService(routes map[string]any) (*friendHostTransport, *Service) {
	tr := &friendHostTransport{routes: routes}
	return tr, &Service{http: &http.Client{Transport: tr}, uidCache: map[string]string{}}
}

func strArg(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var v string
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("string arg %s: %v", raw, err)
	}
	return v
}

func boolArg(t *testing.T, raw json.RawMessage) bool {
	t.Helper()
	var v bool
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("bool arg %s: %v", raw, err)
	}
	return v
}

func TestParseFriendFlag(t *testing.T) {
	cases := []struct {
		flag, uid, req string
		ok             bool
	}{
		{"u_abc|1700000000", "u_abc", "1700000000", true},
		{"u_abc|1700000000|extra", "", "", false},
		{"no-pipe", "", "", false},
		{"|1700000000", "", "1700000000", false},
		{"u_abc|", "u_abc", "", false},
	}
	for _, c := range cases {
		uid, req, ok := parseFriendFlag(c.flag)
		if uid != c.uid || req != c.req || ok != c.ok {
			t.Fatalf("parseFriendFlag(%q) = (%q,%q,%v)", c.flag, uid, req, ok)
		}
	}
}

func TestCategoryID(t *testing.T) {
	cases := []struct {
		v    any
		want int64
	}{
		{float64(3), 3},
		{"3", 3},
		{json.Number("4"), 4},
		{nil, 0},
		{"abc", 0},
	}
	for _, c := range cases {
		if got := categoryID(c.v); got != c.want {
			t.Fatalf("categoryID(%v) = %d, want %d", c.v, got, c.want)
		}
	}
}

func TestHandleFriendRequestApprove(t *testing.T) {
	tr, svc := newFriendHostService(map[string]any{})
	if err := svc.HandleFriendRequest(context.Background(), "u_abc|1700000000", true, "hi"); err != nil {
		t.Fatalf("handle: %v", err)
	}
	apply := tr.callsFor("friendApply")
	if len(apply) != 1 {
		t.Fatalf("friendApply calls = %d", len(apply))
	}
	if strArg(t, apply[0][0]) != "u_abc" || strArg(t, apply[0][1]) != "1700000000" || !boolArg(t, apply[0][2]) {
		t.Fatalf("friendApply args = %s", rawJSON(apply[0]))
	}
	remark := tr.callsFor("friendRemark")
	if len(remark) != 1 || strArg(t, remark[0][0]) != "u_abc" || strArg(t, remark[0][1]) != "hi" {
		t.Fatalf("friendRemark args = %s", rawJSON(remark[0]))
	}
}

func TestHandleFriendRequestReject(t *testing.T) {
	tr, svc := newFriendHostService(map[string]any{})
	if err := svc.HandleFriendRequest(context.Background(), "u_abc|1700000000", false, ""); err != nil {
		t.Fatalf("handle: %v", err)
	}
	apply := tr.callsFor("friendApply")
	if len(apply) != 1 || boolArg(t, apply[0][2]) {
		t.Fatalf("friendApply args = %s", rawJSON(apply[0]))
	}
	if n := len(tr.callsFor("friendRemark")); n != 0 {
		t.Fatalf("reject must not set remark, got %d calls", n)
	}
}

func TestHandleFriendRequestBadFlag(t *testing.T) {
	tr, svc := newFriendHostService(map[string]any{})
	if err := svc.HandleFriendRequest(context.Background(), "no-pipe", true, ""); err == nil {
		t.Fatal("bad flag must fail")
	}
	if len(tr.calls) != 0 {
		t.Fatalf("bad flag reached the bridge: %d calls", len(tr.calls))
	}
}

func TestDeleteFriend(t *testing.T) {
	tr, svc := newFriendHostService(map[string]any{"uidFromConverter": "u_abc"})

	if err := svc.DeleteFriend(context.Background(), 0, "u_abc"); err != nil {
		t.Fatalf("delete by uid: %v", err)
	}
	del := tr.callsFor("friendDelete")
	if len(del) != 1 || strArg(t, del[0][0]) != "u_abc" {
		t.Fatalf("friendDelete args = %s", rawJSON(del[0]))
	}

	if err := svc.DeleteFriend(context.Background(), 10002, ""); err != nil {
		t.Fatalf("delete by user_id: %v", err)
	}
	del = tr.callsFor("friendDelete")
	if len(del) != 2 || strArg(t, del[1][0]) != "u_abc" {
		t.Fatalf("second friendDelete args = %s", rawJSON(del[1]))
	}

	if err := svc.DeleteFriend(context.Background(), 0, ""); err == nil {
		t.Fatal("delete with no target must fail")
	}
}

func TestSetFriendRemark(t *testing.T) {
	tr, svc := newFriendHostService(map[string]any{"uidFromConverter": "u_abc"})
	if err := svc.SetFriendRemark(context.Background(), 10002, "boss"); err != nil {
		t.Fatalf("set remark: %v", err)
	}
	remark := tr.callsFor("friendRemark")
	if len(remark) != 1 || strArg(t, remark[0][0]) != "u_abc" || strArg(t, remark[0][1]) != "boss" {
		t.Fatalf("friendRemark args = %s", rawJSON(remark[0]))
	}
}

func TestFriendsWithCategory(t *testing.T) {
	tr, svc := newFriendHostService(map[string]any{
		"friendsWithCategory": map[string]any{
			"result": 0,
			"categories": []map[string]any{
				{"id": 1, "name": "默认分组", "uids": []string{"u_abc"}},
				{"id": "2", "name": "同事", "uids": []string{}},
			},
		},
		"coreInfo": []map[string]any{
			{"key": "u_abc", "value": map[string]any{"coreInfo": map[string]any{"nick": "bob", "remark": "friend"}}},
		},
		"uinFromUid": "10002",
	})

	got, err := svc.FriendsWithCategory(context.Background())
	if err != nil {
		t.Fatalf("friends with category: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("categories = %d: %#v", len(got), got)
	}
	first := got[0]
	if first["category_id"] != int64(1) || first["category_name"] != "默认分组" {
		t.Fatalf("category 0: %#v", first)
	}
	friends := first["friends"].([]map[string]any)
	if len(friends) != 1 || friends[0]["user_id"] != int64(10002) ||
		friends[0]["nickname"] != "bob" || friends[0]["remark"] != "friend" {
		t.Fatalf("friend 0: %#v", friends)
	}
	if got[1]["category_id"] != int64(2) {
		t.Fatalf("string category id: %#v", got[1])
	}
	if n := len(tr.callsFor("friendsWithCategory")); n != 1 {
		t.Fatalf("friendsWithCategory calls = %d", n)
	}
}
