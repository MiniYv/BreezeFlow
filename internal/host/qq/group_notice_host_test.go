package qq

import (
	"context"
	"encoding/json"
	"testing"

	"obrt/internal/model"
)

// startFakeBridge starts a fake goq pipe and answers each command with handle.
func startFakeBridge(t *testing.T, handle func(action string, params []json.RawMessage) any) *Service {
	t.Helper()
	g := newGoqClient()
	f := newFakeGoq(g, t)
	if err := f.hello(100001); err != nil {
		t.Fatalf("hello: %v", err)
	}
	waitReady(t, g, 100001)
	svc := &Service{goq: g, goqUIN: 100001, uidCache: map[string]string{"10001": "u_a", "10002": "u_b"}}
	go func() {
		for {
			raw, err := f.fc.ReadFrame()
			if err != nil {
				return
			}
			var frm goqFrame
			if json.Unmarshal(raw, &frm) != nil {
				return
			}
			var cmd struct {
				Action string            `json:"action"`
				Params []json.RawMessage `json:"params"`
			}
			if json.Unmarshal(frm.Body, &cmd) != nil {
				return
			}
			data := handle(cmd.Action, cmd.Params)
			b, _ := json.Marshal(data)
			body, _ := json.Marshal(goqAck{OK: true, Data: b})
			reply, _ := json.Marshal(goqFrame{V: 1, T: goqTAck, ID: frm.ID, Body: body})
			if err := f.fc.WriteFrame(reply); err != nil {
				return
			}
		}
	}()
	return svc
}

func noticeIntPtr(v int) *int { return &v }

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
		Fid:         "fid-1",
		Uin:         "10001",
		PublishTime: "1700000000",
		Type:        noticeIntPtr(7),
		Pinned:      noticeIntPtr(1),
		ReadNum:     12,
		Settings:    json.RawMessage(`{"isShowEditCard":1,"tipWindowType":1,"confirmRequired":0}`),
		Msg: bulletinMsg{Text: "hello", Pics: []bulletinPic{
			{ID: "pic-1", Width: float64(640), Height: float64(480)},
		}},
	}}
	inst := []bulletinFeed{{
		Fid:         "fid-2",
		Uin:         "10001",
		PublishTime: "1700000100",
		Type:        noticeIntPtr(20),
		Pinned:      noticeIntPtr(0),
		Msg:         bulletinMsg{Text: "welcome"},
	}}
	got := shapeNotices(feeds, inst)
	if len(got) != 2 {
		t.Fatalf("got %d notices, want 2: %+v", len(got), got)
	}
	row := got[0]
	if row["notice_id"] != "fid-1" || row["sender_id"] != int64(10001) ||
		row["publish_time"] != int64(1700000000) || row["read_num"] != 12 ||
		row["type"] != 7 || row["pinned"] != 1 || row["send_to_new_members"] != false {
		t.Fatalf("row: %+v", row)
	}
	settings, ok := row["settings"].(map[string]any)
	if !ok || settings["isShowEditCard"] != float64(1) {
		t.Fatalf("settings: %+v", row["settings"])
	}
	msg := row["message"].(map[string]any)
	if msg["text"] != "hello" {
		t.Fatalf("text: %+v", msg)
	}
	images := msg["images"].([]map[string]any)
	if len(images) != 1 || images[0]["id"] != "pic-1" ||
		images[0]["url"] != "https://gdynamic.qpic.cn/gdynamic/pic-1/0" ||
		images[0]["width"] != "640" || images[0]["height"] != "480" {
		t.Fatalf("images: %+v", images)
	}
	alias := msg["image"].([]map[string]any)
	if len(alias) != 1 || alias[0]["url"] != images[0]["url"] {
		t.Fatalf("image alias: %+v", alias)
	}
	second := got[1]
	if second["notice_id"] != "fid-2" || second["send_to_new_members"] != true {
		t.Fatalf("new-member notice: %+v", second)
	}
	if images := second["message"].(map[string]any)["images"].([]map[string]any); len(images) != 0 {
		t.Fatalf("images must be an empty array, got %+v", images)
	}
}

