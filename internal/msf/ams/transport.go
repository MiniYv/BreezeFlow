package ams

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"obrt/internal/obs"
)

// Transport 运行时默认常量。
const (
	MaxPendingRPC            = 4096
	DefaultAuthTimeout       = 5 * time.Second
	DefaultAckTimeout        = 5 * time.Second
	DefaultReplyTimeout      = 30 * time.Second
	DefaultHeartbeatInterval = 15 * time.Second
	DefaultPingTimeout       = 5 * time.Second
	DefaultMaxMissedPongs    = 2
)

// TransportOptions 配置双通道 AMS1 客户端 Transport。
type TransportOptions struct {
	CtrlEndpoint      string
	RecvEndpoint      string
	PID               uint32
	GenHex            string
	AuthTokenHex      string
	Dialer            Dialer        // 默认按平台使用 DefaultDialer()
	Logger            *obs.Logger   // 可选日志记录器（允许为 nil）
	AuthTimeout       time.Duration // 默认 5s
	AckTimeout        time.Duration // 默认 5s
	ReplyTimeout      time.Duration // 默认 30s
	HeartbeatInterval time.Duration // 默认 15s
	PingTimeout       time.Duration // 默认 5s
	MaxMissedPongs    int           // 默认 2
	MaxPendingRPC     int           // 默认 4096
	DisableHeartbeat  bool          // 可选禁用心跳（用于确定性离线测试）

	OnChannelConnected func(ch Channel)
	OnStateUpdate      func(meta map[string]any)
	OnRecvPacket       func(frame Frame)
	OnQueueOverflow    func(meta map[string]any)
	OnChannelClosed    func(ch Channel, reason string)
}

// AuthResult 为 ctrl 通道 AUTH_OK 握手返回的远端初始状态。
type AuthResult struct {
	State   string
	MsfKind string // "unknown" | "legacy" | "core"
	Ready   bool
	UIN     uint64
	Meta    map[string]any
}

// SendSSOOptions 配置单次 SendSSO 调用行为。
type SendSSOOptions struct {
	Meta         map[string]any
	NoReply      bool          // true 时设置 FlagNoReply，收到 SEND_ACK 即结算
	AckTimeout   time.Duration // <=0 使用 Transport 默认 5s
	ReplyTimeout time.Duration // <=0 使用 Transport 默认 30s
}

// SSOResponse 为 SendSSO 正常返回结果。
type SSOResponse struct {
	Seq  uint64
	Cmd  string
	Body []byte
	Meta map[string]any
}

// DetachResult 为 Detach 控制 RPC 返回结果。
type DetachResult struct {
	OK           bool
	ActiveRefs   int64
	RetryAfterMs int64
	Meta         map[string]any
}

type chanConn struct {
	conn    net.Conn
	writeMu sync.Mutex
}

func (c *chanConn) send(raw []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	for len(raw) > 0 {
		n, err := c.conn.Write(raw)
		if err != nil {
			return err
		}
		raw = raw[n:]
	}
	return nil
}

func (c *chanConn) close() {
	if c != nil && c.conn != nil {
		_ = c.conn.Close()
	}
}

type ssoOutcome struct {
	resp *SSOResponse
	err  error
}

type pendingSSO struct {
	requestID    uint64
	cmd          string
	expectReply  bool
	seq          uint64
	hasSeq       bool
	ackTimer     *time.Timer
	replyTimer   *time.Timer
	replyTimeout time.Duration
	done         chan ssoOutcome
	settled      bool
}

type frameOutcome struct {
	frame Frame
	err   error
}

type pendingFrameWaiter struct {
	requestID uint64
	timer     *time.Timer
	done      chan frameOutcome
	settled   bool
}

// Transport 实现 AMS1 双通道（ctrl + recv）认证客户端、两段超时 SSO RPC、独立心跳与确定性断连结算。
type Transport struct {
	opts              TransportOptions
	dialer            Dialer
	log               *obs.Logger
	authTimeout       time.Duration
	ackTimeout        time.Duration
	replyTimeout      time.Duration
	heartbeatInterval time.Duration
	pingTimeout       time.Duration
	maxMissedPongs    int
	maxPendingRPC     int

	mu              sync.Mutex
	key             [AuthTokenBytes]byte
	ctrl            *chanConn
	recv            *chanConn
	ctrlAuthed      bool
	recvAuthed      bool
	connecting      bool
	active          bool
	closed          bool
	stopCh          chan struct{}
	nextReqID       atomic.Uint64
	pendingSSO      map[uint64]*pendingSSO
	pendingByCmdSeq map[string]uint64
	pendingCtrl     map[uint64]*pendingFrameWaiter
	pendingPing     map[uint64]*pendingFrameWaiter
	missedPongs     map[Channel]int
}

