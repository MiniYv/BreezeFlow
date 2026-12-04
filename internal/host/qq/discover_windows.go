//go:build windows

package qq

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/sys/windows"
)

// Install describes a QQ installation resolved from the live machine.
type Install struct {
	Exe     string // absolute path to QQ.exe
	Dir     string // directory containing QQ.exe
	QQNT    string // newest <Dir>\versions\*\QQNT.dll, empty when absent
	Version string // version directory name, e.g. 9.9.37-54395
}

// Discover locates the QQ installation without compiling in any path.
//
func Discover() (*Install, error) {
	inst, _, err := DiscoverReport()
	return inst, err
}

// DiscoverReport is Discover plus the fate of every lookup lane.
//
// Cold starts fail here when the client is not running and the machine keeps no
// install path in the registry; the lane list says which of the four attempts
// answered and why the others did not, so the failure is actionable.
func DiscoverReport() (*Install, []string, error) {
	t := NewTracer()
	var exe string

	if p := strings.TrimSpace(os.Getenv("BREEZEFLOW_QQ_PATH")); p != "" {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			exe = p
			t.Addf("lane env: BREEZEFLOW_QQ_PATH=%s ok", p)
		} else {
			t.Addf("lane env: BREEZEFLOW_QQ_PATH=%s unusable (%v)", p, err)
		}
	} else {
		t.Addf("lane env: BREEZEFLOW_QQ_PATH unset")
	}

	if exe == "" {
		if p, err := MainProcess("QQ.exe"); err == nil && p.Exe != "" {
			exe = p.Exe
			t.Addf("lane process: %s (pid %d)", p.Exe, p.PID)
		} else {
			t.Addf("lane process: no QQ.exe running")
		}
	}

	if exe == "" {
		if p := registryQQPath(); p != "" {
			exe = p
			t.Addf("lane registry: %s", p)
		} else {
			t.Addf("lane registry: no install path under Tencent\\QQNT")
		}
	}

	if exe == "" {
		var lanes []string
		exe, lanes = scanFixedDrivesReport("QQ.exe", 5)
		t.Addf("lane scan: %s", strings.Join(lanes, "; "))
	}

	if exe == "" {
		return nil, t.Lines(), fmt.Errorf("%s: qq: installation not found (set source.qqPath or BREEZEFLOW_QQ_PATH)", ReasonNoClient)
	}
	inst := &Install{Exe: exe, Dir: filepath.Dir(exe)}
	inst.QQNT, inst.Version = newestQQNT(inst.Dir)
	t.Addf("resolved: exe=%s qqnt=%s version=%s", inst.Exe, inst.QQNT, inst.Version)
	return inst, t.Lines(), nil
}

// scanFixedDrivesReport is the diagnostic twin of scanFixedDrives: it keeps
// walking past unreadable directories (the production scan aborts on the first
// error, which is exactly why a client on another drive is never reached) and
// reports each drive it tried.
func scanFixedDrivesReport(name string, maxDepth int) (string, []string) {
	bits, err := windows.GetLogicalDrives()
	if err != nil {
		return "", []string{"logical drives unavailable"}
	}
	var lanes []string
	for i := 0; i < 26; i++ {
		if bits&(1<<uint(i)) == 0 {
			continue
		}
		root := string(rune('A'+i)) + `:\`
		if _, err := os.Stat(root); err != nil {
			continue
		}
		found, errs := walkFindTolerant(root, name, maxDepth)
		if found != "" {
			lanes = append(lanes, fmt.Sprintf("%s found %s", root, found))
			return found, lanes
		}
		if len(errs) > 0 {
			lanes = append(lanes, fmt.Sprintf("%s no hit (%d unreadable: %s)", root, len(errs), strings.Join(errs[:min(len(errs), 2)], ", ")))
		} else {
			lanes = append(lanes, root+" no hit")
		}
	}
	return "", lanes
}

func equalFoldSkip(name string, skip map[string]bool) bool {
	for candidate := range skip {
		if equalFold(name, candidate) {
			return true
		}
	}
	return false
}

// walkFindTolerant finds name while recording (not aborting on) read errors.
func walkFindTolerant(root, name string, maxDepth int) (string, []string) {
	skip := map[string]bool{
		"$Recycle.Bin": true, "System Volume Information": true,
		"Windows": true, "ProgramData": true, "Recovery": true,
	}
	var found string
	var errs []string
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if found != "" {
			return filepath.SkipAll
		}
		if err != nil {
			if len(errs) < 3 {
				errs = append(errs, filepath.Base(p))
			}
			// WalkDir supplies d=nil when a directory cannot be read. SkipDir
			// prunes only that subtree; a file-level error skips only that file.
			if d == nil {
				return filepath.SkipDir
			}
			return nil
		}
		if p == root {
			return nil
		}
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil {
			return nil
		}
		depth := strings.Count(rel, string(os.PathSeparator)) + 1
		if d.IsDir() {
			if depth >= maxDepth || equalFoldSkip(d.Name(), skip) {
				return filepath.SkipDir
			}
			return nil
		}
		if equalFold(d.Name(), name) {
			if fi, e := d.Info(); e == nil && !fi.IsDir() {
				found = p
				return filepath.SkipAll
			}
		}
		return nil
	})
	return found, errs
}

// Resolve returns the installation, honouring an explicit executable
// override. An override wins so a portable copy can be targeted per run
// without touching the machine-wide discovery.
func Resolve(override string) (*Install, error) {
	if override != "" {
		if fi, err := os.Stat(override); err == nil && !fi.IsDir() {
			inst := &Install{Exe: override, Dir: filepath.Dir(override)}
			inst.QQNT, inst.Version = newestQQNT(inst.Dir)
			return inst, nil
		}
		return nil, fmt.Errorf("qq: %s not found", override)
	}
	return Discover()
}

// newestQQNT picks the most recently written versions\*\QQNT.dll.
// QQ keeps old version directories after an upgrade, so picking the first
// glob hit would bind to a stale build.
func newestQQNT(dir string) (path, version string) {
	matches, _ := filepath.Glob(filepath.Join(dir, "versions", "*", "QQNT.dll"))
	type cand struct {
		p string
		t int64
	}
	var cands []cand
	for _, m := range matches {
		fi, err := os.Stat(m)
		if err != nil || fi.IsDir() {
			continue
		}
		cands = append(cands, cand{m, fi.ModTime().UnixNano()})
	}
	if len(cands) == 0 {
		return "", ""
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].t > cands[j].t })
	return cands[0].p, filepath.Base(filepath.Dir(cands[0].p))
}

// scanFixedDrives searches each fixed drive for name within maxDepth.
// Depth is capped so a large data drive cannot stall startup, and system
// trees that never hold the executable are skipped.
func scanFixedDrives(name string, maxDepth int) string {
	found, _ := scanFixedDrivesReport(name, maxDepth)
	return found
}

func walkFind(root, name string, maxDepth int) string {
	found, _ := walkFindTolerant(root, name, maxDepth)
	return found
}

// QQNTDLL resolves the newest QQNT.dll for scripting and diagnostics.
func QQNTDLL() (string, error) {
	inst, err := Discover()
	if err != nil {
		return "", err
	}
	if inst.QQNT == "" {
		return "", fmt.Errorf("qq: QQNT.dll not found under %s", filepath.Join(inst.Dir, "versions"))
	}
	return inst.QQNT, nil
}
