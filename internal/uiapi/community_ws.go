package uiapi

// community_ws.go proxies the panel's same-origin WebSocket to the portal so
// the browser never opens a cross-origin connection to the portal host.

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const (
	wsReadIdle    = 120 * time.Second
	wsWriteWindow = 10 * time.Second
)

// sameOriginWS accepts only browser origins whose host matches the panel host.
func sameOriginWS(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}

func wsSubprotocols(r *http.Request) []string {
	var out []string
	for _, value := range r.Header.Values("Sec-WebSocket-Protocol") {
		for _, part := range strings.Split(value, ",") {
			if part = strings.TrimSpace(part); part != "" {
				out = append(out, part)
			}
		}
	}
	return out
}

func wsDialTimedOut(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

func (s *Server) handleCommunityWS(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.sess.validate(r); !ok {
		writeErr(w, http.StatusUnauthorized, "unauthorized", "")
		return
	}
	if !sameOriginWS(r) {
		writeErr(w, http.StatusForbidden, errMsgForbiddenOrigin, "")
		return
	}
	cfg := s.cfg.Portal
	if !cfg.usable() {
		writeErr(w, http.StatusServiceUnavailable, "portal is disabled", "")
		return
	}
	if !cfg.CommunityEnabled {
		writeErr(w, http.StatusServiceUnavailable, "community is disabled", "")
		return
	}
	upstreamURL, ok := cfg.communityWSUpstream(r.URL.RawQuery)
	if !ok {
		writeErr(w, http.StatusServiceUnavailable, "portal is disabled", "")
		return
	}

	dialer := *websocket.DefaultDialer
	dialer.HandshakeTimeout = cfg.timeout()
	if protos := wsSubprotocols(r); len(protos) > 0 {
		dialer.Subprotocols = protos
	}
	headers := http.Header{}
	headers.Set("Origin", cfg.origin())
	if cfg.APIKey != "" {
		headers.Set("X-Portal-Key", cfg.APIKey)
	}
	upstream, resp, err := dialer.DialContext(r.Context(), upstreamURL, headers)
	if err != nil {
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		switch {
		case wsDialTimedOut(err):
			writeErr(w, http.StatusGatewayTimeout, "portal request timeout", "")
		case resp != nil && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden):
			writeErr(w, resp.StatusCode, "community authentication failed", "")
		case resp != nil:
			writeErr(w, http.StatusBadGateway, "portal websocket rejected", "")
		default:
			writeErr(w, http.StatusBadGateway, "portal websocket unreachable", "")
		}
		return
	}

	upgrader := websocket.Upgrader{
		ReadBufferSize:  4096,
		WriteBufferSize: 4096,
		CheckOrigin:     sameOriginWS,
	}
	if sub := upstream.Subprotocol(); sub != "" {
		upgrader.Subprotocols = []string{sub}
	}
	client, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		_ = upstream.Close()
		return
	}
	proxyWS(client, upstream)
}

// proxyWS relays text/binary frames, control frames and close codes between
// the browser connection and the portal connection until either side ends.
func proxyWS(client, upstream *websocket.Conn) {
	var once sync.Once
	shutdown := func() {
		once.Do(func() {
			_ = client.Close()
			_ = upstream.Close()
		})
	}
	defer shutdown()

	client.SetReadLimit(1 << 20)
	upstream.SetReadLimit(1 << 20)
	_ = client.SetReadDeadline(time.Now().Add(wsReadIdle))
	_ = upstream.SetReadDeadline(time.Now().Add(wsReadIdle))

	writeDeadline := func() time.Time { return time.Now().Add(wsWriteWindow) }
	client.SetPingHandler(func(data string) error {
		_ = upstream.WriteControl(websocket.PingMessage, []byte(data), writeDeadline())
		_ = client.SetReadDeadline(time.Now().Add(wsReadIdle))
		return nil
	})
	client.SetPongHandler(func(data string) error {
		_ = upstream.WriteControl(websocket.PongMessage, []byte(data), writeDeadline())
		_ = client.SetReadDeadline(time.Now().Add(wsReadIdle))
		return nil
	})
	upstream.SetPingHandler(func(data string) error {
		_ = client.WriteControl(websocket.PingMessage, []byte(data), writeDeadline())
		_ = upstream.SetReadDeadline(time.Now().Add(wsReadIdle))
		return nil
	})
	upstream.SetPongHandler(func(data string) error {
		_ = client.WriteControl(websocket.PongMessage, []byte(data), writeDeadline())
		_ = upstream.SetReadDeadline(time.Now().Add(wsReadIdle))
		return nil
	})

	forward := func(src, dst *websocket.Conn, srcIsClient bool) {
		defer shutdown()
		for {
			mt, data, err := src.ReadMessage()
			if err != nil {
				code, text := websocket.CloseNormalClosure, ""
				var ce *websocket.CloseError
				if errors.As(err, &ce) {
					code, text = ce.Code, ce.Text
				}
				if code < 1000 || code > 4999 || code == websocket.CloseAbnormalClosure ||
					code == websocket.CloseTLSHandshake {
					code = websocket.CloseNormalClosure
				}
				_ = dst.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, text), writeDeadline())
				return
			}
			_ = src.SetReadDeadline(time.Now().Add(wsReadIdle))
			_ = dst.SetWriteDeadline(writeDeadline())
			if err := dst.WriteMessage(mt, data); err != nil {
				return
			}
		}
	}

	// The caller's goroutine pumps upstream->client; a helper pumps the reverse.
	go forward(client, upstream, true)
	forward(upstream, client, false)
}
