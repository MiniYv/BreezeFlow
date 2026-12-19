package state

import (
	"context"
	"errors"
	"sync"
	"time"
)

const (
	// DefaultHistoryMaxGlobal is the default global concurrent history request limit.
	DefaultHistoryMaxGlobal = 4
	// DefaultHistoryMaxPerPeer is the default per-peer concurrent history request limit.
	DefaultHistoryMaxPerPeer = 1
	// DefaultHistoryMinInterval is the default per-peer cooldown between request starts.
	DefaultHistoryMinInterval = 200 * time.Millisecond
	// DefaultHistoryMaxQueue is the default maximum queued history requests before rejection.
	DefaultHistoryMaxQueue = 64
)

var (
	// ErrHistoryQueueFull is returned immediately when the pending queue reaches MaxQueue.
	ErrHistoryQueueFull = errors.New("msf/state: history request queue full")
	// ErrHistoryGateClosed is returned when the gate has been closed or cleared without custom reason.
	ErrHistoryGateClosed = errors.New("msf/state: history request gate closed")
	// ErrNilTask is returned when a nil task function is passed to HistoryRequestGate.
	ErrNilTask = errors.New("msf/state: nil history task")
)

// HistoryGateOptions configures a HistoryRequestGate.
type HistoryGateOptions struct {
	MaxGlobal       int
	MaxPerPeer      int
	MinInterval     time.Duration
	DisableCooldown bool
	MaxQueue        int
	NowFunc         func() time.Time
}

// DefaultHistoryGateOptions returns the standard defaults
// (maxGlobal=4, maxPerPeer=1, minInterval=200ms, maxQueue=64).
func DefaultHistoryGateOptions() HistoryGateOptions {
	return HistoryGateOptions{
		MaxGlobal:   DefaultHistoryMaxGlobal,
		MaxPerPeer:  DefaultHistoryMaxPerPeer,
		MinInterval: DefaultHistoryMinInterval,
		MaxQueue:    DefaultHistoryMaxQueue,
	}
}

type peerStartNode struct {
	peerKey string
	ts      time.Time
	prev    *peerStartNode
	next    *peerStartNode
}

type historyFlight struct {
	peerKey  string
	dedupKey string
	fn       func(context.Context) (any, error)
	ctx      context.Context
	cancel   context.CancelFunc

	done     chan struct{}
	val      any
	err      error
	panicked bool
	panicVal any

	waiters int
	queued  bool
	running bool
	settled bool
}

// HistoryRequestGate enforces dual-level concurrency limits (global and per-peer),
// per-peer minimum start intervals, bounded queueing with fast ErrHistoryQueueFull
// rejection, and in-flight deduplication by (peerKey, cursorKey).
type HistoryRequestGate struct {
	mu              sync.Mutex
	maxGlobal       int
	maxPerPeer      int
	minInterval     time.Duration
	maxQueue        int
	maxTrackedPeers int
	nowFn           func() time.Time

	activeGlobal  int
	activePerPeer map[string]int
	inflight      map[string]*historyFlight
	queue         []*historyFlight

	peerStartMap  map[string]*peerStartNode
	peerStartHead *peerStartNode // oldest
	peerStartTail *peerStartNode // newest

	drainTimer *time.Timer
	timerGen   uint64
	closed     bool
}

