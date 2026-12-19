package ratelimit

import (
	"context"
	"errors"
	"math"
	"math/rand/v2"
	"sync"
	"time"
)

const (
	defaultRatePerSecond     = 3.0
	minRatePerSecond         = 0.01
	defaultBurstCapacity     = 5.0
	minBurstCapacity         = 1.0
	defaultJitter            = 150 * time.Millisecond
	defaultMaxBuckets        = 2048
	minMaxBuckets            = 1
	defaultIdleTTL           = 10 * time.Minute
	minIdleTTL               = time.Second
	defaultMaxQueuePerBucket = 512
	minMaxQueuePerBucket     = 1
	pruneIntervalOps         = 64
	maxKeyLen                = 256
	defaultBucketKey         = "__default__"
	minWaitInterval          = 20 * time.Millisecond
	maxWaitInterval          = 10 * time.Second
	minCleanupInterval       = 15 * time.Second
	maxCleanupInterval       = 60 * time.Second
)

var (
	// ErrQueueFull is returned by Acquire when a bucket's wait queue has reached MaxQueuePerBucket.
	ErrQueueFull = errors.New("ratelimit: bucket queue full")
	// ErrClosed is returned by Acquire when the limiter has been closed.
	ErrClosed = errors.New("ratelimit: limiter closed")

	// jitterRandFn is overridden in unit tests for deterministic jitter testing.
	jitterRandFn = rand.Int64N
)

// Options configures a multi-key LRU bounded token-bucket Limiter.
type Options struct {
	RatePerSecond     float64
	BurstCapacity     float64
	Jitter            time.Duration
	MaxBuckets        int
	IdleTTL           time.Duration
	MaxQueuePerBucket int
	NowFunc           func() time.Time
}

// DefaultOptions returns recommended defaults including anti-risk-control jitter.
func DefaultOptions() Options {
	return Options{
		RatePerSecond:     defaultRatePerSecond,
		BurstCapacity:     defaultBurstCapacity,
		Jitter:            defaultJitter,
		MaxBuckets:        defaultMaxBuckets,
		IdleTTL:           defaultIdleTTL,
		MaxQueuePerBucket: defaultMaxQueuePerBucket,
	}
}

func normalizeOptions(opts Options, fallbackNow func() time.Time) Options {
	if opts.RatePerSecond <= 0 || math.IsNaN(opts.RatePerSecond) || math.IsInf(opts.RatePerSecond, 0) {
		opts.RatePerSecond = defaultRatePerSecond
	} else if opts.RatePerSecond < minRatePerSecond {
		opts.RatePerSecond = minRatePerSecond
	}

	if opts.BurstCapacity <= 0 || math.IsNaN(opts.BurstCapacity) || math.IsInf(opts.BurstCapacity, 0) {
		opts.BurstCapacity = defaultBurstCapacity
	} else if opts.BurstCapacity < minBurstCapacity {
		opts.BurstCapacity = minBurstCapacity
	}

	if opts.Jitter < 0 {
		opts.Jitter = 0
	}

	if opts.MaxBuckets <= 0 {
		opts.MaxBuckets = defaultMaxBuckets
	} else if opts.MaxBuckets < minMaxBuckets {
		opts.MaxBuckets = minMaxBuckets
	}

	if opts.IdleTTL <= 0 {
		opts.IdleTTL = defaultIdleTTL
	} else if opts.IdleTTL < minIdleTTL {
		opts.IdleTTL = minIdleTTL
	}

	if opts.MaxQueuePerBucket <= 0 {
		opts.MaxQueuePerBucket = defaultMaxQueuePerBucket
	} else if opts.MaxQueuePerBucket < minMaxQueuePerBucket {
		opts.MaxQueuePerBucket = minMaxQueuePerBucket
	}

	if opts.NowFunc == nil {
		if fallbackNow != nil {
			opts.NowFunc = fallbackNow
		} else {
			opts.NowFunc = time.Now
		}
	}
	return opts
}

func normalizeKey(key string) string {
	if key == "" {
		return defaultBucketKey
	}
	if len(key) > maxKeyLen {
		return key[:maxKeyLen]
	}
	return key
}

func clampDuration(d, minD, maxD time.Duration) time.Duration {
	if d < minD {
		return minD
	}
	if d > maxD {
		return maxD
	}
	return d
}

type waiter struct {
	ch   chan error
	done bool
}

type bucket struct {
	key        string
	tokens     float64
	lastRefill time.Time
	lastActive time.Time
	waiters    []*waiter
	processing bool
	timer      *time.Timer
	gen        uint64
	prev       *bucket
	next       *bucket
	inList     bool
}

