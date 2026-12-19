package archcheck

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

const ModulePrefix = "obrt/"

type pkg struct {
	ImportPath  string
	Imports     []string
	TestImports []string
	Name        string
}

type rule struct {
	owner  string
	forbid []string
	reason string
}

var rules = []rule{
	{"internal/session", []string{"internal/protocol", "internal/onebot", "internal/transport", "internal/uiapi", "internal/manager", "internal/boot"}, "access layer must not depend on protocol/onebot/consumers"},
	{"internal/protocol", []string{"internal/onebot", "internal/session", "internal/transport", "internal/uiapi", "internal/manager", "internal/boot"}, "decoder must not depend on adapters or access"},
	{"internal/onebot", []string{"internal/session", "internal/transport", "internal/uiapi", "internal/manager", "internal/boot"}, "onebot facade must not depend on access or consumers"},
	{"internal/onebot/convert", []string{"internal/session", "internal/transport", "internal/uiapi", "internal/manager", "internal/boot"}, "convert projects upward only"},
	{"internal/onebot/actions", []string{"internal/session", "internal/transport", "internal/uiapi", "internal/manager", "internal/boot"}, "actions depend on model and actionkit only"},
	{"internal/onebot/actionkit", []string{"internal/session", "internal/protocol", "internal/transport", "internal/uiapi", "internal/manager", "internal/boot", "internal/onebot/actions"}, "param parsing stays side-effect free"},
	{"internal/onebot/msgparse", []string{"internal/session", "internal/transport", "internal/uiapi", "internal/manager", "internal/boot"}, "message parsing has no transport"},
	{"internal/transport", []string{"internal/session", "internal/protocol", "internal/uiapi", "internal/manager"}, "entry adapters depend on the onebot facade"},
	{"internal/ui", []string{"internal/protocol", "internal/onebot", "internal/transport", "internal/uiapi", "internal/session", "internal/manager", "internal/boot"}, "UI talks only through Host"},
	{"internal/uiapi", []string{"internal/protocol", "internal/onebot", "internal/session"}, "webui backend projects Host"},
	{"internal/manager", []string{"internal/boot"}, "manager must not own the composition root"},
	{"internal/host/qq", []string{"internal/onebot", "internal/transport", "internal/uiapi", "internal/manager", "internal/boot"}, "host bridge is an access-layer adapter"},
	{"internal/msf", []string{"internal/onebot", "internal/transport", "internal/uiapi", "internal/manager", "internal/boot"}, "msf native driver layer must not depend on onebot/transport/uiapi/manager/boot"},
	{"internal/bridge/qqsrc", []string{"internal/onebot", "internal/transport", "internal/uiapi", "internal/manager", "internal/boot"}, "capture bridge reads access+protocol, projects model only"},
	{"internal/store", []string{"internal/protocol", "internal/onebot", "internal/session", "internal/transport", "internal/uiapi"}, "storage knows only model"},
	{"internal/model", []string{"internal/"}, "model is the shared leaf"},
	{"internal/obs", []string{"internal/"}, "obs is shared infrastructure"},
	{"internal/netsec", []string{"internal/"}, "netsec is a stdlib-only security leaf"},
	{"internal/ratelimit", []string{"internal/"}, "ratelimit is a stdlib-only concurrency leaf"},
}

var stdlibOnly = []string{
	"internal/model",
	"internal/obs",
	"internal/netsec",
	"internal/ratelimit",
	"internal/msf/fsm",
	"internal/msf/state",
	"internal/msf/abi",
	"internal/protocol/msf/pb",
}

// Violation describes a repository layout invariant violation.
type Violation struct {
	Package string
	Reason  string
}

func (v Violation) String() string {
	if v.Package == "" {
		return v.Reason
	}
	return fmt.Sprintf("%s: %s", v.Package, v.Reason)
}

func isThirdPartyImport(imp string) bool {
	if strings.HasPrefix(imp, ModulePrefix) || imp == "obrt" {
		return false
	}
	first := imp
	if idx := strings.IndexByte(imp, '/'); idx >= 0 {
		first = imp[:idx]
	}
	return strings.Contains(first, ".")
}

