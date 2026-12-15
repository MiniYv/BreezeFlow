package qq

import (
	"encoding/json"
	"testing"
)

func TestParseEchoMessageArrayAndBare(t *testing.T) {
	arr := json.RawMessage(`[{"msgId":"m1","chatType":2,"peerUid":"10004","sendType":1,"sendStatus":2,"elements":[{"textElement":{"content":"hello"}}]}]`)
	msg, ok := parseEchoMessage(arr)
	if !ok || msg.MsgID != "m1" || msg.ChatType != 2 || msg.PeerUID != "10004" {
		t.Fatalf("array echo: %+v ok=%v", msg, ok)
	}
	bare := json.RawMessage(`{"msgId":"m2","chatType":1,"peerUid":"u_x","sendType":1,"sendStatus":2,"elements":[{"textElement":{"content":"hi"}}]}`)
	msg, ok = parseEchoMessage(bare)
	if !ok || msg.MsgID != "m2" || msg.ChatType != 1 || msg.PeerUID != "u_x" {
		t.Fatalf("bare echo: %+v ok=%v", msg, ok)
	}
}

func TestHandleEchoMatchesKeyAndDelivers(t *testing.T) {
	s := &Service{echoWaiters: map[echoKey][]*echoWaiter{}}
	w := s.registerEchoWaiter(2, "10004", "T:hello\x00")
	ev := RawEvent{Name: "onAddSendMsg", Payload: json.RawMessage(`[{"msgId":"m1","chatType":2,"peerUid":"10004","sendType":1,"sendStatus":2,"elements":[{"textElement":{"content":"hello"}}]}]`)}
	s.handleEcho(ev)
	select {
	case id := <-w.ch:
		if id != "m1" {
			t.Fatalf("wrong id %q", id)
		}
	default:
		t.Fatal("echo not delivered")
	}
}

// The onAddSendMsg record has no reliable sendStatus (it is absent and reads 0),
// so a matching key must deliver regardless of sendStatus.
func TestHandleEchoIgnoresMissingSendStatus(t *testing.T) {
	s := &Service{echoWaiters: map[echoKey][]*echoWaiter{}}
	w := s.registerEchoWaiter(2, "10004", "T:hello\x00")
	ev := RawEvent{Name: "onAddSendMsg", Payload: json.RawMessage(`[{"msgId":"m1","chatType":2,"peerUid":"10004","sendType":1,"elements":[{"textElement":{"content":"hello"}}]}]`)}
	s.handleEcho(ev)
	select {
	case id := <-w.ch:
		if id != "m1" {
			t.Fatalf("wrong id %q", id)
		}
	default:
		t.Fatal("echo without sendStatus not delivered")
	}
}

func TestHandleEchoSkipsNonMatchingKey(t *testing.T) {
	s := &Service{echoWaiters: map[echoKey][]*echoWaiter{}}
	w := s.registerEchoWaiter(2, "10004", "T:other\x00")
	s.handleEcho(RawEvent{Name: "onAddSendMsg", Payload: json.RawMessage(`[{"msgId":"m1","chatType":2,"peerUid":"10004","sendType":1,"elements":[{"textElement":{"content":"hello"}}]}]`)})
	select {
	case id := <-w.ch:
		t.Fatalf("unexpected delivery %q", id)
	default:
	}
}

func TestHandleEchoEmptyKeyMatchesAnySelfEcho(t *testing.T) {
	s := &Service{echoWaiters: map[echoKey][]*echoWaiter{}}
	w := s.registerEchoWaiter(1, "u_x", "")
	s.handleEcho(RawEvent{Name: "onAddSendMsg", Payload: json.RawMessage(`[{"msgId":"m1","chatType":1,"peerUid":"u_x","sendType":1,"elements":[{"replyElement":{"sourceMsgIdInRecords":"src"}}]}]`)})
	select {
	case id := <-w.ch:
		if id != "m1" {
			t.Fatalf("wrong id %q", id)
		}
	default:
		t.Fatal("empty-key echo not delivered")
	}
}

func TestNewestCompletedID(t *testing.T) {
	rows := []videoSendRow{
		{stagedMessage: stagedMessage{MsgID: "old", SendType: 1}, SendStatus: 2},
		{stagedMessage: stagedMessage{MsgID: "new", SendType: 1}, SendStatus: 2},
	}
	old := stagedMessage{MsgID: "old", SendType: 1, Elements: []stagedElement{{Text: &stagedText{Content: "hello"}}}}
	new := stagedMessage{MsgID: "new", SendType: 1, Elements: []stagedElement{{Text: &stagedText{Content: "hello"}}}}
	rows = []videoSendRow{{stagedMessage: old, SendStatus: 2}, {stagedMessage: new, SendStatus: 2}}
	if got := newestCompletedID(rows, "T:hello\x00"); got != "new" {
		t.Fatalf("newest=%q want new", got)
	}
}
