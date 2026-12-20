package manager

import (
	"encoding/json"
	"testing"

	"obrt/internal/model"
)

func buddyReqPayload(t *testing.T, body string) []json.RawMessage {
	t.Helper()
	raw, err := json.Marshal([]any{json.RawMessage(body)})
	if err != nil {
		t.Fatal(err)
	}
	var msgs []json.RawMessage
	if err := json.Unmarshal(raw, &msgs); err != nil {
		t.Fatal(err)
	}
	return msgs
}

func TestBuddyReqEventsSkipsOutgoingRequests(t *testing.T) {
	link := &qqLink{}
	payload := buddyReqPayload(t, `{"buddyReqs":[
		{"friendUid":"u_out","friendNick":"peer","extWords":"my verification","reqTime":"1700000001","isDecide":false,"isInitiator":true}
	]}`)
	if evs := link.buddyReqEvents(payload, nil, 0); len(evs) != 0 {
		t.Fatalf("outgoing request must not become an inbound event: %+v", evs)
	}
}

func TestBuddyReqEventsProjectsIncomingRequest(t *testing.T) {
	link := &qqLink{}
	payload := buddyReqPayload(t, `{"buddyReqs":[
		{"friendUid":"u_in","friendNick":"peer","extWords":"please add me","reqTime":"1700000002","isDecide":false,"isInitiator":false}
	]}`)
	evs := link.buddyReqEvents(payload, nil, 0)
	if len(evs) != 1 {
		t.Fatalf("incoming request count = %d, want 1: %+v", len(evs), evs)
	}
	ev := evs[0]
	if ev.Kind != model.KindFriendRequest || ev.Nick != "peer" || ev.Text != "please add me" {
		t.Fatalf("unexpected incoming event: %+v", ev)
	}
	if ev.Flag != "u_in|1700000002" {
		t.Fatalf("flag = %q, want %q", ev.Flag, "u_in|1700000002")
	}
}