// NewHistoryRequestGate creates a HistoryRequestGate with normalized options.
func NewHistoryRequestGate(opts HistoryGateOptions) *HistoryRequestGate {
	maxGlobal := clampCapacity(opts.MaxGlobal, DefaultHistoryMaxGlobal)
	maxPerPeer := clampCapacity(opts.MaxPerPeer, DefaultHistoryMaxPerPeer)
	maxQueue := clampCapacity(opts.MaxQueue, DefaultHistoryMaxQueue)

	var minInterval time.Duration
	switch {
	case opts.DisableCooldown || opts.MinInterval < 0:
		minInterval = 0
	case opts.MinInterval == 0:
		minInterval = DefaultHistoryMinInterval
	default:
		minInterval = opts.MinInterval
	}

	maxTrackedPeers := maxQueue * 8
	if maxTrackedPeers < 256 {
		maxTrackedPeers = 256
	}

	nowFn := opts.NowFunc
	if nowFn == nil {
		nowFn = time.Now
	}

	return &HistoryRequestGate{
		maxGlobal:       maxGlobal,
		maxPerPeer:      maxPerPeer,
		minInterval:     minInterval,
		maxQueue:        maxQueue,
		maxTrackedPeers: maxTrackedPeers,
		nowFn:           nowFn,
		activePerPeer:   make(map[string]int),
		inflight:        make(map[string]*historyFlight),
		peerStartMap:    make(map[string]*peerStartNode),
	}
}

// RunHistory executes fn through gate with compile-time type safety.
func RunHistory[T any](
	ctx context.Context,
	gate *HistoryRequestGate,
	peerKey, cursorKey string,
	fn func(context.Context) (T, error),
) (T, error) {
	var zero T
	if gate == nil {
		return zero, ErrHistoryGateClosed
	}
	if fn == nil {
		return zero, ErrNilTask
	}
	raw, err := gate.Do(ctx, peerKey, cursorKey, func(runCtx context.Context) (any, error) {
		return fn(runCtx)
	})
	if err != nil {
		return zero, err
	}
	if raw == nil {
		return zero, nil
	}
	return raw.(T), nil
}

// Do schedules fn under (peerKey, cursorKey). Concurrent callers with the same
// (peerKey, cursorKey) share the same in-flight execution. Returns ErrHistoryQueueFull
// immediately if the queue is at capacity, ErrHistoryGateClosed if closed, or
// ctx.Err() if the caller's context is canceled while waiting.
func (g *HistoryRequestGate) Do(
	ctx context.Context,
	peerKey, cursorKey string,
	fn func(context.Context) (any, error),
) (any, error) {
	if fn == nil {
		return nil, ErrNilTask
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	dedupKey := peerKey + "\x00" + cursorKey

	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return nil, ErrHistoryGateClosed
	}

	if existing, ok := g.inflight[dedupKey]; ok && !existing.settled {
		existing.waiters++
		g.mu.Unlock()
		return g.awaitFlight(ctx, existing)
	}

	if len(g.queue) >= g.maxQueue {
		g.mu.Unlock()
		return nil, ErrHistoryQueueFull
	}

	flightCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	f := &historyFlight{
		peerKey:  peerKey,
		dedupKey: dedupKey,
		fn:       fn,
		ctx:      flightCtx,
		cancel:   cancel,
		done:     make(chan struct{}),
		waiters:  1,
		queued:   true,
	}
	g.inflight[dedupKey] = f
	g.queue = append(g.queue, f)
	g.pumpLocked()
	g.mu.Unlock()

	return g.awaitFlight(ctx, f)
}

func (g *HistoryRequestGate) awaitFlight(ctx context.Context, f *historyFlight) (any, error) {
	select {
	case <-f.done:
		if f.panicked {
			panic(f.panicVal)
		}
		return f.val, f.err
	case <-ctx.Done():
		g.cancelWaiter(f)
		return nil, ctx.Err()
	}
}

func (g *HistoryRequestGate) cancelWaiter(f *historyFlight) {
	g.mu.Lock()
	f.waiters--
	if f.waiters > 0 || f.settled {
		g.mu.Unlock()
		return
	}

	if f.queued {
		g.removeQueuedLocked(f)
		f.queued = false
		if cur, ok := g.inflight[f.dedupKey]; ok && cur == f {
			delete(g.inflight, f.dedupKey)
		}
		f.err = context.Canceled
		f.settled = true
		f.cancel()
		close(f.done)
		g.pumpLocked()
		g.mu.Unlock()
		return
	}

	// Flight is already running and all waiters have left: detach from inflight
	// so future callers do not join a dying canceled execution, then cancel ctx.
	if cur, ok := g.inflight[f.dedupKey]; ok && cur == f {
		delete(g.inflight, f.dedupKey)
	}
	cancel := f.cancel
	g.mu.Unlock()
	cancel()
}

