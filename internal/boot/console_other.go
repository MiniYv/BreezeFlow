//go:build !windows

package boot

// enableUTF8Console is a no-op outside Windows.
func enableUTF8Console() {}
