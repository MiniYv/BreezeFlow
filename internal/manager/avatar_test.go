package manager

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"obrt/internal/netsec"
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

func TestMaterializeAvatarBlocksSSRFAndSensitivePaths(t *testing.T) {
	pngRaw, err := base64.StdEncoding.DecodeString(testAvatarPNG(t))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngRaw)
	}))
	defer srv.Close()

	// Default policy must block loopback/private SSRF targets.
	if _, cleanup, err := materializeAvatar(context.Background(), t.TempDir(), srv.URL+"/avatar.png"); err == nil {
		cleanup()
		t.Fatal("loopback HTTP avatar URL must be blocked by SSRF policy")
	}
	if _, cleanup, err := materializeAvatar(context.Background(), t.TempDir(), "http://169.254.169.254/avatar.png"); err == nil {
		cleanup()
		t.Fatal("metadata HTTP avatar URL must be blocked")
	}

	// UNC, remote file://, and sensitive paths must be blocked even if valid PNG bytes exist.
	sensDir := t.TempDir()
	sensFile := filepath.Join(sensDir, "config.json")
	if err := os.WriteFile(sensFile, pngRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		`\\10.0.0.1\share\avatar.png`,
		"file://evil/share/avatar.png",
		sensFile,
	} {
		if _, cleanup, err := materializeAvatar(context.Background(), t.TempDir(), bad); err == nil {
			cleanup()
			t.Errorf("dangerous avatar source %q must be rejected", bad)
		}
	}

	// Explicit AllowPrivate policy succeeds against test server and cleans up temp file.
	path, cleanup, err := materializeAvatarWithPolicy(
		context.Background(),
		t.TempDir(),
		srv.URL+"/avatar",
		netsec.URLPolicy{AllowPrivate: true},
	)
	if err != nil {
		t.Fatalf("allowed remote avatar failed: %v", err)
	}
	if filepath.Ext(path) != ".png" {
		cleanup()
		t.Fatalf("expected .png ext, got %q", path)
	}
	cleanup()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("avatar cleanup failed to remove %q", path)
	}
}