// Clear deterministically settles all queued and in-flight waiters with reason
// (defaulting to ErrHistoryGateClosed), cancels in-flight task contexts, stops
// any pending cooldown timer, and resets per-peer cooldown history. The gate
// remains open for subsequent requests (e.g. after an account switch).
func (g *HistoryRequestGate) Clear(reason error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.resetLocked(reason)
}

// Close permanently closes the gate, stopping timers and deterministically
// settling all queued and in-flight waiters with ErrHistoryGateClosed.
// Safe to call multiple times.
func (g *HistoryRequestGate) Close() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return
	}
	g.closed = true
	g.resetLocked(ErrHistoryGateClosed)
}

func (g *HistoryRequestGate) resetLocked(reason error) {
	if reason == nil {
		reason = ErrHistoryGateClosed
	}
	g.stopTimerLocked()

	pendingQueue := g.queue
	g.queue = nil
	for _, item := range pendingQueue {
		item.queued = false
		if cur, ok := g.inflight[item.dedupKey]; ok && cur == item {
			delete(g.inflight, item.dedupKey)
		}
		if !item.settled {
			item.err = reason
			item.settled = true
			item.cancel()
			close(item.done)
		}
	}

	// Also deterministically settle any still-running flights and cancel their
	// contexts so neither waiters nor worker goroutines can hang.
	for key, item := range g.inflight {
		delete(g.inflight, key)
		if !item.settled {
			item.err = reason
			item.settled = true
			item.cancel()
			close(item.done)
		}
	}

	g.peerStartMap = make(map[string]*peerStartNode)
	g.peerStartHead = nil
	g.peerStartTail = nil
}

// ActiveGlobal returns the number of currently executing history tasks.
func (g *HistoryRequestGate) ActiveGlobal() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.activeGlobal
}

// QueueLen returns the number of currently queued history tasks.
func (g *HistoryRequestGate) QueueLen() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.queue)
}

// InflightLen returns the number of tracked deduplicated in-flight keys.
func (g *HistoryRequestGate) InflightLen() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.inflight)
}

// Closed reports whether Close has been called.
func (g *HistoryRequestGate) Closed() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.closed
}

func (g *HistoryRequestGate) stopTimerLocked() {
	g.timerGen++
	if g.drainTimer != nil {
		g.drainTimer.Stop()
		g.drainTimer = nil
	}
}

func (g *HistoryRequestGate) pumpLocked() {
	g.stopTimerLocked()
	if g.closed || len(g.queue) == 0 {
		return
	}

	now := g.nowFn()
	soonestDelay := time.Duration(-1)

	for i := 0; i < len(g.queue) && g.activeGlobal < g.maxGlobal; {
		item := g.queue[i]
		peerActive := g.activePerPeer[item.peerKey]
		if peerActive >= g.maxPerPeer {
			i++
			continue
		}
		if g.minInterval > 0 {
			if lastNode, ok := g.peerStartMap[item.peerKey]; ok {
				elapsed := now.Sub(lastNode.ts)
				if elapsed >= 0 {
					wait := g.minInterval - elapsed
					if wait > 0 {
						if soonestDelay < 0 || wait < soonestDelay {
							soonestDelay = wait
						}
						i++
						continue
					}
				}
			}
		}

		copy(g.queue[i:], g.queue[i+1:])
		g.queue[len(g.queue)-1] = nil
		g.queue = g.queue[:len(g.queue)-1]

		item.queued = false
		item.running = true
		g.activeGlobal++
		g.activePerPeer[item.peerKey] = peerActive + 1
		g.rememberPeerStartLocked(item.peerKey, now)

		go g.runFlight(item)
	}

	if len(g.queue) > 0 && soonestDelay > 0 {
		delay := soonestDelay
		if delay < time.Millisecond && g.minInterval >= time.Millisecond {
			delay = time.Millisecond
		}
		gen := g.timerGen
		g.drainTimer = time.AfterFunc(delay, func() {
			g.onDrainTimer(gen)
		})
	}
}

