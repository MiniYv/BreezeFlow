package manager

import (
	"encoding/json"
	"fmt"
	"net"
	"path/filepath"
	"testing"
	"time"


	"obrt/internal/session"
)

func TestInstanceIsolation(t *testing.T) {
	m, ctx := newManager(t)
	dir := testRoot(t)
	portsA := [2]int{freePort(t), freePort(t)}
	portsB := [2]int{freePort(t), freePort(t)}
	cfgs := []Config{
		testConfig("a", portsA[0], portsA[1], filepath.Join(dir, "a.db")),
		testConfig("b", portsB[0], portsB[1], filepath.Join(dir, "b.db")),
	}
	if errs := m.Load(ctx, cfgs); len(errs) > 0 {
		t.Fatalf("load: %v", errs)
	}
	for _, id := range []string{"a", "b"} {
		ep, _ := m.DebugEndpoint(id)
		fake := ep.(*session.Fake)
		host, server := session.NewPipePair(id)
		if err := fake.Push(server); err != nil {
			t.Fatalf("push %s: %v", id, err)
		}
		uin := int64(10001)
		if id == "b" {
			uin = 20002
		}
		writeFrame(t, host, map[string]any{"v": 1, "t": "hello",
			"body": map[string]any{"uin": uin, "nickname": id}})
	}
	waitFor(t, "both online", func() bool {
		v := m.Instances()
		return len(v) == 2 && v[0].Online && v[1].Online
	})

	connA := dialWS(t, portsA[1])
	defer connA.Close()
	readJSON(t, connA)

	fakeA := mustFake(t, m, "a")
	host2, server2 := session.NewPipePair("a2")
	if err := fakeA.Push(server2); err != nil {
		t.Fatalf("push a2: %v", err)
	}
	writeFrame(t, host2, map[string]any{"v": 1, "t": "hello",
		"body": map[string]any{"uin": 30003, "nickname": "a2"}})
	writeFrame(t, host2, map[string]any{"v": 1, "t": "event",
		"body": map[string]any{"kind": "friend_message", "sender": map[string]any{"uin": 40004, "nick": "x"},
			"peer": map[string]any{"uin": 40004}, "seq": 3,
			"elements": []any{map[string]any{"type": "text", "text": "only-a"}}}})

	got := readMessageEvent(t, connA)
	if got["post_type"] != "message" || got["message_type"] != "private" {
		t.Fatalf("unexpected event on a: %v", got)
	}

	connB := dialWS(t, portsB[1])
	defer connB.Close()
	for {
		_ = connB.SetReadDeadline(time.Now().Add(700 * time.Millisecond))
		_, raw, err := connB.ReadMessage()
		if err != nil {
			break
		}
		var msg map[string]any
		_ = json.Unmarshal(raw, &msg)
		if msg["post_type"] == "message" {
			t.Fatalf("instance b must not receive instance a events: %v", msg)
		}
	}
}

func mustFake(t *testing.T, m *Manager, id string) *session.Fake {
	t.Helper()
	ep, ok := m.DebugEndpoint(id)
	if !ok {
		t.Fatalf("no endpoint for %s", id)
	}
	fake, ok := ep.(*session.Fake)
	if !ok {
		t.Fatalf("endpoint %T is not fake", ep)
	}
	return fake
}

func TestPortConflictReportsDown(t *testing.T) {
	m, ctx := newManager(t)
	dir := testRoot(t)
	blocker, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer blocker.Close()
	busy := blocker.Addr().(*net.TCPAddr).Port
	wsPort := freePort(t)
	cfg := testConfig("a", busy, wsPort, filepath.Join(dir, "a.db"))
	if errs := m.Load(ctx, []Config{cfg}); len(errs) > 0 {
		t.Fatalf("load: %v", errs)
	}
	views := m.Instances()
	if len(views) != 1 {
		t.Fatalf("want 1 instance, got %d", len(views))
	}
	var httpStatus string
	for _, a := range views[0].Adapters {
		if a.Kind == "http" {
			httpStatus = a.Status
		}
	}
	if httpStatus != "down" {
		t.Fatalf("http adapter should be down, got %q (%v)", httpStatus, views[0].Adapters)
	}
}

func TestSoak(t *testing.T) {
	m, ctx := newManager(t)
	dir := testRoot(t)
	httpPort, wsPort := freePort(t), freePort(t)
	if errs := m.Load(ctx, []Config{testConfig("a", httpPort, wsPort, filepath.Join(dir, "a.db"))}); len(errs) > 0 {
		t.Fatalf("load: %v", errs)
	}
	fake := mustFake(t, m, "a")
	host, server := session.NewPipePair("soak")
	if err := fake.Push(server); err != nil {
		t.Fatalf("push: %v", err)
	}
	writeFrame(t, host, map[string]any{"v": 1, "t": "hello", "body": map[string]any{"uin": 10001}})
	waitFor(t, "online", func() bool { return m.Instances()[0].Online })

	conn := dialWS(t, wsPort)
	defer conn.Close()
	readJSON(t, conn)

	const n = 300
	for i := 0; i < n; i++ {
		writeFrame(t, host, map[string]any{"v": 1, "t": "event",
			"body": map[string]any{"kind": "group_message",
				"group":  map[string]any{"id": 20001},
				"sender": map[string]any{"uin": 10002, "nick": "s"},
				"seq":    i + 1,
				"elements": []any{map[string]any{"type": "text", "text": fmt.Sprintf("n%d", i)}}}})
	}
	seen := 0
	for seen < n {
		msg := readJSON(t, conn)
		if msg["post_type"] == "message" {
			seen++
		}
	}
	if seen != n {
		t.Fatalf("received %d/%d", seen, n)
	}
}
