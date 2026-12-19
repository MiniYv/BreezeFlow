package ams

import (
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// ServerConfig 配置用于自环回验证与集成测试的 AMS1 双通道服务端。
type ServerConfig struct {
	PID          uint32
	GenHex       string
	Arch         string // 默认 "x64"
	AuthTokenHex string
	MsfKind      string // 默认 "core"
	State        string // 默认 "Ready"
	Ready        bool
	UIN          uint64
	AuthTimeout  time.Duration // 默认 5s
	Now          func() time.Time

	// 测试注入钩子
	SpoofServerMAC bool
	OnRawChunk     func(ch Channel, raw []byte)
	OnAuthOKExtra  func(ch Channel) []Frame
	OnSendSSO      func(srv *Server, f Frame)
	OnDetach       func(srv *Server, f Frame) Frame
	OnDiagDump     func(srv *Server, f Frame) Frame
	DropPing       map[Channel]bool
}

type serverConn struct {
	id      uint64
	ch      Channel
	conn    net.Conn
	writeMu sync.Mutex
}

func writeAllConn(conn net.Conn, raw []byte) error {
	for len(raw) > 0 {
		n, err := conn.Write(raw)
		if err != nil {
			return err
		}
		raw = raw[n:]
	}
	return nil
}

func (sc *serverConn) sendBytes(raw []byte) error {
	sc.writeMu.Lock()
	defer sc.writeMu.Unlock()
	return writeAllConn(sc.conn, raw)
}

func (sc *serverConn) sendFrame(f Frame) error {
	raw, err := EncodeFrame(f)
	if err != nil {
		return err
	}
	return sc.sendBytes(raw)
}

func (sc *serverConn) close() {
	_ = sc.conn.Close()
}

// Server 实现严格对齐原生 C 层的 AMS1 双通道认证服务端（支持限流、防误驱逐、合法重连原子驱逐）。
type Server struct {
	cfg      ServerConfig
	gate     *AuthGate
	nowFn    func() time.Time
	nextConn atomic.Uint64

	mu        sync.Mutex
	ctrlLn    net.Listener
	recvLn    net.Listener
	conns     map[uint64]*serverConn
	active    map[Channel]*serverConn
	closed    bool
	closeOnce sync.Once
	wg        sync.WaitGroup
}

// NewServer 构造双通道 AMS1 服务端。
func NewServer(cfg ServerConfig) (*Server, error) {
	if cfg.Arch == "" {
		cfg.Arch = "x64"
	}
	if cfg.MsfKind == "" {
		cfg.MsfKind = "core"
	}
	if cfg.State == "" {
		cfg.State = "Ready"
	}
	if cfg.AuthTimeout <= 0 {
		cfg.AuthTimeout = DefaultServerAuthTTL
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	gate, err := NewAuthGate(cfg.PID, cfg.GenHex, cfg.AuthTokenHex, cfg.AuthTimeout)
	if err != nil {
		return nil, err
	}
	return &Server{
		cfg:    cfg,
		gate:   gate,
		nowFn:  nowFn,
		conns:  make(map[uint64]*serverConn),
		active: make(map[Channel]*serverConn),
	}, nil
}

// Start 在给定的一对 ctrl / recv 监听器上启动双通道服务协程。
func (s *Server) Start(ctrlLn, recvLn net.Listener) error {
	if ctrlLn == nil || recvLn == nil {
		return fmt.Errorf("ams: ctrl 与 recv 监听器均不能为空")
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return net.ErrClosed
	}
	s.ctrlLn = ctrlLn
	s.recvLn = recvLn
	s.mu.Unlock()

	s.wg.Add(2)
	go s.acceptLoop(ChannelCtrl, ctrlLn)
	go s.acceptLoop(ChannelRecv, recvLn)
	return nil
}

// SendCtrl 向当前活跃的 ctrl 已认证连接发送帧。
func (s *Server) SendCtrl(f Frame) error {
	return s.sendActive(ChannelCtrl, f)
}

// SendRecv 向当前活跃的 recv 已认证连接发送帧。
func (s *Server) SendRecv(f Frame) error {
	return s.sendActive(ChannelRecv, f)
}

func (s *Server) sendActive(ch Channel, f Frame) error {
	s.mu.Lock()
	sc := s.active[ch]
	s.mu.Unlock()
	if sc == nil {
		return ErrNotReady
	}
	return sc.sendFrame(f)
}

// ActiveConnID 返回指定通道当前已认证连接 ID（0 表示无活跃连接）。
func (s *Server) ActiveConnID(ch Channel) uint64 {
	return s.gate.ActiveConn(ch)
}

// Close 关闭监听器与全部连接，并等待服务端协程优雅退出。
func (s *Server) Close() error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		cl := s.ctrlLn
		rl := s.recvLn
		conns := make([]*serverConn, 0, len(s.conns))
		for _, c := range s.conns {
			conns = append(conns, c)
		}
		s.mu.Unlock()

		if cl != nil {
			_ = cl.Close()
		}
		if rl != nil {
			_ = rl.Close()
		}
		for _, c := range conns {
			c.close()
		}
		s.wg.Wait()
		s.gate.Zero()
	})
	return nil
}

