//go:build !windows

package nativehook

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// ResolveRuntimeDir finds the Unix socket directory used by the native hook
// loaded into targetPID (or the current user's default runtime directory).
func ResolveRuntimeDir(targetPID uint32, explicit string) string {
	if explicit != "" {
		return explicit
	}
	if targetPID > 0 {
		if raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/environ", targetPID)); err == nil {
			env := parseNullEnv(raw)
			if v := env["SNOWLUMA_HOOK_RUNTIME_DIR"]; filepath.IsAbs(v) {
				return v
			}
			if v := env["XDG_RUNTIME_DIR"]; filepath.IsAbs(v) {
				return v
			}
		}
		if raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", targetPID)); err == nil {
			for _, line := range strings.Split(string(raw), "\n") {
				if strings.HasPrefix(line, "Uid:") {
					fields := strings.Fields(line)
					if len(fields) >= 2 {
						return "/tmp/snowluma-" + fields[1]
					}
				}
			}
		}
	}
	if v := os.Getenv("SNOWLUMA_HOOK_RUNTIME_DIR"); filepath.IsAbs(v) {
		return v
	}
	if v := os.Getenv("XDG_RUNTIME_DIR"); filepath.IsAbs(v) {
		return v
	}
	return fmt.Sprintf("/tmp/snowluma-%d", os.Geteuid())
}

func parseNullEnv(raw []byte) map[string]string {
	out := make(map[string]string)
	for _, entry := range strings.Split(string(raw), "\x00") {
		if entry == "" {
			continue
		}
		if k, v, ok := strings.Cut(entry, "="); ok && k != "" {
			out[k] = v
		}
	}
	return out
}

// ChannelAddress returns the Unix domain socket path for pid and channel.
func ChannelAddress(pid uint32, channel, runtimeDir string) string {
	dir := ResolveRuntimeDir(pid, runtimeDir)
	return filepath.Join(dir, fmt.Sprintf("mojo.%d.%s.sock", pid, channel))
}

func dialChannel(ctx context.Context, pid uint32, channel, runtimeDir string) (io.ReadWriteCloser, error) {
	sock := ChannelAddress(pid, channel, runtimeDir)
	var d net.Dialer
	d.Timeout = 5 * time.Second
	conn, err := d.DialContext(ctx, "unix", sock)
	if err != nil {
		return nil, fmt.Errorf("dial unix %s: %w", sock, err)
	}
	return conn, nil
}

// ListLivePIDs scans candidate runtime directories for connectable
// mojo.<pid>.control.sock Unix domain sockets.
func ListLivePIDs(explicitDir string) ([]uint32, error) {
	dirs := candidateRuntimeDirs(explicitDir)
	seen := make(map[uint32]bool)
	var pids []uint32
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			name := e.Name()
			if !strings.HasPrefix(name, "mojo.") || !strings.HasSuffix(name, ".control.sock") {
				continue
			}
			mid := strings.TrimSuffix(strings.TrimPrefix(name, "mojo."), ".control.sock")
			n, perr := strconv.ParseUint(mid, 10, 32)
			if perr != nil || n == 0 {
				continue
			}
			pid := uint32(n)
			if seen[pid] {
				continue
			}
			sock := filepath.Join(dir, name)
			if isConnectableSocket(sock) {
				seen[pid] = true
				pids = append(pids, pid)
			}
		}
	}
	return pids, nil
}

func candidateRuntimeDirs(explicitDir string) []string {
	var dirs []string
	add := func(d string) {
		if d == "" {
			return
		}
		for _, existing := range dirs {
			if existing == d {
				return
			}
		}
		dirs = append(dirs, d)
	}
	add(explicitDir)
	add(os.Getenv("SNOWLUMA_HOOK_RUNTIME_DIR"))
	add(os.Getenv("XDG_RUNTIME_DIR"))
	add(fmt.Sprintf("/tmp/snowluma-%d", os.Geteuid()))
	if matches, err := filepath.Glob("/tmp/snowluma-*"); err == nil {
		for _, m := range matches {
			add(m)
		}
	}
	return dirs
}

