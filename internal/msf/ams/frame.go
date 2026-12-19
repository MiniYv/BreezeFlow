package ams

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// AMS1 二进制帧协议常量（48B 固定小端帧头 + [cmd][meta][body] 载荷）。
const (
	ProtoVersion uint16 = 1
	HeaderBytes  int    = 48

	MaxCmdLen      uint32 = 4096
	MaxMetaLen     uint32 = 65536
	MaxBodyLen     uint32 = 16777216 // 16 MiB
	MaxPayloadLen  uint64 = uint64(MaxCmdLen) + uint64(MaxMetaLen) + uint64(MaxBodyLen)
	PreauthMetaMax uint32 = 8192
)

// Magic 为 AMS1 帧头固定 4 字节魔数 "AMS1"。
var Magic = [4]byte{0x41, 0x4d, 0x53, 0x31}

// 帧头 flags 位图常量；未知位必须立即按 ErrProtocol 拒绝。
const (
	FlagIsResponse uint32 = 1 << 0
	FlagSeqPending uint32 = 1 << 1
	FlagNoReply    uint32 = 1 << 2
	FlagTruncated  uint32 = 1 << 3
	FlagKnownMask  uint32 = 0x0F
)

// 开源版 AMS1 全部操作码（不包含 0x0012 商业授权操作码）。
const (
	// 通用（ctrl 与 recv 双通道均允许）
	OpHello   uint16 = 0x0001
	OpAuthReq uint16 = 0x0002
	OpAuthOK  uint16 = 0x0003
	OpPing    uint16 = 0x0010
	OpPong    uint16 = 0x0011
	OpError   uint16 = 0x00FF

	// ctrl (0x01) 专用操作码
	OpStateUpdate uint16 = 0x0004
	OpDetach      uint16 = 0x0013
	OpDetachOK    uint16 = 0x0014
	OpDetachBusy  uint16 = 0x0015
	OpDiagDump    uint16 = 0x0016
	OpSendSSO     uint16 = 0x0020
	OpSendAck     uint16 = 0x0021

	// recv (0x02) 专用操作码
	OpSendReply     uint16 = 0x0022
	OpRecvPacket    uint16 = 0x0023
	OpQueueOverflow uint16 = 0x0024
)

// 开源版 AMS1 状态码与原生错误码。
const (
	StatusOK int32 = 0

	ErrCodeProtocol      int32 = -1001
	ErrCodeFrameTooLarge int32 = -1002
	ErrCodeWrongChannel  int32 = -1003
	ErrCodeAuthRequired  int32 = -1004
	ErrCodeAuthFailed    int32 = -1005
	ErrCodeAuthTimeout   int32 = -1006
	ErrCodeNotReady      int32 = -1012
	ErrCodeRecvNotReady  int32 = -1013
	ErrCodeDetaching     int32 = -1014
	ErrCodeSendFailed    int32 = -1015
	ErrCodeQueueFull     int32 = -1016
	ErrCodeRateLimited   int32 = -1017

	ErrCodeHookUnsupportedInsn int32 = -2001
	ErrCodeTargetLoaderBusy    int32 = -2002
	ErrCodeInvalidArg          int32 = -2003
	ErrCodeNoMem               int32 = -2004
	ErrCodeBusy                int32 = -2005
	ErrCodeNotFound            int32 = -2006
)

// 哨兵错误集合，支持调用方通过 errors.Is 判断精确错误分类。
var (
	ErrProtocol      = errors.New("ams: ERR_PROTOCOL")
	ErrFrameTooLarge = errors.New("ams: ERR_FRAME_TOO_LARGE")
	ErrWrongChannel  = errors.New("ams: ERR_WRONG_CHANNEL")
	ErrAuthRequired  = errors.New("ams: ERR_AUTH_REQUIRED")
	ErrAuthFailed    = errors.New("ams: ERR_AUTH_FAILED")
	ErrAuthTimeout   = errors.New("ams: ERR_AUTH_TIMEOUT")
	ErrNotReady      = errors.New("ams: ERR_NOT_READY")
	ErrRecvNotReady  = errors.New("ams: ERR_RECV_NOT_READY")
	ErrDetaching     = errors.New("ams: ERR_DETACHING")
	ErrSendFailed    = errors.New("ams: ERR_SEND_FAILED")
	ErrQueueFull     = errors.New("ams: ERR_QUEUE_FULL")
	ErrRateLimited   = errors.New("ams: ERR_RATE_LIMITED")
	ErrClosed        = errors.New("ams: ERR_CLOSED")
	ErrAckTimeout    = errors.New("ams: ERR_ACK_TIMEOUT")
	ErrReplyTimeout  = errors.New("ams: ERR_REPLY_TIMEOUT")
	ErrCtrlTimeout   = errors.New("ams: ERR_CTRL_TIMEOUT")
	ErrSSOFailed     = errors.New("ams: ERR_SSO_FAILED")
)

