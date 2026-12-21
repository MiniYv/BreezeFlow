package qq

// spawn_linux.go — spawn injection is a Windows capability; on Linux the hook
// module enters via LD_PRELOAD before obrtd starts, so spawn never runs.

import "fmt"

func SpawnAndInject(qqPath, dllPath, userDataDir string) (uint32, error) {
	_ = userDataDir
	return 0, fmt.Errorf("qq: spawn injection is windows-only; use injectMode=auto or preload on Linux")
}
