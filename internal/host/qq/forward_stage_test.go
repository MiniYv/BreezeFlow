package qq

import (
	"encoding/json"
	"testing"
)

func TestNativeElementKeyPreservesTextAndFaceOrder(t *testing.T) {
	got := nativeElementKey([]map[string]any{
		{"textElement": map[string]any{"content": "hello"}},
		{"faceElement": map[string]any{"faceIndex": 277}},
	})
	if want := "T:hello\x00F:277\x00"; got != want {
		t.Fatalf("key=%q want=%q", got, want)
	}
}

func TestStagedMessageKeyMatchesMediaEcho(t *testing.T) {
	raw := `{"elements":[{"picElement":{"md5HexStr":"image-hash","fileName":"image-hash.png"}},{"pttElement":{"md5HexStr":"voice-hash","fileName":"voice-hash.slk"}},{"videoElement":{"videoMd5":"video-hash","fileName":"video-hash.mp4"}},{"fileElement":{"fileMd5":"file-hash","fileName":"payload.bin"}}]}`
	var msg stagedMessage
	if err := json.Unmarshal([]byte(raw), &msg); err != nil {
		t.Fatal(err)
	}
	want := "I:image-hash\x00R:voice-hash\x00V:video-hash\x00L:file-hash:payload.bin\x00"
	if got := stagedMessageKey(msg); got != want {
		t.Fatalf("key=%q want=%q", got, want)
	}
}

func TestNativeElementKeyRejectsMissingMediaIdentity(t *testing.T) {
	if got := nativeElementKey([]map[string]any{{"picElement": map[string]any{}}}); got != "" {
		t.Fatalf("missing media identity key=%q", got)
	}
}

func TestNativeElementKeySupportsMedia(t *testing.T) {
	got := nativeElementKey([]map[string]any{
		{"picElement": map[string]any{"md5HexStr": "image-hash", "fileName": "image-hash.png"}},
		{"pttElement": map[string]any{"md5HexStr": "voice-hash", "fileName": "voice-hash.slk"}},
		{"videoElement": map[string]any{"videoMd5": "video-hash", "fileName": "video-hash.mp4"}},
		{"fileElement": map[string]any{"fileMd5": "file-hash", "fileName": "payload.bin"}},
	})
	want := "I:image-hash\x00R:voice-hash\x00V:video-hash\x00L:file-hash:payload.bin\x00"
	if got != want {
		t.Fatalf("key=%q want=%q", got, want)
	}
}

func TestStagedMessageKeyMatchesQQRawShape(t *testing.T) {
	msg := stagedMessage{}
	msg.Elements = []stagedElement{
		{Text: &stagedText{Content: "hello"}},
		{Face: &struct {
			Index int64 `json:"faceIndex"`
		}{Index: 277}},
	}
	if got, want := stagedMessageKey(msg), "T:hello\x00F:277\x00"; got != want {
		t.Fatalf("key=%q want=%q", got, want)
	}
}

func TestForwardMentionIdentityPreservesTargetAndType(t *testing.T) {
	mention := func(atType int, uin, uid, content string) map[string]any {
		return map[string]any{"textElement": map[string]any{"content": content, "atType": atType, "atUid": uin, "atNtUid": uid}}
	}
	original := mention(1, "123", "u_original", "@name")
	want := nativeElementKey([]map[string]any{original})
	if want == "" {
		t.Fatal("mention identity missing")
	}
	for _, changed := range []map[string]any{
		mention(0, "", "", "@name"),
		mention(1, "456", "u_other", "@name"),
		mention(2, "all", "all", "@name"),
	} {
		if got := nativeElementKey([]map[string]any{changed}); got == want {
			t.Fatal("mention target or type change accepted")
		}
	}
	encoded, err := json.Marshal(map[string]any{"elements": []any{original}})
	if err != nil {
		t.Fatal(err)
	}
	var row stagedMessage
	if err := json.Unmarshal(encoded, &row); err != nil {
		t.Fatal(err)
	}
	if got := stagedMessageKey(row); got != want {
		t.Fatalf("mention echo key=%q want=%q", got, want)
	}
}

func TestAtEchoKeyIgnoresRewrittenContent(t *testing.T) {
	sent := nativeElementKey([]map[string]any{
		{"textElement": map[string]any{"content": "@1000000003", "atType": 2, "atUid": "1000000003", "atNtUid": "u_11111111111111111111111"}},
		{"textElement": map[string]any{"content": " echo-at-test 154554"}},
	})
	if sent == "" {
		t.Fatal("sent key missing")
	}
	echo := stagedMessage{}
	echo.Elements = []stagedElement{
		{Text: &stagedText{Content: "@Cimiro", AtType: 2, AtUID: "1000000003", AtNTUID: "u_11111111111111111111111"}},
		{Text: &stagedText{Content: " echo-at-test 154554"}},
	}
	if got := stagedMessageKey(echo); got != sent {
		t.Fatalf("echo key=%q want=%q", got, sent)
	}
	// Pure text must still rely on content.
	plain := nativeElementKey([]map[string]any{{"textElement": map[string]any{"content": " echo-at-test 154554"}}})
	if plain != "T: echo-at-test 154554\x00" {
		t.Fatalf("plain key=%q", plain)
	}
	if plain == sent {
		t.Fatal("plain text key collides with at key")
	}
}

func TestValidateCustomForwardNodes(t *testing.T) {
	const self = int64(10001)
	node := func(types ...string) CustomForwardNode {
		n := CustomForwardNode{UserID: self}
		for _, kind := range types {
			n.Content = append(n.Content, OutElement{Type: kind})
		}
		return n
	}
	for _, nodes := range [][]CustomForwardNode{
		{node("text", "face", "image")},
		{node("text"), node("image"), node("video"), node("file")},
		{node("record")},
	} {
		if err := validateCustomForwardNodes(nodes, self); err != nil {
			t.Fatalf("supported card rejected: %v", err)
		}
	}
	for _, nodes := range [][]CustomForwardNode{
		nil,
		{node()},
		{node("text", "file")},
		{node("image", "video")},
		{node("text", "record")},
		{node("reply")},
		{node("text"), {UserID: self + 1, Content: []OutElement{{Type: "text"}}}},
	} {
		if err := validateCustomForwardNodes(nodes, self); err == nil {
			t.Fatalf("invalid card accepted: %+v", nodes)
		}
	}
}

func TestNativeForwardCardRejectsPreview(t *testing.T) {
	row := stagedMessage{MsgID: "m", MsgType: 11}
	row.Elements = []stagedElement{{Ark: &struct {
		BytesData string `json:"bytesData"`
	}{BytesData: `{"app":"com.tencent.multimsg","meta":{"detail":{"resid":""}}}`}}}
	if _, ok := nativeForwardCard(row); ok {
		t.Fatal("preview card without resid must not pass")
	}
}
