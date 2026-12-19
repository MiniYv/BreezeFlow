package qq

// goqipc.go — the obrtd end of the goq IPC channel.
//
// goq (a Go c-shared library loaded inside QQ) dials a fixed named pipe and
// speaks wire/1: a 4-byte big-endian length prefix followed by a UTF-8 JSON
// envelope. obrtd owns the server end here and drives it through Service.Call.
// The framing and the envelope match internal/goq/ipc.go byte-for-byte, so
// neither side owns a private dialect.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"obrt/internal/obs"
	"obrt/internal/session"
)

// goqPipeBase is the fixed pipe name both sides agree on. PipePrefix (see
// source.go) supplies the `\\.\pipe\` namespace, so the full path is a single
// well-known server with no pid suffix.
const goqPipeBase = "breezeflow-goq"

// goqMaxFrame bounds one wire/1 frame, matching the goq side's limit.
const goqMaxFrame = 1 << 20

// goqCallTimeout bounds one command/ack exchange. getSelfUin answers in-process,
// so this only trips when goq is wedged, not under normal load.
const goqCallTimeout = 90 * time.Second

// goq frame types, mirroring internal/goq/ipc.go.
const (
	goqTHello   = "hello"
	goqTCommand = "command"
	goqTAck     = "ack"
	goqTEvent   = "event"
)

// errGoqUnavailable is returned when no goq pipe is connected yet. Service.Call
// treats it as "fall back to the HTTP bridge", not as a real failure.
var errGoqUnavailable = errors.New("qq: goq pipe not connected")

// goqFrame is the wire envelope every goq message rides in.
type goqFrame struct {
	V    int             `json:"v"`
	T    string          `json:"t"`
	ID   string          `json:"id,omitempty"`
	Body json.RawMessage `json:"body,omitempty"`
}

// goqAck is the reply body to a command, matching goq's ackBody.
type goqAck struct {
	OK   bool            `json:"ok"`
	Data json.RawMessage `json:"data,omitempty"`
	Err  string          `json:"err,omitempty"`
}

// useGoqIPC selects goq IPC over the loopback HTTP bridge. Default true: goq is
// the target and HTTP stays as the fallback until stage 3 removes it.
var useGoqIPC = true

// SetUseGoqIPC switches the transport at runtime. Tests and the HTTP-only mode
// call this before building a Service.
func SetUseGoqIPC(v bool) { useGoqIPC = v }

// goqClient is the obrtd half of the channel: it accepts the goq connection,
// serves frames and matches acks to in-flight commands.
type goqClient struct {
	mu      sync.Mutex
	conn    session.Conn
	ready   bool
	seq     int64
	pending map[string]chan goqAck
	done    chan struct{}
	once    sync.Once

	// wmu serializes a blocking WriteFrame against a connection swap or close.
	// Without it, send could grab conn, release mu, and then write to a handle
	// that attach/drop/Close has closed in between.
	wmu sync.Mutex

	// logMu guards the logger pointer and the log throttle state. The logger is
	// attached once at startup; the throttle state is mutated per send/ack.
	logMu         sync.Mutex
	log           *obs.Logger
	lastAction    string
	lastLogAt     time.Time
	lastAckAt     time.Time
	lastUnavailAt time.Time

	// eventMu guards onEvent; it is set once at startup before the accept loop
	// reads any frame.
	eventMu sync.Mutex
	onEvent func(RawEvent)
	// subMu guards subs; additional event subscribers (the send echo waiter)
	// register here so the Service can observe events without disturbing the
	// projection handler set through SetEventHandler.
	subMu sync.Mutex
	subs  []func(RawEvent)
}

func newGoqClient() *goqClient {
	return &goqClient{
		pending: map[string]chan goqAck{},
		done:    make(chan struct{}),
	}
}

// goqDefault is the single shared client: the pipe name is fixed and the runtime
// is single-instance, so every Service shares one accept loop.
var (
	goqOnce    sync.Once
	goqDefault *goqClient
)