func (g *HistoryRequestGate) onDrainTimer(gen uint64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed || g.timerGen != gen {
		return
	}
	g.drainTimer = nil
	g.pumpLocked()
}

func (g *HistoryRequestGate) runFlight(f *historyFlight) {
	var (
		val      any
		err      error
		panicked bool
		panicVal any
	)
	func() {
		defer func() {
			if r := recover(); r != nil {
				panicked = true
				panicVal = r
			}
		}()
		val, err = f.fn(f.ctx)
	}()
	f.cancel()

	g.mu.Lock()
	f.running = false
	if !f.settled {
		f.val = val
		f.err = err
		f.panicked = panicked
		f.panicVal = panicVal
		f.settled = true
		if cur, ok := g.inflight[f.dedupKey]; ok && cur == f {
			delete(g.inflight, f.dedupKey)
		}
		close(f.done)
	}
	g.activeGlobal--
	if left := g.activePerPeer[f.peerKey] - 1; left <= 0 {
		delete(g.activePerPeer, f.peerKey)
	} else {
		g.activePerPeer[f.peerKey] = left
	}
	g.pumpLocked()
	g.mu.Unlock()
}

func (g *HistoryRequestGate) removeQueuedLocked(target *historyFlight) {
	for i, item := range g.queue {
		if item == target {
			copy(g.queue[i:], g.queue[i+1:])
			g.queue[len(g.queue)-1] = nil
			g.queue = g.queue[:len(g.queue)-1]
			return
		}
	}
}

func (g *HistoryRequestGate) rememberPeerStartLocked(peerKey string, now time.Time) {
	if g.minInterval <= 0 {
		return
	}
	if node, ok := g.peerStartMap[peerKey]; ok {
		node.ts = now
		g.movePeerStartToTailLocked(node)
	} else {
		node = &peerStartNode{peerKey: peerKey, ts: now}
		g.peerStartMap[peerKey] = node
		g.pushPeerStartTailLocked(node)
	}

	if len(g.peerStartMap) > g.maxTrackedPeers {
		expireBefore := now.Add(-2 * g.minInterval)
		for g.peerStartHead != nil {
			oldest := g.peerStartHead
			if !oldest.ts.After(expireBefore) || len(g.peerStartMap) > g.maxTrackedPeers {
				g.unlinkPeerStartLocked(oldest)
				delete(g.peerStartMap, oldest.peerKey)
			} else {
				break
			}
		}
	}
}

func (g *HistoryRequestGate) pushPeerStartTailLocked(n *peerStartNode) {
	n.prev = g.peerStartTail
	n.next = nil
	if g.peerStartTail != nil {
		g.peerStartTail.next = n
	} else {
		g.peerStartHead = n
	}
	g.peerStartTail = n
}

func (g *HistoryRequestGate) unlinkPeerStartLocked(n *peerStartNode) {
	if n.prev != nil {
		n.prev.next = n.next
	} else {
		g.peerStartHead = n.next
	}
	if n.next != nil {
		n.next.prev = n.prev
	} else {
		g.peerStartTail = n.prev
	}
	n.prev = nil
	n.next = nil
}

func (g *HistoryRequestGate) movePeerStartToTailLocked(n *peerStartNode) {
	if g.peerStartTail == n {
		return
	}
	g.unlinkPeerStartLocked(n)
	g.pushPeerStartTailLocked(n)
}
