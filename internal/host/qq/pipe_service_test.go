package qq

import (
	"encoding/json"
	"errors"
	"sync"
	"testing"
)

// errNoAck leaves a command unanswered to simulate a hanging native call.
var errNoAck = errors.New("fake goq: no ack")

// pipeHarness records goq actions and params for later assertions.
type pipeHarness struct {
	mu    sync.Mutex
	calls []afCall
}

func (h *pipeHarness) record(action string, params []json.RawMessage) {
	h.mu.Lock()
	h.calls = append(h.calls, afCall{action: action, params: params})
	h.mu.Unlock()
}

func (h *pipeHarness) snapshot() []afCall {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]afCall, len(h.calls))
	copy(out, h.calls)
	return out
}

func (h *pipeHarness) paramsFor(action string) [][]json.RawMessage {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out [][]json.RawMessage
	for _, c := range h.calls {
		if c.action == action {
			out = append(out, c.params)
		}
	}
	return out
}

func (h *pipeHarness) count(action string) int {
	return len(h.paramsFor(action))
}

// startPipeService wires a Service to an in-memory goq responder. Returning
// errNoAck leaves the command pending, matching a hanging native call.
func startPipeService(t *testing.T, respond func(action string, params []json.RawMessage) (any, error)) (*Service, *pipeHarness) {
	t.Helper()
	g := newGoqClient()
	t.Cleanup(func() { _ = g.Close() })
	f := newFakeGoq(g, t)
	if err := f.hello(100001); err != nil {
		t.Fatalf("hello: %v", err)
	}
	waitReady(t, g, 100001)
	h := &pipeHarness{}
	go func() {
		for {
			raw, err := f.fc.ReadFrame()
			if err != nil {
				return
			}
			var frm goqFrame
			if json.Unmarshal(raw, &frm) != nil {
				continue
			}
			var cmd struct {
				Action string            `json:"action"`
				Params []json.RawMessage `json:"params"`
			}
			if json.Unmarshal(frm.Body, &cmd) != nil {
				continue
			}
			h.record(cmd.Action, cmd.Params)
			data, herr := respond(cmd.Action, cmd.Params)
			if herr == errNoAck {
				continue
			}
			ack := goqAck{OK: herr == nil}
			if herr != nil {
				ack.Err = herr.Error()
			}
			if data != nil {
				b, _ := json.Marshal(data)
				ack.Data = b
			}
			body, _ := json.Marshal(ack)
			reply, _ := json.Marshal(goqFrame{V: 1, T: goqTAck, ID: frm.ID, Body: body})
			if err := f.fc.WriteFrame(reply); err != nil {
				return
			}
		}
	}()
	svc := &Service{
		goq:      g,
		goqUIN:   100001,
		uidCache: map[string]string{},
		uidMiss:  map[string]int64{},
	}
	return svc, h
}
