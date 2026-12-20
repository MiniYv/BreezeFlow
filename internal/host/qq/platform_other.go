//go:build !windows && !linux

package qq

import (
	"fmt"
	"time"

	"obrt/internal/session"
)

// Process is a discovered host process.
type Process struct {
	PID       uint32
	ParentPID uint32
	Exe       string
}

// FindProcesses is unsupported on this platform.
func FindProcesses(string) ([]Process, error) {
	return nil, fmt.Errorf("qq: host injection is only implemented on windows")
}

// Inject is unsupported on this platform.
func Inject(uint32, string) error {
	return fmt.Errorf("qq: host injection is only implemented on windows")
}

// InjectAttach is unsupported on this platform.
func InjectAttach(uint32, string) error {
	return fmt.Errorf("qq: host injection is only implemented on windows")
}

// DialPipe is unsupported on this platform.
func DialPipe(string, int) (session.Conn, error) {
	return nil, fmt.Errorf("qq: named pipes are only implemented on windows")
}

// ResolveQQPath is unsupported on this platform.
func ResolveQQPath(...string) (string, error) {
	return "", fmt.Errorf("qq: host injection is only implemented on windows")
}

// MainProcess is unsupported on this platform.
func MainProcess(string) (Process, error) {
	return Process{}, fmt.Errorf("qq: host injection is only implemented on windows")
}

// EnsureRunning is unsupported on this platform.
func EnsureRunning(string, time.Duration) (Process, error) {
	return Process{}, fmt.Errorf("qq: host injection is only implemented on windows")
}
