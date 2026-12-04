package wire

import (
	"encoding/json"
	"fmt"
)

const (
	THello   = "hello"
	TEvent   = "event"
	TCommand = "command"
	TAck     = "ack"
	TPing    = "ping"
	TPong    = "pong"
	TBye     = "bye"
)

const Version = 1

type Frame struct {
	V    int             `json:"v"`
	T    string          `json:"t"`
	TS   int64           `json:"ts,omitempty"`
	ID   string          `json:"id,omitempty"`
	Seq  int64           `json:"seq,omitempty"`
	Body json.RawMessage `json:"body,omitempty"`
}

func Parse(raw []byte) (Frame, error) {
	var f Frame
	if err := json.Unmarshal(raw, &f); err != nil {
		return Frame{}, fmt.Errorf("bad json: %w", err)
	}
	if f.T == "" {
		return Frame{}, fmt.Errorf("missing frame type")
	}
	if f.V != Version {
		return Frame{}, fmt.Errorf("unsupported version %d", f.V)
	}
	return f, nil
}

func MarshalFrame(f Frame) ([]byte, error) {
	if f.V == 0 {
		f.V = Version
	}
	return json.Marshal(f)
}

type Hello struct {
	UIN      int64    `json:"uin"`
	Nickname string   `json:"nickname"`
	Protocol string   `json:"protocol"`
	// PID is the process the injected module lives in; the panel uses it to mark
	// exactly one process as injected, instead of guessing from the pipe name.
	PID      uint32   `json:"pid"`
	Features []string `json:"features,omitempty"`
}

type Bye struct {
	Reason string `json:"reason"`
}

type Ack struct {
	OK     bool            `json:"ok"`
	Code   int             `json:"code,omitempty"`
	Reason string          `json:"reason,omitempty"`
	Data   json.RawMessage `json:"data,omitempty"`
}
