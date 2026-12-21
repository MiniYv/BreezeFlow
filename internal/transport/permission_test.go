package transport

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"obrt/internal/manager/permission"
	"obrt/internal/model"
	"obrt/internal/obs"
	"obrt/internal/onebot"
)

func newTransportPermService(t *testing.T, wait time.Duration) *permission.Service {
	t.Helper()
	log := obs.New(obs.Debug, 2000, io.Discard)
	svc, err := permission.NewService(permission.Options{Log: log, Wait: wait})
	if err != nil {
		t.Fatalf("new permission service: %v", err)
	}
	return svc
}

func permGroupUpdateT(t *testing.T, svc *permission.Service, id string, mutate func(g *model.PermissionGroup)) {
	t.Helper()
	g, ok := svc.Store().Group(id)
	if !ok {
		t.Fatalf("group %s missing", id)
	}
	mutate(&g)
	if _, err := svc.Store().UpdateGroup(id, g); err != nil {
		t.Fatalf("update group %s: %v", id, err)
	}
}

type transportCountingHost struct {
	*stubHost
	mu        sync.Mutex
	sends     int
	histories int
	groups    int
}

func (h *transportCountingHost) Send(ctx context.Context, req model.SendRequest) (model.SendResult, error) {
	h.mu.Lock()
	h.sends++
	h.mu.Unlock()
	return model.SendResult{MessageID: 1, Seq: 1}, nil
}

func (h *transportCountingHost) HistoryPrivate(ctx context.Context, userID int64, count int) ([]model.Event, error) {
	h.mu.Lock()
	h.histories++
	h.mu.Unlock()
	return nil, nil
}

func (h *transportCountingHost) Groups(ctx context.Context, force bool) ([]model.Group, error) {
	h.mu.Lock()
	h.groups++
	h.mu.Unlock()
	return []model.Group{{Code: 30001, Name: "group"}}, nil
}

func (h *transportCountingHost) counts() (sends, histories, groups int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.sends, h.histories, h.groups
}

func newTransportPermEngine(t *testing.T, svc *permission.Service, host onebot.Host) *onebot.Engine {
	t.Helper()
	e := onebot.New(onebot.Config{
		InstanceID: "inst1", MessageFormat: "array", AppVersion: "test",
		CommandTimeout: 2 * time.Second, Permission: svc,
	}, host, nil, nil)
	e.SetLogin(10001, "tester")
	e.SetOnline(true)
	return e
}

func decodeBody(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode response %q: %v", string(raw), err)
	}
	return out
}

func retcodeFloat(t *testing.T, m map[string]any) int {
	t.Helper()
	v, ok := m["retcode"].(float64)
	if !ok {
		t.Fatalf("retcode missing or wrong type: %v", m)
	}
	return int(v)
}

func httpCall(t *testing.T, h *HTTPServer, method, target, body, token string) (int, map[string]any, string) {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.handle(rec, req)
	raw := rec.Body.String()
	var out map[string]any
	_ = json.Unmarshal([]byte(raw), &out)
	return rec.Code, out, raw
}

type principalCapture struct {
	mu    sync.Mutex
	last  model.Principal
	has   bool
	calls int
}

func (c *principalCapture) ExecuteJSON(ctx context.Context, raw []byte) model.ActionResult {
	c.mu.Lock()
	c.last, c.has = model.PrincipalFrom(ctx)
	c.calls++
	c.mu.Unlock()
	return model.OK(map[string]any{"ok": true})
}

func (c *principalCapture) ExecuteV12JSON(ctx context.Context, raw []byte) []byte {
	c.mu.Lock()
	c.last, c.has = model.PrincipalFrom(ctx)
	c.calls++
	c.mu.Unlock()
	return []byte(`{"status":"ok","retcode":0,"data":null,"message":""}`)
}

func (c *principalCapture) Subscribe(buf int) (<-chan []byte, func()) { return nil, func() {} }
func (c *principalCapture) SubscribeFormat(buf int, format string) (<-chan []byte, func()) {
	return nil, func() {}
}
func (c *principalCapture) SubscribeStyle(buf int, protocol, format string) (<-chan []byte, func()) {
	return nil, func() {}
}
func (c *principalCapture) LifecycleFrame(protocol, subType string) []byte { return nil }
func (c *principalCapture) SelfID() int64                                  { return 10001 }
func (c *principalCapture) StatusTuple() (bool, bool, int64)               { return true, true, 1 }

func (c *principalCapture) got() (model.Principal, bool, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.last, c.has, c.calls
}