func isConnectableSocket(sock string) bool {
	conn, err := net.DialTimeout("unix", sock, 250*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// ProbePID reports whether the mojo.<pid>.control.sock socket is connectable.
func ProbePID(pid uint32, runtimeDir string) bool {
	return isConnectableSocket(ChannelAddress(pid, "control", runtimeDir))
}

// ListLoaderPIDs scans candidate runtime directories for connectable
// mojo.<pid>.loader.sock Unix domain sockets created by the LD_PRELOAD hook.
func ListLoaderPIDs(explicitDir string) ([]uint32, error) {
	dirs := candidateRuntimeDirs(explicitDir)
	seen := make(map[uint32]bool)
	var pids []uint32
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			name := e.Name()
			if !strings.HasPrefix(name, "mojo.") || !strings.HasSuffix(name, ".loader.sock") {
				continue
			}
			mid := strings.TrimSuffix(strings.TrimPrefix(name, "mojo."), ".loader.sock")
			n, perr := strconv.ParseUint(mid, 10, 32)
			if perr != nil || n == 0 {
				continue
			}
			pid := uint32(n)
			if seen[pid] {
				continue
			}
			if isConnectableSocket(filepath.Join(dir, name)) {
				seen[pid] = true
				pids = append(pids, pid)
			}
		}
	}
	return pids, nil
}

// ActivateLoader sends a QHP1 OpLoaderAttach request to mojo.<pid>.loader.sock
// so the LD_PRELOAD native hook initializes MSF hooks and opens control+recv sockets.
func ActivateLoader(ctx context.Context, pid uint32, soPath, runtimeDir string) (uint64, error) {
	abs, err := filepath.EvalSymlinks(soPath)
	if err != nil {
		abs, err = filepath.Abs(soPath)
		if err != nil {
			return 0, fmt.Errorf("nativehook: resolve hook path: %w", err)
		}
	}
	sock := ChannelAddress(pid, "loader", runtimeDir)
	var d net.Dialer
	d.Timeout = 5 * time.Second
	conn, err := d.DialContext(ctx, "unix", sock)
	if err != nil {
		return 0, fmt.Errorf("nativehook: dial loader %s: %w", sock, err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))

	raw, err := EncodeFrame(Frame{Op: OpLoaderAttach, Cmd: abs})
	if err != nil {
		return 0, err
	}
	if _, err := conn.Write(raw); err != nil {
		return 0, fmt.Errorf("nativehook: write loader attach: %w", err)
	}
	resp, err := ReadFrame(conn)
	if err != nil {
		return 0, fmt.Errorf("nativehook: read loader attach reply: %w", err)
	}
	if resp.Status != 0 || resp.Op == OpError {
		return 0, fmt.Errorf("nativehook: loader attach rejected (%d): %s", resp.Status, resp.Msg)
	}
	if resp.Value0 == 0 {
		return 0, fmt.Errorf("nativehook: loader returned empty controller token")
	}
	return resp.Value0, nil
}

// DeactivateLoader sends OpLoaderDetach with the controller token to cleanly
// stop the native hook sockets without terminating QQ.
func DeactivateLoader(ctx context.Context, pid uint32, token uint64, runtimeDir string) error {
	if token == 0 {
		return nil
	}
	sock := ChannelAddress(pid, "loader", runtimeDir)
	var d net.Dialer
	d.Timeout = 5 * time.Second
	conn, err := d.DialContext(ctx, "unix", sock)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))

	raw, err := EncodeFrame(Frame{Op: OpLoaderDetach, Value0: token})
	if err != nil {
		return err
	}
	if _, err := conn.Write(raw); err != nil {
		return err
	}
	resp, err := ReadFrame(conn)
	if err != nil {
		return err
	}
	if resp.Status != 0 || resp.Op == OpError {
		return fmt.Errorf("nativehook: loader detach rejected (%d): %s", resp.Status, resp.Msg)
	}
	return nil
}

// InjectDLL is not used on Linux: the native hook is loaded via LD_PRELOAD at
// QQ launch time without gdb or runtime code injection.
func InjectDLL(pid uint32, dllPath string) error {
	return fmt.Errorf("nativehook: runtime DLL injection is Windows-only; on Linux launch QQ with LD_PRELOAD=%s (pid=%d)", dllPath, pid)
}
