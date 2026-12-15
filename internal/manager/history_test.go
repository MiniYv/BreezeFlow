package manager

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"obrt/internal/model"
)

func rawRows(t *testing.T, rows ...string) []json.RawMessage {
	t.Helper()
	out := make([]json.RawMessage, len(rows))
	for i, s := range rows {
		if !json.Valid([]byte(s)) {
			t.Fatalf("row %d is not valid json", i)
		}
		out[i] = json.RawMessage(s)
	}
	return out
}

func TestHistoryEventsKeepsOnlyRealMessages(t *testing.T) {
	now := time.Now().Unix()
	rows := rawRows(t,
		fmt.Sprintf(`{"msgId":"m1","msgSeq":"10","msgTime":"%d","chatType":2,"peerUid":"304563880","peerName":"G","senderUid":"u_a","senderUin":"1000000003","sendNickName":"A","elements":[{"elementType":1,"textElement":{"content":"hello"}}]}`, now),
		fmt.Sprintf(`{"msgId":"m2","msgSeq":"11","msgTime":"%d","chatType":2,"peerUid":"304563880","elements":[{"elementType":8,"grayTipElement":{"groupElement":{"type":5,"groupName":"Renamed","memberUid":"u_a"}}}]}`, now),
	)
	l := &qqLink{}
	events := l.historyEvents(rows, 2, nil, 0)
	if len(events) != 1 {
		t.Fatalf("history events = %d, want 1: %+v", len(events), events)
	}
	if events[0].Kind != model.KindGroupMessage || events[0].Text != "hello" {
		t.Fatalf("unexpected event: %+v", events[0])
	}
}

func TestHistoryDedupesSameSeqDifferentServerID(t *testing.T) {
	older := model.Event{Kind: model.KindGroupMessage, Seq: 16248, ServerMsgID: "a", Time: time.Unix(100, 0), Text: "old"}
	newer := model.Event{Kind: model.KindGroupMessage, Seq: 16248, ServerMsgID: "b", Time: time.Unix(200, 0), Text: "new"}
	got := dedupeHistory([]model.Event{older, newer})
	if len(got) != 1 {
		t.Fatalf("events = %d, want 1", len(got))
	}
	if got[0].ServerMsgID != "b" || got[0].Text != "new" {
		t.Fatalf("kept %+v, want newest row", got[0])
	}
}

func TestHistoryEventsMarkdownReplacesEllipsisPlaceholder(t *testing.T) {
	now := time.Now().Unix()
	rows := rawRows(t, fmt.Sprintf(`{"msgId":"m3","msgSeq":"12","msgTime":"%d","chatType":1,"peerUid":"u_peer","peerUin":"1000000003","senderUid":"u_peer","senderUin":"1000000003","sendNickName":"Cimiro","elements":[{"elementType":1,"textElement":{"content":"…"}},{"elementType":14,"markdownElement":{"content":"**full** reply","mdSummary":"full reply"}}]}`, now))
	l := &qqLink{}
	events := l.historyEvents(rows, 1, nil, 0)
	if len(events) != 1 {
		t.Fatalf("history events = %d, want 1", len(events))
	}
	ev := events[0]
	if len(ev.Elements) != 1 || ev.Elements[0].Type != model.ElemMarkdown || ev.Elements[0].Text != "**full** reply" {
		t.Fatalf("elements = %+v, want one markdown with full content", ev.Elements)
	}
	if ev.Text != "**full** reply" {
		t.Fatalf("event text = %q", ev.Text)
	}
}

func TestHistoryNoticeKindsAreNotMessages(t *testing.T) {
	if isHistoryMessage(model.KindGroupNameChange, 2) {
		t.Fatal("group rename notice must not count as a history message")
	}
	if isHistoryMessage(model.KindGroupRecall, 1) {
		t.Fatal("recall notice must not count as a private history message")
	}
	if !isHistoryMessage(model.KindGroupMessage, 2) || !isHistoryMessage(model.KindFriendMessage, 1) {
		t.Fatal("real message kinds must remain in history")
	}
}
