package manager

// replay_test.go covers the list-update replay gate.
//
// A list-update callback replays the whole conversation whenever the view
// refreshes, so a message older than this process must be dropped or the
// consumer sees phantom events for history it already had.

import "testing"

func TestIsListUpdateCallback(t *testing.T) {
	for _, n := range []string{"onMsgInfoListUpdate", "onMsgInfoListAdd", "onMsgBoxChanged", "onMsgAbstractUpdate"} {
		if !isListUpdateCallback(n) {
			t.Fatalf("%s must be treated as a list update", n)
		}
	}
	for _, n := range []string{"onRecvMsg", "onRecvSysMsg", "onAddSendMsg"} {
		if isListUpdateCallback(n) {
			t.Fatalf("%s must not be treated as a list update", n)
		}
	}
}

func TestIsReplay(t *testing.T) {
	l := &qqLink{startedUni: 1795860000}

	cases := []struct {
		name   string
		msg    ntMsg
		replay bool
	}{
		{"older than start", ntMsg{MsgTime: "1795850000"}, true},
		{"fifty minutes old", ntMsg{MsgTime: "1795859400"}, true},
		{"just inside grace", ntMsg{MsgTime: "1795860001"}, false},
		{"fresh", ntMsg{MsgTime: "1795860100"}, false},
		{"empty time is unknown, keep", ntMsg{MsgTime: ""}, false},
		{"garbage time is unknown, keep", ntMsg{MsgTime: "abc"}, false},
		{"milliseconds are normalised", ntMsg{MsgTime: "1795850000000"}, true},
	}
	for _, c := range cases {
		if got := l.isReplay(c.msg); got != c.replay {
			t.Errorf("%s: isReplay=%v want %v", c.name, got, c.replay)
		}
	}

	// A link that never recorded a start time must not drop anything.
	zero := &qqLink{}
	if zero.isReplay(ntMsg{MsgTime: "1"}) {
		t.Error("unknown start time must not drop messages")
	}
}
