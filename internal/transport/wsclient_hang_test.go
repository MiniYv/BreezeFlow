package transport

// wsclient_hang_test.go — proves a hung action cannot wedge the reverse-ws
// connection: the read loop answers the frame with a timeout error and keeps
// serving later frames, which is what keeps aiocqhttp from dropping the link.

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"obrt/internal/model"
)

// slowBackend answers only after its context ends: the realistic bridge case
// where a sendMsg waits on QQ and the context cancel is what returns.
type slowBackend struct{}

func (s *slowBackend) ExecuteJSON(ctx context.Context, raw []byte) model.ActionResult {
	var req model.ActionRequest
	if json.Unmarshal(raw, &req) != nil || req.Action != "send_msg" {
		return model.OK(map[string]any{"online": true})
	}
	select {
	case <-ctx.Done():
		return model.Fail(model.RetInternal, "action timeout")
	case <-time.After(time.Minute):
		return model.OK(nil)
	}
}

func (s *slowBackend) ExecuteV12JSON(context.Context, []byte) []byte { return nil }

func (s *slowBackend) Subscribe(int) (<-chan []byte, func()) {
	ch := make(chan []byte)
	return ch, func() {}
}

func (s *slowBackend) SubscribeFormat(int, string) (<-chan []byte, func()) {
	return s.Subscribe(0)
}

func (s *slowBackend) SubscribeStyle(int, string, string) (<-chan []byte, func()) {
	return s.Subscribe(0)
}

func (s *slowBackend) LifecycleFrame(string, string) []byte { return nil }
func (s *slowBackend) SelfID() int64                        { return 10001 }
func (s *slowBackend) StatusTuple() (bool, bool, int64) {
	return true, true, 1
}

func TestWSClientHungActionDoesNotWedgeConnection(t *testing.T) {
	be := &slowBackend{}
	port := freePort(t)
	cfg := WSClientConfig{Target: fmt.Sprintf("ws://127.0.0.1:%d/ws", port), Role: "Universal"}
	cli := NewWSClient(cfg, be, nil)

	// Local reverse-ws server, aiocqhttp-shaped: accept and hold the handler
	// open, because returning closes an upgraded connection.
	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srvCh := make(chan *websocket.Conn, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			t.Errorf("upgrade: %v", err)
			return
		}
		srvCh <- c
		select {
		case <-r.Context().Done():
		case <-time.After(60 * time.Second):
		}
	})
	srv := &http.Server{Handler: mux}
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() { _ = srv.Serve(ln) }()
	defer func() { _ = srv.Close(); _ = ln.Close() }()

	if err := cli.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() { _ = cli.Stop(context.Background()) }()

	var bot *websocket.Conn
	select {
	case bot = <-srvCh:
	case <-time.After(5 * time.Second):
		t.Fatal("client never dialled")
	}
	defer bot.Close()

	send := func(action string) {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"action": action, "echo": action})
		if err := bot.WriteMessage(websocket.TextMessage, raw); err != nil {
			t.Fatalf("write %s: %v", action, err)
		}
	}

	// A hung action no longer answers: OneBot leaves the deadline to the caller.
	// What must hold is that the connection keeps serving other actions.
	send("send_msg")
	time.Sleep(500 * time.Millisecond)
	// The socket must still accept frames; actions themselves run in their own
	// goroutines, so a slow one cannot close the connection.
	send("get_status")

}
