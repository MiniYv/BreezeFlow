package code

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

var textExts = map[string]bool{
	".go": true, ".json": true, ".sh": true, ".ps1": true,
	".bat": true, ".ts": true, ".tsx": true, ".md": true, ".yml": true,
}

// repoRoot walks up from the package directory until go.mod is found.
func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	require.NoError(t, err)
	for i := 0; i < 8; i++ {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	t.Fatal("go.mod not found above the test directory")
	return ""
}

// walkSource visits every tracked text file under the repository root.
// The hygiene test itself is skipped: it must contain the patterns it looks for.
func walkSource(t *testing.T, fn func(rel string, content []byte)) {
	t.Helper()
	root := repoRoot(t)
	cmd := exec.Command("git", "ls-files", "-z")
	cmd.Dir = root
	raw, err := cmd.Output()
	require.NoError(t, err)
	for _, name := range strings.Split(string(raw), "\x00") {
		base := filepath.Base(name)
		if name == "" || base == "hygiene_test.go" || base == "hygiene_text_test.go" {
			continue
		}
		if !textExts[strings.ToLower(filepath.Ext(name))] {
			continue
		}
		content, rerr := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if rerr != nil {
			continue
		}
		fn(filepath.ToSlash(name), content)
	}
}

func TestNoBOM(t *testing.T) {
	t.Parallel()
	walkSource(t, func(rel string, content []byte) {
		if len(content) >= 3 && content[0] == 0xEF && content[1] == 0xBB && content[2] == 0xBF {
			t.Errorf("BOM in %s", rel)
		}
	})
}
