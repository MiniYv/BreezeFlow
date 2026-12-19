package highway

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha1"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"obrt/internal/netsec"
	"obrt/internal/protocol/msf/pb"
)

const (
	// DefaultChunkSize 为默认 Highway 分片大小（1 MiB）。
	DefaultChunkSize = 1024 * 1024
	// MinChunkSize 为最小允许分片大小（1 KiB）。
	MinChunkSize = 1024
	// MaxChunkSize 为最大允许分片大小（8 MiB）。
	MaxChunkSize = 8 * 1024 * 1024

	// DefaultSessionTTL 为 HttpConn.0x6ff_501 会话票据默认缓存 TTL（10 分钟）。
	DefaultSessionTTL = 10 * time.Minute
	// DefaultChunkTimeout 为单片 HTTP POST 默认超时时间。
	DefaultChunkTimeout = 30 * time.Second

	// MD510MLimit 为 QQ 离线/私聊文件前 10MB MD5 截断长度（10,002,432 字节）。
	MD510MLimit int64 = 10_002_432
	// MaxFileBytes 为单文件流式摘要与上传安全上限（2 GiB）。
	MaxFileBytes int64 = 2 << 30

	// MaxResets 为单端点允许触发 isReset 回退 offset=0 的最大次数。
	MaxResets = 2
	// MaxEndpointFailovers 为 offset==0 失败时最多尝试的候选安全节点数量。
	MaxEndpointFailovers = 3

	digestReadBufferBytes = 256 * 1024
)

// ServerEndpoint 表示一个 Highway HTTP(S) 上传节点。
type ServerEndpoint struct {
	IP          string
	Port        int
	Protocol    string // "http" 或 "https"；为空时按 Port==443 推断
	ServiceType uint32
	Family      int // 4 或 6
}

// Session 表示 HttpConn.0x6ff_501 下发的 Highway 会话票据与节点列表。
type Session struct {
	SigSession []byte
	SessionKey []byte
	Servers    []ServerEndpoint
	CreatedAt  time.Time
	ExpiresAt  time.Time
}

func cloneSession(s *Session) *Session {
	if s == nil {
		return nil
	}
	servers := make([]ServerEndpoint, len(s.Servers))
	copy(servers, s.Servers)
	return &Session{
		SigSession: cloneBytes(s.SigSession),
		SessionKey: cloneBytes(s.SessionKey),
		Servers:    servers,
		CreatedAt:  s.CreatedAt,
		ExpiresAt:  s.ExpiresAt,
	}
}

// ============================================================================
// IP 转换与 HttpConn.0x6ff_501 票据编解码
// ============================================================================

func parseStrictIPv4Bytes(ip string) ([4]byte, bool) {
	var out [4]byte
	s := strings.TrimSpace(ip)
	parts := strings.Split(s, ".")
	if len(parts) != 4 {
		return out, false
	}
	for i, part := range parts {
		if len(part) == 0 || len(part) > 3 {
			return out, false
		}
		if len(part) > 1 && part[0] == '0' {
			return out, false
		}
		val := 0
		for j := 0; j < len(part); j++ {
			c := part[j]
			if c < '0' || c > '9' {
				return out, false
			}
			val = val*10 + int(c-'0')
		}
		if val > 255 {
			return out, false
		}
		out[i] = byte(val)
	}
	return out, true
}

// IPv4ToUint32LE 将严格点分十进制 IPv4 转为小端 uint32（与 HttpConn.0x6ff_501 线格式一致）。
func IPv4ToUint32LE(ip string) (uint32, error) {
	b, ok := parseStrictIPv4Bytes(ip)
	if !ok {
		return 0, newError(ErrCodeFrame, fmt.Sprintf("无效 IPv4 地址: %s", ip))
	}
	return uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16 | uint32(b[3])<<24, nil
}

// Uint32LEToIPv4 将小端 uint32 转为标准点分十进制 IPv4 字符串。
func Uint32LEToIPv4(v uint32) string {
	return fmt.Sprintf("%d.%d.%d.%d", byte(v), byte(v>>8), byte(v>>16), byte(v>>24))
}

// IPv6BytesToString 将 16 字节大端 IPv6 字节串转为规范化 IPv6 字符串。
func IPv6BytesToString(b []byte) (string, error) {
	if len(b) != 16 {
		return "", newError(ErrCodeFrame, fmt.Sprintf("无效 IPv6 字节长度: %d", len(b)))
	}
	var raw [16]byte
	copy(raw[:], b)
	return netip.AddrFrom16(raw).String(), nil
}

// SessionRequest 描述 HttpConn.0x6ff_501 票据请求参数。
type SessionRequest struct {
	UIN          uint64
	AppID        uint32
	ServiceTypes []uint32
}

// EncodeHttpConn0x6ff501Request 编码 HttpConn.0x6ff_501 请求包（field 1281；serviceTypes 位于 f7）。
func EncodeHttpConn0x6ff501Request(req SessionRequest) []byte {
	appID := req.AppID
	if appID == 0 {
		appID = 16
	}
	services := req.ServiceTypes
	if len(services) == 0 {
		services = []uint32{1, 5, 10, 21}
	}
	return pb.NewWriter().Message(1281, func(sub *pb.Writer) {
		sub.Varint(1, req.UIN).
			Varint(2, 0).
			Varint(3, 16).
			Varint(4, uint64(appID)).
			Varint(5, 1)
		// 实机已证：0x6ff_501 重复 serviceType 位于 field 7（如 1/5/10/21）。
		for _, st := range services {
			sub.Varint(7, uint64(st))
		}
		sub.Varint(9, 2).
			Varint(10, 9).
			Varint(11, 8).
			Varint(12, 16).
			Varint(13, 1)
	}).Bytes()
}