// NewTransport 校验配置并创建双通道 AMS1 客户端实例。
func NewTransport(opts TransportOptions) (*Transport, error) {
	if opts.CtrlEndpoint == "" || opts.RecvEndpoint == "" {
		return nil, fmt.Errorf("ams: ctrl 与 recv 端点均不能为空")
	}
	if opts.PID == 0 {
		return nil, fmt.Errorf("ams: 非法 pid: 0")
	}
	if !IsValidGenHex(opts.GenHex) {
		return nil, fmt.Errorf("ams: 非法 gen: %q", opts.GenHex)
	}
	key, err := DecodeHex32(opts.AuthTokenHex)
	if err != nil {
		return nil, fmt.Errorf("ams: auth_token_hex 无效: %w", err)
	}
	dialer := opts.Dialer
	if dialer == nil {
		dialer = DefaultDialer()
	}
	authTimeout := opts.AuthTimeout
	if authTimeout <= 0 {
		authTimeout = DefaultAuthTimeout
	}
	ackTimeout := opts.AckTimeout
	if ackTimeout <= 0 {
		ackTimeout = DefaultAckTimeout
	}
	replyTimeout := opts.ReplyTimeout
	if replyTimeout <= 0 {
		replyTimeout = DefaultReplyTimeout
	}
	hbInterval := opts.HeartbeatInterval
	if hbInterval <= 0 {
		hbInterval = DefaultHeartbeatInterval
	}
	pingTimeout := opts.PingTimeout
	if pingTimeout <= 0 {
		pingTimeout = DefaultPingTimeout
	}
	maxMissed := opts.MaxMissedPongs
	if maxMissed <= 0 {
		maxMissed = DefaultMaxMissedPongs
	}
	maxPending := opts.MaxPendingRPC
	if maxPending <= 0 {
		maxPending = MaxPendingRPC
	}
	return &Transport{
		opts:              opts,
		dialer:            dialer,
		log:               opts.Logger,
		authTimeout:       authTimeout,
		ackTimeout:        ackTimeout,
		replyTimeout:      replyTimeout,
		heartbeatInterval: hbInterval,
		pingTimeout:       pingTimeout,
		maxMissedPongs:    maxMissed,
		maxPendingRPC:     maxPending,
		key:               key,
		pendingSSO:        make(map[uint64]*pendingSSO),
		pendingByCmdSeq:   make(map[string]uint64),
		pendingCtrl:       make(map[uint64]*pendingFrameWaiter),
		pendingPing:       make(map[uint64]*pendingFrameWaiter),
		missedPongs:       map[Channel]int{ChannelCtrl: 0, ChannelRecv: 0},
	}, nil
}

// IsConnected 返回双通道是否均已完成双向认证且未关闭。
func (t *Transport) IsConnected() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.ctrlAuthed && t.recvAuthed && !t.closed
}

// PendingCount 返回当前在途未决的用户 RPC 总数（pendingSSO + pendingCtrl）。
func (t *Transport) PendingCount() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.pendingSSO) + len(t.pendingCtrl)
}

// Connect 按严格顺序先连接并认证 ctrl 通道，再连接并认证 recv 通道；任一失败立即关闭双通道。
func (t *Transport) Connect(ctx context.Context) (*AuthResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return nil, newProtocolError(ErrCodeSendFailed, "ERR_CLOSED", "AMS1 Transport 已关闭")
	}
	if t.active || t.connecting {
		t.mu.Unlock()
		return nil, fmt.Errorf("ams: Transport 正在连接或已处于连接状态")
	}
	t.connecting = true
	keyCopy := t.key
	t.mu.Unlock()
	defer clear(keyCopy[:])

	ctrlCC, ctrlDec, ctrlRes, ctrlDrained, err := t.connectOne(ctx, ChannelCtrl, t.opts.CtrlEndpoint, keyCopy)
	if err != nil {
		t.Close()
		return nil, err
	}

	recvCC, recvDec, _, recvDrained, err := t.connectOne(ctx, ChannelRecv, t.opts.RecvEndpoint, keyCopy)
	if err != nil {
		ctrlCC.close()
		t.Close()
		return nil, err
	}

	t.mu.Lock()
	if t.closed {
		t.connecting = false
		t.mu.Unlock()
		ctrlCC.close()
		recvCC.close()
		return nil, newProtocolError(ErrCodeSendFailed, "ERR_CLOSED", "AMS1 Transport 在握手完成前已关闭")
	}
	t.ctrl = ctrlCC
	t.recv = recvCC
	t.ctrlAuthed = true
	t.recvAuthed = true
	t.connecting = false
	t.active = true
	t.stopCh = make(chan struct{})
	stopCh := t.stopCh
	t.mu.Unlock()

	// 先按严格线序派发随 AUTH_OK 粘包到达并由 Drain() 解出的帧，再启动后台读循环
	for _, f := range ctrlDrained {
		t.dispatchFrame(ChannelCtrl, f)
	}
	for _, f := range recvDrained {
		t.dispatchFrame(ChannelRecv, f)
	}

	t.mu.Lock()
	alreadyClosed := t.closed
	t.mu.Unlock()
	if alreadyClosed {
		return ctrlRes, nil
	}

	go t.readLoop(ChannelCtrl, ctrlCC, ctrlDec)
	go t.readLoop(ChannelRecv, recvCC, recvDec)
	if !t.opts.DisableHeartbeat {
		go t.heartbeatLoop(ChannelCtrl, stopCh)
		go t.heartbeatLoop(ChannelRecv, stopCh)
	}
	return ctrlRes, nil
}

