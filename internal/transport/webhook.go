package transport

// webhook.go — outbound OneBot v11 HTTP POST webhook reporter (kind: http-client).
//
// Subscribes to the backend event stream, buffers events in a bounded
// drop-oldest ring buffer, delivers them with bounded per-hook concurrency,
// signs payloads with HMAC-SHA1 when an access token is configured, and
// dispatches non-empty HTTP 200 JSON responses through .handle_quick_operation.

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"obrt/internal/netsec"
	"obrt/internal/obs"
)

const (
	DefaultWebhookTimeout       = 5 * time.Second
	MinWebhookTimeout           = 500 * time.Millisecond
	MaxWebhookTimeout           = 60 * time.Second
	DefaultWebhookQueueSize     = 256
	DefaultWebhookConcurrency   = 4
	WebhookMaxResponseBytes     = 1 << 20 // 1 MiB
	webhookBackpressureThrottle = 10 * time.Second
	webhookQuickOpMaxConcurrent = 16
	webhookQuickOpTimeout       = 30 * time.Second
)

// WebhookConfig configures one HTTP POST webhook target.
type WebhookConfig struct {
	Target        string
	ReportURL     string
	AccessToken   string
	SelfID        int64
	MessageFormat string
	Timeout       time.Duration
	MaxQueue      int
	Concurrency   int
}

// WebhookClient delivers OneBot v11 events to one HTTP POST endpoint.
type WebhookClient struct {
	cfg        WebhookConfig
	target     string
	safeTarget string
	timeout    time.Duration
	maxQueue   int
	workers    int
	be         Backend
	log        *obs.Logger
	client     *http.Client
	now        func() time.Time

	mu     sync.RWMutex
	status string
	detail string

	runMu    sync.Mutex
	started  bool
	ctx      context.Context
	cancel   context.CancelFunc
	subStop  func()
	wg       sync.WaitGroup
	quickSem chan struct{}

	qMu              sync.Mutex
	qBuf             [][]byte
	qHead            int
	qCount           int
	qClosed          bool
	notifyCh         chan struct{}
	lastDropWarn     time.Time
	droppedSinceWarn int64

	sentCount    atomic.Int64
	failedCount  atomic.Int64
	droppedCount atomic.Int64
}

// NewWebhook builds a new HTTP POST webhook reporter.
func NewWebhook(cfg WebhookConfig, be Backend, log *obs.Logger) *WebhookClient {
	target := strings.TrimSpace(cfg.Target)
	if target == "" {
		target = strings.TrimSpace(cfg.ReportURL)
	}
	timeout := clampWebhookTimeout(cfg.Timeout)
	maxQueue := cfg.MaxQueue
	if maxQueue <= 0 {
		maxQueue = DefaultWebhookQueueSize
	}
	workers := cfg.Concurrency
	if workers <= 0 {
		workers = DefaultWebhookConcurrency
	}
	if log != nil {
		log = log.Scope("onebot.webhook")
	}
	return &WebhookClient{
		cfg:        cfg,
		target:     target,
		safeTarget: safeURLForLog(target),
		timeout:    timeout,
		maxQueue:   maxQueue,
		workers:    workers,
		be:         be,
		log:        log,
		now:        time.Now,
		status:     StatusDisabled,
		detail:     "stopped",
	}
}

func clampWebhookTimeout(d time.Duration) time.Duration {
	if d <= 0 {
		return DefaultWebhookTimeout
	}
	if d < MinWebhookTimeout {
		return MinWebhookTimeout
	}
	if d > MaxWebhookTimeout {
		return MaxWebhookTimeout
	}
	return d
}

// Target returns the sanitized webhook URL suitable for display or logs.
func (w *WebhookClient) Target() string { return w.safeTarget }

// Stats returns cumulative delivery counters for diagnostics and tests.
func (w *WebhookClient) Stats() (sent, failed, dropped int64) {
	return w.sentCount.Load(), w.failedCount.Load(), w.droppedCount.Load()
}

