// Package qq — file-backed RPC into QQ's own JavaScript.
//
package qq

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"obrt/internal/obs"
	"obrt/internal/session"
)

// RPCDir holds the job files this channel answers with; paths.go resolves it at
// startup. It is created before use, because a missing directory stops the
// bridge installer and therefore every action.

// RoundTripper performs one complete request/response exchange on the hook pipe.
//
type RoundTripper interface {
	RoundTrip(frame []byte) ([]byte, error)
}

// RPC runs JavaScript inside a live QQ process.
type RPC struct {
	rt  RoundTripper
	pid uint32
	seq int64
	// guard carries the explicit authorization for pipe access and njs.
	guard *HookGuardConfig
	// log receives an audit line for every authorized njs dispatch.
	log *obs.Logger
}

// RPCResult is what a snippet reports back.
type RPCResult struct {
	OK    bool            `json:"ok"`
	Value json.RawMessage `json:"value"`
	Err   string          `json:"err"`
}

// ConnectRPC attaches to the hook pipe of a running QQ process.
func ConnectRPC(pid uint32) (*RPC, error) {
	if err := EnsurePaths(); err != nil {
		return nil, err
	}
	pipeName := fmt.Sprintf("%s.%d", DefaultPipeName, pid)
	guard := currentHookGuard()
	if err := guard.AuthorizePipe(pipeName); err != nil {
		return nil, err
	}
	conn, err := DialTrustedPipe(pipeName, 1<<20)
	if err != nil {
		return nil, err
	}
	if _, err := conn.ReadFrame(); err != nil {
		conn.Close()
		return nil, fmt.Errorf("hello: %w", err)
	}
	return &RPC{rt: connRT{conn}, pid: pid, guard: guard}, nil
}

// connRT adapts a plain connection to RoundTripper.
type connRT struct{ conn session.Conn }

func (c connRT) RoundTrip(frame []byte) ([]byte, error) {
	if err := c.conn.WriteFrame(frame); err != nil {
		return nil, err
	}
	return c.conn.ReadFrame()
}

// ConnRoundTripper exposes the request/response pair of a connection the caller
// owns, so a tool can talk both the capture protocol and the RPC on one pipe.
func ConnRoundTripper(conn session.Conn) RoundTripper { return connRT{conn} }

// NewRPCFromRoundTripper shares a pipe the caller is already using.
func NewRPCFromRoundTripper(rt RoundTripper, pid uint32) *RPC {
	_ = EnsurePaths()
	return &RPC{rt: rt, pid: pid, guard: currentHookGuard()}
}

// NewRPCFromConn wraps a connection the caller already owns.
//
func NewRPCFromConn(conn session.Conn, pid uint32) *RPC {
	return &RPC{rt: connRT{conn}, pid: pid, guard: currentHookGuard()}
}

// Close detaches. A shared RoundTripper is owned by its caller, so this only
// drops the adapter for a connection this type opened itself.
func (r *RPC) Close() error {
	if c, ok := r.rt.(connRT); ok {
		return c.conn.Close()
	}
	return nil
}

// PID reports the client this channel is attached to.
func (r *RPC) PID() uint32 { return r.pid }

// SendRaw queues one snippet and returns as soon as the hook acknowledges it.
//
// The frame carries the script unwrapped: the async wrapper never writes its
// result file on this client (no microtask checkpoint inside run_script), so
// waiting for a result would only time out while the queue itself is fine.
func (r *RPC) SendRaw(code string) error {
	if err := r.guard.AuthorizeNJS(); err != nil {
		r.auditNJSDenied("njs", err)
		return err
	}
	r.seq++
	id := fmt.Sprintf("%d-%d", time.Now().UnixNano(), r.seq)
	r.auditNJS("njs", id, len(code))
	frame, err := json.Marshal(map[string]any{
		"v": 1, "t": "command", "id": "e" + id,
		"body": map[string]any{"op": "njs", "hex": hex.EncodeToString([]byte(code))},
	})
	if err != nil {
		return err
	}
	ack, err := r.rt.RoundTrip(frame)
	if err != nil {
		return err
	}
	if rej := queueRejection(ack); rej != "" {
		return fmt.Errorf("queue rejected: %s", rej)
	}
	return nil
}

