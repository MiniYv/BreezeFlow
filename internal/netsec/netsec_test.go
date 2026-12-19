package netsec

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"math/rand"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestTokenComparisonAndVerify(t *testing.T) {
	t.Parallel()

	if !ConstantTimeTokenEqual("", "") {
		t.Fatal("empty tokens should match")
	}
	if !ConstantTimeTokenEqual("secret-token-123", "secret-token-123") {
		t.Fatal("identical tokens should match")
	}
	if ConstantTimeTokenEqual("secret-token-123", "secret-token-124") {
		t.Fatal("different same-length tokens must not match")
	}
	if ConstantTimeTokenEqual("short", "much-longer-secret") {
		t.Fatal("different length tokens must not match")
	}
	if ConstantTimeTokenEqual("secret ", "secret") {
		t.Fatal("trailing whitespace must not match")
	}

	if !VerifyAccessToken("", "") {
		t.Fatal("empty expected disables auth and must allow empty provided")
	}
	if !VerifyAccessToken("anything", "") {
		t.Fatal("empty expected disables auth and must allow any token")
	}
	if VerifyAccessToken("", "required") {
		t.Fatal("empty provided must fail when expected is set")
	}
	if !VerifyAccessToken("my-token", "my-token") {
		t.Fatal("matching token must pass")
	}
	if VerifyAccessToken("wrong", "my-token") {
		t.Fatal("mismatched token must fail")
	}
}

func TestIsPrivateOrReservedIP_Comprehensive(t *testing.T) {
	t.Parallel()

	blocked := []string{
		// Empty / malformed / fail-closed
		"", "   ", "not-an-ip", "[::1", "fe80::1%", "999.1.1.1", "8.8.8.8%eth0",
		// Obfuscated / leading-zero octal / shorthand / hex / integer IPv4
		"0177.0.0.1", "127.000.000.001", "010.0.0.1", "08.8.8.8", "00.1.2.3",
		"127.1", "127.0.1", "2130706433", "0x7f000001", "0x0a.0.0.1",
		// All 14 IPv4 private / reserved ranges
		"0.0.0.0", "0.255.255.255",
		"10.0.0.0", "10.123.45.67", "10.255.255.255",
		"100.64.0.0", "100.100.100.200", "100.127.255.255",
		"127.0.0.1", "127.255.255.254",
		"169.254.0.1", "169.254.169.254", "169.254.255.254",
		"172.16.0.0", "172.20.1.5", "172.31.255.255",
		"192.0.0.1", "192.0.0.255",
		"192.0.2.1",
		"192.88.99.1",
		"192.168.0.1", "192.168.255.254",
		"198.18.0.1", "198.19.255.254",
		"198.51.100.1",
		"203.0.113.1",
		"224.0.0.1", "239.255.255.255",
		"240.0.0.1", "255.255.255.255",
		// IPv6 unspecified / loopback / brackets / zone
		"::", "::1", "[::1]", "0:0:0:0:0:0:0:1",
		// IPv4-mapped ::ffff:0:0/96
		"::ffff:127.0.0.1", "::ffff:7f00:1", "[::ffff:169.254.169.254]", "::ffff:10.0.0.1",
		// IPv4-compatible ::/96
		"::127.0.0.1", "::10.0.0.1", "::0.0.0.2",
		// IPv4-translated ::ffff:0:0:0/96
		"::ffff:0:127.0.0.1", "::ffff:0:169.254.169.254", "::ffff:0:192.168.1.1",
		// NAT64 64:ff9b::/96 and local NAT64 64:ff9b:1::/48
		"64:ff9b::127.0.0.1", "64:ff9b::169.254.169.254", "64:ff9b:1::8.8.8.8",
		// 6to4 2002::/16
		"2002:7f00:0001::1", "2002:a9fe:a9fe::1", "2002:0a00:0001::1", "2002:c0a8:0101::1",
		// Teredo 2001:0000::/32 (obfuscated ^0xffff -> 127.0.0.1, private server, private raw client)
		"2001:0000:4136:e378:8000:63bf:80ff:fffe",
		"2001:0000:0a00:0001:8000:63bf:a247:27dd",
		"2001:0000:4136:e378:8000:63bf:0a00:0001",
		// ISATAP
		"2001:470:1f04:123:0:5efe:10.0.0.1",
		"2001:470:1f04:123:200:5efe:169.254.169.254",
		// Reserved IPv6 prefixes
		"fc00::1", "fd00:ec2::254", "fd12:3456:789a::1",
		"fe80::1", "fe80::1%eth0", "[fe80::1%en0]",
		"fec0::1",
		"ff00::1", "ff02::1",
		"100::1",
		"2001:db8::1",
		"2001:2::1",
	}
	for _, ip := range blocked {
		if !IsPrivateOrReservedIP(ip) {
			t.Errorf("expected %q to be blocked as private/reserved/invalid", ip)
		}
	}

	allowed := []string{
		"1.1.1.1", "8.8.8.8", "93.184.216.34",
		"100.63.255.255", "100.128.0.0",
		"172.15.255.255", "172.32.0.1",
		"192.0.1.1", "192.167.255.255", "192.169.0.1",
		"198.17.255.255", "198.20.0.1",
		"223.255.255.255",
		"2606:4700:4700::1111", "2001:4860:4860::8888",
		"::ffff:8.8.8.8", "64:ff9b::8.8.8.8", "::ffff:0:8.8.8.8",
		"2002:0808:0808::1",
		"2001:470:1f04:123:0:5efe:8.8.8.8",
		// Teredo with public server 65.54.227.120, raw 93.184.216.34, inverted 162.71.39.221 (all public)
		"2001:0000:4136:e378:8000:63bf:5db8:d822",
	}
	for _, ip := range allowed {
		if IsPrivateOrReservedIP(ip) {
			t.Errorf("expected public IP %q to be allowed", ip)
		}
	}

	// Invalid netip.Addr must fail closed.
	if !IsPrivateOrReservedAddr(netip.Addr{}) {
		t.Fatal("zero netip.Addr must fail closed")
	}
}

