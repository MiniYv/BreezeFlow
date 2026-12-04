//go:build windows

package qq

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Process is a discovered host process.
type Process struct {
	PID       uint32
	ParentPID uint32
	Exe       string
}

// FindProcesses returns live processes whose executable name matches name (case-insensitive).
// ProcessName is the executable name the client runs as on this platform.
func ProcessName() string { return "QQ.exe" }

func FindProcesses(name string) ([]Process, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, fmt.Errorf("qq: snapshot: %w", err)
	}
	defer windows.CloseHandle(snap)

	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	var out []Process
	for err = windows.Process32First(snap, &entry); err == nil; err = windows.Process32Next(snap, &entry) {
		exeName := windows.UTF16ToString(entry.ExeFile[:])
		if !equalFold(exeName, name) {
			continue
		}
		p := Process{PID: entry.ProcessID, ParentPID: entry.ParentProcessID}
		if image, ierr := imagePath(p.PID); ierr == nil {
			p.Exe = image
		}
		out = append(out, p)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("qq: no %s process found", name)
	}
	return out, nil
}

// MainProcess returns the Electron main process: the QQ process that no other QQ
// process lists as its parent. Renderer, GPU and utility children are excluded.
func MainProcess(name string) (Process, error) {
	procs, err := FindProcesses(name)
	if err != nil {
		return Process{}, err
	}
	pids := make(map[uint32]bool, len(procs))
	for _, p := range procs {
		pids[p.PID] = true
	}
	for _, p := range procs {
		if !pids[p.ParentPID] {
			return p, nil
		}
	}
	return procs[0], nil
}

// imagePath resolves the full path of a running process.
func imagePath(pid uint32) (string, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_PATH)
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &size); err != nil {
		return "", err
	}
	return windows.UTF16ToString(buf[:size]), nil
}

func equalFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		ca, cb := a[i], b[i]
		if 'A' <= ca && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if 'A' <= cb && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}