// DecodeHttpConn0x6ff501Response 解码 HttpConn.0x6ff_501 响应（field 1281）。
func DecodeHttpConn0x6ff501Response(buf []byte, now time.Time, ttl time.Duration) (*Session, error) {
	root, err := pb.Decode(buf)
	if err != nil {
		return nil, wrapError(ErrCodeSession, "解码 HttpConn.0x6ff_501 响应失败", err)
	}
	if !root.Has(1281) {
		return nil, newError(ErrCodeSession, "HttpConn.0x6ff_501 响应缺少 0x501 子体")
	}
	sub, err := root.Message(1281)
	if err != nil || sub == nil {
		return nil, wrapError(ErrCodeSession, "HttpConn.0x6ff_501 响应 0x501 子体无效", err)
	}
	sigSession, ok := sub.Bytes(1)
	if !ok || len(sigSession) == 0 {
		return nil, newError(ErrCodeSession, "HttpConn.0x6ff_501 响应缺少 sigSession")
	}
	sessionKey, _ := sub.Bytes(2)

	groups, err := sub.Messages(3)
	if err != nil {
		return nil, wrapError(ErrCodeSession, "解析 HttpConn.0x6ff_501 节点分组失败", err)
	}
	var servers []ServerEndpoint
	for _, grp := range groups {
		if grp == nil {
			continue
		}
		serviceType, _ := grp.Uint32(1)
		v4List, err := grp.Messages(2)
		if err != nil {
			return nil, wrapError(ErrCodeSession, "解析 HttpConn.0x6ff_501 IPv4 节点失败", err)
		}
		for _, v4 := range v4List {
			if v4 == nil {
				continue
			}
			ipNum, ok := v4.Fixed32(2)
			if !ok {
				if u, ok2 := v4.Uint32(2); ok2 {
					ipNum, ok = u, true
				}
			}
			portU32, _ := v4.Uint32(3)
			if ok && ipNum != 0 && portU32 >= 1 && portU32 <= 65535 {
				proto := "http"
				if portU32 == 443 {
					proto = "https"
				}
				servers = append(servers, ServerEndpoint{
					IP:          Uint32LEToIPv4(ipNum),
					Port:        int(portU32),
					Protocol:    proto,
					ServiceType: serviceType,
					Family:      4,
				})
			}
		}

		v6List, err := grp.Messages(5)
		if err != nil {
			return nil, wrapError(ErrCodeSession, "解析 HttpConn.0x6ff_501 IPv6 节点失败", err)
		}
		for _, v6 := range v6List {
			if v6 == nil {
				continue
			}
			ipBytes, ok := v6.Bytes(2)
			portU32, _ := v6.Uint32(3)
			if ok && len(ipBytes) == 16 && portU32 >= 1 && portU32 <= 65535 {
				ipStr, err := IPv6BytesToString(ipBytes)
				if err != nil {
					continue
				}
				proto := "http"
				if portU32 == 443 {
					proto = "https"
				}
				servers = append(servers, ServerEndpoint{
					IP:          ipStr,
					Port:        int(portU32),
					Protocol:    proto,
					ServiceType: serviceType,
					Family:      6,
				})
			}
		}
	}

	if now.IsZero() {
		now = time.Now()
	}
	safeTTL := ttl
	if safeTTL <= 0 || safeTTL > DefaultSessionTTL {
		safeTTL = DefaultSessionTTL
	}
	if safeTTL < time.Second {
		safeTTL = time.Second
	}
	return &Session{
		SigSession: cloneBytes(sigSession),
		SessionKey: cloneBytes(sessionKey),
		Servers:    servers,
		CreatedAt:  now,
		ExpiresAt:  now.Add(safeTTL),
	}, nil
}

func endpointIsHTTPS(ep ServerEndpoint) bool {
	proto := strings.ToLower(strings.TrimSpace(ep.Protocol))
	if proto == "" {
		return ep.Port == 443
	}
	return proto == "https"
}

// SelectPreferredEndpoints 对 Highway 候选节点按优先级排序并去重：
// 1. 首选 serviceType == 10 && !https 的实机高频可用节点；
// 2. 其次其余 session 节点；
// 3. 最后补充 fallback 节点（例如 OIDB 上传响应自带的节点）。
func SelectPreferredEndpoints(servers []ServerEndpoint, fallback ...ServerEndpoint) []ServerEndpoint {
	out := make([]ServerEndpoint, 0, len(servers)+len(fallback))
	seen := make(map[string]struct{}, len(servers)+len(fallback))
	add := func(ep ServerEndpoint) {
		proto := strings.ToLower(strings.TrimSpace(ep.Protocol))
		if proto == "" {
			if ep.Port == 443 {
				proto = "https"
			} else {
				proto = "http"
			}
		}
		key := fmt.Sprintf("%s|%s|%d", proto, strings.TrimSpace(ep.IP), ep.Port)
		if _, exists := seen[key]; exists {
			return
		}
		seen[key] = struct{}{}
		out = append(out, ep)
	}

	for _, s := range servers {
		if s.ServiceType == 10 && !endpointIsHTTPS(s) {
			add(s)
		}
	}
	for _, s := range servers {
		add(s)
	}
	for _, s := range fallback {
		add(s)
	}
	return out
}

// ============================================================================
// SSRF 守卫与安全端点校验
// ============================================================================

// EndpointPolicy 控制 Highway 端点的网络访问安全策略。
// 零值默认 AllowPrivate=false，仅放行公网 IPv4/IPv6 字面量节点。
type EndpointPolicy struct {
	AllowPrivate bool
}

// CheckedEndpoint 表示已通过 SSRF 与格式校验的规范化 Highway 目标。
type CheckedEndpoint struct {
	URL          string
	NormalizedIP string
	Port         int
	Protocol     string
	Family       int
	Original     ServerEndpoint
}

