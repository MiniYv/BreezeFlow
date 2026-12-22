package obs

import (
	"strings"
	"testing"
	"time"
)

const fixedTime = "12:34:56.789"

func fixedStamp() int64 {
	return time.Date(2026, 12, 22, 12, 34, 56, 789000000, time.Local).UnixMilli()
}

// TestSystemTextTemplate locks the one canonical line shape and proves Fields
// never leak into the text.
func TestSystemTextTemplate(t *testing.T) {
	e := Entry{
		Time: fixedStamp(), Level: Info, Owner: "qq-1410605214", Scope: "onebot",
		Msg: "engine started", Fields: map[string]string{"id": "qq-1410605214"},
	}
	got := StripANSI(consoleText(e, false))
	want := "[qq-1410605214] [INFO] [" + fixedTime + "] [onebot] engine started"
	if got != want {
		t.Fatalf("systemText = %q, want %q", got, want)
	}
	if strings.Count(got, "qq-1410605214") != 1 {
		t.Fatalf("owner must appear once: %q", got)
	}
	if strings.Contains(got, "SYS") {
		t.Fatalf("owned entry must not render SYS: %q", got)
	}
	if strings.Contains(got, "id=") {
		t.Fatalf("fields must not be appended: %q", got)
	}
}

// TestSystemTextNoScope verifies the scope brackets are omitted when empty and
// that the owner is not wrapped in brackets.
func TestSystemTextNoScope(t *testing.T) {
	e := Entry{Time: fixedStamp(), Level: Warn, Owner: "qq-1", Msg: "hi"}
	got := StripANSI(consoleText(e, false))
	want := "[qq-1] [WARN] [" + fixedTime + "] hi"
	if got != want {
		t.Fatalf("systemText = %q, want %q", got, want)
	}
	if !strings.HasPrefix(got, "[qq-1] ") {
		t.Fatalf("owner must lead in brackets: %q", got)
	}
}

// TestSystemTextSystemOwner covers the system logger: SYS appears exactly once
// and StripConsoleMarks cannot manufacture a second one.
func TestSystemTextSystemOwner(t *testing.T) {
	e := Entry{Time: fixedStamp(), Level: Error, Scope: "webui", Msg: "boom"}
	got := StripANSI(consoleText(e, false))
	want := "[ERROR] [" + fixedTime + "] " + SysMark + " SYS [webui] boom"
	if got != want {
		t.Fatalf("systemText = %q, want %q", got, want)
	}
	if strings.Count(got, "SYS") != 1 {
		t.Fatalf("SYS must appear once: %q", got)
	}
	marked := StripConsoleMarks(got)
	if strings.Count(marked, "SYS") != 1 || strings.Contains(marked, "[SYS]") {
		t.Fatalf("StripConsoleMarks duplicated SYS: %q", marked)
	}
}

// TestFormatSystemPlainMode checks the plain-console branch emits no ANSI and no
// duplicated SYS marker.
func TestFormatSystemPlainMode(t *testing.T) {
	t.Setenv("OBRT_PLAIN_CONSOLE", "1")
	e := Entry{Time: fixedStamp(), Level: Info, Msg: "hello"}
	got := formatSystem(e)
	if strings.Contains(got, "\x1b") {
		t.Fatalf("plain console must not contain ANSI: %q", got)
	}
	if strings.Count(got, "SYS") != 1 {
		t.Fatalf("plain console SYS count = %d: %q", strings.Count(got, "SYS"), got)
	}
}
