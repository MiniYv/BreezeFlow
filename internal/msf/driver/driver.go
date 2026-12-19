package driver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"obrt/internal/model"
	"obrt/internal/msf/ams"
	"obrt/internal/msf/fsm"
	"obrt/internal/msf/state"
	"obrt/internal/obs"
	"obrt/internal/protocol/msf/codec"
	"obrt/internal/protocol/msf/highway"
)

var (
	// ErrAlreadyStarted is returned when Start is called on an already running Driver.
	ErrAlreadyStarted = errors.New("msf/driver: already started")
	// ErrDriverStopped is returned when Start is called after the Driver reached the absorbing Stopped phase.
	ErrDriverStopped = errors.New("msf/driver: driver permanently stopped")
)

type loopMsgKind int

const (
	msgFSMEvent loopMsgKind = iota + 1
	msgPreflightDone
	msgDiscoverDone
	msgSpawnDone
	msgAttachDone
	msgConnectDone
	msgAuthDone
	msgStateUpdate
	msgSelfNickResolved
	msgReconnectTimer
	msgStableOnlineTimer
	msgShutdown
)

const selfNickFetchTimeout = 5 * time.Second

type loopMsg struct {
	lcGen    uint64
	connGen  uint64
	timerGen uint64
	kind     loopMsgKind
	ev       fsm.Event

	preflight *PreflightResult
	discover  *DiscoverResult
	spawn     *SpawnResult
	handoff   *HandoffResult
	conn      *connSession
	authRes   *ams.AuthResult
	meta      map[string]any
	uin       int64
	nick      string
	err       error
}

type connSession struct {
	lcGen   uint64
	connGen uint64
	tr      *ams.Transport
	authRes *ams.AuthResult
	authErr error

	mu               sync.Mutex
	authDispatched   bool
	earlyStates      []map[string]any
	earlyPackets     []ams.Frame
	earlyCloseReason string
}

type loopQueue struct {
	mu     sync.Mutex
	items  []loopMsg
	wakeCh chan struct{}
}

func newLoopQueue() *loopQueue {
	return &loopQueue{
		wakeCh: make(chan struct{}, 1),
	}
}

func (q *loopQueue) push(m loopMsg) {
	q.mu.Lock()
	q.items = append(q.items, m)
	q.mu.Unlock()
	select {
	case q.wakeCh <- struct{}{}:
	default:
	}
}

func (q *loopQueue) drain() []loopMsg {
	q.mu.Lock()
	if len(q.items) == 0 {
		q.mu.Unlock()
		return nil
	}
	out := q.items
	q.items = nil
	q.mu.Unlock()
	return out
}

// callbackQueue delivers EventSink and StateSink callbacks in strict FIFO order on
// a single worker goroutine so user callbacks never block runLoop or Transport readLoop
// and cannot deadlock when calling back into Driver getters or Stop.
type callbackQueue struct {
	mu     sync.Mutex
	items  []func()
	closed bool
	wakeCh chan struct{}
	doneCh chan struct{}
}

func newCallbackQueue() *callbackQueue {
	q := &callbackQueue{
		wakeCh: make(chan struct{}, 1),
		doneCh: make(chan struct{}),
	}
	go q.run()
	return q
}

func (q *callbackQueue) enqueue(fn func()) {
	if fn == nil {
		return
	}
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return
	}
	q.items = append(q.items, fn)
	q.mu.Unlock()
	select {
	case q.wakeCh <- struct{}{}:
	default:
	}
}

func (q *callbackQueue) run() {
	defer close(q.doneCh)
	for {
		q.mu.Lock()
		if len(q.items) == 0 {
			if q.closed {
				q.mu.Unlock()
				return
			}
			q.mu.Unlock()
			<-q.wakeCh
			continue
		}
		batch := q.items
		q.items = nil
		q.mu.Unlock()
		for _, fn := range batch {
			fn()
		}
	}
}

func (q *callbackQueue) closeAndWait() {
	q.mu.Lock()
	if !q.closed {
		q.closed = true
	}
	q.mu.Unlock()
	select {
	case q.wakeCh <- struct{}{}:
	default:
	}
	<-q.doneCh
}

// Driver orchestrates the native MSF lifecycle FSM, AMS1 dual-channel transport,
// transactional inbound push dispatcher, bounded state stores, and OneBot business ops.
type Driver struct {
	cfg   Config
	hooks *HostHooks
	log   *obs.Logger

	uidMap        *state.UidMap
	msgStore      *state.MessageStore
	reqStore      *state.RequestStore
	seenDeduper   *state.SeenEventDeduper
	mediaTokens   *state.MediaTokenStore
	readCache     *state.SingleFlightCache[any]
	historyGate   *state.HistoryRequestGate
	resIDPeers    *resIDPeerStore
	highwayClient *highway.Client

	sinkMu    sync.RWMutex
	eventSink func(model.Event)
	stateSink func(online bool, uin int64, nick string)
	sinkQ     *callbackQueue

	stateMu         sync.RWMutex
	snapshot        fsm.Status
	selfNick        string
	activeTransport *ams.Transport
	phaseCh         chan struct{}
	running         bool

	lcMu           sync.Mutex
	lifecycleGen   atomic.Uint64
	activeGen      atomic.Uint64
	lastSpawnedPID atomic.Int64
	pushMu         sync.Mutex
	runCtx       context.Context
	runCancel    context.CancelFunc
	queue        *loopQueue
	loopDone     chan struct{}
	effectWG     sync.WaitGroup

	// Single-owner fields mutated strictly inside runLoop.
	status            fsm.Status
	lastActiveUIN     int64
	preflight         *PreflightResult
	pendingSession    *ams.SessionRecord
	spawnedSession    *ams.SessionRecord
	activeConn        *connSession
	activeConnGen     uint64
	reconnectTimer    *time.Timer
	reconnectTimerGen uint64
	stableTimer       *time.Timer
	stableTimerGen    uint64
	heartbeatActive   bool
}

