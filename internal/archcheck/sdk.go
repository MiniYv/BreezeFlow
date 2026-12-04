package archcheck

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// SDKViolations returns every internal package reachable from ./sdk.
func SDKViolations(root string) ([]string, error) {
	cmd := exec.Command("go", "list", "-deps", "./sdk", "./sdk/segment")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOFLAGS=-mod=mod")
	out, err := cmd.Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return nil, fmt.Errorf("go list failed: %s", strings.TrimSpace(string(ee.Stderr)))
		}
		return nil, err
	}
	var bad []string
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "obrt/internal") ||
			(strings.HasPrefix(line, "obrt/") && strings.Contains(line, "/internal/")) {
			bad = append(bad, "sdk depends on "+line)
		}
	}
	return bad, nil
}
