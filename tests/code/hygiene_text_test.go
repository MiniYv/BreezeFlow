package code

import (
	"path/filepath"
	"strings"
	"testing"
)

// Real account identifiers are spelled in split form so this deny-list does not
// itself become the leak it is meant to catch.
var privacyParts = [][]string{
	{"192", "004", "908"},
	{"1972", "693", "082"},
	{"304", "563", "880"},
	{"1130", "657", "798"},
	{"1737", "307", "825"},
	{"3165", "685", "652"},
	{"3291", "967", "833"},
	{"3699", "923", "126"},
	{"u_sQwR7", "rfp2yDux", "kbuoo3_0Q"},
	{"u_xrZq7", "4hMGwjdv", "aP9kjn1Fw"},
}

var secretParts = [][]string{
	{"uTxC5", "RWMM", "7wq"},
	{"d98ccd", "eeb24b", "44ca9d0b"},
	{"de527e", "5056ee", "c39cfc18"},
	{"Tjm52", "01314", "@"},
}

func assemble(parts [][]string) []string {
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		out = append(out, strings.Join(p, ""))
	}
	return out
}

func TestNoPrivateIDs(t *testing.T) {
	t.Parallel()
	ids := assemble(privacyParts)
	walkSource(t, func(rel string, content []byte) {
		text := string(content)
		for _, id := range ids {
			if strings.Contains(text, id) {
				t.Errorf("private id %q in %s", id[:4]+"...", rel)
			}
		}
	})
}

func TestNoSecrets(t *testing.T) {
	t.Parallel()
	secrets := assemble(secretParts)
	walkSource(t, func(rel string, content []byte) {
		text := string(content)
		for _, s := range secrets {
			if strings.Contains(text, s) {
				t.Errorf("secret %q in %s", s[:4]+"...", rel)
			}
		}
	})
}

// codeExts are the files where an absolute developer path is a real defect.
var codeExts = map[string]bool{".go": true, ".ts": true, ".tsx": true, ".json": true}

func TestNoHardcodedPaths(t *testing.T) {
	t.Parallel()
	patterns := []string{
		`D:\`, `C:\Users`, `C:\Program`,
		`/home/`, `/Users/`, `E:\ai`,
	}
	walkSource(t, func(rel string, content []byte) {
		if !codeExts[strings.ToLower(filepath.Ext(rel))] {
			return
		}
		text := string(content)
		for _, p := range patterns {
			if strings.Contains(text, p) {
				t.Errorf("hardcoded path %q in %s", p, rel)
			}
		}
	})
}