// Property test: any private/reserved IPv4 embedded in any IPv6 translation
// mechanism (mapped, compatible, translated, NAT64, 6to4, Teredo raw+inverted,
// ISATAP) MUST remain blocked.
func TestIsPrivateOrReservedIP_PropertyEmbeddedIPv6Invariants(t *testing.T) {
	t.Parallel()

	rng := rand.New(rand.NewSource(42))
	privateSamples := [][4]byte{
		{0, 0, 0, 1},
		{10, 1, 2, 3},
		{100, 64, 0, 1},
		{127, 0, 0, 1},
		{169, 254, 169, 254},
		{172, 16, 5, 9},
		{192, 168, 1, 10},
		{198, 18, 0, 1},
		{224, 0, 0, 251},
		{255, 255, 255, 255},
	}
	for i := 0; i < 64; i++ {
		privateSamples = append(privateSamples,
			[4]byte{10, byte(rng.Intn(256)), byte(rng.Intn(256)), byte(rng.Intn(256))},
			[4]byte{127, byte(rng.Intn(256)), byte(rng.Intn(256)), byte(rng.Intn(256))},
			[4]byte{172, byte(16 + rng.Intn(16)), byte(rng.Intn(256)), byte(rng.Intn(256))},
			[4]byte{192, 168, byte(rng.Intn(256)), byte(rng.Intn(256))},
		)
	}

	for _, v4 := range privateSamples {
		hi := uint16(v4[0])<<8 | uint16(v4[1])
		lo := uint16(v4[2])<<8 | uint16(v4[3])
		encodings := []string{
			fmt.Sprintf("::ffff:%04x:%04x", hi, lo),
			fmt.Sprintf("::%04x:%04x", hi, lo),
			fmt.Sprintf("::ffff:0:%04x:%04x", hi, lo),
			fmt.Sprintf("64:ff9b::%04x:%04x", hi, lo),
			fmt.Sprintf("2002:%04x:%04x::1", hi, lo),
			fmt.Sprintf("2001:0000:4136:e378:8000:63bf:%04x:%04x", hi^0xffff, lo^0xffff),
			fmt.Sprintf("2001:0000:4136:e378:8000:63bf:%04x:%04x", hi, lo),
			fmt.Sprintf("2001:0000:%04x:%04x:8000:63bf:5db8:d822", hi, lo),
			fmt.Sprintf("2001:470:1f04:123:0:5efe:%04x:%04x", hi, lo),
			fmt.Sprintf("2001:470:1f04:123:200:5efe:%04x:%04x", hi, lo),
		}
		for _, enc := range encodings {
			if !IsPrivateOrReservedIP(enc) {
				t.Fatalf("private v4 %v escaped block in IPv6 form %q", v4, enc)
			}
			addr, err := netip.ParseAddr(enc)
			if err != nil {
				t.Fatalf("parse %q: %v", enc, err)
			}
			if !IsPrivateOrReservedAddr(addr) {
				t.Fatalf("IsPrivateOrReservedAddr allowed %q", enc)
			}
		}
	}
}

