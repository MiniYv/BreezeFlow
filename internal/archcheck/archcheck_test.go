package archcheck

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot resolve caller")
	}
	return filepath.Join(filepath.Dir(file), "..", "..")
}

func TestLayering(t *testing.T) {
	root := repoRoot(t)
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("repo root not found: %v", err)
	}
	vs, err := LayeringViolations(root)
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	for _, v := range vs {
		t.Error(v)
	}
}

func TestSDKIsolation(t *testing.T) {
	vs, err := SDKViolations(repoRoot(t))
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	for _, v := range vs {
		t.Error(v)
	}
}

func TestLayout(t *testing.T) {
	vs, err := LayoutViolations(repoRoot(t))
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	for _, v := range vs {
		t.Error(v.String())
	}
}

func TestMSFArchRulesRegistered(t *testing.T) {
	wantStdlib := []string{
		"internal/msf/fsm",
		"internal/msf/state",
		"internal/msf/abi",
		"internal/protocol/msf/pb",
	}
	stdSet := make(map[string]bool, len(stdlibOnly))
	for _, pkg := range stdlibOnly {
		stdSet[pkg] = true
	}
	for _, want := range wantStdlib {
		if !stdSet[want] {
			t.Errorf("stdlibOnly missing %q", want)
		}
	}

	var msfRule *rule
	for i := range rules {
		if rules[i].owner == "internal/msf" {
			msfRule = &rules[i]
			break
		}
	}
	if msfRule == nil {
		t.Fatal("missing layering rule for internal/msf")
	}
	forbidSet := make(map[string]bool, len(msfRule.forbid))
	for _, f := range msfRule.forbid {
		forbidSet[f] = true
	}
	for _, want := range []string{
		"internal/onebot",
		"internal/transport",
		"internal/uiapi",
		"internal/manager",
		"internal/boot",
	} {
		if !forbidSet[want] {
			t.Errorf("internal/msf rule missing forbidden target %q", want)
		}
	}
}
