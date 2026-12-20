package permission

import (
	"context"
	"sync"
	"time"

	"obrt/internal/model"
)

// concurrencyManager owns every endpoint and QQ-instance slot pool. Slots are
// released by the caller's lease; failed or canceled waiters never hold one.
type concurrencyManager struct {
	mu    sync.Mutex
	pools map[string]*slotPool
}

type slotPool struct {
	mu      sync.Mutex
	inUse   int
	waiters []*slotWaiter
}

type slotWaiter struct {
	limit   int
	ch      chan struct{}
	granted bool
}

func newConcurrencyManager() *concurrencyManager {
	return &concurrencyManager{pools: map[string]*slotPool{}}
}

func (m *concurrencyManager) pool(key string) *slotPool {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.pools[key]
	if p == nil {
		p = &slotPool{}
		m.pools[key] = p
	}
	return p
}

// acquire takes one slot from the pool using a dynamic cap, waiting up to wait
// for a free slot. A disabled or non-positive limit is unlimited.
func (m *concurrencyManager) acquire(ctx context.Context, key string, limit model.ConcurrencyLimit, wait time.Duration) (func(), bool) {
	if !limit.Enabled || limit.Max <= 0 {
		return func() {}, true
	}
	p := m.pool(key)
	p.mu.Lock()
	if p.inUse < limit.Max && len(p.waiters) == 0 {
		p.inUse++
		p.mu.Unlock()
		return p.releaseFunc(), true
	}
	w := &slotWaiter{limit: limit.Max, ch: make(chan struct{})}
	p.waiters = append(p.waiters, w)
	p.mu.Unlock()

	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-w.ch:
		return p.releaseFunc(), true
	case <-timer.C:
	case <-ctx.Done():
	}
	p.mu.Lock()
	if w.granted {
		p.inUse--
		p.dispatchLocked()
		p.mu.Unlock()
		return nil, false
	}
	p.removeLocked(w)
	p.mu.Unlock()
	return nil, false
}

func (p *slotPool) releaseFunc() func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			p.mu.Lock()
			p.inUse--
			p.dispatchLocked()
			p.mu.Unlock()
		})
	}
}

func (p *slotPool) removeLocked(target *slotWaiter) {
	for i, w := range p.waiters {
		if w == target {
			p.waiters = append(p.waiters[:i], p.waiters[i+1:]...)
			return
		}
	}
}

func (p *slotPool) dispatchLocked() {
	kept := p.waiters[:0]
	for _, w := range p.waiters {
		if p.inUse < w.limit {
			p.inUse++
			w.granted = true
			close(w.ch)
			continue
		}
		kept = append(kept, w)
	}
	p.waiters = kept
}
