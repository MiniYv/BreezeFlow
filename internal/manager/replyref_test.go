package manager

import "testing"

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
func TestMsgRefRoundTrip(t *testing.T) {
	l := &qqLink{}
	l.rememberMsgRef(14439, "7711187471225306807", "nick", "10002",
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
