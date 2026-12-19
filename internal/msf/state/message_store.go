package state

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
)

const (
	// DefaultMessageStoreCapacity is the default maximum number of cached messages.
	DefaultMessageStoreCapacity = 5_000
	// MaxMessageID is the maximum positive signed 32-bit OneBot message ID.
	MaxMessageID int32 = 0x7fffffff
)

// ChatType distinguishes private (C2C) and group conversations.
type ChatType uint8

const (
	ChatTypePrivate ChatType = 1
	ChatTypeGroup   ChatType = 2
)

// StoredMessage represents a message cached in MessageStore.
// Returning it by value keeps caller reads race-free across concurrent updates.
type StoredMessage struct {
	MessageID  int32
	ChatType   ChatType
	PeerID     int64
	PeerUID    string
	MsgSeq     int64
	MsgRandom  int64
	MsgUID     string
	MsgTime    int64
	SenderUIN  int64
	SenderUID  string
	SenderNick string
	RawMessage string
	Deleted    bool
	// Payload holds an optional caller-defined structured record (e.g. model.Event).
	Payload any
}

type msgSeqKey struct {
	chatType ChatType
	peerID   int64
	msgSeq   int64
}

// FormatSeqKey formats the canonical "chatType:peerId:msgSeq" key string.
func FormatSeqKey(chatType ChatType, peerID, msgSeq int64) string {
	return fmt.Sprintf("%d:%d:%d", chatType, peerID, msgSeq)
}

type msgNode struct {
	msg  StoredMessage
	prev *msgNode
	next *msgNode
}

// MessageStore is a concurrency-safe bounded LRU store for messages with three
// synchronized indexes: byID, bySeq ("chatType:peerId:msgSeq"), and byUID.
//
// Allocated message IDs are strictly positive 32-bit integers (1..0x7fffffff).
// Repeated Remember calls for the same (ChatType, PeerID, MsgSeq>0) reuse the
// existing MessageID and refresh all secondary indexes atomically.
type MessageStore struct {
	mu         sync.Mutex
	maxEntries int
	byID       map[int32]*msgNode
	bySeq      map[msgSeqKey]int32
	byUID      map[string]int32
	nextID     int32
	head       *msgNode // oldest (LRU)
	tail       *msgNode // newest (MRU)
}

// NewMessageStore creates a MessageStore with the given capacity (default 5,000 when < 1).
func NewMessageStore(maxEntries int) *MessageStore {
	capN := clampCapacity(maxEntries, DefaultMessageStoreCapacity)
	return &MessageStore{
		maxEntries: capN,
		byID:       make(map[int32]*msgNode),
		bySeq:      make(map[msgSeqKey]int32),
		byUID:      make(map[string]int32),
		nextID:     1,
	}
}

func (s *MessageStore) allocateIDLocked() int32 {
	limit := s.maxEntries + 2
	if limit < 3 {
		limit = 3
	}
	for i := 0; i < limit; i++ {
		id := s.nextID
		if id >= MaxMessageID || id < 1 {
			if id < 1 {
				id = 1
			}
			if id >= MaxMessageID {
				s.nextID = 1
			} else {
				s.nextID = id + 1
			}
		} else {
			s.nextID = id + 1
		}
		if _, exists := s.byID[id]; !exists {
			return id
		}
	}
	id := s.nextID
	if id >= MaxMessageID || id < 1 {
		id = 1
		s.nextID = 2
	} else {
		s.nextID = id + 1
	}
	return id
}

func (s *MessageStore) removeIndexesLocked(msg StoredMessage) {
	if msg.MsgSeq > 0 {
		sk := msgSeqKey{chatType: msg.ChatType, peerID: msg.PeerID, msgSeq: msg.MsgSeq}
		if curID, ok := s.bySeq[sk]; ok && curID == msg.MessageID {
			delete(s.bySeq, sk)
		}
	}
	if msg.MsgUID != "" {
		if curID, ok := s.byUID[msg.MsgUID]; ok && curID == msg.MessageID {
			delete(s.byUID, msg.MsgUID)
		}
	}
}

// Remember inserts or updates a message record, synchronizing all three indexes
// and evicting the least recently used entry when capacity is exceeded.
func (s *MessageStore) Remember(input StoredMessage) StoredMessage {
	s.mu.Lock()
	defer s.mu.Unlock()

	var existing *msgNode
	if input.MsgSeq > 0 {
		sk := msgSeqKey{chatType: input.ChatType, peerID: input.PeerID, msgSeq: input.MsgSeq}
		if existingID, ok := s.bySeq[sk]; ok {
			existing = s.byID[existingID]
		}
	}

	var messageID int32
	switch {
	case existing != nil:
		messageID = existing.msg.MessageID
		s.removeIndexesLocked(existing.msg)
		s.unlinkLocked(existing)
		delete(s.byID, messageID)
	case input.MessageID >= 1 && input.MessageID <= MaxMessageID:
		messageID = input.MessageID
		if old, ok := s.byID[messageID]; ok {
			s.removeIndexesLocked(old.msg)
			s.unlinkLocked(old)
			delete(s.byID, messageID)
		}
		if messageID >= s.nextID {
			if messageID >= MaxMessageID {
				s.nextID = 1
			} else {
				s.nextID = messageID + 1
			}
		}
	default:
		messageID = s.allocateIDLocked()
		if old, ok := s.byID[messageID]; ok {
			s.removeIndexesLocked(old.msg)
			s.unlinkLocked(old)
			delete(s.byID, messageID)
		}
	}

	stored := input
	stored.MessageID = messageID
	stored.MsgUID = strings.TrimSpace(input.MsgUID)

	node := &msgNode{msg: stored}
	s.byID[messageID] = node
	s.pushTailLocked(node)

	if stored.MsgSeq > 0 {
		s.bySeq[msgSeqKey{chatType: stored.ChatType, peerID: stored.PeerID, msgSeq: stored.MsgSeq}] = messageID
	}
	if stored.MsgUID != "" {
		s.byUID[stored.MsgUID] = messageID
	}

	for len(s.byID) > s.maxEntries {
		oldest := s.head
		if oldest == nil {
			break
		}
		s.unlinkLocked(oldest)
		delete(s.byID, oldest.msg.MessageID)
		s.removeIndexesLocked(oldest.msg)
	}

	return stored
}

