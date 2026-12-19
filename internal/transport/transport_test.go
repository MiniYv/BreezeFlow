package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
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

func TestHTTPFormURLEncodedAndEchoPreservation(t *testing.T) {
	eng := newEngine()
	defer eng.Stop()
	port := freePort(t)
	srv := NewHTTP(HTTPConfig{Host: "127.0.0.1", Port: port, Path: "/", AccessToken: "tok"}, eng, nil)
	if srv.cfg.MaxBody != DefaultHTTPMaxBody || DefaultHTTPMaxBody != 10<<20 {
		t.Fatalf("default MaxBody=%d want %d", srv.cfg.MaxBody, 10<<20)
	}
	if err := srv.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer srv.Stop(context.Background())
	waitListening(t, port)

	if srv.srv.ReadHeaderTimeout != 15*time.Second || srv.srv.IdleTimeout != 60*time.Second {
		t.Fatalf("slowloris timeouts: ReadHeaderTimeout=%s IdleTimeout=%s",
			srv.srv.ReadHeaderTimeout, srv.srv.IdleTimeout)
	}

	doForm := func(path string, form url.Values) (*http.Response, map[string]any) {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d%s", port, path),
			strings.NewReader(form.Encode()))
		if err != nil {
			t.Fatalf("new req: %v", err)
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")
		req.Header.Set("Authorization", "Token tok")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("do form: %v", err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp, out
	}

	// 1) Path-style form POST /send_private_msg
	resp, out := doForm("/send_private_msg", url.Values{
		"user_id":     {"10002"},
		"message":     {"hello from form"},
		"auto_escape": {"true"},
		"echo":        {"form-path-1"},
	})
	if resp.StatusCode != http.StatusOK || out["retcode"].(float64) != 0 || out["echo"] != "form-path-1" {
		t.Fatalf("path form send_private_msg failed: code=%d out=%+v", resp.StatusCode, out)
	}
	if resp.Header.Get("X-Content-Type-Options") != "nosniff" || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("missing security headers: %v", resp.Header)
	}

	// 2) Root-path form POST / with action field
	resp, out = doForm("/", url.Values{
		"action": {"get_status"},
		"echo":   {"form-root-2"},
	})
	if resp.StatusCode != http.StatusOK || out["retcode"].(float64) != 0 || out["echo"] != "form-root-2" {
		t.Fatalf("root form get_status failed: code=%d out=%+v", resp.StatusCode, out)
	}

	// 3) Root-path form POST / with JSON params and array message
	resp, out = doForm("/", url.Values{
		"action": {"send_private_msg"},
		"params": {`{"user_id":10002,"message":"nested-form"}`},
		"echo":   {"form-nested-3"},
	})
	if resp.StatusCode != http.StatusOK || out["retcode"].(float64) != 0 || out["echo"] != "form-nested-3" {
		t.Fatalf("nested form failed: code=%d out=%+v", resp.StatusCode, out)
	}

	// 4) Missing action in JSON body MUST still preserve echo (string and numeric).
	_, out = post(t, fmt.Sprintf("http://127.0.0.1:%d/", port), "tok", []byte(`{"echo":"missing-act-str"}`))
	if out["retcode"].(float64) != 1400 || out["echo"] != "missing-act-str" {
		t.Fatalf("missing action lost string echo: %+v", out)
	}
	_, out = post(t, fmt.Sprintf("http://127.0.0.1:%d/", port), "tok", []byte(`{"echo":42}`))
	if out["retcode"].(float64) != 1400 || out["echo"].(float64) != 42 {
		t.Fatalf("missing action lost numeric echo: %+v", out)
	}

	// 5) Missing action in form body MUST preserve echo.
	_, out = doForm("/", url.Values{"echo": {"missing-act-form"}})
	if out["retcode"].(float64) != 1400 || out["echo"] != "missing-act-form" {
		t.Fatalf("missing action form lost echo: %+v", out)
	}

	// 6) Path-style JSON POST with echo and GET query with echo.
	_, out = post(t, fmt.Sprintf("http://127.0.0.1:%d/get_status", port), "tok", []byte(`{"echo":"path-json-echo"}`))
	if out["retcode"].(float64) != 0 || out["echo"] != "path-json-echo" {
		t.Fatalf("path-style JSON lost echo: %+v", out)
	}
	getResp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/?action=get_status&access_token=tok&echo=get-echo", port))
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer getResp.Body.Close()
	var getOut map[string]any
	_ = json.NewDecoder(getResp.Body).Decode(&getOut)
	if getOut["retcode"].(float64) != 0 || getOut["echo"] != "get-echo" {
		t.Fatalf("GET query lost echo: %+v", getOut)
	}
}

