package transport

// wsclient.go — outbound OneBot v11 reverse-WS client. Dials a remote ws
// endpoint (e.g. an AstrBot reverse server), pushes events from the same
// Backend subscription the server uses, and forwards inbound action frames
// through the same JSON executor. Reconnects with a capped backoff.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"obrt/internal/manager/permission"
	"obrt/internal/model"
	"obrt/internal/obs"
)

type WSClientConfig struct {
	Target      string // ws://host:port[/path]
	AccessToken string
	Role        string // Api | Event | Universal
	MaxPayload  int64
	// SelfID is the account number sent as X-Self-ID. A consumer indexes its API
	// connections by that value and resolves them with the self_id an event
	// carries, so a product name here makes every inbound action unreachable.
	SelfID int64
	// RetrySecond is the first reconnect delay, in seconds. Zero keeps the
	// built-in one second, which suits a loopback peer; a remote bot may want a
	// shorter or longer gap depending on how fast it comes back.
	RetrySecond int
	// MessageFormat is the render style this outbound peer expects.
	MessageFormat string
	ReadTimeout   time.Duration
	// InstanceID, ServerID and PermissionGroupID identify this outbound
	// connection so inbound action frames are authorized like every other
	// endpoint instead of running as an unnamed privileged caller.
	InstanceID        string
	ServerID          string
	PermissionGroupID string
	// SetPermissionGroup swaps the bound permission group at runtime.
	SetPermissionGroup func(groupID string)
	// Protocol is "11" or "12"; it decides the handshake headers and the shape
	// of every event and action on the wire.
	Protocol string
}

type WSClient struct {
	cfg         WSClientConfig
	readTimeout time.Duration
	be          Backend
	log         *obs.Logger
	mu          sync.RWMutex
	status      string
	detail      string
	conns       atomic.Int64
	cancel      context.CancelFunc
	connMu      sync.Mutex
	conn        *websocket.Conn
}

func NewWSClient(cfg WSClientConfig, be Backend, log *obs.Logger) *WSClient {
	if cfg.Role == "" {
		cfg.Role = "Universal"
	}
	if cfg.MaxPayload <= 0 {
		cfg.MaxPayload = 128 << 20
	}
	if cfg.ReadTimeout <= 0 {
		cfg.ReadTimeout = 90 * time.Second
	}
	cfg.Protocol = normalizeProtocol(cfg.Protocol)
	if cfg.Protocol == ProtocolV12 {
		cfg.Role = "Universal"
	}
	if !strings.Contains(cfg.Target, "://") {
		cfg.Target = "ws://" + cfg.Target
	}
	if log != nil {
		log = log.Scope("onebot.ws-client")
	}
	return &WSClient{cfg: cfg, readTimeout: cfg.ReadTimeout, be: be, log: log, status: StatusDisabled}
}

func (w *WSClient) Target() string { return w.cfg.Target }

func (w *WSClient) Start() error {
	ctx, cancel := context.WithCancel(context.Background())
	w.cancel = cancel
	w.setStatus("pending", "dialing "+w.cfg.Target)
	go w.run(ctx)
	if w.log != nil {
		w.log.Debugf("client started target=%s role=%s", w.cfg.Target, w.cfg.Role)
	}
	return nil
}

func (w *WSClient) Stop(_ context.Context) error {
	if w.cancel != nil {
		w.cancel()
	}
	w.connMu.Lock()
	conn := w.conn
	w.conn = nil
	w.connMu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
	w.setStatus(StatusDisabled, "stopped")
	return nil
}

func (w *WSClient) Status() AdapterStatus {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return AdapterStatus{Kind: "ws", Name: "onebot-ws-client", Status: w.status, Detail: w.detail}
}

func (w *WSClient) setStatus(status, detail string) {
	w.mu.Lock()
	w.status = status
	w.detail = detail
	w.mu.Unlock()
}

// run keeps one live connection, redialling with a capped backoff until the
// context ends.
func (w *WSClient) run(ctx context.Context) {
	backoff := time.Second
	if w.cfg.RetrySecond > 0 {
		backoff = time.Duration(w.cfg.RetrySecond) * time.Second
	}
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		if err := w.dialOnce(ctx); err != nil {
			if ctx.Err() != nil {
				return
			}
			w.setStatus(StatusDown, "dial failed: "+err.Error())
			if w.log != nil {
				w.log.Warnf("dial %s failed: %v (retry in %s)", w.cfg.Target, err, backoff)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			if backoff < 30*time.Second {
				backoff *= 2
			}
			continue
		}
		backoff = time.Second
	}
}

func (w *WSClient) dialOnce(ctx context.Context) error {
	header := http.Header{}
	if w.cfg.AccessToken != "" {
		header.Set("Authorization", "Bearer "+w.cfg.AccessToken)
	}
	dialer := websocket.Dialer{ReadBufferSize: 4096, WriteBufferSize: 4096}
	if w.cfg.Protocol == ProtocolV12 {
		// V12 names the implementation in the subprotocol and the UA; the
		// X-Self-ID / X-Client-Role pair belongs to the V11 handshake and is not
		// sent here, because a V12 peer has no role concept to match.
		header.Set("User-Agent", "OneBot/12 (qq) BreezeFlow")
		dialer.Subprotocols = []string{"12.breezeflow"}
	} else {
		// aiocqhttp (AstrBot) requires these handshake headers; without them the
		// server closes the connection right after the upgrade.
		header.Set("X-Client-Role", strings.ToLower(w.cfg.Role))
		self := "obrt"
		if w.cfg.SelfID != 0 {
			self = strconv.FormatInt(w.cfg.SelfID, 10)
		}
		header.Set("X-Self-ID", self)
		header.Set("User-Agent", "obrt/1.0")
	}
	conn, _, err := dialer.DialContext(ctx, w.cfg.Target, header)
	if err != nil {
		return err
	}
	w.connMu.Lock()
	w.conn = conn
	w.connMu.Unlock()
	conn.SetReadLimit(w.cfg.MaxPayload)
	w.conns.Add(1)
	defer w.conns.Add(-1)
	w.setStatus(StatusOK, "connected "+w.cfg.Target)
	if w.log != nil {
		w.log.Infof("connected %s role=%s maxPayload=%d", w.cfg.Target, w.cfg.Role, w.cfg.MaxPayload)
	}
	w.serveConn(ctx, conn)
	w.setStatus(StatusDown, "disconnected")
	if w.log != nil {
		w.log.Infof("disconnected %s", w.cfg.Target)
	}
	return fmt.Errorf("connection closed")
}

