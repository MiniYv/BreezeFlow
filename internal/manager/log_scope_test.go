package manager

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"obrt/internal/obs"
)

// TestLogMatchesScopeOwner pins owner-only scoping: system means no owner, an
// account view matches only its own owner, and all means everything.
func TestLogMatchesScopeOwner(t *testing.T) {
	sys := obs.Entry{Owner: ""}
	acctA := obs.Entry{Owner: "qq-a"}
	// A legacy instance field must not resurrect the removed fallback.
	legacy := obs.Entry{Owner: "", Fields: map[string]string{"instance": "qq-a", "id": "qq-a"}}

	cases := []struct {
		scope string
		e     obs.Entry
		want  bool
	}{
		{"all", sys, true},
		{"all", acctA, true},
		{"system", sys, true},
		{"system", acctA, false},
		{"qq-a", acctA, true},
		{"qq-b", acctA, false},
		{"qq-a", sys, false},
		{"qq-a", legacy, false},
		{"system", legacy, true},
	}
	for _, c := range cases {
		if got := logMatchesScope(c.scope, c.e); got != c.want {
			t.Errorf("logMatchesScope(%q, owner=%q)=%v want %v", c.scope, c.e.Owner, got, c.want)
		}
	}
}

func scopeTestManager(t *testing.T) (*Manager, *obs.Logger) {
	t.Helper()
	dir := t.TempDir()
	root := obs.New(obs.Debug, 512, io.Discard)
	m := New(root, dir, "test")
	t.Cleanup(func() { m.StopAll(context.Background()) })
	return m, root
}

func addDisabledInstance(t *testing.T, m *Manager, id string) {
	t.Helper()
	cfg := Config{ID: id, Enabled: false, Source: SourceConfig{Kind: "fake"}, MessageFormat: "array"}
	if err := m.add(context.Background(), cfg); err != nil {
		t.Fatalf("add %s: %v", id, err)
	}
}

// TestLogsFilterByOwner verifies the history query uses owner: a system line
// never shows in an account view and an account line never shows in system.
func TestLogsFilterByOwner(t *testing.T) {
	m, root := scopeTestManager(t)
	addDisabledInstance(t, m, "qq-a")
	addDisabledInstance(t, m, "qq-b")

	root.WithOwner("qq-a").Infof("line-a")
	root.WithOwner("qq-b").Infof("line-b")
	root.Infof("line-sys")

	view := func(id string) map[string]bool {
		out, err := m.Logs(id, "debug", 0, 0)
		if err != nil {
			t.Fatalf("logs %s: %v", id, err)
		}
		seen := map[string]bool{}
		for _, e := range out {
			seen[e.Msg] = true
		}
		return seen
	}

	if got := view("system"); !got["line-sys"] || got["line-a"] || got["line-b"] {
		t.Fatalf("system view leaked account lines: %v", got)
	}
	a := view("qq-a")
	if !a["line-a"] || a["line-b"] || a["line-sys"] {
		t.Fatalf("qq-a view wrong: %v", a)
	}
	// The disabled-state line is owned by qq-a, so it belongs to that view only.
	if !a["instance disabled"] {
		t.Fatalf("qq-a view missing its disabled state line: %v", a)
	}
	if got := view("all"); !got["line-a"] || !got["line-b"] || !got["line-sys"] {
		t.Fatalf("all view missing lines: %v", got)
	}
}

// TestDisabledInstanceSilent verifies a disabled instance mounts no file sink and
// emits exactly one owned state line instead of periodic output.
func TestDisabledInstanceSilent(t *testing.T) {
	m, root := scopeTestManager(t)
	addDisabledInstance(t, m, "qq-off")

	// No per-instance log file may exist for a disabled instance.
	path := filepath.Join(m.dataDir, "instances", "qq-off", "instance.log")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("disabled instance mounted a log file: err=%v", err)
	}

	countOwned := func() int {
		n := 0
		for _, e := range root.Recent(0, obs.Debug, 0) {
			if e.Owner != "qq-off" {
				continue
			}
			if !strings.Contains(e.Msg, "instance disabled") {
				t.Errorf("unexpected disabled-owner line: %q", e.Msg)
			}
			n++
		}
		return n
	}
	if n := countOwned(); n != 1 {
		t.Fatalf("disabled state lines=%d want 1", n)
	}
	time.Sleep(200 * time.Millisecond)
	if n := countOwned(); n != 1 {
		t.Fatalf("disabled instance emitted periodic lines: %d", n)
	}
}

// TestEnabledInstanceMountsOwnedFile verifies an enabled instance gets a
// per-instance file sink and every line is owner-tagged.
func TestEnabledInstanceMountsOwnedFile(t *testing.T) {
	root := obs.New(obs.Debug, 128, io.Discard)
	dir := t.TempDir()
	cfg := Config{
		ID: "qq-on", Enabled: true, Source: SourceConfig{Kind: "fake"},
		MessageFormat: "array", DataDir: dir,
		StorePath: filepath.Join(dir, "qq-on.db"),
	}
	inst, err := newInstance(cfg, root)
	if err != nil {
		t.Fatalf("newInstance: %v", err)
	}
	defer func() {
		_ = inst.st.Close()
		inst.log.CloseFile()
	}()
	inst.log.Infof("hello-on")

	var owned *obs.Entry
	for _, e := range root.Recent(0, obs.Debug, 0) {
		if strings.Contains(e.Msg, "hello-on") {
			copied := e
			owned = &copied
		}
	}
	if owned == nil || owned.Owner != "qq-on" {
		t.Fatalf("entry not owner-tagged: %+v", owned)
	}

	path := filepath.Join(dir, "instances", "qq-on", "instance.log")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("instance.log missing: %v", err)
	}
	// The per-instance file no longer repeats the owner: the file name is the
	// account, and the panel/terminal carry the tag where it is needed.
	if !strings.Contains(string(data), "hello-on") {
		t.Fatalf("instance.log content wrong: %q", data)
	}
}
