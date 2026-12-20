package onebot

import (
	"testing"
	"time"

	"obrt/internal/model"
)

func TestStatusCommandRepliesWithoutRoutingByDefault(t *testing.T) {
	host := &fakeHost{healthy: true}
	e := newTestEngine(host)
	e.SetOnline(true)
	e.Event(model.Event{Kind: model.KindFriendMessage, SelfUIN: 10001, UserID: 10002, Text: "#状态", Time: time.Now()})
	deadline := time.Now().Add(time.Second)
	for host.sentLen() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	sent := host.sentSnapshot()
	if len(sent) != 1 {
		t.Fatalf("status command sends=%d", len(sent))
	}
	if sent[0].PeerID != 10002 || sent[0].GroupID != 0 {
		t.Fatalf("reply target: %+v", sent[0])
	}
	if len(sent[0].Elements) != 1 || sent[0].Elements[0].Text == "" {
		t.Fatal("missing status text")
	}
}