// Channel 标识 AMS1 双通道之一：ctrl (0x01) 或 recv (0x02)。
type Channel uint8

const (
	ChannelUnknown Channel = 0
	ChannelCtrl    Channel = 1
	ChannelRecv    Channel = 2
)

// String 返回协议 JSON 中使用的通道名称。
func (c Channel) String() string {
	switch c {
	case ChannelCtrl:
		return "ctrl"
	case ChannelRecv:
		return "recv"
	default:
		return "unknown"
	}
}

// Valid 判断是否为合法的 ctrl 或 recv 通道。
func (c Channel) Valid() bool {
	return c == ChannelCtrl || c == ChannelRecv
}

// ParseChannel 解析协议通道名 ("ctrl" | "recv")。
func ParseChannel(s string) (Channel, error) {
	switch s {
	case "ctrl":
		return ChannelCtrl, nil
	case "recv":
		return ChannelRecv, nil
	default:
		return ChannelUnknown, newProtocolError(ErrCodeWrongChannel, "ERR_WRONG_CHANNEL", fmt.Sprintf("非法通道名: %q", s))
	}
}

// Role 标识当前解帧/认证的对端角色（决定预认证白名单与域分离标签）。
type Role uint8

const (
	RoleClient Role = 1
	RoleServer Role = 2
)

// String 返回角色名称。
func (r Role) String() string {
	switch r {
	case RoleClient:
		return "client"
	case RoleServer:
		return "server"
	default:
		return "unknown"
	}
}

// Valid 判断角色是否有效。
func (r Role) Valid() bool {
	return r == RoleClient || r == RoleServer
}

// ProtocolError 封装 AMS1 协议级或对端返回的结构化错误。
type ProtocolError struct {
	Status  int32
	Code    string
	Message string
	Reason  string
	Meta    map[string]any
	Cause   error
}

func (e *ProtocolError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return fmt.Sprintf("ams: %s (%d): %s", e.Code, e.Status, e.Message)
	}
	return fmt.Sprintf("ams: %s (%d)", e.Code, e.Status)
}

func (e *ProtocolError) Unwrap() error {
	if e == nil {
		return nil
	}
	if e.Cause != nil {
		return e.Cause
	}
	return sentinelForCodeOrStatus(e.Code, e.Status)
}

// StatusToCode 将 AMS1 数值状态码转换为标准错误码字符串。
func StatusToCode(status int32) string {
	switch status {
	case ErrCodeProtocol:
		return "ERR_PROTOCOL"
	case ErrCodeFrameTooLarge:
		return "ERR_FRAME_TOO_LARGE"
	case ErrCodeWrongChannel:
		return "ERR_WRONG_CHANNEL"
	case ErrCodeAuthRequired:
		return "ERR_AUTH_REQUIRED"
	case ErrCodeAuthFailed:
		return "ERR_AUTH_FAILED"
	case ErrCodeAuthTimeout:
		return "ERR_AUTH_TIMEOUT"
	case ErrCodeNotReady:
		return "ERR_NOT_READY"
	case ErrCodeRecvNotReady:
		return "ERR_RECV_NOT_READY"
	case ErrCodeDetaching:
		return "ERR_DETACHING"
	case ErrCodeSendFailed:
		return "ERR_SEND_FAILED"
	case ErrCodeQueueFull:
		return "ERR_QUEUE_FULL"
	case ErrCodeRateLimited:
		return "ERR_RATE_LIMITED"
	case ErrCodeHookUnsupportedInsn:
		return "ERR_HOOK_UNSUPPORTED_INSN"
	case ErrCodeTargetLoaderBusy:
		return "ERR_TARGET_LOADER_BUSY"
	case ErrCodeInvalidArg:
		return "ERR_INVALID_ARG"
	case ErrCodeNoMem:
		return "ERR_NO_MEM"
	case ErrCodeBusy:
		return "ERR_BUSY"
	case ErrCodeNotFound:
		return "ERR_NOT_FOUND"
	default:
		return "ERR_INTERNAL"
	}
}

