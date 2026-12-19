package ams

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

// AMS1 双向 HMAC-SHA256 认证常量（97B 域分离抄本）。
const (
	AuthDomainClient  = "AMS1-AUTH-CLIENT-v1\x00" // 20B（含末尾 NUL）
	AuthDomainServer  = "AMS1-AUTH-SERVER-v1\x00" // 20B（含末尾 NUL）
	AuthTranscriptLen = 97                        // 20 + 4 + 8 + 1 + 32 + 32
	AuthTokenBytes    = 32
	AuthNonceBytes    = 32

	MaxPendingAuthPerChannel = 4
	DefaultServerAuthTTL     = 5 * time.Second
	AuthFailWindowCount      = 5
	AuthFailWindowDuration   = 10 * time.Second
	AuthCooldownDuration     = 2 * time.Second
)

// ZeroBytes 原地清零敏感字节缓冲区。
func ZeroBytes(b []byte) {
	clear(b)
}

// IsValidGenHex 校验 gen 是否为精确 16 位小写十六进制且非全零。
func IsValidGenHex(genHex string) bool {
	if len(genHex) != 16 {
		return false
	}
	allZero := true
	for i := 0; i < len(genHex); i++ {
		c := genHex[i]
		isDigit := c >= '0' && c <= '9'
		isLowerHex := c >= 'a' && c <= 'f'
		if !isDigit && !isLowerHex {
			return false
		}
		if c != '0' {
			allZero = false
		}
	}
	return !allZero
}

// ParseGenHex 严格校验并解析 16 位小写十六进制 gen 为 uint64。
func ParseGenHex(genHex string) (uint64, error) {
	if !IsValidGenHex(genHex) {
		return 0, fmt.Errorf("ams: 非法 gen（须为非全零 16 位小写十六进制）: %q", genHex)
	}
	return strconv.ParseUint(genHex, 16, 64)
}

// GenerateGenHex 生成单调时间戳高位 + 随机低 16 位的非零 16 位小写十六进制 gen。
func GenerateGenHex() (string, error) {
	var r [2]byte
	if _, err := rand.Read(r[:]); err != nil {
		return "", fmt.Errorf("ams: 生成随机 gen 失败: %w", err)
	}
	hi := (uint64(time.Now().UnixMilli()) & 0xffffffffffff) << 16
	lo := uint64(binary.BigEndian.Uint16(r[:]))
	val := hi | lo
	if val == 0 {
		val = 1
	}
	return fmt.Sprintf("%016x", val), nil
}

// IsValidHex64 检查是否为精确 64 位十六进制字符串（大小写均可）。
func IsValidHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// DecodeHex32 将 64 位十六进制字符串严格解码为 32 字节数组。
func DecodeHex32(s string) ([32]byte, error) {
	var out [32]byte
	if !IsValidHex64(s) {
		return out, fmt.Errorf("ams: 期望 64 位十六进制字符串，实际长度 %d", len(s))
	}
	n, err := hex.Decode(out[:], []byte(strings.ToLower(s)))
	if err != nil || n != 32 {
		return [32]byte{}, fmt.Errorf("ams: 十六进制解码失败: %w", err)
	}
	return out, nil
}

// GenerateAuthTokenHex 生成 32 字节（64 位小写 hex）随机认证密钥。
func GenerateAuthTokenHex() (string, error) {
	var b [AuthTokenBytes]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("ams: 生成 auth_token 失败: %w", err)
	}
	s := hex.EncodeToString(b[:])
	clear(b[:])
	return s, nil
}

// GenerateNonce32 生成 32 字节密码学随机 nonce。
func GenerateNonce32() ([AuthNonceBytes]byte, error) {
	var b [AuthNonceBytes]byte
	if _, err := rand.Read(b[:]); err != nil {
		return [AuthNonceBytes]byte{}, fmt.Errorf("ams: 生成 nonce 失败: %w", err)
	}
	return b, nil
}

