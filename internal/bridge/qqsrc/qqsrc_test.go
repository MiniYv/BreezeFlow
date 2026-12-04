package qqsrc

import (
"encoding/json"
"obrt/internal/model"
"obrt/internal/protocol/frames"
"obrt/internal/protocol/wire"
"testing"
)



func classifyForBridge(e string) *frames.StandardEventFrame { return frames.Classify(e) }

// A live notification with real content must become a message event;
// non-message entries are dropped by design (kind coverage lives in
// onebot convert tests).
func TestBridgeEmitsOnLiveNotification(t *testing.T) {
	entries := []string{
		`[1795214923129][Render][ChatWindow][QLogger][Aio/ChatStore] [40000][AIO][ChatMsgArea][getMsgs-end][true] peer->{"peer":{"chatType":2,"peerUid":"40000"}`,
		`electron067475][Main][QLogger][notification/SystemNotificationChannel] createNotification: info =  {"id":"msg","type":"text","title":"test-group","content":"alice：sample text","businessInfo":{"senderUin":"1410806787","peerUin":"40000","chatType":2,"sendNickName":"alice"}}`,
		`electronnodeIKernelRecentContactListener-onRecentContactListChangedVer2tStore] handleRecentContactListChanged:`,
	}
	msgCount := 0
	for _, e := range entries {
		f := classifyForBridge(e)
		if f == nil {
			continue
		}
		if ev, ok := modelOf(f, 10000); ok {
			msgCount++
			t.Logf("emitted kind=%s peer=%d user=%d nick=%s", ev.Kind, ev.PeerID, ev.UserID, ev.Nick)
		}
	}
	if msgCount != 1 {
		t.Errorf("expected 1 message event, got %d", msgCount)
	}
}




func TestExtractIdentitySelfAccount(t *testing.T) {
	id, ok := ExtractIdentity(`[Render][MainWindow][QLogger][AuthStore] initStore {"account":"100010","mainAccount":"","uin":"100010"`)
	if !ok || id.UIN != 100010 {
		t.Fatalf("id=%+v ok=%v", id, ok)
	}
}

func TestExtractIdentityIgnoresOthers(t *testing.T) {
	// message stream entries carry OTHER people's uins: must not qualify
	if _, ok := ExtractIdentity(`{"senderUin":"2854196310","peerUin":"1342237750","chatType":1,"sendNickName":"someone"}`); ok {
		t.Fatal("foreign uin must be ignored")
	}
}

func TestExtractIdentitySelfUinField(t *testing.T) {
	id, ok := ExtractIdentity(`[Main][QLogger][AuthStore] session selfUin "uin":"100010" "nickname":"tester"`)
	if !ok || id.UIN != 100010 || id.Nickname != "tester" {
		t.Fatalf("id=%+v ok=%v", id, ok)
	}
}

func TestExtractIdentityNone(t *testing.T) {
	if _, ok := ExtractIdentity(`random log line without identity fields`); ok {
		t.Fatal("should not match")
	}
}




// A real record as QQ writes it, taken from the capture stream.
const memberLineFirst = `[1795348475710][Render][ChatWindow][QLogger][GroupMembersService] ` +
	`onMemberInfoChange: groupCode=1031894167 [{"uid":"u_6ftSjUYUj4oCl6JPcP02WQ","qid":"","uin":"3956603259",` +
	`"nick":"喔糊","remark":"","cardType":0,"cardName":"","role":2,"isDelete":false,"joinTime":1793882464}]`

func TestMemberBaselineThenRealJoin(t *testing.T) {
	tr := NewMemberTracker()
	// The first sweep for a group lists existing members: no join events.
	if evs := tr.Consume(memberLineFirst, 10001); len(evs) != 0 {
		t.Fatalf("baseline sweep must stay silent, got %d", len(evs))
	}
	// The same record repeats on every unrelated update and must stay silent,
	// otherwise a busy group would emit a join per refresh.
	if again := tr.Consume(memberLineFirst, 10001); len(again) != 0 {
		t.Fatalf("repeat must not re-emit, got %d", len(again))
	}
	// A different member appearing later is recorded but emits nothing: joins
	// come from the 10145 gtip in the message stream, never from the tracker.
	other := `[x][Render][ChatWindow][QLogger][GroupMembersService] ` +
		`onMemberInfoChange: groupCode=1031894167 [{"uid":"u_OTHER","qid":"","uin":"11112222",` +
		`"nick":"newcomer","remark":"","cardType":0,"cardName":"","role":3,"isDelete":false,"joinTime":1795593153}]`
	evs := tr.Consume(other, 10001)
	if len(evs) != 0 {
		t.Fatalf("tracker must not fabricate joins, got %+v", evs)
	}
}

func TestMemberCardChange(t *testing.T) {
	tr := NewMemberTracker()
	tr.Consume(memberLineFirst, 1)
	line := replaceOnce(memberLineFirst, `"cardName":""`, `"cardName":"新名片"`)
	evs := tr.Consume(line, 1)
	if len(evs) != 1 || evs[0].Kind != model.KindCardChange {
		t.Fatalf("want one card change, got %+v", evs)
	}
	if evs[0].CardNew != "新名片" || evs[0].CardOld != "" {
		t.Fatalf("card fields: %+v", evs[0])
	}
}

func TestMemberLeave(t *testing.T) {
	tr := NewMemberTracker()
	tr.Consume(memberLineFirst, 1)
	line := replaceOnce(memberLineFirst, `"isDelete":false`, `"isDelete":true`)
	evs := tr.Consume(line, 1)
	if len(evs) != 1 || evs[0].Kind != model.KindMemberLeave {
		t.Fatalf("want one leave, got %+v", evs)
	}
	if evs[0].UserID != 3956603259 {
		t.Fatalf("user id: %+v", evs[0])
	}
}

