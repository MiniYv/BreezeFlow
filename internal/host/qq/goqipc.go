package qq

// goqipc.go — the obrtd end of the goq IPC channel.
//
// goq (a Go c-shared library loaded inside QQ) dials a fixed named pipe and
// speaks wire/1: a 4-byte big-endian length prefix followed by a UTF-8 JSON
// envelope. obrtd owns the server end here and drives it through Service.Call.
// The framing and the envelope match internal/goq/ipc.go byte-for-byte, so
// neither side owns a private dialect.
//
// One pipe serves many QQ processes. Each accepted connection announces a
// hello carrying uin/pid and is bound to an instance by uin through the binder.
// A connection whose uin is still zero stays pending until a uin appears.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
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

// errGoqUnavailable is returned when no goq pipe is connected for the requested
// uin. Service.Call treats it as "fall back to the HTTP bridge", not as a real
// failure.
var errGoqUnavailable = errors.New("qq: goq pipe not connected")

// goqFrame is the wire envelope every goq message rides in.
type goqFrame struct {
	V    int             `json:"v"`
	T    string          `json:"t"`
	ID   string          `json:"id,omitempty"`
	Body json.RawMessage `json:"body,omitempty"`
}

// goqHello is the hello body the goq side announces on connect.
type goqHello struct {
	Protocol string   `json:"protocol"`
	Features []string `json:"features"`
	UIN      string   `json:"uin,omitempty"`
	PID      uint32   `json:"pid,omitempty"`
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

// goqConn is one accepted goq connection: its serve loop, its in-flight commands
// and its binding to an instance.
type goqConn struct {
	hub  *goqHub
	conn session.Conn

	// mu guards ready/seq/pending/uin/boundInstance; the serve loop and Call
	// touch all of them.
	mu            sync.Mutex
	ready         bool
	seq           int64
	pending       map[string]chan goqAck
	uin           int64
	pid           uint32
	boundInstance string

	// wmu serializes a blocking WriteFrame against a close. Without it, send
	// could grab conn, release mu, and then write to a handle that Close has
	// already closed.
	wmu  sync.Mutex
	done chan struct{}
	once sync.Once
}

func newGoqConn(hub *goqHub, conn session.Conn) *goqConn {
	return &goqConn{
		hub:     hub,
		conn:    conn,
		pending: map[string]chan goqAck{},
		done:    make(chan struct{}),
	}
}

func (c *goqConn) close() {
	c.once.Do(func() { close(c.done) })
	_ = c.conn.Close()
}

// goqHub is the server half of the channel: it accepts every goq connection,
// binds each to an instance by uin and matches acks to in-flight commands.
type goqHub struct {
	mu      sync.Mutex
	conns   map[*goqConn]struct{}
	byUin   map[int64]*goqConn
	pending []*goqConn
	// binder maps a uin to an instance id; empty means unknown/not yet bound.
	binder func(uin int64) string
	// pidBinder resolves an already-hooked instance by process id, so a
	// uin=0 hello from an injected QQ binds immediately instead of sitting
	// pending until login.enc discovery catches up.
	pidBinder func(pid uint32) (int64, string)

	// logMu guards the logger pointer and the log throttle state. The logger is
	// attached once at startup; the throttle state is mutated per send/ack.
	logMu         sync.Mutex
	log           *obs.Logger
	lastAction    string
	lastLogAt     time.Time
	lastAckAt     time.Time
	lastUnavailAt time.Time

	// eventMu guards handlers; keyed by uin (0 is the wildcard used before the
	// account is known).
	eventMu  sync.Mutex
	handlers map[int64]func(RawEvent)
	// subMu guards subs; additional event subscribers (the send echo waiter)
	// register here so the Service can observe events without disturbing the
	// projection handler set through SetEventHandler. Keyed by uin.
	subMu sync.Mutex
	subs  map[int64][]func(RawEvent)

	done chan struct{}
	once sync.Once
}

func newGoqHub() *goqHub {
	return &goqHub{
		conns:    map[*goqConn]struct{}{},
		byUin:    map[int64]*goqConn{},
		handlers: map[int64]func(RawEvent){},
		subs:     map[int64][]func(RawEvent){},
		done:     make(chan struct{}),
	}
}

// newGoqClient is a legacy alias kept so tests written against the single-
// connection client keep compiling; it returns a fresh hub.
func newGoqClient() *goqHub { return newGoqHub() }

// goqDefault is the single shared hub: the pipe name is fixed, so every Service
// shares one accept loop and one uin->instance registry.
var (
	goqOnce    sync.Once
	goqDefault *goqHub
)

// StartGoqServer starts the shared pipe accept loop once and returns the hub
// Service.Call drives. It is safe to call repeatedly and from tests.
func StartGoqServer() *goqHub {
	goqOnce.Do(func() {
		goqDefault = newGoqHub()
		go goqDefault.acceptLoop()
	})
	return goqDefault
}

// newServiceGoq returns the hub for a fresh Service, or nil when goq is
// switched off or unsupported on this platform (then Call stays on HTTP).
func newServiceGoq() *goqHub {
	if !useGoqIPC || !goqSupported {
		return nil
	}
	return StartGoqServer()
}

// SetBinder installs the uin->instance resolver. The manager registers it once
// at startup; the closure reads live instance state so a re-announced hello
// always resolves against the current registry.
func (h *goqHub) SetBinder(fn func(uin int64) string) {
	if fn == nil {
		return
	}
	h.mu.Lock()
	h.binder = fn
	h.mu.Unlock()
}

// SetPIDBinder registers the hooked-process resolver used for uin=0 hellos.
func (h *goqHub) SetPIDBinder(fn func(pid uint32) (int64, string)) {
	h.mu.Lock()
	h.pidBinder = fn
	h.mu.Unlock()
}

// SetLogger attaches the shared logger used for IPC diagnostics. It is set once
// at startup, before any command is sent.
func (h *goqHub) SetLogger(l *obs.Logger) {
	h.logMu.Lock()
	h.log = l
	h.logMu.Unlock()
}

// SetEventHandler wires the goq event stream of one instance into the
// projection. uin<=0 registers the wildcard used before the account is known.
func (h *goqHub) SetEventHandler(uin int64, fn func(RawEvent)) {
	h.eventMu.Lock()
	if fn == nil {
		delete(h.handlers, uin)
	} else {
		h.handlers[uin] = fn
	}
	h.eventMu.Unlock()
}

// SubscribeEvents adds an independent listener for one instance's event stream.
// It is distinct from SetEventHandler so the send echo waiter can observe
// onAddSendMsg without replacing the projection handler. The callback must
// return quickly and must not block: it runs on the serve goroutine.
func (h *goqHub) SubscribeEvents(uin int64, fn func(RawEvent)) {
	if fn == nil {
		return
	}
	h.subMu.Lock()
	h.subs[uin] = append(h.subs[uin], fn)
	h.subMu.Unlock()
}

// dispatchEvent routes one event from a connection to that connection's uin
// handler, falling back to the wildcard (uin 0) when the exact one is absent.
func (h *goqHub) dispatchEvent(c *goqConn, ev RawEvent) {
	c.mu.Lock()
	uin := c.uin
	c.mu.Unlock()

	h.eventMu.Lock()
	fn := h.handlers[uin]
	if fn == nil && uin != 0 {
		fn = h.handlers[0]
	}
	h.eventMu.Unlock()
	if fn != nil {
		fn(ev)
	}

	h.subMu.Lock()
	subs := append([]func(RawEvent){}, h.subs[uin]...)
	if uin != 0 {
		subs = append(subs, h.subs[0]...)
	}
	h.subMu.Unlock()
	for _, sub := range subs {
		sub(ev)
	}
}

// infof logs at Info unless no logger is attached.
func (h *goqHub) infof(format string, args ...any) {
	h.logMu.Lock()
	l := h.log
	h.logMu.Unlock()
	if l != nil {
		l.Infof(format, args...)
	}
}

// debugf logs at Debug; high-frequency per-event lines use this so Info stays
// readable instead of flooding with every recv/unread push.
func (h *goqHub) debugf(format string, args ...any) {
	h.logMu.Lock()
	l := h.log
	h.logMu.Unlock()
	if l != nil {
		l.Debugf(format, args...)
	}
}

// warnf logs at Warn for genuine channel failures, never with pipe names.
func (h *goqHub) warnf(format string, args ...any) {
	h.logMu.Lock()
	l := h.log
	h.logMu.Unlock()
	if l != nil {
		l.Warnf(format, args...)
	}
}

// hasLogger reports whether a logger is attached, which distinguishes the
// production path (Service.SetLogger) from bare framing unit tests.
func (h *goqHub) hasLogger() bool {
	h.logMu.Lock()
	defer h.logMu.Unlock()
	return h.log != nil
}

// logCmd reports one outgoing command, throttled so a per-tick status probe does
// not flood the log: a new action or a 30s quiet period forces a line.
func (h *goqHub) logCmd(action string) {
	h.logMu.Lock()
	l := h.log
	emit := action != h.lastAction || time.Since(h.lastLogAt) >= 30*time.Second
	if emit {
		h.lastAction = action
		h.lastLogAt = time.Now()
	}
	h.logMu.Unlock()
	if l != nil && emit {
		l.Debugf("goq ipc: send command action=%s", action)
	}
}

// logAck reports one received ack, throttled at the same 30s beat as logCmd so
// a command and its ack pair up without flooding the log.
func (h *goqHub) logAck(id string, ok bool) {
	h.logMu.Lock()
	l := h.log
	emit := time.Since(h.lastAckAt) >= 30*time.Second
	if emit {
		h.lastAckAt = time.Now()
	}
	h.logMu.Unlock()
	if l != nil && emit {
		l.Debugf("goq ipc: ack id=%s ok=%v", id, ok)
	}
}

// logUnavail reports a command that could not be sent because goq is not
// connected or not bound for the requested uin, throttled so a per-tick probe
// does not flood the log.
func (h *goqHub) logUnavail() {
	h.logMu.Lock()
	l := h.log
	emit := time.Since(h.lastUnavailAt) >= 30*time.Second
	if emit {
		h.lastUnavailAt = time.Now()
	}
	h.logMu.Unlock()
	if l != nil && emit {
		l.Debugf("goq ipc: send unavailable (goq not connected or not ready)")
	}
}

// acceptLoop creates pipe instances and hands each accepted connection to its
// own serve goroutine. Every connection is kept: the pipe is shared by all QQ
// processes on the machine.
func (h *goqHub) acceptLoop() {
	for {
		conn, err := acceptGoqPipe()
		if err != nil {
			select {
			case <-h.done:
				return
			case <-time.After(500 * time.Millisecond):
			}
			continue
		}
		h.debugf("goq ipc: accepted connection")
		h.attach(conn)
	}
}

// attach registers a freshly accepted connection and starts serving it.
func (h *goqHub) attach(conn session.Conn) {
	c := newGoqConn(h, conn)
	h.mu.Lock()
	h.conns[c] = struct{}{}
	h.mu.Unlock()
	go h.serve(c)
}

// bind maps one connection to a uin. A same-uin duplicate takes over: the old
// connection is closed and its pending commands fail, because a second hello
// for the same uin is a reconnect of the same client, not a second account.
// A different uin never overwrites another connection's binding.
func (h *goqHub) bind(c *goqConn, uin int64) {
	if uin <= 0 {
		return
	}
	// Read the previous uin first: a re-announced hello with a different uin
	// must clear the old entry so BoundInstance(previous) returns "".
	c.mu.Lock()
	previousUin := c.uin
	c.mu.Unlock()

	var instance string
	var old *goqConn
	h.mu.Lock()
	if h.binder != nil {
		instance = h.binder(uin)
	}
	// Remove from the pending list if present.
	for i, p := range h.pending {
		if p == c {
			h.pending = append(h.pending[:i], h.pending[i+1:]...)
			break
		}
	}
	if previousUin != 0 && previousUin != uin && h.byUin[previousUin] == c {
		delete(h.byUin, previousUin)
	}
	old = h.byUin[uin]
	if old == c {
		old = nil
	}
	h.byUin[uin] = c
	// Duplicate pending hellos from the same QQ process are stale module copies;
	// retire them once this connection is bound so PID routing is unambiguous.
	var stale []*goqConn
	c.mu.Lock()
	pid := c.pid
	c.mu.Unlock()
	if pid != 0 {
		for other := range h.conns {
			if other == c {
				continue
			}
			other.mu.Lock()
			otherPID, otherUin := other.pid, other.uin
			other.mu.Unlock()
			if otherPID == pid && otherUin == 0 {
				stale = append(stale, other)
			}
		}
	}
	h.mu.Unlock()

	// Take over the stale connection for this uin outside the lock: closing it
	// unblocks its serve loop, which then drops itself.
	if old != nil {
		old.close()
		old.failPending(errGoqUnavailable)
	}
	for _, other := range stale {
		if other == old {
			continue
		}
		other.close()
		other.failPending(errGoqUnavailable)
	}

	c.mu.Lock()
	c.uin = uin
	c.boundInstance = instance
	c.ready = true
	c.mu.Unlock()
	h.debugf("goq connection bound")
}

// BindByPID binds a pending (uin==0) connection identified by pid to uin. It is
// used by the account-discovery layer once login.enc reveals the account. It
// returns the instance id the connection was bound to, or an error when no such
// pending connection exists.
func (h *goqHub) connForPID(pid uint32) *goqConn {
	h.mu.Lock()
	defer h.mu.Unlock()
	var pending *goqConn
	for c := range h.conns {
		c.mu.Lock()
		p, ready, uin := c.pid, c.ready, c.uin
		c.mu.Unlock()
		if p != pid {
			continue
		}
		// A late-injected process can leave a duplicate pending hello from an
		// older module copy beside the live connection. Prefer the bound one so
		// sends never land on the stale half of the same PID.
		if ready && uin > 0 {
			return c
		}
		if pending == nil {
			pending = c
		}
	}
	return pending
}

func (h *goqHub) BindByPID(pid uint32, uin int64) (string, error) {
	if uin <= 0 {
		return "", fmt.Errorf("qq: cannot bind pid %d to uin %d", pid, uin)
	}
	target := h.connForPID(pid)
	if target == nil {
		return "", fmt.Errorf("qq: no goq connection for pid %d", pid)
	}
	h.bind(target, uin)
	return target.boundInstance, nil
}

// CallPID routes one command to the connection announced by pid.
func (h *goqHub) CallPID(ctx context.Context, pid uint32, action string, params any) (json.RawMessage, error) {
	c := h.connForPID(pid)
	if c == nil {
		h.logUnavail()
		return nil, errGoqUnavailable
	}
	return h.callConn(ctx, c, action, params)
}

// BoundInstance reports the instance id a uin is bound to, or "" when unknown.
func (h *goqHub) BoundInstance(uin int64) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if c := h.byUin[uin]; c != nil {
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.boundInstance
	}
	return ""
}