func sentinelForCodeOrStatus(code string, status int32) error {
	switch code {
	case "ERR_PROTOCOL":
		return ErrProtocol
	case "ERR_FRAME_TOO_LARGE":
		return ErrFrameTooLarge
	case "ERR_WRONG_CHANNEL":
		return ErrWrongChannel
	case "ERR_AUTH_REQUIRED":
		return ErrAuthRequired
	case "ERR_AUTH_FAILED":
		return ErrAuthFailed
	case "ERR_AUTH_TIMEOUT":
		return ErrAuthTimeout
	case "ERR_NOT_READY":
		return ErrNotReady
	case "ERR_RECV_NOT_READY":
		return ErrRecvNotReady
	case "ERR_DETACHING":
		return ErrDetaching
	case "ERR_SEND_FAILED":
		return ErrSendFailed
	case "ERR_QUEUE_FULL":
		return ErrQueueFull
	case "ERR_RATE_LIMITED":
		return ErrRateLimited
	case "ERR_CLOSED":
		return ErrClosed
	case "ERR_ACK_TIMEOUT":
		return ErrAckTimeout
	case "ERR_REPLY_TIMEOUT":
		return ErrReplyTimeout
	case "ERR_CTRL_TIMEOUT":
		return ErrCtrlTimeout
	case "ERR_SSO_FAILED":
		return ErrSSOFailed
	}
	switch status {
	case ErrCodeProtocol:
		return ErrProtocol
	case ErrCodeFrameTooLarge:
		return ErrFrameTooLarge
	case ErrCodeWrongChannel:
		return ErrWrongChannel
	case ErrCodeAuthRequired:
		return ErrAuthRequired
	case ErrCodeAuthFailed:
		return ErrAuthFailed
	case ErrCodeAuthTimeout:
		return ErrAuthTimeout
	case ErrCodeNotReady:
		return ErrNotReady
	case ErrCodeRecvNotReady:
		return ErrRecvNotReady
	case ErrCodeDetaching:
		return ErrDetaching
	case ErrCodeSendFailed:
		return ErrSendFailed
	case ErrCodeQueueFull:
		return ErrQueueFull
	case ErrCodeRateLimited:
		return ErrRateLimited
	default:
		return nil
	}
}

func newProtocolError(status int32, code, msg string) *ProtocolError {
	if code == "" {
		code = StatusToCode(status)
	}
	return &ProtocolError{
		Status:  status,
		Code:    code,
		Message: msg,
	}
}

// ErrorFromFrame 将对端发来的 ERROR / 负 status 响应帧解析为 *ProtocolError。
func ErrorFromFrame(f Frame, fallbackCode string) *ProtocolError {
	code := metaString(f.Meta, "code")
	if code == "" {
		if sc := StatusToCode(f.Status); sc != "ERR_INTERNAL" || fallbackCode == "" {
			code = sc
		} else {
			code = fallbackCode
		}
	}
	// 兼容可能带有 BF_ 前缀的原生错误码名
	if strings.HasPrefix(code, "BF_ERR_") {
		code = strings.TrimPrefix(code, "BF_")
	}
	reason := metaString(f.Meta, "reason")
	if reason == "" {
		reason = metaString(f.Meta, "detail")
	}
	msg := metaString(f.Meta, "message")
	if msg == "" {
		if reason != "" {
			msg = fmt.Sprintf("%s: %s", code, reason)
		} else {
			msg = fmt.Sprintf("%s (%d)", code, f.Status)
		}
	}
	return &ProtocolError{
		Status:  f.Status,
		Code:    code,
		Message: msg,
		Reason:  reason,
		Meta:    f.Meta,
	}
}