// GenerateHandoffNonceHex 生成 12 字节（24 位小写 hex）handoff 文件防撞随机串。
func GenerateHandoffNonceHex() (string, error) {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("ams: 生成 handoff nonce 失败: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

// BuildAuthTranscript 构造精确 97 字节 AMS1 域分离认证抄本：
// [0..19]  20B 域分离串 ("AMS1-AUTH-CLIENT-v1\x00" 或 "AMS1-AUTH-SERVER-v1\x00")
// [20..23] 4B  pid (u32le)
// [24..31] 8B  gen (u64le，拒绝全零)
// [32]     1B  channel (0x01=ctrl, 0x02=recv)
// [33..64] 32B serverNonce32
// [65..96] 32B clientNonce32
func BuildAuthTranscript(
	role Role,
	pid uint32,
	genU64 uint64,
	channel Channel,
	serverNonce32 [32]byte,
	clientNonce32 [32]byte,
) ([AuthTranscriptLen]byte, error) {
	var out [AuthTranscriptLen]byte
	if !role.Valid() {
		return out, fmt.Errorf("ams: 非法认证角色: %d", role)
	}
	if pid == 0 {
		return out, fmt.Errorf("ams: 非法 pid: 0")
	}
	if genU64 == 0 {
		return out, fmt.Errorf("ams: 非法全零 gen")
	}
	if !channel.Valid() {
		return out, fmt.Errorf("ams: 非法通道: %d", channel)
	}

	if role == RoleClient {
		copy(out[0:20], AuthDomainClient)
	} else {
		copy(out[0:20], AuthDomainServer)
	}
	binary.LittleEndian.PutUint32(out[20:24], pid)
	binary.LittleEndian.PutUint64(out[24:32], genU64)
	out[32] = byte(channel)
	copy(out[33:65], serverNonce32[:])
	copy(out[65:97], clientNonce32[:])
	return out, nil
}

// BuildAuthTranscriptFromHex 从十六进制 gen 与 nonce 构造 97 字节抄本（同时校验 gen 小写非零约束）。
func BuildAuthTranscriptFromHex(
	role Role,
	pid uint32,
	genHex string,
	channel Channel,
	serverNonceHex string,
	clientNonceHex string,
) ([AuthTranscriptLen]byte, error) {
	genU64, err := ParseGenHex(genHex)
	if err != nil {
		return [AuthTranscriptLen]byte{}, err
	}
	sn, err := DecodeHex32(serverNonceHex)
	if err != nil {
		return [AuthTranscriptLen]byte{}, fmt.Errorf("ams: serverNonce 无效: %w", err)
	}
	cn, err := DecodeHex32(clientNonceHex)
	if err != nil {
		return [AuthTranscriptLen]byte{}, fmt.Errorf("ams: clientNonce 无效: %w", err)
	}
	return BuildAuthTranscript(role, pid, genU64, channel, sn, cn)
}

// ComputeMAC 使用 32B auth_token 计算指定角色在 97B 抄本上的 HMAC-SHA256。
func ComputeMAC(
	key [AuthTokenBytes]byte,
	role Role,
	pid uint32,
	genU64 uint64,
	channel Channel,
	serverNonce32 [32]byte,
	clientNonce32 [32]byte,
) ([32]byte, error) {
	var out [32]byte
	transcript, err := BuildAuthTranscript(role, pid, genU64, channel, serverNonce32, clientNonce32)
	if err != nil {
		return out, err
	}
	mac := hmac.New(sha256.New, key[:])
	_, _ = mac.Write(transcript[:])
	copy(out[:], mac.Sum(nil))
	return out, nil
}

// ComputeClientMACHex 计算客户端侧 64 位小写 hex HMAC-SHA256。
func ComputeClientMACHex(key [AuthTokenBytes]byte, pid uint32, genHex string, channel Channel, serverNonceHex, clientNonceHex string) (string, error) {
	transcript, err := BuildAuthTranscriptFromHex(RoleClient, pid, genHex, channel, serverNonceHex, clientNonceHex)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, key[:])
	_, _ = mac.Write(transcript[:])
	return hex.EncodeToString(mac.Sum(nil)), nil
}

// ComputeServerMACHex 计算服务端侧 64 位小写 hex HMAC-SHA256。
func ComputeServerMACHex(key [AuthTokenBytes]byte, pid uint32, genHex string, channel Channel, serverNonceHex, clientNonceHex string) (string, error) {
	transcript, err := BuildAuthTranscriptFromHex(RoleServer, pid, genHex, channel, serverNonceHex, clientNonceHex)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, key[:])
	_, _ = mac.Write(transcript[:])
	return hex.EncodeToString(mac.Sum(nil)), nil
}

// VerifyMAC 使用 hmac.Equal 进行恒定时间 32 字节 MAC 比对。
func VerifyMAC(expected, actual [32]byte) bool {
	return hmac.Equal(expected[:], actual[:])
}

