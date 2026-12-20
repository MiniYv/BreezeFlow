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

// allowEdges lists owner|import pairs that stay legal even though a forbid
// prefix matches. A permission gate is shared policy, not an access layer, so
// the facade and the entry adapters may use it directly; the gate itself is
// kept dependency-free by its own rule below.
var allowEdges = map[string]bool{
	"internal/onebot|internal/manager/permission":    true,
	"internal/transport|internal/manager/permission": true,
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
	{"internal/manager/permission", []string{"internal/transport", "internal/mcp", "internal/uiapi", "internal/boot", "internal/manager", "internal/onebot"}, "permission gate is shared policy; it must not depend upward"},
	{"internal/ui", []string{"internal/protocol", "internal/onebot", "internal/transport", "internal/uiapi", "internal/session", "internal/manager", "internal/boot"}, "UI talks only through Host"},
	{"internal/uiapi", []string{"internal/protocol", "internal/onebot", "internal/session"}, "webui backend projects Host"},
	{"internal/manager", []string{"internal/boot"}, "manager must not own the composition root"},
		{"internal/host/qq", []string{"internal/onebot", "internal/transport", "internal/uiapi", "internal/manager", "internal/boot"}, "host bridge is an access-layer adapter"},
	{"internal/bridge/qqsrc", []string{"internal/onebot", "internal/transport", "internal/uiapi", "internal/manager", "internal/boot"}, "capture bridge reads access+protocol, projects model only"},
	{"internal/store", []string{"internal/protocol", "internal/onebot", "internal/session", "internal/transport", "internal/uiapi"}, "storage knows only model"},
	{"internal/model", []string{"internal/"}, "model is the shared leaf"},
	{"internal/obs", []string{"internal/"}, "obs is shared infrastructure"},
}

var stdlibOnly = []string{"internal/model", "internal/obs"}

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
				if allowEdges[rel+"|"+strings.TrimPrefix(imp, ModulePrefix)] {
					continue
				}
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