func TestTransportAttachesPrincipalForEveryRequestShape(t *testing.T) {
	cap := &principalCapture{}
	h := NewHTTP(HTTPConfig{
		Path: "/", MaxBody: 1 << 20, InstanceID: "inst9", ServerID: "srv9", PermissionGroupID: "grp9",
	}, cap, nil)
	cases := []struct {
		method string
		target string
		body   string
	}{
		{http.MethodGet, "/?action=get_status", ""},
		{http.MethodPost, "/", `{"action":"get_status"}`},
		{http.MethodPost, "/get_status", `{}`},
	}
	for i, tc := range cases {
		code, out, raw := httpCall(t, h, tc.method, tc.target, tc.body, "")
		if code != http.StatusOK || retcodeFloat(t, out) != 0 {
			t.Fatalf("case %d failed: code=%d raw=%s", i, code, raw)
		}
		p, has, calls := cap.got()
		if !has || calls != i+1 {
			t.Fatalf("case %d principal not attached: has=%v calls=%d", i, has, calls)
		}
		if p.Protocol != "onebot" || p.InstanceID != "inst9" || p.EndpointID != "srv9" ||
			p.PermissionGroupID != "grp9" || p.Internal {
			t.Fatalf("case %d principal wrong: %+v", i, p)
		}
	}
}

func TestHTTPPermissionEnforcementAndSecurity(t *testing.T) {
	svc := newTransportPermService(t, 100*time.Millisecond)
	permGroupUpdateT(t, svc, permission.DefaultGroupID, func(g *model.PermissionGroup) {
		g.DefaultConcurrency = model.ConcurrencyLimit{Enabled: false}
		g.DefaultLimitEnabled = false
		g.Actions["get_private_msg_history"] = model.ActionPermission{Enabled: false}
		g.Actions["send_group_msg"] = model.ActionPermission{Enabled: false}
	})
	host := &transportCountingHost{stubHost: &stubHost{healthy: true}}
	eng := newTransportPermEngine(t, svc, host)
	h := NewHTTP(HTTPConfig{
		Path: "/", AccessToken: "secret-token", MaxBody: 1 << 20,
		InstanceID: "inst1", ServerID: "srv1", PermissionGroupID: permission.DefaultGroupID,
	}, eng, nil)

	disabledBody := `{"action":"get_private_msg_history","params":{"user_id":1}}`
	aliasBody := `{"action":"get_friend_msg_history","params":{"user_id":1}}`
	upperBody := `{"action":"GET_PRIVATE_MSG_HISTORY","params":{"user_id":1}}`

	if code, out, raw := httpCall(t, h, http.MethodPost, "/", disabledBody, ""); code != http.StatusUnauthorized {
		t.Fatalf("missing token: code=%d raw=%s", code, raw)
	} else if _, ok := out["retcode"]; !ok {
		t.Fatalf("missing token returned no error body: %s", raw)
	}
	if code, _, _ := httpCall(t, h, http.MethodPost, "/", disabledBody, "wrong-token"); code != http.StatusUnauthorized {
		t.Fatalf("wrong token: code=%d", code)
	}
	if code, _, _ := httpCall(t, h, http.MethodGet, "/?action=get_status", "", ""); code != http.StatusUnauthorized {
		t.Fatalf("localhost GET without token must be rejected: code=%d", code)
	}

	checks := []struct {
		name   string
		method string
		target string
		body   string
		token  string
		want   int
	}{
		{"body action", http.MethodPost, "/", disabledBody, "secret-token", permission.RetPermissionDenied},
		{"alias action", http.MethodPost, "/", aliasBody, "secret-token", permission.RetPermissionDenied},
		{"path action", http.MethodPost, "/get_private_msg_history", `{}`, "secret-token", permission.RetPermissionDenied},
		{"query action", http.MethodGet, "/?action=get_private_msg_history&user_id=1&access_token=secret-token", "", "", permission.RetPermissionDenied},
		{"path GET", http.MethodGet, "/get_private_msg_history?user_id=1&access_token=secret-token", "", "", permission.RetPermissionDenied},
		{"uppercase unknown", http.MethodPost, "/", upperBody, "secret-token", model.RetUnknownAction},
	}
	for _, tc := range checks {
		code, out, raw := httpCall(t, h, tc.method, tc.target, tc.body, tc.token)
		if code != http.StatusOK {
			t.Fatalf("%s: http code=%d raw=%s", tc.name, code, raw)
		}
		if got := retcodeFloat(t, out); got != tc.want {
			t.Fatalf("%s: retcode=%d want %d raw=%s", tc.name, got, tc.want, raw)
		}
		if strings.Contains(raw, "secret-token") {
			t.Fatalf("%s: token leaked in response: %s", tc.name, raw)
		}
	}
	if sends, histories, _ := host.counts(); sends != 0 || histories != 0 {
		t.Fatalf("handler executed for denied requests: sends=%d histories=%d", sends, histories)
	}
	// Locked action works through HTTP without touching the host.
	if _, out, raw := httpCall(t, h, http.MethodPost, "/", `{"action":"get_status"}`, "secret-token"); retcodeFloat(t, out) != 0 {
		t.Fatalf("locked action failed: %s", raw)
	}
	// Hot update applies to the next HTTP request.
	permGroupUpdateT(t, svc, permission.DefaultGroupID, func(g *model.PermissionGroup) {
		g.Actions["get_private_msg_history"] = model.ActionPermission{Enabled: true, LimitEnabled: false}
	})
	if _, out, raw := httpCall(t, h, http.MethodPost, "/", disabledBody, "secret-token"); retcodeFloat(t, out) != 0 {
		t.Fatalf("hot enable did not apply: %s", raw)
	}
	if _, histories, _ := host.counts(); histories != 1 {
		t.Fatalf("handler calls=%d want 1", histories)
	}
	// Alias now reaches the same enabled canonical handler.
	if _, out, raw := httpCall(t, h, http.MethodPost, "/", aliasBody, "secret-token"); retcodeFloat(t, out) != 0 {
		t.Fatalf("alias after enable failed: %s", raw)
	}
	if _, histories, _ := host.counts(); histories != 2 {
		t.Fatalf("alias handler calls=%d want 2", histories)
	}
}