// StartGoqServer starts the shared pipe accept loop once and returns the client
// Service.Call drives. It is safe to call repeatedly and from tests.
func StartGoqServer() *goqClient {
	goqOnce.Do(func() {
		goqDefault = newGoqClient()
		go goqDefault.acceptLoop()
	})
	return goqDefault
}

// newServiceGoq returns the client for a fresh Service, or nil when goq is
// switched off or unsupported on this platform (then Call stays on HTTP).
func newServiceGoq() *goqClient {
	if !useGoqIPC || !goqSupported {
		return nil
	}
	return StartGoqServer()
}

// SetLogger attaches the shared logger used for IPC diagnostics. It is set once
// at startup, before any command is sent.
func (g *goqClient) SetLogger(l *obs.Logger) {
	g.logMu.Lock()
	g.log = l
	g.logMu.Unlock()
}

// SetEventHandler wires the goq event stream into the projection. It is set
// once at startup, before the accept loop reads any frame.
func (g *goqClient) SetEventHandler(fn func(RawEvent)) {
	g.eventMu.Lock()
	g.onEvent = fn
	g.eventMu.Unlock()
}

// SubscribeEvents adds an independent listener for the goq event stream. It is
// distinct from SetEventHandler so the send echo waiter can observe onAddSendMsg
// without replacing the projection handler. The callback must return quickly and
// must not block: it runs on the serve goroutine.
func (g *goqClient) SubscribeEvents(fn func(RawEvent)) {
	if fn == nil {
		return
	}
	g.subMu.Lock()
	g.subs = append(g.subs, fn)
	g.subMu.Unlock()
}

// snapshotSubs returns a copy of the subscriber list so the serve loop can
// dispatch without holding subMu during callbacks.
func (g *goqClient) snapshotSubs() []func(RawEvent) {
	g.subMu.Lock()
	defer g.subMu.Unlock()
	if len(g.subs) == 0 {
		return nil
	}
	out := make([]func(RawEvent), len(g.subs))
	copy(out, g.subs)
	return out
}

// infof logs at Info unless no logger is attached.
func (g *goqClient) infof(format string, args ...any) {
	g.logMu.Lock()
	l := g.log
	g.logMu.Unlock()
	if l != nil {
		l.Infof(format, args...)
	}
}

// debugf logs at Debug; high-frequency per-event lines use this so Info stays
// readable instead of flooding with every recv/unread push.
func (g *goqClient) debugf(format string, args ...any) {
	g.logMu.Lock()
	l := g.log
	g.logMu.Unlock()
	if l != nil {
		l.Debugf(format, args...)
	}
}

// hasLogger reports whether a logger is attached, which distinguishes the
// production path (Service.SetLogger) from bare framing unit tests.
func (g *goqClient) hasLogger() bool {
	g.logMu.Lock()
	defer g.logMu.Unlock()
	return g.log != nil
}

// logCmd reports one outgoing command, throttled so a per-tick status probe does
// not flood the log: a new action or a 30s quiet period forces a line.
func (g *goqClient) logCmd(action string) {
	g.logMu.Lock()
	l := g.log
	emit := action != g.lastAction || time.Since(g.lastLogAt) >= 30*time.Second
	if emit {
		g.lastAction = action
		g.lastLogAt = time.Now()
	}
	g.logMu.Unlock()
	if l != nil && emit {
		l.Debugf("goq ipc: send command action=%s", action)
	}
}

// logAck reports one received ack, throttled at the same 30s beat as logCmd so
// a command and its ack pair up without flooding the log.
func (g *goqClient) logAck(id string, ok bool) {
	g.logMu.Lock()
	l := g.log
	emit := time.Since(g.lastAckAt) >= 30*time.Second
	if emit {
		g.lastAckAt = time.Now()
	}
	g.logMu.Unlock()
	if l != nil && emit {
		l.Debugf("goq ipc: ack id=%s ok=%v", id, ok)
	}
}