func TestValidateRemoteURL(t *testing.T) {
	t.Parallel()

	badURLs := []string{
		"",
		"   ",
		"https://example.com/\r\nX-Inject: 1",
		"https://example.com/a\x00b",
		"file:///etc/passwd",
		"gopher://127.0.0.1:6379/_INFO",
		"ftp://example.com/file",
		"https://user:pass@example.com/a",
		"https://localhost/a",
		"https://sub.localhost/a",
		"https://printer.local/a",
		"https://svc.internal/a",
		"https://router.home.arpa/a",
		"http://metadata/latest",
		"http://metadata.google.internal/computeMetadata/v1/",
		"http://instance-data/latest",
		"http://127.0.0.1/a",
		"http://169.254.169.254/latest/meta-data/",
		"http://[::1]/a",
		"http://0177.0.0.1/a",
		"http://2130706433/a",
		"http://0x7f000001/a",
		"http://127.1/a",
		"https:///missing-host",
	}
	for _, raw := range badURLs {
		if _, err := ValidateRemoteURL(raw, URLPolicy{}); err == nil {
			t.Errorf("expected ValidateRemoteURL(%q) to fail", raw)
		}
	}

	if _, err := ValidateRemoteURL("https://example.com/img.png", URLPolicy{}); err != nil {
		t.Fatalf("valid public URL rejected: %v", err)
	}
	if _, err := ValidateRemoteURL("http://127.0.0.1:8080/hook", URLPolicy{AllowPrivate: true}); err != nil {
		t.Fatalf("AllowPrivate should permit loopback HTTP: %v", err)
	}
	if _, err := ValidateRemoteURL("file:///tmp/a", URLPolicy{AllowPrivate: true}); err == nil {
		t.Fatal("AllowPrivate must still block non-http(s) schemes")
	}

	// AllowedHostnames exact and wildcard matching.
	pol := URLPolicy{AllowedHostnames: []string{"cdn.example.com", "*.img.example.org"}}
	if _, err := ValidateRemoteURL("https://cdn.example.com/a.png", pol); err != nil {
		t.Fatalf("exact allowed host rejected: %v", err)
	}
	if _, err := ValidateRemoteURL("https://a.img.example.org/a.png", pol); err != nil {
		t.Fatalf("wildcard allowed host rejected: %v", err)
	}
	for _, disallowed := range []string{
		"https://evil-example.com/a.png",
		"https://evilimg.example.org/a.png",
		"https://img.example.org/a.png",
	} {
		if _, err := ValidateRemoteURL(disallowed, pol); err == nil {
			t.Errorf("expected host outside allowlist %q to fail", disallowed)
		}
	}
}

