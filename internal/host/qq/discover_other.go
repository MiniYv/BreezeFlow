//go:build !windows

package qq

import "fmt"

// Install describes a QQ installation resolved from the live machine.
type Install struct {
	Exe     string
	Dir     string
	QQNT    string
	Version string
}

// Discover is unsupported off Windows.
func Discover() (*Install, error) {
	return nil, fmt.Errorf("qq: installation discovery is only implemented on windows")
}

// Resolve is unsupported off Windows.
func Resolve(string) (*Install, error) {
	return nil, fmt.Errorf("qq: installation discovery is only implemented on windows")
}

// QQNTDLL is unsupported off Windows.
func QQNTDLL() (string, error) {
	return "", fmt.Errorf("qq: installation discovery is only implemented on windows")
}