func (w *WSClient) serveConn(ctx context.Context, conn *websocket.Conn) {
	defer func() {
		_ = conn.Close()
		w.connMu.Lock()
		if w.conn == conn {
			w.conn = nil
		}
		w.connMu.Unlock()
	}()
	var writeMu sync.Mutex
	write := func(raw []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		return conn.WriteMessage(websocket.TextMessage, raw)
	}

	if frame := w.be.LifecycleFrame(w.cfg.Protocol, "connect"); frame != nil {
		if err := write(frame); err != nil && w.log != nil {
			w.log.Warnf("lifecycle write failed: %v", err)
		}
	}

	done := make(chan struct{})
	var closeOnce sync.Once
	stop := func() { closeOnce.Do(func() { close(done) }) }

	if w.cfg.Role != "Api" || w.cfg.Protocol == ProtocolV12 {
		ch, cancel := w.be.SubscribeStyle(256, w.cfg.Protocol, w.cfg.MessageFormat)
		defer cancel()
		go func() {
			defer stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-done:
					return
				case frame, ok := <-ch:
					if !ok {
						return
					}
					if err := write(frame); err != nil {
						return
					}
				}
			}
		}()
	}

	refreshReadDeadline := func() { _ = conn.SetReadDeadline(time.Now().Add(w.readTimeout)) }
	conn.SetPongHandler(func(string) error {
		refreshReadDeadline()
		return nil
	})
	conn.SetPingHandler(func(payload string) error {
		refreshReadDeadline()
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		return conn.WriteMessage(websocket.PongMessage, []byte(payload))
	})
	refreshReadDeadline()
	// Outbound ping keepalive: the reverse server closes idle connections.
	ticker := time.NewTicker(30 * time.Second)
	go func() {
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-done:
				return
			case <-ticker.C:
				writeMu.Lock()
				_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
				err := conn.WriteMessage(websocket.PingMessage, nil)
				writeMu.Unlock()
				if err != nil {
					return
				}
			}
		}
	}()

	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		_, raw, err := conn.ReadMessage()
		if err != nil {
			if w.log != nil {
				w.log.Warnf("ws read ended: %v", err)
			}
			stop()
			return
		}
		// Any frame proves the peer is alive; the deadline set at connect time
		// would otherwise fire during a long or quiet period and kill an action.
		refreshReadDeadline()
		if w.cfg.Protocol != ProtocolV12 && w.cfg.Role == "Event" {
			_ = write(mustJSON(model.Fail(model.RetBadRequest, "action rejected: event-only connection")))
			continue
		}
		if w.cfg.Protocol == ProtocolV12 {
			go func(raw []byte) {
				// Same principal binding as the V11 path, so the permission gate,
				// rate limit and concurrency checks cover V12 frames too.
				groupID := w.cfg.PermissionGroupID
				if groupID == "" {
					groupID = permission.DefaultGroupID
				}
				actx := model.WithPrincipal(ctx, endpointPrincipal(w.cfg.InstanceID, w.cfg.ServerID, groupID))
				_ = write(w.be.ExecuteV12JSON(actx, raw))
			}(raw)
			continue
		}
		// OneBot sets no response deadline: the caller owns the timeout, as in
		// Compatible OneBot clients. Answer when the action finishes and keep reading, so a
		// slow media action can neither wedge the socket nor be cut short.
		go func(raw []byte) {
			var head struct {
				Action string `json:"action"`
			}
			_ = json.Unmarshal(raw, &head)
			started := time.Now()
			// Attach the endpoint principal so the permission gate, rate limit
			// and concurrency checks apply to ws-client traffic too.
			groupID := w.cfg.PermissionGroupID
			if groupID == "" {
				groupID = permission.DefaultGroupID
			}
			actx := model.WithPrincipal(ctx, endpointPrincipal(w.cfg.InstanceID, w.cfg.ServerID, groupID))
			res := w.be.ExecuteJSON(actx, raw)
			if w.log != nil {
				w.log.Debugf("ws action %s bytes=%d retcode=%d wording=%q took=%s",
					head.Action, len(raw), res.Retcode, res.Wording, time.Since(started).Round(time.Millisecond))
			}
			// The echo must survive every answer path: aiocqhttp matches responses
			// to calls by echo, and a dropped echo stalls the caller.
			var req model.ActionRequest
			if json.Unmarshal(raw, &req) == nil && len(req.Echo) > 0 && len(res.Echo) == 0 {
				res = res.WithEcho(req.Echo)
			}
			if out, err := json.Marshal(res); err == nil {
				_ = write(out)
			}
		}(raw)
	}
}

func mustJSON(res model.ActionResult) []byte {
	raw, err := json.Marshal(res)
	if err != nil {
		return []byte(`{"status":"failed","retcode":1500}`)
	}
	return raw
}
