package transport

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
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"obrt/internal/model"
	"obrt/internal/obs"
)

type webhookMockBackend struct {
	mu           sync.Mutex
	selfID       atomic.Int64
	subs         []chan []byte
	lastFormat   string
	execCalls    [][]byte
	execCh       chan []byte
	execHandler  func(ctx context.Context, raw []byte) model.ActionResult
}

func newWebhookMockBackend(selfID int64) *webhookMockBackend {
	b := &webhookMockBackend{
		execCh: make(chan []byte, 32),
	}
	b.selfID.Store(selfID)
	return b
}

func (b *webhookMockBackend) ExecuteJSON(ctx context.Context, raw []byte) model.ActionResult {
	cp := append([]byte(nil), raw...)
	b.mu.Lock()
	b.execCalls = append(b.execCalls, cp)
	h := b.execHandler
	b.mu.Unlock()
	select {
	case b.execCh <- cp:
	default:
	}
	if h != nil {
		return h(ctx, cp)
	}
	return model.OK(nil)
}

func (b *webhookMockBackend) Subscribe(buf int) (<-chan []byte, func()) {
	return b.SubscribeFormat(buf, "array")
}

func (b *webhookMockBackend) SubscribeFormat(buf int, format string) (<-chan []byte, func()) {
	if buf <= 0 {
		buf = 16
	}
	ch := make(chan []byte, buf)
	b.mu.Lock()
	b.lastFormat = format
	b.subs = append(b.subs, ch)
	b.mu.Unlock()
	var once sync.Once
	cancel := func() {
		once.Do(func() {
			b.mu.Lock()
			for i, s := range b.subs {
				if s == ch {
					b.subs = append(b.subs[:i], b.subs[i+1:]...)
					break
				}
			}
			b.mu.Unlock()
			close(ch)
		})
	}
	return ch, cancel
}

func (b *webhookMockBackend) Emit(raw []byte) {
	b.mu.Lock()
	subs := append([]chan []byte(nil), b.subs...)
	b.mu.Unlock()
	for _, ch := range subs {
		ch <- append([]byte(nil), raw...)
	}
}

func (b *webhookMockBackend) LifecycleFrame(string) []byte      { return nil }
func (b *webhookMockBackend) SelfID() int64                     { return b.selfID.Load() }
func (b *webhookMockBackend) StatusTuple() (bool, bool, int64)  { return true, true, 1 }

