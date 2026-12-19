package msgparse

import (
	"encoding/json"
	"math/rand"
	"strings"
	"testing"
	"time"

	"obrt/internal/model"
)

func TestParseStringMessage(t *testing.T) {
	elems, err := ParseMessage(json.RawMessage(`"hello world"`), false)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(elems) != 1 || elems[0].Text != "hello world" {
		t.Fatalf("unexpected: %+v", elems)
	}
}

func TestParseCQMessage(t *testing.T) {
	raw := "hi[CQ:at,qq=123]there[CQ:face,id=14]"
	elems, err := ParseMessage(json.RawMessage(`"`+raw+`"`), false)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(elems) != 4 {
		t.Fatalf("want 4 elements, got %d: %+v", len(elems), elems)
	}
	if elems[1].Type != model.ElemAt || elems[1].UIN != 123 {
		t.Fatalf("at: %+v", elems[1])
	}
	if elems[3].Type != model.ElemFace || elems[3].FaceID != 14 {
		t.Fatalf("face: %+v", elems[3])
	}
}

func TestParseEscapedText(t *testing.T) {
	elems, err := ParseMessage(json.RawMessage(`"[CQ:nope]&#91;x&#93;"`), false)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	var b strings.Builder
	for _, e := range elems {
		b.WriteString(e.Text)
	}
	if !strings.Contains(b.String(), "[x]") {
		t.Fatalf("escapes not restored: %q", b.String())
	}
}

func TestAutoEscapeKeepsCQLiteral(t *testing.T) {
	elems, err := ParseMessage(json.RawMessage(`"[CQ:at,qq=1]"`), true)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(elems) != 1 || elems[0].Text != "[CQ:at,qq=1]" {
		t.Fatalf("auto_escape must not parse CQ: %+v", elems)
	}
}

func TestParseArrayAndObject(t *testing.T) {
	arr := `[{"type":"text","data":{"text":"a"}},{"type":"at","data":{"qq":"all"}}]`
	elems, err := ParseMessage(json.RawMessage(arr), false)
	if err != nil {
		t.Fatalf("array: %v", err)
	}
	if len(elems) != 2 || elems[1].UIN != 0 {
		t.Fatalf("array parse: %+v", elems)
	}

	obj := `{"type":"image","data":{"file":"http://x/y.png","summary":"[img]"}}`
	elems, err = ParseMessage(json.RawMessage(obj), false)
	if err != nil {
		t.Fatalf("object: %v", err)
	}
	if elems[0].Type != model.ElemImage || elems[0].FileID != "http://x/y.png" {
		t.Fatalf("object parse: %+v", elems[0])
	}
}

func TestParseRejectsGarbage(t *testing.T) {
	if _, err := ParseMessage(json.RawMessage(`12`), false); err == nil {
		t.Fatal("number must be rejected")
	}
	if _, err := ParseMessage(json.RawMessage(`null`), false); err == nil {
		t.Fatal("null must be rejected")
	}
}

func TestParseMediaSegments(t *testing.T) {
	arr := `[{"type":"record","data":{"file":"http://x/a.mp3"}},
	         {"type":"video","data":{"file":"base64://xx","thumb":"http://t/1.jpg"}},
	         {"type":"file","data":{"file":"file:///d/report.pdf","name":"report.pdf"}}]`
	elems, err := ParseMessage(json.RawMessage(arr), false)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(elems) != 3 {
		t.Fatalf("want 3 elements, got %d", len(elems))
	}
	if elems[0].Type != model.ElemRecord || elems[0].FileID != "http://x/a.mp3" {
		t.Fatalf("record: %+v", elems[0])
	}
	if elems[1].Type != model.ElemVideo || elems[1].FileID != "base64://xx" ||
		elems[1].Thumb != "http://t/1.jpg" {
		t.Fatalf("video: %+v", elems[1])
	}
	if elems[2].Type != model.ElemFile || elems[2].Name != "report.pdf" ||
		elems[2].FileID != "file:///d/report.pdf" {
		t.Fatalf("file: %+v", elems[2])
	}
}

