package manager

import (
	"encoding/json"
	"testing"

	"obrt/internal/model"
)

// TestGroupNotifyBecomesInviteRequest covers kernel notify type 1 (invitation).
func TestGroupNotifyBecomesInviteRequest(t *testing.T) {
	l := &qqLink{}
	payload := []json.RawMessage{json.RawMessage(`[[{
		"seq":"1795983985370704","type":1,"status":1,
		"group":{"groupCode":"583768123","groupName":"invite-group"},
		"user1":{"uid":"","nickName":"inviter"},
		"postscript":"join us"
	}]]`)}
	evs := l.project(qqRaw("groupNotify", payload[0]), nil, 10001)
	if len(evs) != 1 {
		t.Fatalf("want 1 event, got %d", len(evs))
	}
	ev := evs[0]
	if ev.Kind != model.KindGroupInvite || ev.SubType != "invite" {
		t.Fatalf("kind/sub = %q/%q", ev.Kind, ev.SubType)
	}
	if ev.GroupID != 583768123 || ev.InvitedID != 10001 || ev.Text != "join us" {
		t.Fatalf("event = %+v", ev)
	}
	code, seq, typ, ok := model.DecodeGroupFlag(ev.Flag)
	if !ok || code != 583768123 || seq != "1795983985370704" || typ != "1" {
		t.Fatalf("flag roundtrip failed: %q", ev.Flag)
	}
}
