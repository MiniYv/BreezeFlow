//go:build !windows

package ams

import (
	"context"
	"fmt"
	"net"
	"os"
	"syscall"
)

// DefaultDialer 返回 Unix 平台 Domain Socket 拨号器，强制校验 len(sun_path) <= 107。
func DefaultDialer() Dialer {
	return DialFunc(dialUnixSocket)
}

func dialUnixSocket(ctx context.Context, endpoint string) (net.Conn, error) {
	if endpoint == "" {
		return nil, fmt.Errorf("ams: Unix socket 路径不能为空")
	}
	if len(endpoint) > UnixSunPathMaxBytes {
		return nil, fmt.Errorf("ams: Unix socket 路径长度 %d 超过 sun_path 上限 %d 字节", len(endpoint), UnixSunPathMaxBytes)
	}
	var d net.Dialer
	return d.DialContext(ctx, "unix", endpoint)
}

// ListenEndpoint 在 Unix 平台监听 Domain Socket 并设置 0600 权限，强制校验 sun_path <= 107。
func ListenEndpoint(endpoint string) (net.Listener, error) {
	if endpoint == "" {
		return nil, fmt.Errorf("ams: Unix socket 路径不能为空")
	}
	if len(endpoint) > UnixSunPathMaxBytes {
		return nil, fmt.Errorf("ams: Unix socket 路径长度 %d 超过 sun_path 上限 %d 字节", len(endpoint), UnixSunPathMaxBytes)
	}
	if fi, err := os.Lstat(endpoint); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("ams: 端点已存在且非 socket 文件: %s", endpoint)
		}
		_ = os.Remove(endpoint)
	}
	ln, err := net.Listen("unix", endpoint)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(endpoint, 0o600); err != nil {
		_ = ln.Close()
		_ = os.Remove(endpoint)
		return nil, err
	}
	return ln, nil
}

func openFileExclusive0600(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
}

func checkFileOwnerAndPerms(path string, fi os.FileInfo, requirePrivatePerms bool) error {
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("ams: 拒绝符号链接文件: %s", path)
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		if st.Uid != uint32(os.Geteuid()) {
			return fmt.Errorf("ams: 文件属主 UID(%d) 与当前进程 EUID(%d) 不匹配: %s", st.Uid, os.Geteuid(), path)
		}
	}
	if requirePrivatePerms && fi.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("ams: 文件权限过宽 (%04o)，要求 0600: %s", fi.Mode().Perm(), path)
	}
	return nil
}

func syncParentDir(dir string) {
	f, err := os.Open(dir)
	if err != nil {
		return
	}
	_ = f.Sync()
	_ = f.Close()
}
