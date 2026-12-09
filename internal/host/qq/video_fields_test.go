package qq

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestVideoFields(t *testing.T) {
	thumb := map[string]any{"clip_0.png": "thumbnail-path"}
	meta := &VideoMeta{DurationMS: 8033, Width: 720, Height: 1314}
	got := videoFields("clip.mp4", "video-path", "hash", 752263, meta, thumb, 24163, "thumb-hash", 480, 876)
	want := map[string]any{
		"fileName": "clip.mp4", "filePath": "video-path", "videoMd5": "hash", "md5HexStr": "hash",
		"fileSize": "752263", "fileTime": int64(8), "duration": int64(8033),
		"picWidth": int64(720), "picHeight": int64(1314), "thumbPath": thumb,
		"thumbSize": 24163, "thumbMd5": "thumb-hash", "thumbWidth": int64(480), "thumbHeight": int64(876),
		"fileFormat": 0, "transStatus": 0, "progress": 0, "fileUuid": "", "fileSubId": "",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("incomplete shared video fields: %#v", got)
	}
	if _, err := json.Marshal(got); err != nil {
		t.Fatalf("video fields must cross the shared JSON transport: %v", err)
	}
}
