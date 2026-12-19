package state

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"
)

// DefaultRequestStoreCapacity is the default maximum number of pending requests stored.
const DefaultRequestStoreCapacity = 500

// RequestKind identifies friend or group join/invite requests.
type RequestKind string

const (
	RequestKindFriend RequestKind = "friend"
	RequestKindGroup  RequestKind = "group"
)

// GroupRequestSubType identifies group join ("add") vs invite ("invite") requests.
type GroupRequestSubType string

const (
	GroupRequestAdd    GroupRequestSubType = "add"
	GroupRequestInvite GroupRequestSubType = "invite"
)

// StoredRequest stores metadata for a pending friend or group request keyed by Flag.
type StoredRequest struct {
	Kind       RequestKind
	SubType    GroupRequestSubType
	Flag       string
	GroupID    int64
	UserID     int64
	UserUID    string
	InvitorID  int64
	InvitorUID string
	Comment    string
	ReqSeq     uint64
	EventType  int
	Time       int64
}

type reqNode struct {
	req  StoredRequest
	prev *reqNode
	next *reqNode
}

// RequestStore is a concurrency-safe bounded LRU cache of pending requests indexed by Flag.
type RequestStore struct {
	mu         sync.Mutex
	maxEntries int
	entries    map[string]*reqNode
	head       *reqNode // oldest (LRU)
	tail       *reqNode // newest (MRU)
}

// NewRequestStore creates a RequestStore with the given capacity (default 500 when < 1).
func NewRequestStore(maxEntries int) *RequestStore {
	capN := clampCapacity(maxEntries, DefaultRequestStoreCapacity)
	return &RequestStore{
		maxEntries: capN,
		entries:    make(map[string]*reqNode),
	}
}

// Remember inserts or updates req by req.Flag, refreshing LRU recency and
// evicting the oldest entry if capacity is exceeded. Empty flags are ignored.
func (s *RequestStore) Remember(req StoredRequest) StoredRequest {
	if req.Flag == "" {
		return req
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if node, ok := s.entries[req.Flag]; ok {
		node.req = req
		s.moveToTailLocked(node)
	} else {
		node = &reqNode{req: req}
		s.entries[req.Flag] = node
		s.pushTailLocked(node)
	}

	for len(s.entries) > s.maxEntries {
		oldest := s.head
		if oldest == nil {
			break
		}
		s.unlinkLocked(oldest)
		delete(s.entries, oldest.req.Flag)
	}
	return req
}

// Get retrieves a stored request by flag and refreshes its LRU recency.
func (s *RequestStore) Get(flag string) (StoredRequest, bool) {
	if flag == "" {
		return StoredRequest{}, false
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	node, ok := s.entries[flag]
	if !ok {
		return StoredRequest{}, false
	}
	s.moveToTailLocked(node)
	return node.req, true
}

// Delete removes the request with the given flag and reports whether it existed.
func (s *RequestStore) Delete(flag string) bool {
	if flag == "" {
		return false
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	node, ok := s.entries[flag]
	if !ok {
		return false
	}
	s.unlinkLocked(node)
	delete(s.entries, flag)
	return true
}

// Len returns the number of stored requests.
func (s *RequestStore) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.entries)
}

// Clear removes all stored requests.
func (s *RequestStore) Clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries = make(map[string]*reqNode)
	s.head = nil
	s.tail = nil
}

func (s *RequestStore) pushTailLocked(n *reqNode) {
	n.prev = s.tail
	n.next = nil
	if s.tail != nil {
		s.tail.next = n
	} else {
		s.head = n
	}
	s.tail = n
}

