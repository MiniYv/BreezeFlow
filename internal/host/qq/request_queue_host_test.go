package qq

import (
	"context"
	"encoding/json"
	"testing"
)

func TestGroupSystemMsgProjectionAndFilter(t *testing.T) {
	var gotParams []json.RawMessage
	reply := map[string]any{"result": 0, "notifies": []any{
		map[string]any{"seq": "7", "type": 7, "status": 1, "group": map[string]any{"groupCode": "123", "groupName": "g"}, "user1": map[string]any{"uid": "u_a", "nickName": "n1"}, "postscript": "hello"},
		map[string]any{"seq": "8", "type": 1, "status": 2, "group": map[string]any{"groupCode": "456", "groupName": "g2"}, "user1": map[string]any{"uid": "u_b", "nickName": "n2"}, "user2": map[string]any{"uid": "u_a", "nickName": "n1"}, "postscript": ""},
	}}
	svc := startFakeBridge(t, func(action string, params []json.RawMessage) any {
		if action == "getSingleScreenNotifies" {
			gotParams = params
		}
		return reply
	})
	list, err := svc.GroupSystemMsg(context.Background(), "pending", 20, 0, false)
	if err != nil {
		t.Fatalf("GroupSystemMsg: %v", err)
	}
	if len(gotParams) != 3 || string(gotParams[0]) != "false" || string(gotParams[1]) != `"0"` || string(gotParams[2]) != "20" {
		t.Fatalf("args: %s", gotParams)
	}
	invited := list["invited_requests"].([]map[string]any)
	joins := list["join_requests"].([]map[string]any)
	if len(invited) != 0 || len(joins) != 1 {
		t.Fatalf("pending filter: invited=%+v joins=%+v", invited, joins)
	}
	row := joins[0]
	if row["request_id"] != int64(7) || row["requester_uin"] != int64(10001) ||
		row["requester_nick"] != "n1" || row["message"] != "hello" ||
		row["group_id"] != int64(123) || row["group_name"] != "g" ||
		row["checked"] != false || row["actor"] != int64(0) {
		t.Fatalf("join projection: %+v", row)
	}

	all, err := svc.GroupSystemMsg(context.Background(), "all", 20, 0, false)
	if err != nil {
		t.Fatalf("GroupSystemMsg all: %v", err)
	}
	invited = all["invited_requests"].([]map[string]any)
	if len(invited) != 1 {
		t.Fatalf("invited: %+v", invited)
	}
	inv := invited[0]
	if inv["request_id"] != int64(8) || inv["invitor_uin"] != int64(10002) ||
		inv["invitor_nick"] != "n2" || inv["group_id"] != int64(456) ||
		inv["group_name"] != "g2" || inv["checked"] != true || inv["actor"] != int64(10001) {
		t.Fatalf("invite projection: %+v", inv)
	}
}

func TestGroupSystemMsgGroupAndPendingFilters(t *testing.T) {
	reply := map[string]any{"result": 0, "notifies": []any{
		map[string]any{"seq": "1", "type": 7, "status": 1, "group": map[string]any{"groupCode": "123", "groupName": "g"}, "user1": map[string]any{"uid": "u_a", "nickName": "n1"}},
		map[string]any{"seq": "2", "type": 7, "status": 2, "group": map[string]any{"groupCode": "123", "groupName": "g"}, "user1": map[string]any{"uid": "u_a", "nickName": "n1"}},
		map[string]any{"seq": "3", "type": 7, "status": 1, "group": map[string]any{"groupCode": "999", "groupName": "other"}, "user1": map[string]any{"uid": "u_a", "nickName": "n1"}},
	}}
	svc := startFakeBridge(t, func(action string, params []json.RawMessage) any { return reply })
	byGroup, err := svc.GroupSystemMsg(context.Background(), "all", 20, 123, false)
	if err != nil {
		t.Fatalf("group filter: %v", err)
	}
	if joins := byGroup["join_requests"].([]map[string]any); len(joins) != 2 {
		t.Fatalf("group filter kept %d rows, want 2", len(joins))
	}
	pending, err := svc.GroupSystemMsg(context.Background(), "all", 20, 0, true)
	if err != nil {
		t.Fatalf("pending filter: %v", err)
	}
	if joins := pending["join_requests"].([]map[string]any); len(joins) != 2 {
		t.Fatalf("pending filter kept %d rows, want 2", len(joins))
	}
}

func TestDoubtFriendsAddRequestProjection(t *testing.T) {
	var gotParams []json.RawMessage
	svc := startFakeBridge(t, func(action string, params []json.RawMessage) any {
		if action == "getDoubtBuddyReq" {
			gotParams = params
		}
		return map[string]any{"doubtList": []any{map[string]any{
			"uid": "u_a", "nick": "bob", "age": 20, "sex": 1, "reqTime": "1700000000",
			"msg": "hi", "source": "g", "reason": "r", "groupCode": "123",
		}}}
	})
	list, err := svc.DoubtFriendsAddRequest(context.Background(), 10)
	if err != nil {
		t.Fatalf("DoubtFriendsAddRequest: %v", err)
	}
	if len(gotParams) != 1 || string(gotParams[0]) != "10" {
		t.Fatalf("args: %s", gotParams)
	}
	if len(list) != 1 {
		t.Fatalf("doubt list len: %d", len(list))
	}
	row := list[0]
	if row["flag"] != "u_a" || row["uid"] != "u_a" || row["user_id"] != int64(10001) ||
		row["nick"] != "bob" || row["age"] != 20 || row["sex"] != 1 ||
		row["time"] != "1700000000" || row["reqTime"] != int64(1700000000) ||
		row["msg"] != "hi" || row["source"] != "g" || row["reason"] != "r" ||
		row["group_code"] != "123" || row["type"] != "doubt" {
		t.Fatalf("doubt projection: %+v", row)
	}
}

func TestSetDoubtFriendsAddRequestApprove(t *testing.T) {
	gotParams := make(chan []json.RawMessage, 1)
	svc := startFakeBridge(t, func(action string, params []json.RawMessage) any {
		if action == "approvalDoubtBuddyReq" {
			gotParams <- params
		}
		return nil
	})
	if err := svc.SetDoubtFriendsAddRequest(context.Background(), "u_a", true, "rmk"); err != nil {
		t.Fatalf("approve: %v", err)
	}
	params := <-gotParams
	if len(params) != 3 || string(params[0]) != `"u_a"` || string(params[1]) != `"rmk"` || string(params[2]) != `""` {
		t.Fatalf("args: %s", params)
	}
}

func TestSetDoubtFriendsAddRequestRejectUnsupported(t *testing.T) {
	calls := make(chan string, 1)
	svc := startFakeBridge(t, func(action string, params []json.RawMessage) any {
		calls <- action
		return nil
	})
	if err := svc.SetDoubtFriendsAddRequest(context.Background(), "u_a", false, ""); err == nil {
		t.Fatal("reject must answer an error")
	}
	select {
	case act := <-calls:
		t.Fatalf("reject must not hit the bridge, got %s", act)
	default:
	}
}
