package convert

import (
	"fmt"
	"testing"
	"time"

	"obrt/internal/model"
)

// A private reply may quote either a message this account received or one it
// sent; the stored record carries the direction, the event does not. Without
// the store check the computed id misses and the consumer's get_msg fails.
func TestReplyNamespaceMismatch(t *testing.T) {
	ev := baseEvent(model.KindFriendMessage)
	ev.PeerID, ev.UserID = 10002, 10002
	ev.Seq = 9
	ev.Elements = []model.Element{
		{Type: model.ElemReply, ReplySeq: 3},
		{Type: model.ElemText, Text: "ok"},
	}
	// The quoted message was sent by this account, so its record sits in the
	// sent namespace, not the received one this event would suggest.
	quoted := model.MessageID(3, 10002, model.NSPrivateSent)
	p := newProjector("array", false)
	p.SetReplyLookup(func(id int32) bool { return id == quoted })

	out, err := p.Event(ev)
	if err != nil {
		t.Fatalf("project: %v", err)
	}
	segs := out["message"].([]map[string]any)
	if segs[0]["type"] != "reply" {
		t.Fatalf("first segment: %+v", segs[0])
	}
	got := segs[0]["data"].(map[string]any)["id"].(string)
	if got != fmt.Sprintf("%d", quoted) {
		t.Fatalf("id must be %d, got %s", quoted, got)
	}
}

// Without a lookup the reply id falls back to the event's own namespace; the
// summary text must ride along so the consumer can still render the quote.
func TestReplyUnresolvedKeepsSummary(t *testing.T) {
	ev := baseEvent(model.KindGroupMessage)
	ev.GroupID, ev.UserID, ev.Seq = 20001, 10002, 5
	ev.Elements = []model.Element{
		{Type: model.ElemReply, ReplySeq: 7, Text: "original text"},
		{Type: model.ElemText, Text: "reply"},
	}
	p := newProjector("array", false)
	p.SetReplyLookup(func(id int32) bool { return false })

	out, _ := p.Event(ev)
	segs := out["message"].([]map[string]any)
	if segs[0]["type"] != "text" {
		t.Fatalf("unresolved reply must degrade to text: %+v", segs[0])
	}
	data := segs[0]["data"].(map[string]any)
	if data["text"] != "original text" {
		t.Fatalf("summary text must be kept: %+v", data)
	}
	if _, hasID := data["id"]; hasID {
		t.Fatalf("unresolved reply must not emit id: %+v", data)
	}
}

// A group reply must resolve to the stored group record even when the lookup
// is wired; the group namespace is unambiguous.
func TestAtCarriesNameAndNumericQQ(t *testing.T) {
	ev := baseEvent(model.KindGroupMessage)
	ev.GroupID, ev.UserID, ev.Seq = 20001, 10002, 5
	ev.Elements = []model.Element{{Type: model.ElemAt, UIN: 10003, AtName: "Alice", Summary: "@Alice"}}
	p := newProjector("array", false)
	out, err := p.Event(ev)
	if err != nil {
		t.Fatal(err)
	}
	seg := out["message"].([]map[string]any)[0]
	data := seg["data"].(map[string]any)
	if seg["type"] != "at" || data["qq"] != "10003" || data["name"] != "Alice" {
		t.Fatalf("at projection: %+v", seg)
	}
	if out["raw_message"] != "[CQ:at,qq=10003]" {
		t.Fatalf("CQ at output changed: %v", out["raw_message"])
	}
}

func TestReplyGroupResolution(t *testing.T) {
	ev := baseEvent(model.KindGroupMessage)
	ev.GroupID, ev.UserID, ev.Seq = 20001, 10002, 5
	ev.Time = time.Unix(1700000000, 0)
	ev.Elements = []model.Element{{Type: model.ElemReply, ReplySeq: 42}}
	quoted := model.MessageID(42, 20001, model.NSGroup)
	p := newProjector("array", false)
	p.SetReplyLookup(func(id int32) bool { return id == quoted })

	out, _ := p.Event(ev)
	segs := out["message"].([]map[string]any)
	if got := segs[0]["data"].(map[string]any)["id"]; got != fmt.Sprintf("%d", quoted) {
		t.Fatalf("group reply id: %v want %d", got, quoted)
	}
}
