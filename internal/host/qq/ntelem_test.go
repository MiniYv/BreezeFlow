package qq

// ntelem_test.go checks the NT element builders against the field contract;
// no QQ process is involved.

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"obrt/internal/netsec"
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
	if txt["atType"] != atTypeAll || txt["atUid"] != "all" {
		t.Fatalf("at all: %+v", txt)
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

func TestBuildRejectsUnknown(t *testing.T) {
	s := newBuilderService()
	if _, err := s.BuildElements([]OutElement{{Type: "music"}}, nil); err == nil {
		t.Fatal("unknown segment must fail, not skip")
	}
}

func TestSniffExt(t *testing.T) {
	cases := []struct {
		name string
		data []byte
		want string
	}{
		{"png", []byte("\x89PNG\r\n"), ".png"},
		{"jpeg", []byte("\xff\xd8\xff"), ".jpg"},
		{"gif87", []byte("GIF87a..."), ".gif"},
		{"gif89", []byte("GIF89a..."), ".gif"},
		{"webp", []byte("RIFF\x10\x00\x00\x00WEBP"), ".webp"},
		{"bmp", []byte("BM\x00\x00"), ".bmp"},
		{"unknown", []byte("hello world"), ".bin"},
	}
	for _, tc := range cases {
		if got := sniffExt(tc.data); got != tc.want {
			t.Errorf("%s: got %q want %q", tc.name, got, tc.want)
		}
	}
}

func makeTestPNGBytes(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.White)
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func setupTempPaths(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	origTemp := TempDir
	origReady := pathsReady
	TempDir = filepath.Join(dir, "tmp")
	pathsReady = true
	if err := os.MkdirAll(TempDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		TempDir = origTemp
		pathsReady = origReady
	})
	return TempDir
}

func TestResolveFileSSRFAndLocalSandbox(t *testing.T) {
	setupTempPaths(t)
	s := newBuilderService()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(makeTestPNGBytes(t))
	}))
	defer srv.Close()

	// Default policy must block loopback/private SSRF targets.
	for _, bad := range []string{
		srv.URL + "/a.png",
		"http://169.254.169.254/latest/meta-data/",
		"http://0177.0.0.1/a.png",
		"http://localhost/a.png",
		"http://[::1]/a.png",
	} {
		if p, cleanup, err := s.resolveFile(bad); err == nil {
			cleanup()
			t.Errorf("expected SSRF URL %q to be rejected, got %q", bad, p)
		}
	}

	// UNC, remote file://, and sensitive files must be rejected.
	sensDir := t.TempDir()
	sensFile := filepath.Join(sensDir, "config.json")
	if err := os.WriteFile(sensFile, []byte(`{"secret":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		`\\10.0.0.1\share\a.png`,
		`//10.0.0.1/share/a.png`,
		`\\.\PhysicalDrive0`,
		"file://evil/share/a.png",
		sensFile,
	} {
		if p, cleanup, err := s.resolveFile(bad); err == nil {
			cleanup()
			t.Errorf("expected dangerous local path %q to be rejected, got %q", bad, p)
		}
	}

	// Valid local file via file:// URI must succeed and cleanup must preserve caller file.
	goodFile := filepath.Join(sensDir, "pic.png")
	if err := os.WriteFile(goodFile, makeTestPNGBytes(t), 0o600); err != nil {
		t.Fatal(err)
	}
	uriPath := filepath.ToSlash(goodFile)
	if !strings.HasPrefix(uriPath, "/") {
		uriPath = "/" + uriPath
	}
	fileURI := (&url.URL{Scheme: "file", Path: uriPath}).String()
	got, cleanup, err := s.resolveFile(fileURI)
	if err != nil {
		t.Fatalf("valid file URI %q failed: %v", fileURI, err)
	}
	cleanup()
	if _, statErr := os.Stat(got); statErr != nil {
		t.Fatalf("cleanup must not delete caller-owned local file: %v", statErr)
	}
}

func TestResolveFileDownloadAndTempCleanup(t *testing.T) {
	tmpDir := setupTempPaths(t)
	s := newBuilderService()
	pngData := makeTestPNGBytes(t)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngData)
	}))
	defer srv.Close()

	// Remote download with test policy allowing loopback.
	path, cleanup, err := s.resolveFileWithPolicy(
		context.Background(),
		srv.URL+"/avatar",
		netsec.URLPolicy{AllowPrivate: true},
		netsec.LocalFilePolicy{AllowLocalFileAccess: true},
	)
	if err != nil {
		t.Fatalf("download failed: %v", err)
	}
	if filepath.Ext(path) != ".png" {
		t.Fatalf("expected sniffed .png extension, got %q", path)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("downloaded temp file missing: %v", err)
	}
	cleanup()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("cleanup did not remove downloaded temp file %q", path)
	}

	// Base64 temp file cleanup.
	b64Path, b64Cleanup, err := s.resolveFile("base64://" + base64.StdEncoding.EncodeToString(pngData))
	if err != nil {
		t.Fatalf("base64 resolve failed: %v", err)
	}
	if filepath.Ext(b64Path) != ".png" {
		t.Fatalf("expected .png extension for base64, got %q", b64Path)
	}
	b64Cleanup()
	if _, err := os.Stat(b64Path); !os.IsNotExist(err) {
		t.Fatalf("cleanup did not remove base64 temp file %q", b64Path)
	}

	// CleanTempDir removes stale files and preserves fresh ones.
	stale := filepath.Join(tmpDir, "stale.bin")
	fresh := filepath.Join(tmpDir, "fresh.bin")
	if err := os.WriteFile(stale, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fresh, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(stale, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	removed, err := CleanTempDir(time.Hour)
	if err != nil {
		t.Fatalf("CleanTempDir failed: %v", err)
	}
	if removed != 1 {
		t.Fatalf("removed=%d want 1", removed)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatal("stale file was not removed")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatal("fresh file should be preserved")
	}
}
