package frames

import (
	"encoding/json"
	"strconv"
	"strings"
)

// Classify extracts a normalized frame from a raw capture entry.
// Returns nil for entries without message/event data.
func Classify(entry string) *StandardEventFrame {
	var f *StandardEventFrame

	switch {
	// Checked first: this is the richest record on the napi channel -- full
	// message text plus the conversation name -- and the generic cases below
	// would otherwise claim it.
	case strings.Contains(entry, "onRecentContactNotification triggered"):
		if n := ParseNotification(entry); n != nil {
			f = NotificationToEvent(n, 0, "")
		}
	case strings.Contains(entry, "showMsgNotification") ||
		strings.Contains(entry, "createNotification") ||
		strings.Contains(entry, "notification show"):
		f = parseNotificationJSON(entry)
	case strings.Contains(entry, "changedRecentContactTray") ||
		strings.Contains(entry, "changedList"):
		f = parseChangedList(entry)
	case strings.Contains(entry, "contents->"):
		f = parseContents(entry)
	case strings.Contains(entry, "onRecentContactNotification") &&
		strings.Contains(entry, "summary="):
		f = parseRecentNotification(entry)
	case hasListener(entry):
		f = &StandardEventFrame{Name: extractListenerName(entry), Kind: "event"}
	case strings.Contains(entry, "handleC2CAndGroupCntChange"):
		f = &StandardEventFrame{Name: "unreadCntChange", Kind: "event",
			Content: trimAfter(entry, "handleC2CAndGroupCntChange")}
	}

	if f == nil {
		return nil
	}
	// Every frame must declare its type. Individual parsers set it, but the
	// msgHistory path was returning frames with an empty "t", which a consumer
	// cannot dispatch on.
	if f.T == "" {
		f.T = TypeEvent
	}
	if f.Time == 0 {
		f.Time = extractTimestamp(entry)
	}
	return f
}

func hasListener(entry string) bool {
	for _, n := range listeners {
		if strings.Contains(entry, n) {
			return true
		}
	}
	return false
}

var listeners = []string{
	"onRecvMsg", "onRecvActiveMsg", "onRecentContactNotification",
	"onRecentContactListChangedVer2", "onMemberInfoChange", "onGuildMsfPush",
	"onUnreadCntUpdate", "onContactUnreadCntUpdate", "onUserOnlineStatusChanged",
	"onProfileSimpleChanged", "onBuddyReqChange", "onGroupListUpdate",
	"onRecvSysMsg", "dispatchCall",
}

// parseRecentNotification handles self-sent and peer private messages
// observed via the recent-contact notification channel:
// ... name=xxx summary=yyy ...
func parseRecentNotification(entry string) *StandardEventFrame {
	name := fieldAfter(entry, "name=")
	summary := fieldAfter(entry, "summary=")
	if name == "" || summary == "" {
		return &StandardEventFrame{Name: "recentContactNotification", Kind: "event", RawText: entry}
	}
	return &StandardEventFrame{
		Name:    "recentContactNotification",
		Kind:    "message",
		Sender:  name,
		Content: summary,
		RawText: entry,
	}
}

// fieldAfter reads the value of a bare "key=" field terminated by the next
// "key=" marker or end-of-line.
func fieldAfter(s, key string) string {
	i := strings.Index(s, key)
	if i < 0 {
		return ""
	}
	rest := s[i+len(key):]
	for j := 0; j < len(rest); j++ {
		if rest[j] == ' ' && j+1 < len(rest) {
			// stop at the next "word=" token
			k := j + 1
			for k < len(rest) && rest[k] != ' ' {
				if rest[k] == '=' {
					return rest[:j]
				}
				k++
			}
		}
	}
	return rest
}

// parseNotificationJSON extracts the notification JSON from a log line.
func parseNotificationJSON(entry string) *StandardEventFrame {
	idx := strings.Index(entry, `{"id"`)
	if idx < 0 {
		idx = strings.Index(entry, "{")
	}
	if idx < 0 {
		return &StandardEventFrame{Name: "notification", Kind: "message", RawText: entry}
	}
	payload := entry[idx:]
	f := StandardEventFrame{Name: "onRecvMsg", Kind: "message"}

	var probe map[string]json.RawMessage
	if err := json.Unmarshal([]byte(payload), &probe); err == nil && len(probe) > 0 {
		f.Raw = json.RawMessage(payload)
		f.Content = jstr(probe, "content")
		f.Peer = jnum(probe, "peerUin", "groupId", "peerUid")
		f.Uin = jnum(probe, "senderUin")
		f.Sender = jstr(probe, "sendNickName")
		if f.Peer == 0 || f.Uin == 0 {
			/* notification payload nests the routing fields under
			 * businessInfo; fall back to that object when the top
			 * level lacks them */
			if bi, ok := probe["businessInfo"]; ok {
				var bio map[string]json.RawMessage
				if json.Unmarshal(bi, &bio) == nil {
					if f.Peer == 0 {
						f.Peer = jnum(bio, "peerUin", "groupId", "peerUid")
					}
					if f.Uin == 0 {
						f.Uin = jnum(bio, "senderUin")
					}
					if f.Sender == "" {
						f.Sender = jstr(bio, "sendNickName")
					}
					if f.Content == "" {
						f.Content = jstr(bio, "content")
					}
				}
			}
		}
		return &f
	}
	// truncated JSON: salvage fields
	f.RawText = payload
	f.Content = scanStr(payload, `"content":"`)
	f.Peer = scanNum(payload, `"peerUin":"`)
	f.Uin = scanNum(payload, `"senderUin":"`)
	f.Sender = scanStr(payload, `"sendNickName":"`)
	return &f
}