// GetByID looks up a message by numeric MessageID and refreshes its LRU recency.
func (s *MessageStore) GetByID(id int32) (StoredMessage, bool) {
	if id < 1 {
		return StoredMessage{}, false
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	node, ok := s.byID[id]
	if !ok {
		return StoredMessage{}, false
	}
	s.moveToTailLocked(node)
	return node.msg, true
}

// GetByUID looks up a message by its string MsgUID and refreshes its LRU recency.
func (s *MessageStore) GetByUID(msgUID string) (StoredMessage, bool) {
	clean := strings.TrimSpace(msgUID)
	if clean == "" {
		return StoredMessage{}, false
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	id, ok := s.byUID[clean]
	if !ok {
		return StoredMessage{}, false
	}
	node, exists := s.byID[id]
	if !exists {
		return StoredMessage{}, false
	}
	s.moveToTailLocked(node)
	return node.msg, true
}

// GetByKey resolves a string key by checking MsgUID first and then parsing a
// decimal MessageID, refreshing LRU recency on hit.
func (s *MessageStore) GetByKey(key string) (StoredMessage, bool) {
	clean := strings.TrimSpace(key)
	if clean == "" {
		return StoredMessage{}, false
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	node := s.lookupByKeyLocked(clean)
	if node == nil {
		return StoredMessage{}, false
	}
	s.moveToTailLocked(node)
	return node.msg, true
}

func (s *MessageStore) lookupByKeyLocked(clean string) *msgNode {
	if id, ok := s.byUID[clean]; ok {
		if node, exists := s.byID[id]; exists {
			return node
		}
	}
	if isASCIIDigits(clean) {
		num, err := strconv.ParseInt(clean, 10, 64)
		if err == nil && num >= 1 && num <= int64(MaxMessageID) {
			if node, exists := s.byID[int32(num)]; exists {
				return node
			}
		}
	}
	return nil
}

// GetBySeq looks up a message by (chatType, peerID, msgSeq) and refreshes its LRU recency.
func (s *MessageStore) GetBySeq(chatType ChatType, peerID, msgSeq int64) (StoredMessage, bool) {
	if msgSeq <= 0 {
		return StoredMessage{}, false
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	id, ok := s.bySeq[msgSeqKey{chatType: chatType, peerID: peerID, msgSeq: msgSeq}]
	if !ok {
		return StoredMessage{}, false
	}
	node, exists := s.byID[id]
	if !exists {
		return StoredMessage{}, false
	}
	s.moveToTailLocked(node)
	return node.msg, true
}

// MarkDeleted marks the message identified by numeric id as deleted and refreshes LRU recency.
func (s *MessageStore) MarkDeleted(id int32) bool {
	if id < 1 {
		return false
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	node, ok := s.byID[id]
	if !ok {
		return false
	}
	s.moveToTailLocked(node)
	node.msg.Deleted = true
	return true
}

// MarkDeletedByKey marks the message identified by MsgUID or decimal ID string as deleted.
func (s *MessageStore) MarkDeletedByKey(key string) bool {
	clean := strings.TrimSpace(key)
	if clean == "" {
		return false
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	node := s.lookupByKeyLocked(clean)
	if node == nil {
		return false
	}
	s.moveToTailLocked(node)
	node.msg.Deleted = true
	return true
}

// Values returns a snapshot of all stored messages ordered from oldest (LRU) to newest (MRU).
func (s *MessageStore) Values() []StoredMessage {
	s.mu.Lock()
	defer s.mu.Unlock()

	out := make([]StoredMessage, 0, len(s.byID))
	for cur := s.head; cur != nil; cur = cur.next {
		out = append(out, cur.msg)
	}
	return out
}

// Len returns the current number of cached messages.
func (s *MessageStore) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.byID)
}

// Clear removes all stored messages and secondary indexes while preserving the
// monotonic message ID counter.
func (s *MessageStore) Clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.byID = make(map[int32]*msgNode)
	s.bySeq = make(map[msgSeqKey]int32)
	s.byUID = make(map[string]int32)
	s.head = nil
	s.tail = nil
}

func (s *MessageStore) pushTailLocked(n *msgNode) {
	n.prev = s.tail
	n.next = nil
	if s.tail != nil {
		s.tail.next = n
	} else {
		s.head = n
	}
	s.tail = n
}

func (s *MessageStore) unlinkLocked(n *msgNode) {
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

func (s *MessageStore) moveToTailLocked(n *msgNode) {
	if s.tail == n {
		return
	}
	s.unlinkLocked(n)
	s.pushTailLocked(n)
}