func TestDNSPinningRejectsMixedPublicAndPrivateIPs(t *testing.T) {
	t.Parallel()

	var lookups atomic.Int32
	mockLookup := func(_ context.Context, _ string) ([]net.IPAddr, error) {
		lookups.Add(1)
		return []net.IPAddr{
			{IP: net.ParseIP("93.184.216.34")},
			{IP: net.ParseIP("169.254.169.254")},
		}, nil
	}

	client := newSafeHTTPClientWithLookup(5*time.Second, URLPolicy{AllowPrivate: false}, 5, mockLookup)
	req, err := http.NewRequest(http.MethodGet, "http://dual-record.example.com/test", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if err == nil {
		resp.Body.Close()
		t.Fatal("expected mixed public+private DNS response to be rejected")
	}
	if lookups.Load() != 1 {
		t.Fatalf("expected exactly 1 DNS lookup, got %d", lookups.Load())
	}
	if !strings.Contains(err.Error(), "private or reserved") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRedirectsBlockSSRFAndStripCrossOriginHeaders(t *testing.T) {
	t.Parallel()

	// 1. Redirects (301/302/303/307/308) to private IP or forbidden schemes must fail.
	for _, code := range []int{301, 302, 303, 307, 308} {
		for _, target := range []string{
			"http://127.0.0.1:80/secret",
			"http://169.254.169.254/latest/meta-data/",
			"file:///etc/passwd",
			"gopher://127.0.0.1:6379/_INFO",
		} {
			// Verify CheckRedirect directly rejects regardless of initial hop.
			c := NewSafeHTTPClient(5*time.Second, URLPolicy{AllowPrivate: false}, 5)
			prevReq, _ := http.NewRequest(http.MethodGet, "https://public.example.com/start", nil)
			nextReq, _ := http.NewRequest(http.MethodGet, target, nil)
			nextReq.Response = &http.Response{
				StatusCode: code,
				Header:     http.Header{"Location": []string{target}},
			}
			if err := c.CheckRedirect(nextReq, []*http.Request{prevReq}); err == nil {
				t.Errorf("code=%d target=%q should be blocked by CheckRedirect", code, target)
			}
		}
	}

	// 2. Cross-origin 302 strips Authorization/Cookie/Referer while keeping User-Agent & Accept.
	var gotAuth, gotCookie, gotReferer, gotUA, gotAccept string
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotCookie = r.Header.Get("Cookie")
		gotReferer = r.Header.Get("Referer")
		gotUA = r.Header.Get("User-Agent")
		gotAccept = r.Header.Get("Accept")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer targetSrv.Close()

	originSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, targetSrv.URL+"/final", http.StatusFound)
	}))
	defer originSrv.Close()

	client := NewSafeHTTPClient(5*time.Second, URLPolicy{AllowPrivate: true}, 5)
	req, _ := http.NewRequest(http.MethodGet, originSrv.URL+"/start", nil)
	req.Header.Set("Authorization", "Bearer top-secret")
	req.Header.Set("Cookie", "session=secret")
	req.Header.Set("Referer", originSrv.URL+"/private-page")
	req.Header.Set("User-Agent", "BreezeFlow-Test/1.0")
	req.Header.Set("Accept", "image/png")

	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("cross-origin redirect failed: %v", err)
	}
	resp.Body.Close()
	if gotAuth != "" || gotCookie != "" || gotReferer != "" {
		t.Fatalf("sensitive headers leaked across origins: auth=%q cookie=%q referer=%q", gotAuth, gotCookie, gotReferer)
	}
	if gotUA != "BreezeFlow-Test/1.0" || gotAccept != "image/png" {
		t.Fatalf("stateless headers not preserved: ua=%q accept=%q", gotUA, gotAccept)
	}

	// 3. Redirect loop exceeding maxRedirects must fail.
	var loopSrv *httptest.Server
	loopSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, loopSrv.URL+"/again", http.StatusFound)
	}))
	defer loopSrv.Close()

	loopClient := NewSafeHTTPClient(5*time.Second, URLPolicy{AllowPrivate: true}, 3)
	if r, err := loopClient.Get(loopSrv.URL + "/start"); err == nil {
		r.Body.Close()
		t.Fatal("redirect loop should fail after maxRedirects")
	}

	// 4. Webhook client never follows redirects (returns 302 directly).
	whClient := NewWebhookHTTPClient(5*time.Second, URLPolicy{AllowPrivate: true})
	whResp, err := whClient.Get(originSrv.URL + "/start")
	if err != nil {
		t.Fatalf("webhook client should return 302 without error: %v", err)
	}
	whResp.Body.Close()
	if whResp.StatusCode != http.StatusFound {
		t.Fatalf("webhook client status=%d want 302", whResp.StatusCode)
	}
}

