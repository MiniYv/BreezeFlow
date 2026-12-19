package transport

import (
	"context"
	"math"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"obrt/internal/model"
)

type idleBackend struct{}

func (idleBackend) ExecuteJSON(context.Context, []byte) model.ActionResult    { return model.OK(nil) }
func (idleBackend) Subscribe(int) (<-chan []byte, func())                     { return make(chan []byte), func() {} }
func (b idleBackend) SubscribeFormat(n int, _ string) (<-chan []byte, func()) { return b.Subscribe(n) }
func (idleBackend) LifecycleFrame(string) []byte                              { return nil }
func (idleBackend) SelfID() int64                                             { return 1 }
func (idleBackend) StatusTuple() (bool, bool, int64)                          { return true, true, 1 }

func TestWSClientStopClosesIdleSocket(t *testing.T) {
	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	accepted := make(chan *websocket.Conn, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		accepted <- conn
		_, _, _ = conn.ReadMessage()
		_ = conn.Close()
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	client := NewWSClient(WSClientConfig{Target: "ws://" + ln.Addr().String(), Role: "Api"}, idleBackend{}, nil)
	if err := client.Start(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-accepted:
	case <-time.After(2 * time.Second):
		t.Fatal("client did not connect")
	}
	if err := client.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		client.connMu.Lock()
		connected := client.conn != nil
		client.connMu.Unlock()
		if !connected {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("Stop left the websocket connection open")
}

func TestWSClientBackoffPropertyRespectsRetrySecondAndCenteredJitter(t *testing.T) {
	bases := []time.Duration{
		0,
		100 * time.Millisecond,
		time.Second,
		3 * time.Second,
		30 * time.Second,
		120 * time.Second,
	}
	rands := []float64{0.0, 0.25, 0.5, 0.75, 1.0}
	for _, base := range bases {
		effectiveBase := base
		if effectiveBase <= 0 {
			effectiveBase = time.Second
		}
		if effectiveBase > wsClientMaxBackoff {
			effectiveBase = wsClientMaxBackoff
		}
		for attempt := 0; attempt <= 25; attempt++ {
			exp := effectiveBase
			for i := 0; i < attempt && i < 20; i++ {
				if exp >= wsClientMaxBackoff/2 {
					exp = wsClientMaxBackoff
					break
				}
				exp *= 2
			}
			for _, rf := range rands {
				got := computeReconnectBackoff(base, attempt, rf)
				if got < wsClientMinBackoff || got > wsClientMaxBackoff {
					t.Fatalf("out of bounds: base=%s attempt=%d rf=%v got=%s", base, attempt, rf, got)
				}
				expected := time.Duration(math.Round(float64(exp) * (0.75 + rf*0.5)))
				if expected < wsClientMinBackoff {
					expected = wsClientMinBackoff
				}
				if expected > wsClientMaxBackoff {
					expected = wsClientMaxBackoff
				}
				if got != expected {
					t.Fatalf("mismatch base=%s attempt=%d rf=%v got=%s want=%s", base, attempt, rf, got, expected)
				}
			}
		}
	}
}

type dynamicSelfIDBackend struct {
	selfID atomic.Int64
}

func (b *dynamicSelfIDBackend) ExecuteJSON(context.Context, []byte) model.ActionResult {
	return model.OK(nil)
}
func (b *dynamicSelfIDBackend) Subscribe(int) (<-chan []byte, func()) {
	return make(chan []byte), func() {}
}
func (b *dynamicSelfIDBackend) SubscribeFormat(n int, _ string) (<-chan []byte, func()) {
	return b.Subscribe(n)
}
func (b *dynamicSelfIDBackend) LifecycleFrame(string) []byte      { return nil }
func (b *dynamicSelfIDBackend) SelfID() int64                     { return b.selfID.Load() }
func (b *dynamicSelfIDBackend) StatusTuple() (bool, bool, int64)  { return true, true, 1 }

func TestWSClientDynamicSelfIDRefreshAndBackoffReset(t *testing.T) {
	type acceptedConn struct {
		selfID string
		conn   *websocket.Conn
	}
	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	accepted := make(chan acceptedConn, 8)
	var rejectNext atomic.Int32

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if rejectNext.Load() > 0 {
			rejectNext.Add(-1)
			http.Error(w, "temporary unavailable", http.StatusServiceUnavailable)
			return
		}
		sid := r.Header.Get("X-Self-ID")
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		accepted <- acceptedConn{selfID: sid, conn: conn}
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				_ = conn.Close()
				return
			}
		}
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	be := &dynamicSelfIDBackend{}
	be.selfID.Store(0)

	// Fail the first 2 dials so attempt grows, then connect and prove healthy
	// connection resets attempt back to 0 (honoring baseBackoff / RetrySecond).
	rejectNext.Store(2)

	client := NewWSClient(WSClientConfig{
		Target:      "ws://" + ln.Addr().String() + "/?access_token=hidden_ws_secret",
		Role:        "Universal",
		RetrySecond: 1,
	}, be, nil)
	client.baseBackoff = 60 * time.Millisecond
	client.randFloat = func() float64 { return 0.5 }
	client.selfIDPollInterval = 30 * time.Millisecond

	if err := client.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Stop(context.Background()) }()

	// First healthy handshake carries X-Self-ID: 0 before QR login finishes.
	var first acceptedConn
	select {
	case first = <-accepted:
		if first.selfID != "0" {
			t.Fatalf("first X-Self-ID=%q want 0", first.selfID)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("initial dial timed out")
	}

	// Status must be live StatusOK and never leak query token.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		st := client.Status()
		if st.Status == StatusOK {
			if strings.Contains(st.Detail, "hidden_ws_secret") {
				t.Fatalf("status detail leaked query token: %q", st.Detail)
			}
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if st := client.Status(); st.Status != StatusOK {
		t.Fatalf("expected StatusOK, got %+v", st)
	}

	// Simulate QR login completing: SelfID changes 0 -> 888888.
	// WSClient must quickly reconnect and present X-Self-ID: 888888.
	be.selfID.Store(888888)
	var second acceptedConn
	select {
	case second = <-accepted:
		if second.selfID != "888888" {
			t.Fatalf("refreshed X-Self-ID=%q want 888888", second.selfID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("WSClient did not reconnect to refresh X-Self-ID")
	}

	// Drop the active healthy connection from the server side; backoff must
	// reset to base (~60ms) rather than remaining exponentially elevated.
	_ = first.conn.Close()
	_ = second.conn.Close()

	startReconnect := time.Now()
	select {
	case third := <-accepted:
		defer third.conn.Close()
		if third.selfID != "888888" {
			t.Fatalf("reconnected X-Self-ID=%q want 888888", third.selfID)
		}
		if elapsed := time.Since(startReconnect); elapsed > 600*time.Millisecond {
			t.Fatalf("reconnect after healthy session took too long (backoff not reset?): %s", elapsed)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("WSClient did not reconnect after server drop")
	}
}
