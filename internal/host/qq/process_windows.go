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

// MainProcesses returns every Electron main process: the QQ processes that no
// other QQ process lists as its parent. Several --user-data-dir instances each
// contribute exactly one main process.
func MainProcesses(name string) ([]Process, error) {
	procs, err := FindProcesses(name)
	if err != nil {
		return nil, err
	}
	pids := make(map[uint32]bool, len(procs))
	for _, p := range procs {
		pids[p.PID] = true
	}
	var mains []Process
	for _, p := range procs {
		if !pids[p.ParentPID] {
			mains = append(mains, p)
		}
	}
	if len(mains) == 0 {
		mains = procs
	}
	return mains, nil
}

// processBasicInformation is the 0-class info block NtQueryInformationProcess
// returns; PebBaseAddress is the field we need.
type processBasicInformation struct {
	exitStatus      uintptr
	pebBaseAddress  uintptr
	affinityMask    uintptr
	basePriority    uintptr
	uniqueProcessID uintptr
	inheritedFrom   uintptr
}

// unicodeString mirrors the NT UNICODE_STRING layout.
type unicodeString struct {
	length    uint16
	maxLength uint16
	buffer    uintptr
}

const processBasicInformationClass = 0

var (
	modNtdll                      = windows.NewLazySystemDLL("ntdll.dll")
	procNtQueryInformationProcess = modNtdll.NewProc("NtQueryInformationProcess")
)

func ntQueryInformationProcess(h windows.Handle, class int32, info *processBasicInformation) error {
	r1, _, _ := procNtQueryInformationProcess.Call(
		uintptr(h), uintptr(class), uintptr(unsafe.Pointer(info)),
		unsafe.Sizeof(*info), 0)
	if r1 != 0 {
		return fmt.Errorf("NtQueryInformationProcess status=%#x", r1)
	}
	return nil
}

func readProcMem(h windows.Handle, base uintptr, ptr unsafe.Pointer, size uintptr) error {
	var read uintptr
	err := windows.ReadProcessMemory(h, base, (*byte)(ptr), size, &read)
	if err != nil {
		return err
	}
	if read != size {
		return fmt.Errorf("ReadProcessMemory short read %d/%d", read, size)
	}
	return nil
}

// CommandLine reads the full command line of a live process via its PEB
// (x64 offsets: PEB.ProcessParameters at 0x20, CommandLine at 0x70).
// ProcessArgs splits the Windows command line using the same quoting rules as
// discovery, keeping --user-data-dir values with spaces intact.
func ProcessArgs(pid uint32) ([]string, error) {
	cmd, err := CommandLine(pid)
	if err != nil {
		return nil, err
	}
	return SplitCommandLine(cmd), nil
}

func CommandLine(pid uint32) (string, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_VM_READ, false, pid)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(h)

	var pbi processBasicInformation
	if err := ntQueryInformationProcess(h, processBasicInformationClass, &pbi); err != nil {
		return "", err
	}
	var params uintptr
	if err := readProcMem(h, pbi.pebBaseAddress+0x20, unsafe.Pointer(&params), unsafe.Sizeof(params)); err != nil {
		return "", err
	}
	var cmd unicodeString
	if err := readProcMem(h, params+0x70, unsafe.Pointer(&cmd), unsafe.Sizeof(cmd)); err != nil {
		return "", err
	}
	if cmd.length == 0 || cmd.buffer == 0 {
		return "", nil
	}
	buf := make([]uint16, cmd.length/2)
	if err := readProcMem(h, cmd.buffer, unsafe.Pointer(&buf[0]), uintptr(len(buf))*2); err != nil {
		return "", err
	}
	return windows.UTF16ToString(buf), nil
}
