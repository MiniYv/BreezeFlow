package obs

// consolefmt.go holds the two renderings of one entry:
//   console  "[qq-1] [INFO] [12:34:56.789] ◆ message"  (owner first, bracketed)
//   panel    "[INFO] [12:34:56.789] ◆ [scope] message" (no owner: the panel
//            already filters by account, so repeating it is noise)
// Fields never enter either text.

import (
	"strings"
	"time"
)

// bodyText renders level, time, marker, optional scope and message.
func bodyText(e Entry, plain bool) string {
	var b strings.Builder
	b.WriteString("[")
	b.WriteString(strings.ToUpper(e.Level.String()))
	b.WriteString("] [")
	b.WriteString(time.UnixMilli(e.Time).Format("15:04:05.000"))
	b.WriteString("] ")
	// Three symbols, same as before: star for system lines, and the feed adds
	// arrow/dot for messages and events. Account lines carry no extra glyph;
	// the terminal prefix already names them.
	if e.Owner == "" {
		if !plain {
			b.WriteString(SysMark)
			b.WriteString(" ")
		}
		b.WriteString("SYS ")
	}
	if e.Scope != "" {
		b.WriteString("[")
		b.WriteString(e.Scope)
		b.WriteString("] ")
	}
	b.WriteString(e.Msg)
	return b.String()
}

// consoleText prefixes the owning account so a single terminal stream stays
// readable when several accounts log at once.
func consoleText(e Entry, plain bool) string {
	line := bodyText(e, plain)
	if e.Owner == "" {
		return line
	}
	if plain {
		return "[" + e.Owner + "] " + line
	}
	return AnsiBold + "[" + e.Owner + "]" + AnsiBoldOff + " " + line
}

// panelText is what the WebUI and the JSON line field show: no owner.
func panelText(e Entry) string {
	// The browser and the log file must never receive escape codes as text.
	return StripANSI(bodyText(e, false))
}

// formatSystem is the coloured console line.
func formatSystem(e Entry) string {
	if PlainConsole() {
		return StripConsoleMarks(StripANSI(consoleText(e, true)))
	}
	return levelColour(e.Level) + consoleText(e, false) + AnsiReset
}

// StripConsoleMarks replaces decoration that old Windows consoles render as boxes.
func StripConsoleMarks(s string) string {
	s = strings.NewReplacer("▶", "[MSG]", "●", "[EVT]", "←", "<-", "→", "->", "╎", "|").Replace(s)
	return s
}
