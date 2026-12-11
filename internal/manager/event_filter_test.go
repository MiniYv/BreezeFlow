package manager

// event_filter_test.go covers the replay guards and type dispatch that keep
// notify/gray-tip events honest: a stale entry must be dropped and a leave or
// kick must never surface as a join.

import (
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"obrt/internal/model"
)

func TestGroupNotifySeqReplayFilter(t *testing.T) {
	// startedUni is a Unix-second; the notify seq is a 16-digit microsecond
	// timestamp, so a stale entry must normalise below the start and drop.
	l := &qqLink{startedUni: 1797005736}

	stale := []json.RawMessage{json.RawMessage(`[[{
		"seq":"1797003336947385","type":7,"status":1,
		"group":{"groupCode":"82022789","groupName":"g"},
		"user1":{"uid":"u_old","nickName":"old"},
		"postscript":""
	}]]`)}
	if evs := l.project(qqRaw("groupNotify", stale[0]), nil, 0); len(evs) != 0 {
		t.Fatalf("stale notify must be filtered, got %d", len(evs))
	}

	fresh := []json.RawMessage{json.RawMessage(`[[{
		"seq":"1797005900000000","type":7,"status":1,
		"group":{"groupCode":"82022789","groupName":"g"},
		"user1":{"uid":"u_new","nickName":"new"},
		"postscript":""
	}]]`)}
	if evs := l.project(qqRaw("groupNotify", fresh[0]), nil, 0); len(evs) != 1 {
		t.Fatalf("fresh notify must be kept, got %d", len(evs))
	}
}

func TestGroupNotifyTypeDispatch(t *testing.T) {
	// startedUni=0 disables the replay guard so only the type mapping is tested.
	l := &qqLink{}
	payload := []json.RawMessage{json.RawMessage(`[[
		{"seq":"1","type":7,"group":{"groupCode":"82022789"},"user1":{"uid":"","nickName":"joiner"},"postscript":""},
		{"seq":"2","type":11,"group":{"groupCode":"82022789"},"user1":{"uid":"","nickName":"leaver"},"postscript":""},
		{"seq":"3","type":9,"group":{"groupCode":"82022789"},"user1":{"uid":"","nickName":"kicked"},"postscript":""},
		{"seq":"4","type":5,"group":{"groupCode":"82022789"},"user1":{"uid":"","nickName":"invite"},"postscript":""}
	]]`)}
	evs := l.project(qqRaw("groupNotify", payload[0]), nil, 0)
	if len(evs) != 3 {
		t.Fatalf("want 3 events (join, leave, kick), got %d", len(evs))
	}
	var join, leave, kick int
	for _, ev := range evs {
		switch {
		case ev.Kind == model.KindGroupAddRequest:
			join++
			if ev.SubType != "add" {
				t.Errorf("join subType = %q", ev.SubType)
			}
		case ev.Kind == model.KindMemberLeave && ev.SubType == "leave":
			leave++
		case ev.Kind == model.KindMemberLeave && ev.SubType == "kick":
			kick++
		default:
			t.Errorf("unexpected kind/subType = %q/%q", ev.Kind, ev.SubType)
		}
	}
	if join != 1 || leave != 1 || kick != 1 {
		t.Errorf("join=%d leave=%d kick=%d, want 1 each", join, leave, kick)
	}
}

func TestGrayEventGroupElementType(t *testing.T) {
	l := &qqLink{}
	now := strconv.FormatInt(time.Now().Unix(), 10)
	m := ntMsg{MsgTime: now, PeerUID: "82022789"}

	decode := func(raw string) ntGray {
		var g ntGray
		if err := json.Unmarshal([]byte(raw), &g); err != nil {
			t.Fatalf("unmarshal ntGray: %v", err)
		}
		return g
	}

	// type=3 is Kicked (removed/left), never a mute or a join.
	if ev, ok := l.grayEvent(m, decode(`{"groupElement":{"type":3,"memberUid":"","adminUid":""}}`), nil, 10000, true); !ok || ev.Kind != model.KindMemberLeave {
		t.Errorf("type=3 → member leave, got ok=%v kind=%q", ok, ev.Kind)
	}
	// type=5 is a group name change.
	if ev, ok := l.grayEvent(m, decode(`{"groupElement":{"type":5,"groupName":"新群名","memberUid":""}}`), nil, 10000, true); !ok || ev.Kind != model.KindGroupNameChange {
		t.Errorf("type=5 → name change, got ok=%v kind=%q", ok, ev.Kind)
	}
	// type=8 is a ban; an empty member uid means whole-group mute.
	if ev, ok := l.grayEvent(m, decode(`{"groupElement":{"type":8,"shutUp":{"duration":"60","member":{"uid":""},"admin":{"uid":""}}}}`), nil, 10000, true); !ok || ev.Kind != model.KindGroupMute {
		t.Errorf("type=8 → mute, got ok=%v kind=%q", ok, ev.Kind)
	}
}
