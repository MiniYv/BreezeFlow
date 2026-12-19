package ams

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Handoff 与端点路径安全常量。
const (
	HandoffSchemaVersion = 1
	DefaultHandoffTTL    = 30 * time.Second
	MaxHandoffFileBytes  = 64 * 1024
	UnixSunPathMaxBytes  = 107
	SpawnPIDPlaceholder  = "__PID__"
	DefaultPipePrefix    = "breezeflow"
)

var (
	ErrHandoffInvalid = errors.New("ams: invalid handoff payload")
	ErrHandoffExpired = errors.New("ams: handoff payload expired")
	ErrSunPathTooLong = errors.New("ams: unix socket sun_path exceeds 107 bytes")
)

// HandoffCompatAnchors 对齐原生适配器所需语义日志与 RTTI 锚点串（零硬编码 RVA）。
type HandoffCompatAnchors struct {
	CoreSendLog      string `json:"core_send_log,omitempty"`
	CoreSendLogAlt   string `json:"core_send_log_alt,omitempty"`
	CoreRecvLog      string `json:"core_recv_log,omitempty"`
	LegacySendLog    string `json:"legacy_send_log,omitempty"`
	LegacySendLogAlt string `json:"legacy_send_log_alt,omitempty"`
	LegacyRecvLog    string `json:"legacy_recv_log,omitempty"`
	RTTILegacy       string `json:"rtti_legacy,omitempty"`
	RTTICore         string `json:"rtti_core,omitempty"`
}

// HandoffCompatConfig 对齐原生适配器 ABI 偏移提示配置。
type HandoffCompatConfig struct {
	Anchors              *HandoffCompatAnchors `json:"anchors,omitempty"`
	APIOffsetHint        *int                  `json:"api_offset_hint,omitempty"`
	LegacyAPIOffsetHint  *int                  `json:"legacy_api_offset_hint,omitempty"`
	SignCBOffset         *int                  `json:"sign_cb_offset,omitempty"`
	SignCBIsStdFunction  *bool                 `json:"sign_cb_is_std_function,omitempty"`
	MessengerOffset      *int                  `json:"messenger_offset,omitempty"`
	UINOffset            *int                  `json:"uin_offset,omitempty"`
	LegacyUINOffset      *int                  `json:"legacy_uin_offset,omitempty"`
	STLABI               *int                  `json:"stl_abi,omitempty"`
	SendABI              *int                  `json:"send_abi,omitempty"`
	LegacySendABI        *int                  `json:"legacy_send_abi,omitempty"`
	ABIVerifiedForSend   *bool                 `json:"abi_verified_for_send,omitempty"`
	RecvPrefixMode       *int                  `json:"recv_prefix_mode,omitempty"`
	LegacyRecvPrefixMode *int                  `json:"legacy_recv_prefix_mode,omitempty"`
	RecvLayoutHint       *int                  `json:"recv_layout_hint,omitempty"`
	LegacyRecvLayoutHint *int                  `json:"legacy_recv_layout_hint,omitempty"`
}

// HandoffPayload 表示通过注入器 stdin 或一次性 0600 排他文件传递的启动交接载荷。
// spawn 模式下 PID==0，端点与 SessionPath 中使用 "__PID__" 模板占位。
type HandoffPayload struct {
	SchemaVersion int                  `json:"schema_version"`
	PID           uint32               `json:"pid"`
	Gen           string               `json:"gen"`
	Arch          string               `json:"arch"`
	Nonce         string               `json:"nonce"`
	AuthTokenHex  string               `json:"auth_token_hex"`
	CtrlEndpoint  string               `json:"ctrl_endpoint"`
	RecvEndpoint  string               `json:"recv_endpoint"`
	SessionPath   string               `json:"session_path"`
	Compat        *HandoffCompatConfig `json:"compat,omitempty"`
	CreatedAtMs   int64                `json:"created_at_ms"`
	ExpiresAtMs   int64                `json:"expires_at_ms"`

	// rawBuf 持有可选原始敏感缓冲引用，调用 Zero() 时原地清零。
	rawBuf []byte
}

