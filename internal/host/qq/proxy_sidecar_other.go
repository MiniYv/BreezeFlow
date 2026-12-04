//go:build !windows

package qq

func needsProxySidecar(string) bool { return false }

func prepareProxySidecar(string) (func() bool, string, error) { return nil, "", nil }
