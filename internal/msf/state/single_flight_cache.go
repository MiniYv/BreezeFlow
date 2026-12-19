package state

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultCacheMaxEntries is the default bounded LRU capacity of SingleFlightCache.
	DefaultCacheMaxEntries = 256
	// DefaultCacheTTL is the default entry TTL of SingleFlightCache.
	DefaultCacheTTL = 60 * time.Second
)

// ErrNilLoader is returned when GetOrLoad is invoked with a nil loader function.
var ErrNilLoader = errors.New("msf/state: nil loader")

// SingleFlightCacheOptions configures a SingleFlightCache.
type SingleFlightCacheOptions struct {
	MaxEntries        int
	MaxInflight       int
	DefaultTTL        time.Duration
	DisableDefaultTTL bool
	NowFunc           func() time.Time
}

// DefaultSingleFlightCacheOptions returns the standard defaults (256 entries, 60s TTL).
func DefaultSingleFlightCacheOptions() SingleFlightCacheOptions {
	return SingleFlightCacheOptions{
		MaxEntries: DefaultCacheMaxEntries,
		DefaultTTL: DefaultCacheTTL,
	}
}

// LoadOptions overrides per-call caching behavior for GetOrLoad.
type LoadOptions struct {
	TTL     time.Duration
	HasTTL  bool
	NoCache bool
}

type cacheNode[T any] struct {
	key       string
	value     T
	expiresAt time.Time
	prev      *cacheNode[T]
	next      *cacheNode[T]
}

type inflightCall[T any] struct {
	key         string
	done        chan struct{}
	cancel      context.CancelFunc
	inInflight  bool
	waiters     int
	finished    bool
	invalidated bool

	val      T
	err      error
	panicked bool
	panicVal any
}

// SingleFlightCache is a concurrency-safe bounded LRU+TTL cache that coalesces
// concurrent loads for the same key, never caches errors, refreshes LRU recency
// on read hits, and marks in-flight loads invalidated on Invalidate(prefix) so
// stale completions never write back into the cache.
type SingleFlightCache[T any] struct {
	mu          sync.Mutex
	maxEntries  int
	maxInflight int
	defaultTTL  time.Duration
	nowFn       func() time.Time

	values    map[string]*cacheNode[T]
	head      *cacheNode[T] // oldest (LRU)
	tail      *cacheNode[T] // newest (MRU)
	inflight  map[string]*inflightCall[T]
	untracked map[*inflightCall[T]]string
}

// NewSingleFlightCache creates a SingleFlightCache with normalized options.
func NewSingleFlightCache[T any](opts SingleFlightCacheOptions) *SingleFlightCache[T] {
	maxEntries := clampCapacity(opts.MaxEntries, DefaultCacheMaxEntries)
	defaultMaxInflight := maxEntries * 4
	if defaultMaxInflight < 64 {
		defaultMaxInflight = 64
	}
	maxInflight := opts.MaxInflight
	if maxInflight < 1 {
		maxInflight = defaultMaxInflight
	}
	if maxInflight < maxEntries {
		maxInflight = maxEntries
	}

	var defaultTTL time.Duration
	switch {
	case opts.DisableDefaultTTL || opts.DefaultTTL < 0:
		defaultTTL = 0
	case opts.DefaultTTL == 0:
		defaultTTL = DefaultCacheTTL
	default:
		defaultTTL = opts.DefaultTTL
	}

	nowFn := opts.NowFunc
	if nowFn == nil {
		nowFn = time.Now
	}

	return &SingleFlightCache[T]{
		maxEntries:  maxEntries,
		maxInflight: maxInflight,
		defaultTTL:  defaultTTL,
		nowFn:       nowFn,
		values:      make(map[string]*cacheNode[T]),
		inflight:    make(map[string]*inflightCall[T]),
		untracked:   make(map[*inflightCall[T]]string),
	}
}

// Len returns the number of currently stored cache entries.
func (c *SingleFlightCache[T]) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.values)
}

// GetOrLoad returns a non-expired cached value for key (refreshing LRU order),
// joins an active non-invalidated in-flight load for key, or invokes loader.
// Errors returned by loader are never cached.
func (c *SingleFlightCache[T]) GetOrLoad(
	ctx context.Context,
	key string,
	loader func(context.Context) (T, error),
	opts ...LoadOptions,
) (T, error) {
	var zero T
	if loader == nil {
		return zero, ErrNilLoader
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}

	var opt LoadOptions
	if len(opts) > 0 {
		opt = opts[0]
	}

	var ttl time.Duration
	switch {
	case opt.HasTTL:
		if opt.TTL > 0 {
			ttl = opt.TTL
		}
	case opt.TTL < 0:
		ttl = 0
	case opt.TTL > 0:
		ttl = opt.TTL
	default:
		ttl = c.defaultTTL
	}

	c.mu.Lock()
	now := c.nowFn()
	if !opt.NoCache {
		if node, ok := c.values[key]; ok {
			if now.Before(node.expiresAt) {
				c.moveToTailLocked(node)
				val := node.value
				c.mu.Unlock()
				return val, nil
			}
			c.deleteNodeLocked(node)
		}
		if running, ok := c.inflight[key]; ok && !running.invalidated {
			running.waiters++
			c.mu.Unlock()
			return c.awaitCall(ctx, running)
		}
	}

	loadCtx, cancelLoad := context.WithCancel(context.WithoutCancel(ctx))
	call := &inflightCall[T]{
		key:     key,
		done:    make(chan struct{}),
		cancel:  cancelLoad,
		waiters: 1,
	}
	if !opt.NoCache && len(c.inflight) < c.maxInflight {
		call.inInflight = true
		c.inflight[key] = call
	} else {
		c.untracked[call] = key
	}
	c.mu.Unlock()

	go c.runLoad(call, loadCtx, loader, ttl)
	return c.awaitCall(ctx, call)
}