// OpAllowedOnChannel 校验指定操作码在已认证态下是否允许出现在对应通道上。
func OpAllowedOnChannel(op uint16, ch Channel) bool {
	switch op {
	case OpHello, OpAuthReq, OpAuthOK, OpPing, OpPong, OpError:
		return true
	}
	switch ch {
	case ChannelCtrl:
		switch op {
		case OpStateUpdate, OpDetach, OpDetachOK, OpDetachBusy, OpDiagDump, OpSendSSO, OpSendAck:
			return true
		}
	case ChannelRecv:
		switch op {
		case OpSendReply, OpRecvPacket, OpQueueOverflow:
			return true
		}
	}
	return false
}

// OpAllowedPreauth 检查未认证态下各角色严格白名单。
// server 端未认证仅放行 AUTH_REQ；client 端未认证仅放行 HELLO / AUTH_OK / ERROR。
func OpAllowedPreauth(op uint16, role Role) bool {
	switch role {
	case RoleClient:
		return op == OpHello || op == OpAuthOK || op == OpError
	case RoleServer:
		return op == OpAuthReq
	default:
		return false
	}
}

// Header 表示 AMS1 固定 48 字节 Little-Endian 帧头。
type Header struct {
	Version   uint16
	Op        uint16
	Flags     uint32
	Status    int32
	RequestID uint64
	Seq       uint64
	CmdLen    uint32
	MetaLen   uint32
	BodyLen   uint32
	Reserved  uint32
}

// Frame 表示解码后或待编码的完整 AMS1 帧。
type Frame struct {
	Op        uint16
	Flags     uint32
	Status    int32
	RequestID uint64
	Seq       uint64
	Cmd       string
	Meta      map[string]any
	Body      []byte
}

// EncodeHeader 将 Header 编码为精确 48 字节小端序帧头写入 dst。
func EncodeHeader(h Header, dst []byte) error {
	if len(dst) < HeaderBytes {
		return newProtocolError(ErrCodeProtocol, "ERR_PROTOCOL", "目标帧头缓冲区不足 48 字节")
	}
	copy(dst[0:4], Magic[:])
	binary.LittleEndian.PutUint16(dst[4:6], h.Version)
	binary.LittleEndian.PutUint16(dst[6:8], h.Op)
	binary.LittleEndian.PutUint32(dst[8:12], h.Flags)
	binary.LittleEndian.PutUint32(dst[12:16], uint32(h.Status))
	binary.LittleEndian.PutUint64(dst[16:24], h.RequestID)
	binary.LittleEndian.PutUint64(dst[24:32], h.Seq)
	binary.LittleEndian.PutUint32(dst[32:36], h.CmdLen)
	binary.LittleEndian.PutUint32(dst[36:40], h.MetaLen)
	binary.LittleEndian.PutUint32(dst[40:44], h.BodyLen)
	binary.LittleEndian.PutUint32(dst[44:48], h.Reserved)
	return nil
}

// DecodeHeader 按给定角色与认证状态解码并校验 48B 帧头（不限通道）。
func DecodeHeader(buf []byte, role Role, authenticated bool) (Header, error) {
	return DecodeHeaderOnChannel(buf, role, ChannelUnknown, authenticated)
}