func (t *Transport) connectOne(
	ctx context.Context,
	ch Channel,
	endpoint string,
	key [AuthTokenBytes]byte,
) (*chanConn, *FrameDecoder, *AuthResult, []Frame, error) {
	authCtx, cancel := context.WithTimeout(ctx, t.authTimeout)
	defer cancel()

	conn, err := t.dialer.DialContext(authCtx, endpoint)
	if err != nil {
		if errors.Is(authCtx.Err(), context.DeadlineExceeded) {
			return nil, nil, nil, nil, newProtocolError(ErrCodeAuthTimeout, "ERR_AUTH_TIMEOUT", fmt.Sprintf("%s 建连超时", ch))
		}
		return nil, nil, nil, nil, err
	}
	if t.opts.OnChannelConnected != nil {
		t.opts.OnChannelConnected(ch)
	}

	if dl, ok := authCtx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	watchDone := make(chan struct{})
	watchExited := make(chan struct{})
	var stopWatchOnce sync.Once
	stopWatch := func() {
		stopWatchOnce.Do(func() {
			close(watchDone)
			<-watchExited
		})
	}
	go func() {
		defer close(watchExited)
		select {
		case <-authCtx.Done():
			_ = conn.SetDeadline(time.Now().Add(-time.Second))
		case <-watchDone:
		}
	}()
	defer stopWatch()

	cc := &chanConn{conn: conn}
	dec := NewChannelFrameDecoder(RoleClient, ch)
	readBuf := make([]byte, 4096)

	readOnePreauthFrame := func() (Frame, error) {
		for {
			if dec.Buffered() > 0 {
				frames, derr := dec.Drain()
				if derr != nil {
					return Frame{}, derr
				}
				if len(frames) > 0 {
					return frames[0], nil
				}
			}
			n, rerr := conn.Read(readBuf)
			if n > 0 {
				frames, derr := dec.Push(readBuf[:n])
				if derr != nil {
					return Frame{}, derr
				}
				if len(frames) > 0 {
					return frames[0], nil
				}
			}
			if rerr != nil {
				if ne, ok := rerr.(net.Error); ok && ne.Timeout() {
					return Frame{}, newProtocolError(ErrCodeAuthTimeout, "ERR_AUTH_TIMEOUT", fmt.Sprintf("%s 握手超时", ch))
				}
				if errors.Is(authCtx.Err(), context.DeadlineExceeded) {
					return Frame{}, newProtocolError(ErrCodeAuthTimeout, "ERR_AUTH_TIMEOUT", fmt.Sprintf("%s 握手超时", ch))
				}
				if errors.Is(authCtx.Err(), context.Canceled) {
					return Frame{}, ctx.Err()
				}
				return Frame{}, newProtocolError(ErrCodeAuthFailed, "ERR_AUTH_FAILED", fmt.Sprintf("%s 在认证完成前断开: %v", ch, rerr))
			}
		}
	}

	// Stage 1: 接收并校验 HELLO
	hello, err := readOnePreauthFrame()
	if err != nil {
		cc.close()
		return nil, nil, nil, nil, err
	}
	if hello.Op != OpHello {
		cc.close()
		return nil, nil, nil, nil, newProtocolError(ErrCodeProtocol, "ERR_PROTOCOL", fmt.Sprintf("期望 HELLO 帧，实际 0x%04x", hello.Op))
	}
	protoVer, okVer := metaUint64(hello.Meta, "protocol_version")
	pidVal, okPid := metaUint64(hello.Meta, "pid")
	if !okVer || protoVer != uint64(ProtoVersion) ||
		!okPid || pidVal != uint64(t.opts.PID) ||
		metaString(hello.Meta, "gen") != t.opts.GenHex ||
		metaString(hello.Meta, "channel") != ch.String() {
		cc.close()
		return nil, nil, nil, nil, newProtocolError(ErrCodeProtocol, "ERR_PROTOCOL", "HELLO 上下文与本地配置不匹配")
	}
	serverNonceHex := metaString(hello.Meta, "server_nonce_hex")
	if !IsValidHex64(serverNonceHex) {
		cc.close()
		return nil, nil, nil, nil, newProtocolError(ErrCodeProtocol, "ERR_PROTOCOL", "HELLO 缺少合法 server_nonce_hex")
	}

	// Stage 2: 生成 clientNonce 与 97B 域分离 HMAC-SHA256，发送 AUTH_REQ（线上严禁传输明文 token）
	clientNonce, err := GenerateNonce32()
	if err != nil {
		cc.close()
		return nil, nil, nil, nil, err
	}
	clientNonceHex := hex.EncodeToString(clientNonce[:])
	clientMACHex, err := ComputeClientMACHex(key, t.opts.PID, t.opts.GenHex, ch, serverNonceHex, clientNonceHex)
	if err != nil {
		cc.close()
		return nil, nil, nil, nil, err
	}
	authReqBytes, err := EncodeFrame(Frame{
		Op: OpAuthReq,
		Meta: map[string]any{
			"client_nonce_hex": clientNonceHex,
			"channel":          ch.String(),
			"client_mac_hex":   clientMACHex,
		},
	})
	if err != nil {
		cc.close()
		return nil, nil, nil, nil, err
	}
	if err := cc.send(authReqBytes); err != nil {
		cc.close()
		return nil, nil, nil, nil, err
	}

	// Stage 3: 接收 AUTH_OK（或 ERROR），恒定时间校验 server_mac_hex
	authResp, err := readOnePreauthFrame()
	if err != nil {
		cc.close()
		return nil, nil, nil, nil, err
	}
	if authResp.Op == OpError {
		cc.close()
		return nil, nil, nil, nil, ErrorFromFrame(authResp, "ERR_AUTH_FAILED")
	}
	if authResp.Op != OpAuthOK {
		cc.close()
		return nil, nil, nil, nil, newProtocolError(ErrCodeProtocol, "ERR_PROTOCOL", fmt.Sprintf("期望 AUTH_OK 帧，实际 0x%04x", authResp.Op))
	}
	expectedServerMAC, err := ComputeServerMACHex(key, t.opts.PID, t.opts.GenHex, ch, serverNonceHex, clientNonceHex)
	if err != nil {
		cc.close()
		return nil, nil, nil, nil, err
	}
	if !VerifyMACHex(expectedServerMAC, metaString(authResp.Meta, "server_mac_hex")) {
		cc.close()
		return nil, nil, nil, nil, newProtocolError(ErrCodeAuthFailed, "ERR_AUTH_FAILED", "server_mac_hex 校验失败")
	}

	// 先同步停止超时监控协程并等待其退出，再清除握手期超时，彻底杜绝监控协程晚到毒化已认证连接
	stopWatch()
	_ = conn.SetDeadline(time.Time{})
	dec.SetAuthenticated(true)
	drained, err := dec.Drain()
	if err != nil {
		cc.close()
		return nil, nil, nil, nil, err
	}

	rawKind := metaString(authResp.Meta, "msf_kind")
	if rawKind != "legacy" && rawKind != "core" {
		rawKind = "unknown"
	}
	uinVal, _ := metaUint64(authResp.Meta, "uin")
	res := &AuthResult{
		State:   metaString(authResp.Meta, "state"),
		MsfKind: rawKind,
		Ready:   metaBool(authResp.Meta, "ready"),
		UIN:     uinVal,
		Meta:    authResp.Meta,
	}
	return cc, dec, res, drained, nil
}

