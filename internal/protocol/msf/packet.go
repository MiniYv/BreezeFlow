package msf

import (
	"bytes"
	"encoding/binary"
	"fmt"
)

// Packet is one captured protocol packet from the ws2_32 tap.
type Packet struct {
	Dir   string // "S" send / "R" recv
	Raw   []byte
}

// Header holds the parsed fixed fields of an SSO/MSF frame.
type Header struct {
	Len       uint32 // total packet length
	Seq       uint32 // request sequence
	RetCode   uint32
	ExtraLen  uint32
	CmdLen    uint32
	Cmd       string // serviceCmd, e.g. trpc.msg.olpush.OlPushService.MsgPush
	Extra     []byte
	BodyStart int
	OK        bool
}

// Parse extracts the MSF/SSO framing when present.
// Layout (classic): len(4) seq(4) retCode(4) extraLen(4) cmdLen(4)
// then extra bytes, then cmd string, then body.
func Parse(p Packet) (Header, error) {
	raw := p.Raw
	h := Header{}
	if len(raw) < 20 {
		return h, fmt.Errorf("short packet %d", len(raw))
	}
	h.Len = binary.BigEndian.Uint32(raw[0:4])
	if h.Len > uint32(len(raw))+16 {
		// TLS or HTTP payload - not a raw MSF frame
		return h, fmt.Errorf("len mismatch %d>%d", h.Len, len(raw))
	}
	h.Seq = binary.BigEndian.Uint32(raw[4:8])
	h.RetCode = binary.BigEndian.Uint32(raw[8:12])
	h.ExtraLen = binary.BigEndian.Uint32(raw[12:16])
	h.CmdLen = binary.BigEndian.Uint32(raw[16:20])
	if h.CmdLen == 0 || h.CmdLen > 256 {
		return h, fmt.Errorf("bad cmdLen %d", h.CmdLen)
	}
	off := 20
	if uint32(off)+h.CmdLen > uint32(len(raw)) {
		return h, fmt.Errorf("cmd out of range")
	}
	h.Cmd = string(raw[off : off+int(h.CmdLen)])
	off += int(h.CmdLen)
	if uint32(off)+h.ExtraLen <= uint32(len(raw)) {
		h.Extra = raw[off : off+int(h.ExtraLen)]
		off += int(h.ExtraLen)
	}
	h.BodyStart = off
	h.OK = true
	return h, nil
}

// IsTunnelled reports whether the payload is TLS/HTTP rather than a
// plaintext MSF frame.
func IsTunnelled(raw []byte) bool {
	if len(raw) < 4 {
		return true
	}
	// TLS records start with 0x14-0x17 0x03
	if raw[0] >= 0x14 && raw[0] <= 0x17 && raw[1] == 0x03 {
		return true
	}
	// HTTP methods
	for _, m := range []string{"GET ", "POST", "HTTP", "PUT ", "HEAD", "OPTI"} {
		if len(raw) >= 4 && string(raw[:4]) == m[:4] {
			return true
		}
	}
	return false
}

// Classify maps a serviceCmd to an event category.
func Classify(cmd string) string {
	switch {
	case contains(cmd, "MsgPush"), contains(cmd, "PbSendMsg"):
		return "message"
	case contains(cmd, "SsoLike"), contains(cmd, "Like"):
		return "like"
	case contains(cmd, "MsgEventSvc"), contains(cmd, "MemberChange"), contains(cmd, "GroupMember"):
		return "group_event"
	case contains(cmd, "RecallMsg"):
		return "recall"
	case contains(cmd, "wtlogin"), contains(cmd, "StatSvc"):
		return "login"
	default:
		return "other"
	}
}

func contains(s, sub string) bool {
	return bytes.Contains([]byte(s), []byte(sub))
}