// ValidateEndpoint 校验 Highway 节点必须为合法 IPv4/IPv6 字面量与合法端口/协议，
// 默认（policy.AllowPrivate=false）通过 netsec.IsPrivateOrReservedIP 拦截所有私网/回环/保留地址。
func ValidateEndpoint(ep ServerEndpoint, uin uint64, policy EndpointPolicy) (CheckedEndpoint, error) {
	proto := strings.ToLower(strings.TrimSpace(ep.Protocol))
	if proto == "" {
		if ep.Port == 443 {
			proto = "https"
		} else {
			proto = "http"
		}
	}
	if proto != "http" && proto != "https" {
		return CheckedEndpoint{}, newError(ErrCodeSSRF, fmt.Sprintf("不允许的 Highway 协议: %s", proto))
	}

	rawIP := strings.TrimSpace(ep.IP)
	if strings.HasPrefix(rawIP, "[") && strings.HasSuffix(rawIP, "]") {
		rawIP = rawIP[1 : len(rawIP)-1]
	}
	if rawIP == "" || strings.ContainsAny(rawIP, " \t\r\n%/@?#\\") {
		return CheckedEndpoint{}, newError(ErrCodeSSRF, fmt.Sprintf("Highway 目标必须为合法 IP 字面量: %q", truncateStr(rawIP, 64)))
	}

	var (
		addr   netip.Addr
		family int
	)
	if !strings.ContainsRune(rawIP, ':') {
		b4, ok := parseStrictIPv4Bytes(rawIP)
		if !ok {
			return CheckedEndpoint{}, newError(ErrCodeSSRF, fmt.Sprintf("Highway 目标必须为合法 IPv4 字面量: %q", truncateStr(rawIP, 64)))
		}
		addr = netip.AddrFrom4(b4)
		family = 4
	} else {
		parsed, err := netip.ParseAddr(rawIP)
		if err != nil || !parsed.IsValid() || !parsed.Is6() {
			return CheckedEndpoint{}, newError(ErrCodeSSRF, fmt.Sprintf("Highway 目标必须为合法 IPv6 字面量: %q", truncateStr(rawIP, 64)))
		}
		addr = parsed
		family = 6
	}

	if !policy.AllowPrivate {
		if netsec.IsPrivateOrReservedIP(rawIP) || netsec.IsPrivateOrReservedAddr(addr) {
			return CheckedEndpoint{}, newError(ErrCodeSSRF, fmt.Sprintf("Highway SSRF 策略拦截内网/保留 IP: %s", rawIP))
		}
	}

	if ep.Port < 1 || ep.Port > 65535 {
		return CheckedEndpoint{}, newError(ErrCodeSSRF, fmt.Sprintf("Highway 目标端口非法: %d", ep.Port))
	}
	if uin == 0 {
		return CheckedEndpoint{}, newError(ErrCodeUpload, "Highway 上传缺少合法 uin")
	}

	normIP := addr.String()
	hostPart := normIP
	if family == 6 {
		hostPart = "[" + normIP + "]"
	}
	// 实机抓包：PicUp.DataUp 使用 htcmd=0x6FF0087（0x6ff0082 仅用于 PicUp.Echo）。
	targetURL := fmt.Sprintf("%s://%s:%d/cgi-bin/httpconn?htcmd=0x6FF0087&uin=%d", proto, hostPart, ep.Port, uin)
	normalizedEP := ep
	normalizedEP.IP = normIP
	normalizedEP.Protocol = proto
	normalizedEP.Family = family

	return CheckedEndpoint{
		URL:          targetURL,
		NormalizedIP: normIP,
		Port:         ep.Port,
		Protocol:     proto,
		Family:       family,
		Original:     normalizedEP,
	}, nil
}

func truncateStr(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max]
}