// Start validates the webhook URL, subscribes to backend events, and launches workers.
func (w *WebhookClient) Start() error {
	w.runMu.Lock()
	defer w.runMu.Unlock()
	if w.started {
		return nil
	}
	if w.target == "" {
		w.setStatus(StatusDown, "webhook target is required")
		return fmt.Errorf("transport: webhook target is required")
	}
	policy := netsec.URLPolicy{AllowPrivate: true}
	if _, err := netsec.ValidateRemoteURL(w.target, policy); err != nil {
		w.setStatus(StatusDown, "invalid webhook target: "+err.Error())
		return fmt.Errorf("transport: webhook target invalid: %w", err)
	}
	if w.client == nil {
		w.client = netsec.NewWebhookHTTPClient(w.timeout, policy)
	}

	ctx, cancel := context.WithCancel(context.Background())
	w.ctx = ctx
	w.cancel = cancel
	w.quickSem = make(chan struct{}, webhookQuickOpMaxConcurrent)

	w.qMu.Lock()
	w.qBuf = make([][]byte, w.maxQueue)
	w.qHead = 0
	w.qCount = 0
	w.qClosed = false
	w.droppedSinceWarn = 0
	w.notifyCh = make(chan struct{}, 1)
	w.qMu.Unlock()

	var ch <-chan []byte
	var subCancel func()
	if w.be != nil {
		ch, subCancel = w.be.SubscribeFormat(w.maxQueue, w.cfg.MessageFormat)
	}
	w.subStop = subCancel
	w.started = true
	w.setStatus(StatusOK, "reporting "+w.safeTarget)
	if w.log != nil {
		w.log.Infof("webhook started target=%s timeout=%s concurrency=%d queue=%d",
			w.safeTarget, w.timeout, w.workers, w.maxQueue)
	}

	if ch != nil {
		w.wg.Add(1)
		go func() {
			defer w.wg.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case frame, ok := <-ch:
					if !ok {
						return
					}
					w.enqueue(frame)
				}
			}
		}()
	}

	for i := 0; i < w.workers; i++ {
		w.wg.Add(1)
		go func() {
			defer w.wg.Done()
			w.workerLoop(ctx)
		}()
	}
	return nil
}