func (t *Transport) readLoop(ch Channel, cc *chanConn, dec *FrameDecoder) {
	buf := make([]byte, 32*1024)
	for {
		n, rerr := cc.conn.Read(buf)
		if n > 0 {
			frames, derr := dec.Push(buf[:n])
			if derr != nil {
				cc.close()
				t.handleChannelClosed(ch, cc, derr.Error())
				return
			}
			for _, f := range frames {
				t.dispatchFrame(ch, f)
			}
		}
		if rerr != nil {
			reason := rerr.Error()
			if errors.Is(rerr, io.EOF) {
				reason = "eof"
			}
			t.handleChannelClosed(ch, cc, reason)
			return
		}
	}
}

func (t *Transport) dispatchFrame(ch Channel, f Frame) {
	switch f.Op {
	case OpPong:
		t.mu.Lock()
		t.missedPongs[ch] = 0
		w := t.pendingPing[f.RequestID]
		if w != nil {
			t.finishPingLocked(w, frameOutcome{frame: f})
		}
		t.mu.Unlock()
		return

	case OpPing:
		pongBytes, err := EncodeFrame(Frame{
			Op:        OpPong,
			Flags:     FlagIsResponse,
			RequestID: f.RequestID,
			Meta:      f.Meta,
		})
		if err != nil {
			return
		}
		t.mu.Lock()
		var cc *chanConn
		if ch == ChannelCtrl {
			cc = t.ctrl
		} else {
			cc = t.recv
		}
		t.mu.Unlock()
		if cc != nil {
			_ = cc.send(pongBytes)
		}
		return
	}

	if ch == ChannelCtrl {
		switch f.Op {
		case OpSendAck:
			t.handleSendAck(f)
			return
		case OpDetachOK, OpDetachBusy, OpDiagDump:
			t.mu.Lock()
			if w := t.pendingCtrl[f.RequestID]; w != nil {
				t.finishCtrlLocked(w, frameOutcome{frame: f})
			}
			t.mu.Unlock()
			return
		case OpStateUpdate:
			if f.Flags&FlagIsResponse != 0 {
				t.mu.Lock()
				w := t.pendingCtrl[f.RequestID]
				if w != nil {
					t.finishCtrlLocked(w, frameOutcome{frame: f})
					t.mu.Unlock()
					return
				}
				t.mu.Unlock()
			}
			if t.opts.OnStateUpdate != nil {
				t.opts.OnStateUpdate(f.Meta)
			}
			return
		case OpError:
			perr := ErrorFromFrame(f, "ERR_INTERNAL")
			t.mu.Lock()
			if cw := t.pendingCtrl[f.RequestID]; cw != nil {
				t.finishCtrlLocked(cw, frameOutcome{err: perr})
				t.mu.Unlock()
				return
			}
			if sw := t.pendingSSO[f.RequestID]; sw != nil {
				t.finishSSOLocked(sw, ssoOutcome{err: perr})
				t.mu.Unlock()
				return
			}
			t.mu.Unlock()
			return
		}
		return
	}

	// recv 通道帧派发
	switch f.Op {
	case OpSendReply:
		t.handleSendReply(f)
	case OpRecvPacket:
		if t.opts.OnRecvPacket != nil {
			t.opts.OnRecvPacket(f)
		}
	case OpQueueOverflow:
		if t.opts.OnQueueOverflow != nil {
			t.opts.OnQueueOverflow(f.Meta)
		}
	}
}

