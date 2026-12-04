package frames

import (
	"encoding/json"
	"time"
)

// T is the frame type tag.
type T string

// TypeEvent marks normalized event frames.
const TypeEvent T = "event"

// StandardEventFrame is the normalized event frame pushed on the pipe.
// Raw keeps the original JSON payload, RawText the non-JSON remainder.
type StandardEventFrame struct {
	T       T               `json:"t"`
	Name    string          `json:"name"`
	Peer    int64           `json:"peer,omitempty"`
	Uin     int64           `json:"uin,omitempty"`
	Sender  string          `json:"sender,omitempty"`
	Content string          `json:"content,omitempty"`
	Time    int64           `json:"time,omitempty"`
	Seq     int64           `json:"seq,omitempty"`
	Raw     json.RawMessage `json:"raw,omitempty"`
	RawText string          `json:"raw_text,omitempty"`
	Kind    string          `json:"kind"`
	// PeerUID is the conversation id exactly as QQ printed it. A group uses a
	// numeric group number, a private chat a u_xxx id, so this is the field a
	// reply targets; Peer carries the numeric form when one exists.
	PeerUID string `json:"peer_uid,omitempty"`
	// Chat is "group" or "private" when the capture proves which it is, and
	// empty when the record carries no chat type. OneBot needs the value
	// distinct from the numeric ChatType() probe below, which reads it back
	// out of a raw payload.
	Chat string `json:"chat,omitempty"`
	// MsgID is the per-message identifier. It is what makes deduplication
	// reliable: the same message is re-serialized on every cache refresh, so
	// content comparison would collapse two identical texts into one.
	MsgID string `json:"msg_id,omitempty"`
	// Truncated marks a content that is still QQ's 9-byte summary because the
	// full text has not been matched yet. Never present it as the message.
	Truncated bool `json:"truncated,omitempty"`
}

// ArrayFrame is the compact positional form:
// [name, peer, uin, sender, content, time, kind, raw]
type ArrayFrame [8]json.RawMessage

// ToArrayFrame converts the frame to the compact array form.
func (f *StandardEventFrame) ToArrayFrame() ArrayFrame {
	var a ArrayFrame
	a[0] = raw(json.Marshal(f.Name))
	a[1] = numOr(f.Peer)
	a[2] = numOr(f.Uin)
	a[3] = strOr(f.Sender)
	a[4] = strOr(f.Content)
	a[5] = numOr(f.Time)
	a[6] = raw(json.Marshal(f.Kind))
	if len(f.Raw) > 0 {
		a[7] = f.Raw
	} else {
		a[7] = strOr(f.RawText)
	}
	return a
}

// Format selects the wire output form.
type Format string

// Supported output formats.
const (
	FormatObject Format = "object"
	FormatArray  Format = "array"
)

// Render serializes the frame in the selected format.
func (f *StandardEventFrame) Render(fmt Format) ([]byte, error) {
	if fmt == FormatArray {
		return json.Marshal(f.ToArrayFrame())
	}
	return json.Marshal(f)
}

// Now is stubbable in tests.
var Now = func() int64 { return time.Now().Unix() }

// ChatType returns the QQ chat type (1 private, 2 group).
func (f *StandardEventFrame) ChatType() int {
	if f.RawText == "" && len(f.Raw) == 0 {
		return 0
	}
	s := f.RawText
	if len(f.Raw) > 0 {
		s = string(f.Raw)
	}
	for _, marker := range []string{`"chatType":1`, `"chatType": 1`} {
		if contains(s, marker) {
			return 1
		}
	}
	for _, marker := range []string{`"chatType":2`, `"chatType": 2`} {
		if contains(s, marker) {
			return 2
		}
	}
	return 0
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || index(s, sub) >= 0)
}

func index(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

func numOr(v int64) json.RawMessage {
	if v == 0 {
		return json.RawMessage("-1")
	}
	return raw(json.Marshal(v))
}

func strOr(s string) json.RawMessage {
	if s == "" {
		return json.RawMessage("null")
	}
	return raw(json.Marshal(s))
}

func raw(b []byte, err error) json.RawMessage {
	_ = err
	return json.RawMessage(b)
}