// logUnavail reports a command that could not be sent because goq is not
// connected or not ready, throttled so a per-tick probe does not flood the log.
func (g *goqClient) logUnavail() {
	g.logMu.Lock()
	l := g.log
	emit := time.Since(g.lastUnavailAt) >= 30*time.Second
	if emit {
		g.lastUnavailAt = time.Now()
	}
	g.logMu.Unlock()
	if l != nil && emit {
		l.Infof("goq ipc: send unavailable (goq not connected or not ready)")
	}
}

// acceptLoop creates pipe instances and hands each accepted connection to serve.
func (g *goqClient) acceptLoop() {
	for {
		conn, err := acceptGoqPipe()
		if err != nil {
			select {
			case <-g.done:
				return
			case <-time.After(500 * time.Millisecond):
			}
			continue
		}
		g.infof("goq ipc: accepted connection")
		g.attach(conn)
	}
}

// attach swaps in a freshly accepted connection, retiring the previous one.
//
// The whole swap runs under wmu so no send is mid-write on the handle being
// closed. The retired connection's in-flight commands are failed: their acks
// can never arrive once the handle is closed. Single-connection semantics: the
// newest connection wins.
func (g *goqClient) attach(conn session.Conn) {
	g.wmu.Lock()
	g.mu.Lock()
	old := g.conn
	g.conn = conn
	g.ready = false
	g.failPendingLocked()
	g.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
	g.wmu.Unlock()
	go g.serve(conn)
}

// serve reads frames on one connection until it closes.
func (g *goqClient) serve(conn session.Conn) {
	defer g.drop(conn)
	for {
		raw, err := conn.ReadFrame()
		if err != nil {
			return
		}
		var f goqFrame
		if json.Unmarshal(raw, &f) != nil {
			continue
		}
		switch f.T {
		case goqTHello:
			g.mu.Lock()
			// Only the current connection's hello flips ready: a stale serve
			// goroutine (from a retired connection) must not mark the live one.
			current := g.conn == conn
			if current {
				g.ready = true
			}
			g.mu.Unlock()
			if current {
				g.infof("goq ipc: hello received, ready")
				// Liveness probe: round-trip the fast in-process status atom
				// instead of getSelfUin, which walks readProfileSelf and blocks
				// ~2.4s. A slow probe keeps the channel wedged while goq is still
				// executing the previous probe, which is what drives the
				// reconnect/EOF loop. status answers immediately.
				if g.hasLogger() {
					go func() {
						data, err := g.Call(context.Background(), "status", nil)
						if err != nil {
							g.infof("goq ipc: probe status err=%v", err)
							return
						}
						g.infof("goq ipc: probe status data=%s", string(data))
						// NOTE: do NOT probe getSelfUin here. It reads
						// readAuthData, which returns an empty nick/avatar on
						// this build, so getSelfUin falls through to the slow
						// readProfileSelf walk (getUserDetailInfoByUin await
						// ~100s). That exceeds goqCallTimeout (90s), the ack
						// write then hits "file already closed", obrtd retires
						// the connection, and goq re-dials — the reconnect/EOF
						// loop seen in the field. The status probe alone is the
						// fast liveness check; self-identity is available on
						// demand via get_friend_list/getSelfUin actions.
					}()
				}
			}
		case goqTAck:
			var ack goqAck
			if json.Unmarshal(f.Body, &ack) == nil {
				g.deliver(f.ID, ack)
			}
		case goqTEvent:
			var body struct {
				Name    string          `json:"name"`
				Payload json.RawMessage `json:"payload"`
			}
			if json.Unmarshal(f.Body, &body) == nil {
				g.debugf("goq ipc: event %s", body.Name)
				g.eventMu.Lock()
				fn := g.onEvent
				g.eventMu.Unlock()
				if fn != nil {
					fn(RawEvent{Name: body.Name, Payload: body.Payload})
				}
				for _, sub := range g.snapshotSubs() {
					sub(RawEvent{Name: body.Name, Payload: body.Payload})
				}
			}
		}
	}
}

