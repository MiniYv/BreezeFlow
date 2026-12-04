package qqsrc

// hints.go recovers context that a record does not carry itself.
//

import (
	"time"
	"strconv"
	"strings"

	"obrt/internal/protocol/frames"
)

// hintState is the rolling context extracted from sibling records.
type hintState struct {
	peer int64
	kind int

	// members maps "group|nick" to the account number, so a group message whose
	// sender is known only by display name still gets a real user_id.
	members map[string]int64
}

func newHintState() *hintState {
	return &hintState{members: make(map[string]int64)}
}

// observe reads one record and updates the context.
func (h *hintState) observe(line string) {
	if i := strings.Index(line, "getIfNeedNotify:"); i >= 0 {
		if peer, kind, ok := firstTwoInts(line[i+len("getIfNeedNotify:"):]); ok {
			h.peer, h.kind = peer, kind
		}
	}
	if i := strings.Index(line, "onMemberInfoChange: groupCode="); i >= 0 {
		h.parseMemberChange(line[i+len("onMemberInfoChange: groupCode="):])
	}
}

// firstTwoInts reads the first two integers out of s.
func firstTwoInts(s string) (int64, int, bool) {
	var vals []int64
	var cur int64
	have := false
	for i := 0; i < len(s) && len(vals) < 2; i++ {
		c := s[i]
		if c >= '0' && c <= '9' {
			cur = cur*10 + int64(c-'0')
			have = true
			continue
		}
		if have {
			vals = append(vals, cur)
			cur, have = 0, false
		}
	}
	if have && len(vals) < 2 {
		vals = append(vals, cur)
	}
	if len(vals) < 2 {
		return 0, 0, false
	}
	// The first value is the conversation, the second the chat kind; anything
	// else in that position would be a different record shape, so reject it.
	if vals[1] != 1 && vals[1] != 2 {
		return 0, 0, false
	}
	return vals[0], int(vals[1]), true
}

// parseMemberChange records the members of one group.
//
// The payload is a JSON array that the ring may have split, so the scan is
// textual: every "uin" is paired with the nearest "nick" in either order.
func (h *hintState) parseMemberChange(s string) {
	// group id up to the first '['
	brace := strings.IndexByte(s, '[')
	if brace <= 0 {
		return
	}
	group, err := strconv.ParseInt(strings.TrimSpace(s[:brace]), 10, 64)
	if err != nil || group <= 0 {
		return
	}
	body := s[brace:]

	var uin int64
	var nick string
	flush := func() {
		if uin > 0 && nick != "" {
			h.members[strconv.FormatInt(group, 10)+"|"+nick] = uin
		}
		uin, nick = 0, ""
	}
	for len(body) > 0 {
		pu := strings.Index(body, "\"uin\":\"")
		pn := strings.Index(body, "\"nick\":\"")
		switch {
		case pu < 0 && pn < 0:
			flush()
			return
		case pu >= 0 && (pn < 0 || pu < pn):
			rest := body[pu+len("\"uin\":\""):]
			end := strings.IndexByte(rest, '"')
			if end <= 0 {
				flush()
				return
			}
			uin, _ = strconv.ParseInt(rest[:end], 10, 64)
			body = rest[end:]
		default:
			rest := body[pn+len("\"nick\":\""):]
			end := strings.IndexByte(rest, '"')
			if end <= 0 {
				flush()
				return
			}
			nick = rest[:end]
			body = rest[end:]
		}
		if uin > 0 && nick != "" {
			flush()
		}
	}
	flush()
}

// apply fills the fields a notification cannot supply by itself.
func (h *hintState) apply(f *frames.StandardEventFrame) {
	if f == nil || f.Name != "recentContactNotification" {
		return
	}
	if f.Peer == 0 && h.peer > 0 {
		f.Peer = h.peer
	}
	if f.Chat == "" {
		switch h.kind {
		case 1:
			f.Chat = "private"
		case 2:
			f.Chat = "group"
		}
	}
	// A group message's sender arrives as a display name; the member record holds
	// the account number for that name within the same group.
	if f.Chat == "group" && f.Uin == 0 && f.Sender != "" && f.Peer > 0 {
		key := strconv.FormatInt(f.Peer, 10) + "|" + f.Sender
		if uin, ok := h.members[key]; ok {
			f.Uin = uin
		}
	}
}



// OnResolveUin registers the uid-to-account-number lookup used for user_id.
func (r *Reader) OnResolveUin(fn func(uid string) int64) { r.uinOf = fn }

// firstSeen records a frame and reports whether it is new.
//
// Identity is msgId when present, else peer plus sender plus text: a
// notification has no id, and the same notification line is re-served from the
// ring on every poll.
func (r *Reader) firstSeen(f *frames.StandardEventFrame) bool {
	key := f.MsgID
	if key == "" {
		key = f.PeerUID + "|" + f.Sender + "|" + f.Content
	}
	if _, dup := r.emitted[key]; dup {
		return false
	}
	r.emitted[key] = struct{}{}
	if len(r.emitted) > 8192 {
		r.emitted = map[string]struct{}{}
	}
	return true
}

// OnIdentity registers the self-identity callback (uin/nick/avatar).
func (r *Reader) OnIdentity(cb func(Identity)) { r.onIdentity = cb }

// PollDelay sets the napi op polling interval.
func (r *Reader) PollDelay(d time.Duration) { r.pollEvery = d }

// RoundTrip writes one command frame and reads its reply, holding the pipe for
// the whole exchange.
func (r *Reader) RoundTrip(cmd []byte) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.conn.WriteFrame(cmd); err != nil {
		return nil, err
	}
	return r.conn.ReadFrame()
}


