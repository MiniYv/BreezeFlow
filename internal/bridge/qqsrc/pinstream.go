package qqsrc

// pinstream: drains the DLL pin op (pinned self-sent notifications) and
// feeds them through the same classify/emitter path as the napi ring.

import (
	"encoding/json"

	"obrt/internal/model"
	"obrt/internal/protocol/frames"
	"obrt/internal/protocol/wire"
)

// drainPins polls the pin op once and emits any self-sent notifications.
func (r *Reader) drainPins(emitter func(ev model.Event), seen map[string]struct{}) {
	cmd, _ := json.Marshal(map[string]any{
		"v": 1, "t": "command", "id": "pin1",
		"body": map[string]any{"op": "pin"},
	})
	if err := r.conn.WriteFrame(cmd); err != nil {
		return
	}
	raw, err := r.conn.ReadFrame()
	if err != nil {
		return
	}
	var f wire.Frame
	if json.Unmarshal(raw, &f) != nil || f.T != "ack" {
		return
	}
	var body struct {
		Data struct {
			Pins []string `json:"pins"`
		} `json:"data"`
	}
	if json.Unmarshal(f.Body, &body) != nil {
		return
	}
	for _, entry := range body.Data.Pins {
		std := frames.Classify(entry)
		if std == nil {
			continue
		}
		ev, ok := toModelEventSelf(std, r.selfUIN, r.selfNick, r.uinOf)
		if !ok {
			continue
		}
		key := dedupKey(&ev)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		emitter(ev)
	}
}
