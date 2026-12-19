package highway

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"

	"obrt/internal/protocol/msf/pb"
)

const (
	// FrameStart 为 Highway 二进制帧起始魔数 '('。
	FrameStart byte = 0x28
	// FrameEnd 为 Highway 二进制帧结束魔数 ')'。
	FrameEnd byte = 0x29
	// HeaderOverhead 为固定帧封装开销：1B(0x28) + 4B(headLen) + 4B(bodyLen) + 1B(0x29)。
	HeaderOverhead = 10

	// MaxHeadBytes 为 Highway 帧头默认上限（64 KiB）。
	MaxHeadBytes uint32 = 64 << 10
	// MaxBodyBytes 为 Highway 帧体默认上限（16 MiB）。
	MaxBodyBytes uint32 = 16 << 20
	// MaxRespBytes 为 Highway HTTP 响应体读取上限（1 MiB）。
	MaxRespBytes int64 = 1 << 20

	// DefaultAppID 为 NTQQ Highway DataHighwayHead 默认 appId。
	DefaultAppID uint32 = 1600001604
	// DefaultDataFlag 为 NTQQ Highway DataHighwayHead 默认 dataFlag。
	DefaultDataFlag uint32 = 16
	// DefaultCommand 为 NTQQ Highway 分片上传默认命令名。
	DefaultCommand = "PicUp.DataUp"
	// DefaultLocaleID 为 NTQQ Highway 默认区域码（zh-CN）。
	DefaultLocaleID uint32 = 2052
)

// ErrorCode 标识 Highway 模块的错误分类。
type ErrorCode string

const (
	ErrCodeFrame   ErrorCode = "ERR_HIGHWAY_FRAME"
	ErrCodeSSRF    ErrorCode = "ERR_HIGHWAY_SSRF"
	ErrCodeUpload  ErrorCode = "ERR_HIGHWAY_UPLOAD"
	ErrCodeSession ErrorCode = "ERR_HIGHWAY_SESSION"
)

var (
	// ErrFrame 表示 Highway 二进制帧或头部 Protobuf 编解码错误。
	ErrFrame = errors.New("highway: frame error")
	// ErrSSRF 表示 Highway 端点或下载目标命中 SSRF 防护策略。
	ErrSSRF = errors.New("highway: ssrf blocked")
	// ErrUpload 表示 Highway 分块上传过程失败。
	ErrUpload = errors.New("highway: upload error")
	// ErrSession 表示 Highway 会话票据缺失、非法或拉取失败。
	ErrSession = errors.New("highway: session error")
)

// Error 描述结构化的 Highway 协议或传输错误，支持 errors.Is 匹配哨兵错误。
type Error struct {
	Code      ErrorCode
	Msg       string
	ErrorCode uint32
	RetCode   uint32
	Offset    int64
	HasOffset bool
	Cause     error
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	if e.Cause != nil {
		return fmt.Sprintf("%s: %s: %v", e.Code, e.Msg, e.Cause)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Msg)
}

func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

func (e *Error) Is(target error) bool {
	if e == nil {
		return false
	}
	switch target {
	case ErrFrame:
		return e.Code == ErrCodeFrame
	case ErrSSRF:
		return e.Code == ErrCodeSSRF
	case ErrUpload:
		return e.Code == ErrCodeUpload
	case ErrSession:
		return e.Code == ErrCodeSession
	default:
		return false
	}
}

func newError(code ErrorCode, msg string) *Error {
	return &Error{Code: code, Msg: msg}
}

func wrapError(code ErrorCode, msg string, cause error) *Error {
	return &Error{Code: code, Msg: msg, Cause: cause}
}

// FrameOptions 控制 Highway 二进制帧编解码的上限与尾随字节策略。
type FrameOptions struct {
	MaxHeadLen    uint32
	MaxBodyLen    uint32
	AllowTrailing bool
}

// DecodedFrame 表示解出的 Highway 帧头、帧体与消耗字节数。
type DecodedFrame struct {
	Head          []byte
	Body          []byte
	BytesConsumed int
}

func resolveFrameLimits(opts *FrameOptions) (maxHead, maxBody uint32, allowTrailing bool) {
	maxHead = MaxHeadBytes
	maxBody = MaxBodyBytes
	if opts == nil {
		return maxHead, maxBody, false
	}
	if opts.MaxHeadLen > 0 {
		maxHead = opts.MaxHeadLen
	}
	if opts.MaxBodyLen > 0 {
		maxBody = opts.MaxBodyLen
	}
	return maxHead, maxBody, opts.AllowTrailing
}

