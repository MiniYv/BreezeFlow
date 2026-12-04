// Draining QQ's own listener dispatches.
//
package qq

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)


// DrainEvents pulls up to max pending events. An empty slice means quiet.
//
// The DLL counts events it had to drop (a payload larger than one ring slot), so
// a permanent loss is visible instead of silent.
func DrainEvents(rt RoundTripper, max int) ([]RawEvent, int, error) {
	if max <= 0 {
		max = 4
	}
	if max > 16 {
		max = 16
	}
	req := fmt.Sprintf(`{"v":1,"t":"command","id":"ev%d","body":{"op":"events","max":%d}}`, time.Now().UnixNano(), max)
	raw, err := rt.RoundTrip([]byte(req))
	if err != nil {
		return nil, 0, err
	}
	var ack struct {
		Body struct {
			OK   bool `json:"ok"`
			Data struct {
				Count   int    `json:"count"`
				Dropped int    `json:"dropped"`
				Hex     string `json:"hex"`
			} `json:"data"`
			Reason string `json:"reason"`
		} `json:"body"`
	}
	if err := json.Unmarshal(raw, &ack); err != nil {
		return nil, 0, fmt.Errorf("events: bad ack: %w", err)
	}
	if !ack.Body.OK {
		return nil, 0, fmt.Errorf("events: %s", ack.Body.Reason)
	}
	if ack.Body.Data.Count == 0 {
		return nil, ack.Body.Data.Dropped, nil
	}
	blob, err := hex.DecodeString(ack.Body.Data.Hex)
	if err != nil {
		return nil, ack.Body.Data.Dropped, fmt.Errorf("events: bad hex: %w", err)
	}
	lines := strings.Split(string(blob), "\n")
	out := make([]RawEvent, 0, len(lines))
	for _, line := range lines {
		if len(line) < 3 {
			continue
		}
		var rec struct {
			Name    string          `json:"cb"`
			Payload json.RawMessage `json:"t"`
		}
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			continue // a torn record is skipped, not fatal
		}
		out = append(out, RawEvent{Name: rec.Name, Payload: rec.Payload})
	}
	return out, ack.Body.Data.Dropped, nil
}