func TestHTTPServerBindingAndIndependentRateBuckets(t *testing.T) {
	svc := newTransportPermService(t, 100*time.Millisecond)
	permGroupUpdateT(t, svc, permission.DefaultGroupID, func(g *model.PermissionGroup) {
		g.DefaultConcurrency = model.ConcurrencyLimit{Enabled: false}
		g.DefaultLimitEnabled = true
		g.DefaultLimit = model.RateLimit{Count: 5, Window: permission.WindowMinute}
		g.Actions["get_group_list"] = model.ActionPermission{Enabled: true, InheritLimit: true, LimitEnabled: true}
	})
	host := &transportCountingHost{stubHost: &stubHost{healthy: true}}
	eng := newTransportPermEngine(t, svc, host)
	serverA := NewHTTP(HTTPConfig{Path: "/", MaxBody: 1 << 20, InstanceID: "inst1", ServerID: "srv-a", PermissionGroupID: permission.DefaultGroupID}, eng, nil)
	serverB := NewHTTP(HTTPConfig{Path: "/", MaxBody: 1 << 20, InstanceID: "inst1", ServerID: "srv-b", PermissionGroupID: permission.DefaultGroupID}, eng, nil)
	body := `{"action":"get_group_list"}`
	for i := 0; i < 5; i++ {
		_, out, raw := httpCall(t, serverA, http.MethodPost, "/", body, "")
		if retcodeFloat(t, out) != 0 {
			t.Fatalf("server A call %d failed: %s", i, raw)
		}
	}
	if _, out, raw := httpCall(t, serverA, http.MethodPost, "/", body, ""); retcodeFloat(t, out) != permission.RetRateLimited {
		t.Fatalf("server A should be rate limited: %s", raw)
	}
	if _, out, raw := httpCall(t, serverB, http.MethodPost, "/", body, ""); retcodeFloat(t, out) != 0 {
		t.Fatalf("server B shares a bucket with A: %s", raw)
	}
	// A server bound to another group gets that group's policy.
	g2, err := svc.Store().CreateGroup("readonly", "")
	if err != nil {
		t.Fatalf("create group: %v", err)
	}
	permGroupUpdateT(t, svc, g2.ID, func(g *model.PermissionGroup) {
		g.DefaultConcurrency = model.ConcurrencyLimit{Enabled: false}
		g.Actions["get_group_list"] = model.ActionPermission{Enabled: false}
	})
	serverC := NewHTTP(HTTPConfig{Path: "/", MaxBody: 1 << 20, InstanceID: "inst1", ServerID: "srv-c", PermissionGroupID: g2.ID}, eng, nil)
	if _, out, raw := httpCall(t, serverC, http.MethodPost, "/", body, ""); retcodeFloat(t, out) != permission.RetPermissionDenied {
		t.Fatalf("server C group policy not applied: %s", raw)
	}
}

