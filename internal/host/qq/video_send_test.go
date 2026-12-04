package qq

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func pngThumb(w, h int) ([]byte, error) {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for x := 0; x < w; x++ {
		for y := 0; y < h; y++ {
			img.Set(x, y, color.RGBA{R: 200, G: 40, B: 40, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// A video send only succeeds when the first-frame thumbnail sits in QQ's own
// Video/<month>/Thumb/<videoMd5>_0.png layout; QQ's uploader ignores any other
// location and answers "rich media transfer failed". This pins the layout.
func TestVideoThumbUsesQQLayout(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	videoPath := filepath.Join(dir, "Video", "2026-12", "Ori", "abc123.mp4")
	thumb, err := pngThumb(8, 6)
	if err != nil {
		t.Fatalf("thumb: %v", err)
	}
	thumbSrc := filepath.Join(dir, "src.thumb.png")
	if err := os.WriteFile(thumbSrc, thumb, 0o644); err != nil {
		t.Fatalf("write thumb: %v", err)
	}

	entry, size, md5, w, h := videoThumb(videoPath, "abc123", thumbSrc)

	if len(entry) != 1 {
		t.Fatalf("expected one thumb entry, got %d", len(entry))
	}
	for name, raw := range entry {
		p := raw.(string)
		slash := filepath.ToSlash(p)
		if !strings.Contains(slash, "/Video/2026-12/Thumb/") {
			t.Fatalf("thumb must live under Video/<month>/Thumb, got %s", slash)
		}
		if name != "abc123_0.png" || !strings.HasSuffix(p, "abc123_0.png") {
			t.Fatalf("thumb name must be <videoMd5>_0.png, got %s", name)
		}
		if _, statErr := os.Stat(p); statErr != nil {
			t.Fatalf("thumb file not written: %v", statErr)
		}
	}
	if size == 0 || md5 == "" {
		t.Fatalf("thumb facts must be reported: size=%d md5=%q", size, md5)
	}
	if w != 8 || h != 6 {
		t.Fatalf("thumb dimensions wrong: %dx%d", w, h)
	}
}

func TestVideoThumbMissingSourceIsEmpty(t *testing.T) {
	t.Parallel()
	entry, size, md5, _, _ := videoThumb(filepath.Join(t.TempDir(), "a.mp4"), "x", "")
	if len(entry) != 0 || size != 0 || md5 != "" {
		t.Fatalf("a missing thumbnail must stay empty: %v %d %q", entry, size, md5)
	}
}