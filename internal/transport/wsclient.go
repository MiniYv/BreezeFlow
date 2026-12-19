package transport

// wsclient.go — outbound OneBot v11 reverse-WS client. Dials a remote ws
// endpoint (e.g. an AstrBot reverse server), pushes events from the same
// Backend subscription the server uses, and forwards inbound action frames
// through the same JSON executor. Reconnects with centered-jitter capped
// backoff and dynamically refreshes X-Self-ID when login identity changes.

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"obrt/internal/model"
	"obrt/internal/obs"
)

const (
	wsClientHandshakeTimeout  = 10 * time.Second
	wsClientMinBackoff        = 50 * time.Millisecond
	wsClientMaxBackoff        = 60 * time.Second
	wsClientSelfIDRefreshWait = 50 * time.Millisecond
	wsClientSelfIDPollDefault = 500 * time.Millisecond
)

type WSClientConfig struct {
	Target      string // ws://host:port[/path]
	AccessToken string
	Role        string // Api | Event | Universal
	MaxPayload  int64
	// SelfID is the fallback account number sent as X-Self-ID when the backend
	// has not reported a live self_id yet.
	SelfID int64
	// RetrySecond is the first reconnect delay, in seconds. Zero keeps the
	// built-in one second, which suits a loopback peer; a remote bot may want a
	// shorter or longer gap depending on how fast it comes back.
	RetrySecond int
	// MessageFormat is the render style this outbound peer expects.
	MessageFormat   string
	ReadTimeout     time.Duration
	ActionWorkers   int
	WriteQueueCap   int
	WriteQueueBytes int64
}

type WSClient struct {
	cfg                WSClientConfig
	safeTarget         string
	readTimeout        time.Duration
	actionWorkers      int
	writeQueueCap      int
	writeQueueBytes    int64
	be                 Backend
	log                *obs.Logger
	mu                 sync.RWMutex
	status             string
	detail             string
	conns              atomic.Int64
	runMu              sync.Mutex
	cancel             context.CancelFunc
	wg                 sync.WaitGroup
	connMu             sync.Mutex
	conn               *websocket.Conn
	baseBackoff        time.Duration
	randFloat          func() float64
	selfIDPollInterval time.Duration
}

type dialOutcome struct {
	connected     bool
	refreshSelfID bool
	err           error
}

