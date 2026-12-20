package permission

import (
	"context"
	"sync"
	"time"

	"obrt/internal/obs"
)

// RefreshConfig controls event-driven cache refresh for one dataset.
type RefreshConfig struct {
	Debounce    time.Duration
	MinInterval time.Duration
	BackoffBase time.Duration
	BackoffMax  time.Duration
}

// DefaultRefreshConfig matches the documented cache refresh defaults.
func DefaultRefreshConfig() RefreshConfig {
	return RefreshConfig{
		Debounce:    500 * time.Millisecond,
		MinInterval: 30 * time.Second,
		BackoffBase: 5 * time.Second,
		BackoffMax:  60 * time.Second,
	}
}

func (c RefreshConfig) withDefaults() RefreshConfig {
	d := DefaultRefreshConfig()
	if c.Debounce <= 0 {
		c.Debounce = d.Debounce
	}
	if c.MinInterval <= 0 {
		c.MinInterval = d.MinInterval
	}
	if c.BackoffBase <= 0 {
		c.BackoffBase = d.BackoffBase
	}
	if c.BackoffMax <= 0 {
		c.BackoffMax = d.BackoffMax
	}
	if c.BackoffMax < c.BackoffBase {
		c.BackoffMax = c.BackoffBase
	}
	return c
}

// RefreshOptions configures a RefreshCoordinator.
type RefreshOptions struct {
	Config   RefreshConfig
	Policies map[string]RefreshConfig
	Fetch    func(context.Context, string) error
	Log      *obs.Logger
	Now      func() time.Time
	Manual   bool
}

// RefreshStats exposes per-dataset state for tests and diagnostics.
type RefreshStats struct {
	Dirty       bool
	InFlight    bool
	Failures    int
	Due         time.Time
	LastAttempt time.Time
}

type refreshState struct {
	dirty       bool
	inflight    bool
	lastTrigger time.Time
	lastAttempt time.Time
	failures    int
	due         time.Time
}

// RefreshCoordinator merges event bursts into at most one fetch per dataset,
// enforces a minimum interval, singleflights in-flight work and backs off on
// failures. Dirty state is a single flag, so bursts never grow a queue.
type RefreshCoordinator struct {
	mu       sync.Mutex
	cfg      RefreshConfig
	policies map[string]RefreshConfig
	fetch    func(context.Context, string) error
	log      *obs.Logger
	now      func() time.Time
	manual   bool
	states   map[string]*refreshState
	closed   bool

	wake      chan struct{}
	done      chan struct{}
	ctx       context.Context
	cancel    context.CancelFunc
	wg        sync.WaitGroup
	startOnce sync.Once
	closeOnce sync.Once
}

// NewRefreshCoordinator builds a coordinator; call Start for the async loop.
func NewRefreshCoordinator(opts RefreshOptions) *RefreshCoordinator {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	fetch := opts.Fetch
	if fetch == nil {
		fetch = func(context.Context, string) error { return nil }
	}
	ctx, cancel := context.WithCancel(context.Background())
	c := &RefreshCoordinator{
		cfg: opts.Config.withDefaults(), policies: map[string]RefreshConfig{},
		fetch: fetch, log: opts.Log, now: opts.Now, manual: opts.Manual,
		states: map[string]*refreshState{}, wake: make(chan struct{}, 1),
		done: make(chan struct{}), ctx: ctx, cancel: cancel,
	}
	for key, pol := range opts.Policies {
		c.policies[key] = pol.withDefaults()
	}
	return c
}

// SetPolicy overrides the refresh policy of one dataset.
func (c *RefreshCoordinator) SetPolicy(key string, cfg RefreshConfig) {
	c.mu.Lock()
	c.policies[key] = cfg.withDefaults()
	c.mu.Unlock()
}

func (c *RefreshCoordinator) policyLocked(key string) RefreshConfig {
	if pol, ok := c.policies[key]; ok {
		return pol
	}
	return c.cfg
}

// Start launches the asynchronous loop. Manual coordinators stay passive.
func (c *RefreshCoordinator) Start() {
	c.startOnce.Do(func() {
		if c.manual {
			return
		}
		c.mu.Lock()
		if c.closed {
			c.mu.Unlock()
			return
		}
		c.wg.Add(1)
		c.mu.Unlock()
		go func() {
			defer c.wg.Done()
			c.loop()
		}()
	})
}

