// Package state provides concurrency-safe bounded state stores, request flag
// codecs, single-flight caching, and dual-level history concurrency gating for
// the native MSF driver.
//
// It uses only the Go standard library.
package state

func clampCapacity(value, fallback int) int {
	if value < 1 {
		if fallback < 1 {
			return 1
		}
		return fallback
	}
	return value
}

func isASCIIDigits(s string) bool {
	if len(s) == 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
