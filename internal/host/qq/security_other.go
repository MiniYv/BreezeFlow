//go:build !windows && !linux

package qq

import "os"

func verifyLocalFile(string, os.FileMode) bool { return false }
func verifyLocalDir(string) bool               { return false }