// drop releases one dead connection. It only clears and fails pending commands
// when the dropped connection is still the current one; a stale drop from a
// retired connection must not disturb the live one.
func (g *goqClient) drop(conn session.Conn) {
	g.wmu.Lock()
	defer g.wmu.Unlock()
	g.infof("goq ipc: connection dropped")
	g.mu.Lock()
	if g.conn == conn {
		g.conn = nil
		g.ready = false
		g.failPendingLocked()
	}
	g.mu.Unlock()
	_ = conn.Close()
}

// failPendingLocked fails every in-flight command. The caller holds g.mu.
func (g *goqClient) failPendingLocked() {
	for id, ch := range g.pending {
		delete(g.pending, id)
		select {
		case ch <- goqAck{OK: false, Err: errGoqUnavailable.Error()}:
		default:
		}
	}
}

// deliver routes one ack to the command waiting on its id.
func (g *goqClient) deliver(id string, ack goqAck) {
	g.logAck(id, ack.OK)
	g.mu.Lock()
	ch := g.pending[id]
	delete(g.pending, id)
	g.mu.Unlock()
	if ch != nil {
		ch <- ack
	}
}

// send registers a command and writes its frame. It returns the ack channel and
// the id, or errGoqUnavailable when the pipe is not ready.
//
// The whole grab-and-write runs under wmu: a connection swap (attach) or close
// (drop/Close) cannot run in the middle, so the frame is never written to a
// handle that has been closed.
func (g *goqClient) send(action string, params any) (string, chan goqAck, error) {
	g.wmu.Lock()
	defer g.wmu.Unlock()

	g.mu.Lock()
	conn := g.conn
	ready := g.ready
	g.mu.Unlock()
	if conn == nil || !ready {
		g.logUnavail()
		return "", nil, errGoqUnavailable
	}

	body, err := json.Marshal(map[string]any{"action": action, "params": params})
	if err != nil {
		return "", nil, err
	}

	g.mu.Lock()
	g.seq++
	id := fmt.Sprintf("%d", g.seq)
	ch := make(chan goqAck, 1)
	g.pending[id] = ch
	g.mu.Unlock()

	frame, err := json.Marshal(goqFrame{V: 1, T: goqTCommand, ID: id, Body: body})
	if err != nil {
		g.mu.Lock()
		delete(g.pending, id)
		g.mu.Unlock()
		return "", nil, err
	}
	if err := conn.WriteFrame(frame); err != nil {
		g.mu.Lock()
		delete(g.pending, id)
		g.mu.Unlock()
		g.infof("goq ipc: write command action=%s failed: %v", action, err)
		return "", nil, err
	}
	g.logCmd(action)
	return id, ch, nil
}

// Call sends one command over goq IPC and waits for its ack. The returned data
// is the raw JSON of the result; the caller decodes it into its target shape.
func (g *goqClient) Call(ctx context.Context, action string, params any) (json.RawMessage, error) {
	id, ch, err := g.send(action, params)
	if err != nil {
		return nil, err
	}
	select {
	case ack := <-ch:
		if !ack.OK {
			return nil, fmt.Errorf("%s: %s", action, ack.Err)
		}
		return ack.Data, nil
	case <-ctx.Done():
		g.unregister(id)
		return nil, ctx.Err()
	case <-time.After(goqCallTimeout):
		g.unregister(id)
		return nil, fmt.Errorf("%s: goq ack timeout", action)
	}
}

func (g *goqClient) unregister(id string) {
	g.mu.Lock()
	delete(g.pending, id)
	g.mu.Unlock()
}

// Ready reports whether goq has connected and announced hello.
func (g *goqClient) Ready() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.ready
}

// Close stops the accept loop and closes the live connection.
func (g *goqClient) Close() error {
	g.once.Do(func() { close(g.done) })
	g.wmu.Lock()
	defer g.wmu.Unlock()
	g.mu.Lock()
	conn := g.conn
	g.conn = nil
	g.ready = false
	g.failPendingLocked()
	g.mu.Unlock()
	if conn != nil {
		return conn.Close()
	}
	return nil
}
