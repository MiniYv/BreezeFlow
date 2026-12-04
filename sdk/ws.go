package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

type WSOptions struct {
	URL              string
	AccessToken      string
	Reconnect        bool
	HandshakeTimeout time.Duration
	OnEvent          func(Event)
	OnDisconnect     func(error)
}

type wsTransport struct {
	opt WSOptions

	mu      sync.Mutex
	conn    *websocket.Conn
	pending map[string]chan Response
	nextID  int64

	closed atomic.Bool
	done   chan struct{}
	wg     sync.WaitGroup
}

func newWSTransport(opt WSOptions) (*wsTransport, error) {
	if strings.TrimSpace(opt.URL) == "" {
		return nil, fmt.Errorf("sdk: URL is required")
	}
	if opt.HandshakeTimeout <= 0 {
		opt.HandshakeTimeout = 10 * time.Second
	}
	t := &wsTransport{opt: opt, pending: map[string]chan Response{}, done: make(chan struct{})}
	if err := t.connect(); err != nil {
		return nil, err
	}
	t.wg.Add(1)
	go t.readLoop()
	return t, nil
}

func (t *wsTransport) connect() error {
	dialer := websocket.Dialer{HandshakeTimeout: t.opt.HandshakeTimeout}
	header := map[string][]string{}
	if t.opt.AccessToken != "" {
		header["Authorization"] = []string{"Bearer " + t.opt.AccessToken}
	}
	conn, resp, err := dialer.Dial(t.opt.URL, header)
	if err != nil {
		if resp != nil && resp.StatusCode == 401 {
			return fmt.Errorf("%w: unauthorized", ErrTransport)
		}
		return fmt.Errorf("%w: dial: %v", ErrTransport, err)
	}
	t.mu.Lock()
	t.conn = conn
	t.mu.Unlock()
	return nil
}

func (t *wsTransport) readLoop() {
	defer t.wg.Done()
	backoff := time.Second
	for {
		conn := t.currentConn()
		if conn == nil {
			if !t.reconnect() {
				return
			}
			continue
		}
		_, raw, err := conn.ReadMessage()
		if err != nil {
			t.dropConn(err)
			if !t.opt.Reconnect || t.closed.Load() {
				return
			}
			if t.opt.OnDisconnect != nil {
				t.opt.OnDisconnect(err)
			}
			sleep := jitter(backoff)
			select {
			case <-t.done:
				return
			case <-time.After(sleep):
			}
			backoff = nextBackoff(backoff)
			continue
		}
		backoff = time.Second
		t.dispatch(raw)
	}
}

func (t *wsTransport) reconnect() bool {
	for {
		if t.closed.Load() {
			return false
		}
		if err := t.connect(); err == nil {
			return true
		}
		select {
		case <-t.done:
			return false
		case <-time.After(jitter(time.Second)):
		}
	}
}

func (t *wsTransport) currentConn() *websocket.Conn {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.conn
}

func (t *wsTransport) dropConn(cause error) {
	t.mu.Lock()
	if t.conn != nil {
		_ = t.conn.Close()
		t.conn = nil
	}
	waiters := t.pending
	t.pending = map[string]chan Response{}
	t.mu.Unlock()
	for _, ch := range waiters {
		close(ch)
	}
	if t.opt.OnDisconnect != nil && cause != nil {
		t.opt.OnDisconnect(cause)
	}
}

func (t *wsTransport) dispatch(raw []byte) {
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil {
		return
	}
	if _, isEvent := probe["post_type"]; isEvent {
		var ev Event
		if err := json.Unmarshal(raw, &ev); err == nil && t.opt.OnEvent != nil {
			t.opt.OnEvent(ev)
		}
		return
	}
	var res Response
	if err := json.Unmarshal(raw, &res); err != nil {
		return
	}
	id := echoString(res.Echo)
	if id == "" {
		return
	}
	t.mu.Lock()
	ch, ok := t.pending[id]
	if ok {
		delete(t.pending, id)
	}
	t.mu.Unlock()
	if ok {
		ch <- res
	}
}

func echoString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	return string(raw)
}

func (t *wsTransport) Call(ctx context.Context, action string, params any) (Response, error) {
	if t.closed.Load() {
		return Response{}, ErrClosed
	}
	conn := t.currentConn()
	if conn == nil {
		return Response{}, fmt.Errorf("%w: not connected", ErrTransport)
	}
	id := fmt.Sprintf("req-%d", atomic.AddInt64(&t.nextID, 1))
	body, err := json.Marshal(map[string]any{"action": action, "params": params, "echo": id})
	if err != nil {
		return Response{}, fmt.Errorf("%w: encode request: %v", ErrTransport, err)
	}
	ch := make(chan Response, 1)
	t.mu.Lock()
	t.pending[id] = ch
	t.mu.Unlock()

	if err := conn.WriteMessage(websocket.TextMessage, body); err != nil {
		t.mu.Lock()
		delete(t.pending, id)
		t.mu.Unlock()
		return Response{}, fmt.Errorf("%w: write: %v", ErrTransport, err)
	}

	select {
	case <-ctx.Done():
		t.mu.Lock()
		delete(t.pending, id)
		t.mu.Unlock()
		return Response{}, fmt.Errorf("%w: %v", ErrTransport, ctx.Err())
	case res, ok := <-ch:
		if !ok {
			return Response{}, fmt.Errorf("%w: connection closed", ErrTransport)
		}
		return res, nil
	}
}

func (t *wsTransport) Close() error {
	if !t.closed.CompareAndSwap(false, true) {
		return nil
	}
	close(t.done)
	t.dropConn(nil)
	t.wg.Wait()
	return nil
}

func jitter(d time.Duration) time.Duration {
	delta := float64(d) * 0.2
	v := float64(d) + (rand.Float64()*2-1)*delta
	if v < float64(time.Millisecond) {
		return time.Millisecond
	}
	return time.Duration(v)
}

func nextBackoff(d time.Duration) time.Duration {
	const max = 30 * time.Second
	d *= 2
	if d > max {
		return max
	}
	return d
}

var errNotConnected = errors.New("sdk: not connected")