func TestSafeDownloadLimitsAndZeroResidue(t *testing.T) {
	t.Parallel()

	payload := append([]byte("\x89PNG\r\n\x1a\n"), []byte(strings.Repeat("A", 200))...)
	wantMD5 := md5.Sum(payload)
	wantHex := hex.EncodeToString(wantMD5[:])

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(payload)
		case "/chunked-big":
			flusher, _ := w.(http.Flusher)
			w.WriteHeader(http.StatusOK)
			chunk := []byte(strings.Repeat("X", 1024))
			for i := 0; i < 10; i++ {
				_, _ = w.Write(chunk)
				if flusher != nil {
					flusher.Flush()
				}
			}
		case "/slow":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("start"))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
		}
	}))
	defer srv.Close()

	// Successful streaming download to file.
	dir := t.TempDir()
	dst := filepath.Join(dir, "ok.png")
	res, err := SafeDownloadToFile(context.Background(), srv.URL+"/ok", dst, DownloadOptions{
		Policy:   URLPolicy{AllowPrivate: true},
		MaxBytes: 4096,
	})
	if err != nil {
		t.Fatalf("SafeDownloadToFile ok: %v", err)
	}
	if res.MD5Hex != wantHex || res.Size != int64(len(payload)) {
		t.Fatalf("unexpected result: %+v", res)
	}
	if SniffImageExt(res.HeaderBytes) != ".png" {
		t.Fatalf("header bytes not captured: %x", res.HeaderBytes)
	}

	// Oversized chunked download must fail and leave ZERO files in target dir.
	overDir := t.TempDir()
	overDst := filepath.Join(overDir, "big.bin")
	if _, err := SafeDownloadToFile(context.Background(), srv.URL+"/chunked-big", overDst, DownloadOptions{
		Policy:   URLPolicy{AllowPrivate: true},
		MaxBytes: 2048,
	}); err == nil {
		t.Fatal("oversize download should fail")
	}
	entries, err := os.ReadDir(overDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("oversize download left residue files: %v", entries)
	}

	// Deadline must cover streaming response body.
	start := time.Now()
	_, _, err = SafeGetBytes(context.Background(), srv.URL+"/slow", DownloadOptions{
		Policy:  URLPolicy{AllowPrivate: true},
		Timeout: 150 * time.Millisecond,
	})
	if err == nil {
		t.Fatal("slow response body should time out")
	}
	if time.Since(start) > 1500*time.Millisecond {
		t.Fatalf("deadline did not cover body read: elapsed=%v", time.Since(start))
	}

	// SanitizeDownloadHeaders allowlist and control-char stripping.
	hdr := SanitizeDownloadHeaders(map[string]string{
		"user-agent":      "Bot/1.0\r\nX-Bad: 1",
		"Referer":         "https://example.com/\x00a",
		"Authorization":   "Bearer leaked",
		"Cookie":          "sid=secret",
		"Accept-Language": strings.Repeat("a", 2000),
	})
	if hdr.Get("Authorization") != "" || hdr.Get("Cookie") != "" {
		t.Fatalf("disallowed headers passed through: %v", hdr)
	}
	if strings.ContainsAny(hdr.Get("User-Agent"), "\r\n\x00") {
		t.Fatalf("control chars remained in User-Agent: %q", hdr.Get("User-Agent"))
	}
	if len(hdr.Get("Accept-Language")) != maxDownloadHeaderValLen {
		t.Fatalf("header value not capped: len=%d", len(hdr.Get("Accept-Language")))
	}
}

