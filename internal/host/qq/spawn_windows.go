//go:build windows

package qq

import (
	"fmt"
	"path/filepath"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// SpawnAndInject launches qqPath suspended, injects the hook module, then resumes it.
// Early injection is required to observe napi class registration performed while the
// client initialises. userDataDir, when set, is passed as --user-data-dir so the
// launched QQ belongs to that account's profile.
func SpawnAndInject(qqPath, dllPath, userDataDir string) (uint32, error) {
	if qqPath == "" {
		return 0, fmt.Errorf("qq: empty client path")
	}
	app, err := windows.UTF16PtrFromString(qqPath)
	if err != nil {
		return 0, fmt.Errorf("qq: encode client path: %w", err)
	}
	cmdline := `"` + qqPath + `"`
	if userDataDir != "" {
		cmdline += ` --user-data-dir="` + userDataDir + `"`
	}
	cmdlinePtr, err := windows.UTF16PtrFromString(cmdline)
	if err != nil {
		return 0, fmt.Errorf("qq: encode command line: %w", err)
	}
	dir, err := windows.UTF16PtrFromString(filepath.Dir(qqPath))
	if err != nil {
		return 0, fmt.Errorf("qq: encode client dir: %w", err)
	}
	si := &windows.StartupInfo{Cb: uint32(unsafe.Sizeof(windows.StartupInfo{}))}
	var pi windows.ProcessInformation
	breakaway := uint32(windows.CREATE_BREAKAWAY_FROM_JOB)
	if err := windows.CreateProcess(app, cmdlinePtr, nil, nil, false,
		windows.CREATE_SUSPENDED|windows.CREATE_NEW_PROCESS_GROUP|breakaway, nil, dir, si, &pi); err != nil {
		err = windows.CreateProcess(app, cmdlinePtr, nil, nil, false,
			windows.CREATE_SUSPENDED|windows.CREATE_NEW_PROCESS_GROUP, nil, dir, si, &pi)
		if err != nil {
			return 0, fmt.Errorf("qq: create suspended process: %w", err)
		}
	}
	pid := pi.ProcessId
	if err := Inject(pid, dllPath); err != nil {
		_ = windows.TerminateProcess(pi.Process, 1)
		windows.CloseHandle(pi.Thread)
		windows.CloseHandle(pi.Process)
		return 0, err
	}
	time.Sleep(150 * time.Millisecond)
	if _, err := windows.ResumeThread(pi.Thread); err != nil {
		_ = windows.TerminateProcess(pi.Process, 1)
		windows.CloseHandle(pi.Thread)
		windows.CloseHandle(pi.Process)
		return 0, fmt.Errorf("qq: resume main thread: %w", err)
	}
	windows.CloseHandle(pi.Thread)
	windows.CloseHandle(pi.Process)
	return pid, nil
}
