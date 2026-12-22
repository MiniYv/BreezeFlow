package obs

// throttle.go rate-limits repetitive lines per (owner, key): once, then one per
// 15s for the first repeat and one per 60s after. Suppressed counts surface as " (xN)".

import (
	"sync"
	"time"
)

const (
	throttleBurst  = 15 * time.Second
	throttleSteady = 60 * time.Second
)

type throttleState struct {
	emits int       // how many lines have been emitted for this key
	last  time.Time // time of the last emitted line
	drop  int       // occurrences suppressed since the last emit
}

type throttler struct {
	mu  sync.Mutex
	m   map[string]*throttleState
	now func() time.Time
}

func newThrottler() *throttler {
	return &throttler{m: make(map[string]*throttleState), now: time.Now}
}

// allow reports whether this call may emit, and how many prior calls were
// suppressed since the previous emit.
func (t *throttler) allow(owner, key string) (bool, int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	k := owner + "\x00" + key
	st := t.m[k]
	if st == nil {
		st = &throttleState{}
		t.m[k] = st
	}
	now := t.now()
	if st.emits == 0 {
		st.emits = 1
		st.last = now
		return true, 0
	}
	gap := throttleSteady
	if st.emits == 1 {
		gap = throttleBurst
	}
	if now.Sub(st.last) < gap {
		st.drop++
		return false, 0
	}
	st.emits++
	st.last = now
	n := st.drop
	st.drop = 0
	return true, n
}
