package obs

import (
	"os"
	"strings"
)

// PlainConsole reports whether ANSI and Unicode decoration should be suppressed.
func PlainConsole() bool {
	v := strings.TrimSpace(strings.ToLower(os.Getenv("OBRT_PLAIN_CONSOLE")))
	return v == "1" || v == "true" || v == "yes"
}

// ansi.go — colour codes for the console feed. Windows 10+ terminals understand
// ANSI escapes natively once UTF-8 is enabled, so no per-platform work is needed
// beyond what winconsole already does.

const (
	AnsiReset = "\x1b[0m"
	AnsiDim   = "\x1b[2m"
	AnsiBold  = "\x1b[1m"
	// AnsiBoldOff ends bold only; a full reset here would also drop the level
	// colour applied before the owner tag.
	AnsiBoldOff = "\x1b[22m"
	AnsiTeal    = "\x1b[38;2;74;157;154m"
	AnsiAmber   = "\x1b[38;2;232;184;109m"
	AnsiClay    = "\x1b[38;2;193;119;103m"
	AnsiSakura  = "\x1b[38;2;240;148;167m" // #F094A7 replaces the old green
	AnsiBlue    = "\x1b[38;2;96;165;250m"
	AnsiMute    = "\x1b[38;2;138;145;153m"
)

// levelColour maps a level onto its ANSI prefix.
func levelColour(level Level) string {
	switch level {
	case Debug:
		return AnsiMute
	case Warn:
		return AnsiAmber
	case Error:
		return AnsiClay
	default:
		return AnsiTeal
	}
}

// stripANSI removes colour codes: the WebUI prints plain text and colours by
// class, so escape sequences must never reach the browser.
func StripANSI(s string) string {
	if !strings.Contains(s, "\x1b") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			j := i + 2
			for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
				j++
			}
			i = j
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// Line marks shared by the console and the feed renderer.
const (
	SysMark = "✦"
	MsgMark = "▶"
	// SysDotMark prefixes account-scoped lines so they never read as system ones.
	SysDotMark = "◆"
	EvntMark   = "●"
)
