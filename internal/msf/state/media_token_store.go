package state

import (
	"strings"
	"sync"
)

// DefaultMediaTokenCapacity is the default maximum number of entries in MediaTokenStore.
const DefaultMediaTokenCapacity = 2_000

// MediaTokenEntry stores metadata for an inbound/outbound media resource.
type MediaTokenEntry struct {
	FileKey   string
	FileUUID  string
	FileID    string
	URL       string
	FileName  string
	FileSize  int64
	MD5       string
	ChatType  ChatType
	PeerID    int64
	PeerUID   string
	Kind      string
	BusID     int64
	LocalPath string
	Aliases   []string
}

func cloneMediaTokenEntry(e MediaTokenEntry) MediaTokenEntry {
	out := e
	if e.Aliases != nil {
		out.Aliases = make([]string, len(e.Aliases))
		copy(out.Aliases, e.Aliases)
	}
	return out
}

type mediaTokenNode struct {
	key     string
	entry   MediaTokenEntry
	aliases []string
	prev    *mediaTokenNode
	next    *mediaTokenNode
}

// MediaTokenStore is a concurrency-safe bounded LRU index mapping a primary
// FileKey plus derived/custom aliases to MediaTokenEntry records.
// Overwrites, deletions, and LRU evictions synchronously unlink all aliases
// so aliasToKey never retains stale references.
type MediaTokenStore struct {
	mu         sync.Mutex
	maxEntries int
	entries    map[string]*mediaTokenNode
	aliasToKey map[string]string
	head       *mediaTokenNode // oldest (LRU)
	tail       *mediaTokenNode // newest (MRU)
}

// NewMediaTokenStore creates a MediaTokenStore with the given capacity (default 2,000 when < 1).
func NewMediaTokenStore(maxEntries int) *MediaTokenStore {
	capN := clampCapacity(maxEntries, DefaultMediaTokenCapacity)
	return &MediaTokenStore{
		maxEntries: capN,
		entries:    make(map[string]*mediaTokenNode),
		aliasToKey: make(map[string]string),
	}
}

func (s *MediaTokenStore) unlinkAliasesLocked(primaryKey string, aliases []string) {
	for _, alias := range aliases {
		if cur, ok := s.aliasToKey[alias]; ok && cur == primaryKey {
			delete(s.aliasToKey, alias)
		}
	}
}

// Remember inserts or updates entry under its trimmed FileKey, registers its
// derived and explicit aliases, refreshes LRU order, and evicts oldest entries
// beyond capacity together with all of their aliases.
func (s *MediaTokenStore) Remember(entry MediaTokenEntry) {
	fileKey := strings.TrimSpace(entry.FileKey)
	if fileKey == "" {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if prev, ok := s.entries[fileKey]; ok {
		s.unlinkAliasesLocked(fileKey, prev.aliases)
		s.unlinkLocked(prev)
		delete(s.entries, fileKey)
	}
	// Primary key always takes precedence over any alias with the same string.
	delete(s.aliasToKey, fileKey)

	copied := cloneMediaTokenEntry(entry)
	copied.FileKey = fileKey

	md5Clean := strings.TrimSpace(copied.MD5)
	md5Lower := strings.ToLower(md5Clean)
	md5Upper := strings.ToUpper(md5Clean)

	candidates := make([]string, 0, 7+len(copied.Aliases))
	candidates = append(candidates,
		copied.FileUUID,
		copied.FileID,
		md5Clean,
		md5Lower,
		md5Upper,
		copied.FileName,
		copied.URL,
	)
	candidates = append(candidates, copied.Aliases...)

	aliases := make([]string, 0, len(candidates))
	seenAlias := make(map[string]struct{}, len(candidates))
	for _, raw := range candidates {
		a := strings.TrimSpace(raw)
		if a == "" || a == fileKey {
			continue
		}
		if _, dup := seenAlias[a]; dup {
			continue
		}
		if _, isPrimary := s.entries[a]; isPrimary {
			continue
		}
		seenAlias[a] = struct{}{}
		aliases = append(aliases, a)
		s.aliasToKey[a] = fileKey
	}

	node := &mediaTokenNode{
		key:     fileKey,
		entry:   copied,
		aliases: aliases,
	}
	s.entries[fileKey] = node
	s.pushTailLocked(node)

	for len(s.entries) > s.maxEntries {
		oldest := s.head
		if oldest == nil {
			break
		}
		s.unlinkLocked(oldest)
		delete(s.entries, oldest.key)
		s.unlinkAliasesLocked(oldest.key, oldest.aliases)
	}
}

// Get looks up a MediaTokenEntry by primary FileKey or any registered alias,
// refreshes LRU recency on hit, and returns a defensive copy.
func (s *MediaTokenStore) Get(key string) (MediaTokenEntry, bool) {
	clean := strings.TrimSpace(key)
	if clean == "" {
		return MediaTokenEntry{}, false
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	node, ok := s.entries[clean]
	if !ok {
		primaryKey, hasAlias := s.aliasToKey[clean]
		if !hasAlias {
			return MediaTokenEntry{}, false
		}
		node, ok = s.entries[primaryKey]
		if !ok {
			return MediaTokenEntry{}, false
		}
	}
	s.moveToTailLocked(node)
	return cloneMediaTokenEntry(node.entry), true
}

// Delete removes the entry matched by primary FileKey or alias along with all
// of its registered aliases.
func (s *MediaTokenStore) Delete(key string) bool {
	clean := strings.TrimSpace(key)
	if clean == "" {
		return false
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	node, ok := s.entries[clean]
	if !ok {
		primaryKey, hasAlias := s.aliasToKey[clean]
		if !hasAlias {
			return false
		}
		node, ok = s.entries[primaryKey]
		if !ok {
			return false
		}
	}
	s.unlinkLocked(node)
	delete(s.entries, node.key)
	s.unlinkAliasesLocked(node.key, node.aliases)
	return true
}

// Len returns the number of primary entries currently stored.
func (s *MediaTokenStore) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.entries)
}

// Clear removes all entries and aliases.
func (s *MediaTokenStore) Clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries = make(map[string]*mediaTokenNode)
	s.aliasToKey = make(map[string]string)
	s.head = nil
	s.tail = nil
}

func (s *MediaTokenStore) pushTailLocked(n *mediaTokenNode) {
	n.prev = s.tail
	n.next = nil
	if s.tail != nil {
		s.tail.next = n
	} else {
		s.head = n
	}
	s.tail = n
}

func (s *MediaTokenStore) unlinkLocked(n *mediaTokenNode) {
	if n.prev != nil {
		n.prev.next = n.next
	} else {
		s.head = n.next
	}
	if n.next != nil {
		n.next.prev = n.prev
	} else {
		s.tail = n.prev
	}
	n.prev = nil
	n.next = nil
}

func (s *MediaTokenStore) moveToTailLocked(n *mediaTokenNode) {
	if s.tail == n {
		return
	}
	s.unlinkLocked(n)
	s.pushTailLocked(n)
}
