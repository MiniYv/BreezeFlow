package transport

import (
	"context"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"obrt/internal/model"
)

type idleBackend struct{}

func (idleBackend) ExecuteJSON(context.Context, []byte) model.ActionResult { return model.OK(nil) }
func (idleBackend) ExecuteV12JSON(context.Context, []byte) []byte          { return nil }
func (idleBackend) Subscribe(int) (<-chan []byte, func())                  { return make(chan []byte), func() {} }
func (b idleBackend) SubscribeFormat(n int, _ string) (<-chan []byte, func()) {
	return b.Subscribe(n)
}
func (b idleBackend) SubscribeStyle(n int, _, _ string) (<-chan []byte, func()) {
	return b.Subscribe(n)
}
func (idleBackend) LifecycleFrame(string, string) []byte { return nil }
func (idleBackend) SelfID() int64                        { return 1 }
func (idleBackend) StatusTuple() (bool, bool, int64)     { return true, true, 1 }

func TestWSClientStopClosesIdleSocket(t *testing.T) {
	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	accepted := make(chan *websocket.Conn, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		accepted <- conn
		_, _, _ = conn.ReadMessage()
		_ = conn.Close()
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	client := NewWSClient(WSClientConfig{Target: "ws://" + ln.Addr().String(), Role: "Api"}, idleBackend{}, nil)
	if err := client.Start(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-accepted:
	case <-time.After(2 * time.Second):
		t.Fatal("client did not connect")
	}
	if err := client.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		client.connMu.Lock()
		connected := client.conn != nil
		client.connMu.Unlock()
		if !connected {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("Stop left the websocket connection open")
}
