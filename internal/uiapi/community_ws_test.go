package uiapi

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

type wsHandshake struct {
	origin        string
	portalKey     string
	query         string
	cookie        string
	subprotocol   string
	authorization string
	path          string
}

type fakeWSPortal struct {
	srv          *httptest.Server
	mu           sync.Mutex
	handshakes   []wsHandshake
	hits         atomic.Int32
	pongs        chan string
	requireToken string
}

func newFakeWSPortal(t *testing.T) *fakeWSPortal {
	t.Helper()
	fp := &fakeWSPortal{pongs: make(chan string, 4)}
	upgrader := websocket.Upgrader{
		ReadBufferSize:  4096,
		WriteBufferSize: 4096,
		CheckOrigin: func(r *http.Request) bool {
			origin := r.Header.Get("Origin")
			if origin == "" {
				return true
			}
			u, err := url.Parse(origin)
			return err == nil && strings.EqualFold(u.Host, r.Host)
		},
	}
	fp.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fp.hits.Add(1)
		proto := ""
		if want := r.Header.Get("Sec-WebSocket-Protocol"); want != "" {
			for _, part := range strings.Split(want, ",") {
				part = strings.TrimSpace(part)
				if strings.HasPrefix(part, "bf.") && len(part) > 3 {
					proto = part
					break
				}
			}
		}
		origin := r.Header.Get("Origin")
		okOrigin := true
		if origin != "" {
			u, err := url.Parse(origin)
			okOrigin = err == nil && u.Host != "" && strings.EqualFold(u.Host, r.Host)
		}
		fp.mu.Lock()
		fp.handshakes = append(fp.handshakes, wsHandshake{
			origin: origin, portalKey: r.Header.Get("X-Portal-Key"),
			query: r.URL.RawQuery, cookie: r.Header.Get("Cookie"),
			subprotocol: proto, authorization: r.Header.Get("Authorization"),
			path: r.URL.Path,
		})
		require := fp.requireToken
		fp.mu.Unlock()
		if !okOrigin {
			http.Error(w, "origin not allowed", http.StatusForbidden)
			return
		}
		if require != "" && r.URL.Query().Get("token") != require {
			http.Error(w, "invalid session", http.StatusUnauthorized)
			return
		}
		local := upgrader
		if proto != "" {
			local.Subprotocols = []string{proto}
		}
		conn, err := local.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		conn.SetPongHandler(func(data string) error {
			select {
			case fp.pongs <- data:
			default:
			}
			return nil
		})
		for {
			mt, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			if mt == websocket.TextMessage {
				s := string(data)
				if strings.HasPrefix(s, "close:") {
					code, _ := strconv.Atoi(strings.TrimPrefix(s, "close:"))
					_ = conn.WriteControl(websocket.CloseMessage,
						websocket.FormatCloseMessage(code, "bye"), time.Now().Add(time.Second))
					return
				}
				if s == "server-ping" {
					_ = conn.WriteControl(websocket.PingMessage, []byte("hi"), time.Now().Add(time.Second))
					continue
				}
			}
			_ = conn.SetWriteDeadline(time.Now().Add(time.Second))
			if err := conn.WriteMessage(mt, data); err != nil {
				return
			}
		}
	}))
	t.Cleanup(fp.srv.Close)
	return fp
}

func (f *fakeWSPortal) lastHandshake(t *testing.T) wsHandshake {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.handshakes) == 0 {
		t.Fatal("portal ws received no handshake")
	}
	return f.handshakes[len(f.handshakes)-1]
}

func wsPanelURL(base, query string) string {
	u := "ws" + strings.TrimPrefix(base, "http") + "/api/community/ws"
	if query != "" {
		u += "?" + query
	}
	return u
}

func wsHeaders(c *client, origin string) http.Header {
	h := http.Header{}
	h.Set("Origin", origin)
	if c != nil && c.session != "" {
		h.Set("Cookie", "obrt_session="+c.session)
	}
	return h
}

func dialPanelWS(c *client, origin, query string, protos []string) (*websocket.Conn, *http.Response, error) {
	dialer := *websocket.DefaultDialer
	dialer.HandshakeTimeout = 5 * time.Second
	dialer.Subprotocols = protos
	return dialer.Dial(wsPanelURL(c.base, query), wsHeaders(c, origin))
}

func wsErrorBody(t *testing.T, resp *http.Response) map[string]any {
	t.Helper()
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read ws error body: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("ws error body not json: %q (%v)", string(raw), err)
	}
	return out
}

