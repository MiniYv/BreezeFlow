package nativehook

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"obrt/internal/obs"
)

// LoginState reflects the latest account state reported by the native hook.
type LoginState struct {
	LoggedIn bool
	UIN      int64
}

// Packet is an inbound QQ SSO packet pushed over the recv channel.
type Packet struct {
	Seq    uint32
	Error  int32
	Cmd    string
	UIN    int64
	Body   []byte
	Source string // "" for MSF recv, "client-message" for receipt
}

// SendReply is the response to a SendPacket request.
type SendReply struct {
	RequestID uint32
	Error     int32
	Message   string
	Body      []byte
}

// ClientOptions configures a dual-channel QHP1 native hook client.
type ClientOptions struct {
	PID          uint32
	RuntimeDir   string
	AckTimeout   time.Duration
	ReplyTimeout time.Duration
	Log          *obs.Logger
	// Dial overrides platform pipe/socket dialing (used in tests).
	Dial func(ctx context.Context, pid uint32, channel, runtimeDir string) (io.ReadWriteCloser, error)
}

type ackResult struct {
	wantReply bool
	err       error
}

type replyResult struct {
	reply SendReply
	err   error
}

// Client manages the control and recv channels to one hooked QQ process.
type Client struct {
	pid          uint32
	runtimeDir   string
	ackTimeout   time.Duration
	replyTimeout time.Duration
	log          *obs.Logger
	dialFn       func(ctx context.Context, pid uint32, channel, runtimeDir string) (io.ReadWriteCloser, error)

	mu            sync.Mutex
	controlConn   io.ReadWriteCloser
	recvConn      io.ReadWriteCloser
	writeMu       sync.Mutex
	closed        bool
	nextReqID     atomic.Uint32
	pendingAcks   map[uint32]chan ackResult
	pendingReply  map[uint32]chan replyResult
	login         LoginState
	onPacket      func(Packet)
	onLogin       func(LoginState)
	onDisconnect  func(error)
	controlHello  chan error
	recvHello     chan error
	controlDone   chan struct{}
	recvDone      chan struct{}
}

// NewClient constructs a client for the given QQ PID. Call Connect to open pipes.
func NewClient(opts ClientOptions) *Client {
	if opts.AckTimeout <= 0 {
		opts.AckTimeout = 5 * time.Second
	}
	if opts.ReplyTimeout <= 0 {
		opts.ReplyTimeout = 30 * time.Second
	}
	dialFn := opts.Dial
	if dialFn == nil {
		dialFn = dialChannel
	}
	log := opts.Log
	if log != nil {
		log = log.Scope("nativehook").With("pid", fmt.Sprintf("%d", opts.PID))
	}
	return &Client{
		pid:          opts.PID,
		runtimeDir:   opts.RuntimeDir,
		ackTimeout:   opts.AckTimeout,
		replyTimeout: opts.ReplyTimeout,
		log:          log,
		dialFn:       dialFn,
		pendingAcks:  make(map[uint32]chan ackResult),
		pendingReply: make(map[uint32]chan replyResult),
	}
}

// PID returns the target QQ process ID.
func (c *Client) PID() uint32 { return c.pid }

// SetHandlers registers callbacks for inbound packets, login state transitions,
// and unexpected disconnects.
func (c *Client) SetHandlers(onPacket func(Packet), onLogin func(LoginState), onDisconnect func(error)) {
	c.mu.Lock()
	c.onPacket = onPacket
	c.onLogin = onLogin
	c.onDisconnect = onDisconnect
	c.mu.Unlock()
}

// LoginState returns the last reported login state.
func (c *Client) LoginState() LoginState {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.login
}

// Connected reports whether the control channel is open and not closed.
func (c *Client) Connected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.closed && c.controlConn != nil
}

// Connect opens both control and recv channels and waits for their QHP1 hello frames.
func (c *Client) Connect(ctx context.Context) error {
	ctrlConn, err := c.dialFn(ctx, c.pid, "control", c.runtimeDir)
	if err != nil {
		return fmt.Errorf("nativehook: dial control pid=%d: %w", c.pid, err)
	}
	recvConn, err := c.dialFn(ctx, c.pid, "recv", c.runtimeDir)
	if err != nil {
		_ = ctrlConn.Close()
		return fmt.Errorf("nativehook: dial recv pid=%d: %w", c.pid, err)
	}

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		_ = ctrlConn.Close()
		_ = recvConn.Close()
		return errors.New("nativehook: client closed")
	}
	c.controlConn = ctrlConn
	c.recvConn = recvConn
	c.controlHello = make(chan error, 1)
	c.recvHello = make(chan error, 1)
	c.controlDone = make(chan struct{})
	c.recvDone = make(chan struct{})
	ctrlHello := c.controlHello
	recvHello := c.recvHello
	c.mu.Unlock()

	go c.readLoop(ctrlConn, false, ctrlHello, c.controlDone)
	go c.readLoop(recvConn, true, recvHello, c.recvDone)

	helloTimeout := c.ackTimeout
	if helloTimeout < 5*time.Second {
		helloTimeout = 5 * time.Second
	}
	waitCtx, cancel := context.WithTimeout(ctx, helloTimeout)
	defer cancel()

	for i := 0; i < 2; i++ {
		if i == 0 {
			select {
			case err := <-ctrlHello:
				if err != nil {
					_ = c.Close()
					return fmt.Errorf("nativehook: control hello: %w", err)
				}
			case <-waitCtx.Done():
				_ = c.Close()
				return fmt.Errorf("nativehook: control hello timeout: %w", waitCtx.Err())
			}
		} else {
			select {
			case err := <-recvHello:
				if err != nil {
					_ = c.Close()
					return fmt.Errorf("nativehook: recv hello: %w", err)
				}
			case <-waitCtx.Done():
				_ = c.Close()
				return fmt.Errorf("nativehook: recv hello timeout: %w", waitCtx.Err())
			}
		}
	}
	if c.log != nil {
		st := c.LoginState()
		c.log.Infof("connected control+recv loggedIn=%v uin=%d", st.LoggedIn, st.UIN)
	}
	return nil
}