func NewWSClient(cfg WSClientConfig, be Backend, log *obs.Logger) *WSClient {
	if cfg.Role == "" {
		cfg.Role = "Universal"
	}
	if cfg.MaxPayload <= 0 {
		cfg.MaxPayload = DefaultWSMaxPayload
	}
	if cfg.ReadTimeout <= 0 {
		cfg.ReadTimeout = 90 * time.Second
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
	if !strings.Contains(cfg.Target, "://") {
		cfg.Target = "ws://" + cfg.Target
	}
	base := time.Second
	if cfg.RetrySecond > 0 {
		base = time.Duration(cfg.RetrySecond) * time.Second
	}
	if log != nil {
		log = log.Scope("onebot.ws-client")
	}
	return &WSClient{
		cfg:                cfg,
		safeTarget:         safeURLForLog(cfg.Target),
		readTimeout:        cfg.ReadTimeout,
		actionWorkers:      cfg.ActionWorkers,
		writeQueueCap:      cfg.WriteQueueCap,
		writeQueueBytes:    cfg.WriteQueueBytes,
		be:                 be,
		log:                log,
		status:             StatusDisabled,
		detail:             "stopped",
		baseBackoff:        base,
		randFloat:          rand.Float64,
		selfIDPollInterval: wsClientSelfIDPollDefault,
	}
}

func (w *WSClient) Target() string { return w.safeTarget }

func (w *WSClient) Start() error {
	w.runMu.Lock()
	defer w.runMu.Unlock()
	if w.cancel != nil {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	w.cancel = cancel
	w.setStatus("pending", "dialing "+w.safeTarget)
	w.wg.Add(1)
	go func() {
		defer w.wg.Done()
		w.run(ctx)
	}()
	if w.log != nil {
		w.log.Debugf("client started target=%s role=%s", w.safeTarget, w.cfg.Role)
	}
	return nil
}

func (w *WSClient) Stop(ctx context.Context) error {
	w.runMu.Lock()
	cancel := w.cancel
	w.cancel = nil
	w.runMu.Unlock()

	if cancel != nil {
		cancel()
	}
	w.connMu.Lock()
	conn := w.conn
	w.conn = nil
	w.connMu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}

	done := make(chan struct{})
	go func() {
		w.wg.Wait()
		close(done)
	}()
	var waitErr error
	if ctx != nil {
		select {
		case <-done:
		case <-ctx.Done():
			waitErr = ctx.Err()
		}
	} else {
		<-done
	}
	w.setStatus(StatusDisabled, "stopped")
	return waitErr
}

// Status returns the thread-safe live adapter status.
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

func (w *WSClient) currentSelfID() int64 {
	if w.be != nil {
		if id := w.be.SelfID(); id > 0 {
			return id
		}
	}
	return w.cfg.SelfID
}

// computeReconnectBackoff calculates exponential backoff with centered jitter
// in [0.75, 1.25], clamped to [50ms, 60s], while respecting the configured base.
func computeReconnectBackoff(base time.Duration, attempt int, randFloat float64) time.Duration {
	if base <= 0 {
		base = time.Second
	}
	if base > wsClientMaxBackoff {
		base = wsClientMaxBackoff
	}
	if attempt < 0 {
		attempt = 0
	}
	if attempt > 20 {
		attempt = 20
	}
	exp := base
	for i := 0; i < attempt; i++ {
		if exp >= wsClientMaxBackoff/2 {
			exp = wsClientMaxBackoff
			break
		}
		exp *= 2
	}
	if exp > wsClientMaxBackoff {
		exp = wsClientMaxBackoff
	}
	if randFloat < 0 {
		randFloat = 0
	} else if randFloat > 1 {
		randFloat = 1
	}
	factor := 0.75 + randFloat*0.5
	delay := time.Duration(math.Round(float64(exp) * factor))
	if delay < wsClientMinBackoff {
		delay = wsClientMinBackoff
	}
	if delay > wsClientMaxBackoff {
		delay = wsClientMaxBackoff
	}
	return delay
}

func (w *WSClient) nextBackoff(attempt int) time.Duration {
	rf := 0.5
	if w.randFloat != nil {
		rf = w.randFloat()
	}
	return computeReconnectBackoff(w.baseBackoff, attempt, rf)
}

// run keeps one live connection, redialling with centered-jitter backoff until
// ctx ends. A healthy connection resets the retry exponent to 0 so future
// reconnects honor RetrySecond rather than staying pinned at the cap.
func (w *WSClient) run(ctx context.Context) {
	attempt := 0
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		out := w.dialOnce(ctx)
		if ctx.Err() != nil {
			return
		}
		if out.refreshSelfID {
			attempt = 0
			w.setStatus("pending", "refreshing X-Self-ID "+w.safeTarget)
			if w.log != nil {
				w.log.Infof("self_id changed, reconnecting %s in %s", w.safeTarget, wsClientSelfIDRefreshWait)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(wsClientSelfIDRefreshWait):
			}
			continue
		}

		if out.connected {
			// Healthy connection established previously: reset backoff exponent.
			attempt = 0
		}
		delay := w.nextBackoff(attempt)
		if !out.connected {
			attempt++
			w.setStatus(StatusDown, "dial failed: "+sanitizeNetErr(out.err, w.cfg.Target, w.safeTarget))
			if w.log != nil {
				w.log.Warnf("dial %s failed: %s (retry in %s)",
					w.safeTarget, sanitizeNetErr(out.err, w.cfg.Target, w.safeTarget), delay)
			}
		} else {
			if w.log != nil {
				w.log.Debugf("disconnected %s (retry in %s)", w.safeTarget, delay)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

func (w *WSClient) dialOnce(ctx context.Context) dialOutcome {
	header := http.Header{}
	if w.cfg.AccessToken != "" {
		header.Set("Authorization", "Bearer "+w.cfg.AccessToken)
	}
	// aiocqhttp (AstrBot) requires these handshake headers; without them the
	// server closes the connection right after the upgrade.
	header.Set("X-Client-Role", strings.ToLower(w.cfg.Role))
	connectedSelfID := w.currentSelfID()
	header.Set("X-Self-ID", strconv.FormatInt(connectedSelfID, 10))
	header.Set("User-Agent", "obrt/1.0")

	dialer := websocket.Dialer{
		ReadBufferSize:   4096,
		WriteBufferSize:  4096,
		HandshakeTimeout: wsClientHandshakeTimeout,
	}
	conn, _, err := dialer.DialContext(ctx, w.cfg.Target, header)
	if err != nil {
		return dialOutcome{connected: false, err: err}
	}
	w.connMu.Lock()
	w.conn = conn
	w.connMu.Unlock()
	conn.SetReadLimit(w.cfg.MaxPayload)
	w.conns.Add(1)
	defer w.conns.Add(-1)

	w.setStatus(StatusOK, "connected "+w.safeTarget)
	if w.log != nil {
		w.log.Debugf("connected %s role=%s self_id=%d maxPayload=%d",
			w.safeTarget, w.cfg.Role, connectedSelfID, w.cfg.MaxPayload)
	}
	refreshSelfID := w.serveConn(ctx, conn, connectedSelfID)
	if !refreshSelfID && ctx.Err() == nil {
		w.setStatus(StatusDown, "disconnected")
	}
	return dialOutcome{connected: true, refreshSelfID: refreshSelfID, err: fmt.Errorf("connection closed")}
}

func (w *WSClient) serveConn(parentCtx context.Context, conn *websocket.Conn, connectedSelfID int64) bool {
	ctx, cancel := context.WithCancel(parentCtx)

	var refreshNeeded atomic.Bool
	triggerSelfIDRefresh := func() bool {
		cur := w.currentSelfID()
		if cur > 0 && cur != connectedSelfID {
			if refreshNeeded.CompareAndSwap(false, true) {
				cancel()
				_ = conn.Close()
			}
			return true
		}
		return false
	}

	writer := newWSConnWriter(conn, w.writeQueueCap, w.writeQueueBytes, func(reason string) {
		if w.log != nil {
			w.log.Warnf("closing slow reverse ws %s: %s", w.safeTarget, reason)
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
		w.connMu.Lock()
		if w.conn == conn {
			w.conn = nil
		}
		w.connMu.Unlock()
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
		if !writer.sendText(frame) && w.log != nil {
			w.log.Warnf("lifecycle write failed")
		}
	}

	if w.cfg.Role != "Api" {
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
					if triggerSelfIDRefresh() {
						return
					}
					if !writer.sendText(frame) {
						return
					}
				}
			}
		}()
	}

	// Periodically watch for dynamic SelfID transitions (e.g. QR login completing
	// after the reverse WS connected with SelfID=0) and reconnect quickly so the
	// remote peer sees the real X-Self-ID header.
	pollInterval := w.selfIDPollInterval
	if pollInterval <= 0 {
		pollInterval = wsClientSelfIDPollDefault
	}
	go func() {
		t := time.NewTicker(pollInterval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if triggerSelfIDRefresh() {
					return
				}
			}
		}
	}()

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

	// Outbound ping keepalive: the reverse server closes idle connections.
	ticker := time.NewTicker(30 * time.Second)
	go func() {
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if !writer.sendControl(websocket.PingMessage, nil) {
					return
				}
			}
		}
	}()

	if w.cfg.Role != "Event" {
		actionPool = newWSActionPool(ctx, w.actionWorkers, w.be, writer, w.log)
	}

	for {
		select {
		case <-ctx.Done():
			return refreshNeeded.Load()
		default:
		}
		_, raw, err := conn.ReadMessage()
		if err != nil {
			if w.log != nil && !refreshNeeded.Load() && parentCtx.Err() == nil {
				w.log.Warnf("ws read ended: %v", err)
			}
			cancel()
			return refreshNeeded.Load()
		}
		// Any frame proves the peer is alive; the deadline set at connect time
		// would otherwise fire during a long or quiet period and kill an action.
		refreshReadDeadline()
		if w.cfg.Role == "Event" {
			res := model.Fail(model.RetBadRequest, "action rejected: event-only connection")
			if echo := extractEcho(raw); len(echo) > 0 {
				res = res.WithEcho(echo)
			}
			_ = writer.sendText(mustJSON(res))
			continue
		}
		if !actionPool.submit(raw) {
			res := model.Fail(model.RetFailed, "too many concurrent actions")
			if echo := extractEcho(raw); len(echo) > 0 {
				res = res.WithEcho(echo)
			}
			_ = writer.sendText(mustJSON(res))
		}
	}
}

func mustJSON(res model.ActionResult) []byte {
	raw, err := json.Marshal(res)
	if err != nil {
		return []byte(`{"status":"failed","retcode":1500}`)
	}
	return raw
}