// LayeringViolations returns every forbidden import edge.
func LayeringViolations(root string) ([]string, error) {
	pkgs, err := listPackages(root)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, p := range pkgs {
		rel := strings.TrimPrefix(p.ImportPath, ModulePrefix)
		if !strings.HasPrefix(p.ImportPath, "obrt") {
			continue
		}
		imports := append(append([]string{}, p.Imports...), p.TestImports...)
		for _, r := range rules {
			if rel != r.owner && !strings.HasPrefix(rel, r.owner+"/") {
				continue
			}
			for _, imp := range imports {
				for _, forbidden := range r.forbid {
					if imp == ModulePrefix+forbidden || strings.HasPrefix(imp, ModulePrefix+forbidden+"/") {
						out = append(out, fmt.Sprintf("%s imports %s (%s)", rel, strings.TrimPrefix(imp, ModulePrefix), r.reason))
					}
				}
			}
		}
		for _, only := range stdlibOnly {
			if rel != only {
				continue
			}
			for _, imp := range imports {
				if strings.HasPrefix(imp, ModulePrefix) {
					out = append(out, fmt.Sprintf("%s imports internal package %s (must stay stdlib-only)", rel, imp))
				}
			}
			for _, imp := range p.Imports {
				if isThirdPartyImport(imp) {
					out = append(out, fmt.Sprintf("%s imports third-party package %s (must stay stdlib-only)", rel, imp))
				}
			}
		}
	}
	return out, nil
}

var allowedTopDirs = map[string]bool{
	"cmd":      true,
	"internal": true,
	"sdk":      true,
	"tests":    true,
}

// LayoutViolations verifies repository package layout boundaries:
//   - all Go packages live under cmd/, internal/, sdk/, or tests/;
//   - no package lives directly at module root or internal/ root;
//   - cmd/ and tests/ packages are never imported by production packages;
//   - internal/ package nesting depth stays bounded (<= 4 segments).
func LayoutViolations(root string) ([]Violation, error) {
	pkgs, err := listPackages(root)
	if err != nil {
		return nil, err
	}
	var out []Violation
	for _, p := range pkgs {
		if p.ImportPath == "obrt" {
			out = append(out, Violation{Package: p.ImportPath, Reason: "go package must not live directly at module root"})
			continue
		}
		if !strings.HasPrefix(p.ImportPath, ModulePrefix) {
			continue
		}
		rel := strings.TrimPrefix(p.ImportPath, ModulePrefix)
		parts := strings.Split(rel, "/")
		top := parts[0]
		if !allowedTopDirs[top] {
			out = append(out, Violation{Package: rel, Reason: fmt.Sprintf("top-level directory %q is outside allowed layout (cmd, internal, sdk, tests)", top)})
		}
		if rel == "internal" {
			out = append(out, Violation{Package: rel, Reason: "go package must not live directly in internal/"})
		}
		if top == "internal" && len(parts) > 4 {
			out = append(out, Violation{Package: rel, Reason: fmt.Sprintf("internal package nesting depth %d exceeds limit 4", len(parts))})
		}
		if top != "tests" {
			for _, imp := range p.Imports {
				if strings.HasPrefix(imp, ModulePrefix+"cmd/") {
					out = append(out, Violation{Package: rel, Reason: "production package must not import " + imp})
				}
				if strings.HasPrefix(imp, ModulePrefix+"tests/") {
					out = append(out, Violation{Package: rel, Reason: "non-test package must not import " + imp})
				}
			}
		}
	}
	return out, nil
}

func listPackages(dir string) ([]pkg, error) {
	cmd := exec.Command("go", "list", "-json", "./...")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOFLAGS=-mod=mod")
	raw, err := cmd.Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return nil, fmt.Errorf("go list failed: %s", strings.TrimSpace(string(ee.Stderr)))
		}
		return nil, err
	}
	var pkgs []pkg
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	for dec.More() {
		var p pkg
		if err := dec.Decode(&p); err != nil {
			return nil, err
		}
		pkgs = append(pkgs, p)
	}
	return pkgs, nil
}
