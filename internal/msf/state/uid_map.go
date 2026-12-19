package state

import (
	"strings"
	"sync"
)

// DefaultUidMapCapacity is the default maximum number of UIN<->UID pairs kept in UidMap.
const DefaultUidMapCapacity = 10_000

type uidNode struct {
	uin  int64
	uid  string
	prev *uidNode
	next *uidNode
}

// UidMap is a concurrency-safe bounded bidirectional LRU index between numeric
// UINs and string UIDs. Overwrites and LRU evictions keep both directions
// strictly synchronized with zero stale reverse entries.
type UidMap struct {
	mu         sync.Mutex
	maxEntries int
	uinToNode  map[int64]*uidNode
	uidToUin   map[string]int64
	head       *uidNode // oldest (LRU)
	tail       *uidNode // newest (MRU)
}

// NewUidMap creates a UidMap with the given capacity (defaulting to 10,000 when < 1).
func NewUidMap(maxEntries int) *UidMap {
	capN := clampCapacity(maxEntries, DefaultUidMapCapacity)
	return &UidMap{
		maxEntries: capN,
		uinToNode:  make(map[int64]*uidNode),
		uidToUin:   make(map[string]int64),
	}
}

// Remember associates uin with uid, refreshing LRU order and evicting the least
// recently used pair if capacity is exceeded. Non-positive uin or blank uid is ignored.
func (m *UidMap) Remember(uin int64, uid string) {
	cleanUID := strings.TrimSpace(uid)
	if uin <= 0 || cleanUID == "" {
		return
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	// Clean stale reverse mapping if this UIN previously pointed to another UID.
	if existing, ok := m.uinToNode[uin]; ok && existing.uid != cleanUID {
		if m.uidToUin[existing.uid] == uin {
			delete(m.uidToUin, existing.uid)
		}
	}

	// Clean stale forward mapping if this UID previously belonged to another UIN.
	if prevUIN, ok := m.uidToUin[cleanUID]; ok && prevUIN != uin {
		if prevNode, exists := m.uinToNode[prevUIN]; exists && prevNode.uid == cleanUID {
			m.unlinkLocked(prevNode)
			delete(m.uinToNode, prevUIN)
		}
	}

	if node, ok := m.uinToNode[uin]; ok {
		node.uid = cleanUID
		m.moveToTailLocked(node)
	} else {
		node = &uidNode{uin: uin, uid: cleanUID}
		m.uinToNode[uin] = node
		m.pushTailLocked(node)
	}
	m.uidToUin[cleanUID] = uin

	for len(m.uinToNode) > m.maxEntries {
		oldest := m.head
		if oldest == nil {
			break
		}
		m.unlinkLocked(oldest)
		delete(m.uinToNode, oldest.uin)
		if m.uidToUin[oldest.uid] == oldest.uin {
			delete(m.uidToUin, oldest.uid)
		}
	}
}

// GetUID resolves a UIN to its UID and refreshes its LRU recency.
func (m *UidMap) GetUID(uin int64) (string, bool) {
	if uin <= 0 {
		return "", false
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	node, ok := m.uinToNode[uin]
	if !ok {
		return "", false
	}
	m.moveToTailLocked(node)
	return node.uid, true
}

// GetUIN resolves a UID to its UIN and refreshes its LRU recency.
func (m *UidMap) GetUIN(uid string) (int64, bool) {
	cleanUID := strings.TrimSpace(uid)
	if cleanUID == "" {
		return 0, false
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	uin, ok := m.uidToUin[cleanUID]
	if !ok {
		return 0, false
	}
	if node, exists := m.uinToNode[uin]; exists && node.uid == cleanUID {
		m.moveToTailLocked(node)
		return uin, true
	}
	return 0, false
}

// DeleteUIN removes the mapping for uin (and its reverse UID entry) if present.
func (m *UidMap) DeleteUIN(uin int64) bool {
	if uin <= 0 {
		return false
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	node, ok := m.uinToNode[uin]
	if !ok {
		return false
	}
	m.unlinkLocked(node)
	delete(m.uinToNode, uin)
	if m.uidToUin[node.uid] == uin {
		delete(m.uidToUin, node.uid)
	}
	return true
}

// DeleteUID removes the mapping for uid (and its forward UIN entry) if present.
func (m *UidMap) DeleteUID(uid string) bool {
	cleanUID := strings.TrimSpace(uid)
	if cleanUID == "" {
		return false
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	uin, ok := m.uidToUin[cleanUID]
	if !ok {
		return false
	}
	delete(m.uidToUin, cleanUID)
	if node, exists := m.uinToNode[uin]; exists && node.uid == cleanUID {
		m.unlinkLocked(node)
		delete(m.uinToNode, uin)
	}
	return true
}

// Len returns the current number of stored UIN<->UID pairs.
func (m *UidMap) Len() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.uinToNode)
}

// Clear removes all mappings from both directions.
func (m *UidMap) Clear() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.uinToNode = make(map[int64]*uidNode)
	m.uidToUin = make(map[string]int64)
	m.head = nil
	m.tail = nil
}

func (m *UidMap) pushTailLocked(n *uidNode) {
	n.prev = m.tail
	n.next = nil
	if m.tail != nil {
		m.tail.next = n
	} else {
		m.head = n
	}
	m.tail = n
}

func (m *UidMap) unlinkLocked(n *uidNode) {
	if n.prev != nil {
		n.prev.next = n.next
	} else {
		m.head = n.next
	}
	if n.next != nil {
		n.next.prev = n.prev
	} else {
		m.tail = n.prev
	}
	n.prev = nil
	n.next = nil
}

func (m *UidMap) moveToTailLocked(n *uidNode) {
	if m.tail == n {
		return
	}
	m.unlinkLocked(n)
	m.pushTailLocked(n)
}