// VerifyMACHex 解析并以恒定时间比对 64 位十六进制 MAC。
func VerifyMACHex(expectedHex, actualHex string) bool {
	exp, err := DecodeHex32(expectedHex)
	if err != nil {
		return false
	}
	act, err := DecodeHex32(actualHex)
	if err != nil {
		return false
	}
	return hmac.Equal(exp[:], act[:])
}

type pendingAuthSlot struct {
	used        bool
	connID      uint64
	acceptedAt  time.Time
	serverNonce [32]byte
}

type channelAuthState struct {
	ch           Channel
	activeConn   uint64
	pending      [MaxPendingAuthPerChannel]pendingAuthSlot
	failTS       [AuthFailWindowCount]time.Time
	failCount    uint32
	blockedUntil time.Time
}

// EvictedConn 表示在超时清扫中被驱逐的未认证连接标识。
type EvictedConn struct {
	Channel Channel
	ConnID  uint64
}

// AuthGate 实现服务端双通道双向认证与限流状态机，严格遵循核心安全不变量：
// 1. 未通过认证绝不驱逐已认证会话 activeConn；
// 2. 合法重连返回 evictConnID，由调用方先发 AUTH_OK 再原子关闭旧连接；
// 3. 10 秒窗口内连续 5 次认证失败触发 2 秒 ErrRateLimited 冷却；
// 4. 每通道最多 4 个未认证并发 pending 槽，超时 TTL 为 5 秒。
type AuthGate struct {
	mu      sync.Mutex
	pid     uint32
	genU64  uint64
	key     [AuthTokenBytes]byte
	authTTL time.Duration
	ctrl    channelAuthState
	recv    channelAuthState
}

// NewAuthGate 创建服务端认证守卫。
func NewAuthGate(pid uint32, genHex string, authTokenHex string, authTTL time.Duration) (*AuthGate, error) {
	if pid == 0 {
		return nil, fmt.Errorf("ams: 非法 pid: 0")
	}
	genU64, err := ParseGenHex(genHex)
	if err != nil {
		return nil, err
	}
	key, err := DecodeHex32(authTokenHex)
	if err != nil {
		return nil, fmt.Errorf("ams: authTokenHex 无效: %w", err)
	}
	if authTTL <= 0 {
		authTTL = DefaultServerAuthTTL
	}
	return &AuthGate{
		pid:     pid,
		genU64:  genU64,
		key:     key,
		authTTL: authTTL,
		ctrl:    channelAuthState{ch: ChannelCtrl},
		recv:    channelAuthState{ch: ChannelRecv},
	}, nil
}

func (g *AuthGate) chanState(ch Channel) *channelAuthState {
	if ch == ChannelCtrl {
		return &g.ctrl
	}
	return &g.recv
}

func recordAuthFail(cs *channelAuthState, now time.Time) {
	idx := cs.failCount % AuthFailWindowCount
	cs.failTS[idx] = now
	cs.failCount++
	if cs.failCount >= AuthFailWindowCount {
		oldest := cs.failTS[cs.failCount%AuthFailWindowCount]
		if !now.Before(oldest) && now.Sub(oldest) <= AuthFailWindowDuration {
			cs.blockedUntil = now.Add(AuthCooldownDuration)
		}
	}
}

// OnAccept 受理新连接进入 pending 槽并签发 32B serverNonce；处于冷却期或槽满时返回 ErrRateLimited。
func (g *AuthGate) OnAccept(ch Channel, connID uint64, now time.Time) ([32]byte, error) {
	var zero [32]byte
	if !ch.Valid() || connID == 0 {
		return zero, newProtocolError(ErrCodeInvalidArg, "ERR_INVALID_ARG", "非法通道或 connID")
	}
	g.mu.Lock()
	defer g.mu.Unlock()

	cs := g.chanState(ch)
	if now.Before(cs.blockedUntil) {
		return zero, newProtocolError(ErrCodeRateLimited, "ERR_RATE_LIMITED", "认证失败频次超限，处于冷却期")
	}
	for i := range cs.pending {
		if !cs.pending[i].used {
			nonce, err := GenerateNonce32()
			if err != nil {
				return zero, newProtocolError(ErrCodeNoMem, "ERR_NO_MEM", err.Error())
			}
			cs.pending[i] = pendingAuthSlot{
				used:        true,
				connID:      connID,
				acceptedAt:  now,
				serverNonce: nonce,
			}
			return nonce, nil
		}
	}
	return zero, newProtocolError(ErrCodeRateLimited, "ERR_RATE_LIMITED", "通道未认证并发连接数已满")
}