func cmdSeqKey(cmd string, seq uint64) string {
	return cmd + "\x00" + strconv.FormatUint(seq, 10)
}

func (t *Transport) handleSendAck(f Frame) {
	t.mu.Lock()
	p := t.pendingSSO[f.RequestID]
	if p == nil || p.settled {
		t.mu.Unlock()
		return
	}
	if p.ackTimer != nil {
		p.ackTimer.Stop()
		p.ackTimer = nil
	}
	if f.Status < 0 {
		t.finishSSOLocked(p, ssoOutcome{err: ErrorFromFrame(f, "ERR_SEND_FAILED")})
		t.mu.Unlock()
		return
	}
	if f.Flags&FlagSeqPending == 0 && f.Seq > 0 {
		p.seq = f.Seq
		p.hasSeq = true
		t.pendingByCmdSeq[cmdSeqKey(p.cmd, f.Seq)] = p.requestID
	}
	if !p.expectReply {
		t.finishSSOLocked(p, ssoOutcome{
			resp: &SSOResponse{
				Seq:  f.Seq,
				Cmd:  p.cmd,
				Body: []byte{},
				Meta: f.Meta,
			},
		})
		t.mu.Unlock()
		return
	}
	reqID := p.requestID
	cmd := p.cmd
	p.replyTimer = time.AfterFunc(p.replyTimeout, func() {
		t.mu.Lock()
		if cur := t.pendingSSO[reqID]; cur == p {
			t.finishSSOLocked(cur, ssoOutcome{
				err: newProtocolError(ErrCodeSendFailed, "ERR_REPLY_TIMEOUT", fmt.Sprintf("SEND_REPLY 超时 (%s)", cmd)),
			})
		}
		t.mu.Unlock()
	})
	t.mu.Unlock()
}

