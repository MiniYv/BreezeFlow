package main

// ipc.go — the wire/1 pipe framing and the command dispatch loop.
//
// A frame is a 4-byte big-endian length prefix followed by UTF-8 JSON, the same
// framing session.Conn uses on the obrtd side. This file only does framing and
// dispatch over an io.ReadWriteCloser; how the pipe is opened is the shell's
// concern (it hands goq an already-connected handle via BootCtx).

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
)

const (
	// headerBytes is the length-prefix width. Framing owns the prefix, not the
	// semantics of the JSON inside.
	headerBytes = 4
	// maxFrameBytes bounds one JSON frame.
	maxFrameBytes = 1 << 20
)

var (
	// errBadLength means the declared length is below the minimum frame size.
	errBadLength = errors.New("goq: bad frame length")
	// errTooLarge means the frame exceeds maxFrameBytes.
	errTooLarge = errors.New("goq: frame too large")
)

// Frame types, matching the wire/1 contract.
const (
	tHello   = "hello"
	tCommand = "command"
	tAck     = "ack"
	tEvent   = "event"
)

// frame is the wire envelope every message rides in.
type frame struct {
	V    int             `json:"v"`
	T    string          `json:"t"`
	ID   string          `json:"id,omitempty"`
	Body json.RawMessage `json:"body,omitempty"`
}

// helloBody announces the protocol and the account on connect. UIN is the
// logged-in account (empty/0 before login); PID lets obrtd bind a pending
// connection once login.enc reveals the account.
type helloBody struct {
	Protocol string   `json:"protocol"`
	Features []string `json:"features"`
	UIN      string   `json:"uin,omitempty"`
	PID      uint32   `json:"pid,omitempty"`
}

// commandBody is what obrtd sends: Action names the atom, Params is its argument.
type commandBody struct {
	Action string          `json:"action"`
	Params json.RawMessage `json:"params,omitempty"`
}

// ackBody is the reply to a command.
type ackBody struct {
	OK   bool            `json:"ok"`
	Data json.RawMessage `json:"data,omitempty"`
	Err  string          `json:"err,omitempty"`
}

// frameConn reads and writes wire/1 frames over a stream.
type frameConn struct {
	rw io.ReadWriteCloser
	// wmu serializes writes: ack writes (from the dispatch loop) and event
	// writes (from the event pump goroutine) race once events flow, and two
	// interleaved length-prefix writes would corrupt the stream.
	wmu sync.Mutex
}

func newFrameConn(rw io.ReadWriteCloser) *frameConn { return &frameConn{rw: rw} }

