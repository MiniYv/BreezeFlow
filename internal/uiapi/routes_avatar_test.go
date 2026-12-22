package uiapi

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAvatarTTLMatchesFiveMinutes(t *testing.T) {
	if avatarTTL != 5*time.Minute {
		t.Fatalf("avatarTTL = %v, want 5m", avatarTTL)
	}
}

func TestAvatarHandlerForcesBrowserRevalidation(t *testing.T) {
	dir := t.TempDir()
	cache := filepath.Join(dir, "avatar", "100001.png")
	if err := os.MkdirAll(filepath.Dir(cache), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cache, []byte("png-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := &Server{dataDir: dir}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/qq/avatar/{uin}", s.handleAvatar)
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/qq/avatar/100001", nil)
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rr.Code, rr.Body.String())
	}
	cc := rr.Header().Get("Cache-Control")
	if !strings.Contains(cc, "no-store") || !strings.Contains(cc, "max-age=0") {
		t.Fatalf("Cache-Control = %q, want no-store/max-age=0", cc)
	}
	if rr.Body.String() != "png-bytes" {
		t.Fatalf("body = %q", rr.Body.String())
	}
}
