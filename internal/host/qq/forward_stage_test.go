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
		mention(2, "123", "u_original", "@name"),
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

func TestAtAllEchoKeyIgnoresTarget(t *testing.T) {
	sent := nativeElementKey([]map[string]any{
		{"textElement": map[string]any{"content": "@全体成员", "atType": 1, "atUid": "all", "atNtUid": "all"}},
	})
	if want := "A:[1]\x00"; sent != want {
		t.Fatalf("@all key=%q want=%q", sent, want)
	}
	echo := stagedMessage{Elements: []stagedElement{{Text: &stagedText{Content: "@全体成员", AtType: 1, AtUID: "0", AtNTUID: "0"}}}}
	if got := stagedMessageKey(echo); got != sent {
		t.Fatalf("echo key=%q want=%q", got, sent)
	}
	one := nativeElementKey([]map[string]any{
		{"textElement": map[string]any{"content": "@x", "atType": 2, "atUid": "123", "atNtUid": "u_x"}},
	})
	if one == sent {
		t.Fatal("@one collides with @all")
	}
}

func TestReplyAndMediaEchoKey(t *testing.T) {
	elems := []map[string]any{
		{"replyElement": map[string]any{"sourceMsgIdInRecords": "src-1", "replayMsgId": "0", "sourceMsgText": "original"}},
		{"picElement": map[string]any{"md5HexStr": "abc123", "fileName": "abc123.png"}},
	}
	key := nativeElementKey(elems)
	if key == "" {
		t.Fatal("reply+media key missing")
	}
	if want := "P:src-1\x00I:abc123\x00"; key != want {
		t.Fatalf("key=%q want=%q", key, want)
	}
	if !containsMedia(elems) {
		t.Fatal("reply+pic not treated as media")
	}
	if isStickerElems(elems) {
		t.Fatal("reply+pic misdetected as sticker")
	}
	// QQ rewrites quoted text/replay id on echo; only the source id is stable.
	echo := stagedMessage{Elements: []stagedElement{
		{Reply: &struct {
			SourceMsgID string `json:"sourceMsgIdInRecords"`
		}{SourceMsgID: "src-1"}},
		{Pic: &struct {
			MD5      string `json:"md5HexStr"`
			FileName string `json:"fileName"`
		}{MD5: "abc123", FileName: "abc123.png"}},
	}}
	if got := stagedMessageKey(echo); got != key {
		t.Fatalf("echo key=%q want=%q", got, key)
	}
}

func TestMarketFaceAndCustomFaceEchoKey(t *testing.T) {
	market := nativeElementKey([]map[string]any{{"marketFaceElement": map[string]any{"emojiId": "ABC"}}})
	if market != "MF:abc\x00" {
		t.Fatalf("market face key=%q", market)
	}
	if got := nativeElementKey([]map[string]any{{"marketFaceElement": map[string]any{}}}); got != "" {
		t.Fatalf("market face without emoji id key=%q", got)
	}
	// 00..0f as base64 is how Go-encoded []byte JSON arrives; byte arrays also
	// appear in raw QQ records. Both must normalize to the same hex identity.
	bytes := make([]any, 16)
	for i := range bytes {
		bytes[i] = i
	}
	fromArray := nativeElementKey([]map[string]any{{"customFaceElement": map[string]any{"md5": bytes}}})
	fromBase64 := nativeElementKey([]map[string]any{{"customFaceElement": map[string]any{"md5": "AAECAwQFBgcICQoLDA0ODw=="}}})
	fromHex := nativeElementKey([]map[string]any{{"customFaceElement": map[string]any{"md5": "000102030405060708090A0B0C0D0E0F"}}})
	want := "CF:000102030405060708090a0b0c0d0e0f\x00"
	if fromArray != want || fromBase64 != want || fromHex != want {
		t.Fatalf("custom face keys array=%q base64=%q hex=%q want=%q", fromArray, fromBase64, fromHex, want)
	}
	// custom face + media must stay identifiable so the media path can send it.
	media := nativeElementKey([]map[string]any{
		{"customFaceElement": map[string]any{"md5": "AAECAwQFBgcICQoLDA0ODw==", "filePath": "/tmp/a.png"}},
		{"picElement": map[string]any{"md5HexStr": "abc123", "fileName": "abc123.png"}},
	})
	if media == "" {
		t.Fatal("customface+media key missing")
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
