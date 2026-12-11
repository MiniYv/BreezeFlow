package msgparse

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"obrt/internal/model"
)

func TestParseAllSupportedCQTypes(t *testing.T) {
	cq := "a[CQ:at,qq=123][CQ:face,id=14][CQ:reply,id=42][CQ:image,file=a.png][CQ:record,file=a.silk][CQ:video,file=a.mp4][CQ:file,file=a.txt,name=a.txt][CQ:forward,id=f1][CQ:json,data={\"x\":&#44;1}][CQ:xml,data=&lt;x/&gt;][CQ:markdown,content=hello][CQ:mface,emoji_id=e1][CQ:poke]"
	elems, err := ParseMessage(json.RawMessage(strconv.Quote(cq)), false)
	if err != nil {
		t.Fatal(err)
	}
	want := []model.ElementType{model.ElemText, model.ElemAt, model.ElemFace, model.ElemReply, model.ElemImage, model.ElemRecord, model.ElemVideo, model.ElemFile, model.ElemForward, model.ElemJSON, model.ElemXML, model.ElemMarkdown, model.ElemMface, model.ElemPoke}
	if len(elems) != len(want) {
		t.Fatalf("got %d elements, want %d: %+v", len(elems), len(want), elems)
	}
	for i, typ := range want {
		if elems[i].Type != typ {
			t.Fatalf("element %d type=%q want %q", i, elems[i].Type, typ)
		}
	}
	if elems[9].Text != `{"x":,1}` || elems[10].Text != "&lt;x/&gt;" {
		t.Fatalf("escaped card payloads were not restored: %+v", elems[9:11])
	}
}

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

func TestParseAtKeepsName(t *testing.T) {
	arr := `[{"type":"at","data":{"qq":"10001","name":"Alice"}}]`
	elems, err := ParseMessage(json.RawMessage(arr), false)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(elems) != 1 || elems[0].Type != model.ElemAt || elems[0].UIN != 10001 {
		t.Fatalf("at: %+v", elems)
	}
	if elems[0].AtName != "Alice" {
		t.Fatalf("at name must be kept for the send display: %+v", elems[0])
	}
}

func TestParseAtAll(t *testing.T) {
	arr := `[{"type":"at","data":{"qq":"all"}}]`
	elems, err := ParseMessage(json.RawMessage(arr), false)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(elems) != 1 || elems[0].Type != model.ElemAt || elems[0].UIN != 0 {
		t.Fatalf("at all: %+v", elems)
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

func TestCQToSegmentsPreservesExtendedQuerySegments(t *testing.T) {
	cq := "[CQ:forward,id=f1][CQ:json,data={\"x\":1}][CQ:xml,data=<x/>][CQ:markdown,content=hello][CQ:mface,emoji_id=e1][CQ:poke]"
	got := CQToSegments(cq)
	want := []string{"forward", "json", "xml", "markdown", "mface", "poke"}
	if len(got) != len(want) {
		t.Fatalf("segments=%+v", got)
	}
	for i, typ := range want {
		if got[i]["type"] != typ {
			t.Fatalf("segment %d=%+v want %s", i, got[i], typ)
		}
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
