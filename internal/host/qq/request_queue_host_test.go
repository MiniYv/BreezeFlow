package qq

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

// rqTransport mimics the bridge's /call endpoint so a *Service can be driven
// without a live QQ client.
type rqTransport func(*http.Request) (*http.Response, error)

func (f rqTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func rqRespond(replyJSON string) *http.Response {
	body, _ := json.Marshal(map[string]any{"ok": true, "json": replyJSON})
	return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header),
		Body: io.NopCloser(strings.NewReader(string(body)))}
}

func TestGroupSystemMsgProjectionAndFilter(t *testing.T) {
	var gotName string
	var gotArgs []json.RawMessage
	svc := &Service{http: &http.Client{Transport: rqTransport(func(r *http.Request) (*http.Response, error) {
		var req struct {
			Name string            `json:"name"`
			Args []json.RawMessage `json:"args"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, err
		}
		gotName = req.Name
		gotArgs = req.Args
		return rqRespond(`{"result":0,"notifies":[` +
			`{"seq":"7","type":7,"status":1,"group":{"groupCode":"123","groupName":"g"},"user1":{"uid":"u_1","nickName":"n1"},"postscript":"hello"},` +
			`{"seq":"8","type":1,"status":2,"group":{"groupCode":"456","groupName":"g2"},"user1":{"uid":"u_2","nickName":"n2"},"postscript":""}]}`), nil
	})}}

	list, err := svc.GroupSystemMsg(context.Background(), "pending", 20)
	if err != nil {
		t.Fatalf("GroupSystemMsg: %v", err)
	}
	if gotName != "getSingleScreenNotifies" {
		t.Fatalf("call name: %s", gotName)
	}
	if len(gotArgs) != 3 || string(gotArgs[0]) != "false" || string(gotArgs[1]) != `"0"` || string(gotArgs[2]) != "20" {
		t.Fatalf("args: %s", gotArgs)
	}
	if len(list) != 1 {
		t.Fatalf("pending filter kept %d rows, want 1", len(list))
	}
	row := list[0]
	if row["request_id"] != "7" || row["type"] != 7 || row["status"] != 1 ||
		row["group_id"] != "123" || row["group_name"] != "g" ||
		row["requester_uid"] != "u_1" || row["requester_nick"] != "n1" ||
		row["message"] != "hello" || row["checked"] != false {
		t.Fatalf("projection: %+v", row)
	}
}

func TestGroupSystemMsgBareArrayReply(t *testing.T) {
	svc := &Service{http: &http.Client{Transport: rqTransport(func(r *http.Request) (*http.Response, error) {
		return rqRespond(`[{"seq":"9","type":7,"status":1,"group":{"groupCode":"x","groupName":"y"},"user1":{"uid":"u_3","nickName":"n3"},"postscript":""}]`), nil
	})}}
	list, err := svc.GroupSystemMsg(context.Background(), "all", 20)
	if err != nil {
		t.Fatalf("bare array reply: %v", err)
	}
	if len(list) != 1 || list[0]["request_id"] != "9" {
		t.Fatalf("bare array projection: %+v", list)
	}
}

func TestDoubtFriendsAddRequestProjection(t *testing.T) {
	var gotName string
	var gotArgs []json.RawMessage
	svc := &Service{http: &http.Client{Transport: rqTransport(func(r *http.Request) (*http.Response, error) {
		var req struct {
			Name string            `json:"name"`
			Args []json.RawMessage `json:"args"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, err
		}
		gotName = req.Name
		gotArgs = req.Args
		return rqRespond(`{"doubtList":[{"uid":"u_a","nick":"bob","age":20,"sex":1,"reqTime":"1700000000","msg":"hi","source":"g","reason":"r","groupCode":"123"}]}`), nil
	})}}

	list, err := svc.DoubtFriendsAddRequest(context.Background(), 10)
	if err != nil {
		t.Fatalf("DoubtFriendsAddRequest: %v", err)
	}
	if gotName != "getDoubtBuddyReq" {
		t.Fatalf("call name: %s", gotName)
	}
	if len(gotArgs) != 1 || string(gotArgs[0]) != "10" {
		t.Fatalf("args: %s", gotArgs)
	}
	if len(list) != 1 {
		t.Fatalf("doubt list len: %d", len(list))
	}
	row := list[0]
	if row["flag"] != "u_a" || row["nick"] != "bob" || row["age"] != 20 ||
		row["sex"] != 1 || row["time"] != "1700000000" || row["type"] != "doubt" {
		t.Fatalf("doubt projection: %+v", row)
	}
}

func TestSetDoubtFriendsAddRequestApprove(t *testing.T) {
	var gotName string
	var gotArgs []json.RawMessage
	svc := &Service{http: &http.Client{Transport: rqTransport(func(r *http.Request) (*http.Response, error) {
		var req struct {
			Name string            `json:"name"`
			Args []json.RawMessage `json:"args"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, err
		}
		gotName = req.Name
		gotArgs = req.Args
		return rqRespond(`null`), nil
	})}}

	if err := svc.SetDoubtFriendsAddRequest(context.Background(), "u_a", true, "rmk"); err != nil {
		t.Fatalf("approve: %v", err)
	}
	if gotName != "approvalDoubtBuddyReq" {
		t.Fatalf("call name: %s", gotName)
	}
	if len(gotArgs) != 3 || string(gotArgs[0]) != `"u_a"` || string(gotArgs[1]) != `"rmk"` || string(gotArgs[2]) != `""` {
		t.Fatalf("args: %s", gotArgs)
	}
}

func TestSetDoubtFriendsAddRequestRejectUnsupported(t *testing.T) {
	calls := 0
	svc := &Service{http: &http.Client{Transport: rqTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		return rqRespond(`null`), nil
	})}}
	if err := svc.SetDoubtFriendsAddRequest(context.Background(), "u_a", false, ""); err == nil {
		t.Fatal("reject must answer an error")
	}
	if calls != 0 {
		t.Fatalf("reject must not hit the bridge, calls=%d", calls)
	}
}