// EvalQueued runs a snippet through the DLL's own queue and waits for its
// result file.
func (r *RPC) EvalQueued(body string, timeout time.Duration) (json.RawMessage, error) {
	if err := r.guard.AuthorizeNJS(); err != nil {
		r.auditNJSDenied("eval", err)
		return nil, err
	}
	r.seq++
	id := fmt.Sprintf("%d-%d", time.Now().UnixNano(), r.seq)
	r.auditNJS("eval", id, len(body))
	// Synchronous wrapper on purpose. napi_run_script runs the source without a
	// microtask checkpoint, so an async IIFE returns a Promise and everything
	// after the first await never runs -- including the result write below. That
	// made every queued install time out and look like a rejected run.
	src := "(function(){" +
		"var __id=" + jsQuote(id) + ";" +
		"var __fs=process.mainModule.require('fs');" +
		"var __o={ok:false};" +
		"try{var __v=(function(){" + body + "})();" +
		"__o.value=(typeof __v==='string')?__v:JSON.stringify(__v===undefined?null:__v);" +
		"__o.ok=true;}" +
		"catch(e){__o.err=String(e).slice(0,400);}" +
		"try{__fs.writeFileSync(\\'" + strings.ReplaceAll(RPCDir, `\`, `\\`) + "/\\'+__id+\\'.json\\'," +
		"JSON.stringify(__o));}catch(e){}" +
		"})();"
	frame, err := json.Marshal(map[string]any{
		"v": 1, "t": "command", "id": "e" + id,
		"body": map[string]any{"op": "njs", "hex": hex.EncodeToString([]byte(src))},
	})
	if err != nil {
		return nil, err
	}
	ack, err := r.rt.RoundTrip(frame)
	if err != nil {
		return nil, err
	}
	// The hook answers ok:false when it cannot queue at all (buffer missing,
	// malformed frame, slot busy). Reporting that beats a silent timeout.
	if rej := queueRejection(ack); rej != "" {
		return nil, fmt.Errorf("queue rejected: %s", rej)
	}
	res, err := r.Wait(id, timeout)
	if err != nil {
		return nil, err
	}
	if !res.OK {
		return nil, fmt.Errorf("js: %s", res.Err)
	}
	return res.Value, nil
}

// queueRejection extracts a refusal from a queue ack frame; empty means accepted.
func queueRejection(ack []byte) string {
	var env struct {
		Body struct {
			OK     *bool  `json:"ok"`
			Code   int    `json:"code"`
			Reason string `json:"reason"`
		} `json:"body"`
	}
	if err := json.Unmarshal(ack, &env); err != nil {
		return ""
	}
	if env.Body.OK == nil || *env.Body.OK {
		return ""
	}
	return fmt.Sprintf("%d %s", env.Body.Code, env.Body.Reason)
}

// Late results: a queued snippet may run long after the caller timed out (a
// cold client drains the queue only at login). The files stay on disk, so the
// next caller recognises them instead of re-queueing.
var lateMu sync.Mutex
var lateIDs = map[string]time.Time{}

func rememberLate(id string) {
	lateMu.Lock()
	defer lateMu.Unlock()
	lateIDs[id] = time.Now()
	if len(lateIDs) > 64 {
		lateIDs = map[string]time.Time{}
	}
}

// lateArrived reports whether a result file for a previously timed-out job has
// appeared meanwhile.
func lateArrived(id string) bool {
	lateMu.Lock()
	defer lateMu.Unlock()
	_, ok := lateIDs[id]
	return ok
}
//
// A snippet only runs on QQ's next napi call, so an idle client can take a
// moment; the poll interval is short because the cost is one pipe round trip.
func (r *RPC) Wait(id string, timeout time.Duration) (*RPCResult, error) {
	path := filepath.Join(RPCDir, id+".json")
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(path); err == nil && len(b) > 0 {
			os.Remove(path)
			var res RPCResult
			if err := json.Unmarshal(b, &res); err != nil {
				return nil, fmt.Errorf("result not JSON: %w", err)
			}
			return &res, nil
		}
		time.Sleep(40 * time.Millisecond)
	}
	return nil, fmt.Errorf("timeout waiting for %s", id)
}

// Eval runs a snippet through the DLL queue and waits for its value.
//
// Only bootstrap work uses this path now; everything else goes through the
// bridge, which answers in one loopback exchange.
func (r *RPC) Eval(body string, timeout time.Duration) (json.RawMessage, error) {
	return r.EvalQueued(body, timeout)
}

// jsQuote renders a Go string as a JS single-quoted literal.
func jsQuote(s string) string {
	var b strings.Builder
	b.WriteByte('\'')
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '\\', '\'':
			b.WriteByte('\\')
			b.WriteByte(c)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('\'')
	return b.String()
}
