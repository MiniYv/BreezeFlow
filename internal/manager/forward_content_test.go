package manager

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestForwardNodeContentProjectsMediaAndOtherSegments(t *testing.T) {
	dir := t.TempDir()
	paths := map[string]string{
		"image": filepath.Join(dir, "image.jpg"),
		"voice": filepath.Join(dir, "voice.silk"),
		"video": filepath.Join(dir, "video.mp4"),
		"file":  filepath.Join(dir, "document.pdf"),
	}
	for _, path := range paths {
		if err := os.WriteFile(path, []byte("media"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	msg := map[string]any{"elements": []any{
		map[string]any{"textElement": map[string]any{"content": "hello"}},
		map[string]any{"faceElement": map[string]any{"faceIndex": float64(277), "faceText": "face"}},
		map[string]any{"picElement": map[string]any{"fileName": "image.jpg", "fileSize": "5", "picWidth": float64(10), "picHeight": float64(20), "sourcePath": paths["image"], "md5HexStr": "image-md5"}},
		map[string]any{"pttElement": map[string]any{"duration": float64(3), "filePath": paths["voice"], "md5HexStr": "voice-md5"}},
		map[string]any{"videoElement": map[string]any{"fileName": "video.mp4", "fileSize": "5", "fileTime": float64(4), "filePath": paths["video"]}},
		map[string]any{"fileElement": map[string]any{"fileName": "document.pdf", "fileSize": "5", "fileUuid": "file-id", "filePath": paths["file"]}},
		map[string]any{"arkElement": map[string]any{"bytesData": `{"app":"com.tencent.multimsg","meta":{"detail":{"resid":"ark-resid"}}}`}},
		map[string]any{"multiForwardMsgElement": map[string]any{"resId": "native-resid"}},
	}}

	got := forwardNodeContent(msg)
	wantTypes := []string{"text", "face", "image", "record", "video", "file", "forward", "forward"}
	if len(got) != len(wantTypes) {
		t.Fatalf("segment count=%d, want %d: %#v", len(got), len(wantTypes), got)
	}
	segments := make([]map[string]any, len(got))
	for i, raw := range got {
		segment, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("segment %d has type %T", i, raw)
		}
		segments[i] = segment
		if segment["type"] != wantTypes[i] {
			t.Fatalf("segment %d type=%v, want %s", i, segment["type"], wantTypes[i])
		}
	}
	for i, pathKey := range map[int]string{2: "image", 3: "voice", 4: "video", 5: "file"} {
		data, ok := segments[i]["data"].(map[string]any)
		if !ok || data["file"] != paths[pathKey] {
			t.Fatalf("segment %d media reference=%#v, want %q", i, segments[i]["data"], paths[pathKey])
		}
	}
	if data := segments[6]["data"].(map[string]any); data["id"] != "ark-resid" {
		t.Fatalf("Ark forward reference=%#v", data)
	}
	if data := segments[7]["data"].(map[string]any); data["id"] != "native-resid" {
		t.Fatalf("native forward reference=%#v", data)
	}
}

func TestForwardNodeContentSkipsMalformedAndUnknownElements(t *testing.T) {
	got := forwardNodeContent(map[string]any{"elements": []any{
		"not-an-element",
		map[string]any{"unknownElement": map[string]any{"value": "ignored"}},
		map[string]any{"arkElement": map[string]any{"bytesData": "not-json"}},
		map[string]any{"textElement": map[string]any{"content": "kept"}},
	}})
	want := []any{map[string]any{"type": "text", "data": map[string]any{"text": "kept"}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("segments=%#v, want %#v", got, want)
	}
}
