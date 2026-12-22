package transport

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"obrt/internal/manager/permission"
	"obrt/internal/model"
	"obrt/internal/obs"
)

type WSConfig struct {
	Host        string
	Port        int
	Path        string
	AccessToken string
	Role        string // Api | Event | Universal
	MaxPayload  int64
	// MessageFormat is this endpoint's render style, since two consumers on the
	// same runtime may prefer different ones.
	MessageFormat string
	ReadTimeout   time.Duration
	// Principal binding used for permission checks on every action frame.
	InstanceID        string
	ServerID          string
	PermissionGroupID string
	// Protocol is "11" or "12". V12 has no Api/Event/Universal split: one
	// connection carries both directions.
	Protocol string
}

type WSServer struct {
	cfg         WSConfig
	readTimeout time.Duration
	be          Backend
	log         *obs.Logger
	srv         *http.Server
	ln          net.Listener
	mu          sync.RWMutex
	status      string
	detail      string
	conns       atomic.Int64
	up          websocket.Upgrader
}

func NewWS(cfg WSConfig, be Backend, log *obs.Logger) *WSServer {
	if cfg.Path == "" {
		cfg.Path = "/"
	}
	if cfg.Role == "" {
		cfg.Role = "Universal"
	}
	if cfg.MaxPayload <= 0 {
		cfg.MaxPayload = 128 << 20
	}
	if cfg.ReadTimeout <= 0 {
		cfg.ReadTimeout = 90 * time.Second
	}
	if cfg.InstanceID == "" {
		cfg.InstanceID = "default"
	}
	if cfg.ServerID == "" {
		cfg.ServerID = "ws"
	}
	if cfg.PermissionGroupID == "" {
		cfg.PermissionGroupID = permission.DefaultGroupID
	}
	cfg.Protocol = normalizeProtocol(cfg.Protocol)
	if cfg.Protocol == ProtocolV12 {
		// V12 defines a single full-duplex connection, so the role suffixes do
		// not apply and the endpoint behaves as Universal.
		cfg.Role = "Universal"
	}
	if log != nil {
		log = log.Scope("onebot.ws")
	}
	return &WSServer{
		cfg: cfg, readTimeout: cfg.ReadTimeout, be: be, log: log, status: StatusDisabled,
		up: websocket.Upgrader{
			ReadBufferSize:  4096,
			WriteBufferSize: 4096,
			CheckOrigin: func(r *http.Request) bool {
				// Token-authenticated deployments may accept non-browser clients;
				// anonymous browser-origin requests are rejected to prevent CSWSH.
				return cfg.AccessToken != "" || r.Header.Get("Origin") == ""
			},
		},
	}
}

func (w *WSServer) Addr() string { return net.JoinHostPort(w.cfg.Host, fmt.Sprint(w.cfg.Port)) }

func (w *WSServer) principal() model.Principal {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return endpointPrincipal(w.cfg.InstanceID, w.cfg.ServerID, w.cfg.PermissionGroupID)
}

// SetPermissionGroup rebinds this endpoint without dropping connections; every
// later action frame is checked against the new group.
func (w *WSServer) SetPermissionGroup(groupID string) {
	if groupID == "" {
		groupID = permission.DefaultGroupID
	}
	w.mu.Lock()
	w.cfg.PermissionGroupID = groupID
	w.mu.Unlock()
}

// PermissionGroup reports the binding currently enforced on action frames.
func (w *WSServer) PermissionGroup() string {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.cfg.PermissionGroupID
}

func (w *WSServer) Start() error {
	ln, err := net.Listen("tcp", w.Addr())
	if err != nil {
		w.setStatus(StatusDown, "listen failed: "+err.Error())
		return fmt.Errorf("transport: ws listen %s: %w", w.Addr(), err)
	}
	w.ln = ln
	mux := http.NewServeMux()
	mux.HandleFunc("/", w.handle)
	w.srv = &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	w.setStatus(StatusOK, "listening "+ln.Addr().String())
	if w.log != nil {
		w.log.Infof("listening %s path=%s role=%s", ln.Addr(), w.cfg.Path, w.cfg.Role)
	}
	go func() {
		if serr := w.srv.Serve(ln); serr != nil && !strings.Contains(serr.Error(), "closed") {
			w.setStatus(StatusDown, "serve failed: "+serr.Error())
			if w.log != nil {
				w.log.Errorf("serve failed: %v", serr)
			}
		}
	}()
	return nil
}

func (w *WSServer) Stop(ctx context.Context) error {
	w.setStatus(StatusDisabled, "stopped")
	if w.srv == nil {
		return nil
	}
	return w.srv.Shutdown(ctx)
}

func (w *WSServer) Status() AdapterStatus {
	w.mu.RLock()
	defer w.mu.RUnlock()
	detail := w.detail
	if w.status == StatusOK {
		detail = fmt.Sprintf("%s · %d client(s)", detail, w.conns.Load())
	}
	return AdapterStatus{Kind: "ws", Name: "onebot-ws", Status: w.status, Detail: detail}
}

