package manager

// like.go decodes the system message QQ sends when somebody likes this profile.
//
// A profile like is not a conversation event: it arrives as an opaquely wrapped
// protobuf on onRecvSysMsg, with msgSpec msgType 528 / subType 39. The field
// numbers below come from the reference implementation; only the fields this
// runtime needs are decoded and every unknown field is skipped.

import (
	"encoding/json"
	"time"

	"obrt/internal/model"
)

// Field numbers of the like tip (reference definitions).
const (
	sysMsgSpec        = 2
	sysMsgSpecType    = 1
	sysMsgSpecSubType = 2
	sysMsgBodyWrapper = 3
	sysMsgWrappedBody = 2
	likeTipTimes      = 1
	likeTipTime       = 2
	likeTipDetail     = 3
	likeTipContent    = 203
	likeTipMsg        = 14
	detailUin         = 3
	detailNick        = 5
)

// likeEvent decodes one onRecvSysMsg record into a profile-like notice.
func (l *qqLink) likeEvent(payload []json.RawMessage, selfUIN int64) (model.Event, bool) {
	return l.likeEventRaw(sysBytes(payload), selfUIN)
}

// likeEventRaw is the same decision on already-decoded bytes, so the wire format
// can be tested without QQ.
func (l *qqLink) likeEventRaw(raw []byte, selfUIN int64) (model.Event, bool) {
	if len(raw) == 0 {
		return model.Event{}, false
	}
	typ, sub, body := sysHead(raw)
	if typ != 528 || sub != 39 || len(body) == 0 {
		return model.Event{}, false
	}
	times, unix, uin, nick := likeFieldsOf(body)
	if times == 0 {
		times = 1
	}
	ev := model.Event{
		Kind: model.KindProfileLike, SubType: "profile_like",
		SelfUIN: selfUIN, Times: int64(times), Nick: nick,
		OperatorID: int64(uin),
	}
	if unix > 0 {
		ev.Time = time.Unix(int64(unix), 0)
	} else {
		ev.Time = time.Now()
	}
	// A startup or reconnect replays the sys-msg batch; a like older than the
	// window is history, not news.
	if time.Since(ev.Time) > 10*time.Minute {
		return model.Event{}, false
	}
	if ev.OperatorID == 0 {
		// No account number means the sender is not a known contact; the notice
		// still carries the nickname, so it is worth emitting.
		if nick == "" {
			return model.Event{}, false
		}
	}
	return ev, true
}

// sysBytes reads the byte array QQ passes for a system message. The JS side
// serialises a Uint8Array as an array of numbers.
func sysBytes(payload []json.RawMessage) []byte {
	for _, raw := range payload {
		var arr []int
		if json.Unmarshal(raw, &arr) == nil && len(arr) > 0 {
			out := make([]byte, 0, len(arr))
			for _, v := range arr {
				out = append(out, byte(v))
			}
			return out
		}
		var inner []json.RawMessage
		if json.Unmarshal(raw, &inner) == nil {
			if b := sysBytes(inner); len(b) > 0 {
				return b
			}
		}
	}
	return nil
}

// sysHead returns msgType, subType and the wrapped body bytes.
//
// SysMessage is {1: header, 2: msgSpec, 3: bodyWrapper}; the type fields live
// inside field 2, not at the top level.
func sysHead(raw []byte) (typ, sub uint64, body []byte) {
	for _, f := range protoWalk(raw) {
		switch f.num {
		case sysMsgSpec:
			for _, s := range protoWalk(f.bytes()) {
				switch s.num {
				case sysMsgSpecType:
					typ = s.u64()
				case sysMsgSpecSubType:
					sub = s.u64()
				}
			}
		case sysMsgBodyWrapper:
			for _, w := range protoWalk(f.bytes()) {
				if w.num == sysMsgWrappedBody {
					body = w.bytes()
				}
			}
		}
	}
	return typ, sub, body
}

// likeFieldsOf reads times, time, uin and nickname out of the like body.
//
// The body wraps a tip, whose content field 203 holds the message, whose field 14
// is the LikeMsg. Every layer is walked by field number so a change in the middle
// does not break the outer ones.
func likeFieldsOf(body []byte) (times, unix, uin uint64, nick string) {
	msg := likeMsgOf(body)
	for _, f := range protoWalk(msg) {
		switch f.num {
		case likeTipTimes:
			times = f.u64()
		case likeTipTime:
			unix = f.u64()
		case likeTipDetail:
			for _, d := range protoWalk(f.bytes()) {
				switch d.num {
				case detailUin:
					uin = d.u64()
				case detailNick:
					nick = string(d.bytes())
				}
			}
		}
	}
	return times, unix, uin, nick
}

// likeMsgOf walks body -> tip(203) -> msg(14) and returns the innermost bytes.
func likeMsgOf(body []byte) []byte {
	msg := body
	for _, f := range protoWalk(body) {
		switch f.num {
		case likeTipContent:
			for _, c := range protoWalk(f.bytes()) {
				if c.num == likeTipMsg {
					msg = c.bytes()
				}
			}
		}
	}
	return msg
}

// protoField is one decoded protobuf field.
type protoField struct {
	num  int
	wire int
	val  uint64
	data []byte
}

const (
	wireVarint = 0
	wireI64    = 1
	wireBytes  = 2
	wireI32    = 5
)

func (f protoField) u64() uint64  { return f.val }
func (f protoField) bytes() []byte { return f.data }

// protoWalk decodes one message into fields, skipping what it cannot read.
// A malformed byte stops the walk instead of panicking: this parses data that
// arrives from the network, so it must never take the process down.
func protoWalk(b []byte) []protoField {
	var out []protoField
	for i := 0; i < len(b); {
		key, n := readVarint(b[i:])
		if n == 0 {
			return out
		}
		i += n
		f := protoField{num: int(key >> 3), wire: int(key & 7)}
		switch f.wire {
		case wireVarint:
			v, m := readVarint(b[i:])
			if m == 0 {
				return out
			}
			f.val = v
			i += m
		case wireBytes:
			l, m := readVarint(b[i:])
			if m == 0 {
				return out
			}
			i += m
			if l > uint64(len(b)-i) {
				return out
			}
			f.data = b[i : i+int(l)]
			i += int(l)
		case wireI64:
			if len(b)-i < 8 {
				return out
			}
			i += 8
		case wireI32:
			if len(b)-i < 4 {
				return out
			}
			i += 4
		default:
			return out
		}
		out = append(out, f)
	}
	return out
}

// readVarint returns the value and how many bytes it used (0 when truncated).
func readVarint(b []byte) (uint64, int) {
	var v uint64
	for i := 0; i < len(b) && i < 10; i++ {
		c := b[i]
		v |= uint64(c&0x7f) << (7 * uint(i))
		if c < 0x80 {
			return v, i + 1
		}
	}
	return 0, 0
}
