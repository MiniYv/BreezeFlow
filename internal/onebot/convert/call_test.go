package convert

import (
	"testing"
	"time"

	"obrt/internal/model"
)

func TestBFCallStateProjection(t *testing.T) {
	p := New(3189948147, "array", true)
	ev := model.Event{
		Kind:      model.KindBFCallState,
		Time:      time.Unix(1700000000, 0),
		SelfUIN:   3189948147,
		UserID:    0,
		CallID:    "bf-0-1",
		Direction: "outgoing",
		State:     model.CallStateCalling,
		RawCode:   0,
		Message:   "native action=undefined cmd=undefined",
	}
	out, err := p.Event(ev)
	if err != nil {
		t.Fatalf("project: %v", err)
	}
	if out["post_type"] != "notice" || out["notice_type"] != "bf_call_state" {
		t.Fatalf("envelope = %v", out)
	}
	if out["call_id"] != "bf-0-1" || out["user_id"] != int64(0) {
		t.Fatalf("identity = %v", out)
	}
	if out["direction"] != "outgoing" || out["state"] != model.CallStateCalling {
		t.Fatalf("call state = %v", out)
	}
	if out["self_id"] != int64(3189948147) {
		t.Fatalf("self_id = %v", out["self_id"])
	}
	if out["raw_code"] != 0 {
		t.Fatalf("raw_code = %v", out["raw_code"])
	}
	if out["time"] != int64(1700000000) {
		t.Fatalf("time = %v", out["time"])
	}
}

func TestBFCallStateDefaults(t *testing.T) {
	p := New(1, "array", true)
	out, err := p.Event(model.Event{Kind: model.KindBFCallState, CallID: "c1", UserID: 9})
	if err != nil {
		t.Fatalf("project: %v", err)
	}
	if out["direction"] != "outgoing" || out["state"] != model.CallStateFailed {
		t.Fatalf("defaults = %v", out)
	}
}