func TestHTTPServerPermissionGroupRebindAppliesWithoutRestart(t *testing.T) {
	svc := newTransportPermService(t, 100*time.Millisecond)
	permGroupUpdateT(t, svc, permission.DefaultGroupID, func(g *model.PermissionGroup) {
		g.DefaultConcurrency = model.ConcurrencyLimit{Enabled: false}
		g.Actions["send_group_msg"] = model.ActionPermission{Enabled: false}
	})
	host := &transportCountingHost{stubHost: &stubHost{healthy: true}}
	eng := newTransportPermEngine(t, svc, host)
	server := NewHTTP(HTTPConfig{
		Path: "/", MaxBody: 1 << 20, InstanceID: "inst1", ServerID: "srv-h",
		PermissionGroupID: permission.DefaultGroupID,
	}, eng, nil)
	body := `{"action":"send_group_msg","params":{"group_id":1,"message":"hi"}}`
	if _, out, raw := httpCall(t, server, http.MethodPost, "/", body, ""); retcodeFloat(t, out) != permission.RetPermissionDenied {
		t.Fatalf("default group must deny the disabled action: %s", raw)
	}
	open, err := svc.Store().CreateGroup("open", "")
	if err != nil {
		t.Fatalf("create group: %v", err)
	}
	permGroupUpdateT(t, svc, open.ID, func(g *model.PermissionGroup) {
		g.DefaultConcurrency = model.ConcurrencyLimit{Enabled: false}
		g.Actions["send_group_msg"] = model.ActionPermission{Enabled: true, LimitEnabled: false}
	})
	// Rebinding a live endpoint must be enough; no restart, no re-listen.
	server.SetPermissionGroup(open.ID)
	if got := server.PermissionGroup(); got != open.ID {
		t.Fatalf("binding not reported: %q", got)
	}
	if _, out, raw := httpCall(t, server, http.MethodPost, "/", body, ""); retcodeFloat(t, out) != 0 {
		t.Fatalf("rebound endpoint still uses the old group: %s", raw)
	}
	if sends, _, _ := host.counts(); sends != 1 {
		t.Fatalf("handler calls=%d want 1", sends)
	}
	server.SetPermissionGroup("")
	if got := server.PermissionGroup(); got != permission.DefaultGroupID {
		t.Fatalf("empty rebind must fall back to default: %q", got)
	}
}

func wsReadActionReply(t *testing.T, conn *websocket.Conn) (model.ActionResult, string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		_ = conn.SetReadDeadline(deadline)
		_, raw, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("ws read: %v", err)
		}
		var probe map[string]any
		if err := json.Unmarshal(raw, &probe); err != nil {
			t.Fatalf("ws decode: %v", err)
		}
		if probe["post_type"] != nil {
			continue
		}
		var res model.ActionResult
		if err := json.Unmarshal(raw, &res); err != nil {
			t.Fatalf("ws reply decode: %v", err)
		}
		return res, string(raw)
	}
	t.Fatal("no action reply received over ws")
	return model.ActionResult{}, ""
}

func wsSendAction(t *testing.T, conn *websocket.Conn, action string, params map[string]any) (model.ActionResult, string) {
	t.Helper()
	req := map[string]any{"action": action, "params": params, "echo": action}
	if err := conn.WriteJSON(req); err != nil {
		t.Fatalf("ws write: %v", err)
	}
	return wsReadActionReply(t, conn)
}

