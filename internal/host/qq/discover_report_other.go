//go:build !windows

package qq

// DiscoverReport mirrors the Windows diagnostic API without attempting a local
// client discovery on Linux; Linux uses the external LD_PRELOAD bridge.
func DiscoverReport() (*Install, []string, error) {
	inst, err := Discover()
	return inst, []string{"platform: QQ discovery is Windows-only"}, err
}