func parseChangedList(entry string) *StandardEventFrame {
	f := &StandardEventFrame{Name: "recentContactListChanged", Kind: "event"}
	idx := strings.Index(entry, "{")
	if idx < 0 {
		f.RawText = entry
		return f
	}
	payload := entry[idx:]
	var probe map[string]json.RawMessage
	if err := json.Unmarshal([]byte(payload), &probe); err == nil {
		f.Raw = json.RawMessage(payload)
	} else {
		f.RawText = payload
	}
	return f
}

func parseContents(entry string) *StandardEventFrame {
	f := &StandardEventFrame{Name: "msgHistory", Kind: "message"}
	idx := strings.Index(entry, "contents->")
	if idx < 0 {
		f.RawText = entry
		return f
	}
	list := entry[idx+len("contents->"):]
	f.RawText = list
	if k := strings.Index(entry, "key->"); k >= 0 {
		peers := entry[k+5:]
		if end := strings.IndexAny(peers, " \t"); end > 0 {
			peers = peers[:end]
		}
		if v, err := strconv.ParseInt(peers, 10, 64); err == nil {
			f.Peer = v
		}
	}
	/* entries look like ["text (seq | uid | kMix | kText)", ...];
	 * the newest message is the last kText entry - take its text part */
	f.Content = lastTextItem(list)
	return f
}

// lastTextItem extracts the text of the last kText entry in a
// contents list. Format per item: "text (seq | uid | kind | kText)".
func lastTextItem(list string) string {
	best := ""
	rest := list
	for {
		marker := strings.Index(rest, "| kText)")
		if marker < 0 {
			break
		}
		// walk back to the opening quote of this item
		head := rest[:marker]
		q := strings.LastIndex(head, `"`)
		if q < 0 {
			break
		}
		item := head[q+1:]
		if i := strings.Index(item, " ("); i > 0 {
			item = item[:i]
		}
		best = item
		rest = rest[marker+len("| kText)"):]
	}
	return best
}

// extractListenerName returns the first known on* listener name in the entry.
func extractListenerName(entry string) string {
	for _, n := range listeners {
		if i := strings.Index(entry, n); i >= 0 {
			return n
		}
	}
	return "event"
}

// extractTimestamp reads the [1795206189726] log prefix if present.
func extractTimestamp(entry string) int64 {
	if !strings.HasPrefix(entry, "[") {
		return 0
	}
	end := strings.Index(entry, "]")
	if end <= 1 {
		return 0
	}
	v, err := strconv.ParseInt(entry[1:end], 10, 64)
	if err != nil {
		return 0
	}
	return v / 1000
}

func trimAfter(s, marker string) string {
	i := strings.Index(s, marker)
	if i < 0 {
		return s
	}
	return s[i:]
}

func jstr(m map[string]json.RawMessage, keys ...string) string {
	for _, k := range keys {
		if raw, ok := m[k]; ok {
			var s string
			if json.Unmarshal(raw, &s) == nil {
				return s
			}
		}
	}
	return ""
}

func jnum(m map[string]json.RawMessage, keys ...string) int64 {
	for _, k := range keys {
		if raw, ok := m[k]; ok {
			var s string
			if json.Unmarshal(raw, &s) == nil {
				if v, err := strconv.ParseInt(s, 10, 64); err == nil {
					return v
				}
			}
			var v int64
			if json.Unmarshal(raw, &v) == nil {
				return v
			}
		}
	}
	return 0
}

func scanStr(s, marker string) string {
	i := strings.Index(s, marker)
	if i < 0 {
		return ""
	}
	rest := s[i+len(marker):]
	end := strings.Index(rest, `"`)
	if end < 0 {
		if len(rest) > 240 {
			rest = rest[:240]
		}
		return rest
	}
	return rest[:end]
}

func scanNum(s, marker string) int64 {
	v, _ := strconv.ParseInt(scanStr(s, marker), 10, 64)
	return v
}
