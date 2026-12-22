package convert

// v12_test.go -- the V12 envelope differs from V11 in ways a rename cannot
// express: string ids, float seconds, detail_type, and a segment set that has
// mention/voice instead of at/record.

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"obrt/internal/model"
)

func v12At(t *testing.T, out map[string]any, key string) any {
	t.Helper()
	v, ok := out[key]
	if !ok {
		t.Fatalf("missing field %q in %+v", key, out)
	}
	return v
}

func v12SegmentsOf(t *testing.T, out map[string]any) []map[string]any {
	t.Helper()
	segs, ok := out["message"].([]map[string]any)
	if !ok {
		t.Fatalf("message is not a segment array: %T", out["message"])
	}
	return segs
}

func v12SegData(t *testing.T, seg map[string]any, key string) any {
	t.Helper()
	data, ok := seg["data"].(map[string]any)
	if !ok {
		t.Fatalf("segment %v has no data object", seg["type"])
	}
	return data[key]
}

func TestV12GroupMessageEnvelope(t *testing.T) {
	ev := model.Event{
		Kind: model.KindGroupMessage, Time: time.Unix(1700000000, 0),
		SelfUIN: 10001, GroupID: 30001, UserID: 10002, Nick: "bob",
		Seq: 7,
		Elements: []model.Element{
			{Type: model.ElemText, Text: "hi "},
			{Type: model.ElemAt, UIN: 10001},
			{Type: model.ElemImage, FileID: "f1", URL: "http://127.0.0.1/media/f1"},
		},
	}
	out, err := NewV12(10001, false).Event(ev, "evt-1")
	if err != nil {
		t.Fatal(err)
	}
	if v12At(t, out, "id") != "evt-1" {
		t.Fatalf("id: %v", out["id"])
	}
	if v12At(t, out, "type") != "message" || v12At(t, out, "detail_type") != "group" {
		t.Fatalf("type/detail: %+v", out)
	}
	if v12At(t, out, "sub_type") != "" {
		t.Fatalf("sub_type should be empty: %v", out["sub_type"])
	}
	if v12At(t, out, "time") != float64(1700000000) {
		t.Fatalf("time should be float seconds: %v (%T)", out["time"], out["time"])
	}
	self := v12At(t, out, "self").(map[string]any)
	if self["platform"] != "qq" || self["user_id"] != "10001" {
		t.Fatalf("self: %+v", self)
	}
	if v12At(t, out, "group_id") != "30001" || v12At(t, out, "user_id") != "10002" {
		t.Fatalf("ids must be strings: %+v", out)
	}
	if _, err := strconv.Atoi(v12At(t, out, "message_id").(string)); err != nil {
		t.Fatalf("message_id must be a numeric string: %v", out["message_id"])
	}

	segs := v12SegmentsOf(t, out)
	if len(segs) != 3 {
		t.Fatalf("segments: %+v", segs)
	}
	if segs[1]["type"] != "mention" || v12SegData(t, segs[1], "user_id") != "10001" {
		t.Fatalf("at should become mention: %+v", segs[1])
	}
	if segs[2]["type"] != "image" || v12SegData(t, segs[2], "file_id") != "f1" {
		t.Fatalf("image: %+v", segs[2])
	}
	if v12SegData(t, segs[2], "qq.url") != "http://127.0.0.1/media/f1" {
		t.Fatalf("url should travel as an extension: %+v", segs[2])
	}
	if got := v12At(t, out, "alt_message"); got != "hi [@10001][图片]" {
		t.Fatalf("alt_message: %v", got)
	}
	if v12At(t, out, "qq.nickname") != "bob" {
		t.Fatalf("nickname extension: %+v", out)
	}
}

func TestV12SelfSentRespectsReportSelf(t *testing.T) {
	ev := model.Event{
		Kind: model.KindFriendMessage, Time: time.Unix(1700000000, 0),
		SelfUIN: 10001, UserID: 10001, PeerID: 10002, Seq: 3,
		Elements: []model.Element{{Type: model.ElemText, Text: "echo"}},
	}
	if out, _ := NewV12(10001, false).Event(ev, "e"); out != nil {
		t.Fatalf("self message must be hidden when reportSelf is off: %+v", out)
	}
	out, err := NewV12(10001, true).Event(ev, "e")
	if err != nil {
		t.Fatal(err)
	}
	if out["detail_type"] != "private" || out["qq.from_self"] != true {
		t.Fatalf("self message: %+v", out)
	}
}

