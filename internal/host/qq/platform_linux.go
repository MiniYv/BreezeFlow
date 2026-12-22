//go:build linux

package qq

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"obrt/internal/session"
)

// ProcessName is the executable name the client runs as on this platform.
func ProcessName() string { return "qq" }

// Process is a discovered host process.
type Process struct {
	PID       uint32
	ParentPID uint32
	Exe       string
}

// FindProcesses lists live client processes by their comm name.
func FindProcesses(name string) ([]Process, error) {
	if name == "" {
		name = ProcessName()
	}
	ents, err := os.ReadDir("/proc")
	if err != nil {
		return nil, fmt.Errorf("qq: scan /proc: %w", err)
	}
	out := make([]Process, 0, 8)
	for _, e := range ents {
		pid, err := strconv.ParseUint(e.Name(), 10, 32)
		if err != nil {
			continue
		}
		if comm, err := os.ReadFile(filepath.Join("/proc", e.Name(), "comm")); err == nil {
			if strings.TrimSpace(string(comm)) != name {
				continue
			}
		} else {
			continue
		}
		exe, _ := os.Readlink(filepath.Join("/proc", e.Name(), "exe"))
		out = append(out, Process{PID: uint32(pid), Exe: exe})
	}
	return out, nil
}

// MainProcess picks the launcher: every helper child carries a --type= switch on
// its command line, and only the real client does not.
func MainProcess(name string) (Process, error) {
	procs, err := FindProcesses(name)
	if err != nil {
		return Process{}, err
	}
	if len(procs) == 0 {
		return Process{}, fmt.Errorf("qq: no %s process is running", name)
	}
	for _, p := range procs {
		cmd, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(int(p.PID)), "cmdline"))
		if err != nil {
			continue
		}
		if !strings.Contains(string(cmd), "--type=") {
			return p, nil
		}
	}
	return procs[0], nil
}

// Inject is not needed here: the module is loaded into the live process with
// dlopen from outside, so there is nothing to copy in.
func Inject(uint32, string) error {
	return fmt.Errorf("qq: use dlopen injection on linux")
}

// MainProcesses returns every launcher process: each helper child carries a
// --type= switch on its command line, and every real client does not.
func MainProcesses(name string) ([]Process, error) {
	procs, err := FindProcesses(name)
	if err != nil {
		return nil, err
	}
	var mains []Process
	for _, p := range procs {
		cmd, rerr := os.ReadFile(filepath.Join("/proc", strconv.Itoa(int(p.PID)), "cmdline"))
		if rerr != nil {
			continue
		}
		if !strings.Contains(string(cmd), "--type=") {
			mains = append(mains, p)
		}
	}
	if len(mains) == 0 {
		mains = procs
	}
	return mains, nil
}

// ProcessArgs returns the NUL-separated argv of a process without splitting
// paths that contain spaces.
func ProcessArgs(pid uint32) ([]string, error) {
	data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(int(pid)), "cmdline"))
	if err != nil {
		return nil, err
	}
	raw := strings.Split(string(data), "\x00")
	for len(raw) > 0 && raw[len(raw)-1] == "" {
		raw = raw[:len(raw)-1]
	}
	return raw, nil
}

// CommandLine reads /proc/<pid>/cmdline and joins the NUL-separated argv.
func CommandLine(pid uint32) (string, error) {
	data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(int(pid)), "cmdline"))
	if err != nil {
		return "", err
	}
	// argv is NUL-separated; the last byte is also NUL.
	return strings.TrimRight(strings.ReplaceAll(string(data), "\x00", " "), " "), nil
}

// InjectAttach is unsupported on Linux; start.sh owns insertion.
func InjectAttach(uint32, string) error {
	return fmt.Errorf("qq: use dlopen injection on linux")
}

// DialPipe is not used on this platform; the module dials out to us over TCP.
func DialPipe(string, int) (session.Conn, error) {
	return nil, fmt.Errorf("qq: the hook dials in over tcp on linux")
}

// ResolveQQPath is not needed: the launcher path comes from the deploy script.
func ResolveQQPath(...string) (string, error) {
	return "", fmt.Errorf("qq: launch path is configured on linux")
}

// EnsureRunning is handled by the deploy script, not by this process.
func EnsureRunning(string, time.Duration) (Process, error) {
	return Process{}, fmt.Errorf("qq: launch is handled by the deploy script on linux")
}