func TestCommunityWSProxyEchoQueryAndHeaders(t *testing.T) {
	fp := newFakeWSPortal(t)
	_, base := startPortalServer(t, PortalConfig{
		Enabled: true, Endpoint: fp.srv.URL, APIKey: "service-key", TimeoutSec: 5,
		TicketsEnabled: true, CommunityEnabled: true,
	})
	c := login(t, base, "tok")

	conn, resp, err := dialPanelWS(c, base, "token=community-token&foo=1", nil)
	if err != nil {
		t.Fatalf("dial panel ws: %v (resp=%v)", err, resp)
	}
	defer conn.Close()

	hs := fp.lastHandshake(t)
	if hs.path != "/api/v1/community/ws" {
		t.Fatalf("portal path = %q", hs.path)
	}
	if hs.query != "token=community-token&foo=1" {
		t.Fatalf("query not preserved: %q", hs.query)
	}
	if hs.portalKey != "service-key" {
		t.Fatalf("portal key = %q", hs.portalKey)
	}
	if hs.origin != fp.srv.URL {
		t.Fatalf("upstream Origin = %q, want %q", hs.origin, fp.srv.URL)
	}
	if hs.cookie != "" || hs.authorization != "" {
		t.Fatalf("panel session leaked upstream: cookie=%q auth=%q", hs.cookie, hs.authorization)
	}

	// Text frame round trip.
	if err := conn.WriteMessage(websocket.TextMessage, []byte("hello portal")); err != nil {
		t.Fatalf("write text: %v", err)
	}
	mt, data, err := conn.ReadMessage()
	if err != nil || mt != websocket.TextMessage || string(data) != "hello portal" {
		t.Fatalf("text echo = %d %q err=%v", mt, string(data), err)
	}
	// Binary frame round trip.
	binary := []byte{0, 1, 2, 254, 255}
	if err := conn.WriteMessage(websocket.BinaryMessage, binary); err != nil {
		t.Fatalf("write binary: %v", err)
	}
	mt, data, err = conn.ReadMessage()
	if err != nil || mt != websocket.BinaryMessage || string(data) != string(binary) {
		t.Fatalf("binary echo = %d %v err=%v", mt, data, err)
	}
	// Close code from portal propagates back to the browser.
	if err := conn.WriteMessage(websocket.TextMessage, []byte("close:4001")); err != nil {
		t.Fatalf("write close trigger: %v", err)
	}
	_, _, err = conn.ReadMessage()
	ce, ok := err.(*websocket.CloseError)
	if !ok || ce.Code != 4001 || ce.Text != "bye" {
		t.Fatalf("close propagation = %T %v", err, err)
	}
}

func TestCommunityWSProxySubprotocolForwarded(t *testing.T) {
	fp := newFakeWSPortal(t)
	_, base := startPortalServer(t, PortalConfig{
		Enabled: true, Endpoint: fp.srv.URL, TimeoutSec: 5,
		TicketsEnabled: true, CommunityEnabled: true,
	})
	c := login(t, base, "tok")
	conn, resp, err := dialPanelWS(c, base, "", []string{"bf.browser-token"})
	if err != nil {
		t.Fatalf("dial with subprotocol: %v (resp=%v)", err, resp)
	}
	defer conn.Close()
	hs := fp.lastHandshake(t)
	if hs.subprotocol != "bf.browser-token" {
		t.Fatalf("portal subprotocol = %q", hs.subprotocol)
	}
	if got := conn.Subprotocol(); got != "bf.browser-token" {
		t.Fatalf("client subprotocol = %q", got)
	}
	if hs.portalKey != "" {
		t.Fatalf("empty apiKey must not send X-Portal-Key: %q", hs.portalKey)
	}
}