// Close stops the loop, cancels in-flight fetches and waits for them.
func (c *RefreshCoordinator) Close() {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		c.mu.Unlock()
		c.cancel()
		close(c.done)
		c.wg.Wait()
	})
}

// Trigger marks a dataset dirty and schedules the next refresh. Multiple
// triggers in one debounce window collapse into one fetch.
func (c *RefreshCoordinator) Trigger(key string) {
	c.mu.Lock()
	st := c.stateLocked(key)
	now := c.now()
	st.dirty = true
	st.lastTrigger = now
	if !st.inflight {
		c.scheduleLocked(st, c.policyLocked(key))
	}
	c.mu.Unlock()
	if !c.manual {
		c.signal()
	}
}

func (c *RefreshCoordinator) stateLocked(key string) *refreshState {
	st := c.states[key]
	if st == nil {
		st = &refreshState{}
		c.states[key] = st
	}
	return st
}

func (c *RefreshCoordinator) scheduleLocked(st *refreshState, cfg RefreshConfig) {
	due := st.lastTrigger.Add(cfg.Debounce)
	if !st.lastAttempt.IsZero() {
		if t := st.lastAttempt.Add(cfg.MinInterval); t.After(due) {
			due = t
		}
		if st.failures > 0 {
			if t := st.lastAttempt.Add(c.backoff(cfg, st.failures)); t.After(due) {
				due = t
			}
		}
	}
	st.due = due
}

func (c *RefreshCoordinator) backoff(cfg RefreshConfig, failures int) time.Duration {
	d := cfg.BackoffBase
	for i := 1; i < failures; i++ {
		d *= 2
		if d >= cfg.BackoffMax {
			return cfg.BackoffMax
		}
	}
	if d > cfg.BackoffMax {
		d = cfg.BackoffMax
	}
	return d
}

// RunDue starts every fetch whose due time has passed and returns the earliest
// future due time, or the zero time when nothing is waiting.
func (c *RefreshCoordinator) RunDue(now time.Time) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return time.Time{}
	}
	var next time.Time
	for key, st := range c.states {
		if !st.dirty || st.inflight {
			continue
		}
		if now.Before(st.due) {
			if next.IsZero() || st.due.Before(next) {
				next = st.due
			}
			continue
		}
		st.inflight = true
		st.dirty = false
		c.wg.Add(1)
		go func(k string) {
			defer c.wg.Done()
			err := c.fetch(c.ctx, k)
			c.finish(k, err)
		}(key)
	}
	return next
}

func (c *RefreshCoordinator) finish(key string, err error) {
	c.mu.Lock()
	st := c.states[key]
	if st == nil {
		c.mu.Unlock()
		return
	}
	now := c.now()
	st.inflight = false
	st.lastAttempt = now
	if err != nil {
		st.failures++
		if c.log != nil {
			c.log.Warnf("cache refresh %s failed: %v", key, err)
		}
	} else {
		st.failures = 0
	}
	if st.dirty {
		c.scheduleLocked(st, c.policyLocked(key))
	}
	c.mu.Unlock()
	if !c.manual {
		c.signal()
	}
}

func (c *RefreshCoordinator) signal() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *RefreshCoordinator) loop() {
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for {
		select {
		case <-c.done:
			return
		default:
		}
		next := c.RunDue(c.now())
		wait := time.Hour
		if !next.IsZero() {
			wait = next.Sub(c.now())
			if wait < 0 {
				wait = 0
			}
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(wait)
		select {
		case <-c.done:
			return
		case <-c.wake:
		case <-timer.C:
		}
	}
}

// Stats returns the current refresh state of one dataset.
func (c *RefreshCoordinator) Stats(key string) RefreshStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := c.states[key]
	if st == nil {
		return RefreshStats{}
	}
	return RefreshStats{
		Dirty: st.dirty, InFlight: st.inflight, Failures: st.failures,
		Due: st.due, LastAttempt: st.lastAttempt,
	}
}
