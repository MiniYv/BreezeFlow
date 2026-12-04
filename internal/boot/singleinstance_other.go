//go:build !windows

package boot

// acquireSingleInstance is a no-op outside Windows: single-instance guarding
// relies on the Win32 named mutex and only matters on Windows.
func acquireSingleInstance() error { return nil }
