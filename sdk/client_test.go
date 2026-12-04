package sdk

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestHTTPGetStatusRoundTrip(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"status":"failed","retcode":1401}`))
			return
		}
		var req struct {
			Action string `json:"action"`
			Echo   any    `json:"echo"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch req.Action {
		case "get_status":
			_, _ = w.Write([]byte(`{"status":"ok","retcode":0,"data":{"online":true,"good":true,"time":12}}`))
		case "get_login_info":
			_, _ = w.Write([]byte(`{"status":"ok","retcode":0,"data":{"user_id":10001,"nickname":"tester"}}`))
		case "send_group_msg":
			_, _ = w.Write([]byte(`{"status":"ok","retcode":0,"data":{"message_id":-42}}`))
		default:
			_, _ = w.Write([]byte(`{"status":"failed","retcode":1404,"data":null,"wording":"unknown action"}`))
		}
	}))
	defer srv.Close()

	c, err := DialHTTP(HTTPOptions{BaseURL: srv.URL, AccessToken: "tok", Timeout: 2 * time.Second})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer c.Close()

	st, err := c.GetStatus()
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if !st.Online || !st.Good || st.Time != 12 {
		t.Fatalf("status payload: %+v", st)
	}

	login, err := c.GetLoginInfo()
	if err != nil || login.UserID != 10001 || login.Nickname != "tester" {
		t.Fatalf("login: %+v err=%v", login, err)
	}

	id, err := c.SendGroupMsg(20001, Text("hi"))
	if err != nil || id != -42 {
		t.Fatalf("send: %d err=%v", id, err)
	}

	if _, err := c.Call("nope", nil); err == nil {
		t.Fatal("unknown action must return APIError")
	} else if apiErr, ok := err.(*APIError); !ok || apiErr.Retcode != 1404 {
		t.Fatalf("wrong error type: %#v", err)
	}
}

func TestHTTPUnauthorized(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	c, err := DialHTTP(HTTPOptions{BaseURL: srv.URL, AccessToken: "bad"})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer c.Close()
	if _, err := c.GetStatus(); err == nil {
		t.Fatal("401 must surface as transport error")
	}
}

func TestWSEventsAndCalls(t *testing.T) {
	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.WriteJSON(map[string]any{
			"time": 1, "self_id": 10001, "post_type": "meta_event",
			"meta_event_type": "lifecycle", "sub_type": "connect",
		})
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var req struct {
				Action string `json:"action"`
				Echo   any    `json:"echo"`
			}
			_ = json.Unmarshal(raw, &req)
			_ = conn.WriteJSON(map[string]any{
				"status": "ok", "retcode": 0, "echo": req.Echo,
				"data": map[string]any{"online": true, "good": true, "time": 1},
			})
		}
	}))
	defer srv.Close()

	events := make(chan Event, 4)
	url := "ws" + srv.URL[len("http"):]
	c, err := DialWS(WSOptions{URL: url, OnEvent: func(e Event) { events <- e }})
	if err != nil {
		t.Fatalf("dial ws: %v", err)
	}
	defer c.Close()

	select {
	case e := <-events:
		if e.PostType() != "meta_event" || e.SelfID() != 10001 {
			t.Fatalf("event: %+v", e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no event received over ws")
	}

	st, err := c.GetStatus()
	if err != nil || !st.Online {
		t.Fatalf("ws status: %+v err=%v", st, err)
	}
}

func TestSegmentBuilders(t *testing.T) {
	msg := append(Text("a"), Text("b")...)
	if len(msg) != 2 {
		t.Fatalf("message: %+v", msg)
	}
	if msg[0]["type"] != "text" {
		t.Fatalf("segment type: %+v", msg[0])
	}
	if _, err := (&Client{}).SendMsg(Target{}, Text("x")); err == nil {
		t.Fatal("empty target must fail")
	}
}

func TestClosedClientRejectsCalls(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"ok","retcode":0,"data":{}}`))
	}))
	defer srv.Close()
	c, err := DialHTTP(HTTPOptions{BaseURL: srv.URL})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	_ = c.Close()
	if _, err := c.GetStatus(); err == nil {
		t.Fatal("closed client must reject calls")
	}
}
