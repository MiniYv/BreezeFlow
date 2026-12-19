package msgparse

import (
	"sort"
	"strings"
)

// EscapeText escapes plain text outside CQ tags per OneBot v11:
// only '&', '[' and ']' are escaped; commas stay literal.
func EscapeText(s string) string {
	return escapeCQ(s, false)
}

// EscapeValue escapes a CQ parameter value per OneBot v11:
// '&', '[', ']' and ',' are escaped.
func EscapeValue(s string) string {
	return escapeCQ(s, true)
}

func escapeCQ(s string, escapeComma bool) string {
	first := -1
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '&', '[', ']':
			first = i
		case ',':
			if escapeComma {
				first = i
			}
		}
		if first >= 0 {
			break
		}
	}
	if first < 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 16)
	b.WriteString(s[:first])
	for i := first; i < len(s); i++ {
		switch s[i] {
		case '&':
			b.WriteString("&amp;")
		case '[':
			b.WriteString("&#91;")
		case ']':
			b.WriteString("&#93;")
		case ',':
			if escapeComma {
				b.WriteString("&#44;")
			} else {
				b.WriteByte(',')
			}
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// UnescapeText performs a single-pass unescape of '&amp;', '&#91;' and '&#93;'
// so sequences such as "&amp;#91;" decode to "&#91;" without double-unescaping.
func UnescapeText(s string) string {
	return unescapeCQ(s, false)
}

// UnescapeValue performs a single-pass unescape of '&amp;', '&#91;', '&#93;' and '&#44;'.
func UnescapeValue(s string) string {
	return unescapeCQ(s, true)
}

func unescapeCQ(s string, unescapeComma bool) string {
	first := strings.IndexByte(s, '&')
	if first < 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	b.WriteString(s[:first])
	i := first
	for i < len(s) {
		if s[i] != '&' {
			next := strings.IndexByte(s[i:], '&')
			if next < 0 {
				b.WriteString(s[i:])
				break
			}
			b.WriteString(s[i : i+next])
			i += next
			continue
		}
		rem := s[i:]
		switch {
		case strings.HasPrefix(rem, "&amp;"):
			b.WriteByte('&')
			i += 5
		case strings.HasPrefix(rem, "&#91;"):
			b.WriteByte('[')
			i += 5
		case strings.HasPrefix(rem, "&#93;"):
			b.WriteByte(']')
			i += 5
		case unescapeComma && strings.HasPrefix(rem, "&#44;"):
			b.WriteByte(',')
			i += 5
		default:
			b.WriteByte('&')
			i++
		}
	}
	return b.String()
}

// CQSegment represents one parsed segment from a CQ-encoded message string.
// Plain text chunks use Type == "text" with Data["text"] unescaped via UnescapeText.
type CQSegment struct {
	Type string
	Data map[string]string
	keys []string
}

type cqSegment = CQSegment

func isCQTokenChar(b byte) bool {
	return (b >= '0' && b <= '9') ||
		(b >= 'A' && b <= 'Z') ||
		(b >= 'a' && b <= 'z') ||
		b == '_' || b == '-'
}

func isDangerousCQKey(k string) bool {
	return k == "" || k == "__proto__" || k == "constructor" || k == "prototype"
}

// FormatCQSegment serialises a CQSegment back into canonical "[CQ:type,k=v,...]" form,
// preserving valid parameters in original order and skipping empty or dangerous keys.
func FormatCQSegment(seg CQSegment) string {
	if seg.Type == "" || seg.Type == "text" {
		return EscapeText(seg.Data["text"])
	}
	var b strings.Builder
	b.WriteString("[CQ:")
	b.WriteString(seg.Type)
	keys := seg.keys
	if len(keys) == 0 && len(seg.Data) > 0 {
		keys = make([]string, 0, len(seg.Data))
		for k := range seg.Data {
			if !isDangerousCQKey(k) {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
	}
	for _, k := range keys {
		if isDangerousCQKey(k) {
			continue
		}
		v, ok := seg.Data[k]
		if !ok {
			continue
		}
		b.WriteByte(',')
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(EscapeValue(v))
	}
	b.WriteByte(']')
	return b.String()
}

// ParseCQ parses a CQ-encoded string in strict O(N) linear time without backtracking.
// Unknown CQ types and all of their valid parameters are preserved; empty or dangerous
// keys are skipped. Malformed or unclosed tags degrade to plain text.
func ParseCQ(input string) []CQSegment {
	if input == "" {
		return nil
	}
	var out []CQSegment
	n := len(input)
	lastTextIndex := 0
	searchFrom := 0

	appendText := func(raw string) {
		if raw == "" {
			return
		}
		out = append(out, CQSegment{
			Type: "text",
			Data: map[string]string{"text": UnescapeText(raw)},
		})
	}

	for searchFrom < n {
		rel := strings.Index(input[searchFrom:], "[CQ:")
		if rel < 0 {
			break
		}
		start := searchFrom + rel
		typeStart := start + 4
		p := typeStart
		for p < n && isCQTokenChar(input[p]) {
			p++
		}
		if p >= n {
			break
		}
		if p == typeStart {
			searchFrom = p
			continue
		}
		delim := input[p]
		if delim != ']' && delim != ',' {
			searchFrom = p
			continue
		}

		cqType := input[typeStart:p]
		if delim == ']' {
			if start > lastTextIndex {
				appendText(input[lastTextIndex:start])
			}
			out = append(out, CQSegment{
				Type: cqType,
				Data: map[string]string{},
			})
			lastTextIndex = p + 1
			searchFrom = p + 1
			continue
		}

		data := make(map[string]string)
		var keys []string
		seenKey := make(map[string]bool)
		malformed := false
		eofReached := false

		for p < n && input[p] == ',' {
			keyStart := p + 1
			kEnd := keyStart
			for kEnd < n && isCQTokenChar(input[kEnd]) {
				kEnd++
			}
			if kEnd >= n {
				eofReached = true
				break
			}
			if kEnd == keyStart || input[kEnd] != '=' {
				// [keyStart, kEnd) contains only token chars (no '['), and any
				// candidate starting within [start, p] fails at this boundary,
				// so advancing searchFrom monotonically to kEnd guarantees O(N).
				searchFrom = kEnd
				malformed = true
				break
			}
			key := input[keyStart:kEnd]
			valStart := kEnd + 1
			vEnd := valStart
			for vEnd < n && input[vEnd] != ',' && input[vEnd] != ']' {
				vEnd++
			}
			if vEnd >= n {
				eofReached = true
				break
			}
			if !isDangerousCQKey(key) {
				if !seenKey[key] {
					seenKey[key] = true
					keys = append(keys, key)
				}
				data[key] = UnescapeValue(input[valStart:vEnd])
			}
			p = vEnd
		}

		if eofReached {
			break
		}
		if malformed {
			continue
		}
		if p < n && input[p] == ']' {
			if start > lastTextIndex {
				appendText(input[lastTextIndex:start])
			}
			out = append(out, CQSegment{
				Type: cqType,
				Data: data,
				keys: keys,
			})
			lastTextIndex = p + 1
			searchFrom = p + 1
			continue
		}
		searchFrom = p
	}

	if lastTextIndex < n {
		appendText(input[lastTextIndex:])
	}
	return out
}
