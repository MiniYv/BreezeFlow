package onebot

import (
	"encoding/json"
	"strings"
	"testing"

	"obrt/internal/protocol/frames"
)

func TestFromFrameGroupArray(t *testing.T) {
	f := &frames.StandardEventFrame{
		Kind:    "message",
		Chat:    "group",
		Peer:    10003,
		Sender:  "1块果丹皮",
		Content: "真奇怪，刷 logo 分区会导致屏幕失效",
		Time:    1795319000,
		Seq:     1479398,
	}
	ev := FromFrame(f, FormatArray, 10001)
	if ev == nil {
		t.Fatal("nil event")
	}
	if ev.PostType != "message" || ev.MessageType != "group" || ev.SubType != "normal" {
		t.Fatalf("types: %s/%s/%s", ev.PostType, ev.MessageType, ev.SubType)
	}
	if ev.GroupID != 10003 {
		t.Fatalf("group_id = %d", ev.GroupID)
	}
	if ev.Sender.Nickname != "1块果丹皮" {
		t.Fatalf("nickname = %q", ev.Sender.Nickname)
	}
	if ev.RawMessage != f.Content {
		t.Fatalf("raw_message = %q", ev.RawMessage)
	}
	// Array form: a list with one text segment.
	var segs []map[string]any
	if err := json.Unmarshal(ev.Message, &segs); err != nil {
		t.Fatalf("message is not an array: %v (%s)", err, ev.Message)
	}
	if len(segs) != 1 || segs[0]["type"] != "text" {
		t.Fatalf("segments = %v", segs)
	}
	data, _ := segs[0]["data"].(map[string]any)
	if data["text"] != f.Content {
		t.Fatalf("segment text = %v", data["text"])
	}
}

func TestFromFrameGroupString(t *testing.T) {
	f := &frames.StandardEventFrame{
		Kind:    "message",
		Chat:    "group",
		Peer:    10003,
		Content: "hello",
	}
	ev := FromFrame(f, FormatString, 0)
	if ev == nil {
		t.Fatal("nil")
	}
	var s string
	if err := json.Unmarshal(ev.Message, &s); err != nil {
		t.Fatalf("message is not a string: %v (%s)", err, ev.Message)
	}
	if s != "hello" {
		t.Fatalf("message = %q", s)
	}
}

func TestFromFramePrivate(t *testing.T) {
	f := &frames.StandardEventFrame{
		Kind:    "message",
		Chat:    "private",
		Peer:    10002,
		Sender:  "学工办张学姐",
		Content: "在吗",
	}
	ev := FromFrame(f, FormatArray, 10001)
	if ev == nil {
		t.Fatal("nil")
	}
	if ev.MessageType != "private" || ev.SubType != "friend" {
		t.Fatalf("types: %s/%s", ev.MessageType, ev.SubType)
	}
	if ev.GroupID != 0 {
		t.Fatalf("group_id must be absent on a private event, got %d", ev.GroupID)
	}
	if ev.UserID != 10002 {
		t.Fatalf("user_id = %d", ev.UserID)
	}
}

func TestFromFrameRejectsNonMessage(t *testing.T) {
	for _, f := range []*frames.StandardEventFrame{
		nil,
		{Kind: "event", Chat: "group", Content: "x"},
		{Kind: "message", Chat: "group"},          // no content
		{Kind: "message", Chat: "", Content: "x"}, // unknown kind
	} {
		if ev := FromFrame(f, FormatArray, 0); ev != nil {
			t.Fatalf("FromFrame(%+v) = %+v, want nil", f, ev)
		}
	}
}

func TestParseMessageFormat(t *testing.T) {
	if v, ok := ParseMessageFormat("array"); !ok || v != FormatArray {
		t.Fatal("array not accepted")
	}
	if v, ok := ParseMessageFormat("string"); !ok || v != FormatString {
		t.Fatal("string not accepted")
	}
	if _, ok := ParseMessageFormat("json"); ok {
		t.Fatal("json must be rejected")
	}
}

func TestGroupIDOmittedOnPrivate(t *testing.T) {
	f := &frames.StandardEventFrame{
		Kind: "message", Chat: "private", Peer: 10002, Content: "x",
	}
	ev := FromFrame(f, FormatString, 0)
	b, err := json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "group_id") {
		t.Fatalf("private event must not carry group_id: %s", b)
	}
}