package state

import "sync"

// DefaultSeenDeduperCapacity is the default maximum number of keys remembered by SeenEventDeduper.
const DefaultSeenDeduperCapacity = 2_000

type seenNode struct {
	key  string
	prev *seenNode
	next *seenNode
}

// SeenEventDeduper is a concurrency-safe bounded LRU set for deduplicating
// inbound push events.
type SeenEventDeduper struct {
	mu         sync.Mutex
	maxEntries int
	keys       map[string]*seenNode
	head       *seenNode // oldest (LRU)
	tail       *seenNode // newest (MRU)
}

// NewSeenEventDeduper creates a SeenEventDeduper with the given capacity (default 2,000 when < 1).
func NewSeenEventDeduper(maxEntries int) *SeenEventDeduper {
	capN := clampCapacity(maxEntries, DefaultSeenDeduperCapacity)
	return &SeenEventDeduper{
		maxEntries: capN,
		keys:       make(map[string]*seenNode),
	}
}

// Seen records key and returns true if key was already present in the bounded
// LRU set, or false if this is its first observation (or if key is empty).
func (d *SeenEventDeduper) Seen(key string) bool {
	if key == "" {
		return false
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	if node, ok := d.keys[key]; ok {
		d.moveToTailLocked(node)
		return true
	}

	node := &seenNode{key: key}
	d.keys[key] = node
	d.pushTailLocked(node)

	for len(d.keys) > d.maxEntries {
		oldest := d.head
		if oldest == nil {
			break
		}
		d.unlinkLocked(oldest)
		delete(d.keys, oldest.key)
	}
	return false
}

// Len returns the number of currently tracked keys.
func (d *SeenEventDeduper) Len() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.keys)
}

// Clear removes all remembered keys.
func (d *SeenEventDeduper) Clear() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.keys = make(map[string]*seenNode)
	d.head = nil
	d.tail = nil
}

func (d *SeenEventDeduper) pushTailLocked(n *seenNode) {
	n.prev = d.tail
	n.next = nil
	if d.tail != nil {
		d.tail.next = n
	} else {
		d.head = n
	}
	d.tail = n
}

func (d *SeenEventDeduper) unlinkLocked(n *seenNode) {
	if n.prev != nil {
		n.prev.next = n.next
	} else {
		d.head = n.next
	}
	if n.next != nil {
		n.next.prev = n.prev
	} else {
		d.tail = n.prev
	}
	n.prev = nil
	n.next = nil
}

func (d *SeenEventDeduper) moveToTailLocked(n *seenNode) {
	if d.tail == n {
		return
	}
	d.unlinkLocked(n)
	d.pushTailLocked(n)
}