// serve reads frames on one connection until it closes.
func (h *goqHub) serve(c *goqConn) {
	defer h.drop(c)
	for {
		raw, err := c.conn.ReadFrame()
		if err != nil {
			return
		}
		var f goqFrame
		if json.Unmarshal(raw, &f) != nil {
			continue
		}
		switch f.T {
		case goqTHello:
			var hello goqHello
			if json.Unmarshal(f.Body, &hello) != nil {
				continue
			}
			uin := int64(0)
			if hello.UIN != "" {
				uin, _ = strconv.ParseInt(strings.TrimSpace(hello.UIN), 10, 64)
			}
			c.mu.Lock()
			c.pid = hello.PID
			oldUin := c.uin
			c.mu.Unlock()
			if uin <= 0 {
				// An injected instance already knows its hook pid and account:
				// bind it now and keep "pending" only for truly unknown clients.
				h.mu.Lock()
				pb := h.pidBinder
				h.mu.Unlock()
				if pb != nil {
					if puin, _ := pb(hello.PID); puin > 0 {
						// The hook can open duplicate goq connections from the same
						// QQ pid. Never let a duplicate steal the active binding:
						// closing the active socket makes QQ's reconnect loop redial
						// forever (the rapid accepted/bound/dropped loop). Keep the
						// duplicate open but unbound; it stays quiet.
						h.mu.Lock()
						existing := h.byUin[puin]
						h.mu.Unlock()
						samePID := false
						if existing != nil && existing != c {
							existing.mu.Lock()
							samePID = existing.pid == hello.PID
							existing.mu.Unlock()
						}
						if samePID {
							// Keep it out of the send routing (active connection owns
							// that), but give it the known uin so its event frames are
							// dispatched instead of being dropped as uin=0.
							c.mu.Lock()
							c.uin = puin
							c.mu.Unlock()
							h.debugf("goq ipc: duplicate connection pid=%d uin=%d attached for events", hello.PID, puin)
							continue
						}
						h.bind(c, puin)
						continue
					}
				}
				h.mu.Lock()
				already := false
				for _, p := range h.pending {
					if p == c {
						already = true
						break
					}
				}
				if !already {
					h.pending = append(h.pending, c)
				}
				h.mu.Unlock()
				h.debugf("goq ipc: hello uin=0 pid=%d, pending", hello.PID)
				continue
			}
			// A re-announced hello with a different uin rebinds; a same-uin
			// hello just re-arms the ready flag.
			h.bind(c, uin)
			if oldUin != 0 && oldUin != uin {
				h.debugf("goq ipc: rebind uin=%d -> %d pid=%d", oldUin, uin, hello.PID)
			}
			h.debugf("goq ipc: hello received, ready uin=%d pid=%d", uin, hello.PID)
			// Liveness probe: round-trip the fast in-process status atom
			// instead of getSelfUin, which walks readProfileSelf and blocks
			// ~2.4s. A slow probe keeps the channel wedged while goq is still
			// executing the previous probe, which is what drives the
			// reconnect/EOF loop. status answers immediately.
			if h.hasLogger() {
				go func() {
					data, err := h.Call(context.Background(), uin, "status", nil)
					if err != nil {
						h.debugf("goq ipc: probe status err=%v", err)
						return
					}
					h.debugf("goq ipc: probe status data=%s", string(data))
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
		case goqTAck:
			var ack goqAck
			if json.Unmarshal(f.Body, &ack) == nil {
				h.deliver(c, f.ID, ack)
			}
		case goqTEvent:
			var body struct {
				Name    string          `json:"name"`
				Payload json.RawMessage `json:"payload"`
			}
			if json.Unmarshal(f.Body, &body) == nil {
				h.debugf("goq ipc: event %s", body.Name)
				h.dispatchEvent(c, RawEvent{Name: body.Name, Payload: body.Payload})
			}
		}
	}
}

// drop releases one dead connection, clearing its binding and failing its
// in-flight commands.
func (h *goqHub) drop(c *goqConn) {
	h.warnf("goq ipc: connection dropped")
	h.mu.Lock()
	delete(h.conns, c)
	c.mu.Lock()
	uin := c.uin
	c.mu.Unlock()
	if uin != 0 && h.byUin[uin] == c {
		delete(h.byUin, uin)
	}
	for i, p := range h.pending {
		if p == c {
			h.pending = append(h.pending[:i], h.pending[i+1:]...)
			break
		}
	}
	h.mu.Unlock()
	c.failPending(errGoqUnavailable)
	c.close()
}

// failPending fails every in-flight command on one connection.
func (c *goqConn) failPending(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for id, ch := range c.pending {
		delete(c.pending, id)
		select {
		case ch <- goqAck{OK: false, Err: err.Error()}:
		default:
		}
	}
}

// deliver routes one ack to the command waiting on its id.
func (h *goqHub) deliver(c *goqConn, id string, ack goqAck) {
	h.logAck(id, ack.OK)
	c.mu.Lock()
	ch := c.pending[id]
	delete(c.pending, id)
	c.mu.Unlock()
	if ch != nil {
		ch <- ack
	}
}

// connForUin returns the connection bound to uin, or nil.
func (h *goqHub) connForUin(uin int64) *goqConn {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.byUin[uin]
}

// send registers a command on one connection and writes its frame. It returns
// the ack channel and the id, or errGoqUnavailable when the pipe is not ready.
//
// The whole grab-and-write runs under the connection's wmu: a close cannot run
// in the middle, so the frame is never written to a handle that has been closed.
func (c *goqConn) send(action string, params any) (string, chan goqAck, error) {
	c.wmu.Lock()
	defer c.wmu.Unlock()

	c.mu.Lock()
	ready := c.ready
	c.mu.Unlock()
	if !ready {
		return "", nil, errGoqUnavailable
	}

	body, err := json.Marshal(map[string]any{"action": action, "params": params})
	if err != nil {
		return "", nil, err
	}

	c.mu.Lock()
	c.seq++
	id := fmt.Sprintf("%d", c.seq)
	ch := make(chan goqAck, 1)
	c.pending[id] = ch
	c.mu.Unlock()

	frame, err := json.Marshal(goqFrame{V: 1, T: goqTCommand, ID: id, Body: body})
	if err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return "", nil, err
	}
	if err := c.conn.WriteFrame(frame); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return "", nil, err
	}
	return id, ch, nil
}

