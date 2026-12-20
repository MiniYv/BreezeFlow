package obs

// consolefmt.go renders both the console form and the plain form of a system
// log entry. The plain form is what the WebUI prints: the browser cannot use
// ANSI codes, so colouring stays a front-end concern.

import (
	"sort"
	"strings"
	"time"
)

// systemText renders "[LEVEL] [time] SYS [scope] message fields" without colour.
func systemText(e Entry) string {
	var b strings.Builder
	b.WriteString("[" + strings.ToUpper(e.Level.String()) + "]")
	b.WriteString(" [" + time.UnixMilli(e.Time).Format("15:04:05.000") + "]")
	b.WriteString(" " + SysMark + " SYS")
	if e.Scope != "" {
		b.WriteString(" [" + e.Scope + "]")
	}
	b.WriteString(" " + e.Msg)
	// Audit entries render a plain sentence; their structured fields stay in the
	// entry for the WebUI and tests but are not dumped onto the console line.
	if len(e.Fields) > 0 && e.Scope != "audit" {
		keys := make([]string, 0, len(e.Fields))
		for k := range e.Fields {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			b.WriteString(" " + k + "=" + e.Fields[k])
		}
	}
	return b.String()
}

// formatSystem is systemText wrapped in the level colour for the console.
func formatSystem(e Entry) string {
	plain := systemText(e)
	if PlainConsole() {
		return StripConsoleMarks(StripANSI(plain))
	}
	return AnsiMute + plain + AnsiReset
}

// StripConsoleMarks replaces decoration that old Windows consoles render as boxes.
func StripConsoleMarks(s string) string {
	s = strings.NewReplacer("✦", "[SYS]", "▶", "[MSG]", "●", "[EVT]", "←", "<-", "→", "->", "╎", "|").Replace(s)
	return s
}