func selectSafeEndpoints(primary *ServerEndpoint, list []ServerEndpoint, uin uint64, policy EndpointPolicy) ([]CheckedEndpoint, error) {
	candidates := make([]ServerEndpoint, 0, len(list)+1)
	if primary != nil {
		candidates = append(candidates, *primary)
	}
	candidates = append(candidates, list...)
	if len(candidates) == 0 {
		return nil, newError(ErrCodeSession, "缺少可用的 Highway 服务器端点")
	}

	safe := make([]CheckedEndpoint, 0, len(candidates))
	seen := make(map[string]struct{}, len(candidates))
	var lastErr error
	for _, cand := range candidates {
		checked, err := ValidateEndpoint(cand, uin, policy)
		if err != nil {
			lastErr = err
			continue
		}
		if _, dup := seen[checked.URL]; dup {
			continue
		}
		seen[checked.URL] = struct{}{}
		safe = append(safe, checked)
	}
	if len(safe) > 0 {
		return safe, nil
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, newError(ErrCodeSSRF, "所有 Highway 候选端点均被 SSRF 策略拦截")
}

// ============================================================================
// 单遍流式文件摘要：Size / MD5 / SHA1 / MD5_10M / SHA1Blocks
// ============================================================================

// FileDigests 保存单遍流式计算得到的完整媒体摘要。
type FileDigests struct {
	Size       int64
	MD5        [16]byte
	MD5Hex     string
	SHA1       [20]byte
	SHA1Hex    string
	MD510M     [16]byte
	SHA1Blocks [][]byte
}

// DigestOptions 控制 StreamFileDigestsWithOptions / ComputeFileDigests 的行为。
type DigestOptions struct {
	IncludeSha1Blocks bool
	Sha1BlockSize     int
	MaxFileBytes      int64
}

// StreamFileDigests 单遍流式扫描 io.Reader，同步计算 Size、MD5、SHA1、
// 前 10,002,432 字节 MD5_10M 以及 1 MiB 边界中间态 SHA1Blocks。
func StreamFileDigests(r io.Reader) (*FileDigests, error) {
	return StreamFileDigestsWithOptions(r, DigestOptions{
		IncludeSha1Blocks: true,
		Sha1BlockSize:     Sha1BlockSize,
		MaxFileBytes:      MaxFileBytes,
	})
}

// StreamFileDigestsWithOptions 按给定选项单遍流式计算 io.Reader 摘要。
func StreamFileDigestsWithOptions(r io.Reader, opts DigestOptions) (*FileDigests, error) {
	if r == nil {
		return nil, newError(ErrCodeUpload, "StreamFileDigests 收到 nil reader")
	}
	blockSize := opts.Sha1BlockSize
	if blockSize == 0 {
		blockSize = Sha1BlockSize
	}
	maxBytes := opts.MaxFileBytes
	if maxBytes <= 0 {
		maxBytes = MaxFileBytes
	}

	var sha1Acc *Sha1BlockDigestAccumulator
	if opts.IncludeSha1Blocks {
		var err error
		sha1Acc, err = NewSha1BlockDigestAccumulator(blockSize)
		if err != nil {
			return nil, wrapError(ErrCodeUpload, "初始化 SHA-1 分块累积器失败", err)
		}
	}

	md5Hash := md5.New()
	sha1Hash := sha1.New()
	md510mHash := md5.New()

	buf := make([]byte, digestReadBufferBytes)
	var totalSize int64
	var hashed10m int64

	for {
		n, rerr := r.Read(buf)
		if n > 0 {
			chunk := buf[:n]
			totalSize += int64(n)
			if totalSize > maxBytes {
				return nil, newError(ErrCodeUpload, fmt.Sprintf("文件读取体积超出安全上限 (%d > %d bytes)", totalSize, maxBytes))
			}
			_, _ = md5Hash.Write(chunk)
			_, _ = sha1Hash.Write(chunk)
			if sha1Acc != nil {
				if err := sha1Acc.Update(chunk); err != nil {
					return nil, wrapError(ErrCodeUpload, "更新 SHA-1 分块状态失败", err)
				}
			}
			if hashed10m < MD510MLimit {
				take := MD510MLimit - hashed10m
				if int64(n) < take {
					take = int64(n)
				}
				_, _ = md510mHash.Write(chunk[:int(take)])
				hashed10m += take
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				break
			}
			return nil, wrapError(ErrCodeUpload, "流式读取媒体摘要失败", rerr)
		}
	}

	var out FileDigests
	out.Size = totalSize
	copy(out.MD5[:], md5Hash.Sum(nil))
	out.MD5Hex = hex.EncodeToString(out.MD5[:])
	copy(out.SHA1[:], sha1Hash.Sum(nil))
	out.SHA1Hex = hex.EncodeToString(out.SHA1[:])
	copy(out.MD510M[:], md510mHash.Sum(nil))
	if sha1Acc != nil {
		out.SHA1Blocks = sha1Acc.Finish(out.SHA1[:])
	}
	return &out, nil
}

// ComputeFileDigests 单遍流式计算本地文件摘要；当文件体积 <= blockSize 时跳过纯 Go
// Sha1Stream 压缩以减少 CPU 开销，若读取期间文件增长至超过 blockSize 则自动补扫一次。
func ComputeFileDigests(filePath string, opts *DigestOptions) (*FileDigests, error) {
	eff := DigestOptions{
		IncludeSha1Blocks: true,
		Sha1BlockSize:     Sha1BlockSize,
		MaxFileBytes:      MaxFileBytes,
	}
	if opts != nil {
		eff.IncludeSha1Blocks = opts.IncludeSha1Blocks
		if opts.Sha1BlockSize != 0 {
			eff.Sha1BlockSize = opts.Sha1BlockSize
		}
		if opts.MaxFileBytes > 0 {
			eff.MaxFileBytes = opts.MaxFileBytes
		}
	}
	if eff.IncludeSha1Blocks && (eff.Sha1BlockSize <= 0 || eff.Sha1BlockSize%sha1CompressBlockBytes != 0) {
		return nil, newError(ErrCodeUpload, fmt.Sprintf("Sha1BlockSize 必须为正的 64 字节整数倍 (got %d)", eff.Sha1BlockSize))
	}

	st, err := os.Stat(filePath)
	if err != nil {
		return nil, wrapError(ErrCodeUpload, "获取媒体文件状态失败", err)
	}
	if !st.Mode().IsRegular() {
		return nil, newError(ErrCodeUpload, "待计算摘要的路径不是常规文件")
	}
	if st.Size() > eff.MaxFileBytes {
		return nil, newError(ErrCodeUpload, fmt.Sprintf("文件体积超出安全上限 (%d > %d bytes)", st.Size(), eff.MaxFileBytes))
	}

	runPass := func(enableAcc bool) (*FileDigests, error) {
		f, err := os.Open(filePath)
		if err != nil {
			return nil, wrapError(ErrCodeUpload, "打开媒体文件失败", err)
		}
		defer f.Close()
		passOpts := eff
		passOpts.IncludeSha1Blocks = enableAcc
		d, err := StreamFileDigestsWithOptions(f, passOpts)
		if err != nil {
			return nil, err
		}
		if !enableAcc && eff.IncludeSha1Blocks && d.Size <= int64(eff.Sha1BlockSize) {
			tail := make([]byte, Sha1DigestBytes)
			copy(tail, d.SHA1[:])
			d.SHA1Blocks = [][]byte{tail}
		}
		return d, nil
	}

	needStreamBlocks := eff.IncludeSha1Blocks && st.Size() > int64(eff.Sha1BlockSize)
	first, err := runPass(needStreamBlocks)
	if err != nil {
		return nil, err
	}
	// 兜底：stat 后文件在读取前增长至超过 blockSize 时补算精确中间态。
	if eff.IncludeSha1Blocks && len(first.SHA1Blocks) == 0 {
		return runPass(true)
	}
	return first, nil
}

// ============================================================================
// HTTP 传输层（基于 netsec.NewWebhookHTTPClient 禁重定向 + SSRF 防护）
// ============================================================================

// TransportMeta 携带单次 Highway 分片 HTTP POST 的上下文元数据。
type TransportMeta struct {
	Timeout  time.Duration
	Endpoint ServerEndpoint
	Offset   int64
	Length   int
	Seq      uint32
}

// TransportFunc 抽象 Highway 单片请求发送，默认实现基于 netsec.NewWebhookHTTPClient。
type TransportFunc func(ctx context.Context, targetURL string, frame []byte, meta TransportMeta) ([]byte, error)

// NewHTTPTransport 创建接入 netsec.NewWebhookHTTPClient 的 Highway HTTP 传输函数：
// POST application/octet-stream，禁用重定向，响应体严格限制在 MaxRespBytes (1 MiB) 内。
func NewHTTPTransport(policy EndpointPolicy, timeout time.Duration) TransportFunc {
	tr, _ := newHTTPTransportWithCloser(policy, timeout)
	return tr
}

func newHTTPTransportWithCloser(policy EndpointPolicy, timeout time.Duration) (TransportFunc, func()) {
	if timeout <= 0 {
		timeout = DefaultChunkTimeout
	}
	httpClient := netsec.NewWebhookHTTPClient(timeout, netsec.URLPolicy{
		AllowPrivate:   policy.AllowPrivate,
		AllowedSchemes: []string{"http", "https"},
	})
	tr := func(ctx context.Context, targetURL string, frame []byte, meta TransportMeta) ([]byte, error) {
		reqTimeout := meta.Timeout
		if reqTimeout <= 0 {
			reqTimeout = timeout
		}
		reqCtx := ctx
		var cancel context.CancelFunc
		if reqCtx == nil {
			reqCtx = context.Background()
		}
		if reqTimeout > 0 {
			reqCtx, cancel = context.WithTimeout(reqCtx, reqTimeout)
			defer cancel()
		}

		req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, targetURL, bytes.NewReader(frame))
		if err != nil {
			return nil, wrapError(ErrCodeUpload, "构造 Highway HTTP 请求失败", err)
		}
		req.Header.Set("Content-Type", "application/octet-stream")
		req.ContentLength = int64(len(frame))

		resp, err := httpClient.Do(req)
		if err != nil {
			return nil, wrapError(ErrCodeUpload, "Highway HTTP POST 请求失败", err)
		}
		defer resp.Body.Close()

		// NewWebhookHTTPClient 禁用重定向（返回 3xx 原响应），非 2xx 一律拒绝。
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			return nil, newError(ErrCodeUpload, fmt.Sprintf("Highway HTTP POST 失败 (%d %s)", resp.StatusCode, resp.Status))
		}
		if resp.ContentLength > MaxRespBytes {
			return nil, newError(ErrCodeUpload, fmt.Sprintf("Highway HTTP 响应超出上限 (%d > %d bytes)", resp.ContentLength, MaxRespBytes))
		}
		limited := io.LimitReader(resp.Body, MaxRespBytes+1)
		body, err := io.ReadAll(limited)
		if err != nil {
			return nil, wrapError(ErrCodeUpload, "读取 Highway HTTP 响应体失败", err)
		}
		if int64(len(body)) > MaxRespBytes {
			return nil, newError(ErrCodeUpload, fmt.Sprintf("Highway HTTP 响应体超出上限 (> %d bytes)", MaxRespBytes))
		}
		return body, nil
	}
	return tr, httpClient.CloseIdleConnections
}

