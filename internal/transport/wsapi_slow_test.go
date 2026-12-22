package transport

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"obrt/internal/model"
)

type slowWSBackend struct {
	delay time.Duration
}

func (s *slowWSBackend) ExecuteJSON(ctx context.Context, raw []byte) model.ActionResult {
	var req struct {
		Action string `json:"action"`
	}
	_ = json.Unmarshal(raw, &req)
	if req.Action == "slow" {
		select {
		case <-time.After(s.delay):
		case <-ctx.Done():
			return model.Fail(model.RetFailed, "canceled")
		}
	}
	return model.OK(map[string]any{"action": req.Action})
}

func (s *slowWSBackend) ExecuteV12JSON(context.Context, []byte) []byte { return nil }
func (s *slowWSBackend) Subscribe(int) (<-chan []byte, func())         { return make(chan []byte), func() {} }
func (s *slowWSBackend) SubscribeFormat(int, string) (<-chan []byte, func()) {
	return make(chan []byte), func() {}
}
func (s *slowWSBackend) SubscribeStyle(int, string, string) (<-chan []byte, func()) {
	return make(chan []byte), func() {}
}
func (s *slowWSBackend) LifecycleFrame(string, string) []byte { return nil }
func (s *slowWSBackend) SelfID() int64                        { return 1 }
func (s *slowWSBackend) StatusTuple() (bool, bool, int64)     { return true, true, 0 }

func TestWSSlowActionKeepsConnectionAlive(t *testing.T) {
	be := &slowWSBackend{delay: 500 * time.Millisecond}
	srv := NewWS(WSConfig{
		Host: "127.0.0.1", Port: freePort(t), Path: "/", Role: "Universal",
		MaxPayload: 1 << 20, ReadTimeout: 200 * time.Millisecond,
	}, be, nil)
	if err := srv.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer srv.Stop(context.Background())

	conn, _, err := websocket.DefaultDialer.Dial("ws://"+srv.Addr()+"/", nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"action":"slow"}`)); err != nil {
		t.Fatalf("write slow: %v", err)
	}
	stopPings := make(chan struct{})
	defer close(stopPings)
	go func() {
		ticker := time.NewTicker(50 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stopPings:
				return
			case <-ticker.C:
				_ = conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(time.Second))
			}
		}
	}()

	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, _, err := conn.ReadMessage(); err != nil {
		t.Fatalf("read slow reply: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"action":"fast"}`)); err != nil {
		t.Fatalf("write fast: %v", err)
	}
	if _, _, err := conn.ReadMessage(); err != nil {
		t.Fatalf("connection closed after slow action: %v", err)
	}
}