// Stop cancels all in-flight HTTP requests, unsubscribes from backend events,
// and waits for workers to exit within ctx.
func (w *WebhookClient) Stop(ctx context.Context) error {
	w.runMu.Lock()
	if !w.started {
		w.runMu.Unlock()
		w.setStatus(StatusDisabled, "stopped")
		return nil
	}
	cancel := w.cancel
	subStop := w.subStop
	w.started = false
	w.cancel = nil
	w.subStop = nil
	w.runMu.Unlock()

	w.qMu.Lock()
	w.qClosed = true
	for i := range w.qBuf {
		w.qBuf[i] = nil
	}
	w.qHead = 0
	w.qCount = 0
	w.qMu.Unlock()

	if cancel != nil {
		cancel()
	}
	if subStop != nil {
		subStop()
	}
	if w.client != nil {
		w.client.CloseIdleConnections()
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

// Status returns the live thread-safe status of this webhook reporter.
func (w *WebhookClient) Status() AdapterStatus {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return AdapterStatus{
		Kind:   "http-client",
		Name:   "onebot-http-client",
		Status: w.status,
		Detail: w.detail,
	}
}

func (w *WebhookClient) setStatus(status, detail string) {
	w.mu.Lock()
	w.status = status
	w.detail = detail
	w.mu.Unlock()
}

func (w *WebhookClient) enqueue(payload []byte) {
	if len(payload) == 0 {
		return
	}
	w.qMu.Lock()
	if w.qClosed || len(w.qBuf) == 0 {
		w.qMu.Unlock()
		return
	}
	dropped := false
	if w.qCount == len(w.qBuf) {
		// Drop oldest buffered event to preserve fresh traffic under backpressure.
		w.qBuf[w.qHead] = nil
		w.qHead = (w.qHead + 1) % len(w.qBuf)
		w.qCount--
		dropped = true
		w.droppedSinceWarn++
		w.droppedCount.Add(1)
	}
	tail := (w.qHead + w.qCount) % len(w.qBuf)
	w.qBuf[tail] = payload
	w.qCount++

	var warnDrops int64
	if dropped {
		now := w.now()
		if w.lastDropWarn.IsZero() || now.Sub(w.lastDropWarn) >= webhookBackpressureThrottle {
			warnDrops = w.droppedSinceWarn
			w.droppedSinceWarn = 0
			w.lastDropWarn = now
		}
	}
	notifyCh := w.notifyCh
	qCap := len(w.qBuf)
	w.qMu.Unlock()

	if warnDrops > 0 && w.log != nil {
		w.log.Warnf("webhook %s queue full (%d), dropped %d oldest event(s)", w.safeTarget, qCap, warnDrops)
	}
	select {
	case notifyCh <- struct{}{}:
	default:
	}
}

func (w *WebhookClient) dequeue() ([]byte, bool) {
	w.qMu.Lock()
	if w.qClosed || w.qCount == 0 {
		w.qMu.Unlock()
		return nil, false
	}
	item := w.qBuf[w.qHead]
	w.qBuf[w.qHead] = nil
	w.qHead = (w.qHead + 1) % len(w.qBuf)
	w.qCount--
	hasMore := w.qCount > 0
	notifyCh := w.notifyCh
	w.qMu.Unlock()

	if hasMore {
		select {
		case notifyCh <- struct{}{}:
		default:
		}
	}
	return item, true
}

func (w *WebhookClient) workerLoop(ctx context.Context) {
	for {
		if item, ok := w.dequeue(); ok {
			if ctx.Err() != nil {
				return
			}
			w.postEvent(ctx, item)
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-w.notifyCh:
		}
	}
}

func (w *WebhookClient) postEvent(ctx context.Context, payload []byte) {
	reqCtx, cancel := context.WithTimeout(ctx, w.timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, w.target, bytes.NewReader(payload))
	if err != nil {
		w.recordFailure("build request failed: " + err.Error())
		return
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("User-Agent", "obrt/1.0")
	req.Header.Set("X-Self-ID", strconv.FormatInt(w.resolveSelfID(payload), 10))
	if w.cfg.AccessToken != "" {
		req.Header.Set("X-Signature", computeWebhookSignature(w.cfg.AccessToken, payload))
	}

	resp, err := w.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		w.recordFailure("post failed: " + sanitizeNetErr(err, w.target, w.safeTarget))
		if w.log != nil {
			w.log.Warnf("webhook post %s failed: %s", w.safeTarget, sanitizeNetErr(err, w.target, w.safeTarget))
		}
		return
	}
	defer resp.Body.Close()

	// Redirects are explicitly disabled via CheckRedirect returning ErrUseLastResponse.
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		msg := fmt.Sprintf("redirect blocked (http %d)", resp.StatusCode)
		w.recordFailure(msg)
		if w.log != nil {
			w.log.Warnf("webhook %s %s", w.safeTarget, msg)
		}
		return
	}

	if resp.StatusCode == http.StatusOK {
		body, rerr := io.ReadAll(io.LimitReader(resp.Body, WebhookMaxResponseBytes+1))
		if rerr != nil {
			if ctx.Err() != nil {
				return
			}
			w.recordFailure("read response failed: " + rerr.Error())
			if w.log != nil {
				w.log.Warnf("webhook %s read response failed: %v", w.safeTarget, rerr)
			}
			return
		}
		w.recordSuccess()
		if int64(len(body)) > WebhookMaxResponseBytes {
			if w.log != nil {
				w.log.Warnf("webhook %s response exceeded %d bytes; quick operation skipped", w.safeTarget, WebhookMaxResponseBytes)
			}
			return
		}
		w.maybeDispatchQuickOp(ctx, payload, body)
		return
	}

	// OneBot v11 HTTP POST allows 204 No Content (and 2xx) to acknowledge
	// receipt without triggering a quick operation.
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		w.recordSuccess()
		return
	}

	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	msg := fmt.Sprintf("http %d", resp.StatusCode)
	w.recordFailure(msg)
	if w.log != nil {
		w.log.Warnf("webhook %s returned %s", w.safeTarget, msg)
	}
}

