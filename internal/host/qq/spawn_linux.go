package qq

// spawn_linux.go — spawn injection is a Windows capability; on Linux the hook
// module enters via LD_PRELOAD before obrtd starts, so spawn never runs.

import "fmt"

func SpawnAndInject(qqPath, dllPath string) (uint32, error) {
	return 0, fmt.Errorf("qq: spawn injection is windows-only; use injectMode=external with the LD_PRELOAD bridge")
}
