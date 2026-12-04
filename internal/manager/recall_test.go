package manager

// recall_test.go -- a just-sent group message must stay recallable even when the
// listener reports it before the send reply returns. On this client the echo
// arrived ~0.7s earlier, so a pairing that only looks at pending sends fails.

import (
	"testing"
)

func TestEarlyEchoRecall(t *testing.T) {
	l := &qqLink{
		sentRefs:  make(map[int64]sentRef),
		earlyEcho: make(map[convKey][]sentRef),
	}
	// The listener reports the echo first, with the server's real id.
	l.rememberSent(16618, "srv-msg-id", "10003", 2, "hello")
	// The send reply then returns with a local-sequence number.
	pending := pendingSend{seq: 1795962278502719, chat: 2, peerUID: "10003"}
	key := convKey{group: pending.chat, peer: pending.peerUID}
	if early := l.earlyEcho[key]; len(early) > 0 {
		l.sentRefs[pending.seq] = early[0]
		l.earlyEcho[key] = early[1:]
	} else {
		l.pending = append(l.pending, pending)
	}
	ref, ok := l.sentRefs[pending.seq]
	if !ok {
		t.Fatal("early echo was not adopted for the send reply")
	}
	if ref.MsgID != "srv-msg-id" || ref.Chat != 2 {
		t.Fatalf("wrong ref paired: %+v", ref)
	}
}

func TestNormalOrderRecall(t *testing.T) {
	l := &qqLink{
		sentRefs:  make(map[int64]sentRef),
		earlyEcho: make(map[convKey][]sentRef),
	}
	// Send registered first, then the echo matches the pending entry.
	l.pending = append(l.pending, pendingSend{seq: 999, chat: 2, peerUID: "10003"})
	l.rememberSent(16618, "srv-msg-id", "10003", 2, "hello")
	ref, ok := l.sentRefs[999]
	if !ok {
		t.Fatal("echo did not pair with the pending send")
	}
	if ref.MsgID != "srv-msg-id" {
		t.Fatalf("wrong server id: %q", ref.MsgID)
	}
}
