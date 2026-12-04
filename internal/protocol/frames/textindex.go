package frames

// textindex.go joins the two capture channels back together.
//

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

// TextIndex holds full messages keyed by their QQ summary signature.
type TextIndex struct {
	bySig map[string]string
	// kept is bounded so a long session cannot grow without limit. Entries are
	// only needed while the corresponding summary is still in the ring.
	kept []string
}

const textIndexCap = 40000

func NewTextIndex() *TextIndex {
	return &TextIndex{bySig: make(map[string]string, 4096)}
}

// sig is the join key QQ's summary preserves.
func sig(prefix string, chars int) string {
	return strconv.Itoa(chars) + "\x00" + prefix
}

// add records a full message if it can ever be needed as a resolution target.
func (t *TextIndex) Add(s string) {
	if s == "" {
		return
	}
	n := utf8.RuneCountInString(s)
	// A message that short is never summarized, so it is never a target.
	if n <= 3 {
		return
	}
	prefix := string([]rune(s)[:3])
	key := sig(prefix, n)
	if _, seen := t.bySig[key]; seen {
		return
	}
	t.bySig[key] = s
	t.kept = append(t.kept, key)
	if len(t.kept) > textIndexCap {
		drop := t.kept[0]
		t.kept = t.kept[1:]
		delete(t.bySig, drop)
	}
}

// resolve implements frames.TextResolver.
func (t *TextIndex) Resolve(prefix string, chars int) (string, bool) {
	s, ok := t.bySig[sig(prefix, chars)]
	return s, ok
}

// isStringEntry reports whether a ring entry is a V8 string record and returns
// its payload.
func isStringEntry(entry string) (string, bool) {
	switch {
	case strings.HasPrefix(entry, "STR8 "):
		return strings.TrimPrefix(entry, "STR8 "), true
	case strings.HasPrefix(entry, "STR16 "):
		return strings.TrimPrefix(entry, "STR16 "), true
	}
	return "", false
}

// feed consumes a poll batch: string records build the index, and continuation
// chunks (tag ends with '+') are re-joined with the entry before them.
func (t *TextIndex) Feed(batch []string) {
	var pending string
	for _, e := range batch {
		if s, ok := isStringEntry(e); ok {
			// A continuation is a freshly split fragment of the same string.
			if pending != "" {
				pending += s
				continue
			}
			pending = s
			continue
		}
		if strings.HasPrefix(e, "STR8+ ") || strings.HasPrefix(e, "STR16+ ") {
			pending += e[strings.Index(e, " ")+1:]
			continue
		}
		// Any other record ends the run: the accumulated string is complete.
		if pending != "" {
			t.Add(pending)
			pending = ""
		}
	}
	if pending != "" {
		t.Add(pending)
	}
}

var _ TextResolver = (*TextIndex)(nil).Resolve
