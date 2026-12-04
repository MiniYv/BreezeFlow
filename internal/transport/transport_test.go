package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"obrt/internal/model"
	"obrt/internal/onebot"
)

type stubHost struct{ healthy bool }

func (s *stubHost) Send(context.Context, model.SendRequest) (model.SendResult, error) {
	return model.SendResult{MessageID: 7, Seq: 1}, nil
}

func (s *stubHost) Delete(context.Context, model.DeleteRequest) error { return nil }
func (s *stubHost) Poke(context.Context, model.PokeRequest) error     { return nil }
func (s *stubHost) Like(context.Context, model.LikeRequest) (model.LikeResult, error) {
	return model.LikeResult{Succ: 1}, nil
}
func (s *stubHost) ReplyTarget(id int32) (int64, bool) { return 0, false }

func (s *stubHost) Friends(context.Context) ([]model.Friend, error) {
	return []model.Friend{{UIN: 10002, Nickname: "bob"}}, nil
}

func (s *stubHost) Groups(context.Context, bool) ([]model.Group, error) {
	return []model.Group{{Code: 30001, Name: "group"}}, nil
}

func (s *stubHost) GroupMembers(context.Context, int64, bool) ([]model.GroupMember, error) {
	return []model.GroupMember{{UIN: 10002, Nickname: "bob"}}, nil
}

func (s *stubHost) GroupMember(context.Context, int64, int64, bool) (model.GroupMember, error) {
	return model.GroupMember{UIN: 10002, Nickname: "bob"}, nil
}

func (s *stubHost) SetMemberCard(context.Context, int64, int64, string) error { return nil }

func (s *stubHost) UserNick(context.Context, int64) (string, error) { return "", nil }

func (s *stubHost) History(context.Context, int64, int) ([]model.Event, error) {
	return nil, nil
}
func (s *stubHost) HistoryPrivate(context.Context, int64, int) ([]model.Event, error) {
	return nil, nil
}
func (s *stubHost) InjectEvent(ev model.Event) {}
func (s *stubHost) HasAction(string) bool      { return true }

// Group admin calls are unused by the transport tests; the methods only make
// stubHost satisfy onebot.Host.
func (s *stubHost) KickMember(context.Context, int64, int64, bool) error { return nil }
func (s *stubHost) BanMember(context.Context, int64, int64, int32) error { return nil }
func (s *stubHost) WholeBan(context.Context, int64, bool) error          { return nil }
func (s *stubHost) RenameGroup(context.Context, int64, string) error     { return nil }
func (s *stubHost) SetGroupAdmin(context.Context, int64, int64, bool) error {
	return nil
}
func (s *stubHost) LeaveGroup(context.Context, int64, bool) error { return nil }
func (s *stubHost) HandleGroupRequest(context.Context, string, bool, string) error {
	return nil
}

func (s *stubHost) Healthy() bool    { return s.healthy }
func (s *stubHost) Describe() string { return "stub" }

func newEngine() *onebot.Engine {
	e := onebot.New(onebot.Config{InstanceID: "t", MessageFormat: "array", AppVersion: "test"},
		&stubHost{healthy: true}, nil, nil)
	e.Start()
	e.SetLogin(10001, "tester")
	e.SetOnline(true)
	return e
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

func post(t *testing.T, url, token string, body []byte) (int, map[string]any) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func TestHTTPServerContract(t *testing.T) {
	eng := newEngine()
	defer eng.Stop()
	port := freePort(t)
	srv := NewHTTP(HTTPConfig{Host: "127.0.0.1", Port: port, Path: "/", AccessToken: "tok", MaxBody: 128}, eng, nil)
	if err := srv.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer srv.Stop(context.Background())
	base := fmt.Sprintf("http://127.0.0.1:%d/", port)
	waitListening(t, port)

	code, _ := post(t, base, "wrong", []byte(`{"action":"get_status"}`))
	if code != http.StatusUnauthorized {
		t.Fatalf("bad token must be 401, got %d", code)
	}

	code, out := post(t, base, "tok", []byte(`{"action":"get_status","echo":"e1"}`))
	if code != http.StatusOK || out["retcode"].(float64) != 0 {
		t.Fatalf("get_status: %d %+v", code, out)
	}
	if out["echo"] != "e1" {
		t.Fatalf("echo not mirrored: %+v", out)
	}

	_, out = post(t, base, "tok", []byte(`{"action":"nope"}`))
	if out["retcode"].(float64) != 1404 {
		t.Fatalf("unknown action must be 1404: %+v", out)
	}

	_, out = post(t, base, "tok", []byte(`not-json`))
	if out["retcode"].(float64) != 1400 {
		t.Fatalf("bad json must be 1400: %+v", out)
	}

	_, out = post(t, base, "tok", []byte(`{"action":"send_group_msg","params":{"group_id":1,"message":"`+strings.Repeat("x", 80)+`"}}`))
	if out["retcode"].(float64) != 1400 {
		t.Fatalf("oversized body must be 1400: %+v", out)
	}

	req, _ := http.NewRequest(http.MethodPut, base, nil)
	req.Header.Set("Authorization", "Bearer tok")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("put: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("PUT must be 405, got %d", resp.StatusCode)
	}

	if pathMatches("/other", "/onebot") {
		t.Fatal("pathMatches must reject a different path")
	}
	if !pathMatches("/onebot/", "/onebot") {
		t.Fatal("pathMatches must accept the configured path with trailing slash")
	}
	if !pathMatches("/anything", "/") {
		t.Fatal("root path must match every request")
	}

	req, _ = http.NewRequest(http.MethodGet, base+"?action=get_status&access_token=tok", nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("query action: %v", err)
	}
	defer resp.Body.Close()
	var q map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&q)
	if q["retcode"].(float64) != 0 {
		t.Fatalf("query action failed: %+v", q)
	}
}

