//go:build !windows

package qq

import "fmt"

// imagePath is unavailable off Windows; it exists so shared diagnostics compile
// while Linux continues using its external session path.
func imagePath(uint32) (string, error) {
	return "", fmt.Errorf("process image path is windows-only")
}
