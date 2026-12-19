package manager

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestBuildDomainCookieDataIsolatesCrossDomainPSKey(t *testing.T) {
	base := map[string]string{
		"skey":      "@base_skey",
		"p_skey":    "qzone_secret_pskey",
		"pt4_token": "tok_123",
	}

	// Non-qzone domain with failed/empty domain p_skey must NOT inherit qzone's p_skey,
	// nor leave qzone's p_skey inside the returned Cookies map.
	got, err := buildDomainCookieData(10001, "qun.qq.com", base, "", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.PSKey != "" {
		t.Fatalf("non-qzone domain must not inherit qzone p_skey: got %q", got.PSKey)
	}
	if _, leaked := got.Cookies["p_skey"]; leaked {
		t.Fatalf("non-qzone Cookies map leaked qzone p_skey: %+v", got.Cookies)
	}
	if got.SKey != "@base_skey" || got.Cookies["pt4_token"] != "tok_123" {
		t.Fatalf("unexpected cookie fields: %+v", got)
	}
	// Original map must not be mutated.
	if base["p_skey"] != "qzone_secret_pskey" {
		t.Fatalf("base map was mutated: %+v", base)
	}

	// Non-qzone domain with explicit target p_skey must use only the target p_skey.
	gotTarget, err := buildDomainCookieData(10001, "qun.qq.com", base, "qun_pskey_ok", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotTarget.PSKey != "qun_pskey_ok" {
		t.Fatalf("want qun_pskey_ok, got %q", gotTarget.PSKey)
	}
	if _, leaked := gotTarget.Cookies["p_skey"]; leaked {
		t.Fatalf("Cookies map must not retain qzone p_skey: %+v", gotTarget.Cookies)
	}

	// Explicit non-qzone domain with empty skey and failed target p_skey must fail
	// instead of falling back to qzone's p_skey.
	onlyQzonePSKey := map[string]string{"p_skey": "qzone_only_pskey"}
	if _, err := buildDomainCookieData(10001, "vip.qq.com", onlyQzonePSKey, "", ""); err == nil {
		t.Fatal("expected error when non-qzone domain has neither skey nor target p_skey")
	}

	// Default empty domain or qzone.qq.com may inherit qzone's p_skey from baseCookies.
	for _, dom := range []string{"", "qzone.qq.com", "user.qzone.qq.com"} {
		qz, err := buildDomainCookieData(10001, dom, base, "", "")
		if err != nil {
			t.Fatalf("domain %q: unexpected error: %v", dom, err)
		}
		if qz.PSKey != "qzone_secret_pskey" {
			t.Fatalf("domain %q: want qzone_secret_pskey, got %q", dom, qz.PSKey)
		}
	}
}

func TestResolveCachedMediaReadOnlyAndRejectsOutsidePaths(t *testing.T) {
	dir := t.TempDir()
	cache := newMediaCache(dir)

	// Create an outside file that must never be disclosed by MediaInfo.
	outside := filepath.Join(dir, "secret.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Adopt a real cached file.
	src := filepath.Join(dir, "pic.png")
	if err := os.WriteFile(src, []byte("pngdata"), 0o600); err != nil {
		t.Fatal(err)
	}
	archived := cache.Adopt("deadbeef01", src, "pic.png")
	if archived == "" {
		t.Fatal("adopt failed")
	}

	// Lookup by key, bfmedia: prefix, loopback URL, and bare filename.
	for _, ref := range []string{
		"deadbeef01",
		"bfmedia:deadbeef01",
		MediaURL("deadbeef01"),
		filepath.Base(archived),
	} {
		info, ok, err := resolveCachedMedia(cache, ref)
		if err != nil || !ok {
			t.Fatalf("ref %q: ok=%v err=%v", ref, ok, err)
		}
		if info.FileSize != 7 || info.URL != MediaURL("deadbeef01") {
			t.Fatalf("ref %q: unexpected info %+v", ref, info)
		}
	}

	// Outside unindexed path must be rejected without adopting it.
	if _, ok, _ := resolveCachedMedia(cache, outside); ok {
		t.Fatal("outside unindexed path must not be returned")
	}
	// Even a poisoned index entry pointing outside cache.root must be rejected.
	cache.mu.Lock()
	cache.index["poisoned"] = outside
	cache.mu.Unlock()
	if _, ok, _ := resolveCachedMedia(cache, "poisoned"); ok {
		t.Fatal("indexed path outside cache.root must be rejected")
	}
}

func TestCleanMediaAndTempRemovesExpiredOnly(t *testing.T) {
	dir := t.TempDir()
	cache := newMediaCache(dir)
	tempDir := filepath.Join(dir, "tmp")
	if err := os.MkdirAll(tempDir, 0o755); err != nil {
		t.Fatal(err)
	}

	oldTemp := filepath.Join(tempDir, "old.bin")
	freshTemp := filepath.Join(tempDir, "fresh.bin")
	if err := os.WriteFile(oldTemp, []byte("12345"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(freshTemp, []byte("67890"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	oldTime := now.Add(-2 * time.Hour)
	if err := os.Chtimes(oldTemp, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	res, err := cleanMediaAndTemp(cache, tempDir, now, mediaCacheMaxAge, mediaCacheMaxSize, time.Hour)
	if err != nil {
		t.Fatalf("cleanMediaAndTemp: %v", err)
	}
	if res.TempRemoved != 1 || res.BytesFreed != 5 {
		t.Fatalf("unexpected clean result: %+v", res)
	}
	if _, err := os.Stat(oldTemp); !os.IsNotExist(err) {
		t.Fatal("expired temp file should be removed")
	}
	if _, err := os.Stat(freshTemp); err != nil {
		t.Fatalf("fresh temp file should be preserved: %v", err)
	}
}
