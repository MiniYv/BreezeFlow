package ams

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Session 持久化常量。
const (
	SessionSchemaVersion = 1
	MaxSessionFileBytes  = 64 * 1024
)

var ErrSessionInvalid = errors.New("ams: invalid session record")

// SessionRecord 表示持久化的活跃 MSF 原生会话记录（session-<pid>.json）。
// ProcessStartTime 强制保持十进制字符串（禁止 JSON 数字），防止 64 位 Windows FILETIME 在跨语言 JSON 解析中丢失低位精度。
type SessionRecord struct {
	SchemaVersion    int    `json:"schema_version"`
	PID              uint32 `json:"pid"`
	Gen              string `json:"gen"`
	Arch             string `json:"arch"`
	ProcessStartTime string `json:"process_start_time"`
	CtrlEndpoint     string `json:"ctrl_endpoint"`
	RecvEndpoint     string `json:"recv_endpoint"`
	AuthTokenHex     string `json:"auth_token_hex"`
	CreatedAtMs      int64  `json:"created_at_ms,omitempty"`
}

// VerifyAliveFunc 校验给定 PID 与进程启动时间（十进制字符串）是否仍对应同一活跃宿主进程。
type VerifyAliveFunc func(ctx context.Context, pid uint32, processStartTime string) (bool, error)

// IsValidDecimalStartTime 校验进程启动时间为非零十进制无符号整数字符串。
func IsValidDecimalStartTime(s string) bool {
	if len(s) == 0 || len(s) > 20 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	v, err := strconv.ParseUint(s, 10, 64)
	return err == nil && v > 0
}

// Validate 校验 SessionRecord 全部必填字段与安全约束。
func (r *SessionRecord) Validate() error {
	if r == nil {
		return fmt.Errorf("%w: record 为 nil", ErrSessionInvalid)
	}
	if r.PID == 0 {
		return fmt.Errorf("%w: pid 必须大于 0", ErrSessionInvalid)
	}
	if !IsValidGenHex(r.Gen) {
		return fmt.Errorf("%w: 非法 gen %q", ErrSessionInvalid, r.Gen)
	}
	if !isValidArch(r.Arch) {
		return fmt.Errorf("%w: 非法 arch %q", ErrSessionInvalid, r.Arch)
	}
	if !IsValidDecimalStartTime(r.ProcessStartTime) {
		return fmt.Errorf("%w: process_start_time 必须为非零十进制字符串: %q", ErrSessionInvalid, r.ProcessStartTime)
	}
	if r.CtrlEndpoint == "" || r.RecvEndpoint == "" {
		return fmt.Errorf("%w: 端点路径不能为空", ErrSessionInvalid)
	}
	if !IsValidHex64(r.AuthTokenHex) {
		return fmt.Errorf("%w: auth_token_hex 须为 64 位十六进制", ErrSessionInvalid)
	}
	return nil
}

// Zero 清除会话记录中的敏感字段。
func (r *SessionRecord) Zero() {
	if r == nil {
		return
	}
	r.AuthTokenHex = ""
	r.CtrlEndpoint = ""
	r.RecvEndpoint = ""
}

// SessionFilePath 返回标准会话文件路径 session-<pid>.json。
func SessionFilePath(runtimeDir string, pid uint32) string {
	return filepath.Join(runtimeDir, fmt.Sprintf("session-%d.json", pid))
}

// WriteSessionAtomic 通过“同目录临时文件(0600 排他) + write + fsync + rename”原子落盘 SessionRecord，
// 确保并发读方永不读到半截 JSON，且失败时自动清理临时文件并清零序列化缓冲。
func WriteSessionAtomic(path string, rec *SessionRecord) error {
	if err := rec.Validate(); err != nil {
		return err
	}
	cp := *rec
	if cp.SchemaVersion == 0 {
		cp.SchemaVersion = SessionSchemaVersion
	}
	if cp.CreatedAtMs == 0 {
		cp.CreatedAtMs = time.Now().UnixMilli()
	}
	cp.AuthTokenHex = strings.ToLower(cp.AuthTokenHex)

	raw, err := json.Marshal(&cp)
	if err != nil {
		return err
	}
	defer ZeroBytes(raw)

	if len(raw) > MaxSessionFileBytes {
		return fmt.Errorf("%w: session JSON 体积 %d 超过上限", ErrSessionInvalid, len(raw))
	}

	dir := filepath.Dir(path)
	base := filepath.Base(path)
	var rnd [6]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return fmt.Errorf("ams: 生成临时文件名随机后缀失败: %w", err)
	}
	tmpPath := filepath.Join(dir, fmt.Sprintf(".%s.tmp.%d.%s", base, os.Getpid(), hex.EncodeToString(rnd[:])))

	f, err := openFileExclusive0600(tmpPath)
	if err != nil {
		return fmt.Errorf("ams: 创建 session 临时文件失败: %w", err)
	}
	writeErr := writeAllAndSync(f, raw)
	closeErr := f.Close()
	if writeErr != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("ams: 写入 session 临时文件失败: %w", writeErr)
	}
	if closeErr != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("ams: 关闭 session 临时文件失败: %w", closeErr)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("ams: 原子替换 session 文件失败: %w", err)
	}
	syncParentDir(dir)
	return nil
}