// DecodeHeaderOnChannel 按角色、通道与认证状态解码并严格校验 48B 帧头。
func DecodeHeaderOnChannel(buf []byte, role Role, ch Channel, authenticated bool) (Header, error) {
	if len(buf) < HeaderBytes {
		return Header{}, newProtocolError(ErrCodeProtocol, "ERR_PROTOCOL", "AMS1 帧头不足 48 字节")
	}
	if !role.Valid() {
		return Header{}, newProtocolError(ErrCodeProtocol, "ERR_PROTOCOL", "非法的解帧角色")
	}
	if buf[0] != Magic[0] || buf[1] != Magic[1] || buf[2] != Magic[2] || buf[3] != Magic[3] {
		return Header{}, newProtocolError(ErrCodeProtocol, "ERR_PROTOCOL", "AMS1 magic 不匹配")
	}

	h := Header{
		Version:   binary.LittleEndian.Uint16(buf[4:6]),
		Op:        binary.LittleEndian.Uint16(buf[6:8]),
		Flags:     binary.LittleEndian.Uint32(buf[8:12]),
		Status:    int32(binary.LittleEndian.Uint32(buf[12:16])),
		RequestID: binary.LittleEndian.Uint64(buf[16:24]),
		Seq:       binary.LittleEndian.Uint64(buf[24:32]),
		CmdLen:    binary.LittleEndian.Uint32(buf[32:36]),
		MetaLen:   binary.LittleEndian.Uint32(buf[36:40]),
		BodyLen:   binary.LittleEndian.Uint32(buf[40:44]),
		Reserved:  binary.LittleEndian.Uint32(buf[44:48]),
	}

	if h.Version != ProtoVersion {
		return Header{}, newProtocolError(ErrCodeProtocol, "ERR_PROTOCOL", fmt.Sprintf("不支持的协议版本: %d", h.Version))
	}
	if h.Reserved != 0 {
		return Header{}, newProtocolError(ErrCodeProtocol, "ERR_PROTOCOL", "reserved 字段必须为 0")
	}
	if (h.Flags &^ FlagKnownMask) != 0 {
		return Header{}, newProtocolError(ErrCodeProtocol, "ERR_PROTOCOL", fmt.Sprintf("包含未知 flags 位: 0x%x", h.Flags))
	}
	if h.CmdLen > MaxCmdLen || h.MetaLen > MaxMetaLen || h.BodyLen > MaxBodyLen {
		return Header{}, newProtocolError(ErrCodeFrameTooLarge, "ERR_FRAME_TOO_LARGE", "帧单段载荷长度超过上限")
	}

	if !authenticated {
		if !OpAllowedPreauth(h.Op, role) {
			return Header{}, newProtocolError(ErrCodeAuthRequired, "ERR_AUTH_REQUIRED", fmt.Sprintf("未认证态禁止操作码: 0x%04x", h.Op))
		}
		if h.CmdLen != 0 || h.BodyLen != 0 || h.MetaLen > PreauthMetaMax {
			return Header{}, newProtocolError(ErrCodeFrameTooLarge, "ERR_FRAME_TOO_LARGE", "未认证态帧载荷超限")
		}
	} else if ch != ChannelUnknown && !OpAllowedOnChannel(h.Op, ch) {
		return Header{}, newProtocolError(ErrCodeWrongChannel, "ERR_WRONG_CHANNEL", fmt.Sprintf("操作码 0x%04x 不允许在 %s 通道传输", h.Op, ch))
	}

	// 使用 uint64 求和杜绝 uint32 回绕溢出
	total := uint64(h.CmdLen) + uint64(h.MetaLen) + uint64(h.BodyLen)
	if total > MaxPayloadLen {
		return Header{}, newProtocolError(ErrCodeFrameTooLarge, "ERR_FRAME_TOO_LARGE", "帧总载荷长度超过上限")
	}
	return h, nil
}

// EncodeFrame 将 Frame 编码为完整 AMS1 二进制帧（48B 头 + cmd + meta JSON + body）。
func EncodeFrame(f Frame) ([]byte, error) {
	if strings.IndexByte(f.Cmd, 0) >= 0 {
		return nil, newProtocolError(ErrCodeProtocol, "ERR_PROTOCOL", "cmd 禁止包含 NUL 字节")
	}
	if (f.Flags &^ FlagKnownMask) != 0 {
		return nil, newProtocolError(ErrCodeProtocol, "ERR_PROTOCOL", fmt.Sprintf("包含未知 flags 位: 0x%x", f.Flags))
	}
	var metaBytes []byte
	if len(f.Meta) > 0 {
		var err error
		metaBytes, err = json.Marshal(f.Meta)
		if err != nil {
			return nil, newProtocolError(ErrCodeProtocol, "ERR_PROTOCOL", fmt.Sprintf("序列化 meta 失败: %v", err))
		}
	}

	cmdLen := uint64(len(f.Cmd))
	metaLen := uint64(len(metaBytes))
	bodyLen := uint64(len(f.Body))
	if cmdLen > uint64(MaxCmdLen) || metaLen > uint64(MaxMetaLen) || bodyLen > uint64(MaxBodyLen) {
		return nil, newProtocolError(ErrCodeFrameTooLarge, "ERR_FRAME_TOO_LARGE", "编码帧单段载荷超限")
	}
	if cmdLen+metaLen+bodyLen > MaxPayloadLen {
		return nil, newProtocolError(ErrCodeFrameTooLarge, "ERR_FRAME_TOO_LARGE", "编码帧总载荷超限")
	}

	total := HeaderBytes + int(cmdLen) + int(metaLen) + int(bodyLen)
	out := make([]byte, total)
	hdr := Header{
		Version:   ProtoVersion,
		Op:        f.Op,
		Flags:     f.Flags,
		Status:    f.Status,
		RequestID: f.RequestID,
		Seq:       f.Seq,
		CmdLen:    uint32(cmdLen),
		MetaLen:   uint32(metaLen),
		BodyLen:   uint32(bodyLen),
		Reserved:  0,
	}
	if err := EncodeHeader(hdr, out[:HeaderBytes]); err != nil {
		return nil, err
	}
	off := HeaderBytes
	if cmdLen > 0 {
		copy(out[off:], f.Cmd)
		off += int(cmdLen)
	}
	if metaLen > 0 {
		copy(out[off:], metaBytes)
		off += int(metaLen)
	}
	if bodyLen > 0 {
		copy(out[off:], f.Body)
	}
	return out, nil
}

