package uiapi

// portal_isolation_test.go enforces the optional-integration boundary: the
// panel talks to the portal only over HTTP and never links portal packages.

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestUIApiDoesNotImportPortalPackages(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	fset := token.NewFileSet()
	checked := 0
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Join(".", name), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		checked++
		for _, spec := range file.Imports {
			path, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatalf("import path %s: %v", spec.Path.Value, err)
			}
			if path == "obrt/internal/portal" || strings.HasPrefix(path, "obrt/internal/portal/") ||
				path == "obrt/cmd/portal" || strings.HasPrefix(path, "obrt/cmd/portal/") {
				t.Errorf("%s imports %q; uiapi must reach portal over HTTP only", name, path)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no uiapi source files inspected")
	}
}

// TestPortalZeroValueIsDisabled guards the removable-feature contract: an
// unconfigured server starts with the portal proxy switched off.
func TestPortalZeroValueIsDisabled(t *testing.T) {
	var cfg PortalConfig
	if cfg.usable() {
		t.Fatal("zero-value portal config must be disabled")
	}
	if cfg.timeout().Seconds() != defaultPortalTimeoutSec {
		t.Fatalf("zero-value timeout = %v", cfg.timeout())
	}
	if cfg.communityWSURL() != "" {
		t.Fatal("zero-value endpoint must not derive a ws url")
	}
	if _, ok := cfg.communityWSUpstream("token=x"); ok {
		t.Fatal("zero-value endpoint must not produce an upstream ws url")
	}
}
