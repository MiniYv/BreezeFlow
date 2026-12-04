package msgparse

import "strings"

var cqEscaper = strings.NewReplacer(
	"&", "&amp;",
	"[", "&#91;",
	"]", "&#93;",
	",", "&#44;",
)

var cqUnescaper = strings.NewReplacer(
	"&#91;", "[",
	"&#93;", "]",
	"&#44;", ",",
	"&amp;", "&",
)

func EscapeText(s string) string { return cqEscaper.Replace(s) }

func UnescapeText(s string) string { return cqUnescaper.Replace(s) }

type cqSegment struct {
	Type string
	Data map[string]string
}

func ParseCQ(text string) []cqSegment {
	var out []cqSegment
	for {
		start := strings.Index(text, "[CQ:")
		if start < 0 {
			if text != "" {
				out = append(out, cqSegment{Data: map[string]string{"text": UnescapeText(text)}})
			}
			return out
		}
		if start > 0 {
			out = append(out, cqSegment{Data: map[string]string{"text": UnescapeText(text[:start])}})
		}
		rest := text[start:]
		end := findCQEnd(rest)
		if end < 0 {
			out = append(out, cqSegment{Data: map[string]string{"text": UnescapeText(rest)}})
			return out
		}
		body := rest[len("[CQ:") : end]
		text = rest[end+1:]
		seg := parseCQBody(body)
		if seg.Type == "" {
			out = append(out, cqSegment{Data: map[string]string{"text": UnescapeText("[CQ:" + body + "]")}})
			continue
		}
		out = append(out, seg)
	}
}

func findCQEnd(s string) int {
	for i := len("[CQ:"); i < len(s); i++ {
		if s[i] == ']' {
			return i
		}
	}
	return -1
}

func parseCQBody(body string) cqSegment {
	parts := strings.Split(body, ",")
	seg := cqSegment{Type: strings.ToLower(strings.TrimSpace(parts[0])), Data: map[string]string{}}
	for _, p := range parts[1:] {
		kv := strings.SplitN(p, "=", 2)
		if len(kv) != 2 {
			continue
		}
		seg.Data[strings.TrimSpace(kv[0])] = UnescapeText(kv[1])
	}
	return seg
}
