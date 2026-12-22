package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

type wsTestFrame struct {
	Type string         `json:"type"`
	Seq  int64          `json:"seq"`
	Data map[string]any `json:"data"`
}

func wsURL(e *testEnv, path string) string {
	return "ws" + strings.TrimPrefix(e.http.URL, "http") + path
}

func dialWS(t *testing.T, url string) *websocket.Conn {
	t.Helper()
	conn, resp, err := websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		t.Fatalf("ws dial failed status=%d err=%v", status, err)
	}
	return conn
}

func readWSFrame(t *testing.T, conn *websocket.Conn, timeout time.Duration) (wsTestFrame, error) {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(timeout))
	_, data, err := conn.ReadMessage()
	if err != nil {
		return wsTestFrame{}, err
	}
	var f wsTestFrame
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatalf("invalid ws frame %s: %v", string(data), err)
	}
	return f, nil
}

func TestWebSocketAuthVisibilityResumeAndPing(t *testing.T) {
	e := newTestEnv(t, nil)
	aToken, _ := e.register("wsa")
	bToken, _ := e.register("wsb")
	base := wsURL(e, "/api/v1/community/ws")

	// Missing/invalid token rejected before upgrade.
	if _, resp, err := websocket.DefaultDialer.Dial(base, nil); err == nil {
		t.Fatal("ws without token must fail")
	} else if resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("ws without token status=%v err=%v", resp, err)
	}
	if _, resp, err := websocket.DefaultDialer.Dial(base+"?token=invalid", nil); err == nil {
		t.Fatal("ws with invalid token must fail")
	} else if resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("ws invalid token status=%v err=%v", resp, err)
	}

	bConn := dialWS(t, base+"?token="+bToken)
	defer bConn.Close()
	aConn := dialWS(t, base+"?token="+aToken)
	defer aConn.Close()

	public := e.createPost(aToken, "general", "ws public", "body", "public")
	publicID := public["id"].(string)
	frame, err := readWSFrame(t, bConn, 2*time.Second)
	if err != nil {
		t.Fatalf("read public post event: %v", err)
	}
	if frame.Type != "post.created" || frame.Seq <= 0 || frame.Data["id"] != publicID {
		t.Fatalf("unexpected frame %+v", frame)
	}
	// Author also receives its own public event.
	if af, err := readWSFrame(t, aConn, 2*time.Second); err != nil || af.Data["id"] != publicID {
		t.Fatalf("author frame=%+v err=%v", af, err)
	}

	// Private post must not reach other connections. A gorilla read timeout permanently
	// breaks a connection, so use a dedicated observer connection for the negative check.
	private := e.createPost(aToken, "general", "ws private", "secret", "private")
	privateID := private["id"].(string)
	leakConn := dialWS(t, base+"?token="+bToken)
	if f, err := readWSFrame(t, leakConn, 300*time.Millisecond); err == nil {
		_ = leakConn.Close()
		t.Fatalf("private event leaked to other user: %+v", f)
	}
	_ = leakConn.Close()
	// Author can receive the private event (drain it).
	if f, err := readWSFrame(t, aConn, 2*time.Second); err != nil || f.Data["id"] != privateID {
		t.Fatalf("author private frame=%+v err=%v", f, err)
	}
	// Ping/pong over JSON works on the healthy connection.
	if err := bConn.WriteJSON(map[string]any{"type": "ping"}); err != nil {
		t.Fatal(err)
	}
	_ = bConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, data, err := bConn.ReadMessage()
	if err != nil {
		t.Fatalf("pong read: %v", err)
	}
	var pong wsTestFrame
	_ = json.Unmarshal(data, &pong)
	if pong.Type != "pong" {
		t.Fatalf("expected pong, got %s", string(data))
	}
	// The healthy other-user connection has no queued private event: the next frame must be
	// the public post event below, not the private post.created.
	_ = data

	// New public events flow: post + reply + like.
	second := e.createPost(aToken, "general", "ws public 2", "body", "public")
	secondID := second["id"].(string)
	f2, err := readWSFrame(t, bConn, 2*time.Second)
	if err != nil || f2.Type != "post.created" || f2.Data["id"] != secondID {
		t.Fatalf("second post frame=%+v err=%v", f2, err)
	}
	status, out := e.doJSON("POST", "/api/v1/community/posts/"+secondID+"/replies", aToken, map[string]any{"content": "reply on ws"})
	assertStatus(t, status, 200, out)
	// B receives reply.created (A also gets its own).
	rf, err := readWSFrame(t, bConn, 2*time.Second)
	if err != nil || rf.Type != "reply.created" {
		t.Fatalf("reply frame=%+v err=%v", rf, err)
	}
	status, out = e.doJSON("POST", "/api/v1/community/posts/"+secondID+"/like", bToken, map[string]any{})
	assertStatus(t, status, 200, out)
	lf, err := readWSFrame(t, bConn, 2*time.Second)
	if err != nil || lf.Type != "post.liked" || lf.Data["postId"] != secondID {
		t.Fatalf("like frame=%+v err=%v", lf, err)
	}

	// Binary frames are accepted without dropping the connection, followed by ping/pong.
	if err := bConn.WriteMessage(websocket.BinaryMessage, []byte{0x01, 0x02, 0x03}); err != nil {
		t.Fatal(err)
	}
	if err := bConn.WriteJSON(map[string]any{"type": "ping"}); err != nil {
		t.Fatal(err)
	}
	_ = bConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, data, err = bConn.ReadMessage()
	if err != nil {
		t.Fatalf("pong after binary: %v", err)
	}
	_ = json.Unmarshal(data, &pong)
	if pong.Type != "pong" {
		t.Fatalf("expected pong after binary, got %s", string(data))
	}

	// Resume replays missed events to a fresh connection, excluding private ones.
	// Expected visible events before the third post: public post, second post, reply, like.
	_ = bConn.Close()
	bConn2 := dialWS(t, base+"?token="+bToken)
	defer bConn2.Close()
	if err := bConn2.WriteJSON(map[string]any{"type": "resume", "lastSeq": 0}); err != nil {
		t.Fatal(err)
	}
	var events []wsTestFrame
	for i := 0; i < 4; i++ {
		f, err := readWSFrame(t, bConn2, 2*time.Second)
		if err != nil {
			t.Fatalf("resume event %d: %v", i, err)
		}
		events = append(events, f)
	}
	var lastSeq int64
	for _, ev := range events {
		if ev.Seq <= lastSeq {
			t.Fatalf("resume seq not increasing: %d after %d", ev.Seq, lastSeq)
		}
		lastSeq = ev.Seq
		raw, _ := json.Marshal(ev.Data)
		if strings.Contains(string(raw), privateID) || strings.Contains(string(raw), "ws private") {
			t.Fatalf("private post leaked in resume: %s", raw)
		}
	}
	// Incremental resume only returns newer events.
	status, out = e.doJSON("POST", "/api/v1/community/posts", aToken, map[string]any{"channelId": "general", "title": "after resume", "contentMarkdown": "body"})
	assertStatus(t, status, 200, out)
	thirdID := out["post"].(map[string]any)["id"].(string)
	// drain live event on bConn2 first
	live, err := readWSFrame(t, bConn2, 2*time.Second)
	if err != nil || live.Data["id"] != thirdID {
		t.Fatalf("live after resume=%+v err=%v", live, err)
	}
	if err := bConn2.WriteJSON(map[string]any{"type": "resume", "lastSeq": lastSeq}); err != nil {
		t.Fatal(err)
	}
	resumed, err := readWSFrame(t, bConn2, 2*time.Second)
	if err != nil || resumed.Data["id"] != thirdID || resumed.Seq <= lastSeq {
		t.Fatalf("incremental resume=%+v err=%v", resumed, err)
	}

	// Subprotocol token auth.
	dialer := websocket.Dialer{Subprotocols: []string{"bf." + bToken}}
	protoConn, resp, err := dialer.Dial(base, nil)
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		t.Fatalf("subprotocol auth failed status=%d err=%v", status, err)
	}
	if protoConn.Subprotocol() != "bf."+bToken {
		t.Fatalf("subprotocol=%q", protoConn.Subprotocol())
	}
	_ = protoConn.Close()
}

func TestWebSocketOriginValidation(t *testing.T) {
	e := newTestEnv(t, nil)
	token, _ := e.register("wsorigin")
	base := wsURL(e, "/api/v1/community/ws?token="+token)

	// Cross-origin browser connection is rejected.
	h := http.Header{}
	h.Set("Origin", "http://evil.example")
	_, resp, err := websocket.DefaultDialer.Dial(base, h)
	if err == nil {
		t.Fatal("cross-origin websocket must fail")
	}
	if resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin status=%v err=%v", resp, err)
	}

	// Same-origin connection succeeds.
	h2 := http.Header{}
	h2.Set("Origin", e.http.URL)
	conn, _, err := websocket.DefaultDialer.Dial(base, h2)
	if err != nil {
		t.Fatalf("same-origin ws failed: %v", err)
	}
	_ = conn.Close()
}