// New constructs a Driver with normalized configuration and optional HostHooks.
// No background goroutines are started until Start is called.
func New(cfg Config, hooks *HostHooks) *Driver {
	cfg = normalizeConfig(cfg)
	var hCopy HostHooks
	if hooks != nil {
		hCopy = *hooks
	}
	var log *obs.Logger
	if cfg.Logger != nil {
		log = cfg.Logger.Scope("msf.driver")
	}

	nowFn := hCopy.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	cacheOpts := state.SingleFlightCacheOptions{
		MaxEntries: cfg.CacheMaxEntries,
		DefaultTTL: cfg.CacheDefaultTTL,
		NowFunc:    nowFn,
	}
	gateOpts := cfg.HistoryGateOptions
	if gateOpts.NowFunc == nil {
		gateOpts.NowFunc = nowFn
	}

	initStatus := fsm.CreateInitialStatus()
	d := &Driver{
		cfg:         cfg,
		hooks:       &hCopy,
		log:         log,
		uidMap:      state.NewUidMap(cfg.UidMapCapacity),
		msgStore:    state.NewMessageStore(cfg.MessageStoreCap),
		reqStore:    state.NewRequestStore(cfg.RequestStoreCap),
		seenDeduper: state.NewSeenEventDeduper(cfg.SeenDeduperCap),
		mediaTokens: state.NewMediaTokenStore(cfg.MediaTokenCap),
		readCache:   state.NewSingleFlightCache[any](cacheOpts),
		historyGate: state.NewHistoryRequestGate(gateOpts),
		resIDPeers:  newResIDPeerStore(defaultResIDPeerCap),
		snapshot:    initStatus,
		status:      initStatus,
		phaseCh:     make(chan struct{}),
	}
	d.highwayClient = highway.NewClient(highway.ClientConfig{
		SendSSO: func(ctx context.Context, cmd string, body []byte) ([]byte, error) {
			resp, err := d.RawSSO(ctx, cmd, body)
			if err != nil {
				return nil, err
			}
			return resp.Body, nil
		},
		GetSelfUIN: func() uint64 {
			u := d.SelfUIN()
			if u <= 0 {
				return 0
			}
			return uint64(u)
		},
		Transport:    hCopy.HighwayTransport,
		Policy:       cfg.HighwayPolicy,
		ChunkSize:    cfg.HighwayChunkSize,
		ChunkTimeout: cfg.HighwayChunkTimout,
		SessionTTL:   cfg.HighwaySessionTTL,
		Now:          nowFn,
	})
	return d
}

// Start launches the single-owner FSM loop and dispatches EventStart.
// Start returns immediately after initiating the lifecycle; callers may await a
// specific phase using WaitPhase or observe state transitions via SetStateSink.
func (d *Driver) Start(ctx context.Context) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}

	d.lcMu.Lock()
	defer d.lcMu.Unlock()

	d.stateMu.RLock()
	curPhase := d.snapshot.Phase
	alreadyRunning := d.running
	d.stateMu.RUnlock()

	if curPhase == fsm.PhaseStopped {
		return ErrDriverStopped
	}
	if alreadyRunning {
		return ErrAlreadyStarted
	}
	if d.historyGate.Closed() {
		gateOpts := d.cfg.HistoryGateOptions
		if gateOpts.NowFunc == nil && d.hooks != nil && d.hooks.Now != nil {
			gateOpts.NowFunc = d.hooks.Now
		}
		d.historyGate = state.NewHistoryRequestGate(gateOpts)
	}

	lcGen := d.lifecycleGen.Add(1)
	d.runCtx, d.runCancel = context.WithCancel(context.Background())
	d.queue = newLoopQueue()
	d.loopDone = make(chan struct{})

	d.sinkMu.Lock()
	d.sinkQ = newCallbackQueue()
	d.sinkMu.Unlock()

	d.stateMu.Lock()
	d.running = true
	d.status = d.snapshot
	d.stateMu.Unlock()

	go d.runLoop()
	d.queue.push(loopMsg{
		lcGen: lcGen,
		kind:  msgFSMEvent,
		ev:    fsm.Event{Type: fsm.EventStart},
	})
	return nil
}

// Stop gracefully detaches (when DetachOnStop is true and connected) or closes channels
// without detaching (zero-drop mode), stops all timers and goroutines, and waits until
// every background worker has exited with zero goroutine leaks.
func (d *Driver) Stop(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}

	d.lcMu.Lock()
	defer d.lcMu.Unlock()

	d.stateMu.RLock()
	running := d.running
	st := d.snapshot
	d.stateMu.RUnlock()

	if !running {
		d.historyGate.Close()
		return nil
	}

	var detachWaitErr error
	if d.cfg.DetachOnStop && (st.Phase == fsm.PhaseWaitingLogin || st.Phase == fsm.PhaseReady) {
		lcGen := d.lifecycleGen.Load()
		d.queue.push(loopMsg{
			lcGen: lcGen,
			kind:  msgFSMEvent,
			ev:    fsm.Event{Type: fsm.EventDetachReq},
		})
		waitCtx := ctx
		var cancel context.CancelFunc
		if _, hasDeadline := ctx.Deadline(); !hasDeadline {
			waitCtx, cancel = context.WithTimeout(ctx, d.cfg.DetachDrainTimeout+3*time.Second)
		}
		_, err := d.WaitPhase(waitCtx, fsm.PhaseStopped, fsm.PhaseFaulted)
		if cancel != nil {
			cancel()
		}
		if err != nil {
			detachWaitErr = err
		}
	}

	// Bump lifecycleGen before shutting down so any late async callback is ignored.
	d.lifecycleGen.Add(1)
	if d.runCancel != nil {
		d.runCancel()
	}
	d.queue.push(loopMsg{kind: msgShutdown})
	<-d.loopDone
	d.effectWG.Wait()

	d.historyGate.Close()

	d.sinkMu.Lock()
	sq := d.sinkQ
	d.sinkQ = nil
	d.sinkMu.Unlock()
	if sq != nil {
		sq.closeAndWait()
	}

	d.stateMu.Lock()
	d.running = false
	d.activeTransport = nil
	d.stateMu.Unlock()

	return detachWaitErr
}

