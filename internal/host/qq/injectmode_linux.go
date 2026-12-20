//go:build linux

package qq

import "strings"

// IsExternalInjectMode reports whether the mode is handled by the external
// Linux launcher. auto is the adaptive start.sh mode; preload and gdb force
// its two injection strategies; external remains a legacy alias.
func IsExternalInjectMode(mode string) bool {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", "auto", "external", "preload", "gdb":
		return true
	}
	return false
}
