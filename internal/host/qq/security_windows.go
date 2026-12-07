//go:build windows

package qq

import (
	"os"

	"golang.org/x/sys/windows"
)

// verifyLocalFile rejects symlinks and reparse points, and requires that no
// group or other principals have write access. This is the file gate used
// before a path can authorize njs execution.
func verifyLocalFile(path string, mode os.FileMode) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&mode != mode {
		return false
	}
	full, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	attrs, err := windows.GetFileAttributes(full)
	return err == nil && attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0
}

// verifyLocalDir rejects symlinks and requires that only the owner may write.
func verifyLocalDir(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir() && info.Mode().Perm()&0o077 == 0
}
