//go:build !linux

package qq

import "strings"

// IsExternalInjectMode keeps the legacy external session mode off Linux.
func IsExternalInjectMode(mode string) bool {
	return strings.EqualFold(strings.TrimSpace(mode), "external")
}
