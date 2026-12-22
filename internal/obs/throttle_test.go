package obs

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func logLines(s string) []string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		if strings.TrimSpace(line) != "" {
			out = append(out, line)
		}
	}
	return out
}

// TestThrottledWindow proves the 15s burst window emits once, and later repeats
// respect the 60s steady window with an "(xN)" suffix.
func TestThrottledWindow(t *testing.T) {
	var buf bytes.Buffer
	l := New(Debug, 16, &buf)
	cur := time.Unix(1000, 0)
	l.core.thr.now = func() time.Time { return cur }

	for i := 0; i < 3; i++ {
		l.Throttled("login-wait", Info, "waiting for login")
	}
	lines := logLines(buf.String())
	if len(lines) != 1 {
		t.Fatalf("within 15s want 1 line, got %d: %q", len(lines), buf.String())
	}

	cur = cur.Add(16 * time.Second)
	l.Throttled("login-wait", Info, "waiting for login")
	lines = logLines(buf.String())
	if len(lines) != 2 {
		t.Fatalf("after 15s want 2 lines, got %d: %q", len(lines), buf.String())
	}
	if !strings.Contains(lines[1], "(x2)") {
		t.Fatalf("suppressed count missing: %q", lines[1])
	}

	// Steady state is 60s: +30s is suppressed, +61s emits with the count.
	cur = cur.Add(30 * time.Second)
	l.Throttled("login-wait", Info, "waiting for login")
	if got := len(logLines(buf.String())); got != 2 {
		t.Fatalf("within 60s steady window must suppress, got %d lines", got)
	}
	cur = cur.Add(31 * time.Second)
	l.Throttled("login-wait", Info, "waiting for login")
	lines = logLines(buf.String())
	if len(lines) != 3 {
		t.Fatalf("after 60s want 3 lines, got %d: %q", len(lines), buf.String())
	}
	if !strings.Contains(lines[2], "(x1)") {
		t.Fatalf("steady suppression count missing: %q", lines[2])
	}
}

// TestThrottledOwnerKeying ensures different owners do not share a throttle slot.
func TestThrottledOwnerKeying(t *testing.T) {
	var buf bytes.Buffer
	l := New(Debug, 16, &buf)
	a := l.WithOwner("qq-a")
	b := l.WithOwner("qq-b")
	a.Throttled("poll", Info, "poll")
	b.Throttled("poll", Info, "poll")
	if got := len(logLines(buf.String())); got != 2 {
		t.Fatalf("distinct owners must each emit once, got %d lines", got)
	}
}
