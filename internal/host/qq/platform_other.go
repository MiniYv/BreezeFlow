//go:build !windows && !linux

package qq

import (
	"errors"
	"time"

	"obrt/internal/session"
)

// Process is a discovered host process.
type Process struct {
	PID       uint32
	ParentPID uint32
	Exe       string
}

var errUnsupported = errors.New("qq: host injection is only implemented on windows")

// ProcessName is unsupported on this platform.
func ProcessName() string { return "qq" }

// SpawnAndInject is unsupported on this platform.
func SpawnAndInject(string, string) (uint32, error) {
	return 0, errUnsupported
}

// FindProcesses is unsupported on this platform.
func FindProcesses(string) ([]Process, error) {
	return nil, errUnsupported
}

// Inject is unsupported on this platform.
func Inject(uint32, string) error {
	return errUnsupported
}

// DialPipe is unsupported on this platform.
func DialPipe(string, int) (session.Conn, error) {
	return nil, errUnsupported
}

// DialTrustedPipe mirrors the Windows function so shared Go code compiles.
func DialTrustedPipe(string, int) (session.Conn, error) {
	return DialPipe("", 0)
}

// ResolveQQPath is unsupported on this platform.
func ResolveQQPath(...string) (string, error) {
	return "", errUnsupported
}

// MainProcess is unsupported on this platform.
func MainProcess(string) (Process, error) {
	return Process{}, errUnsupported
}

// EnsureRunning is unsupported on this platform.
func EnsureRunning(string, time.Duration) (Process, error) {
	return Process{}, errUnsupported
}