// ============================================================================
// 1 MiB 复用缓冲流式分块上传 + 容错机制
// ============================================================================

// RefreshSessionFunc 为旧缓存 sigSession 在 offset==0 失败时的一次性刷新回调。
type RefreshSessionFunc func(ctx context.Context) (ticket []byte, endpoints []ServerEndpoint, err error)

// UploadParams 配置一次 Highway 流式分块上传。
// 数据源支持 FilePath 或 (ReaderAt + FileSize) 二选一。
type UploadParams struct {
	FilePath           string
	ReaderAt           io.ReaderAt
	FileSize           int64
	UIN                uint64
	CommandID          uint32
	Ticket             []byte
	Endpoint           *ServerEndpoint
	Endpoints          []ServerEndpoint
	ExtendInfo         []byte
	ChunkSize          int
	Command            string
	AppID              uint32
	DataFlag           uint32
	LoginSig           []byte
	ChunkTimeout       time.Duration
	MaxRetriesPerChunk int
	HasMaxRetries      bool // 为 true 时允许 MaxRetriesPerChunk=0；否则 0 回退默认值 2
	StartSeq           uint32
	Precomputed        *FileDigests
	Policy             EndpointPolicy
	Transport          TransportFunc
	RefreshSession     RefreshSessionFunc
}

// UploadResult 描述一次成功的 Highway 分块上传结果。
type UploadResult struct {
	FileSize       int64
	MD5            [16]byte
	MD5Hex         string
	SHA1           [20]byte
	SHA1Hex        string
	ChunksUploaded int
	Endpoint       ServerEndpoint
	RspExtendInfo  []byte
}

func randomStartSeq() uint32 {
	var b [4]byte
	if _, err := rand.Read(b[:]); err == nil {
		v := binary.BigEndian.Uint32(b[:]) & 0x7fffffff
		if v > 0 {
			return v
		}
	}
	return 1
}

func readExactAt(r io.ReaderAt, dst []byte, offset int64) error {
	filled := 0
	for filled < len(dst) {
		n, err := r.ReadAt(dst[filled:], offset+int64(filled))
		filled += n
		if err != nil {
			if errors.Is(err, io.EOF) && filled == len(dst) {
				return nil
			}
			return &Error{
				Code:      ErrCodeUpload,
				Msg:       fmt.Sprintf("文件在上传期间发生截断或读取失败 (offset=%d)", offset+int64(filled)),
				Offset:    offset + int64(filled),
				HasOffset: true,
				Cause:     err,
			}
		}
		if n == 0 {
			return &Error{
				Code:      ErrCodeUpload,
				Msg:       fmt.Sprintf("文件在上传期间发生空读截断 (offset=%d)", offset+int64(filled)),
				Offset:    offset + int64(filled),
				HasOffset: true,
			}
		}
	}
	return nil
}

