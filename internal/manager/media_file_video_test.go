package manager

// media_file_video_test.go pins the fix for file and video segments whose
// payload is not on disk when the event is emitted. Such a segment must carry a
// stable cache key so get_file_url can resolve it after the download lands.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestMediaFactsStableKeyForFileAndVideo(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		id   string
	}{
		{"file", `{"elementType":6,"fileElement":{"fileName":"doc.pdf","fileUuid":"uuid-1"}}`, "uuid-1"},
		{"video", `{"elementType":5,"videoElement":{"fileName":"a.mp4","fileSize":"100","filePath":"/tmp/no.mp4"},"elementId":"elem-9"}`, "elem-9"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var el ntElement
			if err := json.Unmarshal([]byte(c.raw), &el); err != nil {
				t.Fatal(err)
			}
			md5, _, _, _, _ := mediaFacts(el)
			want := stableKey(c.id)
			if md5 != want {
				t.Fatalf("key=%q want=%q", md5, want)
			}
			if KeyFor(md5, "") != md5 {
				t.Fatal("KeyFor must keep a stable key as-is")
			}
		})
	}
}

func TestResolverServesStableFileKey(t *testing.T) {
	dir := t.TempDir()
	cache := newMediaCache(dir)
	src := filepath.Join(dir, "src.pdf")
	if err := os.WriteFile(src, []byte("pdf"), 0o644); err != nil {
		t.Fatal(err)
	}
	key := stableKey("uuid-1")
	cache.Adopt(key, src, "doc.pdf")

	resolve := newMediaURLResolver(cache)
	for _, ref := range []string{key, mediaKeyPrefix + key} {
		url, ok := resolve(ref)
		if !ok {
			t.Fatalf("ref %q unresolved", ref)
		}
		if want := MediaURL(key); url != want {
			t.Fatalf("url=%q want=%q", url, want)
		}
	}
}