// FrameDecoder 是面向流式传输（Pipe / UDS / net.Conn）的 AMS1 有状态解帧器。
// 关键安全不变量：未认证态下每次 Push() 最多吐出 1 帧，调用方在完成 AUTH_OK 校验后
// 必须先 SetAuthenticated(true) 再调用 Drain()，防止 AUTH_OK 与后续 STATE_UPDATE 同包粘包被误杀。
type FrameDecoder struct {
	role          Role
	channel       Channel
	authenticated bool
	buf           []byte
	off           int
	currentHeader *Header
}

// NewFrameDecoder 创建不限定通道的 AMS1 流式解帧器。
func NewFrameDecoder(role Role) *FrameDecoder {
	return &FrameDecoder{role: role, channel: ChannelUnknown}
}

// NewChannelFrameDecoder 创建绑定通道白名单检查的 AMS1 流式解帧器。
func NewChannelFrameDecoder(role Role, ch Channel) *FrameDecoder {
	return &FrameDecoder{role: role, channel: ch}
}

// SetAuthenticated 切换认证状态；客户端验证 AUTH_OK 后应设为 true 再调用 Drain()。
func (d *FrameDecoder) SetAuthenticated(v bool) {
	d.authenticated = v
}

// Authenticated 返回当前解帧器是否处于已认证状态。
func (d *FrameDecoder) Authenticated() bool {
	return d.authenticated
}

// Buffered 返回当前尚未消费的缓冲字节数。
func (d *FrameDecoder) Buffered() int {
	return len(d.buf) - d.off
}

// Reset 清空解帧器内部缓冲与半帧状态。
func (d *FrameDecoder) Reset() {
	d.buf = nil
	d.off = 0
	d.currentHeader = nil
}

func (d *FrameDecoder) maxPendingBytes() uint64 {
	if d.authenticated {
		return uint64(HeaderBytes) + MaxPayloadLen*2
	}
	return uint64(HeaderBytes) + uint64(PreauthMetaMax)*2
}

