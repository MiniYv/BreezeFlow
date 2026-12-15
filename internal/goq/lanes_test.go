package main

// lanes_test.go — proves fast actions bypass slow family lanes, mutations
// stay serialized, and every registered action is classified.

import (
	"encoding/json"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

func writeCommand(t *testing.T, c *frameConn, id, action string) {
	t.Helper()
	body, _ := json.Marshal(commandBody{Action: action})
	raw, _ := json.Marshal(frame{V: 1, T: tCommand, ID: id, Body: body})
	if err := c.WriteFrame(raw); err != nil {
		t.Fatalf("write %s: %v", action, err)
	}
}

func readAckID(t *testing.T, c *frameConn) string {
	t.Helper()
	_ = c.rw.(net.Conn).SetReadDeadline(time.Now().Add(2 * time.Second))
	raw, err := c.ReadFrame()
	if err != nil {
		t.Fatalf("read ack: %v", err)
	}
	var f frame
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatalf("decode ack: %v", err)
	}
	return f.ID
}

func TestFastActionsBypassSlowFamilyLanes(t *testing.T) {
	cli, srv := net.Pipe()
	defer cli.Close()
	defer srv.Close()

	started := make(chan struct{})
	release := make(chan struct{})
	actions := map[string]Action{
		// Slow group read holds groupMu.
		"groupFileList": func(json.RawMessage) (any, error) {
			close(started)
			<-release
			return map[string]any{"result": 0}, nil
		},
		"recentMsgs": func(json.RawMessage) (any, error) {
			return map[string]any{"result": 0, "msgList": []any{}}, nil
		},
		"buddyList": func(json.RawMessage) (any, error) {
			return map[string]any{"result": 0}, nil
		},
		"sendMsg": func(json.RawMessage) (any, error) {
			return map[string]any{"result": 0}, nil
		},
	}
	go func() { _ = serve(srv, actions) }()
	c := newFrameConn(cli)
	if _, err := c.ReadFrame(); err != nil {
		t.Fatalf("hello: %v", err)
	}
	writeCommand(t, c, "slow", "groupFileList")
	<-started

	// Fast message read, friend-family read, and mutation must not wait for
	// the slow group lane.
	writeCommand(t, c, "fast", "recentMsgs")
	writeCommand(t, c, "friend", "buddyList")
	writeCommand(t, c, "mut", "sendMsg")
	seen := map[string]bool{}
	for i := 0; i < 3; i++ {
		seen[readAckID(t, c)] = true
	}
	if !seen["fast"] || !seen["friend"] || !seen["mut"] {
		t.Fatalf("expected bypass acks, got %v", seen)
	}
	close(release)
	if got := readAckID(t, c); got != "slow" {
		t.Fatalf("want slow ack, got %q", got)
	}
}

func TestLightQueriesBypassSlowMutationAndQzone(t *testing.T) {
	cli, srv := net.Pipe()
	defer cli.Close()
	defer srv.Close()

	mutStarted := make(chan struct{})
	qzStarted := make(chan struct{})
	release := make(chan struct{})
	actions := map[string]Action{
		"multiForwardMsgWithComment": func(json.RawMessage) (any, error) {
			close(mutStarted)
			<-release
			return map[string]any{"result": 0}, nil
		},
		"qzoneCookies": func(json.RawMessage) (any, error) {
			close(qzStarted)
			<-release
			return map[string]any{"result": 0}, nil
		},
		"groupDetailInfo": func(json.RawMessage) (any, error) {
			return map[string]any{"result": 0}, nil
		},
		"buddyList": func(json.RawMessage) (any, error) {
			return map[string]any{"result": 0}, nil
		},
		"recentMsgs": func(json.RawMessage) (any, error) {
			return map[string]any{"result": 0, "msgList": []any{}}, nil
		},
	}
	go func() { _ = serve(srv, actions) }()
	c := newFrameConn(cli)
	if _, err := c.ReadFrame(); err != nil {
		t.Fatalf("hello: %v", err)
	}
	writeCommand(t, c, "mut", "multiForwardMsgWithComment")
	<-mutStarted
	writeCommand(t, c, "qz", "qzoneCookies")
	<-qzStarted
	writeCommand(t, c, "group", "groupDetailInfo")
	writeCommand(t, c, "friend", "buddyList")
	writeCommand(t, c, "fast", "recentMsgs")
	seen := map[string]bool{}
	for i := 0; i < 3; i++ {
		seen[readAckID(t, c)] = true
	}
	if !seen["group"] || !seen["friend"] || !seen["fast"] {
		t.Fatalf("light queries blocked behind slow lanes: %v", seen)
	}
	close(release)
	seen = map[string]bool{}
	for i := 0; i < 2; i++ {
		seen[readAckID(t, c)] = true
	}
	if !seen["mut"] || !seen["qz"] {
		t.Fatalf("slow acks missing: %v", seen)
	}
}