// SendPacket sends one QQ SSO command and waits for ack + reply.
func (c *Client) SendPacket(ctx context.Context, cmd string, body []byte) (SendReply, error) {
	if strings.TrimSpace(cmd) == "" {
		return SendReply{}, errors.New("nativehook: empty service cmd")
	}
	reqID := c.nextReqID.Add(1)
	if reqID == 0 {
		reqID = c.nextReqID.Add(1)
	}
	raw, err := EncodeFrame(Frame{
		Op:        OpSendRequest,
		RequestID: reqID,
		Flags:     FlagWantReply,
		Cmd:       cmd,
		Body:      body,
	})
	if err != nil {
		return SendReply{}, err
	}

	ackCh := make(chan ackResult, 1)
	replyCh := make(chan replyResult, 1)

	c.mu.Lock()
	if c.closed || c.controlConn == nil {
		c.mu.Unlock()
		return SendReply{}, errors.New("nativehook: not connected")
	}
	conn := c.controlConn
	c.pendingAcks[reqID] = ackCh
	c.pendingReply[reqID] = replyCh
	c.mu.Unlock()

	cleanup := func() {
		c.mu.Lock()
		delete(c.pendingAcks, reqID)
		delete(c.pendingReply, reqID)
		c.mu.Unlock()
	}

	c.writeMu.Lock()
	_, werr := conn.Write(raw)
	c.writeMu.Unlock()
	if werr != nil {
		cleanup()
		return SendReply{}, fmt.Errorf("nativehook: write %s: %w", cmd, werr)
	}

	ackTimer := time.NewTimer(c.ackTimeout)
	defer ackTimer.Stop()
	select {
	case res := <-ackCh:
		if res.err != nil {
			cleanup()
			return SendReply{}, res.err
		}
	case <-ackTimer.C:
		cleanup()
		return SendReply{}, fmt.Errorf("nativehook: send ack timeout for %s (req=%d)", cmd, reqID)
	case <-ctx.Done():
		cleanup()
		return SendReply{}, ctx.Err()
	}

	replyTimer := time.NewTimer(c.replyTimeout)
	defer replyTimer.Stop()
	select {
	case res := <-replyCh:
		cleanup()
		if res.err != nil {
			return SendReply{}, res.err
		}
		return res.reply, nil
	case <-replyTimer.C:
		cleanup()
		return SendReply{}, fmt.Errorf("nativehook: send reply timeout for %s (req=%d)", cmd, reqID)
	case <-ctx.Done():
		cleanup()
		return SendReply{}, ctx.Err()
	}
}

