package frames

// notify.go parses the new-message notification QQ writes to its log.
//

import (
	"strconv"
	"strings"
)

// Notification is one parsed new-message notification.
type Notification struct {
	Name    string // conversation display name (group name or contact name)
	Summary string // message text, usually "sender：text" in a group
	Length  int    // how many contacts the notification covered
}

// marker that identifies the line.
const notifyMarker = "onRecentContactNotification triggered"

// ParseNotification extracts the name and summary.
//
func ParseNotification(entry string) *Notification {
	i := strings.Index(entry, notifyMarker)
	if i < 0 {
		return nil
	}
	rest := entry[i+len(notifyMarker):]

	n := &Notification{}
	if j := strings.Index(rest, "length="); j >= 0 {
		n.Length = int(parseFirstInt(rest[j+len("length="):]))
	}

	// name= ... summary=
	nameStart := strings.Index(rest, " name=")
	sumStart := strings.Index(rest, " summary=")
	if nameStart >= 0 {
		from := rest[nameStart+len(" name="):]
		if sumStart > nameStart {
			end := sumStart - (nameStart + len(" name="))
			if end > 0 && end <= len(from) {
				n.Name = strings.TrimSpace(from[:end])
			}
		} else {
			n.Name = strings.TrimSpace(from)
		}
	}
	if sumStart >= 0 {
		n.Summary = strings.TrimSpace(rest[sumStart+len(" summary="):])
	}
	if n.Name == "" && n.Summary == "" {
		return nil
	}
	return n
}

// SplitSender separates "sender：text" into its parts.
//
func (n *Notification) SplitSender() (sender, text string) {
	if n == nil {
		return "", ""
	}
	for _, sep := range []string{"：", ":"} {
		i := strings.Index(n.Summary, sep)
		if i <= 0 || i > 64 {
			continue
		}
		head := strings.TrimSpace(n.Summary[:i])
		if !looksLikeSender(head) {
			continue
		}
		return head, strings.TrimSpace(n.Summary[i+len(sep):])
	}
	return "", strings.TrimSpace(n.Summary)
}

// looksLikeSender reports whether head is plausibly a display name.
func looksLikeSender(head string) bool {
	if head == "" || len([]rune(head)) > 32 {
		return false
	}
	// URL schemes and paths are content, not names.
	if strings.Contains(head, "//") || strings.Contains(head, "www.") ||
		strings.Contains(head, "@") && strings.Contains(head, ".com") {
		return false
	}
	if looksLikeTime(head) {
		return false
	}
	// A name contains at least one letter, digit or CJK character; a run of
	// pure punctuation or whitespace is prose.
	meaningful := 0
	for _, r := range head {
		if r > 127 || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			meaningful++
		}
	}
	return meaningful > 0
}

// looksLikeTime reports whether s is a date/time token rather than a name.
func looksLikeTime(s string) bool {
	if len(s) < 4 || len(s) > 10 {
		return false
	}
	digits, colons := 0, 0
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] >= '0' && s[i] <= '9':
			digits++
		case s[i] == ':':
			colons++
		default:
			return false
		}
	}
	return digits >= 4 && colons >= 1
}

// looksLikeGroupName recognises the naming patterns QQ group owners use.
//
func looksLikeGroupName(name string) bool {
	if name == "" {
		return false
	}
	for _, marker := range []string{"群", "交流", "公会", "频道", "社群", "Group", "group", "Club", "频道"} {
		if strings.Contains(name, marker) {
			return true
		}
	}
	return false
}

// NotificationToEvent converts a parsed notification into an event frame.
//
func NotificationToEvent(n *Notification, chat int, peerUID string) *StandardEventFrame {
	if n == nil || n.Summary == "" {
		return nil
	}
	sender, text := n.SplitSender()
	if text == "" {
		text = n.Summary
	}
	// An explicit chatType always wins; otherwise the presence of a sender
	// prefix is the signal.
	kind := "group"
	if chat == 1 {
		kind = "private"
	} else if chat == 0 && sender == "" {
		kind = "private"
	}
	// A conversation whose name reads as a group is a group even when the
	// summary has no sender prefix. System notices ("X撤回了一条消息",
	// "[动画表情]") are the common case: they are emitted by the group itself,
	// so there is no prefix to find, and treating them as private would file a
	// group event under the wrong type.
	if kind == "private" && looksLikeGroupName(n.Name) {
		kind = "group"
	}
	// A private chat has one possible sender, so the conversation name IS the
	// sender. A group's conversation name is the group, which carries no
	// sender information.
	if kind == "private" && sender == "" {
		sender = n.Name
	}
	f := &StandardEventFrame{
		T: TypeEvent,
		// Kept as the established event name: reader.go and the classify
		// branches already key on it, and renaming it here would silently
		// orphan those paths.
		Name:    "recentContactNotification",
		Kind:    "message",
		Content: text,
		Sender:  sender,
		Chat:    kind,
		PeerUID: peerUID,
	}
	if peerUID != "" {
		if v, err := strconv.ParseInt(peerUID, 10, 64); err == nil {
			f.Peer = v
		}
	}
	if n.Name != "" {
		f.RawText = n.Name
	}
	return f
}
