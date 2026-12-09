package manager

import (
	"encoding/json"
	"fmt"
	"testing"

	"obrt/internal/host/qq"
	"obrt/internal/model"
)

// The reply element must keep the quoted seq and QQ's quote summary text; the
// text is the consumer's fallback when the runtime id cannot be resolved.
func TestElementOfReplyKeepsServerIDSeparateFromSeq(t *testing.T) {
	el := ntElement{Reply: &struct {
		ReplayMsgSeq        string `json:"replayMsgSeq"`
		SourceMsgIDInRecord string `json:"sourceMsgIdInRecords"`
		SourceMsgText       string `json:"sourceMsgText"`
		SenderUID           string `json:"senderUidStr"`
	}{
		ReplayMsgSeq:        "14439",
		SourceMsgIDInRecord: "7711187471225306807",
		SourceMsgText:       "quoted line",
	}}
	got, ok := elementOf(el)
	if !ok || got.Type != "reply" {
		t.Fatalf("elementOf: %+v ok=%v", got, ok)
	}
	if got.ReplySeq != 14439 {
		t.Fatalf("reply seq: %d", got.ReplySeq)
	}
	if got.Text != "quoted line" || got.ReplyServerID != "7711187471225306807" {
		t.Fatalf("reply fields lost: %+v", got)
	}
}

// rememberMsgRef/msgRefBySeq round-trip: the seq is the only key a reply
// element carries, so the mapping must survive a store and fetch.
func TestForwardResidUpdateIsNotDeduplicated(t *testing.T) {
	l := &qqLink{sentRefs: make(map[int64]sentRef), earlyEcho: make(map[convKey][]sentRef)}
	base := `{"msgId":"srv-forward-1","msgSeq":"9","msgTime":"1796517398","chatType":2,"msgType":11,"subMsgType":7,"sendType":5,"peerUid":"1138399008","senderUin":"123456789","senderUid":"u_self","sendNickName":"Cimiro","elements":[{"elementType":10,"arkElement":{"bytesData":%q}}]}`
	empty := `{"app":"com.tencent.multimsg","meta":{"detail":{"resid":"","summary":"查看2条转发消息"}}}`
	full := `{"app":"com.tencent.multimsg","meta":{"detail":{"resid":"rid-1","summary":"查看2条转发消息"}}}`
	first := l.project(qqRaw("onAddSendMsg", json.RawMessage("["+fmt.Sprintf(base, empty)+"]")), nil, 123456789)
	if len(first) != 0 {
		t.Fatalf("empty resid must not emit forward event: %+v", first)
	}
	second := l.project(qqRaw("onMsgInfoListUpdate", json.RawMessage("[["+fmt.Sprintf(base, full)+"]]")), nil, 123456789)
	if len(second) != 1 || len(second[0].Elements) != 1 {
		t.Fatalf("full resid update must emit once: %+v", second)
	}
	if second[0].Elements[0].Type != model.ElemForward || second[0].Elements[0].FileID != "rid-1" {
		t.Fatalf("forward update lost: %+v", second[0].Elements[0])
	}
	if again := l.project(qqRaw("onMsgInfoListUpdate", json.RawMessage("[["+fmt.Sprintf(base, full)+"]]")), nil, 123456789); len(again) != 0 {
		t.Fatalf("duplicate resid update emitted twice: %+v", again)
	}
}

func TestMultiForwardElementIsProjected(t *testing.T) {
	el := ntElement{ElementType: 16, MultiForward: &struct {
		XMLContent string `json:"xmlContent"`
		ResID      string `json:"resId"`
		FileName   string `json:"fileName"`
	}{XMLContent: `<msg serviceID="35" m_resid="rid"></msg>`, ResID: "rid", FileName: "fwd-file"}}
	got, ok := elementOf(el)
	if !ok || got.Type != model.ElemForward {
		t.Fatalf("elementOf forward: %+v ok=%v", got, ok)
	}
	if got.FileID != "rid" || got.Name != "fwd-file" || got.Text != el.MultiForward.XMLContent {
		t.Fatalf("forward fields lost: %+v", got)
	}
}

func TestForwardNodeContentKeepsNestedArk(t *testing.T) {
	msg := map[string]any{"elements": []any{
		map[string]any{"arkElement": map[string]any{"bytesData": `{"app":"com.tencent.multimsg","meta":{"detail":{"resid":"nested-rid"}}}`}},
	}}
	got := forwardNodeContent(msg)
	if len(got) != 1 {
		t.Fatalf("nested content count=%d: %#v", len(got), got)
	}
	segment, ok := got[0].(map[string]any)
	if !ok || segment["type"] != "forward" {
		t.Fatalf("nested segment=%#v", got[0])
	}
	data, ok := segment["data"].(map[string]any)
	if !ok || data["id"] != "nested-rid" {
		t.Fatalf("nested data=%#v", segment["data"])
	}
}

func TestForwardNodeContentKeepsTextFaceAndMultiForward(t *testing.T) {
	msg := map[string]any{"elements": []any{
		map[string]any{"textElement": map[string]any{"content": "hello"}},
		map[string]any{"faceElement": map[string]any{"faceIndex": float64(277)}},
		map[string]any{"multiForwardMsgElement": map[string]any{"resId": "multi-rid"}},
	}}
	got := forwardNodeContent(msg)
	if len(got) != 3 {
		t.Fatalf("content count=%d: %#v", len(got), got)
	}
	if got[0].(map[string]any)["type"] != "text" || got[1].(map[string]any)["type"] != "face" || got[2].(map[string]any)["type"] != "forward" {
		t.Fatalf("content order=%#v", got)
	}
}

func TestForwardSendResultUsesConversationNamespace(t *testing.T) {
	card := qq.ForwardCard{Seq: 44, ServerMsgID: "srv", Resid: "rid"}
	group := forwardSendResult(card, 1138399008, 0)
	if group.MessageID != model.MessageID(44, 1138399008, model.NSGroup) || group.ForwardResid != "rid" {
		t.Fatalf("group result: %+v", group)
	}
	private := forwardSendResult(card, 0, 10001)
	if private.MessageID != model.MessageID(44, 10001, model.NSPrivateSent) {
		t.Fatalf("private result: %+v", private)
	}
}

func TestForwardResidFromRecords(t *testing.T) {
	var rec ntRecord
	if err := json.Unmarshal([]byte(`{"msgId":"forward-msg-id","elements":[{"elementType":10,"arkElement":{"bytesData":"{\"app\":\"com.tencent.multimsg\",\"meta\":{\"detail\":{\"resid\":\"rid-1\"}}}"}}]}`), &rec); err != nil {
		t.Fatal(err)
	}
	records := []ntRecord{rec}
	if got := forwardResidFromRecords(records, "forward-msg-id"); got != "rid-1" {
		t.Fatalf("resid=%q want rid-1", got)
	}
	if got := forwardResidFromRecords(records, "other"); got != "" {
		t.Fatalf("unexpected resid=%q", got)
	}
}

func TestMsgRefRoundTrip(t *testing.T) {
	l := &qqLink{}
	l.rememberMsgRef(123, 14439, "7711187471225306807", "nick", "10002",
		"u_test_peer", "hello", 1700000000, "", 0)
	ref, ok := l.msgRefBySeq(14439)
	if !ok {
		t.Fatal("ref must be found by seq")
	}
	if ref.MsgID != "7711187471225306807" || ref.Text != "hello" || ref.SenderUin != "10002" {
		t.Fatalf("ref: %+v", ref)
	}
	if _, ok := l.msgRefBySeq(1); ok {
		t.Fatal("unknown seq must miss")
	}
}