// EncodeFrame 按 `0x28 [headLen:u32be] [bodyLen:u32be] [head] [body] 0x29` 精确格式编码 Highway 帧。
func EncodeFrame(head, body []byte, opts *FrameOptions) ([]byte, error) {
	maxHead, maxBody, _ := resolveFrameLimits(opts)
	headLen := uint64(len(head))
	bodyLen := uint64(len(body))
	if headLen > uint64(maxHead) {
		return nil, newError(ErrCodeFrame, fmt.Sprintf("Highway 帧头长度超出上限 (%d > %d)", headLen, maxHead))
	}
	if bodyLen > uint64(maxBody) {
		return nil, newError(ErrCodeFrame, fmt.Sprintf("Highway 帧体长度超出上限 (%d > %d)", bodyLen, maxBody))
	}
	totalU64 := uint64(HeaderOverhead) + headLen + bodyLen
	if totalU64 > uint64(math.MaxInt) {
		return nil, newError(ErrCodeFrame, "Highway 帧总长度溢出")
	}

	out := make([]byte, int(totalU64))
	out[0] = FrameStart
	binary.BigEndian.PutUint32(out[1:5], uint32(headLen))
	binary.BigEndian.PutUint32(out[5:9], uint32(bodyLen))
	copy(out[9:], head)
	copy(out[9+len(head):], body)
	out[len(out)-1] = FrameEnd
	return out, nil
}

// DecodeFrame 解码 Highway 二进制帧：先校验单段上限再按减法校验剩余长度，杜绝 uint32/int 溢出，
// 并严格校验起止魔数 `0x28`/`0x29` 与深拷贝输出切片。
func DecodeFrame(raw []byte, opts *FrameOptions) (*DecodedFrame, error) {
	if len(raw) < HeaderOverhead {
		return nil, newError(ErrCodeFrame, fmt.Sprintf("Highway 帧截断 (%d < %d)", len(raw), HeaderOverhead))
	}
	if raw[0] != FrameStart {
		return nil, newError(ErrCodeFrame, fmt.Sprintf("Highway 起始魔数非法: 0x%02x", raw[0]))
	}

	maxHead, maxBody, allowTrailing := resolveFrameLimits(opts)
	headLen := binary.BigEndian.Uint32(raw[1:5])
	bodyLen := binary.BigEndian.Uint32(raw[5:9])

	// 先分别校验单段上限，再使用无符号减法校验剩余载荷，彻底避免 uint32/int 加法溢出。
	if headLen > maxHead {
		return nil, newError(ErrCodeFrame, fmt.Sprintf("Highway 帧头长度超出上限 (%d > %d)", headLen, maxHead))
	}
	if bodyLen > maxBody {
		return nil, newError(ErrCodeFrame, fmt.Sprintf("Highway 帧体长度超出上限 (%d > %d)", bodyLen, maxBody))
	}
	avail := uint64(len(raw) - HeaderOverhead)
	if uint64(headLen) > avail || uint64(bodyLen) > avail-uint64(headLen) {
		return nil, newError(ErrCodeFrame, fmt.Sprintf("Highway 帧载荷截断 (need head=%d body=%d, avail=%d)", headLen, bodyLen, avail))
	}

	totalLen := HeaderOverhead + int(headLen) + int(bodyLen)
	if raw[totalLen-1] != FrameEnd {
		return nil, newError(ErrCodeFrame, fmt.Sprintf("Highway 结束魔数非法: 0x%02x", raw[totalLen-1]))
	}
	if !allowTrailing && totalLen != len(raw) {
		return nil, newError(ErrCodeFrame, fmt.Sprintf("Highway 帧存在尾随冗余字节 (%d)", len(raw)-totalLen))
	}

	head := make([]byte, int(headLen))
	copy(head, raw[9:9+int(headLen)])
	body := make([]byte, int(bodyLen))
	copy(body, raw[9+int(headLen):9+int(headLen)+int(bodyLen)])
	return &DecodedFrame{
		Head:          head,
		Body:          body,
		BytesConsumed: totalLen,
	}, nil
}

// ============================================================================
// Highway Protobuf 头部结构与编解码
// ============================================================================

// DataHighwayHead 对应 Highway 请求/响应基础头（f1..f10）。
type DataHighwayHead struct {
	Version    uint32
	UIN        string
	Command    string
	Seq        uint32
	RetryTimes uint32
	AppID      uint32
	DataFlag   uint32
	CommandID  uint32
	BuildVer   []byte
	LocaleID   uint32
	HasLocale  bool
}