// ReadValidSession 读取并验证单个会话文件；若进程已退出或文件损坏则自动清理陈旧普通文件并返回 (nil, nil)。
// 遇到符号链接或非当前用户文件时直接拒绝返回 (nil, nil) 且不删除符号链接。
func ReadValidSession(ctx context.Context, path string, verifyAlive VerifyAliveFunc) (*SessionRecord, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	if err := checkFileOwnerAndPerms(path, fi, false); err != nil {
		return nil, nil
	}
	if !fi.Mode().IsRegular() {
		return nil, nil
	}
	if fi.Size() > MaxSessionFileBytes {
		_ = os.Remove(path)
		return nil, nil
	}

	f, err := os.Open(path)
	if err != nil {
		return nil, nil
	}
	raw, readErr := io.ReadAll(io.LimitReader(f, MaxSessionFileBytes+1))
	_ = f.Close()
	defer ZeroBytes(raw)

	if readErr != nil || len(raw) > MaxSessionFileBytes {
		_ = os.Remove(path)
		return nil, nil
	}

	var rec SessionRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		_ = os.Remove(path)
		return nil, nil
	}
	if err := rec.Validate(); err != nil {
		_ = os.Remove(path)
		return nil, nil
	}
	rec.AuthTokenHex = strings.ToLower(rec.AuthTokenHex)

	if verifyAlive != nil {
		alive, verr := verifyAlive(ctx, rec.PID, rec.ProcessStartTime)
		if verr != nil || !alive {
			_ = os.Remove(path)
			return nil, nil
		}
	}
	return &rec, nil
}

func isSessionFileName(name string) bool {
	if !strings.HasPrefix(name, "session-") || !strings.HasSuffix(name, ".json") {
		return false
	}
	mid := name[len("session-") : len(name)-len(".json")]
	if len(mid) == 0 {
		return false
	}
	for i := 0; i < len(mid); i++ {
		if mid[i] < '0' || mid[i] > '9' {
			return false
		}
	}
	return true
}

// ScanValidSessions 扫描运行目录下所有有效的 session-<pid>.json（可按 targetPID 精准过滤），按 PID 升序返回。
func ScanValidSessions(ctx context.Context, runtimeDir string, verifyAlive VerifyAliveFunc, targetPID uint32) ([]*SessionRecord, error) {
	if targetPID > 0 {
		rec, err := ReadValidSession(ctx, SessionFilePath(runtimeDir, targetPID), verifyAlive)
		if err != nil || rec == nil {
			return nil, err
		}
		return []*SessionRecord{rec}, nil
	}
	entries, err := os.ReadDir(runtimeDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []*SessionRecord
	for _, entry := range entries {
		if entry.IsDir() || !isSessionFileName(entry.Name()) {
			continue
		}
		rec, rerr := ReadValidSession(ctx, filepath.Join(runtimeDir, entry.Name()), verifyAlive)
		if rerr == nil && rec != nil {
			out = append(out, rec)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PID < out[j].PID })
	return out, nil
}

// WaitForSessionByGen 轮询等待指定 gen 的有效会话落盘并存活，支持通过 ctx 控制超时与取消。
func WaitForSessionByGen(ctx context.Context, runtimeDir, genHex string, verifyAlive VerifyAliveFunc, pollInterval time.Duration) (*SessionRecord, error) {
	if !IsValidGenHex(genHex) {
		return nil, fmt.Errorf("ams: 非法 gen: %q", genHex)
	}
	if pollInterval <= 0 {
		pollInterval = 150 * time.Millisecond
	}
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	for {
		recs, err := ScanValidSessions(ctx, runtimeDir, verifyAlive, 0)
		if err == nil {
			for _, rec := range recs {
				if rec.Gen == genHex {
					return rec, nil
				}
			}
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
		}
	}
}