func TestMemberAdminChange(t *testing.T) {
	tr := NewMemberTracker()
	tr.Consume(memberLineFirst, 1)
	line := replaceOnce(memberLineFirst, `"role":2`, `"role":3`)
	evs := tr.Consume(line, 1)
	if len(evs) != 1 || evs[0].Kind != model.KindGroupAdmin {
		t.Fatalf("want one admin change, got %+v", evs)
	}
	if !evs[0].Set {
		t.Fatalf("role went 2 -> 3, expected Set: %+v", evs[0])
	}
}

func replaceOnce(s, old, new string) string {
	for i := 0; i+len(old) <= len(s); i++ {
		if s[i:i+len(old)] == old {
			return s[:i] + new + s[i+len(old):]
		}
	}
	return s
}



func TestPinDrainClassifiesSelfSent(t *testing.T) {
	entry := `[1795240537890][Main][QLogger][notification-audio-service/NotificationAudioService] [notificationAudioService] onRecentContactNotification triggered isArray=true length=1 name=xuejie summary=z9y8`
	std := frames.Classify(entry)
	if std == nil {
		t.Fatal("classify nil")
	}
	ev, ok := modelOf(std, 10001)
	if !ok {
		t.Fatalf("rejected: kind=%s", std.Kind)
	}
	if ev.Elements[0].Text != "z9y8" {
		t.Errorf("text=%q", ev.Elements[0].Text)
	}
	if ev.Kind != model.KindFriendMessage {
		t.Errorf("kind=%v", ev.Kind)
	}
}

func TestPinFrameParses(t *testing.T) {
	raw := `{"v":1,"t":"ack","id":"p1","body":{"ok":true,"data":{"pins":["name=a summary=b"]}}}`
	var f wire.Frame
	if json.Unmarshal([]byte(raw), &f) != nil || f.T != "ack" {
		t.Fatal("frame parse")
	}
	var body struct {
		Data struct {
			Pins []string `json:"pins"`
		} `json:"data"`
	}
	if json.Unmarshal(f.Body, &body) != nil || len(body.Data.Pins) != 1 {
		t.Fatal("pins parse")
	}
}

func TestRecentNotificationFlowsToEvent(t *testing.T) {
	entry := `[1795236442418][Main][QLogger][notification-audio-service/NotificationAudioService] [notificationAudioService] onRecentContactNotification triggered isArray=true length=1 name=xuejie summary=closed loop 888`
	std := frames.Classify(entry)
	if std == nil {
		t.Fatal("classify nil")
	}
	ev, ok := modelOf(std, 10001)
	if !ok {
		t.Fatalf("toModelEvent rejected: kind=%s content=%q", std.Kind, std.Content)
	}
	if ev.Kind != model.KindFriendMessage {
		t.Errorf("kind=%v", ev.Kind)
	}
	if ev.Nick != "xuejie" {
		t.Errorf("nick=%q", ev.Nick)
	}
	if ev.Elements[0].Text != "closed loop 888" {
		t.Errorf("text=%q", ev.Elements[0].Text)
	}
}




func TestToModelEventPrivate(t *testing.T) {
	ev, ok := modelOf(testFrame(1, 30000, 30000, "bob", "hi"), 10000)
	if !ok {
		t.Fatal("expected event")
	}
	if ev.Kind != "friend_message" {
		t.Errorf("kind = %s", ev.Kind)
	}
	if ev.UserID != 30000 || ev.PeerID != 30000 {
		t.Errorf("ids: %d %d", ev.UserID, ev.PeerID)
	}
	if len(ev.Elements) != 1 || ev.Elements[0].Text != "hi" {
		t.Errorf("elements: %+v", ev.Elements)
	}
}

func TestToModelEventGroup(t *testing.T) {
	ev, ok := modelOf(testFrame(2, 40000, 1410806787, "alice", "sample text"), 10000)
	if !ok {
		t.Fatal("expected event")
	}
	if ev.Kind != "group_message" {
		t.Errorf("kind = %s", ev.Kind)
	}
	if ev.GroupID != 40000 || ev.UserID != 1410806787 {
		t.Errorf("ids: %d %d", ev.GroupID, ev.UserID)
	}
}

func TestToModelEventSkipsNonMessage(t *testing.T) {
	if _, ok := modelOf(testFrame(2, 1, 2, "x", ""), 1); ok {
		t.Error("empty content must be skipped")
	}
	f := testFrame(1, 1, 2, "x", "hi")
	f.Kind = "event"
	if _, ok := modelOf(f, 1); ok {
		t.Error("non-message kind must be skipped")
	}
}

func TestExtractText(t *testing.T) {
	if got := ExtractText("alice：sample text"); got != "sample text" {
		t.Errorf("got %q", got)
	}
	if got := ExtractText("plain"); got != "plain" {
		t.Errorf("got %q", got)
	}
}

// modelOf adapts toModelEvent for tests: no uid resolver is available there.
func modelOf(f *frames.StandardEventFrame, self int64) (model.Event, bool) {
	return toModelEvent(f, self, nil)
}




func testFrame(chatType int, peer, uin int64, sender, content string) *frames.StandardEventFrame {
	raw, _ := json.Marshal(map[string]any{
		"chatType": chatType, "peerUin": peer, "senderUin": uin,
	})
	return &frames.StandardEventFrame{
		T: frames.TypeEvent, Name: "onRecvMsg",
		Peer: peer, Uin: uin, Sender: sender, Content: content,
		Time: 1795211179, Kind: "message",
		Raw: json.RawMessage(raw),
	}
}