// SegHead 对应 Highway 分片头（实机字段号：f1..f6, f8..f13；f7 不得占用）。
type SegHead struct {
	ServiceID     uint32
	HasServiceID  bool
	FileSize      uint64
	DataOffset    uint64
	DataLength    uint32
	RetCode       uint32
	HasRetCode    bool
	ServiceTicket []byte
	MD5           []byte
	FileMD5       []byte
	CacheAddr     uint32
	HasCacheAddr  bool
	QueryTimes    uint32
	HasQueryTimes bool
	UpdateCacheIP uint32
	HasUpdateIP   bool
	CachePort     uint32
	HasCachePort  bool
}

// LoginSigHead 对应 ReqDataHighwayHead.f5 可选登录签名头。
type LoginSigHead struct {
	LoginSigType uint32
	LoginSig     []byte
}

// ReqDataHighwayHead 对应 Highway 请求帧头（f1..f5）。
type ReqDataHighwayHead struct {
	MsgBaseHead        DataHighwayHead
	MsgSegHead         *SegHead
	BytesReqExtendInfo []byte
	Timestamp          uint64
	HasTimestamp       bool
	MsgLoginSigHead    *LoginSigHead
}

// RespDataHighwayHead 对应 Highway 响应帧头（f1..f10）。
type RespDataHighwayHead struct {
	MsgBaseHead        *DataHighwayHead
	MsgSegHead         *SegHead
	ErrorCode          uint32
	AllowRetry         uint32
	CacheCost          uint32
	HasCacheCost       bool
	HTCost             uint32
	HasHTCost          bool
	BytesRspExtendInfo []byte
	Timestamp          uint64
	HasTimestamp       bool
	Range              uint64
	HasRange           bool
	IsReset            uint32
}

// EncodeDataHighwayHead 编码 DataHighwayHead。
func EncodeDataHighwayHead(h DataHighwayHead) []byte {
	ver := h.Version
	if ver == 0 {
		ver = 1
	}
	cmd := h.Command
	if cmd == "" {
		cmd = DefaultCommand
	}
	appID := h.AppID
	if appID == 0 {
		appID = DefaultAppID
	}
	dataFlag := h.DataFlag
	if dataFlag == 0 {
		dataFlag = DefaultDataFlag
	}

	w := pb.NewWriter().
		Varint(1, uint64(ver)).
		String(2, h.UIN).
		String(3, cmd).
		Varint(4, uint64(h.Seq)).
		Varint(5, uint64(h.RetryTimes)).
		Varint(6, uint64(appID)).
		Varint(7, uint64(dataFlag)).
		Varint(8, uint64(h.CommandID))
	if len(h.BuildVer) > 0 {
		w.BytesField(9, h.BuildVer)
	}
	if h.HasLocale || h.LocaleID != 0 {
		loc := h.LocaleID
		if loc == 0 {
			loc = DefaultLocaleID
		}
		w.Varint(10, uint64(loc))
	}
	return w.Bytes()
}

// DecodeDataHighwayHead 解码 DataHighwayHead。
func DecodeDataHighwayHead(buf []byte) (*DataHighwayHead, error) {
	m, err := pb.Decode(buf)
	if err != nil {
		return nil, wrapError(ErrCodeFrame, "解码 DataHighwayHead 失败", err)
	}
	out := &DataHighwayHead{}
	if v, ok := m.Uint32(1); ok {
		out.Version = v
	}
	if v, ok := m.String(2); ok {
		out.UIN = v
	}
	if v, ok := m.String(3); ok {
		out.Command = v
	}
	if v, ok := m.Uint32(4); ok {
		out.Seq = v
	}
	if v, ok := m.Uint32(5); ok {
		out.RetryTimes = v
	}
	if v, ok := m.Uint32(6); ok {
		out.AppID = v
	}
	if v, ok := m.Uint32(7); ok {
		out.DataFlag = v
	}
	if v, ok := m.Uint32(8); ok {
		out.CommandID = v
	}
	if b, ok := m.Bytes(9); ok {
		out.BuildVer = cloneBytes(b)
	}
	if v, ok := m.Uint32(10); ok {
		out.LocaleID = v
		out.HasLocale = true
	}
	return out, nil
}

