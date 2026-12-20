//go:build !linux

package boot

import "obrt/internal/boot/config"

// Platform source defaults are owned by the config package.
func defaultSource() SourceConfig { return config.DefaultSource() }

func defaultSourceKind() string { return config.DefaultSourceKind() }

func defaultSourceAddr() string { return config.DefaultSourceAddr() }

func defaultInjectMode(kind string) string { return config.DefaultInjectMode(kind) }