func (t *Transport) handleSendReply(f Frame) {
	t.mu.Lock()
	var p *pendingSSO
	if f.RequestID > 0 {
		p = t.pendingSSO[f.RequestID]
	}
	if p == nil && f.Seq > 0 {
		if reqID, ok := t.pendingByCmdSeq[cmdSeqKey(f.Cmd, f.Seq)]; ok {
			p = t.pendingSSO[reqID]
		}
	}
	if p == nil {
		t.mu.Unlock()
		// 未命中任何在途请求时降级为普通入站推送派发给 OnRecvPacket
		if t.opts.OnRecvPacket != nil {
			t.opts.OnRecvPacket(f)
		}
		return
	}
	if f.Status < 0 {
		t.finishSSOLocked(p, ssoOutcome{err: ErrorFromFrame(f, "ERR_SSO_FAILED")})
		t.mu.Unlock()
		return
	}
	respCmd := f.Cmd
	if respCmd == "" {
		respCmd = p.cmd
	}
	t.finishSSOLocked(p, ssoOutcome{
		resp: &SSOResponse{
			Seq:  f.Seq,
			Cmd:  respCmd,
			Body: f.Body,
			Meta: f.Meta,
		},
	})
	t.mu.Unlock()
}

func (t *Transport) finishSSOLocked(p *pendingSSO, out ssoOutcome) {
	if p.settled {
		return
	}
	p.settled = true
	if p.ackTimer != nil {
		p.ackTimer.Stop()
		p.ackTimer = nil
	}
	if p.replyTimer != nil {
		p.replyTimer.Stop()
		p.replyTimer = nil
	}
	delete(t.pendingSSO, p.requestID)
	if p.hasSeq {
		key := cmdSeqKey(p.cmd, p.seq)
		if t.pendingByCmdSeq[key] == p.requestID {
			delete(t.pendingByCmdSeq, key)
		}
	}
	p.done <- out
}

func (t *Transport) finishCtrlLocked(w *pendingFrameWaiter, out frameOutcome) {
	if w.settled {
		return
	}
	w.settled = true
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
	delete(t.pendingCtrl, w.requestID)
	w.done <- out
}

func (t *Transport) finishPingLocked(w *pendingFrameWaiter, out frameOutcome) {
	if w.settled {
		return
	}
	w.settled = true
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
	delete(t.pendingPing, w.requestID)
	w.done <- out
}

// SendSSO 发送一条 SSO 请求并执行两段超时（AckTimeout -> SEND_ACK -> ReplyTimeout -> SEND_REPLY）。
// 在途 RPC 总数达到 MaxPendingRPC (默认 4096) 时立即返回 ErrQueueFull。
func (t *Transport) SendSSO(ctx context.Context, cmd string, body []byte, opts *SendSSOOptions) (*SSOResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	expectReply := true
	ackTimeout := t.ackTimeout
	replyTimeout := t.replyTimeout
	var userMeta map[string]any
	if opts != nil {
		if opts.NoReply {
			expectReply = false
		}
		if opts.AckTimeout > 0 {
			ackTimeout = opts.AckTimeout
		}
		if opts.ReplyTimeout > 0 {
			replyTimeout = opts.ReplyTimeout
		}
		userMeta = opts.Meta
	}

	reqID := t.nextReqID.Add(1)
	meta := make(map[string]any, len(userMeta)+2)
	for k, v := range userMeta {
		meta[k] = v
	}
	meta["expect_reply"] = expectReply
	meta["timeout_ms"] = replyTimeout.Milliseconds()

	var flags uint32
	if !expectReply {
		flags = FlagNoReply
	}
	frameBytes, err := EncodeFrame(Frame{
		Op:        OpSendSSO,
		Flags:     flags,
		RequestID: reqID,
		Cmd:       cmd,
		Meta:      meta,
		Body:      body,
	})
	if err != nil {
		return nil, err
	}

	entry := &pendingSSO{
		requestID:    reqID,
		cmd:          cmd,
		expectReply:  expectReply,
		replyTimeout: replyTimeout,
		done:         make(chan ssoOutcome, 1),
	}

	t.mu.Lock()
	if t.closed || !t.ctrlAuthed || t.ctrl == nil {
		t.mu.Unlock()
		return nil, newProtocolError(ErrCodeNotReady, "ERR_NOT_READY", "ctrl 通道未认证")
	}
	if expectReply && (!t.recvAuthed || t.recv == nil) {
		t.mu.Unlock()
		return nil, newProtocolError(ErrCodeRecvNotReady, "ERR_RECV_NOT_READY", "recv 通道未认证")
	}
	if len(t.pendingSSO)+len(t.pendingCtrl) >= t.maxPendingRPC {
		t.mu.Unlock()
		return nil, newProtocolError(ErrCodeQueueFull, "ERR_QUEUE_FULL", fmt.Sprintf("未决 RPC 数量已达上限 (%d)", t.maxPendingRPC))
	}
	ctrl := t.ctrl
	t.pendingSSO[reqID] = entry
	entry.ackTimer = time.AfterFunc(ackTimeout, func() {
		t.mu.Lock()
		if cur := t.pendingSSO[reqID]; cur == entry {
			t.finishSSOLocked(cur, ssoOutcome{
				err: newProtocolError(ErrCodeSendFailed, "ERR_ACK_TIMEOUT", fmt.Sprintf("SEND_ACK 超时 (%s)", cmd)),
			})
		}
		t.mu.Unlock()
	})
	t.mu.Unlock()

	if err := ctrl.send(frameBytes); err != nil {
		t.mu.Lock()
		t.finishSSOLocked(entry, ssoOutcome{err: err})
		t.mu.Unlock()
		return nil, err
	}

	select {
	case out := <-entry.done:
		return out.resp, out.err
	case <-ctx.Done():
		t.mu.Lock()
		t.finishSSOLocked(entry, ssoOutcome{err: ctx.Err()})
		t.mu.Unlock()
		return nil, ctx.Err()
	}
}