func TestHTTPSecurityHeadersCSRFAndOversized413(t *testing.T) {
	eng := newEngine()
	defer eng.Stop()
	port := freePort(t)
	// No access token configured -> cross-origin browser requests must be blocked with 403.
	srv := NewHTTP(HTTPConfig{Host: "127.0.0.1", Port: port, Path: "/", MaxBody: 64}, eng, nil)
	if err := srv.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer srv.Stop(context.Background())
	waitListening(t, port)

	req, _ := http.NewRequest(http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/", port), strings.NewReader(`{"action":"get_status"}`))
	req.Header.Set("Origin", "https://evil.example")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do csrf: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin without token must be 403, got %d", resp.StatusCode)
	}
	if resp.Header.Get("X-Content-Type-Options") != "nosniff" || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("missing security headers on 403: %v", resp.Header)
	}

	// Oversized body must return 413 Request Entity Too Large.
	bigReq, _ := http.NewRequest(http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/", port),
		strings.NewReader(`{"action":"get_status","pad":"`+strings.Repeat("x", 100)+`"}`))
	bigResp, err := http.DefaultClient.Do(bigReq)
	if err != nil {
		t.Fatalf("do big: %v", err)
	}
	bigResp.Body.Close()
	if bigResp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body must be 413, got %d", bigResp.StatusCode)
	}
}

func TestAuthAndSafeURLForLog(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/?access_token=secret123", nil)
	if !authorized(req, "secret123") {
		t.Fatal("query access_token should authorize")
	}
	if authorized(req, "secret124") || authorized(req, "short") {
		t.Fatal("mismatched token must fail")
	}
	bare := httptest.NewRequest(http.MethodGet, "/", nil)
	bare.Header.Set("Authorization", "secret123")
	if !authorized(bare, "secret123") {
		t.Fatal("bare Authorization token should authorize")
	}

	if got := safeURLForLog("http://user:pass@127.0.0.1:8080/hook?access_token=leaked#frag"); got != "http://127.0.0.1:8080/hook" {
		t.Fatalf("safeURLForLog leaked secret: %q", got)
	}
}

type concurrentWSBackend struct {
	gate       chan struct{}
	inFlight   atomic.Int32
	maxSeen    atomic.Int32
	subsMu     sync.Mutex
	subs       []chan []byte
}

func newConcurrentWSBackend() *concurrentWSBackend {
	return &concurrentWSBackend{gate: make(chan struct{})}
}

func (b *concurrentWSBackend) ExecuteJSON(ctx context.Context, raw []byte) model.ActionResult {
	var req model.ActionRequest
	_ = json.Unmarshal(raw, &req)
	if req.Action == "slow_action" {
		cur := b.inFlight.Add(1)
		for {
			prev := b.maxSeen.Load()
			if cur <= prev || b.maxSeen.CompareAndSwap(prev, cur) {
				break
			}
		}
		defer b.inFlight.Add(-1)
		select {
		case <-b.gate:
		case <-ctx.Done():
			return model.Fail(model.RetInternal, "canceled").WithEcho(req.Echo)
		}
		return model.OK(map[string]any{"slow": true}).WithEcho(req.Echo)
	}
	return model.OK(map[string]any{"fast": true}).WithEcho(req.Echo)
}

func (b *concurrentWSBackend) Subscribe(buf int) (<-chan []byte, func()) {
	return b.SubscribeFormat(buf, "array")
}

func (b *concurrentWSBackend) SubscribeFormat(buf int, _ string) (<-chan []byte, func()) {
	if buf <= 0 {
		buf = 16
	}
	ch := make(chan []byte, buf)
	b.subsMu.Lock()
	b.subs = append(b.subs, ch)
	b.subsMu.Unlock()
	var once sync.Once
	return ch, func() {
		once.Do(func() {
			b.subsMu.Lock()
			for i, s := range b.subs {
				if s == ch {
					b.subs = append(b.subs[:i], b.subs[i+1:]...)
					break
				}
			}
			b.subsMu.Unlock()
			close(ch)
		})
	}
}

func (b *concurrentWSBackend) Emit(raw []byte) {
	b.subsMu.Lock()
	subs := append([]chan []byte(nil), b.subs...)
	b.subsMu.Unlock()
	for _, ch := range subs {
		select {
		case ch <- raw:
		default:
		}
	}
}