// Upload 使用 1 MiB 复用缓冲执行 Highway 流式分块上传：
// - 打开文件或发起请求前强制通过 SSRF 校验；
// - isReset != 0 回退 offset=0（最多 2 次）；
// - 仅 offset == 0 失败时切换备用安全节点（最多 3 个）；
// - 若提供 RefreshSession 且首片（offset == 0）在全部候选节点均失败，触发一次刷新重试。
func Upload(ctx context.Context, params UploadParams) (*UploadResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	// 先执行 SSRF 端点过滤与参数校验（确保零文件读取、零传输触发）。
	safeEndpoints, err := selectSafeEndpoints(params.Endpoint, params.Endpoints, params.UIN, params.Policy)
	if err != nil {
		return nil, err
	}

	var (
		readerAt io.ReaderAt
		fileSize int64
		closer   io.Closer
	)

	digests := params.Precomputed
	if params.ReaderAt != nil {
		readerAt = params.ReaderAt
		fileSize = params.FileSize
		if digests == nil {
			if fileSize <= 0 {
				return nil, newError(ErrCodeUpload, "不能上传空文件或体积非法的文件")
			}
			sr := io.NewSectionReader(readerAt, 0, fileSize)
			digests, err = StreamFileDigestsWithOptions(sr, DigestOptions{
				IncludeSha1Blocks: false,
				MaxFileBytes:      MaxFileBytes,
			})
			if err != nil {
				return nil, err
			}
		}
		if fileSize <= 0 {
			fileSize = digests.Size
		}
		if fileSize != digests.Size {
			return nil, newError(ErrCodeUpload, "待上传数据流长度与摘要体积不一致")
		}
	} else {
		if strings.TrimSpace(params.FilePath) == "" {
			return nil, newError(ErrCodeUpload, "Highway 上传缺少 FilePath 或 ReaderAt")
		}
		if digests == nil {
			digests, err = ComputeFileDigests(params.FilePath, &DigestOptions{
				IncludeSha1Blocks: false,
				MaxFileBytes:      MaxFileBytes,
			})
			if err != nil {
				return nil, err
			}
		}
		f, oerr := os.Open(params.FilePath)
		if oerr != nil {
			return nil, wrapError(ErrCodeUpload, "打开待上传文件失败", oerr)
		}
		closer = f
		st, serr := f.Stat()
		if serr != nil || !st.Mode().IsRegular() || st.Size() != digests.Size {
			_ = f.Close()
			return nil, newError(ErrCodeUpload, "待上传文件不是常规文件或在上传前体积发生变化")
		}
		readerAt = f
		fileSize = digests.Size
	}
	if closer != nil {
		defer closer.Close()
	}

	if fileSize <= 0 || fileSize > MaxFileBytes {
		return nil, newError(ErrCodeUpload, "不能上传空文件或体积非法的文件")
	}

	chunkSize := params.ChunkSize
	if chunkSize <= 0 {
		chunkSize = DefaultChunkSize
	}
	if chunkSize < MinChunkSize {
		chunkSize = MinChunkSize
	}
	if chunkSize > MaxChunkSize {
		chunkSize = MaxChunkSize
	}

	maxRetries := 2
	if params.HasMaxRetries {
		maxRetries = params.MaxRetriesPerChunk
		if maxRetries < 0 {
			maxRetries = 0
		} else if maxRetries > 5 {
			maxRetries = 5
		}
	} else if params.MaxRetriesPerChunk > 0 {
		maxRetries = params.MaxRetriesPerChunk
		if maxRetries > 5 {
			maxRetries = 5
		}
	}

	chunkTimeout := params.ChunkTimeout
	if chunkTimeout <= 0 {
		chunkTimeout = DefaultChunkTimeout
	}

	transport := params.Transport
	if transport == nil {
		var closeIdle func()
		transport, closeIdle = newHTTPTransportWithCloser(params.Policy, chunkTimeout)
		defer closeIdle()
	}

	seq := params.StartSeq
	if seq == 0 {
		seq = randomStartSeq()
	}

	bufCap := chunkSize
	if int64(bufCap) > fileSize {
		bufCap = int(fileSize)
	}
	// 全程单块复用缓冲，恒定 <= 1 MiB（或配置 chunkSize）内存占用。
	chunkBuf := make([]byte, bufCap)

	runUpload := func(ticket []byte, endpoints []CheckedEndpoint) (*UploadResult, error) {
		maxEpTry := len(endpoints)
		if maxEpTry > MaxEndpointFailovers {
			maxEpTry = MaxEndpointFailovers
		}
		uinStr := strconv.FormatUint(params.UIN, 10)
		cmdName := params.Command
		if cmdName == "" {
			cmdName = DefaultCommand
		}
		appID := params.AppID
		if appID == 0 {
			appID = DefaultAppID
		}
		dataFlag := params.DataFlag
		if dataFlag == 0 {
			dataFlag = DefaultDataFlag
		}

		var lastEndpointErr error
		for epIdx := 0; epIdx < maxEpTry; epIdx++ {
			checked := endpoints[epIdx]
			resets := 0
			chunksUploaded := 0
			var lastRspExtendInfo []byte
			var stickyCacheAddr uint32
			var stickyCachePort uint32
			var offset int64

			epErr := func() error {
				for offset < fileSize {
					if err := ctx.Err(); err != nil {
						return &Error{
							Code:      ErrCodeUpload,
							Msg:       "Highway 文件上传已取消或超时",
							Offset:    offset,
							HasOffset: true,
							Cause:     err,
						}
					}

					toRead := chunkSize
					if rem := fileSize - offset; rem < int64(toRead) {
						toRead = int(rem)
					}
					slice := chunkBuf[:toRead]
					if err := readExactAt(readerAt, slice, offset); err != nil {
						return err
					}
					chunkMD5 := md5.Sum(slice)

					uploaded := false
					shouldReset := false
					var lastChunkErr error

					for attempt := 0; attempt <= maxRetries; attempt++ {
						if err := ctx.Err(); err != nil {
							return &Error{
								Code:      ErrCodeUpload,
								Msg:       "Highway 文件上传已取消或超时",
								Offset:    offset,
								HasOffset: true,
								Cause:     err,
							}
						}

						reqSeq := seq
						if seq == ^uint32(0) {
							seq = 1
						} else {
							seq++
						}

						reqHead := ReqDataHighwayHead{
							MsgBaseHead: DataHighwayHead{
								Version:    1,
								UIN:        uinStr,
								Command:    cmdName,
								Seq:        reqSeq,
								RetryTimes: uint32(attempt),
								AppID:      appID,
								DataFlag:   dataFlag,
								CommandID:  params.CommandID,
								LocaleID:   DefaultLocaleID,
								HasLocale:  true,
							},
							MsgSegHead: &SegHead{
								ServiceID:     0,
								HasServiceID:  true,
								FileSize:      uint64(fileSize),
								DataOffset:    uint64(offset),
								DataLength:    uint32(toRead),
								ServiceTicket: ticket,
								MD5:           chunkMD5[:],
								FileMD5:       digests.MD5[:],
								CacheAddr:     stickyCacheAddr,
								HasCacheAddr:  true,
								CachePort:     stickyCachePort,
								HasCachePort:  true,
							},
							BytesReqExtendInfo: params.ExtendInfo,
							Timestamp:          0,
							HasTimestamp:       true,
						}
						if len(params.LoginSig) > 0 {
							reqHead.MsgLoginSigHead = &LoginSigHead{
								LoginSigType: 8,
								LoginSig:     params.LoginSig,
							}
						}

						headBuf := EncodeReqDataHighwayHead(reqHead)
						frame, err := EncodeFrame(headBuf, slice, nil)
						if err != nil {
							return err
						}

						rawResp, err := transport(ctx, checked.URL, frame, TransportMeta{
							Timeout:  chunkTimeout,
							Endpoint: checked.Original,
							Offset:   offset,
							Length:   toRead,
							Seq:      reqSeq,
						})
						if err != nil {
							var hwErr *Error
							if errors.As(err, &hwErr) && !hwErr.HasOffset {
								hwErr.Offset = offset
								hwErr.HasOffset = true
								return hwErr
							}
							return &Error{
								Code:      ErrCodeUpload,
								Msg:       fmt.Sprintf("Highway 分片传输失败 (cmd=%d, offset=%d/%d)", params.CommandID, offset, fileSize),
								Offset:    offset,
								HasOffset: true,
								Cause:     err,
							}
						}

						respFrame, err := DecodeFrame(rawResp, &FrameOptions{
							MaxHeadLen: MaxHeadBytes,
							MaxBodyLen: uint32(MaxRespBytes),
						})
						if err != nil {
							return &Error{
								Code:      ErrCodeFrame,
								Msg:       fmt.Sprintf("Highway 响应帧非法 (offset=%d)", offset),
								Offset:    offset,
								HasOffset: true,
								Cause:     err,
							}
						}
						respHead, err := DecodeRespDataHighwayHead(respFrame.Head)
						if err != nil {
							return &Error{
								Code:      ErrCodeFrame,
								Msg:       fmt.Sprintf("Highway 响应头非法 (offset=%d)", offset),
								Offset:    offset,
								HasOffset: true,
								Cause:     err,
							}
						}

						var segRet uint32
						if respHead.MsgSegHead != nil {
							segRet = respHead.MsgSegHead.RetCode
						}
						if respHead.ErrorCode == 0 && segRet == 0 {
							if respHead.MsgSegHead != nil {
								if respHead.MsgSegHead.CacheAddr != 0 {
									stickyCacheAddr = respHead.MsgSegHead.CacheAddr
								}
								if respHead.MsgSegHead.CachePort != 0 {
									stickyCachePort = respHead.MsgSegHead.CachePort
								}
							}
							if len(respHead.BytesRspExtendInfo) > 0 {
								lastRspExtendInfo = cloneBytes(respHead.BytesRspExtendInfo)
							}
							uploaded = true
							break
						}

						lastChunkErr = &Error{
							Code:      ErrCodeUpload,
							Msg:       fmt.Sprintf("Highway 分片上传失败 (cmd=%d, offset=%d/%d, errorCode=%d, retCode=%d)", params.CommandID, offset, fileSize, respHead.ErrorCode, segRet),
							ErrorCode: respHead.ErrorCode,
							RetCode:   segRet,
							Offset:    offset,
							HasOffset: true,
						}
						if respHead.IsReset != 0 && resets < MaxResets {
							stickyCacheAddr = 0
							stickyCachePort = 0
							shouldReset = true
							break
						}
						if respHead.AllowRetry == 0 || attempt == maxRetries {
							return lastChunkErr
						}
					}

					if shouldReset {
						resets++
						offset = 0
						chunksUploaded = 0
						continue
					}
					if !uploaded {
						if lastChunkErr != nil {
							return lastChunkErr
						}
						return &Error{
							Code:      ErrCodeUpload,
							Msg:       fmt.Sprintf("Highway 分片上传失败 (cmd=%d, offset=%d/%d)", params.CommandID, offset, fileSize),
							Offset:    offset,
							HasOffset: true,
						}
					}
					offset += int64(toRead)
					chunksUploaded++
				}
				return nil
			}()

			if epErr == nil {
				return &UploadResult{
					FileSize:       fileSize,
					MD5:            digests.MD5,
					MD5Hex:         digests.MD5Hex,
					SHA1:           digests.SHA1,
					SHA1Hex:        digests.SHA1Hex,
					ChunksUploaded: chunksUploaded,
					Endpoint:       checked.Original,
					RspExtendInfo:  lastRspExtendInfo,
				}, nil
			}
			lastEndpointErr = epErr
			// 仅在 offset==0 失败且上下文未取消且还有备用安全节点时切换节点，防止中途部分写入状态错乱。
			if ctx.Err() == nil && offset == 0 && epIdx+1 < maxEpTry {
				continue
			}
			return nil, epErr
		}
		return nil, lastEndpointErr
	}

	res, err := runUpload(params.Ticket, safeEndpoints)
	if err == nil {
		return res, nil
	}

	// 若提供旧缓存 sigSession 刷新回调且失败发生在 offset==0，执行一次自动刷新重试。
	if params.RefreshSession != nil && ctx.Err() == nil {
		var hwErr *Error
		if errors.As(err, &hwErr) && hwErr.HasOffset && hwErr.Offset == 0 {
			newTicket, newEndpoints, rerr := params.RefreshSession(ctx)
			if rerr != nil {
				return nil, wrapError(ErrCodeSession, "刷新 Highway sigSession 失败", rerr)
			}
			nextEndpoints := safeEndpoints
			if len(newEndpoints) > 0 {
				nextEndpoints, err = selectSafeEndpoints(nil, newEndpoints, params.UIN, params.Policy)
				if err != nil {
					return nil, err
				}
			}
			return runUpload(newTicket, nextEndpoints)
		}
	}
	return nil, err
}

