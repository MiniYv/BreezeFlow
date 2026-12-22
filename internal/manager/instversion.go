package manager

// instversion.go resolves the installed QQ build once and caches it, so the
// panel and telemetry can show a real version instead of an empty cell.

import (
	"sync"

	"obrt/internal/host/qq"
)

var (
	qqVersionOnce sync.Once
	qqVersionVal  string
)

func qqInstallVersion() string {
	qqVersionOnce.Do(func() {
		if inst, err := qq.Discover(); err == nil && inst != nil {
			qqVersionVal = inst.Version
		}
	})
	return qqVersionVal
}
