//go:build windows

package config

// Platform source defaults on Windows: QQ with the bundled winmm.dll proxy in
// bin/, left dormant until the panel or startup code injects explicitly.
func defaultSource() SourceConfig {
	return SourceConfig{
		Kind: "qq", InjectMode: "auto", ProcessName: "QQ.exe",
		DLLPath:  `bin\winmm.dll`,
		PipeName: "breezeflow24",
		// AutoInject stays false: the panel injects explicitly on request.
		AutoInject: false, MaxFrameBytes: 1 << 20,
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