func TestRenderRoundTrip(t *testing.T) {
	elems := []model.Element{
		{Type: model.ElemText, Text: "a[b]c"},
		{Type: model.ElemAt, UIN: 42},
		{Type: model.ElemAt, UIN: 0},
		{Type: model.ElemImage, FileID: "f.png", URL: "http://x"},
	}
	cq := RenderCQ(elems)
	want := "a&#91;b&#93;c[CQ:at,qq=42][CQ:at,qq=all][CQ:image,file=f.png]"
	if cq != want {
		t.Fatalf("render mismatch:\n got %q\nwant %q", cq, want)
	}

	back, err := ParseMessage(json.RawMessage(`"`+strings.ReplaceAll(cq, `"`, `\"`)+`"`), false)
	if err != nil {
		t.Fatalf("re-parse: %v", err)
	}
	if len(back) != 4 || back[0].Text != "a[b]c" || back[1].UIN != 42 {
		t.Fatalf("round trip: %+v", back)
	}
}

func TestToSegmentsSkipsUnknown(t *testing.T) {
	segs := ToSegments([]model.Element{
		{Type: model.ElemText, Text: "x"},
		{Type: model.ElementType("mystery")},
	})
	if len(segs) != 1 {
		t.Fatalf("unknown element must be skipped: %+v", segs)
	}
	if segs[0]["type"] != "text" {
		t.Fatalf("segment: %+v", segs[0])
	}
}

func TestEscapeTextDoesNotEscapeComma(t *testing.T) {
	if got := EscapeText("a,b&[c]"); got != "a,b&amp;&#91;c&#93;" {
		t.Fatalf("EscapeText mismatch: got %q", got)
	}
	if got := EscapeValue("a,b&[c]"); got != "a&#44;b&amp;&#91;c&#93;" {
		t.Fatalf("EscapeValue mismatch: got %q", got)
	}
}

func TestUnescapeSinglePassNoDoubleUnescape(t *testing.T) {
	if got := UnescapeText("&amp;#91;c&#93;&amp;amp;"); got != "&#91;c]&amp;" {
		t.Fatalf("UnescapeText double-unescaped: got %q", got)
	}
	if got := UnescapeText("a,b &#44; &amp;#91;x&#93;"); got != "a,b &#44; &#91;x]" {
		t.Fatalf("UnescapeText comma/entity mismatch: got %q", got)
	}
	if got := UnescapeValue("&amp;#44;&amp;#91;&#44;&#91;&#93;"); got != "&#44;&#91;,[]" {
		t.Fatalf("UnescapeValue double-unescaped: got %q", got)
	}
}

func TestParseMessageUnescapesPlainTextWithoutCQ(t *testing.T) {
	elems, err := ParseMessage(json.RawMessage(`"a,b &amp;#91;c&#93;"`), false)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(elems) != 1 || elems[0].Type != model.ElemText || elems[0].Text != "a,b &#91;c]" {
		t.Fatalf("plain text without [CQ: must still be unescaped in single pass: %+v", elems)
	}

	literal, err := ParseMessage(json.RawMessage(`"a,b &amp;#91;c&#93;"`), true)
	if err != nil {
		t.Fatalf("parse autoEscape: %v", err)
	}
	if len(literal) != 1 || literal[0].Text != "a,b &amp;#91;c&#93;" {
		t.Fatalf("auto_escape=true must preserve literal text: %+v", literal)
	}
}

func TestParseCQUnknownTypePreservesParamsAndSkipsDangerousKeys(t *testing.T) {
	raw := "[CQ:custom_x,foo=a&#44;b,bar=1,__proto__=polluted,constructor=bad,prototype=evil]"
	segs := ParseCQ(raw)
	if len(segs) != 1 {
		t.Fatalf("want 1 segment, got %d: %+v", len(segs), segs)
	}
	if segs[0].Type != "custom_x" {
		t.Fatalf("want type custom_x, got %q", segs[0].Type)
	}
	if len(segs[0].Data) != 2 || segs[0].Data["foo"] != "a,b" || segs[0].Data["bar"] != "1" {
		t.Fatalf("unexpected data map: %+v", segs[0].Data)
	}

	elems, err := ParseMessage(json.RawMessage(`"`+raw+`"`), false)
	if err != nil {
		t.Fatalf("ParseMessage: %v", err)
	}
	if len(elems) != 1 || elems[0].Type != model.ElemText {
		t.Fatalf("unexpected elems: %+v", elems)
	}
	wantText := "[CQ:custom_x,foo=a&#44;b,bar=1]"
	if elems[0].Text != wantText {
		t.Fatalf("unknown CQ params lost:\n got %q\nwant %q", elems[0].Text, wantText)
	}
}