func (w *WebhookClient) maybeDispatchQuickOp(ctx context.Context, eventRaw, respBody []byte) {
	if w.be == nil {
		return
	}
	trimmed := bytes.TrimSpace(respBody)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return
	}
	var op map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &op); err != nil || len(op) == 0 {
		return
	}

	// Preserve raw event context and operation as standard OneBot v11 action payload.
	reqBytes, err := json.Marshal(struct {
		Action string `json:"action"`
		Params struct {
			Context   json.RawMessage `json:"context"`
			Operation json.RawMessage `json:"operation"`
		} `json:"params"`
	}{
		Action: ".handle_quick_operation",
		Params: struct {
			Context   json.RawMessage `json:"context"`
			Operation json.RawMessage `json:"operation"`
		}{
			Context:   json.RawMessage(append([]byte(nil), eventRaw...)),
			Operation: json.RawMessage(append([]byte(nil), trimmed...)),
		},
	})
	if err != nil {
		return
	}

	select {
	case w.quickSem <- struct{}{}:
	case <-ctx.Done():
		return
	default:
		if w.log != nil {
			w.log.Warnf("webhook %s quick operation concurrency limit reached; dropped", w.safeTarget)
		}
		return
	}

	w.wg.Add(1)
	go func() {
		defer w.wg.Done()
		defer func() { <-w.quickSem }()
		opCtx, cancel := context.WithTimeout(ctx, webhookQuickOpTimeout)
		defer cancel()
		res := w.be.ExecuteJSON(opCtx, reqBytes)
		if res.Failed() && w.log != nil {
			w.log.Warnf("webhook %s quick operation failed retcode=%d wording=%q",
				w.safeTarget, res.Retcode, res.Wording)
		}
	}()
}

func (w *WebhookClient) resolveSelfID(payload []byte) int64 {
	var head struct {
		SelfID json.RawMessage `json:"self_id"`
	}
	if json.Unmarshal(payload, &head) == nil && len(head.SelfID) > 0 {
		s := strings.Trim(strings.TrimSpace(string(head.SelfID)), `"`)
		if id, err := strconv.ParseInt(s, 10, 64); err == nil && id > 0 {
			return id
		}
	}
	if w.be != nil {
		if id := w.be.SelfID(); id > 0 {
			return id
		}
	}
	return w.cfg.SelfID
}

func (w *WebhookClient) recordSuccess() {
	sent := w.sentCount.Add(1)
	dropped := w.droppedCount.Load()
	detail := fmt.Sprintf("reporting %s · sent=%d", w.safeTarget, sent)
	if dropped > 0 {
		detail = fmt.Sprintf("%s dropped=%d", detail, dropped)
	}
	w.setStatus(StatusOK, detail)
}

func (w *WebhookClient) recordFailure(reason string) {
	failed := w.failedCount.Add(1)
	w.setStatus(StatusDown, fmt.Sprintf("%s (failed=%d)", reason, failed))
}

func computeWebhookSignature(secret string, body []byte) string {
	mac := hmac.New(sha1.New, []byte(secret))
	_, _ = mac.Write(body)
	return "sha1=" + hex.EncodeToString(mac.Sum(nil))
}

// sanitizeNetErr replaces any raw target URL (which could contain query tokens)
// embedded inside a net/http error string with the sanitized URL.
func sanitizeNetErr(err error, rawTarget, safeTarget string) string {
	msg := err.Error()
	if rawTarget != "" && rawTarget != safeTarget {
		msg = strings.ReplaceAll(msg, rawTarget, safeTarget)
	}
	return msg
}
