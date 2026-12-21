package qq

// account_discover.go resolves a QQ account and its user-data-dir without
// injecting anything. The auth/login.enc file is plain JSON on both Windows and
// Linux, so one parser covers both; the --user-data-dir may live on the main
// process or any of its Electron children.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// ErrNoAccount reports that login.enc is absent, corrupt or empty: there is no
// usable account yet, but the caller should treat this as a normal state, never
// as a failure.
var ErrNoAccount = errors.New("qq: no account in login.enc")

// Account is one remembered login entry inside login.enc. UIN is kept as the
// string the file spells (login.enc writes "uin":"1000000001"), so the JSON
// decodes verbatim; callers that need a number parse it themselves.
type Account struct {
	UIN         string `json:"uin"`
	Nickname    string `json:"nickname"`
	FacePath    string `json:"facePath"`
	IsAutoLogin bool   `json:"isAutoLogin"`
	IsUserLogin bool   `json:"isUserLogin"`
}

// LoginFile is the decoded auth/login.enc content.
type LoginFile struct {
	Account   string    `json:"account"`
	LoginList []Account `json:"loginList"`
}

// LoginFilePath joins a user-data-dir with the relative auth/login.enc path.
func LoginFilePath(profileDir string) string {
	return filepath.Join(profileDir, "auth", "login.enc")
}

// ParseLoginFile decodes plain JSON login.enc content. A corrupt payload is an
// error; an empty loginList is left to the caller to judge.
func ParseLoginFile(data []byte) (*LoginFile, error) {
	var f LoginFile
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("qq: parse login.enc: %w", err)
	}
	return &f, nil
}

// ReadLoginFile reads and decodes <profileDir>/auth/login.enc.
func ReadLoginFile(profileDir string) (*LoginFile, error) {
	data, err := os.ReadFile(LoginFilePath(profileDir))
	if err != nil {
		return nil, err
	}
	return ParseLoginFile(data)
}

// Current resolves the active account. The `account` field wins; when QQ leaves
// it zero (logged out) it falls back to the first remembered login.
func (f *LoginFile) Current() (Account, bool) {
	if f == nil {
		return Account{}, false
	}
	// account is a string in the file; "0" means logged out, same as empty.
	if f.Account != "" && f.Account != "0" {
		for _, a := range f.LoginList {
			if a.UIN == f.Account {
				return a, true
			}
		}
		return Account{UIN: f.Account}, true
	}
	if len(f.LoginList) == 0 {
		return Account{}, false
	}
	return f.LoginList[0], true
}

// DiscoverAccount reads login.enc and resolves one account. A missing file, a
// corrupt payload or an empty loginList all yield ErrNoAccount.
func DiscoverAccount(profileDir string) (Account, error) {
	f, err := ReadLoginFile(profileDir)
	if err != nil {
		return Account{}, ErrNoAccount
	}
	if len(f.LoginList) == 0 {
		return Account{}, ErrNoAccount
	}
	acc, ok := f.Current()
	if !ok {
		return Account{}, ErrNoAccount
	}
	return acc, nil
}

// ExtractUserDataDir returns the value of --user-data-dir from a command line,
// handling both --user-data-dir=X and --user-data-dir X forms plus quotes.
func ExtractUserDataDir(args []string) string {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if strings.HasPrefix(arg, "--user-data-dir=") {
			return trimArg(arg[len("--user-data-dir="):])
		}
		if arg == "--user-data-dir" && i+1 < len(args) {
			return trimArg(args[i+1])
		}
	}
	return ""
}

func trimArg(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 {
		if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
			s = s[1 : len(s)-1]
		}
	}
	return s
}

// DefaultProfileDir returns the platform default QQ user-data-dir, or "" when
// the host has no known default.
func DefaultProfileDir() string {
	switch runtime.GOOS {
	case "windows":
		appData := os.Getenv("APPDATA")
		if appData == "" {
			return ""
		}
		// APPDATA already resolves to ...\AppData\Roaming on Windows.
		return filepath.Join(appData, "QQ")
	case "linux":
		if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
			return filepath.Join(xdg, "QQ")
		}
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return ""
		}
		return filepath.Join(home, ".config", "QQ")
	default:
		return ""
	}
}