// Limiter implements a multi-key O(1) LRU bounded token bucket with both
// non-blocking TryAcquire and async queued Acquire with backpressure and jitter.
type Limiter struct {
	mu       sync.Mutex
	opts     Options
	buckets  map[string]*bucket
	head     *bucket // oldest (LRU)
	tail     *bucket // newest (MRU)
	ops      int
	closed   bool
	closeCh  chan struct{}
	reconfig chan time.Duration
}

// New creates a Limiter and starts its background idle-bucket cleanup loop.
// Call Close when the limiter is no longer needed.
func New(opts Options) *Limiter {
	norm := normalizeOptions(opts, time.Now)
	l := &Limiter{
		opts:     norm,
		buckets:  make(map[string]*bucket),
		closeCh:  make(chan struct{}),
		reconfig: make(chan time.Duration, 1),
	}
	go l.cleanupLoop(cleanupInterval(norm.IdleTTL))
	return l
}

func cleanupInterval(idleTTL time.Duration) time.Duration {
	return clampDuration(idleTTL/2, minCleanupInterval, maxCleanupInterval)
}

func (l *Limiter) cleanupLoop(interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-l.closeCh:
			return
		case nextInterval := <-l.reconfig:
			if nextInterval > 0 {
				ticker.Reset(nextInterval)
			}
		case <-ticker.C:
			l.mu.Lock()
			if !l.closed {
				l.pruneIdleLocked(l.opts.NowFunc())
			}
			l.mu.Unlock()
		}
	}
}

// Len returns the current number of tracked buckets.
func (l *Limiter) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.buckets)
}

// Options returns a snapshot of the current effective options.
func (l *Limiter) Options() Options {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.opts
}

// TryAcquire attempts to consume cost tokens for key without blocking.
// Returns true if tokens were available and deducted, false otherwise.
func (l *Limiter) TryAcquire(key string, cost float64) bool {
	if math.IsNaN(cost) || math.IsInf(cost, 0) {
		return false
	}
	if cost <= 0 {
		return true
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return false
	}

	now := l.opts.NowFunc()
	b := l.getOrCreateLocked(normalizeKey(key), now)
	l.refillLocked(b, now)
	if len(b.waiters) > 0 || b.tokens < cost {
		return false
	}
	b.tokens -= cost
	b.lastActive = now
	return true
}

// Refund returns up to cost tokens to key's bucket (capped at BurstCapacity)
// if the bucket currently exists, and wakes queued waiters if applicable.
func (l *Limiter) Refund(key string, cost float64) {
	if cost <= 0 || math.IsNaN(cost) || math.IsInf(cost, 0) {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return
	}
	b, ok := l.buckets[normalizeKey(key)]
	if !ok {
		return
	}
	now := l.opts.NowFunc()
	l.refillLocked(b, now)
	b.tokens += cost
	if b.tokens > l.opts.BurstCapacity {
		b.tokens = l.opts.BurstCapacity
	}
	b.lastActive = now
	if len(b.waiters) > 0 {
		l.drainAndScheduleLocked(b, now)
	}
}

// RetryAfter estimates how long a caller must wait until cost tokens are
// available for key without mutating token counts.
func (l *Limiter) RetryAfter(key string, cost float64) time.Duration {
	if cost <= 0 || math.IsNaN(cost) || math.IsInf(cost, 0) {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return 0
	}
	b, ok := l.buckets[normalizeKey(key)]
	if !ok {
		if l.opts.BurstCapacity >= cost {
			return 0
		}
		need := cost - l.opts.BurstCapacity
		return time.Duration(math.Ceil(need / l.opts.RatePerSecond * float64(time.Second)))
	}
	now := l.opts.NowFunc()
	l.refillLocked(b, now)
	if len(b.waiters) == 0 && b.tokens >= cost {
		return 0
	}
	need := cost - b.tokens + float64(len(b.waiters))
	if need <= 0 {
		return 0
	}
	return time.Duration(math.Ceil(need / l.opts.RatePerSecond * float64(time.Second)))
}

// Acquire acquires 1 token for key, waiting asynchronously if necessary.
// Returns ErrQueueFull immediately when the per-bucket queue is full, ErrClosed
// if the limiter is closed, or ctx.Err() if ctx is canceled while waiting.
func (l *Limiter) Acquire(ctx context.Context, key string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return ErrClosed
	}

	now := l.opts.NowFunc()
	normKey := normalizeKey(key)
	b := l.getOrCreateLocked(normKey, now)
	l.refillLocked(b, now)

	// Fast path: no waiters ahead and at least 1 token ready.
	if len(b.waiters) == 0 && b.tokens >= 1.0 {
		b.tokens -= 1.0
		b.lastActive = now
		jitter := l.opts.Jitter
		l.mu.Unlock()
		return l.sleepJitterOrRefund(ctx, normKey, jitter)
	}

	// Backpressure when bucket queue is full.
	if len(b.waiters) >= l.opts.MaxQueuePerBucket {
		l.mu.Unlock()
		return ErrQueueFull
	}

	w := &waiter{ch: make(chan error, 1)}
	b.waiters = append(b.waiters, w)
	l.drainAndScheduleLocked(b, now)
	l.mu.Unlock()

	select {
	case err := <-w.ch:
		if err != nil {
			return err
		}
		l.mu.Lock()
		jitter := l.opts.Jitter
		l.mu.Unlock()
		return l.sleepJitterOrRefund(ctx, normKey, jitter)
	case <-ctx.Done():
		l.cancelWaiter(b, w)
		return ctx.Err()
	}
}

