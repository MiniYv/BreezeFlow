package transport

// v12_test.go -- the transport side of OneBot 12: a stricter HTTP shape, the
// connect event as the first websocket frame, and no role suffixes.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"obrt/internal/model"
)

func eventForTest() model.Event {
	return model.Event{
		Kind: model.KindGroupMessage, Time: time.Unix(1700000000, 0),
		SelfUIN: 10001, GroupID: 30001, UserID: 10002, PeerID: 30001, Seq: 4,
		Elements: []model.Element{{Type: model.ElemText, Text: "hi"}},
	}
}

func TestHTTPV12Contract(t *testing.T) {
	eng := newEngine()
	defer eng.Stop()
	port := freePort(t)
	srv := NewHTTP(HTTPConfig{Host: "127.0.0.1", Port: port, Path: "/", MaxBody: 1 << 20, Protocol: ProtocolV12}, eng, nil)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer srv.Stop(context.Background())
	waitListening(t, port)
	url := fmt.Sprintf("http://127.0.0.1:%d/", port)

	status, out := post(t, url, "", []byte(`{"action":"get_version","params":{},"echo":"e1"}`))
	if status != http.StatusOK || out["status"] != "ok" {
		t.Fatalf("post: %d %+v", status, out)
	}
	if out["echo"] != "e1" {
		t.Fatalf("echo: %+v", out)
	}
	data := out["data"].(map[string]any)
	if data["onebot_version"] != "12" {
		t.Fatalf("version: %+v", data)
	}

	// V12 allows a non-POST answer of 405, and a non-root path of 404.
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET should be 405, got %d", resp.StatusCode)
	}

	// A V11 path-style action is not a V12 endpoint.
	status, _ = post(t, url+"get_version", "", []byte(`{"action":"get_version","params":{}}`))
	if status != http.StatusNotFound {
		t.Fatalf("path-style action should be 404, got %d", status)
	}

	// MessagePack is optional in the standard; this implementation says so
	// explicitly instead of misparsing the body.
	req, _ := http.NewRequest(http.MethodPost, url, strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/msgpack")
	mp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	mp.Body.Close()
	if mp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("msgpack should be 415, got %d", mp.StatusCode)
	}
}

func TestHTTPV12Auth(t *testing.T) {
	eng := newEngine()
	defer eng.Stop()
	port := freePort(t)
	srv := NewHTTP(HTTPConfig{Host: "127.0.0.1", Port: port, Path: "/", AccessToken: "tok", MaxBody: 1 << 20, Protocol: ProtocolV12}, eng, nil)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer srv.Stop(context.Background())
	waitListening(t, port)
	url := fmt.Sprintf("http://127.0.0.1:%d/", port)

	if status, _ := post(t, url, "", []byte(`{"action":"get_version","params":{}}`)); status != http.StatusUnauthorized {
		t.Fatalf("missing token should be 401, got %d", status)
	}
	if status, out := post(t, url, "tok", []byte(`{"action":"get_version","params":{}}`)); status != http.StatusOK || out["status"] != "ok" {
		t.Fatalf("token should pass: %d %+v", status, out)
	}
}

func TestWSV12FirstFrameIsConnect(t *testing.T) {
	eng := newEngine()
	defer eng.Stop()
	port := freePort(t)
	srv := NewWS(WSConfig{Host: "127.0.0.1", Port: port, Path: "/", Role: "Universal", Protocol: ProtocolV12}, eng, nil)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer srv.Stop(context.Background())
	waitListening(t, port)

	conn, _, err := websocket.DefaultDialer.Dial(fmt.Sprintf("ws://127.0.0.1:%d/", port), nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))

	var first map[string]any
	if err := conn.ReadJSON(&first); err != nil {
		t.Fatalf("first frame: %v", err)
	}
	if first["type"] != "meta" || first["detail_type"] != "connect" {
		t.Fatalf("first frame must be meta.connect: %+v", first)
	}
	version, ok := first["version"].(map[string]any)
	if !ok || version["onebot_version"] != "12" {
		t.Fatalf("connect version: %+v", first)
	}
	if _, ok := first["self"]; ok {
		t.Fatalf("meta events should not carry self: %+v", first)
	}

	if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"action":"get_version","params":{},"echo":"w1"}`)); err != nil {
		t.Fatal(err)
	}
	var reply map[string]any
	if err := conn.ReadJSON(&reply); err != nil {
		t.Fatalf("action reply: %v", err)
	}
	if reply["status"] != "ok" || reply["echo"] != "w1" {
		t.Fatalf("ws action: %+v", reply)
	}
	if data, ok := reply["data"].(map[string]any); !ok || data["onebot_version"] != "12" {
		t.Fatalf("ws version: %+v", reply)
	}
}

func TestWSV12RejectsRoleSuffix(t *testing.T) {
	eng := newEngine()
	defer eng.Stop()
	port := freePort(t)
	srv := NewWS(WSConfig{Host: "127.0.0.1", Port: port, Path: "/", Role: "Universal", Protocol: ProtocolV12}, eng, nil)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer srv.Stop(context.Background())
	waitListening(t, port)

	if _, _, err := websocket.DefaultDialer.Dial(fmt.Sprintf("ws://127.0.0.1:%d/api", port), nil); err == nil {
		t.Fatal("V12 must not accept the V11 role suffix")
	}
}

// A V12 subscriber must not receive V11 events, and a V11 subscriber on the same
// runtime must keep its own shape.
func TestProtocolsCoexist(t *testing.T) {
	eng := newEngine()
	defer eng.Stop()

	ch11, cancel11 := eng.SubscribeStyle(8, ProtocolV11, "array")
	defer cancel11()
	ch12, cancel12 := eng.SubscribeStyle(8, ProtocolV12, "array")
	defer cancel12()

	eng.Event(eventForTest())

	select {
	case raw := <-ch11:
		var ev map[string]any
		if err := json.Unmarshal(raw, &ev); err != nil {
			t.Fatal(err)
		}
		if ev["post_type"] != "message" {
			t.Fatalf("V11 frame: %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("V11 subscriber got nothing")
	}

	select {
	case raw := <-ch12:
		var ev map[string]any
		if err := json.Unmarshal(raw, &ev); err != nil {
			t.Fatal(err)
		}
		if ev["type"] != "message" || ev["detail_type"] != "group" {
			t.Fatalf("V12 frame: %+v", ev)
		}
		if _, ok := ev["post_type"]; ok {
			t.Fatalf("V12 frame must not carry post_type: %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("V12 subscriber got nothing")
	}
}
