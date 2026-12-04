package manager

// groupnotify_test.go -- the notify push from the bridge must become a
// group_add_request event carrying a usable flag. Live verification needs an
// admin-approved join request, so this locks the parsing locally.

import (
	"encoding/json"
	"testing"

	"obrt/internal/host/qq"
	"obrt/internal/model"
)

func qqRaw(name string, payload []byte) qq.RawEvent { return qq.RawEvent{Name: name, Payload: payload} }

func TestGroupNotifyBecomesAddRequest(t *testing.T) {
	l := &qqLink{}
	// Shape published by the bridge: one argument holding the notify array.
	payload := []json.RawMessage{json.RawMessage(`[[{
		"seq":"1795983985370703","type":7,"status":1,
		"group":{"groupCode":"583768123","groupName":"g"},
		"user1":{"uid":"","nickName":"applicant"},
		"postscript":"hh"
	}]]`)}

	evs := l.project(qqRaw("groupNotify", payload[0]), nil, 0)
	if len(evs) != 1 {
		t.Fatalf("want 1 event, got %d", len(evs))
	}
	ev := evs[0]
	if ev.Kind != model.KindGroupAddRequest {
		t.Fatalf("kind = %q", ev.Kind)
	}
	if ev.GroupID != 583768123 {
		t.Fatalf("group = %d", ev.GroupID)
	}
	if ev.Text != "hh" || ev.SubType != "add" {
		t.Fatalf("text/sub = %q/%q", ev.Text, ev.SubType)
	}
	code, seq, typ, ok := model.DecodeGroupFlag(ev.Flag)
	if !ok || code != 583768123 || seq != "1795983985370703" || typ != "7" {
		t.Fatalf("flag roundtrip failed: %q", ev.Flag)
	}
}

func TestGroupNotifySkipsEmptyList(t *testing.T) {
	l := &qqLink{}
	evs := l.project(qqRaw("groupNotify", json.RawMessage(`[[]]`)), nil, 0)
	if len(evs) != 0 {
		t.Fatalf("empty notify list must yield no events, got %d", len(evs))
	}
}