func (l *Limiter) sleepJitterOrRefund(ctx context.Context, normKey string, jitter time.Duration) error {
	err := l.sleepJitter(ctx, jitter)
	if err != nil && !errors.Is(err, ErrClosed) {
		l.Refund(normKey, 1.0)
	}
	return err
}

func (l *Limiter) sleepJitter(ctx context.Context, jitter time.Duration) error {
	if jitter <= 0 {
		return nil
	}
	d := time.Duration(jitterRandFn(int64(jitter) + 1))
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-l.closeCh:
		return ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (l *Limiter) cancelWaiter(b *bucket, w *waiter) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if !w.done {
		w.done = true
		for i, cur := range b.waiters {
			if cur == w {
				copy(b.waiters[i:], b.waiters[i+1:])
				b.waiters[len(b.waiters)-1] = nil
				b.waiters = b.waiters[:len(b.waiters)-1]
				break
			}
		}
		if len(b.waiters) == 0 {
			b.processing = false
			if b.timer != nil {
				b.timer.Stop()
				b.timer = nil
				b.gen++
			}
		}
		return
	}

	// Waiter was already resolved concurrently with ctx cancellation.
	// If it received a token (nil error), return that token so no token is lost.
	select {
	case err := <-w.ch:
		if err == nil && b.inList && !l.closed {
			now := l.opts.NowFunc()
			l.refillLocked(b, now)
			b.tokens += 1.0
			if b.tokens > l.opts.BurstCapacity {
				b.tokens = l.opts.BurstCapacity
			}
			if len(b.waiters) > 0 {
				l.drainAndScheduleLocked(b, now)
			}
		}
	default:
	}
}

// UpdateOptions hot-updates limiter parameters without dropping active waiters.
func (l *Limiter) UpdateOptions(opts Options) {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return
	}
	now := l.opts.NowFunc()
	// Refill all existing buckets using previous rate before switching options.
	for _, b := range l.buckets {
		l.refillLocked(b, now)
	}
	norm := normalizeOptions(opts, l.opts.NowFunc)
	l.opts = norm

	for _, b := range l.buckets {
		if b.tokens > l.opts.BurstCapacity {
			b.tokens = l.opts.BurstCapacity
		}
	}

	if len(l.buckets) > l.opts.MaxBuckets {
		l.pruneIdleLocked(now)
		for len(l.buckets) > l.opts.MaxBuckets {
			if !l.evictOneLocked() {
				break
			}
		}
	}

	// Re-evaluate all waiting buckets immediately with updated rate/capacity.
	for _, b := range l.buckets {
		if len(b.waiters) > 0 {
			l.drainAndScheduleLocked(b, now)
		}
	}
	nextInterval := cleanupInterval(norm.IdleTTL)
	l.mu.Unlock()

	select {
	case l.reconfig <- nextInterval:
	default:
	}
}

// Close stops background cleanup, cancels pending timers, and unblocks all
// waiting Acquire calls with ErrClosed. Safe to call multiple times.
func (l *Limiter) Close() {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return
	}
	l.closed = true
	close(l.closeCh)

	for _, b := range l.buckets {
		b.gen++
		if b.timer != nil {
			b.timer.Stop()
			b.timer = nil
		}
		b.processing = false
		b.inList = false
		for _, w := range b.waiters {
			if !w.done {
				w.done = true
				w.ch <- ErrClosed
			}
		}
		b.waiters = nil
		b.prev = nil
		b.next = nil
	}
	l.buckets = make(map[string]*bucket)
	l.head = nil
	l.tail = nil
	l.mu.Unlock()
}

func (l *Limiter) getOrCreateLocked(key string, now time.Time) *bucket {
	l.ops++
	if l.ops >= pruneIntervalOps {
		l.ops = 0
		l.pruneIdleLocked(now)
	}

	if b, ok := l.buckets[key]; ok {
		b.lastActive = now
		l.moveToTailLocked(b)
		return b
	}

	// Strictly maintain len(l.buckets) <= l.opts.MaxBuckets before inserting.
	if len(l.buckets) >= l.opts.MaxBuckets {
		l.pruneIdleLocked(now)
	}
	for len(l.buckets) >= l.opts.MaxBuckets {
		if !l.evictOneLocked() {
			break
		}
	}

	b := &bucket{
		key:        key,
		tokens:     l.opts.BurstCapacity,
		lastRefill: now,
		lastActive: now,
	}
	l.buckets[key] = b
	l.pushTailLocked(b)
	return b
}

