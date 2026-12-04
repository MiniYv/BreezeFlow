package protocol

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"obrt/internal/model"
	"obrt/internal/obs"
	"obrt/internal/protocol/wire"
)

var (
	ErrBadFrame = errors.New("protocol: bad frame")
	ErrFrameTooLarge = errors.New("protocol: frame too large")
	ErrFatalAfterBadFrames = errors.New("protocol: too many consecutive bad frames")
)

type Stats struct {
	Frames       int64 `json:"frames"`
	BadFrames    int64 `json:"badFrames"`
	Events       int64 `json:"events"`
	UnknownKinds int64 `json:"unknownKinds"`
	SkippedElems int64 `json:"skippedElems"`
}

type Decoder struct {
	next  func() ([]byte, error)
	log   *obs.Logger
	stats Stats

	consecutiveBad int
	hello          wire.Hello
	haveHello      bool
	ackHandler     func(AckResult)
	helloHandler   func(wire.Hello)
}

func NewDecoder(next func() ([]byte, error), log *obs.Logger) *Decoder {
	return &Decoder{next: next, log: log}
}

func (d *Decoder) Self() int64 {
	if !d.haveHello {
		return 0
	}
	return d.hello.UIN
}

func (d *Decoder) Hello() (wire.Hello, bool) { return d.hello, d.haveHello }

func (d *Decoder) SetAckHandler(fn func(AckResult)) { d.ackHandler = fn }

func (d *Decoder) SetHelloHandler(fn func(wire.Hello)) { d.helloHandler = fn }

func (d *Decoder) Stats() Stats { return d.stats }

func (d *Decoder) NextEvent() (model.Event, bool, error) {
	for {
		raw, err := d.next()
		if err != nil {
			return model.Event{}, false, err
		}
		ev, known, empty, err := d.handleFrame(raw)
		if err != nil {
			if errors.Is(err, ErrBadFrame) {
				d.consecutiveBad++
				d.stats.BadFrames++
				if d.log != nil {
					d.log.Warnf("bad frame dropped: %v", err)
				}
				if d.consecutiveBad >= wire.BadFrameLimit {
					return model.Event{}, false, ErrFatalAfterBadFrames
				}
				continue
			}
			return model.Event{}, false, err
		}
		if empty {
			continue
		}
		d.consecutiveBad = 0
		d.stats.Events++
		return ev, known, nil
	}
}

func (d *Decoder) handleFrame(raw []byte) (ev model.Event, known, empty bool, err error) {
	f, perr := wire.Parse(raw)
	if perr != nil {
		return model.Event{}, false, true, fmt.Errorf("%w: %v", ErrBadFrame, perr)
	}
	d.stats.Frames++
	switch f.T {
	case wire.THello:
		var h wire.Hello
		if e := json.Unmarshal(f.Body, &h); e != nil {
			return model.Event{}, false, true, fmt.Errorf("%w: hello body: %v", ErrBadFrame, e)
		}
		if h.UIN < 0 {
			return model.Event{}, false, true, fmt.Errorf("%w: hello uin negative", ErrBadFrame)
		}
		d.hello = h
		d.haveHello = true
		if d.log != nil {
			d.log.Infof("session hello uin=%d nickname=%q protocol=%q", h.UIN, h.Nickname, h.Protocol)
		}
		if d.helloHandler != nil {
			d.helloHandler(h)
		}
		return model.Event{}, false, true, nil
	case wire.TPing:
		return model.Event{}, false, true, nil
	case wire.TBye:
		var b wire.Bye
		_ = json.Unmarshal(f.Body, &b)
		if d.log != nil {
			d.log.Infof("session bye reason=%q", b.Reason)
		}
		return model.Event{}, false, true, io.EOF
	case wire.TEvent:
		ev, known, e := EventFromFrame(d.Self(), f)
		if e != nil {
			return model.Event{}, false, true, fmt.Errorf("%w: %v", ErrBadFrame, e)
		}
		if ev.SelfUIN == 0 && d.haveHello {
			ev.SelfUIN = d.hello.UIN
		}
		if !known {
			d.stats.UnknownKinds++
		}
		return ev, known, false, nil
	case wire.TAck:
		if d.ackHandler != nil {
			if ack, e := ParseAck(raw); e == nil {
				d.ackHandler(ack)
			} else if d.log != nil {
				d.log.Warnf("bad ack: %v", e)
			}
		}
		return model.Event{}, false, true, nil
	default:
		return model.Event{}, false, true, fmt.Errorf("%w: unexpected frame type %q", ErrBadFrame, f.T)
	}
}
