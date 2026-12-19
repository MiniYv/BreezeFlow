package manager

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestMediaHandlerCancelsImmediatelyOnContextDone(t *testing.T) {
	t.Parallel()

	cache := newMediaCache(t.TempDir())
	h := newMediaHandler(cache, 30*time.Second, 50*time.Millisecond)

	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodGet, "/media/missingkey123", nil).WithContext(ctx)
	rec := httptest.NewRecorder()

	done := make(chan struct{})
	go func() {
		defer close(done)
		h.ServeHTTP(rec, req)
	}()

	time.Sleep(60 * time.Millisecond)
	start := time.Now()
	cancel()

	select {
	case <-done:
		if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
			t.Fatalf("handler took too long after cancel: %v", elapsed)
		}
	case <-time.After(1 * time.Second):
		t.Fatal("media handler remained blocked after r.Context() cancellation")
	}
}

func TestMediaHandlerWaitsAndServesDelayedKey(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	cache := newMediaCache(dir)
	src := filepath.Join(dir, "sample.png")
	pngHead := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00}
	if err := os.WriteFile(src, pngHead, 0o600); err != nil {
		t.Fatal(err)
	}

	key := "delayedpngkey"
	go func() {
		time.Sleep(60 * time.Millisecond)
		cache.Adopt(key, src, "photo.png")
	}()

	h := newMediaHandler(cache, 2*time.Second, 20*time.Millisecond)
	req := httptest.NewRequest(http.MethodGet, "/media/"+key, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d want 200", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "image/png" {
		t.Fatalf("Content-Type=%q want image/png", got)
	}
	if !strings.HasPrefix(rec.Header().Get("Content-Disposition"), "inline; filename=") {
		t.Fatalf("Content-Disposition=%q want inline", rec.Header().Get("Content-Disposition"))
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing nosniff header")
	}
	if rec.Header().Get("Content-Security-Policy") != "default-src 'none'; sandbox" {
		t.Fatalf("missing CSP sandbox header: %q", rec.Header().Get("Content-Security-Policy"))
	}
}

func TestMediaHandlerDowngradesSVGHTMLXMLAndPolyglot(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	cache := newMediaCache(dir)
	h := newMediaHandler(cache, 200*time.Millisecond, 20*time.Millisecond)

	cases := []struct {
		key     string
		name    string
		content []byte
	}{
		{"svgkey", "xss.svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)},
		{"htmlkey", "xss.html", []byte(`<!DOCTYPE html><html><script>alert(1)</script></html>`)},
		{"xmlkey", "data.xml", []byte(`<?xml version="1.0"?><root/>`)},
		{"polykey", "disguised.png", []byte(`<svg onload="alert(1)"/>`)},
	}

	for _, tc := range cases {
		src := filepath.Join(dir, tc.name)
		if err := os.WriteFile(src, tc.content, 0o600); err != nil {
			t.Fatal(err)
		}
		cache.Adopt(tc.key, src, tc.name)

		req := httptest.NewRequest(http.MethodGet, "/media/"+tc.key, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status=%d want 200", tc.key, rec.Code)
		}
		if got := rec.Header().Get("Content-Type"); got != "application/octet-stream" {
			t.Errorf("%s: Content-Type=%q want application/octet-stream", tc.key, got)
		}
		if !strings.HasPrefix(rec.Header().Get("Content-Disposition"), "attachment; filename=") {
			t.Errorf("%s: Content-Disposition=%q want attachment", tc.key, rec.Header().Get("Content-Disposition"))
		}
		if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: missing nosniff", tc.key)
		}
		if rec.Header().Get("Content-Security-Policy") != "default-src 'none'; sandbox" {
			t.Errorf("%s: missing CSP sandbox", tc.key)
		}
	}
}

func TestMediaHandlerMethodAndInvalidKey(t *testing.T) {
	t.Parallel()

	cache := newMediaCache(t.TempDir())
	h := newMediaHandler(cache, 5*time.Second, 20*time.Millisecond)

	// POST -> 405 with Allow: GET, HEAD.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/media/abc", nil))
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "GET, HEAD" {
		t.Fatalf("POST got status=%d Allow=%q", rec.Code, rec.Header().Get("Allow"))
	}

	// Empty/traversal/nested keys must return 404 immediately without waiting 5s.
	for _, target := range []string{"/media/", "/media/a/b", "/media/foo..bar", "/media/foo%5cbar"} {
		start := time.Now()
		r := httptest.NewRecorder()
		h.ServeHTTP(r, httptest.NewRequest(http.MethodGet, target, nil))
		if r.Code != http.StatusNotFound {
			t.Errorf("%s: status=%d want 404", target, r.Code)
		}
		if time.Since(start) > 500*time.Millisecond {
			t.Errorf("%s: invalid key waited too long (%v)", target, time.Since(start))
		}
	}
}

func TestStartMediaServerOnReportsBindFailure(t *testing.T) {
	t.Parallel()

	cache := newMediaCache(t.TempDir())

	// Bind an ephemeral port first so the second bind MUST fail and return error.
	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()

	if srv, _, err := startMediaServerOn(cache, occupied.Addr().String()); err == nil {
		_ = srv.Close()
		t.Fatal("expected startMediaServerOn to return error when port is occupied")
	}

	// Binding a free ephemeral port succeeds.
	srv, _, err := startMediaServerOn(cache, "127.0.0.1:0")
	if err != nil {
		t.Fatalf("startMediaServerOn free port failed: %v", err)
	}
	_ = srv.Close()
}

func TestMediaURLResolverBlocksSensitiveADSAndSymlink(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	cache := newMediaCache(dir)
	resolve := newMediaURLResolver(cache)

	good := filepath.Join(dir, "photo.png")
	sens := filepath.Join(dir, "config.json")
	if err := os.WriteFile(good, []byte("\x89PNG\r\n\x1a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sens, []byte(`{"secret":"top"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	// Direct sensitive file, NTFS ADS, and UNC paths must be refused.
	for _, blocked := range []string{
		sens,
		sens + "::$DATA",
		good + "::$DATA",
		`\\10.0.0.1\share\photo.png`,
		"file://evil/share/photo.png",
	} {
		if u, ok := resolve(blocked); ok {
			t.Errorf("resolver must reject %q, got %q", blocked, u)
		}
	}

	// Normal local file succeeds.
	if u, ok := resolve(good); !ok || u == "" {
		t.Fatalf("resolver should accept valid file %q", good)
	}

	// Innocent filename symlink pointing to config.json must be rejected.
	linkPath := filepath.Join(dir, "innocent.png")
	if err := os.Symlink(sens, linkPath); err == nil {
		if u, ok := resolve(linkPath); ok {
			t.Fatalf("resolver must reject symlink to sensitive file, got %q", u)
		}
	} else if runtime.GOOS != "windows" {
		t.Fatalf("os.Symlink failed: %v", err)
	}
}
