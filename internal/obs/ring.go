package obs

import "sync"

type Entry struct {
	ID     int64             `json:"id"`
	Time   int64             `json:"time"` // Unix 毫秒
	Level  Level             `json:"level"`
	Owner  string            `json:"owner,omitempty"`
	Scope  string            `json:"scope,omitempty"`
	Msg    string            `json:"msg"`
	Line   string            `json:"line,omitempty"`
	Fields map[string]string `json:"fields,omitempty"`
}

type ring struct {
	mu      sync.RWMutex
	entries []Entry
	next    int
	nextID  int64
}

func newRing(size int) *ring {
	if size <= 0 {
		size = 1
	}
	return &ring{entries: make([]Entry, 0, size)}
}

func (r *ring) add(e Entry) Entry {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nextID++
	e.ID = r.nextID
	if len(r.entries) < cap(r.entries) {
		r.entries = append(r.entries, e)
	} else {
		r.entries[r.next] = e
		r.next = (r.next + 1) % cap(r.entries)
	}
	return e
}

func (r *ring) list(after int64, min Level, limit int) []Entry {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []Entry
	size := len(r.entries)
	for i := 0; i < size; i++ {
		idx := i
		if size == cap(r.entries) {
			idx = (r.next + i) % size
		}
		e := r.entries[idx]
		if e.ID <= after || e.Level < min {
			continue
		}
		out = append(out, e)
	}
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out
}

func (r *ring) lastID() int64 {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.nextID
}
