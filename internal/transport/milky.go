package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"obrt/internal/milky"
	"obrt/internal/obs"
)

// MilkyConfig configures a unified Milky 1.0 HTTP + WebSocket + SSE + Webhook server.
type MilkyConfig struct {
	Host        string
	Port        int
	Prefix      string
	AccessToken string
	MaxBody     int64
	WebhookURLs []string
}

// MilkyServer serves Milky 1.0 API endpoints at POST {prefix}/api/{endpoint},
// real-time events over WebSocket or SSE at GET {prefix}/event, and optional
// outbound Webhook POST delivery.
type MilkyServer struct {
	cfg        MilkyConfig
	be         milky.Backend
	dispatcher *milky.Dispatcher
	log        *obs.Logger
	srv        *http.Server
	ln         net.Listener
	up         websocket.Upgrader

	mu         sync.RWMutex
	status     string
	detail     string
	conns      atomic.Int64
	hookCancel context.CancelFunc
	httpClient *http.Client
}

// NewMilky creates a Milky 1.0 protocol server backed by be.
func NewMilky(cfg MilkyConfig, be milky.Backend, log *obs.Logger) *MilkyServer {
	if cfg.Host == "" {
		cfg.Host = "127.0.0.1"
	}
	if cfg.Port == 0 {
		cfg.Port = 3002
	}
	if cfg.MaxBody <= 0 {
		cfg.MaxBody = 16 << 20
	}
	cfg.Prefix = normalizeMilkyPrefix(cfg.Prefix)
	if log != nil {
		log = log.Scope("milky")
	}
	return &MilkyServer{
		cfg:        cfg,
		be:         be,
		dispatcher: milky.NewDispatcher(be),
		log:        log,
		status:     StatusDisabled,
		httpClient: &http.Client{Timeout: 10 * time.Second},
		up: websocket.Upgrader{
			ReadBufferSize:  4096,
			WriteBufferSize: 4096,
			CheckOrigin: func(r *http.Request) bool {
				return cfg.AccessToken != "" || r.Header.Get("Origin") == ""
			},
		},
	}
}

func normalizeMilkyPrefix(p string) string {
	p = strings.TrimSpace(p)
	if p == "" || p == "/" {
		return ""
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return strings.TrimSuffix(p, "/")
}

func (m *MilkyServer) Addr() string {
	return net.JoinHostPort(m.cfg.Host, fmt.Sprint(m.cfg.Port))
}

func (m *MilkyServer) Start() error {
	ln, err := net.Listen("tcp", m.Addr())
	if err != nil {
		m.setStatus(StatusDown, "listen failed: "+err.Error())
		return fmt.Errorf("transport: milky listen %s: %w", m.Addr(), err)
	}
	m.ln = ln
	mux := http.NewServeMux()
	mux.HandleFunc("/", m.handle)
	m.srv = &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	m.setStatus(StatusOK, "listening "+ln.Addr().String())
	if m.log != nil {
		m.log.Infof("milky 1.0 listening %s prefix=%q", ln.Addr(), m.cfg.Prefix)
	}
	go func() {
		if serr := m.srv.Serve(ln); serr != nil && !errors.Is(serr, http.ErrServerClosed) {
			m.setStatus(StatusDown, "serve failed: "+serr.Error())
			if m.log != nil {
				m.log.Errorf("milky serve failed: %v", serr)
			}
		}
	}()
	if len(m.cfg.WebhookURLs) > 0 {
		ctx, cancel := context.WithCancel(context.Background())
		m.mu.Lock()
		m.hookCancel = cancel
		m.mu.Unlock()
		go m.runWebhooks(ctx)
	}
	return nil
}

func (m *MilkyServer) Stop(ctx context.Context) error {
	m.setStatus(StatusDisabled, "stopped")
	m.mu.Lock()
	cancel := m.hookCancel
	m.hookCancel = nil
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if m.srv == nil {
		return nil
	}
	return m.srv.Shutdown(ctx)
}

func (m *MilkyServer) Status() AdapterStatus {
	m.mu.RLock()
	defer m.mu.RUnlock()
	detail := m.detail
	if m.status == StatusOK {
		detail = fmt.Sprintf("%s · %d event client(s)", detail, m.conns.Load())
	}
	return AdapterStatus{Kind: "milky", Name: "milky-1.0", Status: m.status, Detail: detail}
}

func (m *MilkyServer) setStatus(status, detail string) {
	m.mu.Lock()
	m.status = status
	m.detail = detail
	m.mu.Unlock()
}

func (m *MilkyServer) handle(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	if m.cfg.Prefix != "" {
		if !strings.HasPrefix(path, m.cfg.Prefix+"/") && path != m.cfg.Prefix {
			writeJSON(w, http.StatusNotFound, milky.Fail(-404, "not found"))
			return
		}
		path = strings.TrimPrefix(path, m.cfg.Prefix)
	}
	if !authorized(r, m.cfg.AccessToken) {
		writeJSON(w, http.StatusUnauthorized, milky.Fail(-401, "unauthorized"))
		return
	}

	if path == "/event" || path == "/event/" {
		if websocket.IsWebSocketUpgrade(r) {
			m.handleEventWS(w, r)
			return
		}
		if r.Method == http.MethodGet {
			m.handleEventSSE(w, r)
			return
		}
		writeJSON(w, http.StatusMethodNotAllowed, milky.Fail(-405, "method not allowed"))
		return
	}

	if strings.HasPrefix(path, "/api/") {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, milky.Fail(-405, "Milky API requires POST"))
			return
		}
		endpoint := strings.TrimPrefix(path, "/api/")
		body, err := io.ReadAll(io.LimitReader(r.Body, m.cfg.MaxBody+1))
		if err != nil {
			writeJSON(w, http.StatusBadRequest, milky.Fail(-400, "read body failed: "+err.Error()))
			return
		}
		if int64(len(body)) > m.cfg.MaxBody {
			writeJSON(w, http.StatusRequestEntityTooLarge, milky.Fail(-413, "body too large"))
			return
		}
		res := m.dispatcher.Execute(r.Context(), endpoint, body)
		writeJSON(w, http.StatusOK, res)
		return
	}

	writeJSON(w, http.StatusNotFound, milky.Fail(-404, "not found"))
}