// ReadFrame reads one length-prefixed frame.
func (c *frameConn) ReadFrame() ([]byte, error) {
	var head [headerBytes]byte
	if _, err := io.ReadFull(c.rw, head[:]); err != nil {
		return nil, err
	}
	n := int(binary.BigEndian.Uint32(head[:]))
	if n < 2 {
		return nil, fmt.Errorf("%w: declared length %d", errBadLength, n)
	}
	if n > maxFrameBytes {
		return nil, fmt.Errorf("%w: declared %d > limit %d", errTooLarge, n, maxFrameBytes)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(c.rw, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

// WriteFrame writes one length-prefixed frame.
func (c *frameConn) WriteFrame(b []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if len(b) == 0 {
		return errors.New("goq: empty frame")
	}
	if len(b) > maxFrameBytes {
		return fmt.Errorf("%w: %d > limit %d", errTooLarge, len(b), maxFrameBytes)
	}
	var head [headerBytes]byte
	binary.BigEndian.PutUint32(head[:], uint32(len(b)))
	if _, err := c.rw.Write(head[:]); err != nil {
		return err
	}
	_, err := c.rw.Write(b)
	return err
}

// Action executes one named atom. It receives the raw params and returns a
// JSON-serialisable result.
type Action func(params json.RawMessage) (any, error)

// writeFrame marshals v into a frame and writes it.
func (c *frameConn) writeJSON(t, id string, body any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	f := frame{V: 1, T: t, ID: id}
	if len(raw) > 0 {
		f.Body = raw
	}
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	return c.WriteFrame(b)
}

// serve runs the dispatch loop over one connection until it closes or errors.
// events is an optional channel of already-framed event JSON (built by the
// listener atoms); it is variadic so the existing two-argument call sites keep
// compiling until the boot wiring adds the channel.
func serve(rw io.ReadWriteCloser, actions map[string]Action, events ...<-chan []byte) error {
	c := newFrameConn(rw)
	uin, pid := currentHelloIdentity()
	if err := c.writeJSON(tHello, "", helloBody{
		Protocol: "wire/1",
		Features: []string{"goq"},
		UIN:      uin,
		PID:      pid,
	}); err != nil {
		diagLog(fmt.Sprintf("serve hello write err=%v", err))
		return err
	}
	// Event frames are pushed by the listener handlers on the pump goroutine and
	// must not interleave with ack writes from this loop; a dedicated writer
	// keeps them off the read path (WriteFrame's own lock serializes the two).
	var evCh <-chan []byte
	if len(events) > 0 {
		evCh = events[0]
	}
	var eventDone chan struct{}
	var eventWG sync.WaitGroup
	if evCh != nil {
		eventDone = make(chan struct{})
		eventWG.Add(1)
		go func() {
			defer eventWG.Done()
			for {
				select {
				case <-eventDone:
					return
				default:
				}
				select {
				case <-eventDone:
					return
				case ev, ok := <-evCh:
					if !ok {
						return
					}
					// After a reconnect the old writer must not consume events for
					// the dead connection: check the done signal once more before
					// writing, and let serve wait for this goroutine before return.
					select {
					case <-eventDone:
						return
					default:
					}
					if err := c.WriteFrame(ev); err != nil {
						return
					}
				}
			}
		}()
	}
	defer func() {
		if eventDone != nil {
			close(eventDone)
			eventWG.Wait()
		}
	}()
	diagLog("serve hello sent, entering read loop")
	for {
		raw, err := c.ReadFrame()
		if err != nil {
			diagLog(fmt.Sprintf("serve ReadFrame err=%v", err))
			return err
		}
		diagLog(fmt.Sprintf("serve frame len=%d", len(raw)))
		var f frame
		if err := json.Unmarshal(raw, &f); err != nil {
			continue
		}
		switch f.T {
		case tCommand:
			// Never block the read loop on one action; lockAction keeps
			// mutations and stateful families serialized per lane.
			go c.dispatch(&f, actions)
		case tEvent:
			// goq does not consume events from obrtd; ignore.
		default:
			// Unknown frame kinds are dropped rather than breaking the loop.
		}
	}
}

// dispatch handles one command and writes its ack.
func (c *frameConn) dispatch(f *frame, actions map[string]Action) {
	var cmd commandBody
	if err := json.Unmarshal(f.Body, &cmd); err != nil {
		_ = c.writeJSON(tAck, f.ID, ackBody{OK: false, Err: "bad command body"})
		return
	}
	diagLog("dispatch action=" + cmd.Action)
	fn := actions[cmd.Action]
	if fn == nil {
		_ = c.writeJSON(tAck, f.ID, ackBody{OK: false, Err: "unknown action: " + cmd.Action})
		return
	}
	// Wait for the action's lane, then run it. The wait is logged when long so
	// a slow family lane is visible without hiding fast-lane latency.
	w0 := time.Now()
	unlock := lockAction(cmd.Action)
	wait := time.Since(w0)
	if wait > 50*time.Millisecond {
		diagLog(fmt.Sprintf("dispatch lane wait action=%s wait=%dms", cmd.Action, wait.Milliseconds()))
	}
	t0 := time.Now()
	res, err := fn(cmd.Params)
	exec := time.Since(t0)
	unlock()
	diagLog(fmt.Sprintf("dispatch fn done action=%s err=%v cost=%dms wait=%dms",
		cmd.Action, err, exec.Milliseconds(), wait.Milliseconds()))
	if err != nil {
		_ = c.writeJSON(tAck, f.ID, ackBody{OK: false, Err: err.Error()})
		return
	}
	data, merr := json.Marshal(res)
	if merr != nil {
		_ = c.writeJSON(tAck, f.ID, ackBody{OK: false, Err: merr.Error()})
		return
	}
	if werr := c.writeJSON(tAck, f.ID, ackBody{OK: true, Data: data}); werr != nil {
		// An oversized result cannot be sent; answer with a small error ack so
		// the caller fails now instead of waiting for its command timeout.
		diagLog(fmt.Sprintf("dispatch ack write err action=%s err=%v", cmd.Action, werr))
		_ = c.writeJSON(tAck, f.ID, ackBody{OK: false, Err: "result write failed: " + werr.Error()})
		return
	}
	diagLog(fmt.Sprintf("dispatch ack written action=%s", cmd.Action))
}