// Call sends one command over goq IPC to the connection bound to uin and waits
// for its ack. The returned data is the raw JSON of the result; the caller
// decodes it into its target shape.
func (h *goqHub) Call(ctx context.Context, uin int64, action string, params any) (json.RawMessage, error) {
	c := h.connForUin(uin)
	if c == nil {
		h.logUnavail()
		return nil, errGoqUnavailable
	}
	return h.callConn(ctx, c, action, params)
}

func (h *goqHub) callConn(ctx context.Context, c *goqConn, action string, params any) (json.RawMessage, error) {
	id, ch, err := c.send(action, params)
	if err != nil {
		h.logUnavail()
		return nil, err
	}
	h.logCmd(action)
	select {
	case ack := <-ch:
		if !ack.OK {
			return nil, fmt.Errorf("%s: %s", action, ack.Err)
		}
		return ack.Data, nil
	case <-ctx.Done():
		c.unregister(id)
		return nil, ctx.Err()
	case <-time.After(goqCallTimeout):
		c.unregister(id)
		return nil, fmt.Errorf("%s: goq ack timeout", action)
	}
}

func (c *goqConn) unregister(id string) {
	c.mu.Lock()
	delete(c.pending, id)
	c.mu.Unlock()
}

// Ready reports whether a connection is bound and announced hello for uin.
func (h *goqHub) Ready(uin int64) bool {
	c := h.connForUin(uin)
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ready
}

// Close stops the accept loop and closes every live connection.
func (h *goqHub) Close() error {
	h.once.Do(func() { close(h.done) })
	h.mu.Lock()
	conns := make([]*goqConn, 0, len(h.conns))
	for c := range h.conns {
		conns = append(conns, c)
	}
	h.mu.Unlock()
	for _, c := range conns {
		c.failPending(errGoqUnavailable)
		c.close()
	}
	return nil
}