func TestLocalFileSandboxAndFileURI(t *testing.T) {
	t.Parallel()

	// ParseFileURI preserves Linux leading '/' and rejects remote hosts / UNC / NUL.
	gotUnix, err := ParseFileURI("file:///tmp/a.png")
	if err != nil || gotUnix != "/tmp/a.png" {
		t.Fatalf("file:///tmp/a.png -> (%q, %v), want (/tmp/a.png, nil)", gotUnix, err)
	}
	gotLocalhost, err := ParseFileURI("file://localhost/tmp/b.png")
	if err != nil || gotLocalhost != "/tmp/b.png" {
		t.Fatalf("file://localhost/tmp/b.png -> (%q, %v)", gotLocalhost, err)
	}
	for _, badURI := range []string{
		"file://evil/share/a.png",
		"file://10.0.0.1/share/a.png",
		"file:////10.0.0.1/share/a.png",
		`file:///\\10.0.0.1\share\a.png`,
		"file:///%5c%5c10.0.0.1/share/a.png",
		"file:///tmp/a%00.png",
		"file:///tmp/a\x00.png",
	} {
		if p, err := ParseFileURI(badURI); err == nil {
			t.Errorf("ParseFileURI(%q) unexpectedly succeeded with %q", badURI, p)
		}
	}

	// Sensitive local paths.
	sensitive := []string{
		"config.json", "config.json.bak", ".env", ".env.production",
		".npmrc", ".netrc", ".git-credentials",
		"id_rsa", "id_ed25519", "id_ecdsa", "id_dsa",
		"authorized_keys", "known_hosts",
		"/etc/passwd", "/etc/shadow", "/etc/sudoers",
		"ntds.dit", "SAM", "web.config",
		"server.pem", "tls.key", "cert.p12", "cert.pfx", "store.jks", "app.keystore", "vault.kdbx",
		"license.sqlite", "license.sqlite3", "license.sqlite-wal", "msg.db-wal", "msg.db-shm",
		"app-secrets.json", "app_secrets.json", "cloud-credentials.json",
		"/var/app/.ssh/config", "/var/app/.aws/cfg", "/var/app/.kube/config",
		"/var/app/.docker/config.json", "/var/app/.git/HEAD", "/proc/self/environ",
		`C:\Windows\System32\config\SYSTEM`,
	}
	for _, s := range sensitive {
		if !IsSensitiveLocalPath(s) {
			t.Errorf("expected %q to be classified sensitive", s)
		}
	}
	if IsSensitiveLocalPath("/tmp/media/photo.png") {
		t.Fatal("normal media file misclassified as sensitive")
	}

	// Hard blocks even when AllowLocalFileAccess=true.
	allowedDir := t.TempDir()
	outsideDir := t.TempDir()
	goodFile := filepath.Join(allowedDir, "ok.png")
	sensFile := filepath.Join(allowedDir, "config.json")
	outsideFile := filepath.Join(outsideDir, "outside.png")
	for _, f := range []string{goodFile, sensFile, outsideFile} {
		if err := os.WriteFile(f, []byte("\x89PNG\r\n\x1a\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	openPolicy := LocalFilePolicy{AllowLocalFileAccess: true, AllowedDirs: []string{allowedDir}}
	for _, blocked := range []string{
		`\\10.0.0.1\share\a.png`,
		`//10.0.0.1/share/a.png`,
		`\\.\PhysicalDrive0`,
		"file://evil/a.png",
		sensFile, // sensitive file even inside allowedDir + AllowLocalFileAccess=true
	} {
		if _, err := ResolveSafeLocalFile(blocked, openPolicy); !errors.Is(err, ErrPathBlocked) {
			t.Errorf("expected ErrPathBlocked for %q, got %v", blocked, err)
		}
	}

	// Existence oracle prevention: existing vs non-existing outside allowedDir
	// MUST both fail with ErrPathBlocked before os.Stat.
	strictPolicy := LocalFilePolicy{AllowLocalFileAccess: false, AllowedDirs: []string{allowedDir}}
	if _, err := ResolveSafeLocalFile(outsideFile, strictPolicy); !errors.Is(err, ErrPathBlocked) {
		t.Fatalf("existing outside file: want ErrPathBlocked, got %v", err)
	}
	nonExistOutside := filepath.Join(outsideDir, "does-not-exist.png")
	if _, err := ResolveSafeLocalFile(nonExistOutside, strictPolicy); !errors.Is(err, ErrPathBlocked) {
		t.Fatalf("nonexistent outside file: want ErrPathBlocked (no existence oracle), got %v", err)
	}

	// Valid file inside allowedDir succeeds.
	resolved, err := ResolveSafeLocalFile(goodFile, strictPolicy)
	if err != nil {
		t.Fatalf("valid file inside allowedDir failed: %v", err)
	}
	if resolved == "" {
		t.Fatal("empty resolved path")
	}

	// Symlink escape check (skip if OS privilege denies creating symlinks).
	linkPath := filepath.Join(allowedDir, "escape.png")
	if err := os.Symlink(outsideFile, linkPath); err == nil {
		if _, rerr := ResolveSafeLocalFile(linkPath, strictPolicy); !errors.Is(rerr, ErrPathBlocked) {
			t.Fatalf("symlink escape must be blocked with ErrPathBlocked, got %v", rerr)
		}
	} else if runtime.GOOS != "windows" {
		t.Fatalf("symlink setup failed: %v", err)
	}

	// Directories and oversized regular files must be rejected.
	if _, err := ResolveSafeLocalFile(allowedDir, openPolicy); !errors.Is(err, ErrPathBlocked) {
		t.Fatalf("directory must be rejected with ErrPathBlocked, got %v", err)
	}
	tinyPolicy := LocalFilePolicy{AllowLocalFileAccess: true, MaxBytes: 4}
	if _, err := ResolveSafeLocalFile(goodFile, tinyPolicy); !errors.Is(err, ErrPathBlocked) {
		t.Fatalf("oversized local file must be rejected with ErrPathBlocked, got %v", err)
	}
}

func TestLocalFileSandboxNTFSADS(t *testing.T) {
	t.Parallel()

	// IsSensitiveLocalPath must strip NTFS ADS suffixes before checking names/segments.
	adsSensitive := []string{
		"config.json::$DATA",
		"config.json:hidden",
		".env::$DATA",
		".env.production::$DATA",
		"server.pem::$DATA",
		`C:\dir\config.json::$DATA`,
		`C:\dir\.ssh:$I30:$INDEX_ALLOCATION\id_rsa`,
		`C:\Windows\System32\config\SAM::$DATA`,
	}
	for _, p := range adsSensitive {
		if !IsSensitiveLocalPath(p) {
			t.Errorf("expected ADS path %q to be classified sensitive", p)
		}
	}

	// ParseFileURI must reject ADS colons while still accepting normal drive URIs.
	for _, badURI := range []string{
		"file:///tmp/a.png::$DATA",
		"file:///C:/temp/config.json::$DATA",
		"file:///C:/temp/ok.png:stream",
	} {
		if got, err := ParseFileURI(badURI); !errors.Is(err, ErrPathBlocked) {
			t.Errorf("ParseFileURI(%q) = (%q, %v), want ErrPathBlocked", badURI, got, err)
		}
	}
	if got, err := ParseFileURI("file:///C:/temp/photo.png"); err != nil || got == "" {
		t.Fatalf("valid drive file URI failed: (%q, %v)", got, err)
	}

	// ResolveSafeLocalFile must reject any ':' outside Windows drive prefix with ErrPathBlocked.
	dir := t.TempDir()
	goodFile := filepath.Join(dir, "ok.png")
	sensFile := filepath.Join(dir, "config.json")
	for _, f := range []string{goodFile, sensFile} {
		if err := os.WriteFile(f, []byte("\x89PNG\r\n\x1a\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	openPolicy := LocalFilePolicy{AllowLocalFileAccess: true}
	for _, adsPath := range []string{
		goodFile + "::$DATA",
		goodFile + ":hidden",
		sensFile + "::$DATA",
		"ok.png::$DATA",
	} {
		if got, err := ResolveSafeLocalFile(adsPath, openPolicy); !errors.Is(err, ErrPathBlocked) {
			t.Errorf("ResolveSafeLocalFile(%q) = (%q, %v), want ErrPathBlocked", adsPath, got, err)
		}
	}
	if _, err := ResolveSafeLocalFile(goodFile, openPolicy); err != nil {
		t.Fatalf("normal file should remain allowed: %v", err)
	}
}

func TestSafeDownloadClosesIdleConnectionsWhenClientOwned(t *testing.T) {
	t.Parallel()

	var opened, closed atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte("\x89PNG\r\n\x1a\nbody"))
	}))
	srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		switch state {
		case http.StateNew:
			opened.Add(1)
		case http.StateClosed:
			closed.Add(1)
		}
	}
	srv.Start()
	defer srv.Close()

	if _, _, err := SafeGetBytes(context.Background(), srv.URL+"/a.png", DownloadOptions{
		Policy:   URLPolicy{AllowPrivate: true},
		MaxBytes: 1024,
	}); err != nil {
		t.Fatalf("SafeGetBytes: %v", err)
	}
	if _, err := SafeDownloadToFile(context.Background(), srv.URL+"/b.png", filepath.Join(t.TempDir(), "b.png"), DownloadOptions{
		Policy:   URLPolicy{AllowPrivate: true},
		MaxBytes: 1024,
	}); err != nil {
		t.Fatalf("SafeDownloadToFile: %v", err)
	}

	deadline := time.Now().Add(1 * time.Second)
	for time.Now().Before(deadline) {
		if opened.Load() >= 2 && closed.Load() >= opened.Load() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("ephemeral transport leaked idle connections: opened=%d closed=%d", opened.Load(), closed.Load())
}

func TestMediaHeadersAndSniffing(t *testing.T) {
	t.Parallel()

	// SniffImageExt covers PNG, JPEG, GIF, WebP, BMP.
	sniffCases := []struct {
		name string
		data []byte
		want string
	}{
		{"png", []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}, ".png"},
		{"jpeg", []byte{0xFF, 0xD8, 0xFF, 0xE0}, ".jpg"},
		{"gif87", []byte("GIF87a..."), ".gif"},
		{"gif89", []byte("GIF89a..."), ".gif"},
		{"webp", []byte("RIFF\x12\x00\x00\x00WEBP"), ".webp"},
		{"bmp", []byte("BM\x00\x00"), ".bmp"},
		{"unknown", []byte("plain text"), ""},
	}
	for _, tc := range sniffCases {
		if got := SniffImageExt(tc.data); got != tc.want {
			t.Errorf("%s: got %q want %q", tc.name, got, tc.want)
		}
	}

	// Safe inline PNG.
	hPNG := make(http.Header)
	ApplySafeMediaHeaders(hPNG, []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A}, `../my "photo"\n.png`)
	if got := hPNG.Get("Content-Type"); got != "image/png" {
		t.Fatalf("png Content-Type=%q", got)
	}
	if !strings.HasPrefix(hPNG.Get("Content-Disposition"), "inline; filename=") {
		t.Fatalf("png Content-Disposition=%q", hPNG.Get("Content-Disposition"))
	}
	if hPNG.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing nosniff: %v", hPNG)
	}
	if hPNG.Get("Content-Security-Policy") != "default-src 'none'; sandbox" {
		t.Fatalf("missing CSP sandbox: %v", hPNG)
	}

	// SVG, HTML, XML, and SVG disguised as .png MUST be downgraded to octet-stream + attachment.
	dangerous := []struct {
		name string
		head []byte
		file string
	}{
		{"svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`), "pic.svg"},
		{"html", []byte(`<!DOCTYPE html><html><script>alert(1)</script></html>`), "page.html"},
		{"xml", []byte(`<?xml version="1.0"?><x/>`), "doc.xml"},
		{"polyglot-svg-as-png", []byte(`  <svg onload="alert(1)"/>`), "fake.png"},
		{"pdf", []byte(`%PDF-1.7`), "doc.pdf"},
	}
	for _, tc := range dangerous {
		h := make(http.Header)
		ApplySafeMediaHeaders(h, tc.head, tc.file)
		if got := h.Get("Content-Type"); got != "application/octet-stream" {
			t.Errorf("%s: Content-Type=%q want application/octet-stream", tc.name, got)
		}
		if !strings.HasPrefix(h.Get("Content-Disposition"), "attachment; filename=") {
			t.Errorf("%s: Content-Disposition=%q want attachment", tc.name, h.Get("Content-Disposition"))
		}
		if h.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: missing nosniff", tc.name)
		}
		if h.Get("Content-Security-Policy") != "default-src 'none'; sandbox" {
			t.Errorf("%s: missing CSP sandbox", tc.name)
		}
	}

	// SanitizeFilename guarantees [a-zA-Z0-9._-] only.
	clean := SanitizeFilename("../../bad;name\"\r\n中文.png")
	if strings.ContainsAny(clean, `/\;"`+"\r\n") || clean == "" {
		t.Fatalf("unsafe filename: %q", clean)
	}
}
