package qq

import (
	"context"
	"encoding/json"
	"testing"
	"time"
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
	text := []stagedElement{{Text: &stagedText{Content: "hello"}}}
	old := stagedMessage{MsgID: "old", MsgTime: "100", SendType: 1, Elements: text}
	newer := stagedMessage{MsgID: "new", MsgTime: "105", SendType: 1, Elements: text}
	rows := []videoSendRow{{stagedMessage: old, SendStatus: 2}, {stagedMessage: newer, SendStatus: 2}}
	if got := newestCompletedID(rows, "T:hello\x00", 100); got != "new" {
		t.Fatalf("newest=%q want new", got)
	}
}

func TestNewestCompletedIDExcludesOlderDuplicate(t *testing.T) {
	text := []stagedElement{{Text: &stagedText{Content: "hello"}}}
	const sendStart = int64(1000)
	old := stagedMessage{MsgID: "old", MsgTime: "999", SendType: 1, Elements: text}
	newer := stagedMessage{MsgID: "new", MsgTime: "1000", SendType: 1, Elements: text}
	rows := []videoSendRow{{stagedMessage: old, SendStatus: 2}, {stagedMessage: newer, SendStatus: 1}}
	if got := newestCompletedID(rows, "T:hello\x00", sendStart); got != "new" {
		t.Fatalf("new row rejected: got=%q want new", got)
	}
	if got := newestCompletedID(rows[:1], "T:hello\x00", sendStart); got != "" {
		t.Fatalf("older duplicate accepted: %q", got)
	}
	// A new row may stay sendStatus 1; its msgTime proves it is the new send.
	if got := newestCompletedID(rows[1:], "T:hello\x00", sendStart); got != "new" {
		t.Fatalf("pending new row rejected: %q", got)
	}
	// Rows without a valid unix msgTime cannot be trusted as the new send.
	noTime := stagedMessage{MsgID: "no-time", SendType: 1, Elements: text}
	if got := newestCompletedID([]videoSendRow{{stagedMessage: noTime, SendStatus: 2}}, "T:hello\x00", sendStart); got != "" {
		t.Fatalf("row without msgTime accepted: %q", got)
	}
	// Incoming rows are never accepted.
	newer.SendType = 0
	if got := newestCompletedID([]videoSendRow{{stagedMessage: newer, SendStatus: 2}}, "T:hello\x00", sendStart); got != "" {
		t.Fatalf("incoming row accepted: %q", got)
	}
}

// The echo fast path must return without issuing any history read.
func TestSendTextConfirmedFastPathIgnoresSlowBaseline(t *testing.T) {
	g := newGoqClient()
	f := newFakeGoq(g, t)
	if err := f.hello(100001); err != nil {
		t.Fatalf("hello: %v", err)
	}
	waitReady(t, g, 100001)
	s := &Service{goq: g, goqUIN: 100001}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	ackErr := make(chan error, 1)
	go func() { ackErr <- f.ack(true, map[string]any{"result": 0}, "") }()

	type sendResult struct {
		id  string
		err error
	}
	result := make(chan sendResult, 1)
	elems := []map[string]any{{"textElement": map[string]any{"content": "hello"}}}
	go func() {
		id, err := s.sendTextConfirmed(ctx, 2, "10004", elems)
		result <- sendResult{id, err}
	}()
	if err := <-ackErr; err != nil {
		t.Fatalf("sendMsg ack: %v", err)
	}

	s.handleEcho(RawEvent{Name: "onAddSendMsg", Payload: json.RawMessage(`[{"msgId":"m-new","chatType":2,"peerUid":"10004","sendType":1,"elements":[{"textElement":{"content":"hello"}}]}]`)})

	select {
	case r := <-result:
		if r.err != nil || r.id != "m-new" {
			t.Fatalf("echo fast path: id=%q err=%v", r.id, r.err)
		}
	case <-time.After(300 * time.Millisecond):
		t.Fatal("fast path blocked on a history read")
	}

	// No extra command (for example recentMsgs) may follow the fast return.
	extra := make(chan string, 1)
	go func() {
		raw, err := f.fc.ReadFrame()
		if err != nil {
			return
		}
		var frm goqFrame
		_ = json.Unmarshal(raw, &frm)
		extra <- string(frm.Body)
	}()
	select {
	case body := <-extra:
		t.Fatalf("fast path issued an extra command: %s", body)
	case <-time.After(150 * time.Millisecond):
	}
}

// A late echo must win while the fallback poll is still reading recent history.
func TestConfirmSendByPollAcceptsLateEcho(t *testing.T) {
	g := newGoqClient()
	f := newFakeGoq(g, t)
	if err := f.hello(100001); err != nil {
		t.Fatalf("hello: %v", err)
	}
	waitReady(t, g, 100001)
	s := &Service{goq: g, goqUIN: 100001}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ackErr := make(chan error, 1)
	go func() { ackErr <- f.ack(true, map[string]any{"result": 0}, "") }()

	type sendResult struct {
		id  string
		err error
	}
	result := make(chan sendResult, 1)
	elems := []map[string]any{{"textElement": map[string]any{"content": "hello"}}}
	go func() {
		id, err := s.sendTextConfirmed(ctx, 2, "10004", elems)
		result <- sendResult{id, err}
	}()
	if err := <-ackErr; err != nil {
		t.Fatalf("sendMsg ack: %v", err)
	}

	// The fallback poll starts after the echo timeout; read its recentMsgs
	// command without answering so the read stays in flight.
	recent := make(chan struct{}, 1)
	go func() {
		raw, err := f.fc.ReadFrame()
		if err != nil {
			return
		}
		var frm goqFrame
		if json.Unmarshal(raw, &frm) != nil {
			return
		}
		var body struct {
			Action string `json:"action"`
		}
		if json.Unmarshal(frm.Body, &body) == nil && body.Action == "recentMsgs" {
			recent <- struct{}{}
		}
	}()
	select {
	case <-recent:
	case <-time.After(2 * time.Second):
		t.Fatal("fallback recentMsgs read never started")
	}

	s.handleEcho(RawEvent{Name: "onAddSendMsg", Payload: json.RawMessage(`[{"msgId":"m-late","chatType":2,"peerUid":"10004","sendType":1,"elements":[{"textElement":{"content":"hello"}}]}]`)})

	select {
	case r := <-result:
		if r.err != nil || r.id != "m-late" {
			t.Fatalf("late echo not confirmed: id=%q err=%v", r.id, r.err)
		}
	case <-time.After(300 * time.Millisecond):
		t.Fatal("late echo ignored during poll")
	}
}

func TestHandleEchoDeliversWildcardToSingleWaiter(t *testing.T) {
	s := &Service{echoWaiters: map[echoKey][]*echoWaiter{}}
	a := s.registerEchoWaiter(2, "10004", "")
	b := s.registerEchoWaiter(2, "10004", "")
	ev := RawEvent{Name: "onAddSendMsg", Payload: json.RawMessage(`[{"msgId":"m1","chatType":2,"peerUid":"10004","sendType":1,"elements":[{"unknownElement":{}}]}]`)}
	s.handleEcho(ev)
	got := 0
	select {
	case id := <-a.ch:
		if id != "m1" {
			t.Fatalf("wrong id %q", id)
		}
		got++
	default:
	}
	select {
	case <-b.ch:
		got++
	default:
	}
	if got != 1 {
		t.Fatalf("wildcard delivered to %d waiters, want 1", got)
	}
}