// Push 喂入一段原始字节流，返回本次解码出的完整帧列表。
// 当 !Authenticated() 时最多返回 1 帧，剩余字节保留在缓冲区等待 SetAuthenticated(true) + Drain()。
func (d *FrameDecoder) Push(chunk []byte) ([]Frame, error) {
	maxPending := d.maxPendingBytes()
	pending := uint64(len(d.buf) - d.off)
	chunkLen := uint64(len(chunk))
	if chunkLen > maxPending || pending > maxPending || chunkLen > maxPending-pending {
		d.Reset()
		return nil, newProtocolError(ErrCodeFrameTooLarge, "ERR_FRAME_TOO_LARGE", "接收缓冲区超过上限")
	}

	if len(chunk) > 0 {
		// 仅在追加会扩容且存在已消费前缀时压缩缓冲，维持均摊 O(N) 性能
		if d.off > 0 && len(d.buf)+len(chunk) > cap(d.buf) {
			n := copy(d.buf, d.buf[d.off:])
			d.buf = d.buf[:n]
			d.off = 0
		}
		d.buf = append(d.buf, chunk...)
	}

	if d.Buffered() == 0 {
		return nil, nil
	}

	var frames []Frame
	for {
		avail := d.buf[d.off:]
		if d.currentHeader == nil {
			if len(avail) < HeaderBytes {
				break
			}
			h, err := DecodeHeaderOnChannel(avail[:HeaderBytes], d.role, d.channel, d.authenticated)
			if err != nil {
				d.Reset()
				return nil, err
			}
			d.currentHeader = &h
		}

		h := *d.currentHeader
		total := HeaderBytes + int(h.CmdLen) + int(h.MetaLen) + int(h.BodyLen)
		if len(avail) < total {
			break
		}

		cmdStart := HeaderBytes
		cmdEnd := cmdStart + int(h.CmdLen)
		cmdSlice := avail[cmdStart:cmdEnd]
		if bytes.IndexByte(cmdSlice, 0) >= 0 {
			d.Reset()
			return nil, newProtocolError(ErrCodeProtocol, "ERR_PROTOCOL", "cmd 包含非法 NUL 字节")
		}

		metaStart := cmdEnd
		metaEnd := metaStart + int(h.MetaLen)
		meta := make(map[string]any)
		if h.MetaLen > 0 {
			var parsed any
			if err := json.Unmarshal(avail[metaStart:metaEnd], &parsed); err != nil {
				d.Reset()
				return nil, newProtocolError(ErrCodeProtocol, "ERR_PROTOCOL", fmt.Sprintf("meta 不是合法 JSON: %v", err))
			}
			obj, ok := parsed.(map[string]any)
			if !ok || obj == nil {
				d.Reset()
				return nil, newProtocolError(ErrCodeProtocol, "ERR_PROTOCOL", "meta 必须是 JSON Object，拒绝数组/标量/null")
			}
			meta = obj
		}

		bodyStart := metaEnd
		body := make([]byte, int(h.BodyLen))
		copy(body, avail[bodyStart:total])

		frames = append(frames, Frame{
			Op:        h.Op,
			Flags:     h.Flags,
			Status:    h.Status,
			RequestID: h.RequestID,
			Seq:       h.Seq,
			Cmd:       string(cmdSlice),
			Meta:      meta,
			Body:      body,
		})

		d.off += total
		d.currentHeader = nil
		if d.off == len(d.buf) {
			if cap(d.buf) > 64*1024 {
				// 大帧消费完后释放底层大切片，避免常驻内存膨胀
				d.buf = nil
			} else {
				d.buf = d.buf[:0]
			}
			d.off = 0
		} else if d.off >= cap(d.buf)/2 {
			n := copy(d.buf, d.buf[d.off:])
			d.buf = d.buf[:n]
			d.off = 0
		}

		// 核心防粘包不变量：未认证态下每次 Push 仅吐出 1 帧
		if !d.authenticated {
			break
		}
	}

	return frames, nil
}

// Drain 冲刷缓冲区中已就绪的剩余帧（常在客户端 SetAuthenticated(true) 后立即调用）。
func (d *FrameDecoder) Drain() ([]Frame, error) {
	return d.Push(nil)
}

func metaString(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	s, ok := v.(string)
	if ok {
		return s
	}
	return ""
}

func metaBool(m map[string]any, key string) bool {
	if m == nil {
		return false
	}
	v, ok := m[key]
	if !ok || v == nil {
		return false
	}
	b, ok := v.(bool)
	return ok && b
}

func metaInt64(m map[string]any, key string, fallback int64) int64 {
	if m == nil {
		return fallback
	}
	v, ok := m[key]
	if !ok || v == nil {
		return fallback
	}
	switch n := v.(type) {
	case float64:
		return int64(n)
	case int64:
		return n
	case int:
		return int64(n)
	case uint64:
		return int64(n)
	case uint32:
		return int64(n)
	case int32:
		return int64(n)
	case json.Number:
		if parsed, err := n.Int64(); err == nil {
			return parsed
		}
	}
	return fallback
}

func metaUint64(m map[string]any, key string) (uint64, bool) {
	if m == nil {
		return 0, false
	}
	v, ok := m[key]
	if !ok || v == nil {
		return 0, false
	}
	switch n := v.(type) {
	case float64:
		if n < 0 {
			return 0, false
		}
		return uint64(n), true
	case int64:
		if n < 0 {
			return 0, false
		}
		return uint64(n), true
	case int:
		if n < 0 {
			return 0, false
		}
		return uint64(n), true
	case uint64:
		return n, true
	case uint32:
		return uint64(n), true
	case json.Number:
		if parsed, err := n.Int64(); err == nil && parsed >= 0 {
			return uint64(parsed), true
		}
	}
	return 0, false
}
