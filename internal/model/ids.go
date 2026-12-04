package model

import (
	"crypto/sha1"
	"encoding/binary"
)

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