func TestWSPermissionHandshakeAndHotUpdates(t *testing.T) {
	svc := newTransportPermService(t, 100*time.Millisecond)
	permGroupUpdateT(t, svc, permission.DefaultGroupID, func(g *model.PermissionGroup) {
		g.DefaultConcurrency = model.ConcurrencyLimit{Enabled: false}
		g.DefaultLimitEnabled = false
		g.Actions["send_group_msg"] = model.ActionPermission{Enabled: false}
		g.Actions["get_private_msg_history"] = model.ActionPermission{Enabled: false}
	})
	host := &transportCountingHost{stubHost: &stubHost{healthy: true}}
	eng := newTransportPermEngine(t, svc, host)
	ws := NewWS(WSConfig{
		Path: "/", AccessToken: "ws-token", Role: "Universal",
		MaxPayload: 1 << 20, ReadTimeout: 5 * time.Second,
		InstanceID: "inst1", ServerID: "ws1", PermissionGroupID: permission.DefaultGroupID,
	}, eng, nil)
	ts := httptest.NewServer(http.HandlerFunc(ws.handle))
	defer ts.Close()
	base := "ws" + strings.TrimPrefix(ts.URL, "http") + "/"

	if _, resp, err := websocket.DefaultDialer.Dial(base, nil); err == nil {
		t.Fatal("handshake without token should fail")
	} else if resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 handshake, got resp=%v err=%v", resp, err)
	}
	if _, resp, err := websocket.DefaultDialer.Dial(base+"?access_token=wrong", nil); err == nil {
		t.Fatal("handshake with wrong token should fail")
	} else {
		_ = resp
	}
	conn, resp, err := websocket.DefaultDialer.Dial(base+"?access_token=ws-token", nil)
	if err != nil {
		t.Fatalf("valid ws handshake failed: %v resp=%v", err, resp)
	}
	defer conn.Close()

	sendParams := map[string]any{"group_id": 123, "message": "hi"}
	res, raw := wsSendAction(t, conn, "send_group_msg", sendParams)
	if res.Retcode != permission.RetPermissionDenied {
		t.Fatalf("disabled action over ws retcode=%d want %d raw=%s", res.Retcode, permission.RetPermissionDenied, raw)
	}
	if strings.Contains(raw, "ws-token") {
		t.Fatalf("ws token leaked: %s", raw)
	}
	res, _ = wsSendAction(t, conn, "get_friend_msg_history", map[string]any{"user_id": 1})
	if res.Retcode != permission.RetPermissionDenied {
		t.Fatalf("alias over ws retcode=%d want %d", res.Retcode, permission.RetPermissionDenied)
	}
	res, _ = wsSendAction(t, conn, "GET_PRIVATE_MSG_HISTORY", map[string]any{"user_id": 1})
	if res.Retcode != model.RetUnknownAction {
		t.Fatalf("case variant over ws retcode=%d want %d", res.Retcode, model.RetUnknownAction)
	}
	res, _ = wsSendAction(t, conn, "get_status", nil)
	if res.Retcode != 0 {
		t.Fatalf("locked action over ws failed: %+v", res)
	}
	if sends, histories, _ := host.counts(); sends != 0 || histories != 0 {
		t.Fatalf("handler ran for denied ws actions: sends=%d histories=%d", sends, histories)
	}
	// Hot update on the same connection: next frame uses the new rules.
	permGroupUpdateT(t, svc, permission.DefaultGroupID, func(g *model.PermissionGroup) {
		g.Actions["send_group_msg"] = model.ActionPermission{Enabled: true, LimitEnabled: false}
	})
	res, raw = wsSendAction(t, conn, "send_group_msg", sendParams)
	if res.Retcode != 0 {
		t.Fatalf("hot enable over ws did not apply: %s", raw)
	}
	if sends, _, _ := host.counts(); sends != 1 {
		t.Fatalf("handler calls=%d want 1", sends)
	}
	permGroupUpdateT(t, svc, permission.DefaultGroupID, func(g *model.PermissionGroup) {
		g.Actions["send_group_msg"] = model.ActionPermission{Enabled: false}
	})
	res, _ = wsSendAction(t, conn, "send_group_msg", sendParams)
	if res.Retcode != permission.RetPermissionDenied {
		t.Fatalf("hot disable over ws retcode=%d want %d", res.Retcode, permission.RetPermissionDenied)
	}
	if sends, _, _ := host.counts(); sends != 1 {
		t.Fatalf("handler ran after hot disable: sends=%d", sends)
	}
	// Rebinding the endpoint while connected takes effect on the next action.
	ro, err := svc.Store().CreateGroup("readonly", "")
	if err != nil {
		t.Fatalf("create group: %v", err)
	}
	permGroupUpdateT(t, svc, permission.DefaultGroupID, func(g *model.PermissionGroup) {
		g.Actions["send_group_msg"] = model.ActionPermission{Enabled: true, LimitEnabled: false}
	})
	permGroupUpdateT(t, svc, ro.ID, func(g *model.PermissionGroup) {
		g.Actions["send_group_msg"] = model.ActionPermission{Enabled: false}
	})
	svc.SetEndpointPolicy("onebot", "inst1", "ws1", permission.EndpointPolicy{GroupID: ro.ID})
	res, _ = wsSendAction(t, conn, "send_group_msg", sendParams)
	if res.Retcode != permission.RetPermissionDenied {
		t.Fatalf("ws binding change not applied: retcode=%d", res.Retcode)
	}
}