// OnAuthReq 校验客户端 MAC；验证失败绝不触动 activeConn，验证成功返回 serverMAC 与需延后关闭的 evictConnID。
func (g *AuthGate) OnAuthReq(
	ch Channel,
	connID uint64,
	clientNonce [32]byte,
	clientMAC [32]byte,
	now time.Time,
) (serverMAC [32]byte, evictConnID uint64, err error) {
	if !ch.Valid() || connID == 0 {
		return serverMAC, 0, newProtocolError(ErrCodeInvalidArg, "ERR_INVALID_ARG", "非法通道或 connID")
	}
	g.mu.Lock()
	defer g.mu.Unlock()

	cs := g.chanState(ch)
	slotIdx := -1
	for i := range cs.pending {
		if cs.pending[i].used && cs.pending[i].connID == connID {
			slotIdx = i
			break
		}
	}
	if slotIdx < 0 {
		return serverMAC, 0, newProtocolError(ErrCodeAuthRequired, "ERR_AUTH_REQUIRED", "未找到对应的 pending 认证槽")
	}
	slot := cs.pending[slotIdx]
	if now.Sub(slot.acceptedAt) > g.authTTL {
		cs.pending[slotIdx] = pendingAuthSlot{}
		return serverMAC, 0, newProtocolError(ErrCodeAuthTimeout, "ERR_AUTH_TIMEOUT", "认证握手超时")
	}

	expClientMAC, calcErr := ComputeMAC(g.key, RoleClient, g.pid, g.genU64, ch, slot.serverNonce, clientNonce)
	if calcErr != nil {
		cs.pending[slotIdx] = pendingAuthSlot{}
		return serverMAC, 0, newProtocolError(ErrCodeProtocol, "ERR_PROTOCOL", calcErr.Error())
	}
	macOK := VerifyMAC(expClientMAC, clientMAC)
	clear(expClientMAC[:])
	if !macOK {
		recordAuthFail(cs, now)
		cs.pending[slotIdx] = pendingAuthSlot{}
		// 核心安全不变量：认证失败绝不修改 cs.activeConn
		return serverMAC, 0, newProtocolError(ErrCodeAuthFailed, "ERR_AUTH_FAILED", "client_mac_hex 校验失败")
	}

	srvMAC, calcErr := ComputeMAC(g.key, RoleServer, g.pid, g.genU64, ch, slot.serverNonce, clientNonce)
	if calcErr != nil {
		cs.pending[slotIdx] = pendingAuthSlot{}
		return serverMAC, 0, newProtocolError(ErrCodeProtocol, "ERR_PROTOCOL", calcErr.Error())
	}

	oldConn := cs.activeConn
	cs.activeConn = connID
	cs.pending[slotIdx] = pendingAuthSlot{}
	if oldConn != 0 && oldConn != connID {
		evictConnID = oldConn
	}
	return srvMAC, evictConnID, nil
}

// OnClose 在连接断开时回收 activeConn 或 pending 槽。
func (g *AuthGate) OnClose(ch Channel, connID uint64) {
	if !ch.Valid() || connID == 0 {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()

	cs := g.chanState(ch)
	if cs.activeConn == connID {
		cs.activeConn = 0
	}
	for i := range cs.pending {
		if cs.pending[i].used && cs.pending[i].connID == connID {
			cs.pending[i] = pendingAuthSlot{}
		}
	}
}

// ActiveConn 返回某通道当前已认证连接 ID（0 表示无活跃连接）。
func (g *AuthGate) ActiveConn(ch Channel) uint64 {
	if !ch.Valid() {
		return 0
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.chanState(ch).activeConn
}

// SweepTimeouts 清扫超时未完成握手的 pending 槽并返回需关闭的连接列表。
func (g *AuthGate) SweepTimeouts(now time.Time) []EvictedConn {
	g.mu.Lock()
	defer g.mu.Unlock()

	var evicted []EvictedConn
	for _, cs := range []*channelAuthState{&g.ctrl, &g.recv} {
		for i := range cs.pending {
			if cs.pending[i].used && now.Sub(cs.pending[i].acceptedAt) > g.authTTL {
				evicted = append(evicted, EvictedConn{
					Channel: cs.ch,
					ConnID:  cs.pending[i].connID,
				})
				cs.pending[i] = pendingAuthSlot{}
			}
		}
	}
	return evicted
}

// Zero 清零内存中的认证密钥。
func (g *AuthGate) Zero() {
	g.mu.Lock()
	defer g.mu.Unlock()
	clear(g.key[:])
}