// ============================================================================
// HighwayClient：并发单飞 10 分钟会话票据缓存与自动刷新上传
// ============================================================================

// SendSSOFunc 抽象上层 MSF SSO 往返调用（如发送 HttpConn.0x6ff_501）。
type SendSSOFunc func(ctx context.Context, cmd string, body []byte) ([]byte, error)

// ClientConfig 配置 HighwayClient。
type ClientConfig struct {
	SendSSO      SendSSOFunc
	GetSelfUIN   func() uint64
	Transport    TransportFunc
	Policy       EndpointPolicy
	ChunkSize    int
	ChunkTimeout time.Duration
	SessionTTL   time.Duration
	Now          func() time.Time
}

type sessionInflight struct {
	done        chan struct{}
	gen         uint64
	sess        *Session
	err         error
	invalidated bool
}

// Client 管理 HttpConn.0x6ff_501 会话票据单飞缓存与流式分块上传。
type Client struct {
	sendSSO      SendSSOFunc
	getSelfUIN   func() uint64
	transport    TransportFunc
	policy       EndpointPolicy
	chunkSize    int
	chunkTimeout time.Duration
	sessionTTL   time.Duration
	nowFn        func() time.Time

	mu         sync.Mutex
	sessionGen uint64
	cached     *Session
	inflight   *sessionInflight
}

