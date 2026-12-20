package qq

// ntelem_test.go checks the NT element builders against the field contract;
// no QQ process is involved.

import (
	"bytes"
	"image"
	"os"
	"path/filepath"
	"testing"
)

func newBuilderService() *Service {
	return NewService(nil)
}

func TestBuildTextAndFace(t *testing.T) {
	s := newBuilderService()
	elems, err := s.BuildElements([]OutElement{
		{Type: "text", Text: "hi"},
		{Type: "face", FaceID: 100},
		{Type: "face", FaceID: 300},
	}, nil)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if len(elems) != 3 {
		t.Fatalf("count: %d", len(elems))
	}
	txt := elems[0]["textElement"].(map[string]any)
	if txt["content"] != "hi" || txt["atType"] != 0 {
		t.Fatalf("text: %+v", txt)
	}
	if elems[1]["elementType"] != ntFace {
		t.Fatalf("face type: %+v", elems[1])
	}
	f2 := elems[2]["faceElement"].(map[string]any)
	if f2["faceType"] != 2 {
		t.Fatalf("face >= 222 must use type 2: %+v", f2)
	}
}

func TestBuildAtAll(t *testing.T) {
	s := newBuilderService()
	elems, err := s.BuildElements([]OutElement{{Type: "at", UIN: 0}}, nil)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	txt := elems[0]["textElement"].(map[string]any)
	if txt["atType"] != 1 || txt["atUid"] != "all" || txt["atNtUid"] != "all" {
		t.Fatalf("at all: %+v", txt)
	}
	if txt["content"] != "@全体成员" {
		t.Fatalf("at all content: %+v", txt)
	}
}

func TestAtTypeConstants(t *testing.T) {
	// Pin QQ's native enum values so a future swap of the two constants fails.
	if atTypeAll != 1 || atTypeOne != 2 {
		t.Fatalf("atType constants wrong: all=%d one=%d", atTypeAll, atTypeOne)
	}
}

func TestBuildAtOne(t *testing.T) {
	s := &Service{uidCache: map[string]string{"10001": "u_test_peer"}}
	elems, err := s.BuildElements([]OutElement{{Type: "at", UIN: 10001, Name: "Alice"}}, nil)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	txt := elems[0]["textElement"].(map[string]any)
	// A single-person mention must use atType 2 (One) with the numeric uin in
	// atUid and the uid in atNtUid; atType 1 (All) turned it into an @everyone.
	if txt["atType"] != 2 || txt["atUid"] != "10001" || txt["atNtUid"] != "u_test_peer" {
		t.Fatalf("at one: %+v", txt)
	}
	if txt["content"] != "@Alice" {
		t.Fatalf("at one content: %+v", txt)
	}
}

func TestBuildAtOneFallsBackToUin(t *testing.T) {
	s := &Service{uidCache: map[string]string{"10002": "u_other"}}
	elems, err := s.BuildElements([]OutElement{{Type: "at", UIN: 10002}}, nil)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	txt := elems[0]["textElement"].(map[string]any)
	if txt["content"] != "@10002" {
		t.Fatalf("fallback content must be the uin: %+v", txt)
	}
	if txt["atType"] != 2 {
		t.Fatalf("fallback atType: %+v", txt)
	}
}

func TestBuildReply(t *testing.T) {
	s := newBuilderService()
	res := func(seq int64) (ReplyRef, bool) {
		return ReplyRef{MsgID: "7711187471225306807",
			SenderUin: "10002", SenderUID: "u_test_peer",
			Text: "hello", Time: 1795400000}, true
	}
	elems, err := s.BuildElements([]OutElement{{Type: "reply", ReplySeq: 14439}}, res)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if elems[0]["elementType"] != ntReply {
		t.Fatalf("reply elementType must be 7: %+v", elems[0]["elementType"])
	}
	r := elems[0]["replyElement"].(map[string]any)
	if r["sourceMsgIdInRecords"] != "7711187471225306807" {
		t.Fatalf("reply id: %+v", r)
	}
	if r["senderUid"] != "10002" || r["senderUidStr"] != "u_test_peer" {
		t.Fatalf("reply sender fields: %+v", r)
	}
	if r["sourceMsgText"] != "hello" {
		t.Fatalf("reply text: %+v", r)
	}
}

func TestBuildRejectsForwardAsDirectElement(t *testing.T) {
	s := newBuilderService()
	if _, err := s.BuildElements([]OutElement{{Type: "forward", File: "src-msg-id"}}, nil); err == nil {
		t.Fatal("forward must use the QQ multiForwardMsg path, not direct sendMsg elements")
	}
}

func TestBuildRejectsUnknown(t *testing.T) {
	s := newBuilderService()
	if _, err := s.BuildElements([]OutElement{{Type: "music"}}, nil); err == nil {
		t.Fatal("unknown segment must fail, not skip")
	}
}

func TestSniffExt(t *testing.T) {
	if got := sniffExt([]byte("\x89PNG\r\n")); got != ".png" {
		t.Fatalf("png: %q", got)
	}
	if got := sniffExt([]byte("\xff\xd8\xff")); got != ".jpg" {
		t.Fatalf("jpeg: %q", got)
	}
}

// TestWebPDecodeConfig guards the webp decoder registration: a real sticker
// pack ships WebP (VP8X with alpha), which used to fail "image: unknown format".
func TestWebPDecodeConfig(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "sample.webp"))
	if err != nil {
		t.Fatalf("read sample.webp: %v", err)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("webp DecodeConfig: %v", err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		t.Fatalf("webp dimensions = %dx%d, want positive", cfg.Width, cfg.Height)
	}
}