// EncodeSegHead 编码 SegHead（严格对应实机抓包字段号：f6=serviceTicket, f8=md5, f9=fileMd5, f10..f13；f7 留空）。
func EncodeSegHead(s SegHead) []byte {
	w := pb.NewWriter()
	if s.HasServiceID || s.ServiceID != 0 {
		w.Varint(1, uint64(s.ServiceID))
	}
	w.Varint(2, s.FileSize).
		Varint(3, s.DataOffset).
		Varint(4, uint64(s.DataLength))
	if s.HasRetCode || s.RetCode != 0 {
		w.Varint(5, uint64(s.RetCode))
	}
	if len(s.ServiceTicket) > 0 {
		w.BytesField(6, s.ServiceTicket)
	}
	if len(s.MD5) > 0 {
		w.BytesField(8, s.MD5)
	}
	if len(s.FileMD5) > 0 {
		w.BytesField(9, s.FileMD5)
	}
	if s.HasCacheAddr || s.CacheAddr != 0 {
		w.Varint(10, uint64(s.CacheAddr))
	}
	if s.HasQueryTimes || s.QueryTimes != 0 {
		w.Varint(11, uint64(s.QueryTimes))
	}
	if s.HasUpdateIP || s.UpdateCacheIP != 0 {
		w.Varint(12, uint64(s.UpdateCacheIP))
	}
	if s.HasCachePort || s.CachePort != 0 {
		w.Varint(13, uint64(s.CachePort))
	}
	return w.Bytes()
}

// DecodeSegHead 解码 SegHead。
func DecodeSegHead(buf []byte) (*SegHead, error) {
	m, err := pb.Decode(buf)
	if err != nil {
		return nil, wrapError(ErrCodeFrame, "解码 SegHead 失败", err)
	}
	out := &SegHead{}
	if v, ok := m.Uint32(1); ok {
		out.ServiceID = v
		out.HasServiceID = true
	}
	if v, ok := m.Uint64(2); ok {
		out.FileSize = v
	}
	if v, ok := m.Uint64(3); ok {
		out.DataOffset = v
	}
	if v, ok := m.Uint32(4); ok {
		out.DataLength = v
	}
	if v, ok := m.Uint32(5); ok {
		out.RetCode = v
		out.HasRetCode = true
	}
	if b, ok := m.Bytes(6); ok {
		out.ServiceTicket = cloneBytes(b)
	}
	if b, ok := m.Bytes(8); ok {
		out.MD5 = cloneBytes(b)
	}
	if b, ok := m.Bytes(9); ok {
		out.FileMD5 = cloneBytes(b)
	}
	if v, ok := m.Uint32(10); ok {
		out.CacheAddr = v
		out.HasCacheAddr = true
	}
	if v, ok := m.Uint32(11); ok {
		out.QueryTimes = v
		out.HasQueryTimes = true
	}
	if v, ok := m.Uint32(12); ok {
		out.UpdateCacheIP = v
		out.HasUpdateIP = true
	}
	if v, ok := m.Uint32(13); ok {
		out.CachePort = v
		out.HasCachePort = true
	}
	return out, nil
}

// EncodeReqDataHighwayHead 编码 ReqDataHighwayHead。
func EncodeReqDataHighwayHead(req ReqDataHighwayHead) []byte {
	w := pb.NewWriter().BytesField(1, EncodeDataHighwayHead(req.MsgBaseHead))
	if req.MsgSegHead != nil {
		w.BytesField(2, EncodeSegHead(*req.MsgSegHead))
	}
	if len(req.BytesReqExtendInfo) > 0 {
		w.BytesField(3, req.BytesReqExtendInfo)
	}
	if req.HasTimestamp || req.Timestamp != 0 {
		w.Varint(4, req.Timestamp)
	}
	if req.MsgLoginSigHead != nil {
		sigType := req.MsgLoginSigHead.LoginSigType
		if sigType == 0 {
			sigType = 8
		}
		w.Message(5, func(ls *pb.Writer) {
			ls.Varint(1, uint64(sigType)).BytesField(2, req.MsgLoginSigHead.LoginSig)
		})
	}
	return w.Bytes()
}