func (w *WSServer) setStatus(status, detail string) {
	w.mu.Lock()
	w.status = status
	w.detail = detail
	w.mu.Unlock()
}

func (w *WSServer) handle(rw http.ResponseWriter, r *http.Request) {
	// One snapshot per handshake: the group binding may change while connected.
	w.mu.RLock()
	cfg := w.cfg
	w.mu.RUnlock()
	if cfg.Protocol == ProtocolV12 && !exactPath(r.URL.Path, cfg.Path) {
		// V12 says a non-root path may answer 404; the role suffixes are a V11
		// convenience and must not silently become valid V12 endpoints.
		http.Error(rw, "Not Found", http.StatusNotFound)
		return
	}
	role, ok := resolveRole(r.URL.Path, cfg)
	if !ok {
		http.Error(rw, "Bad path for WebSocket", http.StatusBadRequest)
		return
	}
	if !authorized(r, cfg.AccessToken) {
		http.Error(rw, "Unauthorized", http.StatusUnauthorized)
		return
	}
	conn, err := w.up.Upgrade(rw, r, nil)
	if err != nil {
		if w.log != nil {
			w.log.Warnf("upgrade failed: %v", err)
		}
		return
	}
	conn.SetReadLimit(cfg.MaxPayload)
	w.conns.Add(1)
	if w.log != nil {
		w.log.Infof("client connected %s role=%s", r.RemoteAddr, role)
	}
	defer func() {
		w.conns.Add(-1)
		if w.log != nil {
			w.log.Infof("client disconnected %s role=%s", r.RemoteAddr, role)
		}
	}()
	w.serveConn(conn, role)
}

func resolveRole(path string, cfg WSConfig) (string, bool) {
	base := strings.TrimSuffix(cfg.Path, "/")
	if base == "" {
		base = "/"
	}
	clean := strings.TrimSuffix(path, "/")
	if clean == "" {
		clean = "/"
	}
	if clean == base {
		return cfg.Role, true
	}
	suffix := clean
	if base != "/" {
		suffix = strings.TrimPrefix(clean, base)
	}
	if !strings.HasPrefix(suffix, "/") {
		suffix = "/" + suffix
	}
	switch suffix {
	case "/api", "/api/":
		return "Api", true
	case "/event", "/event/":
		return "Event", true
	case "/universal", "/universal/":
		return "Universal", true
	}
	return "", false
}

func (w *WSServer) serveConn(conn *websocket.Conn, role string) {
	defer conn.Close()
	var writeMu sync.Mutex
	write := func(raw []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		return conn.WriteMessage(websocket.TextMessage, raw)
	}

	if frame := w.be.LifecycleFrame(w.cfg.Protocol, "connect"); frame != nil {
		if err := write(frame); err != nil {
			return
		}
	}

	done := make(chan struct{})
	var closeOnce sync.Once
	stop := func() { closeOnce.Do(func() { close(done) }) }

	// Run actions off the reader loop so ping/pong and read deadlines keep
	// working while a slow media upload is in flight.
	actionCtx, cancelActions := context.WithCancel(context.Background())
	type wsAction struct {
		ctx context.Context
		raw []byte
	}
	actions := make(chan wsAction, 32)
	go func() {
		for act := range actions {
			if w.cfg.Protocol == ProtocolV12 {
				_ = write(w.be.ExecuteV12JSON(act.ctx, act.raw))
				continue
			}
			w.reply(write, w.be.ExecuteJSON(act.ctx, act.raw))
		}
	}()
	defer func() {
		cancelActions()
		close(actions)
	}()

	if role != "Api" {
		ch, cancel := w.be.SubscribeStyle(256, w.cfg.Protocol, w.cfg.MessageFormat)
		defer cancel()
		go func() {
			defer stop()
			for {
				select {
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
	ping := time.NewTicker(30 * time.Second)
	defer ping.Stop()
	go func() {
		for {
			select {
			case <-done:
				return
			case <-ping.C:
				writeMu.Lock()
				_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
				err := conn.WriteMessage(websocket.PingMessage, nil)
				writeMu.Unlock()
				if err != nil {
					stop()
					_ = conn.Close()
					return
				}
			}
		}
	}()

	for {
		_, raw, err := conn.ReadMessage()
		if err != nil {
			stop()
			return
		}
		refreshReadDeadline()
		if role == "Event" {
			w.reply(write, model.Fail(model.RetBadRequest, "action rejected: event-only connection"))
			continue
		}
		// Re-read the principal binding on every frame; group edits apply at once.
		ctx := model.WithPrincipal(actionCtx, w.principal())
		select {
		case actions <- wsAction{ctx: ctx, raw: raw}:
		case <-done:
			return
		}
	}
}

func (w *WSServer) reply(write func([]byte) error, res model.ActionResult) {
	raw, err := json.Marshal(res)
	if err != nil {
		return
	}
	_ = write(raw)
}