// HandoffBuildOptions 控制 BuildHandoffPayload 的构造参数。
type HandoffBuildOptions struct {
	PID          uint32 // 0 表示 spawn 模板模式（使用 __PID__ 占位）
	Gen          string // 为空时自动生成
	Arch         string // "x64" | "arm64"（为空时按 runtime.GOARCH 推断）
	Nonce        string // 为空时自动生成 24 位 hex
	AuthTokenHex string // 为空时自动生成 64 位 hex
	RuntimeDir   string
	PipePrefix   string // Windows 管道前缀，默认 "breezeflow"
	GOOS         string // 为空时使用 runtime.GOOS
	Compat       *HandoffCompatConfig
	TTL          time.Duration // <=0 默认 30s
	Now          time.Time     // 零值时使用 time.Now()
}

// IsValidPipePrefix 校验 Windows Named Pipe 前缀符合 ^[A-Za-z0-9._-]{1,32}$。
func IsValidPipePrefix(prefix string) bool {
	if len(prefix) == 0 || len(prefix) > 32 {
		return false
	}
	for i := 0; i < len(prefix); i++ {
		c := prefix[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-'
		if !ok {
			return false
		}
	}
	return true
}

func isValidArch(arch string) bool {
	return arch == "x64" || arch == "arm64"
}

func defaultArch() string {
	if runtime.GOARCH == "arm64" {
		return "arm64"
	}
	return "x64"
}

func isValidHandoffNonce(nonce string) bool {
	if len(nonce) == 0 || len(nonce) > 64 {
		return false
	}
	for i := 0; i < len(nonce); i++ {
		c := nonce[i]
		ok := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !ok {
			return false
		}
	}
	return true
}

func isValidEndpointPIDSegment(pidSeg string) bool {
	if pidSeg == SpawnPIDPlaceholder {
		return true
	}
	v, err := strconv.ParseUint(pidSeg, 10, 32)
	return err == nil && v > 0
}

// FitsUnixSunPath 预检在指定 runtimeDir 下构造的 Unix socket 路径是否满足 sun_path <= 107 字节。
// pidSeg 为空时采用 7 字节最坏 PID "4194304"（与 "__PID__" 等长）进行预检。
func FitsUnixSunPath(dir string, pidSeg string) bool {
	clean := strings.TrimRight(dir, "/")
	if clean == "" {
		return false
	}
	if pidSeg == "" {
		pidSeg = "4194304"
	}
	sample := clean + "/bf-msf." + pidSeg + ".ffffffffffffffff.ctrl.sock"
	return len(sample) <= UnixSunPathMaxBytes
}

// BuildEndpoints 按目标平台构造双通道端点路径：
// - Windows: \\.\pipe\<prefix>.msf.<pid>.<gen>.{ctrl|recv}
// - Unix:    <runtimeDir>/bf-msf.<pid>.<gen>.{ctrl|recv}.sock（强校验 len(sun_path) <= 107）
func BuildEndpoints(goos, runtimeDir, pipePrefix, pidSeg, genHex string) (ctrl, recv string, err error) {
	if goos == "" {
		goos = runtime.GOOS
	}
	if pipePrefix == "" {
		pipePrefix = DefaultPipePrefix
	}
	if !IsValidPipePrefix(pipePrefix) {
		return "", "", fmt.Errorf("ams: 非法 pipe_name_prefix: %q", pipePrefix)
	}
	if !IsValidGenHex(genHex) {
		return "", "", fmt.Errorf("ams: 非法 gen: %q", genHex)
	}
	if !isValidEndpointPIDSegment(pidSeg) {
		return "", "", fmt.Errorf("ams: 非法端点 PID 段: %q", pidSeg)
	}
	if goos == "windows" {
		base := `\\.\pipe\` + pipePrefix + ".msf." + pidSeg + "." + genHex
		return base + ".ctrl", base + ".recv", nil
	}
	clean := strings.TrimRight(runtimeDir, "/")
	if clean == "" {
		return "", "", fmt.Errorf("ams: Unix runtimeDir 不能为空")
	}
	base := clean + "/bf-msf." + pidSeg + "." + genHex
	ctrl = base + ".ctrl.sock"
	recv = base + ".recv.sock"
	if len(ctrl) > UnixSunPathMaxBytes || len(recv) > UnixSunPathMaxBytes {
		return "", "", fmt.Errorf("%w: ctrl=%d recv=%d", ErrSunPathTooLong, len(ctrl), len(recv))
	}
	return ctrl, recv, nil
}

// BuildHandoffPayload 构造并校验 schema_version=1 的 HandoffPayload。
// 当 opts.PID == 0 时自动进入 spawn 模板模式，端点与 SessionPath 中的 PID 段写入 "__PID__"。
func BuildHandoffPayload(opts HandoffBuildOptions) (*HandoffPayload, error) {
	goos := opts.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	if strings.TrimSpace(opts.RuntimeDir) == "" {
		return nil, fmt.Errorf("%w: runtimeDir 不能为空", ErrHandoffInvalid)
	}
	arch := opts.Arch
	if arch == "" {
		arch = defaultArch()
	}
	if !isValidArch(arch) {
		return nil, fmt.Errorf("%w: 非法 arch %q", ErrHandoffInvalid, arch)
	}
	gen := opts.Gen
	if gen == "" {
		var err error
		gen, err = GenerateGenHex()
		if err != nil {
			return nil, err
		}
	}
	nonce := opts.Nonce
	if nonce == "" {
		var err error
		nonce, err = GenerateHandoffNonceHex()
		if err != nil {
			return nil, err
		}
	}
	tokenHex := opts.AuthTokenHex
	if tokenHex == "" {
		var err error
		tokenHex, err = GenerateAuthTokenHex()
		if err != nil {
			return nil, err
		}
	}
	if !IsValidHex64(tokenHex) {
		return nil, fmt.Errorf("%w: auth_token_hex 须为 64 位十六进制", ErrHandoffInvalid)
	}

	pidSeg := SpawnPIDPlaceholder
	if opts.PID > 0 {
		pidSeg = strconv.FormatUint(uint64(opts.PID), 10)
	}
	ctrl, recv, err := BuildEndpoints(goos, opts.RuntimeDir, opts.PipePrefix, pidSeg, gen)
	if err != nil {
		return nil, err
	}

	var sessionPath string
	if goos == "windows" {
		cleanWin := strings.TrimRight(opts.RuntimeDir, `\/`)
		sessionPath = cleanWin + `\session-` + pidSeg + `.json`
	} else {
		cleanUnix := strings.TrimRight(opts.RuntimeDir, "/")
		sessionPath = cleanUnix + "/session-" + pidSeg + ".json"
	}

	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}
	ttl := opts.TTL
	if ttl <= 0 {
		ttl = DefaultHandoffTTL
	}
	nowMs := now.UnixMilli()

	p := &HandoffPayload{
		SchemaVersion: HandoffSchemaVersion,
		PID:           opts.PID,
		Gen:           gen,
		Arch:          arch,
		Nonce:         strings.ToLower(nonce),
		AuthTokenHex:  strings.ToLower(tokenHex),
		CtrlEndpoint:  ctrl,
		RecvEndpoint:  recv,
		SessionPath:   sessionPath,
		Compat:        opts.Compat,
		CreatedAtMs:   nowMs,
		ExpiresAtMs:   nowMs + ttl.Milliseconds(),
	}
	if err := p.Validate(now); err != nil {
		return nil, err
	}
	return p, nil
}

// Validate 校验 HandoffPayload 的结构完整性、__PID__ 模板一致性、Unix sun_path 长度与 TTL。
// 当 now 非零值时额外校验 now.UnixMilli() <= ExpiresAtMs。
func (p *HandoffPayload) Validate(now time.Time) error {
	if p == nil {
		return fmt.Errorf("%w: payload 为 nil", ErrHandoffInvalid)
	}
	if p.SchemaVersion != HandoffSchemaVersion {
		return fmt.Errorf("%w: 不支持的 schema_version=%d", ErrHandoffInvalid, p.SchemaVersion)
	}
	if !IsValidGenHex(p.Gen) {
		return fmt.Errorf("%w: 非法 gen %q", ErrHandoffInvalid, p.Gen)
	}
	if !isValidArch(p.Arch) {
		return fmt.Errorf("%w: 非法 arch %q", ErrHandoffInvalid, p.Arch)
	}
	if !isValidHandoffNonce(p.Nonce) {
		return fmt.Errorf("%w: 非法 nonce %q", ErrHandoffInvalid, p.Nonce)
	}
	if !IsValidHex64(p.AuthTokenHex) {
		return fmt.Errorf("%w: 非法 auth_token_hex", ErrHandoffInvalid)
	}
	if p.CtrlEndpoint == "" || p.RecvEndpoint == "" || p.SessionPath == "" {
		return fmt.Errorf("%w: 端点或 session_path 不能为空", ErrHandoffInvalid)
	}
	if p.PID == 0 {
		if !strings.Contains(p.CtrlEndpoint, SpawnPIDPlaceholder) ||
			!strings.Contains(p.RecvEndpoint, SpawnPIDPlaceholder) ||
			!strings.Contains(p.SessionPath, SpawnPIDPlaceholder) {
			return fmt.Errorf("%w: spawn 模式(pid=0)要求端点与 session_path 均包含 %s", ErrHandoffInvalid, SpawnPIDPlaceholder)
		}
	} else {
		if strings.Contains(p.CtrlEndpoint, SpawnPIDPlaceholder) ||
			strings.Contains(p.RecvEndpoint, SpawnPIDPlaceholder) ||
			strings.Contains(p.SessionPath, SpawnPIDPlaceholder) {
			return fmt.Errorf("%w: 已确定 pid=%d 时不得残留 %s 占位符", ErrHandoffInvalid, p.PID, SpawnPIDPlaceholder)
		}
	}
	// 非 Windows Named Pipe 端点强制校验 Unix sun_path <= 107B
	if !strings.HasPrefix(p.CtrlEndpoint, `\\.\pipe\`) && len(p.CtrlEndpoint) > UnixSunPathMaxBytes {
		return fmt.Errorf("%w: ctrl_endpoint 长度 %d > %d", ErrSunPathTooLong, len(p.CtrlEndpoint), UnixSunPathMaxBytes)
	}
	if !strings.HasPrefix(p.RecvEndpoint, `\\.\pipe\`) && len(p.RecvEndpoint) > UnixSunPathMaxBytes {
		return fmt.Errorf("%w: recv_endpoint 长度 %d > %d", ErrSunPathTooLong, len(p.RecvEndpoint), UnixSunPathMaxBytes)
	}
	if p.CreatedAtMs <= 0 || p.ExpiresAtMs <= p.CreatedAtMs {
		return fmt.Errorf("%w: 非法 TTL 时间戳 created=%d expires=%d", ErrHandoffInvalid, p.CreatedAtMs, p.ExpiresAtMs)
	}
	if !now.IsZero() && now.UnixMilli() > p.ExpiresAtMs {
		return fmt.Errorf("%w: now=%d > expires=%d", ErrHandoffExpired, now.UnixMilli(), p.ExpiresAtMs)
	}
	return nil
}

// ResolveSpawnPID 将 spawn 模板中的 pid=0 与全部 "__PID__" 替换为真实子进程 PID，
// 并再次复核 Unix sun_path <= 107B 与字段完整性。
func (p *HandoffPayload) ResolveSpawnPID(realPID uint32) (*HandoffPayload, error) {
	if p == nil {
		return nil, fmt.Errorf("%w: payload 为 nil", ErrHandoffInvalid)
	}
	if p.PID != 0 {
		return nil, fmt.Errorf("%w: 当前 payload 已绑定 pid=%d，非 spawn 模板", ErrHandoffInvalid, p.PID)
	}
	if realPID == 0 {
		return nil, fmt.Errorf("%w: realPID 必须大于 0", ErrHandoffInvalid)
	}
	pidStr := strconv.FormatUint(uint64(realPID), 10)
	resolved := *p
	resolved.rawBuf = nil
	resolved.PID = realPID
	resolved.CtrlEndpoint = strings.ReplaceAll(p.CtrlEndpoint, SpawnPIDPlaceholder, pidStr)
	resolved.RecvEndpoint = strings.ReplaceAll(p.RecvEndpoint, SpawnPIDPlaceholder, pidStr)
	resolved.SessionPath = strings.ReplaceAll(p.SessionPath, SpawnPIDPlaceholder, pidStr)
	if err := resolved.Validate(time.Time{}); err != nil {
		return nil, err
	}
	return &resolved, nil
}

// MarshalZeroable 将 HandoffPayload 序列化为 JSON 字节切片并记录内部引用，
// 调用方使用完毕后应调用 ZeroBytes(buf) 或 payload.Zero() 及时清零敏感凭据。
func (p *HandoffPayload) MarshalZeroable() ([]byte, error) {
	if err := p.Validate(time.Time{}); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	p.rawBuf = raw
	return raw, nil
}

// Zero 清零关联字节缓冲区并清除结构体中的敏感字段。
func (p *HandoffPayload) Zero() {
	if p == nil {
		return
	}
	if len(p.rawBuf) > 0 {
		ZeroBytes(p.rawBuf)
		p.rawBuf = nil
	}
	p.AuthTokenHex = ""
	p.Nonce = ""
	p.CtrlEndpoint = ""
	p.RecvEndpoint = ""
	p.SessionPath = ""
}

// HandoffFilePath 返回约定命名的 handoff 文件路径 handoff-<pid>-<nonce>.json。
func HandoffFilePath(runtimeDir string, pid uint32, nonce string) string {
	return filepath.Join(runtimeDir, fmt.Sprintf("handoff-%d-%s.json", pid, nonce))
}

// CleanupStaleHandoff 尽力清理残留 handoff 文件。
func CleanupStaleHandoff(runtimeDir string, pid uint32, nonce string) {
	if runtimeDir == "" || !isValidHandoffNonce(nonce) {
		return
	}
	_ = os.Remove(HandoffFilePath(runtimeDir, pid, nonce))
}

// WriteHandoffExclusive 以 0600 排他创建（O_CREATE|O_EXCL，Unix 附加 O_NOFOLLOW）写入 Handoff JSON 并 fsync，
// 写完后立即清零序列化缓冲区；任意失败路径自动删除残余文件。
func WriteHandoffExclusive(path string, payload *HandoffPayload) error {
	if err := payload.Validate(time.Time{}); err != nil {
		return err
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	defer ZeroBytes(raw)

	if len(raw) > MaxHandoffFileBytes {
		return fmt.Errorf("%w: handoff JSON 体积 %d 超过上限 %d", ErrHandoffInvalid, len(raw), MaxHandoffFileBytes)
	}
	f, err := openFileExclusive0600(path)
	if err != nil {
		return fmt.Errorf("ams: 排他创建 handoff 文件失败: %w", err)
	}
	writeErr := writeAllAndSync(f, raw)
	closeErr := f.Close()
	if writeErr != nil {
		_ = os.Remove(path)
		return fmt.Errorf("ams: 写入 handoff 文件失败: %w", writeErr)
	}
	if closeErr != nil {
		_ = os.Remove(path)
		return fmt.Errorf("ams: 关闭 handoff 文件失败: %w", closeErr)
	}
	return nil
}

// ReadAndDeleteHandoff 校验安全属性后读取 Handoff JSON，并在读取后立即删除原文件与清零临时缓冲。
// 拒绝符号链接/重解析点、非普通文件、属主不匹配或过宽权限；无论解析或 TTL 校验成功与否，普通文件读后必删。
func ReadAndDeleteHandoff(path string, now time.Time) (*HandoffPayload, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if err := checkFileOwnerAndPerms(path, fi, true); err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: handoff 路径不是普通文件: %s", ErrHandoffInvalid, path)
	}
	if fi.Size() > MaxHandoffFileBytes {
		_ = os.Remove(path)
		return nil, fmt.Errorf("%w: handoff 文件过大 (%dB)", ErrHandoffInvalid, fi.Size())
	}

	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	raw, readErr := io.ReadAll(io.LimitReader(f, MaxHandoffFileBytes+1))
	_ = f.Close()
	// 关键安全不变量：读取后立即销毁磁盘 handoff 文件，防止凭据滞留
	_ = os.Remove(path)
	defer ZeroBytes(raw)

	if readErr != nil {
		return nil, fmt.Errorf("ams: 读取 handoff 文件失败: %w", readErr)
	}
	if len(raw) > MaxHandoffFileBytes {
		return nil, fmt.Errorf("%w: handoff 文件体积超限", ErrHandoffInvalid)
	}

	var payload HandoffPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("%w: 解析 handoff JSON 失败: %v", ErrHandoffInvalid, err)
	}
	payload.AuthTokenHex = strings.ToLower(payload.AuthTokenHex)
	payload.Nonce = strings.ToLower(payload.Nonce)
	if now.IsZero() {
		now = time.Now()
	}
	if err := payload.Validate(now); err != nil {
		payload.Zero()
		return nil, err
	}
	return &payload, nil
}

// ResolveRuntimeDirCandidates 按平台安全优先级返回 MSF 运行目录候选列表。
func ResolveRuntimeDirCandidates(goos, overrideDir string, getenv func(string) string, uid int) []string {
	if goos == "" {
		goos = runtime.GOOS
	}
	if getenv == nil {
		getenv = os.Getenv
	}
	var out []string
	if trimmed := strings.TrimSpace(overrideDir); trimmed != "" {
		out = append(out, trimmed)
	}
	if goos == "windows" {
		localAppData := strings.TrimSpace(getenv("LOCALAPPDATA"))
		if localAppData == "" {
			if home, err := os.UserHomeDir(); err == nil && home != "" {
				localAppData = filepath.Join(home, "AppData", "Local")
			}
		}
		if localAppData != "" {
			out = append(out, filepath.Join(localAppData, "BreezeFlow", "msf"))
		}
		return out
	}
	if xdg := strings.TrimRight(strings.TrimSpace(getenv("XDG_RUNTIME_DIR")), "/"); xdg != "" {
		out = append(out, xdg+"/breezeflow/msf")
	}
	home := strings.TrimRight(strings.TrimSpace(getenv("HOME")), "/")
	if home == "" {
		if h, err := os.UserHomeDir(); err == nil {
			home = strings.TrimRight(h, "/")
		}
	}
	if home != "" {
		out = append(out, home+"/.local/state/breezeflow/msf")
	}
	out = append(out, fmt.Sprintf("/tmp/breezeflow-%d/msf", uid))
	return out
}

// DefaultRuntimeDir 返回当前平台默认的 MSF 运行目录（只读路径计算，不创建目录）。
func DefaultRuntimeDir() string {
	return DefaultRuntimeDirFor(runtime.GOOS, os.Getenv, os.Geteuid())
}

// DefaultRuntimeDirFor 按目标平台返回首个默认 MSF 运行目录候选（不含 overrideDir）。
func DefaultRuntimeDirFor(goos string, getenv func(string) string, uid int) string {
	candidates := ResolveRuntimeDirCandidates(goos, "", getenv, uid)
	if len(candidates) == 0 {
		return ""
	}
	return candidates[0]
}

// EnsureSafeRuntimeDir 初始化并返回满足权限、非符号链接及 Unix sun_path<=107B 约束的安全运行目录。
func EnsureSafeRuntimeDir(overrideDir string) (string, error) {
	candidates := ResolveRuntimeDirCandidates(runtime.GOOS, overrideDir, os.Getenv, os.Geteuid())
	var errs []string
	for _, dir := range candidates {
		if runtime.GOOS != "windows" && !FitsUnixSunPath(dir, "") {
			errs = append(errs, fmt.Sprintf("%s: sun_path 超过 %d 字节", dir, UnixSunPathMaxBytes))
			continue
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", dir, err))
			continue
		}
		fi, err := os.Lstat(dir)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", dir, err))
			continue
		}
		if !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
			errs = append(errs, fmt.Sprintf("%s: 非普通目录", dir))
			continue
		}
		if err := checkFileOwnerAndPerms(dir, fi, false); err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", dir, err))
			continue
		}
		if runtime.GOOS != "windows" {
			if err := os.Chmod(dir, 0o700); err != nil {
				errs = append(errs, fmt.Sprintf("%s: chmod 0700 失败: %v", dir, err))
				continue
			}
		}
		return dir, nil
	}
	return "", fmt.Errorf("ams: 无法初始化安全的 MSF 运行目录: %s", strings.Join(errs, "; "))
}

func writeAllAndSync(f *os.File, data []byte) error {
	for len(data) > 0 {
		n, err := f.Write(data)
		if err != nil {
			return err
		}
		data = data[n:]
	}
	return f.Sync()
}