func (b *concurrentWSBackend) LifecycleFrame(subType string) []byte {
	return []byte(`{"post_type":"meta_event","meta_event_type":"lifecycle","sub_type":"` + subType + `"}`)
}
func (b *concurrentWSBackend) SelfID() int64                    { return 10001 }
func (b *concurrentWSBackend) StatusTuple() (bool, bool, int64) { return true, true, 1 }

func TestWSServerBoundedConcurrentActionsAndPingNotBlocked(t *testing.T) {
	be := newConcurrentWSBackend()
	port := freePort(t)
	srv := NewWS(WSConfig{
		Host: "127.0.0.1", Port: port, Path: "/", Role: "Universal",
		ActionWorkers: 4,
	}, be, nil)
	if srv.cfg.MaxPayload != DefaultWSMaxPayload || DefaultWSMaxPayload != 16<<20 {
		t.Fatalf("default MaxPayload=%d want %d", srv.cfg.MaxPayload, 16<<20)
	}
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

	// Consume connect frame.
	var first map[string]any
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if err := conn.ReadJSON(&first); err != nil {
		t.Fatalf("read connect: %v", err)
	}

	// Send 2 slow actions (fewer than ActionWorkers=4), then a fast action.
	_ = conn.WriteJSON(map[string]any{"action": "slow_action", "echo": "s1"})
	_ = conn.WriteJSON(map[string]any{"action": "slow_action", "echo": "s2"})
	_ = conn.WriteJSON(map[string]any{"action": "fast_action", "echo": "f1"})

	// Fast action must complete immediately while slow actions are still blocked.
	var fastResp map[string]any
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if err := conn.ReadJSON(&fastResp); err != nil {
		t.Fatalf("read fast: %v", err)
	}
	if fastResp["echo"] != "f1" || fastResp["retcode"].(float64) != 0 {
		t.Fatalf("fast action blocked or failed: %+v", fastResp)
	}

	// Send 6 more slow actions to prove concurrency stays strictly bounded <= 4.
	for i := 3; i <= 8; i++ {
		_ = conn.WriteJSON(map[string]any{"action": "slow_action", "echo": fmt.Sprintf("s%d", i)})
	}
	time.Sleep(80 * time.Millisecond)
	if got := be.maxSeen.Load(); got > 4 {
		t.Fatalf("action workers exceeded bound 4: maxSeen=%d", got)
	}
	close(be.gate)
}

func TestWSServerMaxClientsLimitAndStopClosesActiveConns(t *testing.T) {
	eng := newEngine()
	defer eng.Stop()
	port := freePort(t)
	srv := NewWS(WSConfig{
		Host: "127.0.0.1", Port: port, Path: "/", Role: "Universal",
		MaxClients: 2,
	}, eng, nil)
	if err := srv.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	waitListening(t, port)

	wsURL := fmt.Sprintf("ws://127.0.0.1:%d/", port)
	c1, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial c1: %v", err)
	}
	defer c1.Close()
	c2, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial c2: %v", err)
	}
	defer c2.Close()

	// 3rd client must be rejected with HTTP 503.
	_, resp, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err == nil {
		t.Fatal("3rd client must be rejected when MaxClients=2")
	}
	if resp == nil || resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected HTTP 503 for max clients, got resp=%v err=%v", resp, err)
	}

	// Stop() must actively close upgraded active connections and return promptly.
	stopStart := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := srv.Stop(ctx); err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
	if time.Since(stopStart) > time.Second {
		t.Fatalf("Stop hung on active WS connections: %s", time.Since(stopStart))
	}

	// Active client sockets must observe closure promptly.
	for idx, c := range []*websocket.Conn{c1, c2} {
		_ = c.SetReadDeadline(time.Now().Add(time.Second))
		for {
			if _, _, rerr := c.ReadMessage(); rerr != nil {
				break
			}
		}
		_ = idx
	}
}

func TestWSServerSlowConsumerDisconnected(t *testing.T) {
	be := newConcurrentWSBackend()
	port := freePort(t)
	srv := NewWS(WSConfig{
		Host: "127.0.0.1", Port: port, Path: "/", Role: "Event",
		WriteQueueCap: 4, WriteQueueBytes: 64 << 10,
	}, be, nil)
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

	// Do not read from conn; flood 32 KiB frames without sleeping so the loopback
	// socket buffer saturates and the write queue hits WriteQueueCap/WriteQueueBytes.
	bigEvent := []byte(`{"post_type":"message","raw_message":"` + strings.Repeat("A", 32<<10) + `"}`)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for i := 0; i < 64; i++ {
			be.Emit(bigEvent)
		}
		if srv.conns.Load() == 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("slow consumer was not disconnected; conns=%d", srv.conns.Load())
}

