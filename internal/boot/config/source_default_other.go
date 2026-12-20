//go:build !linux && !windows

package config

// Fallback source defaults on other hosts: the wire/1 bridge TCP listener.
func defaultSource() SourceConfig {
	return SourceConfig{Kind: "tcp", Addr: "127.0.0.1:6700", MaxFrameBytes: 1 << 20}
}

func defaultSourceKind() string { return "tcp" }

func defaultSourceAddr() string { return "127.0.0.1:6700" }

func defaultInjectMode(kind string) string {
	if kind == "qq" {
		return "auto"
	}
	return ""
}
