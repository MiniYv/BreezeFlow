// Package onebot renders captured frames as OneBot v11 events.
//
package onebot

import (
	"encoding/json"
	"strconv"
	"time"

	"obrt/internal/protocol/frames"
)

// MessageFormat selects the shape of the "message" field.
type MessageFormat string

const (
	// FormatArray emits the CQ-code array form.
	FormatArray MessageFormat = "array"
	// FormatString emits the plain text form.
	FormatString MessageFormat = "string"
)

// Sender is the OneBot sender object. Only the fields the capture can prove are
// filled: QQ's notification carries a display name but not the sender's account
// number, so UserID stays zero rather than being guessed.
type Sender struct {
	UserID   int64  `json:"user_id"`
	Nickname string `json:"nickname,omitempty"`
	Card     string `json:"card,omitempty"`
}

// MessageEvent is a OneBot v11 "message" post.
type MessageEvent struct {
	PostType    string          `json:"post_type"`
	MessageType string          `json:"message_type"`
	SubType     string          `json:"sub_type"`
	MessageID   int64           `json:"message_id"`
	GroupID     int64           `json:"group_id,omitempty"`
	UserID      int64           `json:"user_id"`
	Message     json.RawMessage `json:"message"`
	RawMessage  string          `json:"raw_message"`
	Font        int             `json:"font"`
	Sender      Sender          `json:"sender"`
	Time        int64           `json:"time"`
	SelfID      int64           `json:"self_id"`
}

// textSegment is the CQ-code array element for plain text.
type textSegment struct {
	Type string `json:"type"`
	Data struct {
		Text string `json:"text"`
	} `json:"data"`
}

// FromFrame converts a captured message frame into a OneBot message event.
//
// Returns nil when the frame is not a message: lifecycle and notice posts are
// the gateway's job, not this renderer's.
func FromFrame(f *frames.StandardEventFrame, format MessageFormat, selfID int64) *MessageEvent {
	if f == nil || f.Kind != "message" || f.Content == "" {
		return nil
	}

	ev := &MessageEvent{
		PostType:   "message",
		RawMessage: f.Content,
		Font:       0,
		SelfID:     selfID,
	}
	if f.Time > 0 {
		ev.Time = f.Time
	} else {
		ev.Time = time.Now().Unix()
	}
	ev.MessageID = f.Seq
	if ev.MessageID == 0 {
		ev.MessageID = time.Now().UnixNano() / 1000
	}

	switch f.Chat {
	case "private":
		ev.MessageType = "private"
		ev.SubType = "friend"
		// In a private chat the conversation id identifies the other party.
		ev.UserID = f.Peer
	case "group":
		ev.MessageType = "group"
		ev.SubType = "normal"
		ev.GroupID = f.Peer
		// A group message's user_id is the sender. The capture gives a display
		// name only, so it stays 0 and the name rides in sender.
	default:
		return nil
	}

	ev.Sender = Sender{Nickname: f.Sender}
	if ev.MessageType == "private" {
		ev.Sender.UserID = ev.UserID
	}

	switch format {
	case FormatString:
		b, err := json.Marshal(f.Content)
		if err != nil {
			return nil
		}
		ev.Message = b
	default:
		seg := textSegment{Type: "text"}
		seg.Data.Text = f.Content
		b, err := json.Marshal([]textSegment{seg})
		if err != nil {
			return nil
		}
		ev.Message = b
	}
	return ev
}

// MessageSent builds the OneBot v11 "message_sent" post for a message this
// runtime sent.
func MessageSent(messageType string, groupID, userID, messageID int64,
	text string, format MessageFormat, selfID, at int64) *MessageEvent {

	ev := &MessageEvent{
		PostType:    "message_sent",
		MessageType: messageType,
		MessageID:   messageID,
		RawMessage:  text,
		SelfID:      selfID,
		Time:        at,
	}
	if ev.Time == 0 {
		ev.Time = time.Now().Unix()
	}
	switch messageType {
	case "group":
		ev.SubType = "normal"
		ev.GroupID = groupID
		// The sender is this account, so the uid here is the caller's own.
		ev.UserID = selfID
	case "private":
		ev.SubType = "friend"
		ev.UserID = userID
	default:
		return nil
	}
	ev.Sender = Sender{UserID: ev.UserID}

	switch format {
	case FormatString:
		b, err := json.Marshal(text)
		if err != nil {
			return nil
		}
		ev.Message = b
	default:
		seg := textSegment{Type: "text"}
		seg.Data.Text = text
		b, err := json.Marshal([]textSegment{seg})
		if err != nil {
			return nil
		}
		ev.Message = b
	}
	return ev
}

// ParseMessageFormat validates a -format value.
func ParseMessageFormat(s string) (MessageFormat, bool) {
	switch MessageFormat(s) {
	case FormatArray:
		return FormatArray, true
	case FormatString:
		return FormatString, true
	}
	return "", false
}

// ParseSelfID converts a QQ account string to the numeric form OneBot expects.
func ParseSelfID(s string) int64 {
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0
	}
	return v
}