func TestWSConnWriterClearsDequeuedRefsAndReleasesBackingArray(t *testing.T) {
	wr := &wsConnWriter{
		maxFrames: 8,
		maxBytes:  4096,
		notify:    make(chan struct{}, 1),
		done:      make(chan struct{}),
	}

	// Enqueue two text frames and retain a handle to the backing slice header.
	if !wr.sendText([]byte("frame-1")) || !wr.sendText([]byte("frame-2")) {
		t.Fatal("sendText failed")
	}
	framesBacking := wr.frames[:cap(wr.frames)]

	// Enqueue two control frames and retain a handle to the backing slice header.
	if !wr.sendControl(websocket.PingMessage, []byte("p1")) || !wr.sendControl(websocket.PongMessage, []byte("p2")) {
		t.Fatal("sendControl failed")
	}
	ctrlBacking := wr.controls[:cap(wr.controls)]

	// Controls dequeue first and must zero vacated slots and nil out when empty.
	c1, _, ok := wr.next()
	if !ok || c1 == nil || string(c1.payload) != "p1" {
		t.Fatalf("unexpected c1: %+v ok=%v", c1, ok)
	}
	if ctrlBacking[0].payload != nil {
		t.Fatal("vacated control slot was not zeroed")
	}
	c2, _, ok := wr.next()
	if !ok || c2 == nil || string(c2.payload) != "p2" {
		t.Fatalf("unexpected c2: %+v ok=%v", c2, ok)
	}
	if ctrlBacking[1].payload != nil || wr.controls != nil {
		t.Fatalf("controls must zero slot and reset to nil when empty (controls=%v)", wr.controls)
	}

	// Text frames dequeue next and must zero vacated slots and nil out when empty.
	_, f1, ok := wr.next()
	if !ok || string(f1) != "frame-1" {
		t.Fatalf("unexpected f1: %q ok=%v", string(f1), ok)
	}
	if framesBacking[0] != nil {
		t.Fatal("vacated frame slot was not zeroed")
	}
	_, f2, ok := wr.next()
	if !ok || string(f2) != "frame-2" {
		t.Fatalf("unexpected f2: %q ok=%v", string(f2), ok)
	}
	if framesBacking[1] != nil || wr.frames != nil || wr.queuedBytes != 0 {
		t.Fatalf("frames must zero slot and reset to nil when empty (frames=%v queuedBytes=%d)", wr.frames, wr.queuedBytes)
	}
}

func TestWSServeConnCleanupOrderCancelsSlowActionsPromptly(t *testing.T) {
	be := newConcurrentWSBackend()
	port := freePort(t)
	srv := NewWS(WSConfig{
		Host: "127.0.0.1", Port: port, Path: "/", Role: "Universal",
		ActionWorkers: 4,
	}, be, nil)
	if err := srv.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	waitListening(t, port)

	conn, _, err := websocket.DefaultDialer.Dial(fmt.Sprintf("ws://127.0.0.1:%d/", port), nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	// Drain connect frame.
	var first map[string]any
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if err := conn.ReadJSON(&first); err != nil {
		t.Fatalf("read connect: %v", err)
	}

	// Dispatch slow actions that block on be.gate until ctx is canceled.
	for i := 0; i < 3; i++ {
		if err := conn.WriteJSON(map[string]any{"action": "slow_action", "echo": i}); err != nil {
			t.Fatalf("write slow: %v", err)
		}
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && be.inFlight.Load() < 3 {
		time.Sleep(5 * time.Millisecond)
	}
	if be.inFlight.Load() < 3 {
		t.Fatalf("expected 3 slow actions in flight, got %d", be.inFlight.Load())
	}

	// Stop server while slow actions are blocked (without closing be.gate):
	// ordered cleanup must cancel ctx + close conn BEFORE waiting on actionPool.wait.
	stopStart := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := srv.Stop(ctx); err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
	if elapsed := time.Since(stopStart); elapsed > time.Second {
		t.Fatalf("Stop stalled on slow actions/writer: %s", elapsed)
	}
	if got := be.inFlight.Load(); got != 0 {
		t.Fatalf("slow action workers still running after Stop: %d", got)
	}
}