func (c *SingleFlightCache[T]) awaitCall(ctx context.Context, call *inflightCall[T]) (T, error) {
	select {
	case <-call.done:
		if call.panicked {
			panic(call.panicVal)
		}
		return call.val, call.err
	case <-ctx.Done():
		c.mu.Lock()
		call.waiters--
		shouldCancel := call.waiters == 0 && !call.finished
		if shouldCancel {
			call.invalidated = true
			if call.inInflight {
				if cur, ok := c.inflight[call.key]; ok && cur == call {
					delete(c.inflight, call.key)
				}
			}
		}
		c.mu.Unlock()
		if shouldCancel {
			call.cancel()
		}
		var zero T
		return zero, ctx.Err()
	}
}

func (c *SingleFlightCache[T]) runLoad(
	call *inflightCall[T],
	loadCtx context.Context,
	loader func(context.Context) (T, error),
	ttl time.Duration,
) {
	var (
		val      T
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
		val, err = loader(loadCtx)
	}()
	call.cancel()

	c.mu.Lock()
	call.finished = true
	call.val = val
	call.err = err
	call.panicked = panicked
	call.panicVal = panicVal

	if call.inInflight {
		if cur, ok := c.inflight[call.key]; ok && cur == call {
			delete(c.inflight, call.key)
		}
	} else {
		delete(c.untracked, call)
	}

	if !panicked && err == nil && ttl > 0 && !call.invalidated {
		c.setLocked(call.key, val, c.nowFn().Add(ttl))
	}
	close(call.done)
	c.mu.Unlock()
}

// Invalidate removes cached entries whose keys start with prefix (or all entries
// when prefix is empty) and marks matching in-flight loads invalidated so their
// eventual completion will not backfill stale data into the cache.
func (c *SingleFlightCache[T]) Invalidate(prefix string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if prefix == "" {
		c.values = make(map[string]*cacheNode[T])
		c.head = nil
		c.tail = nil
		for k, rec := range c.inflight {
			rec.invalidated = true
			delete(c.inflight, k)
		}
		for rec := range c.untracked {
			rec.invalidated = true
		}
		return
	}

	for k, node := range c.values {
		if strings.HasPrefix(k, prefix) {
			c.deleteNodeLocked(node)
		}
	}
	for k, rec := range c.inflight {
		if strings.HasPrefix(k, prefix) {
			rec.invalidated = true
			delete(c.inflight, k)
		}
	}
	for rec, k := range c.untracked {
		if strings.HasPrefix(k, prefix) {
			rec.invalidated = true
		}
	}
}

func (c *SingleFlightCache[T]) setLocked(key string, value T, expiresAt time.Time) {
	if existing, ok := c.values[key]; ok {
		existing.value = value
		existing.expiresAt = expiresAt
		c.moveToTailLocked(existing)
	} else {
		node := &cacheNode[T]{
			key:       key,
			value:     value,
			expiresAt: expiresAt,
		}
		c.values[key] = node
		c.pushTailLocked(node)
	}

	for len(c.values) > c.maxEntries {
		oldest := c.head
		if oldest == nil {
			break
		}
		c.deleteNodeLocked(oldest)
	}
}

func (c *SingleFlightCache[T]) deleteNodeLocked(n *cacheNode[T]) {
	delete(c.values, n.key)
	c.unlinkLocked(n)
}

func (c *SingleFlightCache[T]) pushTailLocked(n *cacheNode[T]) {
	n.prev = c.tail
	n.next = nil
	if c.tail != nil {
		c.tail.next = n
	} else {
		c.head = n
	}
	c.tail = n
}

func (c *SingleFlightCache[T]) unlinkLocked(n *cacheNode[T]) {
	if n.prev != nil {
		n.prev.next = n.next
	} else {
		c.head = n.next
	}
	if n.next != nil {
		n.next.prev = n.prev
	} else {
		c.tail = n.prev
	}
	n.prev = nil
	n.next = nil
}

func (c *SingleFlightCache[T]) moveToTailLocked(n *cacheNode[T]) {
	if c.tail == n {
		return
	}
	c.unlinkLocked(n)
	c.pushTailLocked(n)
}
