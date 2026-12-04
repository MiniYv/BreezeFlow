//go:build windows

package boot

import (
	"errors"
	"fmt"

	"golang.org/x/sys/windows"
)

// singleInstanceMutexName is a global named mutex; two obrtd processes would
// otherwise fight over the bolt file lock and fail intermittently.
const singleInstanceMutexName = `Global\BreezeFlow-obrtd-single-instance`

// singleInstanceHandle is held for the whole process lifetime on purpose: the
// OS releases the mutex when the process exits, which is exactly the lock scope.
var singleInstanceHandle windows.Handle

// acquireSingleInstance claims the named mutex and returns an error when
// another obrtd instance already exists; it never shows a window.
func acquireSingleInstance() error {
	name, err := windows.UTF16PtrFromString(singleInstanceMutexName)
	if err != nil {
		return fmt.Errorf("boot: single instance mutex name: %w", err)
	}
	handle, err := windows.CreateMutex(nil, false, name)
	if err != nil {
		if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			return fmt.Errorf("boot: another obrtd instance is already running")
		}
		return fmt.Errorf("boot: create single instance mutex: %w", err)
	}
	singleInstanceHandle = handle
	return nil
}