func TestShapeNoticesPrefersInstForDuplicateId(t *testing.T) {
	feeds := []bulletinFeed{{Fid: "same", Msg: bulletinMsg{Text: "regular"}}}
	inst := []bulletinFeed{{Fid: "same", Msg: bulletinMsg{Text: "new"}}}
	got := shapeNotices(feeds, inst)
	if len(got) != 1 || got[0]["send_to_new_members"] != true {
		t.Fatalf("duplicate merge: %+v", got)
	}
}

func TestGroupNoticeCallsBridgeWithCount(t *testing.T) {
	paramsCh := make(chan []json.RawMessage, 1)
	svc := startFakeBridge(t, func(action string, params []json.RawMessage) any {
		if action == "groupBulletinList" {
			paramsCh <- params
		}
		return map[string]any{
			"feeds": []any{map[string]any{
				"feedId": "f1", "uin": "10001", "publishTime": "1700000000",
				"msg": map[string]any{"text": "hi", "pics": []any{}},
			}},
			"inst": []any{},
		}
	})
	list, err := svc.GroupNotice(context.Background(), 30001, 30)
	if err != nil {
		t.Fatalf("GroupNotice: %v", err)
	}
	if len(list) != 1 || list[0]["notice_id"] != "f1" {
		t.Fatalf("list: %+v", list)
	}
	params := <-paramsCh
	if len(params) != 2 || string(params[0]) != `"30001"` || string(params[1]) != "30" {
		t.Fatalf("args: %s", params)
	}
}

func TestSendGroupNoticeReturnsNoticeID(t *testing.T) {
	pubCh := make(chan []json.RawMessage, 1)
	svc := startFakeBridge(t, func(action string, params []json.RawMessage) any {
		if action == "publishGroupBulletin" {
			pubCh <- params
			return map[string]any{"result": 0, "errMsg": ""}
		}
		return map[string]any{
			"feeds": []any{map[string]any{
				"feedId": "fid-9", "uin": "10001", "publishTime": "1700000000",
				"msg": map[string]any{"text": "hello world", "pics": []any{}},
			}},
			"inst": []any{},
		}
	})
	pinned := 1
	noticeType := 20
	sendNew := true
	showCard := 0
	tip := 0
	confirm := 1
	id, err := svc.SendGroupNotice(context.Background(), 30001, model.GroupNoticeOptions{
		Content:          "hello world",
		Image:            "/tmp/pic.png",
		Pinned:           &pinned,
		Type:             &noticeType,
		SendToNewMembers: &sendNew,
		IsShowEditCard:   &showCard,
		TipWindowType:    &tip,
		ConfirmRequired:  &confirm,
	})
	if err != nil {
		t.Fatalf("SendGroupNotice: %v", err)
	}
	if id != "fid-9" {
		t.Fatalf("notice id: %q", id)
	}
	params := <-pubCh
	if len(params) != 4 || string(params[0]) != `"30001"` || string(params[1]) != `"hello world"` || string(params[2]) != `"/tmp/pic.png"` {
		t.Fatalf("publish args: %s", params)
	}
	var opts map[string]any
	if err := json.Unmarshal(params[3], &opts); err != nil {
		t.Fatalf("opts: %v", err)
	}
	if opts["pinned"] != float64(1) || opts["type"] != float64(20) ||
		opts["send_to_new_members"] != true || opts["is_show_edit_card"] != float64(0) ||
		opts["tip_window_type"] != float64(0) || opts["confirm_required"] != float64(1) {
		t.Fatalf("opts content: %+v", opts)
	}
}

func TestSendGroupNoticeRejectsNonZeroResult(t *testing.T) {
	svc := startFakeBridge(t, func(action string, params []json.RawMessage) any {
		return map[string]any{"result": 1, "errMsg": "permission denied"}
	})
	if _, err := svc.SendGroupNotice(context.Background(), 30001, model.GroupNoticeOptions{Content: "hello"}); err == nil {
		t.Fatal("non-zero result must surface as an error")
	}
}
