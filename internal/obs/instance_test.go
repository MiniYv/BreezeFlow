package obs

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestInstanceLogFileAndPrefix verifies that a per-instance logger shares the
// aggregate ring/console with the root but writes its own daily file, and that
// its console lines carry the [<id>] prefix.
func TestInstanceLogFileAndPrefix(t *testing.T) {
	dir := t.TempDir()
	var buf bytes.Buffer
	rootPath := filepath.Join(dir, "obrtd.log")
	instPath := filepath.Join(dir, "instances", "qq-100001", "instance.log")

	l := NewWithFile(Debug, 32, &buf, rootPath)
	defer l.CloseFile()
	inst := l.Scope("instance").WithOwner("qq-100001").
		WithFileSink(instPath, "qq-100001")
	defer inst.CloseFile()

	inst.Infof("hello from instance")
	l.Infof("hello from root")

	// The shared ring keeps both lines for the WebUI, each with its owner set.
	recent := l.Recent(0, Debug, 32)
	foundInst, foundRoot := false, false
	for _, e := range recent {
		if strings.Contains(e.Msg, "hello from instance") {
			if e.Owner != "qq-100001" {
				t.Fatalf("instance entry owner = %q, want qq-100001", e.Owner)
			}
			foundInst = true
		}
		if strings.Contains(e.Msg, "hello from root") {
			if e.Owner != "" {
				t.Fatalf("system entry owner = %q, want empty", e.Owner)
			}
			foundRoot = true
		}
	}
	if !foundInst || !foundRoot {
		t.Fatalf("shared ring missing lines: inst=%v root=%v", foundInst, foundRoot)
	}

	// The console is the single aggregate; the instance line names the owner
	// exactly once and omits the id= field from the text.
	lines := strings.Split(StripANSI(buf.String()), "\n")
	var sawOwner, sawGlobal bool
	for _, line := range lines {
		if strings.Contains(line, "hello from instance") {
			if strings.Count(line, "qq-100001") != 1 {
				t.Fatalf("instance console line must name owner once: %q", line)
			}
			if !strings.HasPrefix(strings.TrimSpace(line), "[qq-100001] ") {
				t.Fatalf("owner must lead the console line in brackets: %q", line)
			}
			if strings.Contains(line, "id=") {
				t.Fatalf("fields must not leak into console text: %q", line)
			}
			sawOwner = true
		}
		if strings.Contains(line, "hello from root") {
			if strings.Contains(line, "qq-100001") {
				t.Fatalf("global console line must not carry an instance owner: %q", line)
			}
			sawGlobal = true
		}
	}
	if !sawOwner || !sawGlobal {
		t.Fatalf("console checks: owner=%v global=%v", sawOwner, sawGlobal)
	}

	// Files stay separated: the instance line lands in instance.log, the global
	// line stays in obrtd.log.
	instData, err := os.ReadFile(instPath)
	if err != nil {
		t.Fatalf("instance log: %v", err)
	}
	if !strings.Contains(string(instData), "hello from instance") {
		t.Fatalf("instance.log missing instance line: %q", instData)
	}
	if strings.Contains(string(instData), "hello from root") {
		t.Fatalf("instance.log must not carry global lines: %q", instData)
	}
	rootData, err := os.ReadFile(rootPath)
	if err != nil {
		t.Fatalf("root log: %v", err)
	}
	if !strings.Contains(string(rootData), "hello from root") {
		t.Fatalf("obrtd.log missing global line: %q", rootData)
	}
	if strings.Contains(string(rootData), "hello from instance") {
		t.Fatalf("obrtd.log must not carry instance lines: %q", rootData)
	}
}

// TestRawLineCarriesPrefix covers the event feed path: Raw lines from an
// instance logger must also carry the prefix on the console.
func TestRawLineCarriesPrefix(t *testing.T) {
	var buf bytes.Buffer
	l := New(Debug, 16, &buf)
	inst := l.WithFileSink(filepath.Join(t.TempDir(), "i.log"), "qq-200002")
	defer inst.CloseFile()
	inst.Raw("feed line")

	out := StripANSI(buf.String())
	// Raw lines now render through the shared template: owner once, no extra
	// bracketed prefix.
	if strings.Count(out, "qq-200002") != 1 || !strings.Contains(out, "feed line") {
		t.Fatalf("raw feed line owner wrong: %q", out)
	}
}