// DecodeReqDataHighwayHead 解码 ReqDataHighwayHead。
func DecodeReqDataHighwayHead(buf []byte) (*ReqDataHighwayHead, error) {
	m, err := pb.Decode(buf)
	if err != nil {
		return nil, wrapError(ErrCodeFrame, "解码 ReqDataHighwayHead 失败", err)
	}
	baseBytes, ok := m.Bytes(1)
	if !ok {
		return nil, newError(ErrCodeFrame, "ReqDataHighwayHead 缺少 msgBaseHead")
	}
	baseHead, err := DecodeDataHighwayHead(baseBytes)
	if err != nil {
		return nil, err
	}
	out := &ReqDataHighwayHead{
		MsgBaseHead: *baseHead,
	}
	if segBytes, ok := m.Bytes(2); ok {
		segHead, err := DecodeSegHead(segBytes)
		if err != nil {
			return nil, err
		}
		out.MsgSegHead = segHead
	}
	if ext, ok := m.Bytes(3); ok {
		out.BytesReqExtendInfo = cloneBytes(ext)
	}
	if ts, ok := m.Uint64(4); ok {
		out.Timestamp = ts
		out.HasTimestamp = true
	}
	if m.Has(5) {
		lsMap, err := m.Message(5)
		if err != nil {
			return nil, wrapError(ErrCodeFrame, "解码 LoginSigHead 失败", err)
		}
		if lsMap != nil {
			sigType, _ := lsMap.Uint32(1)
			sigBytes, _ := lsMap.Bytes(2)
			out.MsgLoginSigHead = &LoginSigHead{
				LoginSigType: sigType,
				LoginSig:     cloneBytes(sigBytes),
			}
		}
	}
	return out, nil
}

// EncodeRespDataHighwayHead 编码 RespDataHighwayHead。
func EncodeRespDataHighwayHead(resp RespDataHighwayHead) []byte {
	w := pb.NewWriter()
	if resp.MsgBaseHead != nil {
		w.BytesField(1, EncodeDataHighwayHead(*resp.MsgBaseHead))
	}
	if resp.MsgSegHead != nil {
		w.BytesField(2, EncodeSegHead(*resp.MsgSegHead))
	}
	w.Varint(3, uint64(resp.ErrorCode)).
		Varint(4, uint64(resp.AllowRetry))
	if resp.HasCacheCost || resp.CacheCost != 0 {
		w.Varint(5, uint64(resp.CacheCost))
	}
	if resp.HasHTCost || resp.HTCost != 0 {
		w.Varint(6, uint64(resp.HTCost))
	}
	if len(resp.BytesRspExtendInfo) > 0 {
		w.BytesField(7, resp.BytesRspExtendInfo)
	}
	if resp.HasTimestamp || resp.Timestamp != 0 {
		w.Varint(8, resp.Timestamp)
	}
	if resp.HasRange || resp.Range != 0 {
		w.Varint(9, resp.Range)
	}
	w.Varint(10, uint64(resp.IsReset))
	return w.Bytes()
}

// DecodeRespDataHighwayHead 解码 RespDataHighwayHead。
func DecodeRespDataHighwayHead(buf []byte) (*RespDataHighwayHead, error) {
	m, err := pb.Decode(buf)
	if err != nil {
		return nil, wrapError(ErrCodeFrame, "解码 RespDataHighwayHead 失败", err)
	}
	out := &RespDataHighwayHead{}
	if baseBytes, ok := m.Bytes(1); ok {
		bh, err := DecodeDataHighwayHead(baseBytes)
		if err != nil {
			return nil, err
		}
		out.MsgBaseHead = bh
	}
	if segBytes, ok := m.Bytes(2); ok {
		sh, err := DecodeSegHead(segBytes)
		if err != nil {
			return nil, err
		}
		out.MsgSegHead = sh
	}
	if v, ok := m.Uint32(3); ok {
		out.ErrorCode = v
	}
	if v, ok := m.Uint32(4); ok {
		out.AllowRetry = v
	}
	if v, ok := m.Uint32(5); ok {
		out.CacheCost = v
		out.HasCacheCost = true
	}
	if v, ok := m.Uint32(6); ok {
		out.HTCost = v
		out.HasHTCost = true
	}
	if ext, ok := m.Bytes(7); ok {
		out.BytesRspExtendInfo = cloneBytes(ext)
	}
	if v, ok := m.Uint64(8); ok {
		out.Timestamp = v
		out.HasTimestamp = true
	}
	if v, ok := m.Uint64(9); ok {
		out.Range = v
		out.HasRange = true
	}
	if v, ok := m.Uint32(10); ok {
		out.IsReset = v
	}
	return out, nil
}

func cloneBytes(b []byte) []byte {
	if len(b) == 0 {
		return nil
	}
	cp := make([]byte, len(b))
	copy(cp, b)
	return cp
}