func (l *Limiter) refillLocked(b *bucket, now time.Time) {
	elapsed := now.Sub(b.lastRefill)
	if elapsed < 0 {
		// Clock rollback immunity: advance lastRefill to current time so the bucket
		// never freezes waiting for the clock to catch up.
		b.lastRefill = now
		return
	}
	if elapsed == 0 {
		return
	}
	b.tokens += elapsed.Seconds() * l.opts.RatePerSecond
	if b.tokens > l.opts.BurstCapacity {
		b.tokens = l.opts.BurstCapacity
	}
	b.lastRefill = now
}

func (l *Limiter) drainAndScheduleLocked(b *bucket, now time.Time) {
	l.refillLocked(b, now)

	for len(b.waiters) > 0 && b.tokens >= 1.0 {
		w := b.waiters[0]
		b.waiters[0] = nil
		b.waiters = b.waiters[1:]
		if w.done {
			continue
		}
		b.tokens -= 1.0
		b.lastActive = now
		w.done = true
		w.ch <- nil
	}

	if len(b.waiters) == 0 {
		b.waiters = nil
		b.processing = false
		if b.timer != nil {
			b.timer.Stop()
			b.timer = nil
			b.gen++
		}
		return
	}

	need := 1.0 - b.tokens
	if need < 0 {
		need = 0
	}
	waitDur := time.Duration(need / l.opts.RatePerSecond * float64(time.Second))
	waitDur = clampDuration(waitDur, minWaitInterval, maxWaitInterval)

	b.processing = true
	if b.timer != nil {
		b.timer.Stop()
	}
	b.gen++
	gen := b.gen
	b.timer = time.AfterFunc(waitDur, func() {
		l.onBucketTimer(b, gen)
	})
}

func (l *Limiter) onBucketTimer(b *bucket, gen uint64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || !b.inList || b.gen != gen {
		return
	}
	b.timer = nil
	l.drainAndScheduleLocked(b, l.opts.NowFunc())
}

func (l *Limiter) pruneIdleLocked(now time.Time) {
	for cur := l.head; cur != nil; {
		next := cur.next
		if len(cur.waiters) == 0 && !cur.processing && now.Sub(cur.lastActive) >= l.opts.IdleTTL {
			l.deleteBucketLocked(cur, false)
		}
		cur = next
	}
}

// evictOneLocked removes one bucket according to LRU eviction priority:
//  1. Oldest idle bucket (no queued waiters and not processing)
//  2. Oldest non-default bucket (releasing any waiters to prevent deadlock)
//  3. Oldest bucket overall (e.g. MaxBuckets==1 with only __default__)
func (l *Limiter) evictOneLocked() bool {
	for cur := l.head; cur != nil; cur = cur.next {
		if len(cur.waiters) == 0 && !cur.processing {
			l.deleteBucketLocked(cur, false)
			return true
		}
	}
	for cur := l.head; cur != nil; cur = cur.next {
		if cur.key != defaultBucketKey {
			l.deleteBucketLocked(cur, true)
			return true
		}
	}
	if l.head != nil {
		l.deleteBucketLocked(l.head, true)
		return true
	}
	return false
}

func (l *Limiter) deleteBucketLocked(b *bucket, releaseWaiters bool) {
	b.gen++
	if b.timer != nil {
		b.timer.Stop()
		b.timer = nil
	}
	b.processing = false
	if releaseWaiters {
		for _, w := range b.waiters {
			if !w.done {
				w.done = true
				w.ch <- nil
			}
		}
		b.waiters = nil
	}
	delete(l.buckets, b.key)
	l.unlinkLocked(b)
}

func (l *Limiter) pushTailLocked(b *bucket) {
	b.prev = l.tail
	b.next = nil
	if l.tail != nil {
		l.tail.next = b
	} else {
		l.head = b
	}
	l.tail = b
	b.inList = true
}

func (l *Limiter) unlinkLocked(b *bucket) {
	if !b.inList {
		return
	}
	if b.prev != nil {
		b.prev.next = b.next
	} else {
		l.head = b.next
	}
	if b.next != nil {
		b.next.prev = b.prev
	} else {
		l.tail = b.prev
	}
	b.prev = nil
	b.next = nil
	b.inList = false
}

func (l *Limiter) moveToTailLocked(b *bucket) {
	if !b.inList || l.tail == b {
		return
	}
	l.unlinkLocked(b)
	l.pushTailLocked(b)
}
