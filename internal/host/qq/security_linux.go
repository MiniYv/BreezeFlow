//go:build linux

package qq

import "os"

// verifyLocalFile rejects symlinks and non-regular files. We use os.Lstat
// rather than Stat so a symlink cannot point outside a trusted directory.
func verifyLocalFile(path string, mode os.FileMode) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&mode == mode && info.Mode().Perm()&0o077 == 0
}

// verifyLocalDir rejects symlinks and requires that only the owner may write.
func verifyLocalDir(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir() && info.Mode().Perm()&0o077 == 0
}
