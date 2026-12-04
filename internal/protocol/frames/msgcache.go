package frames

// msgcache.go parses the QQ NT message-cache log line that the napi string
// channel captures. It is the one place where a whole message list appears in

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

// MsgEntry is one parsed element from a setMsgCache list.
type MsgEntry struct {
	// Text is what the log printed. QQ truncates it to the first 9 bytes and
	// appends the original character count, so "告诉你15" means an 15-character
	// message whose first 9 bytes are "告诉你". MsgCacheToEvents resolves the
	// real text through TextResolver when one is supplied.
	Text  string
	Seq   string
	MsgID string
	Kind  string // kMix, kEmoticon, kFace, kPic, ...
	Elem  string // kText, kEmoticon, ...
}

// SummaryOf splits a captured text into the prefix QQ kept and the character
// count it appended.
func SummaryOf(text string) (prefix string, chars int, ok bool) {
	if text == "" {
		return "", 0, false
	}
	// Trailing ASCII digits are the length marker.
	end := len(text)
	for end > 0 && text[end-1] >= '0' && text[end-1] <= '9' {
		end--
	}
	if end == len(text) || end == 0 {
		return "", 0, false
	}
	n, err := strconv.Atoi(text[end:])
	if err != nil || n <= 0 {
		return "", 0, false
	}
	prefix = strings.TrimSpace(text[:end])
	// A cut entry always shows exactly summaryPrefixChars characters. Any other
	// length means the digits belong to the message itself, as with "2005".
	if utf8.RuneCountInString(prefix) != summaryPrefixChars {
		return "", 0, false
	}
	// The count must exceed what is displayed, otherwise nothing was cut.
	if n <= summaryPrefixChars {
		return "", 0, false
	}
	return prefix, n, true
}

// summaryPrefixChars is how many characters of the message QQ keeps.
const summaryPrefixChars = 3

// TextResolver maps a truncated summary back to the full message.
//
type TextResolver func(prefix string, chars int) (full string, ok bool)

// MsgCache is one parsed setMsgCache record.
type MsgCache struct {
	Peer     int64
	// PeerUID is the conversation id exactly as QQ printed it. Group chats
	// use a numeric group number, but a private chat uses a u_xxx id that is
	// not numeric at all, so Peer alone cannot identify the conversation.
	PeerUID  string
	ChatType int // 1 private, 2 group, 0 unknown
	Entries  []MsgEntry
}

// HasText reports whether any element carries readable text.
func (m *MsgCache) HasText() bool {
	for _, e := range m.Entries {
		if e.Elem == "kText" && e.Text != "" {
			return true
		}
	}
	return false
}

// Texts returns the text elements in order.
func (m *MsgCache) Texts() []string {
	out := make([]string, 0, len(m.Entries))
	for _, e := range m.Entries {
		if e.Elem == "kText" && e.Text != "" {
			out = append(out, e.Text)
		}
	}
	return out
}

// ParseMsgCache extracts a message list from a captured log line.
//
// Returns nil when the entry is not a setMsgCache record, or when it carries
// no peer -- an unkeyed list cannot be attributed to a conversation and would
// only produce events pointing nowhere.
func ParseMsgCache(entry string) *MsgCache {
	if !strings.Contains(entry, "[setMsgCache]") {
		return nil
	}
	// Only the receive side matters: the send direction writes the same shape
	// and would double-report our own outgoing messages once sendMsg exists.
	if !strings.Contains(entry, "[Recv]") {
		return nil
	}
	mc := &MsgCache{}
	if k := strings.Index(entry, "key->"); k >= 0 {
		rest := entry[k+len("key->"):]
		if end := strings.IndexAny(rest, " \t\r\n"); end > 0 {
			rest = rest[:end]
		}
		// A group prints its number; a private chat prints a u_xxx id. Keep
		// both: the numeric form feeds group_id, the opaque form is the only
		// handle a private reply can target.
		mc.PeerUID = strings.TrimSpace(rest)
		if v, err := strconv.ParseInt(mc.PeerUID, 10, 64); err == nil {
			mc.Peer = v
		}
	}
	if mc.PeerUID == "" {
		return nil
	}
	mc.Entries = parseMsgEntries(entry)
	if len(mc.Entries) == 0 {
		return nil
	}
	return mc
}

// parseMsgEntries walks every "text (seq | id | kind | type)" item.
//
// Split on the separator rather than using one regexp: the text itself can
// contain parentheses, pipes and quotes, so matching the tail marker
// " | kKind)" from the right is the only stable anchor.
func parseMsgEntries(entry string) []MsgEntry {
	start := strings.Index(entry, "contents->[")
	if start < 0 {
		return nil
	}
	body := entry[start+len("contents->["):]
	// The list ends at the closing quote followed by the trailing log field.
	if end := strings.Index(body, "] cacheMsgMaxCountPerChat"); end >= 0 {
		body = body[:end]
	} else if end := strings.Index(body, "]"); end >= 0 {
		body = body[:end]
	}
	// QLogger escapes every quote in the payload, so the raw body separates
	// items with \" not ". Unescaping first means one delimiter form handles
	// both escaped and plain captures.
	body = unescapeQLog(body)

	var out []MsgEntry
	rest := body
	for {
		open := strings.Index(rest, `"`)
		if open < 0 {
			break
		}
		rest = rest[open+1:]
		close := strings.Index(rest, `"`)
		if close < 0 {
			break
		}
		item := rest[:close]
		rest = rest[close+1:]

		// "text (seq | id | kind | type)" -> split off the trailing block.
		par := strings.LastIndex(item, " (")
		if par < 0 {
			continue
		}
		text := item[:par]
		tail := strings.TrimSuffix(item[par+2:], ")")
		parts := strings.Split(tail, "|")
		if len(parts) < 4 {
			continue
		}
		e := MsgEntry{
			Text:  unescapeQLog(text),
			Seq:   strings.TrimSpace(parts[0]),
			MsgID: strings.TrimSpace(parts[1]),
			Kind:  strings.TrimSpace(parts[2]),
			Elem:  strings.TrimSpace(parts[3]),
		}
		if e.MsgID == "" || e.MsgID == "0" {
			continue
		}
		out = append(out, e)
	}
	return out
}

// indexUnescaped finds the next quote at or after from that is not preceded by
// a backslash.
func indexUnescaped(s string, ch byte, from int) int {
	for i := from; i < len(s); i++ {
		if s[i] != ch {
			continue
		}
		// Count the backslashes immediately before i: an odd run means the
		// quote is escaped.
		bs := 0
		for j := i - 1; j >= 0 && s[j] == '\\'; j-- {
			bs++
		}
		if bs%2 == 0 {
			return i
		}
	}
	return -1
}

// unescapeQLog reverses the backslash escaping QLogger applies to quotes.
func unescapeQLog(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			b.WriteByte(s[i])
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