func TestCommunityWSProxyPingPongForwarded(t *testing.T) {
	fp := newFakeWSPortal(t)
	_, base := startPortalServer(t, PortalConfig{
		Enabled: true, Endpoint: fp.srv.URL, TimeoutSec: 5,
		TicketsEnabled: true, CommunityEnabled: true,
	})
	c := login(t, base, "tok")
	conn, resp, err := dialPanelWS(c, base, "token=t", nil)
	if err != nil {
		t.Fatalf("dial: %v (resp=%v)", err, resp)
	}
	defer conn.Close()
	// The gorilla client only processes control frames while reading.
	go func() {
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}()
	if err := conn.WriteMessage(websocket.TextMessage, []byte("server-ping")); err != nil {
		t.Fatalf("write trigger: %v", err)
	}
	// The gorilla test client answers the forwarded ping with a pong; the proxy
	// must relay that pong back to the portal.
	select {
	case data := <-fp.pongs:
		if data != "hi" {
			t.Fatalf("pong payload = %q", data)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("portal never received forwarded pong")
	}
}

func TestCommunityWSAuthAndOrigin(t *testing.T) {
	fp := newFakeWSPortal(t)
	_, base := startPortalServer(t, PortalConfig{
		Enabled: true, Endpoint: fp.srv.URL, TimeoutSec: 5,
		TicketsEnabled: true, CommunityEnabled: true,
	})
	c := login(t, base, "tok")

	// Missing session.
	anon := &client{base: base}
	conn, resp, err := dialPanelWS(anon, base, "token=x", nil)
	if err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anon dial = err=%v resp=%v", err, resp)
	}
	if conn != nil {
		conn.Close()
	}
	if out := wsErrorBody(t, resp); out["error"] != "unauthorized" {
		t.Fatalf("anon body = %+v", out)
	}

	// Wrong session token.
	bad := &client{base: base, session: "not-a-session"}
	conn, resp, err = dialPanelWS(bad, base, "token=x", nil)
	if err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bad session dial = err=%v resp=%v", err, resp)
	}
	conn = nil
	wsErrorBody(t, resp)

	// Cross-origin browser.
	conn, resp, err = dialPanelWS(c, "http://evil.example", "token=x", nil)
	if err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross origin dial = err=%v resp=%v", err, resp)
	}
	wsErrorBody(t, resp)

	// Missing Origin is not a browser same-origin request.
	dialer := *websocket.DefaultDialer
	conn, resp, err = dialer.Dial(wsPanelURL(base, "token=x"), wsHeaders(c, ""))
	if err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("missing origin dial = err=%v resp=%v", err, resp)
	}
	wsErrorBody(t, resp)

	if fp.hits.Load() != 0 {
		t.Fatalf("rejected WS handshakes reached portal %d times", fp.hits.Load())
	}
}

func TestCommunityWSDisabledAndUpstreamFailures(t *testing.T) {
	fp := newFakeWSPortal(t)
	_, base := startPortalServer(t, PortalConfig{
		Enabled: false, Endpoint: fp.srv.URL, TimeoutSec: 5,
		TicketsEnabled: true, CommunityEnabled: true,
	})
	c := login(t, base, "tok")
	_, resp, err := dialPanelWS(c, base, "token=x", nil)
	if err == nil || resp == nil || resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("portal disabled dial = err=%v resp=%v", err, resp)
	}
	if out := wsErrorBody(t, resp); out["error"] != "portal is disabled" {
		t.Fatalf("disabled body = %+v", out)
	}

	fp2 := newFakeWSPortal(t)
	_, base2 := startPortalServer(t, PortalConfig{
		Enabled: true, Endpoint: fp2.srv.URL, TimeoutSec: 5,
		TicketsEnabled: true, CommunityEnabled: false,
	})
	c2 := login(t, base2, "tok")
	_, resp, err = dialPanelWS(c2, base2, "token=x", nil)
	if err == nil || resp == nil || resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("community disabled dial = err=%v resp=%v", err, resp)
	}
	if out := wsErrorBody(t, resp); out["error"] != "community is disabled" {
		t.Fatalf("community disabled body = %+v", out)
	}
	if fp.hits.Load() != 0 || fp2.hits.Load() != 0 {
		t.Fatalf("disabled WS dials reached portal: %d %d", fp.hits.Load(), fp2.hits.Load())
	}

	// Portal rejects the community token: local handshake fails cleanly.
	fp3 := newFakeWSPortal(t)
	fp3.requireToken = "good-token"
	_, base3 := startPortalServer(t, PortalConfig{
		Enabled: true, Endpoint: fp3.srv.URL, TimeoutSec: 5,
		TicketsEnabled: true, CommunityEnabled: true,
	})
	c3 := login(t, base3, "tok")
	_, resp, err = dialPanelWS(c3, base3, "token=bad-token", nil)
	if err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("upstream rejected dial = err=%v resp=%v", err, resp)
	}
	if out := wsErrorBody(t, resp); out["error"] != "community authentication failed" {
		t.Fatalf("upstream rejected body = %+v", out)
	}

	// Portal unreachable: fail with a gateway error instead of hanging.
	fp4 := newFakeWSPortal(t)
	dead := fp4.srv.URL
	fp4.srv.Close()
	_, base4 := startPortalServer(t, PortalConfig{
		Enabled: true, Endpoint: dead, TimeoutSec: 1,
		TicketsEnabled: true, CommunityEnabled: true,
	})
	c4 := login(t, base4, "tok")
	_, resp, err = dialPanelWS(c4, base4, "token=x", nil)
	if err == nil || resp == nil || resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("portal down dial = err=%v resp=%v", err, resp)
	}
	if out := wsErrorBody(t, resp); out["error"] != "portal websocket unreachable" {
		t.Fatalf("portal down body = %+v", out)
	}
}
