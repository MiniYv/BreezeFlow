// Fallback event transport.
//
package qq

import "encoding/json"

// InboxPath is declared in paths.go: it is resolved at runtime, not fixed.

// InboxRotateBytes bounds that file. It is truncated at startup rather than
// mid-run, so a running reader never loses its place.
const InboxRotateBytes = 16 << 20

// RawEvent is one listener dispatch, exactly as QQ produced it.
type RawEvent struct {
	// Name is the callback QQ called, e.g. "onRecvMsg".
	Name string
	// Payload is the serialised argument list.
	Payload []byte
}

// ParseInboxLine turns one appended record into an event. Lines are
// "<callback>\t<json>"; anything else is skipped rather than failing a batch.
func ParseInboxLine(line []byte) (RawEvent, bool) {
	tab := -1
	for i, c := range line {
		if c == '\t' {
			tab = i
			break
		}
	}
	if tab <= 0 || tab >= len(line)-1 {
		return RawEvent{}, false
	}
	name := string(line[:tab])
	payload := line[tab+1:]
	if !json.Valid(payload) {
		return RawEvent{}, false
	}
	return RawEvent{Name: name, Payload: payload}, true
}
