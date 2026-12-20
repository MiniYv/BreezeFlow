//go:build linux

package config

import "runtime"

// Platform source defaults on Linux: the goq source injected into QQ. The
// injection SO ships beside the daemon under bin/, matching the release layout.
func defaultSource() SourceConfig {
	return SourceConfig{
		Kind: "qq", InjectMode: "auto", ProcessName: "QQ",
		DLLPath:    "bin/breeze-linux-" + runtime.GOARCH + ".so",
		PipeName:   "breezeflow24",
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
