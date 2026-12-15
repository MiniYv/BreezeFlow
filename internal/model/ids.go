package model

import (
	"crypto/sha1"
	"encoding/binary"
	"sync/atomic"
	"time"
)

// msgIDCounter issues unique OneBot message ids for this process. A timestamp
// alone (even microseconds >> 20) collides when two sends land in the same
// second, which breaks get_msg and reply resolution. The counter starts at the
// low 31 bits of the current microsecond clock (so a restart does not restart
// at 0 and collide with ids handed out moments ago) and increments per call,
// which is unique within the int32 range (~2^31 sends).
var msgIDCounter atomic.Int32

func init() {
	seed := int32(time.Now().UnixNano() / 1000 & 0x7FFFFFFF)
	if seed == 0 {
		seed = 1
	}
	msgIDCounter.Store(seed)
}

// NextMessageID returns the next unique OneBot message id for a locally
// originated message. It never returns 0 (0 is the "no id" sentinel).
func NextMessageID() int32 {
	id := msgIDCounter.Add(1)
	if id == 0 {
		id = msgIDCounter.Add(1)
	}
	return id
}

const (
	NSGroup         = "group_message"
	NSPrivate       = "private_message"
	NSPrivateSent   = "private_message_sent"
	NSPrivateNT     = "private_message_nt"
	NSGroupTemp     = "temp_message"
)

func MessageID(seq, session int64, namespace string) int32 {
	var buf [8]byte
	h := sha1.New()
	binary.BigEndian.PutUint64(buf[:], uint64(seq))
	h.Write(buf[:])
	h.Write([]byte{':'})
	binary.BigEndian.PutUint64(buf[:], uint64(session))
	h.Write(buf[:])
	h.Write([]byte{':'})
	h.Write([]byte(namespace))
	sum := h.Sum(nil)
	id := int32(binary.BigEndian.Uint32(sum[:4]))
	if id == 0 {
		return 1
	}
	return id
}

func PrivateNamespace(sentBySelf, hasNTSeq bool) string {
	if hasNTSeq {
		return NSPrivateNT
	}
	if sentBySelf {
		return NSPrivateSent
	}
	return NSPrivate
}

func SessionKey(groupID, peerID int64) int64 {
	if groupID > 0 {
		return groupID
	}
	return peerID
}

func (e Event) CanonicalSeq() int64 {
	if e.NTSeq > 0 && e.SeqAuthoritative {
		return e.NTSeq
	}
	return e.Seq
}

func (e Event) MessageNamespace() string {
	switch e.Kind {
	case KindGroupMessage:
		return NSGroup
	case KindTempMessage:
		return NSGroupTemp
	}
	return PrivateNamespace(e.IsSelfSent(), e.NTSeq > 0)
}

func (e Event) MessageID() int32 {
	return MessageID(e.CanonicalSeq(), SessionKey(e.GroupID, e.PeerID), e.MessageNamespace())
}