func (t *Transport) sendCtrlRPC(ctx context.Context, op uint16, meta map[string]any, timeout time.Duration) (Frame, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout <= 0 {
		timeout = DefaultAuthTimeout
	}
	reqID := t.nextReqID.Add(1)
	frameBytes, err := EncodeFrame(Frame{
		Op:        op,
		RequestID: reqID,
		Meta:      meta,
	})
	if err != nil {
		return Frame{}, err
	}

	waiter := &pendingFrameWaiter{
		requestID: reqID,
		done:      make(chan frameOutcome, 1),
	}

	t.mu.Lock()
	if t.closed || !t.ctrlAuthed || t.ctrl == nil {
		t.mu.Unlock()
		return Frame{}, newProtocolError(ErrCodeNotReady, "ERR_NOT_READY", "ctrl 通道未认证")
	}
	if len(t.pendingSSO)+len(t.pendingCtrl) >= t.maxPendingRPC {
		t.mu.Unlock()
		return Frame{}, newProtocolError(ErrCodeQueueFull, "ERR_QUEUE_FULL", fmt.Sprintf("未决 RPC 数量已达上限 (%d)", t.maxPendingRPC))
	}
	ctrl := t.ctrl
	t.pendingCtrl[reqID] = waiter
	waiter.timer = time.AfterFunc(timeout, func() {
		t.mu.Lock()
		if cur := t.pendingCtrl[reqID]; cur == waiter {
			t.finishCtrlLocked(cur, frameOutcome{
				err: newProtocolError(ErrCodeSendFailed, "ERR_CTRL_TIMEOUT", fmt.Sprintf("控制帧 0x%04x 超时", op)),
			})
		}
		t.mu.Unlock()
	})
	t.mu.Unlock()

	if err := ctrl.send(frameBytes); err != nil {
		t.mu.Lock()
		t.finishCtrlLocked(waiter, frameOutcome{err: err})
		t.mu.Unlock()
		return Frame{}, err
	}

	select {
	case out := <-waiter.done:
		return out.frame, out.err
	case <-ctx.Done():
		t.mu.Lock()
		t.finishCtrlLocked(waiter, frameOutcome{err: ctx.Err()})
		t.mu.Unlock()
		return Frame{}, ctx.Err()
	}
}

// Detach 发送 DETACH 控制 RPC，通知原生桥安全排空 Hook 引用并卸载。
func (t *Transport) Detach(ctx context.Context, drainTimeout time.Duration) (*DetachResult, error) {
	if drainTimeout <= 0 {
		drainTimeout = 5 * time.Second
	}
	frame, err := t.sendCtrlRPC(ctx, OpDetach, map[string]any{
		"drain_timeout_ms": drainTimeout.Milliseconds(),
	}, drainTimeout+2*time.Second)
	if err != nil {
		return nil, err
	}
	if frame.Op == OpDetachOK {
		return &DetachResult{OK: true, Meta: frame.Meta}, nil
	}
	return &DetachResult{
		OK:           false,
		ActiveRefs:   metaInt64(frame.Meta, "active_refs", 0),
		RetryAfterMs: metaInt64(frame.Meta, "retry_after_ms", 1000),
		Meta:         frame.Meta,
	}, nil
}

// DiagDump 发送 DIAG_DUMP 控制 RPC，拉取原生桥运行诊断快照。
func (t *Transport) DiagDump(ctx context.Context, verbose bool) (map[string]any, error) {
	frame, err := t.sendCtrlRPC(ctx, OpDiagDump, map[string]any{
		"verbose": verbose,
	}, 5*time.Second)
	if err != nil {
		return nil, err
	}
	if len(frame.Meta) == 0 && len(frame.Body) > 0 {
		var parsed any
		if err := json.Unmarshal(frame.Body, &parsed); err == nil {
			if obj, ok := parsed.(map[string]any); ok && obj != nil {
				return obj, nil
			}
		}
	}
	return frame.Meta, nil
}

