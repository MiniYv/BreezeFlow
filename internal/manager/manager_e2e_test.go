package manager

import (
	"encoding/json"
	"path/filepath"
	"sync"
	"testing"
	"time"


	"obrt/internal/session"
	"obrt/internal/protocol/wire"
)

func TestEndToEnd(t *testing.T) {
	m, ctx := newManager(t)
	dir := testRoot(t)
	httpPort, wsPort := freePort(t), freePort(t)
	if errs := m.Load(ctx, []Config{testConfig("a", httpPort, wsPort, filepath.Join(dir, "a.db"))}); len(errs) > 0 {
		t.Fatalf("load: %v", errs)
	}

	ep, ok := m.DebugEndpoint("a")
	if !ok {
		t.Fatal("no endpoint")
	}
	fake, ok := ep.(*session.Fake)
	if !ok {
		t.Fatalf("unexpected endpoint %T", ep)
	}
	host, server := session.NewPipePair("e2e")
	if err := fake.Push(server); err != nil {
		t.Fatalf("push conn: %v", err)
	}

	writeFrame(t, host, map[string]any{
		"v": 1, "t": "hello", "ts": time.Now().UnixMilli(),
		"body": map[string]any{"uin": 10001, "nickname": "tester", "protocol": "wire/1"},
	})
	waitFor(t, "instance online", func() bool {
		v := m.Instances()
		return len(v) == 1 && v[0].Online
	})

	conn := dialWS(t, wsPort)
	defer conn.Close()
	first := readJSON(t, conn)
	if first["post_type"] != "meta_event" || first["meta_event_type"] != "lifecycle" {
		t.Fatalf("expected lifecycle first, got %v", first)
	}

	writeFrame(t, host, map[string]any{
		"v": 1, "t": "event", "ts": time.Now().UnixMilli(),
		"body": map[string]any{
			"kind": "group_message", "time": time.Now().UnixMilli(),
			"group": map[string]any{"id": 20001, "name": "g"},
			"sender": map[string]any{"uin": 10002, "nick": "alice", "card": "a", "role": "admin"},
			"seq": 7, "elements": []any{
				map[string]any{"type": "text", "text": "hello"},
				map[string]any{"type": "at", "uin": 10001},
			},
		},
	})

	ev := readJSON(t, conn)
	if ev["post_type"] != "message" || ev["message_type"] != "group" {
		t.Fatalf("unexpected event: %v", ev)
	}
	if ev["group_id"].(float64) != 20001 || ev["self_id"].(float64) != 10001 {
		t.Fatalf("bad ids: %v", ev)
	}
	segs, ok := ev["message"].([]any)
	if !ok || len(segs) != 2 {
		t.Fatalf("bad segments: %v", ev["message"])
	}

	status := callAction(t, conn, "get_status", map[string]any{})
	if status["status"] != "ok" || status["retcode"].(float64) != 0 {
		t.Fatalf("get_status failed: %v", status)
	}

	login := callAction(t, conn, "get_login_info", map[string]any{})
	data := login["data"].(map[string]any)
	if data["user_id"].(float64) != 10001 || data["nickname"] != "tester" {
		t.Fatalf("bad login info: %v", data)
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			raw, err := host.ReadFrame()
			if err != nil {
				return
			}
			var f wire.Frame
			if json.Unmarshal(raw, &f) != nil || f.T != "command" {
				continue
			}
			var body struct {
				Op string `json:"op"`
			}
			_ = json.Unmarshal(f.Body, &body)
			ack := map[string]any{"v": 1, "t": "ack", "id": f.ID,
				"body": map[string]any{"ok": true, "data": map[string]any{"messageId": 4242, "seq": 99}}}
			writeFrame(t, host, ack)
			_ = body
			return
		}
	}()

	sent := callAction(t, conn, "send_msg", map[string]any{
		"message_type": "group", "group_id": 20001,
		"message": []any{map[string]any{"type": "text", "data": map[string]any{"text": "pong"}}},
	})
	wg.Wait()
	if sent["status"] != "ok" {
		t.Fatalf("send_msg failed: %v", sent)
	}
	if id := sent["data"].(map[string]any)["message_id"].(float64); id != 4242 {
		t.Fatalf("unexpected message_id: %v", id)
	}

	get := callAction(t, conn, "get_msg", map[string]any{"message_id": ev["message_id"]})
	if get["status"] != "ok" {
		t.Fatalf("get_msg failed: %v", get)
	}
	payload := get["data"].(map[string]any)
	if payload["real_id"] == nil {
		t.Fatalf("missing real_id: %v", payload)
	}
}

