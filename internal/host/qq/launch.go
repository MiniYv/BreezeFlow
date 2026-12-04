//go:build windows

package qq

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// registryQQPath checks uninstall keys, QQNT version keys, then the install root.
func registryQQPath() string {
	roots := []uintptr{0x80000002, 0x80000001} // HKLM, HKCU
	subs := []string{
		`SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\QQ`,
		`SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\QQ`,
		`SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\QQNT`,
		`SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\QQNT`,
		`SOFTWARE\Tencent\QQNT`,
	}
	for _, root := range roots {
		for _, sub := range subs {
			for _, name := range []string{"InstallLocation", "InstallPath", "UninstallString"} {
				v, err := regQueryString(root, sub, name)
				if err == nil && v != "" {
					if p := qqExeFromRegistryValue(v); p != "" {
						return p
					}
				}
			}
			// Newer QQNT builds store each version below Versions\\<version>.
			for _, versionRoot := range []string{filepath.Join(sub, "Versions"), filepath.Join(sub, "versions")} {
				versions, err := regSubKeys(root, versionRoot)
				if err != nil {
					continue
				}
				// Newest-looking version first; invalid names fall back lexically.
				sort.Slice(versions, func(i, j int) bool { return versions[i] > versions[j] })
				for _, version := range versions {
					for _, value := range []string{"InstallLocation", "InstallPath", "Path"} {
						v, err := regQueryString(root, filepath.Join(versionRoot, version), value)
						if err == nil && v != "" {
							if p := qqExeFromRegistryValue(v); p != "" {
								return p
							}
						}
					}
				}
			}
		}
	}
	return ""
}

func qqExeFromRegistryValue(value string) string {
	v := strings.Trim(strings.TrimSpace(value), `"`)
	if strings.Contains(strings.ToLower(v), "uninstall") {
		if i := strings.Index(strings.ToLower(v), "uninstall"); i >= 0 {
			v = strings.TrimSpace(v[:i])
			v = strings.Trim(v, `"`)
		}
	}
	if fi, err := os.Stat(v); err == nil && !fi.IsDir() {
		v = filepath.Dir(v)
	}
	candidates := []string{filepath.Join(v, "QQ.exe")}
	matches, _ := filepath.Glob(filepath.Join(v, "versions", "*", "QQ.exe"))
	candidates = append(candidates, matches...)
	for _, cand := range candidates {
		if fi, err := os.Stat(cand); err == nil && !fi.IsDir() {
			return cand
		}
	}
	return ""
}

// ResolveQQPath returns the first existing executable from candidates, or the
// installation discovered on this machine. No path is compiled in.
func ResolveQQPath(candidates ...string) (string, error) {
	for _, p := range candidates {
		if p == "" {
			continue
		}
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p, nil
		}
	}
	if inst, err := Discover(); err == nil && inst.Exe != "" {
		return inst.Exe, nil
	}
	return "", fmt.Errorf("qq: QQ.exe not found; set source.qqPath or BREEZEFLOW_QQ_PATH")
}

// EnsureRunning returns a live QQ process, launching qqPath when none is running.
// QQ is expected to auto-login; this function only waits for the process, not for login.
func EnsureRunning(qqPath string, timeout time.Duration) (Process, error) {
	if p, err := MainProcess("QQ.exe"); err == nil {
		return p, nil
	}
	if qqPath == "" {
		p, err := ResolveQQPath()
		if err != nil {
			return Process{}, err
		}
		qqPath = p
	}
	cmd := exec.Command(qqPath)
	cmd.Dir = filepath.Dir(qqPath)
	if err := cmd.Start(); err != nil {
		return Process{}, fmt.Errorf("qq: launch %s: %w", qqPath, err)
	}
	// Detach: the client must outlive this process.
	go func() { _ = cmd.Wait() }()

	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if p, err := MainProcess("QQ.exe"); err == nil {
			return p, nil
		}
		time.Sleep(300 * time.Millisecond)
	}
	return Process{}, fmt.Errorf("qq: process did not appear within %s", timeout)
}
