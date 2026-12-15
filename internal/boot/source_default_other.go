//go:build !linux

package boot

// Platform source defaults off Linux: the wire/1 bridge.js TCP listener that
// Windows and other hosts use (Windows itself runs winmm injection, but the
// config default is the shared tcp shape).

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
