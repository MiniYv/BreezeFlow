//go:build !linux

package manager

// defaultSourceKind is the fallback source kind when a manager config omits it.
// Off Linux the wire/1 tcp bridge is the shared default.

func defaultSourceKind() string { return "tcp" }
