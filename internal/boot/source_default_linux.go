//go:build linux

package boot

// Platform source defaults on Linux: the goq unix-socket source. goq inside QQ
// dials BF_GOQ_SOCK; obrtd owns the listener. auto is the adaptive start.sh
// mode (gdb hot-inject or LD_PRELOAD fallback), so no dllPath is needed.

func defaultSource() SourceConfig {
	return SourceConfig{
		Kind: "qq", InjectMode: "auto", ProcessName: "qq",
		AutoInject: true, MaxFrameBytes: 1 << 20,
	}
}

func defaultSourceKind() string { return "qq" }

func defaultSourceAddr() string { return "" }

func defaultInjectMode(kind string) string {
	if kind == "qq" {
		return "auto"
	}
	return ""
}
