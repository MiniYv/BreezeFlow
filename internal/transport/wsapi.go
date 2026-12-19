package transport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"obrt/internal/model"
	"obrt/internal/obs"
)

const (
	DefaultWSMaxPayload      int64 = 16 << 20 // 16 MiB
	DefaultWSMaxClients            = 64
	DefaultWSActionWorkers         = 8
	DefaultWSWriteQueueCap         = 256
	DefaultWSWriteQueueBytes int64 = 32 << 20 // 32 MiB
	wsWriteTimeout                 = 10 * time.Second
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
	MessageFormat   string
	ReadTimeout     time.Duration
	MaxClients      int
	ActionWorkers   int
	WriteQueueCap   int
	WriteQueueBytes int64
}

type WSServer struct {
	cfg             WSConfig
	readTimeout     time.Duration
	maxClients      int64
	actionWorkers   int
	writeQueueCap   int
	writeQueueBytes int64
	be              Backend
	log             *obs.Logger
	srv             *http.Server
	ln              net.Listener
	mu              sync.RWMutex
	status          string
	detail          string
	conns           atomic.Int64
	up              websocket.Upgrader

	activeMu    sync.Mutex
	stopping    bool
	activeConns map[*websocket.Conn]context.CancelFunc
	wg          sync.WaitGroup
}

func NewWS(cfg WSConfig, be Backend, log *obs.Logger) *WSServer {
	if cfg.Path == "" {
		cfg.Path = "/"
	}
	if cfg.Role == "" {
		cfg.Role = "Universal"
	}
	if cfg.MaxPayload <= 0 {
		cfg.MaxPayload = DefaultWSMaxPayload
	}
	if cfg.ReadTimeout <= 0 {
		cfg.ReadTimeout = 90 * time.Second
	}
	if cfg.MaxClients <= 0 {
		cfg.MaxClients = DefaultWSMaxClients
	}
	if cfg.ActionWorkers <= 0 {
		cfg.ActionWorkers = DefaultWSActionWorkers
	}
	if cfg.WriteQueueCap <= 0 {
		cfg.WriteQueueCap = DefaultWSWriteQueueCap
	}
	if cfg.WriteQueueBytes <= 0 {
		cfg.WriteQueueBytes = DefaultWSWriteQueueBytes
	}
	if log != nil {
		log = log.Scope("onebot.ws")
	}
	return &WSServer{
		cfg:             cfg,
		readTimeout:     cfg.ReadTimeout,
		maxClients:      int64(cfg.MaxClients),
		actionWorkers:   cfg.ActionWorkers,
		writeQueueCap:   cfg.WriteQueueCap,
		writeQueueBytes: cfg.WriteQueueBytes,
		be:              be,
		log:             log,
		status:          StatusDisabled,
		activeConns:     make(map[*websocket.Conn]context.CancelFunc),
		up: websocket.Upgrader{
			ReadBufferSize:  4096,
			WriteBufferSize: 4096,
			CheckOrigin: func(r *http.Request) bool {
				// Token-authenticated deployments may accept non-browser clients;
				// anonymous cross-origin browser requests are rejected to prevent CSWSH.
				if cfg.AccessToken != "" {
					return true
				}
				return isAllowedOrigin(r.Header.Get("Origin"))
			},
		},
	}
}

func (w *WSServer) Addr() string { return net.JoinHostPort(w.cfg.Host, fmt.Sprint(w.cfg.Port)) }

func (w *WSServer) Start() error {
	ln, err := net.Listen("tcp", w.Addr())
	if err != nil {
		w.setStatus(StatusDown, "listen failed: "+err.Error())
		return fmt.Errorf("transport: ws listen %s: %w", w.Addr(), err)
	}
	w.activeMu.Lock()
	w.stopping = false
	if w.activeConns == nil {
		w.activeConns = make(map[*websocket.Conn]context.CancelFunc)
	}
	w.activeMu.Unlock()

	w.ln = ln
	mux := http.NewServeMux()
	mux.HandleFunc("/", w.handle)
	w.srv = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	w.setStatus(StatusOK, "listening "+ln.Addr().String())
	if w.log != nil {
		w.log.Infof("listening %s path=%s role=%s", ln.Addr(), w.cfg.Path, w.cfg.Role)
	}
	go func() {
		if serr := w.srv.Serve(ln); serr != nil && !errors.Is(serr, http.ErrServerClosed) {
			w.setStatus(StatusDown, "serve failed: "+serr.Error())
			if w.log != nil {
				w.log.Errorf("serve failed: %v", serr)
			}
		}
	}()
	return nil
}

