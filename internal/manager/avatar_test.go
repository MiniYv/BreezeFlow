package manager

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func testAvatarPNG(t *testing.T) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.White)
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(b.Bytes())
}

func TestMaterializeAvatarAcceptsPNGAndDataURI(t *testing.T) {
	root := t.TempDir()
	encoded := testAvatarPNG(t)
	for name, source := range map[string]string{
		"base64": "base64://" + encoded,
		"data":   "data:image/png;base64," + encoded,
	} {
		t.Run(name, func(t *testing.T) {
			path, cleanup, err := materializeAvatar(context.Background(), root, source)
			if err != nil {
				t.Fatal(err)
			}
			defer cleanup()
			if filepath.Ext(path) != ".png" {
				t.Fatalf("path=%q", path)
			}
			if _, err := os.Stat(path); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestMaterializeAvatarRejectsInvalidImages(t *testing.T) {
	if _, _, err := materializeAvatar(context.Background(), t.TempDir(), base64.StdEncoding.EncodeToString([]byte("not an image"))); err == nil {
		t.Fatal("invalid image accepted")
	}
	if _, _, err := materializeAvatar(context.Background(), t.TempDir(), ""); err == nil {
		t.Fatal("empty source accepted")
	}
}
