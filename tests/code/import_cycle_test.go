package code

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"golang.org/x/tools/go/packages"
)

func TestImportCycles(t *testing.T) {
	t.Parallel()
	cfg := &packages.Config{
		Mode: packages.NeedName | packages.NeedImports | packages.NeedDeps,
		Dir:  ".",
	}
	pkgs, err := packages.Load(cfg, "./...")
	require.NoError(t, err)

	type dep struct{ from, to string }
	seen := map[dep]bool{}
	var cycles []string

	for _, p := range pkgs {
		for _, imp := range p.Imports {
			d := dep{from: p.PkgPath, to: imp.PkgPath}
			if seen[d] {
				continue
			}
			seen[d] = true
			if isCycle(pkgs, p.PkgPath, imp.PkgPath) {
				cycles = append(cycles, d.from+" -> "+d.to)
			}
		}
	}
	assert.Empty(t, cycles, "import cycles: %v", cycles)
}

func isCycle(pkgs []*packages.Package, from, to string) bool {
	visited := map[string]bool{}
	stack := []string{to}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if cur == from {
			return true
		}
		if visited[cur] {
			continue
		}
		visited[cur] = true
		for _, p := range pkgs {
			if p.PkgPath == cur {
				for _, imp := range p.Imports {
					stack = append(stack, imp.PkgPath)
				}
				break
			}
		}
	}
	return false
}