func (m *MilkyServer) handleEventWS(w http.ResponseWriter, r *http.Request) {
	conn, err := m.up.Upgrade(w, r, nil)
	if err != nil {
		if m.log != nil {
			m.log.Warnf("milky ws upgrade failed: %v", err)
		}
		return
	}
	defer conn.Close()
	m.conns.Add(1)
	defer m.conns.Add(-1)

	var writeMu sync.Mutex
	writeText := func(raw []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		return conn.WriteMessage(websocket.TextMessage, raw)
	}

	ch, cancelSub := m.be.SubscribeRaw(256)
	defer cancelSub()

	done := make(chan struct{})
	var closeOnce sync.Once
	stop := func() { closeOnce.Do(func() { close(done) }) }

	// Event push pump.
	go func() {
		defer stop()
		for {
			select {
			case <-done:
				return
			case ev, ok := <-ch:
				if !ok {
					return
				}
				env, ok := milky.ProjectEvent(ev, m.be.SelfID())
				if !ok {
					continue
				}
				raw, err := json.Marshal(env)
				if err != nil {
					continue
				}
				if err := writeText(raw); err != nil {
					return
				}
			}
		}
	}()

	// Ping keepalive pump.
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

	// Read loop also accepts optional WS action RPC calls.
	for {
		_, raw, err := conn.ReadMessage()
		if err != nil {
			stop()
			return
		}
		var rpc struct {
			Action string          `json:"action"`
			Params json.RawMessage `json:"params"`
			Echo   json.RawMessage `json:"echo,omitempty"`
		}
		if json.Unmarshal(raw, &rpc) != nil || rpc.Action == "" {
			continue
		}
		res := m.dispatcher.Execute(context.Background(), rpc.Action, rpc.Params)
		out := map[string]any{
			"status":  res.Status,
			"retcode": res.Retcode,
			"data":    res.Data,
		}
		if res.Message != "" {
			out["message"] = res.Message
		}
		if len(rpc.Echo) > 0 {
			out["echo"] = rpc.Echo
		}
		if encoded, err := json.Marshal(out); err == nil {
			_ = writeText(encoded)
		}
	}
}

func (m *MilkyServer) handleEventSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, http.StatusInternalServerError, milky.Fail(-500, "streaming unsupported"))
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, ": milky sse connected\n\n")
	flusher.Flush()

	m.conns.Add(1)
	defer m.conns.Add(-1)

	ch, cancelSub := m.be.SubscribeRaw(256)
	defer cancelSub()

	keepalive := time.NewTicker(25 * time.Second)
	defer keepalive.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-keepalive.C:
			if _, err := io.WriteString(w, ": keepalive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case ev, ok := <-ch:
			if !ok {
				return
			}
			env, ok := milky.ProjectEvent(ev, m.be.SelfID())
			if !ok {
				continue
			}
			raw, err := json.Marshal(env)
			if err != nil {
				continue
			}
			if _, err := fmt.Fprintf(w, "event: milky_event\ndata: %s\n\n", raw); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func (m *MilkyServer) runWebhooks(ctx context.Context) {
	ch, cancelSub := m.be.SubscribeRaw(256)
	defer cancelSub()
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			env, ok := milky.ProjectEvent(ev, m.be.SelfID())
			if !ok {
				continue
			}
			raw, err := json.Marshal(env)
			if err != nil {
				continue
			}
			for _, u := range m.cfg.WebhookURLs {
				u = strings.TrimSpace(u)
				if u == "" {
					continue
				}
				go m.postWebhook(ctx, u, raw)
			}
		}
	}
}

func (m *MilkyServer) postWebhook(ctx context.Context, target string, payload []byte) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(payload))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	if m.cfg.AccessToken != "" {
		req.Header.Set("Authorization", "Bearer "+m.cfg.AccessToken)
	}
	resp, err := m.httpClient.Do(req)
	if err != nil {
		if m.log != nil {
			m.log.Debugf("milky webhook post %s failed: %v", target, err)
		}
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
}
