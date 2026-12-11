package qq

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
)

func TestShapeShutListKeepsOnlyActiveMutes(t *testing.T) {
	now := int64(1700000000)
	members := []GroupMember{
		{Uin: "10001", Nick: "alice", CardName: "alice-card", ShutUp: now + 100}, // active
		{Uin: "10002", Nick: "bob", ShutUp: now - 100},                           // expired
		{Uin: "10003", Nick: "carol", ShutUp: 0},                                 // never muted
		{Uin: "u_uid", Nick: "uid-member", ShutUp: now + 50},                     // non-numeric uin, dropped
	}
	got := shapeShutList(members, now)
	if len(got) != 1 {
		t.Fatalf("kept %d members, want 1: %+v", len(got), got)
	}
	row := got[0]
	if row["user_id"] != int64(10001) || row["nickname"] != "alice" || row["shut_up_time"] != now+100 {
		t.Fatalf("row: %+v", row)
	}
}

func TestShapeShutListFallsBackToCard(t *testing.T) {
	now := int64(1700000000)
	got := shapeShutList([]GroupMember{{Uin: "10001", Nick: "", CardName: "card-only", ShutUp: now + 1}}, now)
	if len(got) != 1 || got[0]["nickname"] != "card-only" {
		t.Fatalf("card fallback: %+v", got)
	}
}

func TestShapeNoticesProjectsFeeds(t *testing.T) {
	feeds := []bulletinFeed{{
		Uin:         "10001",
		PublishTime: "1700000000",
		Msg: bulletinMsg{Text: "hello", Pics: []bulletinPic{
			{ID: "pic-1", Width: float64(640), Height: float64(480)},
		}},
	}}
	got := shapeNotices(feeds)
	if len(got) != 1 {
		t.Fatalf("got %d notices, want 1: %+v", len(got), got)
	}
	row := got[0]
	if row["sender_id"] != int64(10001) || row["publish_time"] != int64(1700000000) {
		t.Fatalf("row: %+v", row)
	}
	msg := row["message"].(map[string]any)
	if msg["text"] != "hello" {
		t.Fatalf("text: %+v", msg)
	}
	images := msg["images"].([]map[string]any)
	if len(images) != 1 || images[0]["id"] != "pic-1" || images[0]["width"] != "640" || images[0]["height"] != "480" {
		t.Fatalf("images: %+v", images)
	}
}

func TestShapeNoticesEmptyImages(t *testing.T) {
	got := shapeNotices([]bulletinFeed{{Uin: "1", PublishTime: "1", Msg: bulletinMsg{Text: "no pics"}}})
	if len(got) != 1 {
		t.Fatalf("got %d, want 1: %+v", len(got), got)
	}
	images := got[0]["message"].(map[string]any)["images"].([]map[string]any)
	if images == nil || len(images) != 0 {
		t.Fatalf("images must be an empty array, got %+v", images)
	}
}

func TestGroupShutListCallsMemberList(t *testing.T) {
	var gotName string
	svc := &Service{http: &http.Client{Transport: rqTransport(func(r *http.Request) (*http.Response, error) {
		var req struct {
			Name string            `json:"name"`
			Args []json.RawMessage `json:"args"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, err
		}
		gotName = req.Name
		return rqRespond(`{"errCode":0,"members":[` +
			`{"uin":"10001","nick":"alice","shutUpTime":1893456000},` +
			`{"uin":"10002","nick":"bob","shutUpTime":0}]}`), nil
	})}}
	list, err := svc.GroupShutList(context.Background(), 30001)
	if err != nil {
		t.Fatalf("GroupShutList: %v", err)
	}
	if gotName != "groupMembers" {
		t.Fatalf("call name: %s", gotName)
	}
	// 1893456000 is 2030-01-01, still in the future relative to any test run.
	if len(list) != 1 || list[0]["user_id"] != int64(10001) || list[0]["nickname"] != "alice" {
		t.Fatalf("list: %+v", list)
	}
}

func TestGroupNoticeShapesBulletinFeeds(t *testing.T) {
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
		return rqRespond(`{"feeds":[` +
			`{"uin":"10001","publishTime":"1700000000","msg":{"text":"hi","pics":[{"id":"p","width":"640","height":"480"}]}}]}`), nil
	})}}
	list, err := svc.GroupNotice(context.Background(), 30001)
	if err != nil {
		t.Fatalf("GroupNotice: %v", err)
	}
	if gotName != "groupBulletinList" {
		t.Fatalf("call name: %s", gotName)
	}
	if len(gotArgs) != 1 || string(gotArgs[0]) != `"30001"` {
		t.Fatalf("args: %s", gotArgs)
	}
	if len(list) != 1 || list[0]["sender_id"] != int64(10001) {
		t.Fatalf("list: %+v", list)
	}
}

func TestSendGroupNoticeChecksResult(t *testing.T) {
	var gotArgs []json.RawMessage
	svc := &Service{http: &http.Client{Transport: rqTransport(func(r *http.Request) (*http.Response, error) {
		var req struct {
			Name string            `json:"name"`
			Args []json.RawMessage `json:"args"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, err
		}
		gotArgs = req.Args
		return rqRespond(`{"result":0,"errMsg":""}`), nil
	})}}
	if err := svc.SendGroupNotice(context.Background(), 30001, "hello", ""); err != nil {
		t.Fatalf("SendGroupNotice: %v", err)
	}
	if len(gotArgs) != 3 || string(gotArgs[0]) != `"30001"` || string(gotArgs[1]) != `"hello"` || string(gotArgs[2]) != `""` {
		t.Fatalf("args: %s", gotArgs)
	}
}

func TestSendGroupNoticeRejectsNonZeroResult(t *testing.T) {
	svc := &Service{http: &http.Client{Transport: rqTransport(func(r *http.Request) (*http.Response, error) {
		return rqRespond(`{"result":1,"errMsg":"permission denied"}`), nil
	})}}
	if err := svc.SendGroupNotice(context.Background(), 30001, "hello", ""); err == nil {
		t.Fatal("non-zero result must surface as an error")
	}
}