func (s *RequestStore) unlinkLocked(n *reqNode) {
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

func (s *RequestStore) moveToTailLocked(n *reqNode) {
	if s.tail == n {
		return
	}
	s.unlinkLocked(n)
	s.pushTailLocked(n)
}

// ============================================================================
// Stateless request flag codecs (fallback after RequestStore LRU eviction)
// ============================================================================

const upperHex = "0123456789ABCDEF"

func isURIComponentUnreserved(b byte) bool {
	switch {
	case b >= 'A' && b <= 'Z':
		return true
	case b >= 'a' && b <= 'z':
		return true
	case b >= '0' && b <= '9':
		return true
	}
	switch b {
	case '-', '_', '.', '!', '~', '*', '\'', '(', ')':
		return true
	default:
		return false
	}
}

// encodeURIComponent matches ECMA-262 encodeURIComponent so ':' and other
// flag delimiters inside UIDs are always percent-encoded safely.
func encodeURIComponent(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if isURIComponentUnreserved(c) {
			b.WriteByte(c)
		} else {
			b.WriteByte('%')
			b.WriteByte(upperHex[c>>4])
			b.WriteByte(upperHex[c&0x0f])
		}
	}
	return b.String()
}

func decodeURIComponent(s string) (string, error) {
	return url.PathUnescape(s)
}

// ParsedFriendRequestFlag is the statelessly decoded form of a friend request flag.
type ParsedFriendRequestFlag struct {
	UserID  int64
	Seq     uint64
	UserUID string
}

// EncodeFriendRequestFlag builds a stateless friend request flag:
// "msf:friend:<uin>:<seq>:<uid>".
func EncodeFriendRequestFlag(userID int64, userUID string, seq uint64) string {
	if userID < 0 {
		userID = 0
	}
	return fmt.Sprintf("msf:friend:%d:%d:%s", userID, seq, encodeURIComponent(userUID))
}

// ParseFriendRequestFlag decodes "msf:friend:<uin>:<seq>:<uid>" (and legacy
// "friend:<uin>:<uid>"). Returns ok=false on malformed syntax or uint64 overflow.
func ParseFriendRequestFlag(flag string) (ParsedFriendRequestFlag, bool) {
	trimmed := strings.TrimSpace(flag)
	if trimmed == "" {
		return ParsedFriendRequestFlag{}, false
	}

	if strings.HasPrefix(trimmed, "msf:friend:") {
		parts := strings.Split(trimmed, ":")
		if len(parts) != 5 {
			return ParsedFriendRequestFlag{}, false
		}
		if !isASCIIDigits(parts[2]) || !isASCIIDigits(parts[3]) {
			return ParsedFriendRequestFlag{}, false
		}
		userID, err := strconv.ParseInt(parts[2], 10, 64)
		if err != nil || userID < 0 {
			return ParsedFriendRequestFlag{}, false
		}
		seq, err := strconv.ParseUint(parts[3], 10, 64)
		if err != nil {
			return ParsedFriendRequestFlag{}, false
		}
		userUID, err := decodeURIComponent(parts[4])
		if err != nil {
			return ParsedFriendRequestFlag{}, false
		}
		if userID <= 0 && userUID == "" {
			return ParsedFriendRequestFlag{}, false
		}
		return ParsedFriendRequestFlag{
			UserID:  userID,
			Seq:     seq,
			UserUID: userUID,
		}, true
	}

	if strings.HasPrefix(trimmed, "friend:") {
		parts := strings.Split(trimmed, ":")
		if len(parts) != 3 {
			return ParsedFriendRequestFlag{}, false
		}
		if !isASCIIDigits(parts[1]) {
			return ParsedFriendRequestFlag{}, false
		}
		userID, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil || userID < 0 {
			return ParsedFriendRequestFlag{}, false
		}
		userUID, err := decodeURIComponent(parts[2])
		if err != nil {
			return ParsedFriendRequestFlag{}, false
		}
		if userID <= 0 && userUID == "" {
			return ParsedFriendRequestFlag{}, false
		}
		return ParsedFriendRequestFlag{
			UserID:  userID,
			Seq:     0,
			UserUID: userUID,
		}, true
	}

	return ParsedFriendRequestFlag{}, false
}

// ParsedGroupRequestFlag is the statelessly decoded form of a group request flag.
type ParsedGroupRequestFlag struct {
	SubType      GroupRequestSubType
	GroupID      int64
	Seq          uint64
	EventType    int
	HasEventType bool
	UserID       int64
}