// Stop shuts down the listener and actively closes every upgraded WebSocket
// connection so graceful shutdown never hangs waiting on hijacked sockets.
func (w *WSServer) Stop(ctx context.Context) error {
	w.setStatus(StatusDisabled, "stopped")

	w.activeMu.Lock()
	w.stopping = true
	conns := make([]*websocket.Conn, 0, len(w.activeConns))
	cancels := make([]context.CancelFunc, 0, len(w.activeConns))
	for conn, cancel := range w.activeConns {
		conns = append(conns, conn)
		cancels = append(cancels, cancel)
	}
	clear(w.activeConns)
	w.activeMu.Unlock()

	for _, cancel := range cancels {
		cancel()
	}
	for _, conn := range conns {
		_ = conn.Close()
	}

	var shutdownErr error
	if w.srv != nil {
		shutdownErr = w.srv.Shutdown(ctx)
	}

	done := make(chan struct{})
	go func() {
		w.wg.Wait()
		close(done)
	}()
	if ctx != nil {
		select {
		case <-done:
		case <-ctx.Done():
			if shutdownErr == nil {
				shutdownErr = ctx.Err()
			}
		}
	} else {
		<-done
	}
	return shutdownErr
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

func (w *WSServer) tryAcquireConnSlot() bool {
	for {
		cur := w.conns.Load()
		if cur >= w.maxClients {
			return false
		}
		if w.conns.CompareAndSwap(cur, cur+1) {
			return true
		}
	}
}

func (w *WSServer) handle(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("X-Content-Type-Options", "nosniff")
	rw.Header().Set("Cache-Control", "no-store")
	role, ok := resolveRole(r.URL.Path, w.cfg)
	if !ok {
		http.Error(rw, "Bad path for WebSocket", http.StatusBadRequest)
		return
	}
	if !authorized(r, w.cfg.AccessToken) {
		http.Error(rw, "Unauthorized", http.StatusUnauthorized)
		return
	}

	w.activeMu.Lock()
	stopping := w.stopping
	w.activeMu.Unlock()
	if stopping {
		http.Error(rw, "Server shutting down", http.StatusServiceUnavailable)
		return
	}

	if !w.tryAcquireConnSlot() {
		http.Error(rw, "Too Many Connections", http.StatusServiceUnavailable)
		return
	}

	conn, err := w.up.Upgrade(rw, r, nil)
	if err != nil {
		w.conns.Add(-1)
		if w.log != nil {
			w.log.Warnf("upgrade failed: %v", err)
		}
		return
	}

	connCtx, connCancel := context.WithCancel(context.Background())
	w.activeMu.Lock()
	if w.stopping {
		w.activeMu.Unlock()
		connCancel()
		_ = conn.Close()
		w.conns.Add(-1)
		return
	}
	w.activeConns[conn] = connCancel
	w.wg.Add(1)
	w.activeMu.Unlock()

	defer func() {
		connCancel()
		w.activeMu.Lock()
		delete(w.activeConns, conn)
		w.activeMu.Unlock()
		w.conns.Add(-1)
		w.wg.Done()
	}()

	conn.SetReadLimit(w.cfg.MaxPayload)
	w.serveConn(connCtx, conn, role)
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

func (w *WSServer) serveConn(connCtx context.Context, conn *websocket.Conn, role string) {
	ctx, cancel := context.WithCancel(connCtx)

	writer := newWSConnWriter(conn, w.writeQueueCap, w.writeQueueBytes, func(reason string) {
		if w.log != nil {
			w.log.Warnf("closing slow ws client: %s", reason)
		}
		cancel()
	})

	var subCancel func()
	var actionPool *wsActionPool
	// Single ordered cleanup guarantees cancel + conn.Close run BEFORE waiting
	// on writer.done and actionPool.wait, preventing deadlocks on early returns
	// or panics and avoiding 10s write-timeout stalls on slow sockets.
	defer func() {
		cancel()
		_ = conn.Close()
		if subCancel != nil {
			subCancel()
		}
		writer.close()
		<-writer.done
		if actionPool != nil {
			actionPool.wait()
		}
	}()

	if frame := w.be.LifecycleFrame("connect"); frame != nil {
		if !writer.sendText(frame) {
			return
		}
	}

	if role != "Api" {
		var ch <-chan []byte
		ch, subCancel = w.be.SubscribeFormat(w.writeQueueCap, w.cfg.MessageFormat)
		go func() {
			defer cancel()
			for {
				select {
				case <-ctx.Done():
					return
				case frame, ok := <-ch:
					if !ok {
						return
					}
					if !writer.sendText(frame) {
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
		writer.sendControl(websocket.PongMessage, []byte(payload))
		return nil
	})
	refreshReadDeadline()

	ping := time.NewTicker(30 * time.Second)
	go func() {
		defer ping.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ping.C:
				if !writer.sendControl(websocket.PingMessage, nil) {
					cancel()
					_ = conn.Close()
					return
				}
			}
		}
	}()

	// Bounded per-connection action worker pool so slow actions cannot block
	// ReadMessage, Ping/Pong keepalive, or subsequent actions.
	if role != "Event" {
		actionPool = newWSActionPool(ctx, w.actionWorkers, w.be, writer, w.log)
	}

	for {
		_, raw, err := conn.ReadMessage()
		if err != nil {
			cancel()
			return
		}
		refreshReadDeadline()
		if role == "Event" {
			res := model.Fail(model.RetBadRequest, "action rejected: event-only connection")
			if echo := extractEcho(raw); len(echo) > 0 {
				res = res.WithEcho(echo)
			}
			w.reply(writer, res)
			continue
		}
		if !actionPool.submit(raw) {
			res := model.Fail(model.RetFailed, "too many concurrent actions")
			if echo := extractEcho(raw); len(echo) > 0 {
				res = res.WithEcho(echo)
			}
			w.reply(writer, res)
		}
	}
}

func (w *WSServer) reply(writer *wsConnWriter, res model.ActionResult) {
	raw, err := json.Marshal(res)
	if err != nil {
		return
	}
	_ = writer.sendText(raw)
}

// wsControlFrame carries a prioritized Ping/Pong control message.
type wsControlFrame struct {
	msgType int
	payload []byte
}

// wsConnWriter serializes all WebSocket writes for a single connection and
// disconnects slow consumers when buffered frames or bytes exceed limits.
type wsConnWriter struct {
	conn       *websocket.Conn
	maxFrames  int
	maxBytes   int64
	onOverflow func(reason string)

	mu          sync.Mutex
	frames      [][]byte
	queuedBytes int64
	controls    []wsControlFrame
	closed      bool
	notify      chan struct{}
	done        chan struct{}
}

func newWSConnWriter(conn *websocket.Conn, maxFrames int, maxBytes int64, onOverflow func(reason string)) *wsConnWriter {
	if maxFrames <= 0 {
		maxFrames = DefaultWSWriteQueueCap
	}
	if maxBytes <= 0 {
		maxBytes = DefaultWSWriteQueueBytes
	}
	wr := &wsConnWriter{
		conn:       conn,
		maxFrames:  maxFrames,
		maxBytes:   maxBytes,
		onOverflow: onOverflow,
		notify:     make(chan struct{}, 1),
		done:       make(chan struct{}),
	}
	go wr.loop()
	return wr
}

func (wr *wsConnWriter) sendText(raw []byte) bool {
	if len(raw) == 0 {
		return true
	}
	wr.mu.Lock()
	if wr.closed {
		wr.mu.Unlock()
		return false
	}
	if len(wr.frames) >= wr.maxFrames || wr.queuedBytes+int64(len(raw)) > wr.maxBytes {
		reason := fmt.Sprintf("write queue overflow (frames=%d/%d bytes=%d/%d)",
			len(wr.frames), wr.maxFrames, wr.queuedBytes+int64(len(raw)), wr.maxBytes)
		wr.closed = true
		clear(wr.frames)
		wr.frames = nil
		wr.queuedBytes = 0
		clear(wr.controls)
		wr.controls = nil
		wr.mu.Unlock()
		if wr.onOverflow != nil {
			wr.onOverflow(reason)
		}
		_ = wr.conn.Close()
		wr.signal()
		return false
	}
	cp := append([]byte(nil), raw...)
	wr.frames = append(wr.frames, cp)
	wr.queuedBytes += int64(len(cp))
	wr.mu.Unlock()
	wr.signal()
	return true
}

func (wr *wsConnWriter) sendControl(msgType int, payload []byte) bool {
	wr.mu.Lock()
	if wr.closed {
		wr.mu.Unlock()
		return false
	}
	if len(wr.controls) >= 16 {
		wr.controls[0] = wsControlFrame{}
		wr.controls = wr.controls[1:]
	}
	wr.controls = append(wr.controls, wsControlFrame{
		msgType: msgType,
		payload: append([]byte(nil), payload...),
	})
	wr.mu.Unlock()
	wr.signal()
	return true
}

func (wr *wsConnWriter) close() {
	wr.mu.Lock()
	wr.closed = true
	clear(wr.frames)
	wr.frames = nil
	wr.queuedBytes = 0
	clear(wr.controls)
	wr.controls = nil
	wr.mu.Unlock()
	wr.signal()
}

func (wr *wsConnWriter) signal() {
	select {
	case wr.notify <- struct{}{}:
	default:
	}
}

func (wr *wsConnWriter) loop() {
	defer close(wr.done)
	for {
		ctrl, frame, ok := wr.next()
		if !ok {
			return
		}
		_ = wr.conn.SetWriteDeadline(time.Now().Add(wsWriteTimeout))
		var err error
		if ctrl != nil {
			err = wr.conn.WriteMessage(ctrl.msgType, ctrl.payload)
		} else {
			err = wr.conn.WriteMessage(websocket.TextMessage, frame)
		}
		if err != nil {
			wr.close()
			_ = wr.conn.Close()
			return
		}
	}
}

func (wr *wsConnWriter) next() (*wsControlFrame, []byte, bool) {
	for {
		wr.mu.Lock()
		if wr.closed {
			wr.mu.Unlock()
			return nil, nil, false
		}
		if len(wr.controls) > 0 {
			c := wr.controls[0]
			wr.controls[0] = wsControlFrame{}
			wr.controls = wr.controls[1:]
			if len(wr.controls) == 0 {
				wr.controls = nil
			}
			wr.mu.Unlock()
			return &c, nil, true
		}
		if len(wr.frames) > 0 {
			f := wr.frames[0]
			wr.frames[0] = nil
			wr.frames = wr.frames[1:]
			if len(wr.frames) == 0 {
				wr.frames = nil
			}
			wr.queuedBytes -= int64(len(f))
			wr.mu.Unlock()
			return nil, f, true
		}
		wr.mu.Unlock()
		<-wr.notify
	}
}

// wsActionPool bounds per-connection concurrent ExecuteJSON invocations.
type wsActionPool struct {
	ctx        context.Context
	maxWorkers int
	be         Backend
	writer     *wsConnWriter
	log        *obs.Logger
	jobs       chan []byte

	mu      sync.Mutex
	started int
	wg      sync.WaitGroup
}

func newWSActionPool(ctx context.Context, maxWorkers int, be Backend, writer *wsConnWriter, log *obs.Logger) *wsActionPool {
	if maxWorkers <= 0 {
		maxWorkers = DefaultWSActionWorkers
	}
	queueCap := maxWorkers * 8
	if queueCap < 32 {
		queueCap = 32
	}
	return &wsActionPool{
		ctx:        ctx,
		maxWorkers: maxWorkers,
		be:         be,
		writer:     writer,
		log:        log,
		jobs:       make(chan []byte, queueCap),
	}
}

func (p *wsActionPool) submit(raw []byte) bool {
	if p.ctx.Err() != nil {
		return false
	}
	p.ensureWorker()
	cp := append([]byte(nil), raw...)
	select {
	case p.jobs <- cp:
		return true
	case <-p.ctx.Done():
		return false
	default:
		return false
	}
}

func (p *wsActionPool) ensureWorker() {
	p.mu.Lock()
	if p.started >= p.maxWorkers {
		p.mu.Unlock()
		return
	}
	p.started++
	p.wg.Add(1)
	p.mu.Unlock()

	go func() {
		defer p.wg.Done()
		for {
			select {
			case <-p.ctx.Done():
				return
			case raw := <-p.jobs:
				p.runOne(raw)
			}
		}
	}()
}

func (p *wsActionPool) runOne(raw []byte) {
	var head struct {
		Action string `json:"action"`
	}
	_ = json.Unmarshal(raw, &head)
	started := time.Now()
	res := p.be.ExecuteJSON(p.ctx, raw)
	if p.log != nil {
		p.log.Debugf("ws action %s bytes=%d retcode=%d wording=%q took=%s",
			head.Action, len(raw), res.Retcode, res.Wording, time.Since(started).Round(time.Millisecond))
	}
	if len(res.Echo) == 0 {
		if echo := extractEcho(raw); len(echo) > 0 {
			res = res.WithEcho(echo)
		}
	}
	if out, err := json.Marshal(res); err == nil {
		_ = p.writer.sendText(out)
	}
}

func (p *wsActionPool) wait() {
	p.wg.Wait()
}
