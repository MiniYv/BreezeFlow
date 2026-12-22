package obs

// redact.go centralises the emit-time scrubbing of values that must never reach
// a log line: named-pipe handles and full filesystem paths.

import (
	"crypto/sha256"
	"encoding/hex"
	"path"
	"strings"
)

// RedactPipe returns a stable short handle for a pipe name so a log never exposes
// a connectable handle. Empty input maps to "pipe#unknown".
func RedactPipe(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "pipe#unknown"
	}
	sum := sha256.Sum256([]byte(name))
	return "pipe#" + hex.EncodeToString(sum[:])[:8]
}

// RedactPath keeps only the final path element so full disk paths stay out of
// logs. Both separators are accepted because logs may carry Windows paths.
func RedactPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	p = strings.ReplaceAll(p, "\\", "/")
	p = strings.TrimRight(p, "/")
	if p == "" {
		return ""
	}
	return path.Base(p)
}