// Reset dispatches EventReset to transition Faulted back to Idle.
// Per the FSM absorbing-state invariant, Stopped ignores Reset.
func (d *Driver) Reset() fsm.Status {
	d.lcMu.Lock()
	defer d.lcMu.Unlock()

	d.stateMu.RLock()
	running := d.running
	cur := d.snapshot
	d.stateMu.RUnlock()

	if cur.Phase != fsm.PhaseFaulted {
		return cur
	}
	if !running {
		tr := fsm.Reduce(cur, fsm.Event{Type: fsm.EventReset}, d.cfg.FSMOptions)
		d.publishStatus(tr.Next)
		return tr.Next
	}
	lcGen := d.lifecycleGen.Load()
	d.queue.push(loopMsg{
		lcGen: lcGen,
		kind:  msgFSMEvent,
		ev:    fsm.Event{Type: fsm.EventReset},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	st, _ := d.WaitPhase(ctx, fsm.PhaseIdle)
	return st
}

// Status returns the latest immutable FSM status snapshot.
func (d *Driver) Status() fsm.Status {
	d.stateMu.RLock()
	defer d.stateMu.RUnlock()
	return d.snapshot
}

// Healthy reports whether the driver is in PhaseReady with an authenticated live Transport.
func (d *Driver) Healthy() bool {
	d.stateMu.RLock()
	st := d.snapshot
	tr := d.activeTransport
	d.stateMu.RUnlock()
	return st.Phase == fsm.PhaseReady && tr != nil && tr.IsConnected()
}

// Describe returns a concise human-readable diagnostic summary of the driver state.
func (d *Driver) Describe() string {
	st := d.Status()
	return fmt.Sprintf("msf(phase=%s kind=%s pid=%d uin=%d attempt=%d)",
		st.Phase, st.MsfKind, st.PID, st.UIN, st.ReconnectAttempt)
}

// SelfUIN returns the currently authenticated QQ UIN (0 if not yet logged in).
func (d *Driver) SelfUIN() int64 {
	return d.Status().UIN
}

// SelfNick returns the cached nickname of the logged-in QQ account if known.
func (d *Driver) SelfNick() string {
	d.stateMu.RLock()
	defer d.stateMu.RUnlock()
	return d.selfNick
}

// PID returns the current hooked/discovered QQNT host PID (0 if none).
func (d *Driver) PID() int {
	return d.Status().PID
}

// SetEventSink registers the callback invoked for every normalized inbound model.Event.
func (d *Driver) SetEventSink(fn func(model.Event)) {
	d.sinkMu.Lock()
	d.eventSink = fn
	d.sinkMu.Unlock()
}

// SetStateSink registers the callback invoked on EMIT_ONLINE / EMIT_OFFLINE transitions.
func (d *Driver) SetStateSink(fn func(online bool, uin int64, nick string)) {
	d.sinkMu.Lock()
	d.stateSink = fn
	d.sinkMu.Unlock()
}

// WaitPhase blocks until the driver enters one of targets or ctx expires.
func (d *Driver) WaitPhase(ctx context.Context, targets ...fsm.Phase) (fsm.Status, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	matches := func(p fsm.Phase) bool {
		for _, t := range targets {
			if p == t {
				return true
			}
		}
		return false
	}
	for {
		d.stateMu.RLock()
		st := d.snapshot
		ch := d.phaseCh
		d.stateMu.RUnlock()
		if matches(st.Phase) {
			return st, nil
		}
		select {
		case <-ch:
		case <-ctx.Done():
			return d.Status(), ctx.Err()
		}
	}
}

// DiagDump fetches a diagnostic snapshot from the native bridge via AMS1 DIAG_DUMP
// and enriches it with current driver FSM status fields.
func (d *Driver) DiagDump(ctx context.Context) (map[string]any, error) {
	tr := d.currentTransport()
	if tr == nil || !tr.IsConnected() {
		return nil, fmt.Errorf("%w: transport not connected", model.ErrOffline)
	}
	meta, err := tr.DiagDump(ctx, true)
	if err != nil {
		return nil, err
	}
	out := make(map[string]any, len(meta)+6)
	for k, v := range meta {
		out[k] = v
	}
	st := d.Status()
	out["driver_phase"] = st.Phase.String()
	out["driver_pid"] = st.PID
	out["driver_gen"] = st.Gen
	out["driver_msf_kind"] = string(st.MsfKind)
	out["driver_uin"] = st.UIN
	out["driver_reconnect_attempt"] = st.ReconnectAttempt
	return out, nil
}

// RawSSO sends a raw NTQQ SSO command over the authenticated AMS1 dual-channel Transport.
func (d *Driver) RawSSO(ctx context.Context, cmd string, body []byte) (*ams.SSOResponse, error) {
	if strings.TrimSpace(cmd) == "" {
		return nil, errors.New("msf/driver: sso cmd must not be empty")
	}
	tr := d.currentTransport()
	if tr == nil || !tr.IsConnected() {
		return nil, fmt.Errorf("%w: transport not connected", model.ErrOffline)
	}
	return tr.SendSSO(ctx, cmd, body, nil)
}

// CleanCache clears read caches, Highway session cache, and forward peer mappings.
func (d *Driver) CleanCache() {
	d.readCache.Invalidate("")
	d.highwayClient.InvalidateSession()
	d.resIDPeers.clear()
}

// UidMap returns the driver's bounded bidirectional UIN<->UID index.
func (d *Driver) UidMap() *state.UidMap { return d.uidMap }

// MessageStore returns the driver's bounded message store.
func (d *Driver) MessageStore() *state.MessageStore { return d.msgStore }

// RequestStore returns the driver's bounded friend/group request store.
func (d *Driver) RequestStore() *state.RequestStore { return d.reqStore }

// MediaTokens returns the driver's bounded inbound/outbound media token index.
func (d *Driver) MediaTokens() *state.MediaTokenStore { return d.mediaTokens }

func (d *Driver) currentTransport() *ams.Transport {
	d.stateMu.RLock()
	tr := d.activeTransport
	d.stateMu.RUnlock()
	return tr
}

func (d *Driver) setActiveTransport(tr *ams.Transport) {
	d.stateMu.Lock()
	d.activeTransport = tr
	d.stateMu.Unlock()
}

func (d *Driver) setSelfNick(nick string) {
	clean := strings.TrimSpace(nick)
	if clean == "" {
		return
	}
	d.stateMu.Lock()
	d.selfNick = clean
	d.stateMu.Unlock()
}

func (d *Driver) publishStatus(st fsm.Status) {
	d.stateMu.Lock()
	d.snapshot = st
	oldCh := d.phaseCh
	d.phaseCh = make(chan struct{})
	d.stateMu.Unlock()
	close(oldCh)
}

func (d *Driver) enqueueStateSink(online bool, uin int64, nick string) {
	d.sinkMu.RLock()
	fn := d.stateSink
	sq := d.sinkQ
	d.sinkMu.RUnlock()
	if fn == nil {
		return
	}
	if sq != nil {
		sq.enqueue(func() { fn(online, uin, nick) })
		return
	}
	fn(online, uin, nick)
}

func (d *Driver) enqueueEventSink(ev model.Event) {
	d.sinkMu.RLock()
	fn := d.eventSink
	sq := d.sinkQ
	d.sinkMu.RUnlock()
	if fn == nil {
		return
	}
	if sq != nil {
		sq.enqueue(func() { fn(ev) })
		return
	}
	fn(ev)
}

func (d *Driver) clearAccountState(reason error) {
	d.readCache.Invalidate("")
	d.historyGate.Clear(reason)
	d.uidMap.Clear()
	d.msgStore.Clear()
	d.reqStore.Clear()
	d.seenDeduper.Clear()
	d.mediaTokens.Clear()
	d.highwayClient.InvalidateSession()
	d.resIDPeers.clear()
	d.stateMu.Lock()
	d.selfNick = ""
	d.stateMu.Unlock()
}

func (d *Driver) checkUINSwitch(nextUIN int64) {
	if nextUIN <= 0 {
		return
	}
	if d.lastActiveUIN > 0 && d.lastActiveUIN != nextUIN {
		if d.log != nil {
			d.log.Infof("msf uin switched %d -> %d, clearing account caches", d.lastActiveUIN, nextUIN)
		}
		d.clearAccountState(fmt.Errorf("msf/driver: account switched %d -> %d", d.lastActiveUIN, nextUIN))
	}
	d.lastActiveUIN = nextUIN
}

// ============================================================================
// Single-owner FSM event loop and 13-Effect executor
// ============================================================================

func (d *Driver) runLoop() {
	defer close(d.loopDone)

	for {
		batch := d.queue.drain()
		if len(batch) == 0 {
			<-d.queue.wakeCh
			continue
		}
		for _, msg := range batch {
			if msg.kind == msgShutdown {
				d.handleShutdownLocked()
				return
			}
			d.handleLoopMsg(msg)
		}
	}
}

func (d *Driver) handleShutdownLocked() {
	d.stopReconnectTimer()
	d.stopStableOnlineTimer()
	d.heartbeatActive = false

	wasReady := d.status.Phase == fsm.PhaseReady
	prevUIN := d.status.UIN
	d.closeActiveChannels()

	if wasReady {
		d.enqueueStateSink(false, prevUIN, d.SelfNick())
	}

	if d.status.Phase != fsm.PhaseStopped && d.status.Phase != fsm.PhaseFaulted {
		d.status.Phase = fsm.PhaseStopped
		d.publishStatus(d.status)
	}
}

func (d *Driver) handleLoopMsg(msg loopMsg) {
	curGen := d.lifecycleGen.Load()
	if msg.lcGen != curGen {
		// Stale async completion from a previous lifecycle generation.
		if msg.conn != nil && msg.conn.tr != nil {
			d.closeTransport(msg.conn.tr)
		}
		return
	}
	if msg.connGen != 0 && msg.connGen != d.activeConnGen {
		// Stale callback from a superseded transport connection.
		if msg.conn != nil && msg.conn.tr != nil {
			d.closeTransport(msg.conn.tr)
		}
		return
	}

	switch msg.kind {
	case msgFSMEvent:
		d.applyEvent(msg.ev)

	case msgPreflightDone:
		if d.status.Phase != fsm.PhasePreflight {
			return
		}
		if msg.err != nil {
			d.applyEvent(fsm.Event{Type: fsm.EventPreflightFail, Reason: msg.err.Error()})
			return
		}
		d.preflight = msg.preflight
		d.applyEvent(fsm.Event{Type: fsm.EventPreflightOK})

	case msgDiscoverDone:
		if d.status.Phase != fsm.PhaseDiscovering {
			return
		}
		if msg.err != nil {
			d.applyEvent(fsm.Event{Type: fsm.EventDiscoverFail, Reason: msg.err.Error()})
			return
		}
		res := msg.discover
		if res == nil {
			d.applyEvent(fsm.Event{Type: fsm.EventNeedSpawn})
			return
		}
		switch res.Kind {
		case DiscoverSessionFound:
			if res.Session == nil {
				d.applyEvent(fsm.Event{Type: fsm.EventDiscoverFail, Reason: "discover returned SESSION_FOUND with nil session"})
				return
			}
			d.pendingSession = res.Session
			d.applyEvent(fsm.Event{
				Type: fsm.EventSessionFound,
				PID:  int(res.Session.PID),
				Gen:  res.Session.Gen,
			})
		case DiscoverProcessFound:
			if res.PID <= 0 {
				d.applyEvent(fsm.Event{Type: fsm.EventDiscoverFail, Reason: "discover returned PROCESS_FOUND with invalid pid"})
				return
			}
			d.applyEvent(fsm.Event{
				Type: fsm.EventProcessFound,
				PID:  res.PID,
			})
		default:
			d.applyEvent(fsm.Event{Type: fsm.EventNeedSpawn})
		}

	case msgSpawnDone:
		if d.status.Phase != fsm.PhaseLaunching {
			return
		}
		if msg.err != nil {
			d.applyEvent(fsm.Event{Type: fsm.EventSpawnFail, Reason: msg.err.Error()})
			return
		}
		if msg.spawn == nil || msg.spawn.PID <= 0 {
			d.applyEvent(fsm.Event{Type: fsm.EventSpawnFail, Reason: "spawn returned invalid pid"})
			return
		}
		d.spawnedSession = msg.spawn.Session
		d.lastSpawnedPID.Store(int64(msg.spawn.PID))
		d.applyEvent(fsm.Event{Type: fsm.EventSpawnedPID, PID: msg.spawn.PID})

	case msgAttachDone:
		if d.status.Phase != fsm.PhaseAttaching {
			return
		}
		if msg.err != nil {
			d.applyEvent(fsm.Event{Type: fsm.EventAttachFail, Reason: msg.err.Error()})
			return
		}
		if msg.handoff == nil || msg.handoff.Session == nil {
			d.applyEvent(fsm.Event{Type: fsm.EventAttachFail, Reason: "attach returned nil handoff session"})
			return
		}
		d.pendingSession = msg.handoff.Session
		pid := msg.handoff.PID
		if pid <= 0 {
			pid = int(msg.handoff.Session.PID)
		}
		gen := msg.handoff.Gen
		if gen == "" {
			gen = msg.handoff.Session.Gen
		}
		d.applyEvent(fsm.Event{
			Type: fsm.EventHandoffOK,
			PID:  pid,
			Gen:  gen,
		})

	case msgConnectDone:
		if d.status.Phase != fsm.PhaseConnecting {
			if msg.conn != nil && msg.conn.tr != nil {
				d.closeTransport(msg.conn.tr)
			}
			return
		}
		if msg.err != nil {
			if msg.conn != nil && msg.conn.tr != nil {
				d.closeTransport(msg.conn.tr)
			}
			d.applyEvent(fsm.Event{Type: fsm.EventConnErrorOrTimeout, Reason: msg.err.Error()})
			return
		}
		d.activeConn = msg.conn
		if msg.conn != nil && msg.conn.tr != nil {
			d.setActiveTransport(msg.conn.tr)
		}
		d.applyEvent(fsm.Event{Type: fsm.EventBothConnected})

	case msgAuthDone:
		if d.status.Phase != fsm.PhaseAuthenticating {
			return
		}
		if msg.err != nil {
			d.applyEvent(fsm.Event{Type: fsm.EventAuthFailOrTimeout, Reason: msg.err.Error()})
			return
		}
		ar := msg.authRes
		if ar == nil {
			d.applyEvent(fsm.Event{Type: fsm.EventAuthFailOrTimeout, Reason: "empty auth result"})
			return
		}
		kind := parseMsfKind(ar.MsfKind)
		uin := int64(ar.UIN)
		if nick := extractMetaString(ar.Meta, "nickname", "nick"); nick != "" {
			d.setSelfNick(nick)
		}
		d.checkUINSwitch(uin)
		if ar.Ready {
			d.applyEvent(fsm.Event{Type: fsm.EventAuthOKReady, MsfKind: kind, UIN: uin})
		} else {
			d.applyEvent(fsm.Event{Type: fsm.EventAuthOKNotReady, MsfKind: kind, UIN: uin})
		}
		d.flushEarlyConnEvents(msg.conn)

	case msgStateUpdate:
		d.applyStateUpdateMeta(msg.meta)

	case msgSelfNickResolved:
		if d.status.Phase != fsm.PhaseReady || d.status.UIN != msg.uin || d.SelfNick() != "" {
			return
		}
		d.setSelfNick(msg.nick)
		if nick := d.SelfNick(); nick != "" {
			d.enqueueStateSink(true, msg.uin, nick)
		}

	case msgReconnectTimer:
		if msg.timerGen != d.reconnectTimerGen || d.status.Phase != fsm.PhaseReconnecting {
			return
		}
		d.reconnectTimer = nil
		d.applyEvent(fsm.Event{Type: fsm.EventBackoffFired})

	case msgStableOnlineTimer:
		if msg.timerGen != d.stableTimerGen || d.status.Phase != fsm.PhaseReady {
			return
		}
		d.stableTimer = nil
		tr := d.currentTransport()
		if tr == nil || !tr.IsConnected() {
			return
		}
		d.applyEvent(fsm.Event{Type: fsm.EventStableOnlineReset})
	}
}

func (d *Driver) applyStateUpdateMeta(meta map[string]any) {
	if len(meta) == 0 {
		return
	}
	if nick := extractMetaString(meta, "nickname", "nick"); nick != "" {
		d.setSelfNick(nick)
	}
	kind := parseMsfKind(extractMetaString(meta, "msf_kind"))
	if kind == fsm.MsfKindUnknown {
		kind = d.status.MsfKind
	}
	uin := extractMetaInt64(meta, "uin")
	if uin <= 0 {
		uin = d.status.UIN
	}
	ready, hasReady := meta["ready"].(bool)
	stateName := extractMetaString(meta, "state")
	if !hasReady {
		ready = strings.EqualFold(stateName, "ready")
	}

	if ready {
		d.checkUINSwitch(uin)
		if d.status.Phase == fsm.PhaseWaitingLogin {
			d.applyEvent(fsm.Event{
				Type:    fsm.EventStateReady,
				MsfKind: kind,
				UIN:     uin,
			})
			return
		}
		if d.status.Phase == fsm.PhaseReady && uin > 0 && uin != d.status.UIN {
			d.status.UIN = uin
			d.publishStatus(d.status)
			nick := d.SelfNick()
			d.enqueueStateSink(true, uin, nick)
			if nick == "" {
				d.scheduleSelfNickBackfill(d.lifecycleGen.Load(), d.activeConnGen, uin)
			}
		}
		return
	}

	if d.status.Phase == fsm.PhaseReady {
		reason := extractMetaString(meta, "reason", "state")
		if reason == "" {
			reason = "not_ready"
		}
		d.applyEvent(fsm.Event{
			Type:   fsm.EventStateNotReady,
			Reason: reason,
		})
	}
}

func (d *Driver) flushEarlyConnEvents(cs *connSession) {
	if cs == nil {
		return
	}
	// Hold pushMu across flipping authDispatched and replaying earlyPackets so
	// readLoop packets arriving right after AUTH_OK are strictly serialized after
	// sticky early frames without reversing wire order.
	d.pushMu.Lock()
	cs.mu.Lock()
	cs.authDispatched = true
	states := cs.earlyStates
	cs.earlyStates = nil
	packets := cs.earlyPackets
	cs.earlyPackets = nil
	closeReason := cs.earlyCloseReason
	cs.earlyCloseReason = ""
	cs.mu.Unlock()

	for _, meta := range states {
		d.applyStateUpdateMeta(meta)
	}
	for _, f := range packets {
		d.processInboundFrameLocked(cs.lcGen, cs.connGen, f)
	}
	d.pushMu.Unlock()

	if closeReason != "" {
		d.applyEvent(fsm.Event{
			Type:   fsm.EventChannelClosed,
			Reason: closeReason,
		})
	}
}

func (d *Driver) applyEvent(ev fsm.Event) {
	prev := d.status
	tr := fsm.Reduce(prev, ev, d.cfg.FSMOptions)
	d.status = tr.Next
	d.publishStatus(tr.Next)

	if prev.Phase != tr.Next.Phase && d.log != nil {
		d.log.Debugf("msf fsm %s --%s--> %s (pid=%d uin=%d attempt=%d err=%q)",
			prev.Phase, ev.Type, tr.Next.Phase, tr.Next.PID, tr.Next.UIN, tr.Next.ReconnectAttempt, tr.Next.LastError)
	}

	// Arm STABLE_ONLINE_RESET timer when entering Ready; immediately cancel when leaving Ready.
	if prev.Phase != fsm.PhaseReady && tr.Next.Phase == fsm.PhaseReady {
		d.armStableOnlineTimer()
	} else if prev.Phase == fsm.PhaseReady && tr.Next.Phase != fsm.PhaseReady {
		d.stopStableOnlineTimer()
	}

	if prev.Phase == fsm.PhaseReconnecting && tr.Next.Phase != fsm.PhaseReconnecting {
		d.stopReconnectTimer()
	}

	for _, eff := range tr.Effects {
		d.executeEffect(eff)
	}
}

func (d *Driver) executeEffect(eff fsm.Effect) {
	lcGen := d.lifecycleGen.Load()

	switch eff.Type {
	case fsm.EffectRunPreflight:
		d.spawnEffect(lcGen, func(ctx context.Context) {
			fn := d.hooks.Preflight
			if fn == nil {
				fn = defaultPreflight
			}
			res, err := fn(ctx, d.cfg)
			d.queue.push(loopMsg{
				lcGen:     lcGen,
				kind:      msgPreflightDone,
				preflight: res,
				err:       err,
			})
		})

	case fsm.EffectRunDiscover:
		d.spawnEffect(lcGen, func(ctx context.Context) {
			fn := d.hooks.Discover
			if fn == nil {
				fn = d.defaultDiscover
			}
			res, err := fn(ctx, d.cfg)
			d.queue.push(loopMsg{
				lcGen:    lcGen,
				kind:     msgDiscoverDone,
				discover: res,
				err:      err,
			})
		})

	case fsm.EffectRunSpawn:
		var compat *ams.HandoffCompatConfig
		if d.preflight != nil {
			compat = d.preflight.Handoff
		}
		d.spawnEffect(lcGen, func(ctx context.Context) {
			handoff, err := d.buildHandoff(0, compat)
			if err != nil {
				d.queue.push(loopMsg{lcGen: lcGen, kind: msgSpawnDone, err: err})
				return
			}
			defer handoff.Zero()
			fn := d.hooks.Spawn
			if fn == nil {
				fn = d.defaultSpawn
			}
			res, err := fn(ctx, d.cfg, handoff)
			d.queue.push(loopMsg{
				lcGen: lcGen,
				kind:  msgSpawnDone,
				spawn: res,
				err:   err,
			})
		})

	case fsm.EffectRunAttach:
		pid := eff.PID
		spawned := d.spawnedSession
		d.spawnedSession = nil
		var compat *ams.HandoffCompatConfig
		if d.preflight != nil {
			compat = d.preflight.Handoff
		}
		d.spawnEffect(lcGen, func(ctx context.Context) {
			// If RUN_SPAWN already bootstrapped the bridge session for this PID, reuse it.
			if spawned != nil && int(spawned.PID) == pid {
				d.queue.push(loopMsg{
					lcGen: lcGen,
					kind:  msgAttachDone,
					handoff: &HandoffResult{
						PID:     int(spawned.PID),
						Gen:     spawned.Gen,
						Session: spawned,
					},
				})
				return
			}
			handoff, err := d.buildHandoff(uint32(max(pid, 0)), compat)
			if err != nil {
				d.queue.push(loopMsg{lcGen: lcGen, kind: msgAttachDone, err: err})
				return
			}
			defer handoff.Zero()
			fn := d.hooks.Attach
			if fn == nil {
				fn = d.defaultAttach
			}
			res, err := fn(ctx, d.cfg, pid, handoff)
			d.queue.push(loopMsg{
				lcGen:   lcGen,
				kind:    msgAttachDone,
				handoff: res,
				err:     err,
			})
		})

	case fsm.EffectConnectChannels:
		d.closeActiveChannels()
		d.activeConnGen++
		d.activeGen.Store(d.activeConnGen)
		connGen := d.activeConnGen
		sess := d.pendingSession
		d.spawnEffect(lcGen, func(ctx context.Context) {
			d.runConnectEffect(ctx, lcGen, connGen, eff.PID, eff.Gen, sess)
		})

	case fsm.EffectStartAuth:
		cs := d.activeConn
		connGen := d.activeConnGen
		d.spawnEffect(lcGen, func(ctx context.Context) {
			if cs == nil {
				d.queue.push(loopMsg{
					lcGen:   lcGen,
					connGen: connGen,
					kind:    msgAuthDone,
					err:     errors.New("start auth without active connection"),
				})
				return
			}
			if cs.authErr != nil {
				d.queue.push(loopMsg{
					lcGen:   lcGen,
					connGen: connGen,
					kind:    msgAuthDone,
					conn:    cs,
					err:     cs.authErr,
				})
				return
			}
			res := cs.authRes
			var err error
			if d.hooks.StartAuth != nil {
				res, err = d.hooks.StartAuth(ctx, cs.tr, cs.authRes)
			}
			d.queue.push(loopMsg{
				lcGen:   lcGen,
				connGen: connGen,
				kind:    msgAuthDone,
				conn:    cs,
				authRes: res,
				err:     err,
			})
		})

	case fsm.EffectStartHeartbeat:
		d.heartbeatActive = true
		if d.hooks.StartHeartbeat != nil {
			d.hooks.StartHeartbeat(d.currentTransport())
		}

	case fsm.EffectStopHeartbeat:
		d.heartbeatActive = false
		if d.hooks.StopHeartbeat != nil {
			d.hooks.StopHeartbeat(d.currentTransport())
		}

	case fsm.EffectSendDetach:
		tr := d.currentTransport()
		drainTimeout := d.cfg.DetachDrainTimeout
		rpcTimeout := d.cfg.DetachTimeout
		if rpcTimeout <= 0 {
			rpcTimeout = drainTimeout + 2*time.Second
		}
		d.spawnEffect(lcGen, func(ctx context.Context) {
			if tr == nil {
				d.queue.push(loopMsg{
					lcGen: lcGen,
					kind:  msgFSMEvent,
					ev:    fsm.Event{Type: fsm.EventDetachOK},
				})
				return
			}
			detCtx, cancel := context.WithTimeout(ctx, rpcTimeout)
			defer cancel()
			var (
				res *ams.DetachResult
				err error
			)
			if d.hooks.SendDetach != nil {
				res, err = d.hooks.SendDetach(detCtx, tr, drainTimeout)
			} else {
				res, err = tr.Detach(detCtx, drainTimeout)
			}
			if err != nil {
				// Critical invariant: timeout or transport error MUST dispatch
				// DETACH_BUSY_TIMEOUT so the FSM never stalls in Detaching.
				d.queue.push(loopMsg{
					lcGen: lcGen,
					kind:  msgFSMEvent,
					ev:    fsm.Event{Type: fsm.EventDetachBusyTimeout, ActiveRefs: 0},
				})
				return
			}
			if res != nil && res.OK {
				d.queue.push(loopMsg{
					lcGen: lcGen,
					kind:  msgFSMEvent,
					ev:    fsm.Event{Type: fsm.EventDetachOK},
				})
				return
			}
			activeRefs := 0
			if res != nil {
				activeRefs = int(res.ActiveRefs)
			}
			d.queue.push(loopMsg{
				lcGen: lcGen,
				kind:  msgFSMEvent,
				ev:    fsm.Event{Type: fsm.EventDetachBusyTimeout, ActiveRefs: activeRefs},
			})
		})

	case fsm.EffectCloseChannels:
		d.closeActiveChannels()

	case fsm.EffectScheduleReconnect:
		d.armReconnectTimer(eff.Delay)

	case fsm.EffectEmitOnline:
		d.checkUINSwitch(eff.UIN)
		nick := d.SelfNick()
		d.enqueueStateSink(true, eff.UIN, nick)
		if eff.UIN > 0 && nick == "" {
			d.scheduleSelfNickBackfill(lcGen, d.activeConnGen, eff.UIN)
		}

	case fsm.EffectEmitOffline:
		d.enqueueStateSink(false, d.status.UIN, d.SelfNick())
	}
}

func (d *Driver) scheduleSelfNickBackfill(lcGen, connGen uint64, uin int64) {
	if uin <= 0 {
		return
	}
	d.spawnEffect(lcGen, func(ctx context.Context) {
		fetchCtx, cancel := context.WithTimeout(ctx, selfNickFetchTimeout)
		defer cancel()
		prof, err := d.UserProfile(fetchCtx, uin)
		if err != nil || prof == nil {
			return
		}
		if prof.UIN > 0 && prof.UIN != uin {
			return
		}
		nick := strings.TrimSpace(prof.Nickname)
		if nick == "" {
			nick = strings.TrimSpace(prof.Remark)
		}
		if nick == "" {
			return
		}
		if d.lifecycleGen.Load() != lcGen || d.activeGen.Load() != connGen {
			return
		}
		d.queue.push(loopMsg{
			lcGen:   lcGen,
			connGen: connGen,
			kind:    msgSelfNickResolved,
			uin:     uin,
			nick:    nick,
		})
	})
}

func (d *Driver) runConnectEffect(
	ctx context.Context,
	lcGen uint64,
	connGen uint64,
	pid int,
	gen string,
	sess *ams.SessionRecord,
) {
	if sess == nil {
		d.queue.push(loopMsg{
			lcGen:   lcGen,
			connGen: connGen,
			kind:    msgConnectDone,
			err:     errors.New("connect channels missing session record"),
		})
		return
	}

	cs := &connSession{
		lcGen:   lcGen,
		connGen: connGen,
	}
	var ctrlDialed atomic.Bool

	opts := ams.TransportOptions{
		CtrlEndpoint:      sess.CtrlEndpoint,
		RecvEndpoint:      sess.RecvEndpoint,
		PID:               sess.PID,
		GenHex:            sess.Gen,
		AuthTokenHex:      sess.AuthTokenHex,
		Dialer:            d.hooks.Dialer,
		Logger:            d.log,
		AuthTimeout:       d.cfg.AuthTimeout,
		AckTimeout:        d.cfg.AckTimeout,
		ReplyTimeout:      d.cfg.ReplyTimeout,
		HeartbeatInterval: d.cfg.HeartbeatInterval,
		PingTimeout:       d.cfg.PingTimeout,
		MaxMissedPongs:    d.cfg.MaxMissedPongs,
		MaxPendingRPC:     d.cfg.MaxPendingRPC,
		DisableHeartbeat:  d.cfg.DisableHeartbeat,
		OnChannelConnected: func(ch ams.Channel) {
			if ch == ams.ChannelCtrl {
				ctrlDialed.Store(true)
			}
		},
		OnStateUpdate: func(meta map[string]any) {
			if d.lifecycleGen.Load() != lcGen {
				return
			}
			cp := cloneAnyMap(meta)
			cs.mu.Lock()
			if !cs.authDispatched {
				cs.earlyStates = append(cs.earlyStates, cp)
				cs.mu.Unlock()
				return
			}
			cs.mu.Unlock()
			d.queue.push(loopMsg{
				lcGen:   lcGen,
				connGen: connGen,
				kind:    msgStateUpdate,
				meta:    cp,
			})
		},
		OnRecvPacket: func(frame ams.Frame) {
			if d.lifecycleGen.Load() != lcGen {
				return
			}
			cs.mu.Lock()
			if !cs.authDispatched {
				cs.earlyPackets = append(cs.earlyPackets, frame)
				cs.mu.Unlock()
				return
			}
			cs.mu.Unlock()
			d.handleInboundFrame(lcGen, connGen, frame)
		},
		OnQueueOverflow: func(meta map[string]any) {
			if d.log != nil {
				d.log.Warnf("msf native recv ring overflow: %v", meta)
			}
		},
		OnChannelClosed: func(ch ams.Channel, reason string) {
			if d.lifecycleGen.Load() != lcGen {
				return
			}
			fullReason := fmt.Sprintf("%s:%s", ch, reason)
			cs.mu.Lock()
			if !cs.authDispatched {
				if cs.earlyCloseReason == "" {
					cs.earlyCloseReason = fullReason
				}
				cs.mu.Unlock()
				return
			}
			cs.mu.Unlock()
			d.queue.push(loopMsg{
				lcGen:   lcGen,
				connGen: connGen,
				kind:    msgFSMEvent,
				ev: fsm.Event{
					Type:   fsm.EventChannelClosed,
					Reason: fullReason,
				},
			})
		},
	}
	if opts.PID == 0 && pid > 0 {
		opts.PID = uint32(pid)
	}
	if opts.GenHex == "" {
		opts.GenHex = gen
	}

	var (
		tr      *ams.Transport
		authRes *ams.AuthResult
		err     error
	)
	if d.hooks.ConnectChannels != nil {
		tr, authRes, err = d.hooks.ConnectChannels(ctx, sess, opts)
	} else {
		tr, err = ams.NewTransport(opts)
		if err == nil {
			authRes, err = tr.Connect(ctx)
		}
	}

	if err != nil {
		if tr != nil {
			d.closeTransport(tr)
		}
		if ctrlDialed.Load() && isAuthFailure(err) {
			// Channels dialed, handshake failed -> surface through Authenticating -> AUTH_FAIL_OR_TIMEOUT.
			cs.authErr = err
			d.queue.push(loopMsg{
				lcGen:   lcGen,
				connGen: connGen,
				kind:    msgConnectDone,
				conn:    cs,
			})
			return
		}
		d.queue.push(loopMsg{
			lcGen:   lcGen,
			connGen: connGen,
			kind:    msgConnectDone,
			err:     err,
		})
		return
	}

	cs.tr = tr
	cs.authRes = authRes
	d.queue.push(loopMsg{
		lcGen:   lcGen,
		connGen: connGen,
		kind:    msgConnectDone,
		conn:    cs,
	})
}

func (d *Driver) buildHandoff(pid uint32, compat *ams.HandoffCompatConfig) (*ams.HandoffPayload, error) {
	runtimeDir := strings.TrimSpace(d.cfg.RuntimeDir)
	if runtimeDir == "" {
		var err error
		runtimeDir, err = ams.EnsureSafeRuntimeDir("")
		if err != nil {
			return nil, err
		}
	}
	nowFn := time.Now
	if d.hooks != nil && d.hooks.Now != nil {
		nowFn = d.hooks.Now
	}
	return ams.BuildHandoffPayload(ams.HandoffBuildOptions{
		PID:        pid,
		Arch:       archFromPlatform(d.cfg.Platform),
		RuntimeDir: runtimeDir,
		PipePrefix: d.cfg.PipePrefix,
		Compat:     compat,
		TTL:        d.cfg.HandoffTTL,
		Now:        nowFn(),
	})
}

func (d *Driver) closeActiveChannels() {
	d.activeConnGen++
	d.activeGen.Store(d.activeConnGen)
	var tr *ams.Transport
	if d.activeConn != nil {
		tr = d.activeConn.tr
		d.activeConn = nil
	}
	if cur := d.currentTransport(); cur != nil && tr == nil {
		tr = cur
	}
	d.setActiveTransport(nil)
	if tr != nil {
		d.closeTransport(tr)
	}
}

func (d *Driver) closeTransport(tr *ams.Transport) {
	if tr == nil {
		return
	}
	if d.hooks != nil && d.hooks.CloseChannels != nil {
		d.hooks.CloseChannels(tr)
		return
	}
	_ = tr.Close()
}

func (d *Driver) armReconnectTimer(delay time.Duration) {
	d.stopReconnectTimer()
	if delay < 0 {
		delay = 0
	}
	d.reconnectTimerGen++
	tGen := d.reconnectTimerGen
	lcGen := d.lifecycleGen.Load()
	d.reconnectTimer = time.AfterFunc(delay, func() {
		if d.lifecycleGen.Load() != lcGen {
			return
		}
		d.queue.push(loopMsg{
			lcGen:    lcGen,
			timerGen: tGen,
			kind:     msgReconnectTimer,
		})
	})
}

func (d *Driver) stopReconnectTimer() {
	d.reconnectTimerGen++
	if d.reconnectTimer != nil {
		d.reconnectTimer.Stop()
		d.reconnectTimer = nil
	}
}

func (d *Driver) armStableOnlineTimer() {
	d.stopStableOnlineTimer()
	delay := d.cfg.StableOnlineReset
	if delay <= 0 {
		return
	}
	d.stableTimerGen++
	tGen := d.stableTimerGen
	lcGen := d.lifecycleGen.Load()
	d.stableTimer = time.AfterFunc(delay, func() {
		if d.lifecycleGen.Load() != lcGen {
			return
		}
		d.queue.push(loopMsg{
			lcGen:    lcGen,
			timerGen: tGen,
			kind:     msgStableOnlineTimer,
		})
	})
}

func (d *Driver) stopStableOnlineTimer() {
	d.stableTimerGen++
	if d.stableTimer != nil {
		d.stableTimer.Stop()
		d.stableTimer = nil
	}
}

func (d *Driver) spawnEffect(lcGen uint64, fn func(ctx context.Context)) {
	ctx := d.runCtx
	d.effectWG.Add(1)
	go func() {
		defer d.effectWG.Done()
		if d.lifecycleGen.Load() != lcGen {
			return
		}
		fn(ctx)
	}()
}

func parseMsfKind(raw string) fsm.MsfKind {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "legacy":
		return fsm.MsfKindLegacy
	case "core":
		return fsm.MsfKindCore
	default:
		return fsm.MsfKindUnknown
	}
}

func isAuthFailure(err error) bool {
	return errors.Is(err, ams.ErrAuthFailed) ||
		errors.Is(err, ams.ErrAuthTimeout) ||
		errors.Is(err, ams.ErrAuthRequired) ||
		errors.Is(err, ams.ErrRateLimited)
}

func cloneAnyMap(src map[string]any) map[string]any {
	if len(src) == 0 {
		return nil
	}
	out := make(map[string]any, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func extractMetaString(m map[string]any, keys ...string) string {
	if len(m) == 0 {
		return ""
	}
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	return ""
}

func extractMetaInt64(m map[string]any, key string) int64 {
	if len(m) == 0 {
		return 0
	}
	v, ok := m[key]
	if !ok || v == nil {
		return 0
	}
	switch n := v.(type) {
	case float64:
		if n > 0 {
			return int64(n)
		}
	case int64:
		if n > 0 {
			return n
		}
	case uint64:
		if n > 0 && n <= 0x7fffffffffffffff {
			return int64(n)
		}
	case int:
		if n > 0 {
			return int64(n)
		}
	case json.Number:
		if parsed, err := n.Int64(); err == nil && parsed > 0 {
			return parsed
		}
	}
	return 0
}

// isPushCmd reports whether cmd is a supported inbound NTQQ OlPush command.
func isPushCmd(cmd string) bool {
	return cmd == codec.CmdPushMsg || cmd == codec.CmdLegacyPushMsg
}