func TestGroupMemberFastBypassesGroupLane(t *testing.T) {
	if !fastActions["groupMemberFast"] {
		t.Fatal("groupMemberFast must be a fast action")
	}
	if groupActions["groupMemberFast"] || mutationActions["groupMemberFast"] {
		t.Fatal("groupMemberFast must not share group or mutation lanes")
	}

	cli, srv := net.Pipe()
	defer cli.Close()
	defer srv.Close()

	started := make(chan struct{})
	release := make(chan struct{})
	actions := map[string]Action{
		"groupFileList": func(json.RawMessage) (any, error) {
			close(started)
			<-release
			return map[string]any{"result": 0}, nil
		},
		"groupMemberFast": func(json.RawMessage) (any, error) {
			return map[string]any{"errCode": 0, "errMsg": "", "members": []any{}}, nil
		},
	}
	go func() { _ = serve(srv, actions) }()
	c := newFrameConn(cli)
	if _, err := c.ReadFrame(); err != nil {
		t.Fatalf("hello: %v", err)
	}
	writeCommand(t, c, "slow", "groupFileList")
	<-started
	writeCommand(t, c, "fast", "groupMemberFast")
	if got := readAckID(t, c); got != "fast" {
		t.Fatalf("groupMemberFast waited behind the group lane, first ack=%q", got)
	}
	close(release)
	if got := readAckID(t, c); got != "slow" {
		t.Fatalf("want slow ack, got %q", got)
	}
}

func TestGroupActionsShareOneLane(t *testing.T) {
	cli, srv := net.Pipe()
	defer cli.Close()
	defer srv.Close()

	started := make(chan struct{})
	release := make(chan struct{})
	actions := map[string]Action{
		"groupFileList": func(json.RawMessage) (any, error) {
			close(started)
			<-release
			return map[string]any{"result": 0}, nil
		},
		"groupDetailInfo": func(json.RawMessage) (any, error) {
			return map[string]any{"result": 0}, nil
		},
	}
	go func() { _ = serve(srv, actions) }()
	c := newFrameConn(cli)
	if _, err := c.ReadFrame(); err != nil {
		t.Fatalf("hello: %v", err)
	}
	writeCommand(t, c, "slow", "groupFileList")
	<-started
	writeCommand(t, c, "queued", "groupDetailInfo")
	_ = c.rw.(net.Conn).SetReadDeadline(time.Now().Add(100 * time.Millisecond))
	if _, err := c.ReadFrame(); err == nil {
		t.Fatal("second group action bypassed the group lane")
	}
	close(release)
	seen := map[string]bool{}
	for i := 0; i < 2; i++ {
		seen[readAckID(t, c)] = true
	}
	if !seen["slow"] || !seen["queued"] {
		t.Fatalf("acks=%v", seen)
	}
}

func TestMutationsStaySerialized(t *testing.T) {
	cli, srv := net.Pipe()
	defer cli.Close()
	defer srv.Close()

	var startedCount, active atomic.Int32
	var overlap atomic.Bool
	first := make(chan struct{})
	release := make(chan struct{})
	run := func(json.RawMessage) (any, error) {
		startedCount.Add(1)
		if active.Add(1) > 1 {
			overlap.Store(true)
		}
		defer active.Add(-1)
		return map[string]any{"result": 0}, nil
	}
	actions := map[string]Action{
		"sendMsg": func(p json.RawMessage) (any, error) {
			startedCount.Add(1)
			active.Add(1)
			close(first)
			<-release
			active.Add(-1)
			return map[string]any{"result": 0}, nil
		},
		"friendRemark": run,
	}
	go func() { _ = serve(srv, actions) }()
	c := newFrameConn(cli)
	if _, err := c.ReadFrame(); err != nil {
		t.Fatalf("hello: %v", err)
	}
	writeCommand(t, c, "m1", "sendMsg")
	<-first
	writeCommand(t, c, "m2", "friendRemark")
	time.Sleep(80 * time.Millisecond)
	if startedCount.Load() != 1 {
		t.Fatalf("second mutation started concurrently: started=%d", startedCount.Load())
	}
	close(release)
	seen := map[string]bool{}
	for i := 0; i < 2; i++ {
		seen[readAckID(t, c)] = true
	}
	if !seen["m1"] || !seen["m2"] || overlap.Load() {
		t.Fatalf("acks=%v overlap=%v", seen, overlap.Load())
	}
}

func TestAllRegisteredActionsClassified(t *testing.T) {
	actions := map[string]Action{
		"getSelfUin": (&selfAtom{}).getSelfUin,
		"status":     func(json.RawMessage) (any, error) { return nil, nil },
	}
	eng := NewEngine(0, nil)
	ctx := &BootCtx{}
	registerMsg(actions, eng, ctx)
	registerNotify(actions, eng, ctx)
	registerMisc(actions, eng, ctx)
	registerFriend(actions, eng, ctx)
	registerGroup(actions, eng, ctx)
	registerAv(actions, eng, ctx)

	known := map[string]string{}
	addAll := func(kind string, m map[string]bool) {
		for name := range m {
			if old, ok := known[name]; ok {
				t.Fatalf("%s classified in both %s and %s", name, old, kind)
			}
			known[name] = kind
		}
	}
	addAll("fast", fastActions)
	addAll("group", groupActions)
	addAll("friend", friendActions)
	addAll("notify", notifyActions)
	addAll("misc", miscActions)
	addAll("qzone", qzoneActions)
	addAll("av", avActions)
	addAll("honor", honorActions)
	for name := range mutationActions {
		if kind, ok := known[name]; ok && kind != "group" && kind != "friend" &&
			kind != "notify" && kind != "misc" && kind != "qzone" && kind != "av" &&
			kind != "honor" {
			t.Fatalf("%s classified in both mutation and %s", name, kind)
		}
		known["mutation:"+name] = "mutation"
	}
	for name := range actions {
		if _, ok := known[name]; !ok {
			if _, ok2 := known["mutation:"+name]; !ok2 {
				t.Errorf("action %q is not classified in lanes.go", name)
			}
		}
	}
}
