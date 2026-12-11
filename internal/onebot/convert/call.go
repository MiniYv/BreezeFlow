package convert

import (
	"obrt/internal/model"
)

// callState projects one call-control transition. It is a OneBot notice with
// notice_type=bf_call_state, so a consumer that already handles notices needs no
// new transport, and the native-only fields (raw codes, message text) never
// cross the bus.
func (p *Projector) callState(ev model.Event) (map[string]any, error) {
	direction := ev.Direction
	if direction == "" {
		direction = "outgoing"
	}
	state := ev.State
	if state == "" {
		state = model.CallStateFailed
	}
	return fill(p.envelope(ev, "notice"), map[string]any{
		"notice_type": "bf_call_state",
		"call_id":     ev.CallID,
		"user_id":     ev.UserID,
		"direction":   direction,
		"state":       state,
		"raw_code":    ev.RawCode,
		"message":     ev.Message,
	}), nil
}