// NewClient 创建 HighwayClient。
func NewClient(cfg ClientConfig) *Client {
	chunkSize := cfg.ChunkSize
	if chunkSize <= 0 {
		chunkSize = DefaultChunkSize
	}
	chunkTimeout := cfg.ChunkTimeout
	if chunkTimeout <= 0 {
		chunkTimeout = DefaultChunkTimeout
	}
	ttl := cfg.SessionTTL
	if ttl <= 0 || ttl > DefaultSessionTTL {
		ttl = DefaultSessionTTL
	}
	if ttl < time.Second {
		ttl = time.Second
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	transport := cfg.Transport
	if transport == nil {
		transport = NewHTTPTransport(cfg.Policy, chunkTimeout)
	}
	return &Client{
		sendSSO:      cfg.SendSSO,
		getSelfUIN:   cfg.GetSelfUIN,
		transport:    transport,
		policy:       cfg.Policy,
		chunkSize:    chunkSize,
		chunkTimeout: chunkTimeout,
		sessionTTL:   ttl,
		nowFn:        nowFn,
	}
}

// Now 返回客户端当前时钟时间。
func (c *Client) Now() time.Time {
	return c.nowFn()
}

// InvalidateSession 立即失效当前会话缓存，并递增代次/标记在途拉取防止旧响应脏回填。
func (c *Client) InvalidateSession() {
	c.mu.Lock()
	c.sessionGen++
	c.cached = nil
	if c.inflight != nil {
		c.inflight.invalidated = true
	}
	c.mu.Unlock()
}

// GetSession 获取（或强制刷新）HttpConn.0x6ff_501 会话票据；同刻并发调用自动单飞合并，错误绝不缓存。
func (c *Client) GetSession(ctx context.Context, forceRefresh bool) (*Session, error) {
	sess, _, err := c.getSession(ctx, forceRefresh)
	return sess, err
}

// getSession 返回会话票据并显式告知是否命中既有缓存（fromCache），不依赖系统时钟粒度。
func (c *Client) getSession(ctx context.Context, forceRefresh bool) (*Session, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if c.getSelfUIN == nil || c.sendSSO == nil {
		return nil, false, newError(ErrCodeSession, "HighwayClient 缺少 GetSelfUIN 或 SendSSO 依赖")
	}
	uin := c.getSelfUIN()
	if uin == 0 {
		return nil, false, newError(ErrCodeSession, "获取 Highway 会话失败：当前未登录有效 uin")
	}

	c.mu.Lock()
	now := c.nowFn()
	if !forceRefresh && c.cached != nil && now.Before(c.cached.ExpiresAt) {
		res := cloneSession(c.cached)
		c.mu.Unlock()
		return res, true, nil
	}
	if !forceRefresh && c.inflight != nil && !c.inflight.invalidated {
		call := c.inflight
		c.mu.Unlock()
		select {
		case <-call.done:
			if call.err != nil {
				return nil, false, call.err
			}
			return cloneSession(call.sess), false, nil
		case <-ctx.Done():
			return nil, false, wrapError(ErrCodeSession, "等待 Highway 会话票据取消", ctx.Err())
		}
	}

	// forceRefresh 或覆盖旧在途请求时，必须先将旧在途置为 invalidated 并递增代次，
	// 防止较慢的旧拉取晚于新刷新完成时用旧票据覆写 c.cached。
	if forceRefresh {
		c.cached = nil
	}
	if c.inflight != nil {
		c.inflight.invalidated = true
	}
	c.sessionGen++
	call := &sessionInflight{
		done: make(chan struct{}),
		gen:  c.sessionGen,
	}
	c.inflight = call
	c.mu.Unlock()

	var (
		sess *Session
		err  error
	)
	finished := false
	defer func() {
		c.mu.Lock()
		if !finished && err == nil {
			err = newError(ErrCodeSession, "拉取 HttpConn.0x6ff_501 异常中断")
		}
		call.sess = sess
		call.err = err
		if err == nil && !call.invalidated && call.gen == c.sessionGen {
			c.cached = sess
		}
		if c.inflight == call {
			c.inflight = nil
		}
		close(call.done)
		c.mu.Unlock()
	}()

	reqBody := EncodeHttpConn0x6ff501Request(SessionRequest{UIN: uin})
	rspBody, sendErr := c.sendSSO(ctx, CmdHttpConnSession, reqBody)
	if sendErr != nil {
		err = wrapError(ErrCodeSession, "拉取 HttpConn.0x6ff_501 失败", sendErr)
	} else {
		sess, err = DecodeHttpConn0x6ff501Response(rspBody, c.nowFn(), c.sessionTTL)
	}
	finished = true

	if err != nil {
		return nil, false, err
	}
	return cloneSession(sess), false, nil
}

// UploadFile 使用客户端默认配置执行 Highway 分块上传。
func (c *Client) UploadFile(ctx context.Context, params UploadParams) (*UploadResult, error) {
	if params.UIN == 0 && c.getSelfUIN != nil {
		params.UIN = c.getSelfUIN()
	}
	if params.UIN == 0 {
		return nil, newError(ErrCodeUpload, "Highway 上传失败：缺少有效 uin")
	}
	if params.ChunkSize <= 0 {
		params.ChunkSize = c.chunkSize
	}
	if params.ChunkTimeout <= 0 {
		params.ChunkTimeout = c.chunkTimeout
	}
	if params.Transport == nil {
		params.Transport = c.transport
	}
	if !params.Policy.AllowPrivate && c.policy.AllowPrivate {
		params.Policy.AllowPrivate = true
	}
	return Upload(ctx, params)
}

// UploadWithSession 自动获取缓存的 HttpConn.0x6ff_501 票据并按 `serviceType == 10 && !https`
// 优选节点上传；若命中既有缓存的旧 sigSession 且在 offset==0 失败，自动失效缓存并强制刷新一次重试。
func (c *Client) UploadWithSession(ctx context.Context, params UploadParams, fallbackEndpoints ...ServerEndpoint) (*UploadResult, error) {
	sess, fromCache, err := c.getSession(ctx, false)
	if err != nil {
		return nil, err
	}

	params.Ticket = sess.SigSession
	params.Endpoints = SelectPreferredEndpoints(sess.Servers, fallbackEndpoints...)
	if fromCache && params.RefreshSession == nil {
		params.RefreshSession = func(rctx context.Context) ([]byte, []ServerEndpoint, error) {
			c.InvalidateSession()
			refreshed, rerr := c.GetSession(rctx, true)
			if rerr != nil {
				return nil, nil, rerr
			}
			return refreshed.SigSession, SelectPreferredEndpoints(refreshed.Servers, fallbackEndpoints...), nil
		}
	}
	return c.UploadFile(ctx, params)
}
