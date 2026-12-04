package frames

// msgcache_events.go turns setMsgCache records into OneBot-shaped events.
//

import (
	"strconv"
	"strings"
)

// ChatTypeOf returns 1 for a private chat and 2 for a group chat.
//
func ChatTypeOf(n int) int {
	if n == 1 {
		return 1
	}
	return 2
}

// ScanChatTypes walks a batch of captured entries in order and pairs each
// "peerUid:  X" line with the chat type on the following lines.
func ScanChatTypes(entries []string, into map[string]int) {
	if into == nil {
		return
	}
	var pending string
	for _, e := range entries {
		if i := strings.Index(e, "peerUid:"); i >= 0 {
			pending = firstToken(e[i+len("peerUid:"):])
			continue
		}
		if i := strings.Index(e, "chatType="); i >= 0 {
			if pending == "" {
				continue
			}
			v := parseFirstInt(e[i+len("chatType="):])
			if v == 0 {
				continue
			}
			if _, seen := into[pending]; !seen {
				into[pending] = ChatTypeOf(int(v))
			}
			pending = ""
		}
	}
}

// firstToken reads the first whitespace-delimited token in s.
//
// The id can be a u_xxx string, so a digit scan is not enough; the token is
// taken verbatim and trimmed of the punctuation the log adds.
func firstToken(s string) string {
	s = strings.TrimLeft(s, " \t\r\n")
	end := 0
	for end < len(s) && s[end] != ' ' && s[end] != '\t' && s[end] != '\r' && s[end] != '\n' {
		end++
	}
	tok := s[:end]
	return strings.TrimRight(tok, ",;:")
}

// parseFirstInt reads the first run of digits in s.
func parseFirstInt(s string) int64 {
	s = strings.TrimLeft(s, " \t\r\n")
	end := 0
	for end < len(s) && s[end] >= '0' && s[end] <= '9' {
		end++
	}
	if end == 0 {
		return 0
	}
	v, err := strconv.ParseInt(s[:end], 10, 64)
	if err != nil {
		return 0
	}
	return v
}

// ChatKindOf derives group-vs-private from the conversation id itself.
//
func ChatKindOf(peerUID string) int {
	if strings.HasPrefix(peerUID, "u_") || strings.HasPrefix(peerUID, "u-") {
		return 1
	}
	return 2
}

// MsgCacheToEvents converts one parsed record into one event frame.
//
func MsgCacheToEvents(mc *MsgCache, chatTypes map[string]int, resolve TextResolver) []*StandardEventFrame {
	if mc == nil || mc.PeerUID == "" {
		return nil
	}
	chat := ChatKindOf(mc.PeerUID)
	if chatTypes != nil {
		if v, ok := chatTypes[mc.PeerUID]; ok && v != 0 {
			chat = v
		}
	}
	out := make([]*StandardEventFrame, 0, len(mc.Entries))
	for _, e := range mc.Entries {
		if e.Elem != "kText" || e.Text == "" {
			continue
		}
		content := e.Text
		truncated := false
		if prefix, chars, ok := SummaryOf(e.Text); ok {
			truncated = true
			if resolve != nil {
				if full, hit := resolve(prefix, chars); hit {
					content = full
					truncated = false
				}
			}
		}
		f := &StandardEventFrame{
			T:       TypeEvent,
			Name:    "msg",
			Kind:    "message",
			Content: content,
			Peer:    mc.Peer,
			PeerUID: mc.PeerUID,
			MsgID:   e.MsgID,
			RawText: e.MsgID,
			Seq:     parseFirstInt(e.Seq),
		}
		if truncated {
			// Say so explicitly: a consumer must not treat the prefix as the
			// message, and a later poll may still resolve it.
			f.Truncated = true
		}
		if chat == 1 {
			f.Chat = "private"
		} else {
			f.Chat = "group"
		}
		out = append(out, f)
	}
	return out
}