// DiscoverUINFromPartitions resolves the account logged in on one user-data-dir
// from its Partitions directory: QQ writes one qqnt_<uin> partition per login
// under <user-data-dir>/Partitions, so the most recently touched one is the
// instance's current account. This works even when login.enc is shared across
// instances (Windows keeps it in the default profile). Returns 0 when unknown.
func DiscoverUINFromPartitions(profileDir string) int64 {
	entries, err := os.ReadDir(filepath.Join(profileDir, "Partitions"))
	if err != nil {
		return 0
	}
	var best int64
	var bestTime time.Time
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasPrefix(name, "qqnt_") {
			continue
		}
		uin, perr := strconv.ParseInt(strings.TrimPrefix(name, "qqnt_"), 10, 64)
		if perr != nil || uin < 10000 {
			// qqnt_9210/9211/9212 are shared helper partitions, not accounts.
			continue
		}
		info, ierr := e.Info()
		if ierr != nil {
			continue
		}
		if info.ModTime().After(bestTime) {
			bestTime = info.ModTime()
			best = uin
		}
	}
	return best
}

// NicknameFor returns the remembered nickname for a uin from the default
// profile's login.enc (the shared credential file), or "" when unknown.
func NicknameFor(uin int64) string {
	dir := DefaultProfileDir()
	if dir == "" {
		return ""
	}
	f, err := ReadLoginFile(dir)
	if err != nil {
		return ""
	}
	want := strconv.FormatInt(uin, 10)
	for _, a := range f.LoginList {
		if a.UIN == want {
			return a.Nickname
		}
	}
	return ""
}

// SplitCommandLine splits a Windows-style command line into arguments,
// honoring double quotes so paths with spaces stay one argument.
func SplitCommandLine(s string) []string {
	var out []string
	var cur strings.Builder
	inQuote := false
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	for _, r := range s {
		switch {
		case r == '"':
			inQuote = !inQuote
		case (r == ' ' || r == '\t') && !inQuote:
			flush()
		default:
			cur.WriteRune(r)
		}
	}
	flush()
	return out
}

// MainPIDForProfile returns the PID of the QQ main process launched with
// profileDir as --user-data-dir (case-insensitive). 0 when none matches.
func MainPIDForProfile(processName, profileDir string) uint32 {
	if profileDir == "" {
		return 0
	}
	if processName == "" {
		processName = ProcessName()
	}
	mains, err := MainProcesses(processName)
	if err != nil {
		return 0
	}
	want := filepath.Clean(profileDir)
	for _, m := range mains {
		cmd, cerr := CommandLine(m.PID)
		if cerr != nil {
			continue
		}
		dir := ExtractUserDataDir(SplitCommandLine(cmd))
		if dir == "" {
			dir = DefaultProfileDir()
		}
		if dir == "" {
			continue
		}
		if strings.EqualFold(filepath.Clean(dir), want) {
			return m.PID
		}
	}
	return 0
}

// ResolveProfileDir picks a user-data-dir for one main process: its own command
// line first, then its children's, then the platform default.
func ResolveProfileDir(selfArgs []string, childArgs [][]string) string {
	if d := ExtractUserDataDir(selfArgs); d != "" {
		return d
	}
	for _, args := range childArgs {
		if d := ExtractUserDataDir(args); d != "" {
			return d
		}
	}
	return DefaultProfileDir()
}

// ProcessInfo is a minimal process identity for parent-child mapping, kept free
// of any platform process type so the mapping logic stays testable everywhere.
type ProcessInfo struct {
	PID       uint32
	ParentPID uint32
}

// MainProcessInfo returns the process whose parent is not itself a listed QQ
// process, i.e. the Electron main process (mirrors process_windows.MainProcess).
func MainProcessInfo(procs []ProcessInfo) (ProcessInfo, bool) {
	if len(procs) == 0 {
		return ProcessInfo{}, false
	}
	pids := make(map[uint32]bool, len(procs))
	for _, p := range procs {
		pids[p.PID] = true
	}
	for _, p := range procs {
		if !pids[p.ParentPID] {
			return p, true
		}
	}
	return procs[0], true
}

// ChildrenOf returns the processes whose parent is pid.
func ChildrenOf(procs []ProcessInfo, pid uint32) []ProcessInfo {
	var out []ProcessInfo
	for _, p := range procs {
		if p.ParentPID == pid {
			out = append(out, p)
		}
	}
	return out
}

// MapMainToChildren links the main process to its children grouped by parent
// pid, so a caller can walk main -> children -> profile dir.
func MapMainToChildren(procs []ProcessInfo) (main ProcessInfo, children map[uint32][]ProcessInfo, ok bool) {
	main, ok = MainProcessInfo(procs)
	if !ok {
		return main, nil, false
	}
	children = make(map[uint32][]ProcessInfo)
	for _, p := range procs {
		children[p.ParentPID] = append(children[p.ParentPID], p)
	}
	return main, children, true
}