func (t *Transport) sendPing(ch Channel, stopCh <-chan struct{}) error {
	reqID := t.nextReqID.Add(1)
	frameBytes, err := EncodeFrame(Frame{
		Op:        OpPing,
		RequestID: reqID,
		Meta:      map[string]any{"ts_ms": time.Now().UnixMilli()},
	})
	if err != nil {
		return err
	}
	waiter := &pendingFrameWaiter{
		requestID: reqID,
		done:      make(chan frameOutcome, 1),
	}

	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return ErrClosed
	}
	var cc *chanConn
	var authed bool
	if ch == ChannelCtrl {
		cc, authed = t.ctrl, t.ctrlAuthed
	} else {
		cc, authed = t.recv, t.recvAuthed
	}
	if !authed || cc == nil {
		t.mu.Unlock()
		return ErrNotReady
	}
	t.pendingPing[reqID] = waiter
	waiter.timer = time.AfterFunc(t.pingTimeout, func() {
		t.mu.Lock()
		if cur := t.pendingPing[reqID]; cur == waiter {
			t.finishPingLocked(cur, frameOutcome{
				err: newProtocolError(ErrCodeSendFailed, "ERR_CTRL_TIMEOUT", fmt.Sprintf("%s PONG 超时", ch)),
			})
		}
		t.mu.Unlock()
	})
	t.mu.Unlock()

	if err := cc.send(frameBytes); err != nil {
		t.mu.Lock()
		t.finishPingLocked(waiter, frameOutcome{err: err})
		t.mu.Unlock()
		return err
	}

	select {
	case out := <-waiter.done:
		return out.err
	case <-stopCh:
		t.mu.Lock()
		t.finishPingLocked(waiter, frameOutcome{err: ErrClosed})
		t.mu.Unlock()
		return ErrClosed
	}
}

func (t *Transport) heartbeatLoop(ch Channel, stopCh <-chan struct{}) {
	ticker := time.NewTicker(t.heartbeatInterval)
	defer ticker.Stop()

	for {
		select {
		case <-stopCh:
			return
		case <-ticker.C:
			if err := t.sendPing(ch, stopCh); err != nil {
				t.mu.Lock()
				if t.closed {
					t.mu.Unlock()
					return
				}
				t.missedPongs[ch]++
				missed := t.missedPongs[ch]
				var cc *chanConn
				if ch == ChannelCtrl {
					cc = t.ctrl
				} else {
					cc = t.recv
				}
				t.mu.Unlock()

				if missed >= t.maxMissedPongs && cc != nil {
					if t.log != nil {
						t.log.Warnf("AMS1 %s 通道连续丢失 %d 次 PONG，触发断连", ch, missed)
					}
					cc.close()
					t.handleChannelClosed(ch, cc, "heartbeat_timeout")
					return
				}
			}
		}
	}
}

func (t *Transport) handleChannelClosed(ch Channel, cc *chanConn, reason string) {
	t.mu.Lock()
	if ch == ChannelCtrl && t.ctrl != cc {
		t.mu.Unlock()
		return
	}
	if ch == ChannelRecv && t.recv != cc {
		t.mu.Unlock()
		return
	}
	wasActive := t.active && !t.closed
	t.closeLocked()
	t.mu.Unlock()

	if wasActive && t.opts.OnChannelClosed != nil {
		t.opts.OnChannelClosed(ch, reason)
	}
}

// Close 关闭双通道、停止心跳、清零认证密钥，并 100% 确定性结算全部在途 pending RPC（零泄漏）。
func (t *Transport) Close() error {
	t.mu.Lock()
	t.closeLocked()
	t.mu.Unlock()
	return nil
}

func (t *Transport) closeLocked() {
	if t.closed {
		return
	}
	t.closed = true
	t.connecting = false
	t.ctrlAuthed = false
	t.recvAuthed = false
	if t.stopCh != nil {
		close(t.stopCh)
		t.stopCh = nil
	}
	cs := t.ctrl
	t.ctrl = nil
	rs := t.recv
	t.recv = nil
	if cs != nil {
		cs.close()
	}
	if rs != nil {
		rs.close()
	}

	closedErr := newProtocolError(ErrCodeSendFailed, "ERR_CLOSED", "AMS1 通道已关闭")
	for _, p := range t.pendingSSO {
		t.finishSSOLocked(p, ssoOutcome{err: closedErr})
	}
	clear(t.pendingSSO)
	clear(t.pendingByCmdSeq)

	for _, w := range t.pendingCtrl {
		t.finishCtrlLocked(w, frameOutcome{err: closedErr})
	}
	clear(t.pendingCtrl)

	for _, w := range t.pendingPing {
		t.finishPingLocked(w, frameOutcome{err: closedErr})
	}
	clear(t.pendingPing)

	clear(t.key[:])
}
