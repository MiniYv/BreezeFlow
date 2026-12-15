//go:build linux

package manager

// defaultSourceKind is the fallback source kind when a manager config omits it.
// On Linux the goq unix-socket source is the only working path.

func defaultSourceKind() string { return "qq" }
