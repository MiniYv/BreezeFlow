package manager

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"obrt/internal/model"
	"obrt/internal/obs"
	"obrt/internal/session"
)

func testRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot resolve caller")
	}
	root := filepath.Join(filepath.Dir(file), "..", "..")
	base := filepath.Join(root, ".build", "test")
	if err := os.MkdirAll(base, 0o755); err != nil {
		t.Fatalf("mkdir test base: %v", err)
	}
	dir, err := os.MkdirTemp(base, "case-")
	if err != nil {
		t.Fatalf("mkdir case: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func frame(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal frame: %v", err)
	}
	return raw
}

func writeFrame(t *testing.T, c session.Conn, v any) {
	t.Helper()
	if err := c.WriteFrame(frame(t, v)); err != nil {
		t.Fatalf("write frame: %v", err)
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", what)
}

func testConfig(id string, httpPort, wsPort int, storePath string) Config {
	return Config{
		ID: id, Enabled: true,
		Source: SourceConfig{Kind: "fake"},
		HTTP:   HTTPConfig{Enabled: true, Host: "127.0.0.1", Port: httpPort, Path: "/", MaxBody: 1 << 20},
		WS:     WSConfig{Enabled: true, Host: "127.0.0.1", Port: wsPort, Path: "/", Role: "Universal"},
		MessageFormat: "array", StorePath: storePath, AppVersion: "test",
	}
}

func newManager(t *testing.T) (*Manager, context.Context) {
	t.Helper()
	log := obs.New(obs.Warn, 200, io.Discard)
	m := New(log, testRoot(t), "test")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancel()
		m.StopAll(context.Background())
	})
	return m, ctx
}

func dialWS(t *testing.T, port int) *websocket.Conn {
	t.Helper()
	url := fmt.Sprintf("ws://127.0.0.1:%d/", port)
	var conn *websocket.Conn
	var err error
	for i := 0; i < 100; i++ {
		conn, _, err = websocket.DefaultDialer.Dial(url, nil)
		if err == nil {
			return conn
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("dial ws %s: %v", url, err)
	return nil
}

func readJSON(t *testing.T, conn *websocket.Conn) map[string]any {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, raw, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("ws read: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("ws decode: %v", err)
	}
	return out
}

func callAction(t *testing.T, conn *websocket.Conn, action string, params map[string]any) map[string]any {
	t.Helper()
	req := map[string]any{"action": action, "params": params, "echo": action}
	if err := conn.WriteJSON(req); err != nil {
		t.Fatalf("ws write action: %v", err)
	}
	for {
		msg := readJSON(t, conn)
		if msg["post_type"] != nil {
			continue
		}
		return msg
	}
}

func readMessageEvent(t *testing.T, conn *websocket.Conn) map[string]any {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		_ = conn.SetReadDeadline(deadline)
		_, raw, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("ws read: %v", err)
		}
		var msg map[string]any
		if err := json.Unmarshal(raw, &msg); err != nil {
			t.Fatalf("ws decode: %v", err)
		}
		if msg["post_type"] == "message" {
			return msg
		}
	}
	t.Fatal("no message event received")
	return nil
}


func TestUISenderTextExtraction(t *testing.T) {
	text := elementsText([]model.Element{
		{Type: model.ElemText, Text: "hello "},
		{Type: model.ElemFace, FaceID: 5},
		{Type: model.ElemText, Text: "world"},
	})
	if text != "hello world" {
		t.Errorf("text=%q", text)
	}
}

func TestUISenderRejectsEmpty(t *testing.T) {
	u := newUISender("no-such-file.ps1")
	_, err := u.Send(context.Background(), model.SendRequest{PeerID: 1, Elements: []model.Element{}})
	if err == nil || !strings.Contains(err.Error(), "empty") {
		t.Errorf("err=%v", err)
	}
}