func (s *Server) acceptLoop(ch Channel, ln net.Listener) {
	defer s.wg.Done()
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		connID := s.nextConn.Add(1)
		sc := &serverConn{id: connID, ch: ch, conn: conn}

		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			sc.close()
			return
		}
		s.conns[connID] = sc
		s.mu.Unlock()

		s.wg.Add(1)
		go s.serveConn(sc)
	}
}

func (s *Server) sendError(sc *serverConn, reqID uint64, status int32, detail string) {
	meta := map[string]any{
		"code": StatusToCode(status),
	}
	if detail != "" {
		meta["message"] = detail
	}
	_ = sc.sendFrame(Frame{
		Op:        OpError,
		Flags:     FlagIsResponse,
		Status:    status,
		RequestID: reqID,
		Meta:      meta,
	})
}

func (s *Server) serveConn(sc *serverConn) {
	defer s.wg.Done()
	defer func() {
		sc.close()
		s.gate.OnClose(sc.ch, sc.id)
		s.mu.Lock()
		delete(s.conns, sc.id)
		if s.active[sc.ch] == sc {
			delete(s.active, sc.ch)
		}
		s.mu.Unlock()
	}()

	now := s.nowFn()
	// 清理已超时的 pending 槽避免阻塞合法连接
	for _, ev := range s.gate.SweepTimeouts(now) {
		s.closeConnByID(ev.ConnID)
	}

	srvNonce, err := s.gate.OnAccept(sc.ch, sc.id, now)
	if err != nil {
		status := ErrCodeRateLimited
		var pe *ProtocolError
		if errors.As(err, &pe) {
			status = pe.Status
		}
		s.sendError(sc, 0, status, err.Error())
		return
	}

	if err := sc.sendFrame(Frame{
		Op: OpHello,
		Meta: map[string]any{
			"protocol_version": int(ProtoVersion),
			"pid":              int(s.cfg.PID),
			"gen":              s.cfg.GenHex,
			"arch":             s.cfg.Arch,
			"channel":          sc.ch.String(),
			"server_nonce_hex": hex.EncodeToString(srvNonce[:]),
			"msf_kind":         s.cfg.MsfKind,
		},
	}); err != nil {
		return
	}

	dec := NewChannelFrameDecoder(RoleServer, sc.ch)
	_ = sc.conn.SetReadDeadline(time.Now().Add(s.cfg.AuthTimeout))
	buf := make([]byte, 32*1024)
	authed := false

	for {
		n, rerr := sc.conn.Read(buf)
		if n > 0 {
			chunk := make([]byte, n)
			copy(chunk, buf[:n])
			if s.cfg.OnRawChunk != nil {
				s.cfg.OnRawChunk(sc.ch, chunk)
			}
			frames, derr := dec.Push(chunk)
			if derr != nil {
				status := ErrCodeProtocol
				var pe *ProtocolError
				if errors.As(derr, &pe) {
					status = pe.Status
				}
				s.sendError(sc, 0, status, derr.Error())
				return
			}
			for _, f := range frames {
				if !authed {
					if !s.handleAuthReq(sc, dec, f) {
						return
					}
					authed = true
					_ = sc.conn.SetReadDeadline(time.Time{})
					// 认证通过后冲刷可能与 AUTH_REQ 粘包的后续帧
					rest, drErr := dec.Drain()
					if drErr != nil {
						return
					}
					for _, rf := range rest {
						s.handleAuthedFrame(sc, rf)
					}
					continue
				}
				s.handleAuthedFrame(sc, f)
			}
		}
		if rerr != nil {
			if !authed {
				if ne, ok := rerr.(net.Error); ok && ne.Timeout() {
					s.sendError(sc, 0, ErrCodeAuthTimeout, "auth_timeout")
				}
			}
			if !errors.Is(rerr, io.EOF) {
				return
			}
			return
		}
	}
}