func waitListening(t *testing.T, port int) {
	t.Helper()
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	for i := 0; i < 100; i++ {
		c, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if err == nil {
			c.Close()
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("port %d never listened", port)
}

func TestWSServerRejectsBrowserOriginWithoutToken(t *testing.T) {
	eng := newEngine()
	defer eng.Stop()
	port := freePort(t)
	srv := NewWS(WSConfig{Host: "127.0.0.1", Port: port, Path: "/", Role: "Universal"}, eng, nil)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer srv.Stop(context.Background())
	waitListening(t, port)
	header := http.Header{"Origin": []string{"https://evil.example"}}
	if _, _, err := websocket.DefaultDialer.Dial(fmt.Sprintf("ws://127.0.0.1:%d/", port), header); err == nil {
		t.Fatal("browser origin without token must fail")
	}
}

func TestWSServerContract(t *testing.T) {
	eng := newEngine()
	defer eng.Stop()
	port := freePort(t)
	srv := NewWS(WSConfig{Host: "127.0.0.1", Port: port, Path: "/", AccessToken: "tok", Role: "Universal"}, eng, nil)
	if err := srv.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer srv.Stop(context.Background())
	waitListening(t, port)

	url := fmt.Sprintf("ws://127.0.0.1:%d/", port)
	if _, _, err := websocket.DefaultDialer.Dial(url, nil); err == nil {
		t.Fatal("dial without token must fail")
	}

	header := http.Header{"Authorization": []string{"Bearer tok"}}
	conn, _, err := websocket.DefaultDialer.Dial(url, header)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	var first map[string]any
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if err := conn.ReadJSON(&first); err != nil {
		t.Fatalf("read connect: %v", err)
	}
	if first["meta_event_type"] != "lifecycle" || first["sub_type"] != "connect" {
		t.Fatalf("first frame: %+v", first)
	}

	if err := conn.WriteJSON(map[string]any{"action": "get_login_info", "echo": "x"}); err != nil {
		t.Fatalf("write: %v", err)
	}
	var res map[string]any
	for {
		if err := conn.ReadJSON(&res); err != nil {
			t.Fatalf("read res: %v", err)
		}
		if res["retcode"] != nil {
			break
		}
	}
	if res["retcode"].(float64) != 0 || res["echo"] != "x" {
		t.Fatalf("login info: %+v", res)
	}

	if err := conn.WriteJSON(map[string]any{"action": "no_such"}); err != nil {
		t.Fatalf("write unknown: %v", err)
	}
	for {
		if err := conn.ReadJSON(&res); err != nil {
			t.Fatalf("read unknown: %v", err)
		}
		if res["retcode"] != nil {
			break
		}
	}
	if res["retcode"].(float64) != 1404 {
		t.Fatalf("unknown action: %+v", res)
	}

	if err := conn.WriteMessage(websocket.TextMessage, []byte(`[1,2,3]`)); err != nil {
		t.Fatalf("write array: %v", err)
	}
	for {
		if err := conn.ReadJSON(&res); err != nil {
			t.Fatalf("read array: %v", err)
		}
		if res["retcode"] != nil {
			break
		}
	}
	if res["retcode"].(float64) != 1400 {
		t.Fatalf("array frame must be 1400: %+v", res)
	}
}

func TestWSEventOnlyRejectsActions(t *testing.T) {
	eng := newEngine()
	defer eng.Stop()
	port := freePort(t)
	srv := NewWS(WSConfig{Host: "127.0.0.1", Port: port, Path: "/", Role: "Event"}, eng, nil)
	if err := srv.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer srv.Stop(context.Background())
	waitListening(t, port)

	conn, _, err := websocket.DefaultDialer.Dial(fmt.Sprintf("ws://127.0.0.1:%d/", port), nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	var first map[string]any
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_ = conn.ReadJSON(&first)

	if err := conn.WriteJSON(map[string]any{"action": "get_status"}); err != nil {
		t.Fatalf("write: %v", err)
	}
	var res map[string]any
	_ = conn.ReadJSON(&res)
	if res["retcode"].(float64) != 1400 {
		t.Fatalf("event-only must reject actions: %+v", res)
	}
}

func TestPathRoleResolution(t *testing.T) {
	cfg := WSConfig{Path: "/", Role: "Universal"}
	cases := map[string]string{"/": "Universal", "/api": "Api", "/event": "Event", "/universal": "Universal"}
	for path, want := range cases {
		got, ok := resolveRole(path, cfg)
		if !ok || got != want {
			t.Fatalf("resolveRole(%q)=%q,%v want %q", path, got, ok, want)
		}
	}
	if _, ok := resolveRole("/nope", cfg); ok {
		t.Fatal("unknown path must be rejected")
	}
}

func TestHTTPPathStyleAction(t *testing.T) {
	eng := newEngine()
	defer eng.Stop()
	port := freePort(t)
	srv := NewHTTP(HTTPConfig{Host: "127.0.0.1", Port: port, Path: "/", AccessToken: "tok", MaxBody: 1024}, eng, nil)
	if err := srv.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer srv.Stop(context.Background())
	waitListening(t, port)
	// POST /get_version_info with an empty body is the path form some clients use.
	code, out := post(t, fmt.Sprintf("http://127.0.0.1:%d/get_version_info", port), "tok", []byte("{}"))
	if code != http.StatusOK || out["retcode"].(float64) != 0 {
		t.Fatalf("path action failed: code=%d out=%+v", code, out)
	}
	data, _ := out["data"].(map[string]any)
	if data["app_name"] != "BreezeFlow" {
		t.Fatalf("payload: %+v", data)
	}
}