// EncodeGroupRequestFlag builds a stateless group request flag:
// "msf:group:<add|invite>:<gid>:<seq>:<eventType>:<uin>".
func EncodeGroupRequestFlag(subType GroupRequestSubType, groupID int64, seq uint64, eventType int, userID int64) string {
	st := GroupRequestAdd
	if subType == GroupRequestInvite {
		st = GroupRequestInvite
	}
	if groupID < 0 {
		groupID = 0
	}
	if eventType < 0 {
		eventType = 0
	}
	if userID < 0 {
		userID = 0
	}
	return fmt.Sprintf("msf:group:%s:%d:%d:%d:%d", st, groupID, seq, eventType, userID)
}

// ParseGroupRequestFlag decodes "msf:group:<add|invite>:<gid>:<seq>:<eventType>[:<uin>]"
// as well as the compact "<gid>:<seq>[:<eventType>]" form.
func ParseGroupRequestFlag(flag string) (ParsedGroupRequestFlag, bool) {
	trimmed := strings.TrimSpace(flag)
	if trimmed == "" {
		return ParsedGroupRequestFlag{}, false
	}

	if strings.HasPrefix(trimmed, "msf:group:") {
		parts := strings.Split(trimmed, ":")
		if len(parts) < 6 || len(parts) > 7 {
			return ParsedGroupRequestFlag{}, false
		}
		var subType GroupRequestSubType
		switch parts[2] {
		case string(GroupRequestAdd):
			subType = GroupRequestAdd
		case string(GroupRequestInvite):
			subType = GroupRequestInvite
		default:
			return ParsedGroupRequestFlag{}, false
		}
		if !isASCIIDigits(parts[3]) || !isASCIIDigits(parts[4]) || !isASCIIDigits(parts[5]) {
			return ParsedGroupRequestFlag{}, false
		}
		groupID, err := strconv.ParseInt(parts[3], 10, 64)
		if err != nil || groupID <= 0 {
			return ParsedGroupRequestFlag{}, false
		}
		seq, err := strconv.ParseUint(parts[4], 10, 64)
		if err != nil || seq == 0 {
			return ParsedGroupRequestFlag{}, false
		}
		eventType, err := strconv.Atoi(parts[5])
		if err != nil || eventType < 0 {
			return ParsedGroupRequestFlag{}, false
		}
		var userID int64
		if len(parts) == 7 {
			if !isASCIIDigits(parts[6]) {
				return ParsedGroupRequestFlag{}, false
			}
			userID, err = strconv.ParseInt(parts[6], 10, 64)
			if err != nil || userID < 0 {
				return ParsedGroupRequestFlag{}, false
			}
		}
		return ParsedGroupRequestFlag{
			SubType:      subType,
			GroupID:      groupID,
			Seq:          seq,
			EventType:    eventType,
			HasEventType: true,
			UserID:       userID,
		}, true
	}

	// Compact fallback: "<gid>:<seq>" or "<gid>:<seq>:<eventType>".
	parts := strings.Split(trimmed, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return ParsedGroupRequestFlag{}, false
	}
	if !isASCIIDigits(parts[0]) || !isASCIIDigits(parts[1]) {
		return ParsedGroupRequestFlag{}, false
	}
	groupID, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || groupID <= 0 {
		return ParsedGroupRequestFlag{}, false
	}
	seq, err := strconv.ParseUint(parts[1], 10, 64)
	if err != nil || seq == 0 {
		return ParsedGroupRequestFlag{}, false
	}
	out := ParsedGroupRequestFlag{
		GroupID: groupID,
		Seq:     seq,
	}
	if len(parts) == 3 {
		if !isASCIIDigits(parts[2]) {
			return ParsedGroupRequestFlag{}, false
		}
		eventType, err := strconv.Atoi(parts[2])
		if err != nil || eventType < 0 {
			return ParsedGroupRequestFlag{}, false
		}
		out.EventType = eventType
		out.HasEventType = true
	}
	return out, true
}