func TestWebhookDeliveryHeadersSignatureAndQuickOp(t *testing.T) {
	type receivedReq struct {
		contentType string
		selfID      string
		signature   string
		body        []byte
	}
	gotCh := make(chan receivedReq, 8)
	var mode atomic.Int32 // 0=200 quickop, 1=204 no content, 2=200 empty {}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		gotCh <- receivedReq{
			contentType: r.Header.Get("Content-Type"),
			selfID:      r.Header.Get("X-Self-ID"),
			signature:   r.Header.Get("X-Signature"),
			body:        body,
		}
		switch mode.Load() {
		case 0:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"reply":"hello back","at_sender":true}`))
		case 1:
			w.WriteHeader(http.StatusNoContent)
		case 2:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer srv.Close()

	be := newWebhookMockBackend(22222)
	secret := "my-webhook-secret"
	wh := NewWebhook(WebhookConfig{
		ReportURL:     srv.URL + "/hook",
		AccessToken:   secret,
		SelfID:        11111,
		MessageFormat: "string",
	}, be, nil)

	if err := wh.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() { _ = wh.Stop(context.Background()) }()

	be.mu.Lock()
	gotFmt := be.lastFormat
	be.mu.Unlock()
	if gotFmt != "string" {
		t.Fatalf("expected MessageFormat string, got %q", gotFmt)
	}

	// Event 1: explicit self_id in payload takes priority over backend & config.
	ev1 := []byte(`{"post_type":"message","message_type":"group","self_id":33333,"group_id":9001,"raw_message":"ping"}`)
	be.Emit(ev1)

	select {
	case req := <-gotCh:
		if req.contentType != "application/json; charset=utf-8" {
			t.Fatalf("content-type=%q", req.contentType)
		}
		if req.selfID != "33333" {
			t.Fatalf("X-Self-ID=%q want 33333", req.selfID)
		}
		mac := hmac.New(sha1.New, []byte(secret))
		mac.Write(ev1)
		wantSig := "sha1=" + hex.EncodeToString(mac.Sum(nil))
		if req.signature != wantSig {
			t.Fatalf("X-Signature=%q want %q", req.signature, wantSig)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("webhook never received event 1")
	}

	// Verify quick operation dispatch through ExecuteJSON.
	select {
	case raw := <-be.execCh:
		var env struct {
			Action string `json:"action"`
			Params struct {
				Context   map[string]any `json:"context"`
				Operation map[string]any `json:"operation"`
			} `json:"params"`
		}
		if err := json.Unmarshal(raw, &env); err != nil {
			t.Fatalf("unmarshal quick op: %v (%s)", err, string(raw))
		}
		if env.Action != ".handle_quick_operation" {
			t.Fatalf("action=%q want .handle_quick_operation", env.Action)
		}
		if env.Params.Context["group_id"].(float64) != 9001 {
			t.Fatalf("context=%+v", env.Params.Context)
		}
		if env.Params.Operation["reply"] != "hello back" || env.Params.Operation["at_sender"] != true {
			t.Fatalf("operation=%+v", env.Params.Operation)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("quick operation not dispatched")
	}

	// Event 2: no self_id in payload -> uses dynamic be.SelfID() (22222); 204 triggers no quick op.
	mode.Store(1)
	ev2 := []byte(`{"post_type":"notice","notice_type":"group_increase"}`)
	be.Emit(ev2)

	select {
	case req := <-gotCh:
		if req.selfID != "22222" {
			t.Fatalf("X-Self-ID=%q want 22222 from dynamic backend", req.selfID)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("webhook never received event 2")
	}

	// Event 3: empty JSON object {} must not trigger quick op.
	mode.Store(2)
	be.Emit([]byte(`{"post_type":"meta_event"}`))
	select {
	case <-gotCh:
	case <-time.After(3 * time.Second):
		t.Fatal("webhook never received event 3")
	}

	select {
	case extra := <-be.execCh:
		t.Fatalf("unexpected quick op dispatched: %s", string(extra))
	case <-time.After(150 * time.Millisecond):
	}

	st := wh.Status()
	if st.Status != StatusOK || st.Kind != "http-client" {
		t.Fatalf("unexpected status: %+v", st)
	}
}

func TestWebhookRejectsInvalidURLAndBlocksRedirects(t *testing.T) {
	be := newWebhookMockBackend(10001)
	badTargets := []string{
		"",
		"ftp://127.0.0.1:8080/hook",
		"file:///etc/passwd",
		"http://127.0.0.1:8080/hook\r\nX-Injected: 1",
		"http://user:pass@127.0.0.1:8080/hook",
	}
	for _, target := range badTargets {
		wh := NewWebhook(WebhookConfig{Target: target}, be, nil)
		if err := wh.Start(); err == nil {
			_ = wh.Stop(context.Background())
			t.Fatalf("expected Start to reject invalid webhook URL %q", target)
		}
		if st := wh.Status(); st.Status != StatusDown {
			t.Fatalf("expected StatusDown for %q, got %+v", target, st)
		}
	}

	// Redirect destination must never be reached.
	var redirectTargetHits atomic.Int32
	finalSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirectTargetHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer finalSrv.Close()

	var redirectHits atomic.Int32
	redirSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirectHits.Add(1)
		http.Redirect(w, r, finalSrv.URL, http.StatusFound)
	}))
	defer redirSrv.Close()

	var logBuf bytes.Buffer
	logger := obs.New(obs.Warn, 100, &logBuf)
	wh := NewWebhook(WebhookConfig{
		Target: redirSrv.URL + "/hook?access_token=topsecret_query_token",
	}, be, logger)
	if err := wh.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() { _ = wh.Stop(context.Background()) }()

	be.Emit([]byte(`{"post_type":"message","self_id":10001}`))

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		_, failed, _ := wh.Stats()
		if failed >= 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if redirectHits.Load() != 1 {
		t.Fatalf("redirectHits=%d want 1", redirectHits.Load())
	}
	if redirectTargetHits.Load() != 0 {
		t.Fatalf("redirect target must never be followed, got %d hits", redirectTargetHits.Load())
	}
	if st := wh.Status(); st.Status != StatusDown || strings.Contains(st.Detail, "topsecret_query_token") {
		t.Fatalf("unexpected status or leaked token: %+v", st)
	}
	if strings.Contains(logBuf.String(), "topsecret_query_token") {
		t.Fatalf("webhook logs leaked query token: %s", logBuf.String())
	}
}

func TestWebhookSkipsOversizedQuickOpResponse(t *testing.T) {
	gotCh := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		// Slightly over 1 MiB valid JSON object.
		_, _ = w.Write([]byte(`{"reply":"` + strings.Repeat("a", WebhookMaxResponseBytes) + `"}`))
		gotCh <- struct{}{}
	}))
	defer srv.Close()

	be := newWebhookMockBackend(10001)
	wh := NewWebhook(WebhookConfig{Target: srv.URL}, be, nil)
	if err := wh.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() { _ = wh.Stop(context.Background()) }()

	be.Emit([]byte(`{"post_type":"message","self_id":10001}`))
	select {
	case <-gotCh:
	case <-time.After(3 * time.Second):
		t.Fatal("webhook did not deliver")
	}

	select {
	case raw := <-be.execCh:
		t.Fatalf("oversized >1MiB response must not dispatch quick op: %s", string(raw))
	case <-time.After(150 * time.Millisecond):
	}
}

func TestWebhookBackpressureDropOldestConcurrencyAndThrottledWarn(t *testing.T) {
	gate := make(chan struct{})
	var inFlight atomic.Int32
	var maxSeen atomic.Int32
	var recMu sync.Mutex
	var received []int

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := inFlight.Add(1)
		for {
			prev := maxSeen.Load()
			if cur <= prev || maxSeen.CompareAndSwap(prev, cur) {
				break
			}
		}
		defer inFlight.Add(-1)

		var payload struct {
			Seq int `json:"seq"`
		}
		_ = json.NewDecoder(r.Body).Decode(&payload)
		<-gate
		recMu.Lock()
		received = append(received, payload.Seq)
		recMu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	var logBuf bytes.Buffer
	var logMu sync.Mutex
	logger := obs.New(obs.Warn, 100, &syncWriter{mu: &logMu, w: &logBuf})

	var clkMu sync.Mutex
	curTime := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	be := newWebhookMockBackend(10001)
	wh := NewWebhook(WebhookConfig{
		Target:      srv.URL,
		MaxQueue:    8,
		Concurrency: 4,
		Timeout:     5 * time.Second,
	}, be, logger)
	wh.now = func() time.Time {
		clkMu.Lock()
		defer clkMu.Unlock()
		return curTime
	}

	if err := wh.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() { _ = wh.Stop(context.Background()) }()

	// Saturate all 4 workers first.
	for i := 1; i <= 4; i++ {
		wh.enqueue([]byte(fmt.Sprintf(`{"seq":%d}`, i)))
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && inFlight.Load() < 4 {
		time.Sleep(5 * time.Millisecond)
	}
	if inFlight.Load() != 4 {
		t.Fatalf("expected 4 concurrent in-flight deliveries, got %d", inFlight.Load())
	}

	// Enqueue 16 more events into queue of size 8 -> oldest 8 (seqs 5..12) must drop,
	// newest 8 (seqs 13..20) must survive.
	for i := 5; i <= 14; i++ {
		wh.enqueue([]byte(fmt.Sprintf(`{"seq":%d}`, i)))
	}
	// Advance clock by 5s (< 10s throttle): still should not emit a second warning.
	clkMu.Lock()
	curTime = curTime.Add(5 * time.Second)
	clkMu.Unlock()
	for i := 15; i <= 18; i++ {
		wh.enqueue([]byte(fmt.Sprintf(`{"seq":%d}`, i)))
	}
	// Advance clock past 10s throttle: next drops must emit second throttled warning.
	clkMu.Lock()
	curTime = curTime.Add(6 * time.Second)
	clkMu.Unlock()
	for i := 19; i <= 20; i++ {
		wh.enqueue([]byte(fmt.Sprintf(`{"seq":%d}`, i)))
	}

	close(gate)

	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		sent, _, dropped := wh.Stats()
		if sent+dropped == 20 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	sent, failed, dropped := wh.Stats()
	if failed != 0 || sent != 12 || dropped != 8 {
		t.Fatalf("stats sent=%d failed=%d dropped=%d want sent=12 failed=0 dropped=8", sent, failed, dropped)
	}
	if maxSeen.Load() > 4 {
		t.Fatalf("concurrency exceeded cap 4: maxSeen=%d", maxSeen.Load())
	}

	recMu.Lock()
	seen := make(map[int]bool, len(received))
	for _, s := range received {
		seen[s] = true
	}
	recMu.Unlock()
	for seq := 13; seq <= 20; seq++ {
		if !seen[seq] {
			t.Fatalf("newest event seq=%d was lost; received=%v", seq, received)
		}
	}
	for seq := 5; seq <= 12; seq++ {
		if seen[seq] {
			t.Fatalf("oldest event seq=%d should have been dropped; received=%v", seq, received)
		}
	}

	logMu.Lock()
	warns := strings.Count(logBuf.String(), "queue full")
	logMu.Unlock()
	if warns != 2 {
		t.Fatalf("expected 2 throttled backpressure warnings across 11s window, got %d (log=%s)", warns, logBuf.String())
	}
}

func TestWebhookStopCancelsInFlightRequests(t *testing.T) {
	startedCh := make(chan struct{}, 1)
	canceledCh := make(chan struct{}, 1)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Drain the request body so net/http activates background close detection
		// and cancels r.Context() as soon as the client aborts the TCP socket.
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case startedCh <- struct{}{}:
		default:
		}
		<-r.Context().Done()
		select {
		case canceledCh <- struct{}{}:
		default:
		}
	}))
	defer srv.Close()

	be := newWebhookMockBackend(10001)
	wh := NewWebhook(WebhookConfig{
		Target:  srv.URL,
		Timeout: 30 * time.Second,
	}, be, nil)
	if err := wh.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}

	be.Emit([]byte(`{"post_type":"message","self_id":10001}`))
	select {
	case <-startedCh:
	case <-time.After(3 * time.Second):
		t.Fatal("request never reached server")
	}

	stopBegin := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := wh.Stop(ctx); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if time.Since(stopBegin) > time.Second {
		t.Fatalf("Stop took too long to cancel in-flight request: %s", time.Since(stopBegin))
	}
	select {
	case <-canceledCh:
	case <-time.After(time.Second):
		t.Fatal("in-flight HTTP request context was not canceled on Stop")
	}
	if st := wh.Status(); st.Status != StatusDisabled {
		t.Fatalf("expected StatusDisabled after Stop, got %+v", st)
	}
}

func TestWebhookTimeoutClampProperty(t *testing.T) {
	cases := []struct {
		in   time.Duration
		want time.Duration
	}{
		{-5 * time.Second, DefaultWebhookTimeout},
		{0, DefaultWebhookTimeout},
		{1 * time.Millisecond, MinWebhookTimeout},
		{499 * time.Millisecond, MinWebhookTimeout},
		{500 * time.Millisecond, 500 * time.Millisecond},
		{5 * time.Second, 5 * time.Second},
		{60 * time.Second, 60 * time.Second},
		{120 * time.Second, MaxWebhookTimeout},
	}
	for _, tc := range cases {
		if got := clampWebhookTimeout(tc.in); got != tc.want {
			t.Fatalf("clampWebhookTimeout(%s)=%s want %s", tc.in, got, tc.want)
		}
	}
}

type syncWriter struct {
	mu *sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}