func (s *Server) handleAuthReq(sc *serverConn, dec *FrameDecoder, f Frame) bool {
	if f.Op != OpAuthReq {
		s.sendError(sc, f.RequestID, ErrCodeAuthRequired, "expected AUTH_REQ")
		return false
	}
	chStr := metaString(f.Meta, "channel")
	if chStr != sc.ch.String() {
		s.sendError(sc, f.RequestID, ErrCodeWrongChannel, "channel_mismatch")
		return false
	}
	clientNonce, err := DecodeHex32(metaString(f.Meta, "client_nonce_hex"))
	if err != nil {
		s.sendError(sc, f.RequestID, ErrCodeProtocol, "bad_client_nonce")
		return false
	}
	clientMAC, err := DecodeHex32(metaString(f.Meta, "client_mac_hex"))
	if err != nil {
		s.sendError(sc, f.RequestID, ErrCodeProtocol, "bad_client_mac")
		return false
	}

	srvMAC, evictConnID, err := s.gate.OnAuthReq(sc.ch, sc.id, clientNonce, clientMAC, s.nowFn())
	if err != nil {
		status := ErrCodeAuthFailed
		var pe *ProtocolError
		if errors.As(err, &pe) {
			status = pe.Status
		}
		s.sendError(sc, f.RequestID, status, err.Error())
		return false
	}

	dec.SetAuthenticated(true)
	srvMACHex := hex.EncodeToString(srvMAC[:])
	if s.cfg.SpoofServerMAC {
		srvMACHex = hex.EncodeToString(make([]byte, 32))
	}

	authOKBytes, err := EncodeFrame(Frame{
		Op:        OpAuthOK,
		Flags:     FlagIsResponse,
		RequestID: f.RequestID,
		Meta: map[string]any{
			"server_mac_hex": srvMACHex,
			"state":          s.cfg.State,
			"msf_kind":       s.cfg.MsfKind,
			"ready":          s.cfg.Ready,
			"uin":            s.cfg.UIN,
		},
	})
	if err != nil {
		return false
	}

	// 支持测试在同一次 Write 中拼接 AUTH_OK + STATE_UPDATE，精确验证客户端防粘包机制
	wirePayload := authOKBytes
	if s.cfg.OnAuthOKExtra != nil {
		for _, extra := range s.cfg.OnAuthOKExtra(sc.ch) {
			eb, eerr := EncodeFrame(extra)
			if eerr == nil {
				wirePayload = append(wirePayload, eb...)
			}
		}
	}

	// 持新连接 writeMu 先注册 active 再写 AUTH_OK，确保：
	// 1) AUTH_OK 必为新连接上的第一批字节；2) 客户端收到 AUTH_OK 时 active 已就绪无竞态；
	// 3) 仅在 AUTH_OK 写出后再原子驱逐旧连接。
	sc.writeMu.Lock()
	var oldSC *serverConn
	s.mu.Lock()
	if evictConnID != 0 {
		oldSC = s.conns[evictConnID]
	}
	s.active[sc.ch] = sc
	s.mu.Unlock()

	writeErr := writeAllConn(sc.conn, wirePayload)
	sc.writeMu.Unlock()
	if writeErr != nil {
		return false
	}

	if oldSC != nil && oldSC != sc {
		oldSC.close()
	}
	return true
}

func (s *Server) handleAuthedFrame(sc *serverConn, f Frame) {
	switch f.Op {
	case OpPing:
		if s.cfg.DropPing != nil && s.cfg.DropPing[sc.ch] {
			return
		}
		_ = sc.sendFrame(Frame{
			Op:        OpPong,
			Flags:     FlagIsResponse,
			RequestID: f.RequestID,
			Meta:      f.Meta,
		})
	case OpSendSSO:
		if s.cfg.OnSendSSO != nil {
			s.cfg.OnSendSSO(s, f)
		}
	case OpDetach:
		if s.cfg.OnDetach != nil {
			_ = sc.sendFrame(s.cfg.OnDetach(s, f))
			return
		}
		_ = sc.sendFrame(Frame{
			Op:        OpDetachOK,
			Flags:     FlagIsResponse,
			RequestID: f.RequestID,
			Meta:      map[string]any{"elapsed_ms": 1, "hooks_restored": 2},
		})
	case OpDiagDump:
		if s.cfg.OnDiagDump != nil {
			_ = sc.sendFrame(s.cfg.OnDiagDump(s, f))
			return
		}
		_ = sc.sendFrame(Frame{
			Op:        OpDiagDump,
			Flags:     FlagIsResponse,
			RequestID: f.RequestID,
			Meta:      map[string]any{"state": s.cfg.State, "msf_kind": s.cfg.MsfKind, "ready": s.cfg.Ready},
		})
	}
}

func (s *Server) closeConnByID(connID uint64) {
	if connID == 0 {
		return
	}
	s.mu.Lock()
	sc := s.conns[connID]
	s.mu.Unlock()
	if sc != nil {
		sc.close()
	}
}
