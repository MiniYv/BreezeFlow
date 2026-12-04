package boot

// banner.go prints the startup logo with a per-column gradient inside a dashed
// frame, then the version line. The art itself is embedded, so no path is
// configured and the binary stays self-contained.

import (
	"embed"
	"fmt"
	"strings"

	"obrt/internal/obs"
)

//go:embed assets/banner.txt
var bannerFS embed.FS

// gradient steps the BreezeFlow teal through amber to clay, one stop per
// column, matching the WebUI palette.
var gradient = []string{
	"\x1b[38;2;74;157;154m",  // teal   #4a9d9a
	"\x1b[38;2;110;171;140m", // mid
	"\x1b[38;2;150;180;120m", // mid
	"\x1b[38;2;196;182;96m",  // amber  #e8b86d
	"\x1b[38;2;225;150;90m",  // mid
	"\x1b[38;2;193;119;103m", // clay   #c17767
}

// banner renders the art inside a dashed frame with a column gradient. Same
// character positions take two colours where stops overlap, which keeps the
// text readable while the frame reads as one gradient sweep.
func banner(version string) string {
	if obs.PlainConsole() {
		return fmt.Sprintf("BreezeFlow %s\n====================\n", version)
	}
	raw, err := bannerFS.ReadFile("assets/banner.txt")
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	width := 0
	for _, l := range lines {
		if w := len([]rune(l)); w > width {
			width = w
		}
	}

	var b strings.Builder
	dash := strings.Repeat("─", width+4)
	b.WriteString(obs.AnsiTeal + "╎" + dash + "╎" + obs.AnsiReset + "\n")
	for _, l := range lines {
		runes := []rune(l)
		b.WriteString(obs.AnsiTeal + "╎ " + obs.AnsiReset)
		for i, r := range runes {
			stop := int(float64(i) / float64(maxRunes(width, 1)) * float64(len(gradient)-1))
			b.WriteString(gradient[stop] + string(r))
		}
		b.WriteString(" " + obs.AnsiTeal + "╎" + obs.AnsiReset + "\n")
	}
	b.WriteString(obs.AnsiTeal + "╎" + dash + "╎" + obs.AnsiReset + "\n")
	b.WriteString(fmt.Sprintf("  %sBreezeFlow %s%s\n", obs.AnsiAmber, version, obs.AnsiReset))
	return b.String()
}

func maxRunes(a, b int) int {
	if a > b {
		return a
	}
	return b
}