func TestV12TempMessageCarriesOriginGroup(t *testing.T) {
	ev := model.Event{
		Kind: model.KindTempMessage, Time: time.Unix(1700000000, 0),
		SelfUIN: 10001, GroupID: 30001, UserID: 10002, PeerID: 10002, Seq: 9,
	}
	out, err := NewV12(10001, false).Event(ev, "e")
	if err != nil {
		t.Fatal(err)
	}
	if out["detail_type"] != "private" || out["sub_type"] != "qq.temp" {
		t.Fatalf("temp message: %+v", out)
	}
	if out["qq.group_id"] != "30001" {
		t.Fatalf("origin group: %+v", out)
	}
}

func TestV12GroupRecallUsesComputedMessageID(t *testing.T) {
	ev := model.Event{
		Kind: model.KindGroupRecall, Time: time.Unix(1700000000, 0),
		SelfUIN: 10001, GroupID: 30001, UserID: 10002, OperatorID: 10002, Seq: 7,
	}
	out, err := NewV12(10001, false).Event(ev, "e")
	if err != nil {
		t.Fatal(err)
	}
	if out["type"] != "notice" || out["detail_type"] != "group_message_delete" {
		t.Fatalf("recall: %+v", out)
	}
	if out["sub_type"] != "recall" {
		t.Fatalf("self recall should be recall, not delete: %+v", out)
	}
	want := strconv.Itoa(int(model.MessageID(7, 30001, model.NSGroup)))
	if out["message_id"] != want {
		t.Fatalf("message_id %v want %v", out["message_id"], want)
	}
}

func TestV12FriendRequestIsExtension(t *testing.T) {
	ev := model.Event{
		Kind: model.KindFriendRequest, Time: time.Unix(1700000000, 0),
		SelfUIN: 10001, UserID: 10002, Text: "let me in", Flag: "flag-1",
	}
	out, err := NewV12(10001, false).Event(ev, "e")
	if err != nil {
		t.Fatal(err)
	}
	if out["type"] != "request" || out["detail_type"] != "qq.friend_request" {
		t.Fatalf("request: %+v", out)
	}
	if out["flag"] != "flag-1" || out["comment"] != "let me in" {
		t.Fatalf("request fields: %+v", out)
	}
}

func TestParseV12MessageShapes(t *testing.T) {
	els, err := ParseV12Message([]byte(`"hello"`))
	if err != nil || len(els) != 1 || els[0].Type != model.ElemText || els[0].Text != "hello" {
		t.Fatalf("string message: %+v %v", els, err)
	}

	els, err = ParseV12Message([]byte(`{"type":"mention","data":{"user_id":"123"}}`))
	if err != nil || len(els) != 1 || els[0].Type != model.ElemAt || els[0].UIN != 123 {
		t.Fatalf("single segment: %+v %v", els, err)
	}

	els, err = ParseV12Message([]byte(`[
		{"type":"text","data":{"text":"a"}},
		{"type":"image","data":{"file_id":"f1"}},
		{"type":"reply","data":{"message_id":"42","user_id":"123"}},
		{"type":"mention_all","data":{}}
	]`))
	if err != nil {
		t.Fatal(err)
	}
	if len(els) != 4 || els[1].Type != model.ElemImage || els[1].FileID != "f1" {
		t.Fatalf("array message: %+v", els)
	}
	if els[2].Type != model.ElemReply || els[2].ReplyMsgID != 42 || els[2].ReplySender != 123 {
		t.Fatalf("reply: %+v", els[2])
	}
	if els[3].Type != model.ElemAt || els[3].UIN != 0 {
		t.Fatalf("mention_all: %+v", els[3])
	}

	if _, err := ParseV12Message([]byte(`[{"type":"location","data":{}}]`)); err == nil ||
		!strings.HasPrefix(err.Error(), "unsupported segment") {
		t.Fatalf("location should be unsupported: %v", err)
	}
	if _, err := ParseV12Message([]byte(`[{"type":"text","data":{}}]`)); err == nil {
		t.Fatal("missing text should fail")
	}
}

func TestV12VoiceAndFaceNaming(t *testing.T) {
	ev := model.Event{
		Kind: model.KindFriendMessage, Time: time.Unix(1700000000, 0),
		SelfUIN: 10001, UserID: 10002, PeerID: 10002, Seq: 2,
		Elements: []model.Element{
			{Type: model.ElemRecord, FileID: "v1"},
			{Type: model.ElemFace, FaceID: 14},
		},
	}
	out, err := NewV12(10001, false).Event(ev, "e")
	if err != nil {
		t.Fatal(err)
	}
	segs := v12SegmentsOf(t, out)
	if segs[0]["type"] != "voice" {
		t.Fatalf("record should become voice: %+v", segs[0])
	}
	if segs[1]["type"] != "qq.face" || v12SegData(t, segs[1], "id") != "14" {
		t.Fatalf("face should be an extension: %+v", segs[1])
	}
}
