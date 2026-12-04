//go:build !windows

package winconsole

// Force is a no-op outside Windows: a Unix terminal is already UTF-8, and
// there is no code page to switch.
func Force() {}