// ReconcileLoginIdentity sends an identity hint frame to help the native hook
// reconcile a logged-in account observed externally.
func (c *Client) ReconcileLoginIdentity(ctx context.Context, uin int64) error {
	if uin <= 0 {
		return fmt.Errorf("nativehook: invalid uin %d", uin)
	}
	reqID := c.nextReqID.Add(1)
	if reqID == 0 {
		reqID = c.nextReqID.Add(1)
	}
	raw, err := EncodeFrame(Frame{
		Op:        OpLoginIdentityHint,
		RequestID: reqID,
		Value0:    uint64(uin),
	})
	if err != nil {
		return err
	}
	ackCh := make(chan ackResult, 1)
	c.mu.Lock()
	if c.closed || c.controlConn == nil {
		c.mu.Unlock()
		return errors.New("nativehook: not connected")
	}
	conn := c.controlConn
	c.pendingAcks[reqID] = ackCh
	c.mu.Unlock()

	defer func() {
		c.mu.Lock()
		delete(c.pendingAcks, reqID)
		c.mu.Unlock()
	}()

	c.writeMu.Lock()
	_, werr := conn.Write(raw)
	c.writeMu.Unlock()
	if werr != nil {
		return werr
	}
	timer := time.NewTimer(c.ackTimeout)
	defer timer.Stop()
	select {
	case res := <-ackCh:
		return res.err
	case <-timer.C:
		return fmt.Errorf("nativehook: login identity hint timeout (req=%d)", reqID)
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Close shuts down both channels and fails all in-flight requests.
func (c *Client) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	ctrl := c.controlConn
	recv := c.recvConn
	c.controlConn = nil
	c.recvConn = nil
	acks := c.pendingAcks
	replies := c.pendingReply
	c.pendingAcks = make(map[uint32]chan ackResult)
	c.pendingReply = make(map[uint32]chan replyResult)
	c.mu.Unlock()

	errClosed := errors.New("nativehook: connection closed")
	for _, ch := range acks {
		select {
		case ch <- ackResult{err: errClosed}:
		default:
		}
	}
	for _, ch := range replies {
		select {
		case ch <- replyResult{err: errClosed}:
		default:
		}
	}
	if ctrl != nil {
		_ = ctrl.Close()
	}
	if recv != nil {
		_ = recv.Close()
	}
	return nil
}

func (c *Client) readLoop(conn io.ReadWriteCloser, isRecv bool, helloCh chan error, doneCh chan struct{}) {
	defer close(doneCh)
	helloSent := false
	finishHello := func(err error) {
		if helloSent {
			return
		}
		helloSent = true
		select {
		case helloCh <- err:
		default:
		}
	}

	for {
		f, err := ReadFrame(conn)
		if err != nil {
			finishHello(err)
			c.handleDisconnect(err)
			return
		}
		if !helloSent && f.Op == OpHello {
			finishHello(nil)
			continue
		}
		c.dispatchFrame(f, isRecv)
	}
}

func (c *Client) dispatchFrame(f Frame, isRecv bool) {
	switch f.Op {
	case OpHello:
		// Already acknowledged on connect.
	case OpLoginState:
		uin := int64(f.Value0)
		if uin == 0 && f.Msg != "" {
			if parsed, err := strconv.ParseInt(strings.TrimSpace(f.Msg), 10, 64); err == nil {
				uin = parsed
			}
		}
		st := LoginState{
			LoggedIn: (f.Flags & FlagLoggedIn) != 0,
			UIN:      uin,
		}
		c.mu.Lock()
		changed := c.login != st
		c.login = st
		cb := c.onLogin
		c.mu.Unlock()
		if changed && cb != nil {
			cb(st)
		}
	case OpSendAck:
		c.mu.Lock()
		ch, ok := c.pendingAcks[f.RequestID]
		if ok {
			delete(c.pendingAcks, f.RequestID)
		}
		c.mu.Unlock()
		if ok {
			var err error
			if f.Status != 0 {
				msg := f.Msg
				if msg == "" {
					msg = fmt.Sprintf("send ack failed status=%d", f.Status)
				}
				err = fmt.Errorf("nativehook: %s (status=%d)", msg, f.Status)
			}
			select {
			case ch <- ackResult{wantReply: (f.Flags & FlagWantReply) != 0, err: err}:
			default:
			}
		}
	case OpSendReply:
		c.mu.Lock()
		ch, ok := c.pendingReply[f.RequestID]
		if ok {
			delete(c.pendingReply, f.RequestID)
		}
		c.mu.Unlock()
		if ok {
			select {
			case ch <- replyResult{reply: SendReply{
				RequestID: f.RequestID,
				Error:     f.Status,
				Message:   f.Msg,
				Body:      f.Body,
			}}:
			default:
			}
		}
	case OpError:
		err := fmt.Errorf("nativehook: peer error status=%d msg=%s", f.Status, f.Msg)
		c.mu.Lock()
		ackCh, hasAck := c.pendingAcks[f.RequestID]
		if hasAck {
			delete(c.pendingAcks, f.RequestID)
		}
		repCh, hasRep := c.pendingReply[f.RequestID]
		if hasRep {
			delete(c.pendingReply, f.RequestID)
		}
		c.mu.Unlock()
		if hasAck {
			select {
			case ackCh <- ackResult{err: err}:
			default:
			}
		}
		if hasRep {
			select {
			case repCh <- replyResult{err: err}:
			default:
			}
		}
	case OpRecvPacket, OpClientMessageReceipt:
		if !isRecv && f.Op == OpRecvPacket {
			// Accept on either pipe if peer multiplexes, though recv is primary.
		}
		uin := int64(f.Value0)
		if uin == 0 && f.Msg != "" {
			if parsed, err := strconv.ParseInt(strings.TrimSpace(f.Msg), 10, 64); err == nil {
				uin = parsed
			}
		}
		src := ""
		cmd := f.Cmd
		if f.Op == OpClientMessageReceipt {
			src = "client-message"
			if cmd == "" {
				cmd = "client_message_receipt"
			}
		}
		pkt := Packet{
			Seq:    f.RequestID,
			Error:  f.Status,
			Cmd:    cmd,
			UIN:    uin,
			Body:   f.Body,
			Source: src,
		}
		c.mu.Lock()
		cb := c.onPacket
		c.mu.Unlock()
		if cb != nil {
			cb(pkt)
		}
	}
}

func (c *Client) handleDisconnect(err error) {
	c.mu.Lock()
	alreadyClosed := c.closed
	cb := c.onDisconnect
	c.mu.Unlock()
	_ = c.Close()
	if !alreadyClosed && cb != nil {
		cb(err)
	}
}