func TestRenderCQPreservesCommasInTextAndEscapesInValues(t *testing.T) {
	elems := []model.Element{
		{Type: model.ElemText, Text: "hello, world & [ok]"},
		{Type: model.ElemFile, FileID: "dir/a,b.pdf", Name: "report,1.pdf"},
		{Type: model.ElemJSON, Text: `{"a":1,"b":2}`},
	}
	rendered := RenderCQ(elems)
	want := `hello, world &amp; &#91;ok&#93;[CQ:file,file=dir/a&#44;b.pdf,name=report&#44;1.pdf][CQ:json,data={"a":1&#44;"b":2}]`
	if rendered != want {
		t.Fatalf("RenderCQ mismatch:\n got %q\nwant %q", rendered, want)
	}

	quoted, err := json.Marshal(rendered)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	back, err := ParseMessage(quoted, false)
	if err != nil {
		t.Fatalf("re-parse: %v", err)
	}
	if len(back) != 3 ||
		back[0].Text != "hello, world & [ok]" ||
		back[1].FileID != "dir/a,b.pdf" || back[1].Name != "report,1.pdf" ||
		back[2].Text != `{"a":1,"b":2}` {
		t.Fatalf("round-trip mismatch: %+v", back)
	}
}

func TestParseCQMalformedThenValidTag(t *testing.T) {
	segs := ParseCQ("[CQ:a,bad[CQ:at,qq=42]tail")
	if len(segs) != 3 {
		t.Fatalf("want 3 segs, got %d: %+v", len(segs), segs)
	}
	if segs[0].Type != "text" || segs[0].Data["text"] != "[CQ:a,bad" {
		t.Fatalf("seg0: %+v", segs[0])
	}
	if segs[1].Type != "at" || segs[1].Data["qq"] != "42" {
		t.Fatalf("seg1: %+v", segs[1])
	}
	if segs[2].Type != "text" || segs[2].Data["text"] != "tail" {
		t.Fatalf("seg2: %+v", segs[2])
	}
}

func TestParseCQLinearTimeStress(t *testing.T) {
	cases := []struct {
		name  string
		input string
	}{
		{"unclosed-55k", "[CQ:image,file=" + strings.Repeat("a", 55000)},
		{"repeated-unclosed-3600", strings.Repeat("[CQ:at,qq=12345", 3600)},
		{"malformed-tail-13k", "[CQ:record" + strings.Repeat(",k=v", 13000) + ",!malformed]"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Now()
			segs := ParseCQ(tc.input)
			elapsed := time.Since(start)
			if len(segs) != 1 || segs[0].Type != "text" {
				t.Fatalf("expected 1 text segment, got %d: %+v", len(segs), segs)
			}
			if elapsed >= 50*time.Millisecond {
				t.Fatalf("ParseCQ took %v (>= 50ms) on %s", elapsed, tc.name)
			}
		})
	}
}

func TestParseMessageLimits(t *testing.T) {
	oversized := `"` + strings.Repeat("x", maxMessageStringBytes+1) + `"`
	if _, err := ParseMessage(json.RawMessage(oversized), false); err == nil {
		t.Fatal("oversized string message must be rejected")
	}
	var b strings.Builder
	b.WriteByte('[')
	for i := 0; i <= maxMessageSegments; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(`{"type":"text","data":{"text":"a"}}`)
	}
	b.WriteByte(']')
	if _, err := ParseMessage(json.RawMessage(b.String()), false); err == nil {
		t.Fatal("oversized segment array must be rejected")
	}
}

func TestEscapeUnescapeProperty(t *testing.T) {
	rng := rand.New(rand.NewSource(20261219))
	tokens := []string{"a", ",", "[", "]", "&", "&amp;", "&#91;", "&#93;", "&#44;", "[CQ:", "=", "!"}
	for iter := 0; iter < 500; iter++ {
		var b strings.Builder
		n := rng.Intn(32)
		for i := 0; i < n; i++ {
			b.WriteString(tokens[rng.Intn(len(tokens))])
		}
		s := b.String()
		if got := UnescapeText(EscapeText(s)); got != s {
			t.Fatalf("text round-trip failed for %q: got %q", s, got)
		}
		if got := UnescapeValue(EscapeValue(s)); got != s {
			t.Fatalf("value round-trip failed for %q: got %q", s, got)
		}
		// ParseCQ must never panic on arbitrary adversarial token mixes.
		_ = ParseCQ(s)
	}
}
