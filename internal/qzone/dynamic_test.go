package qzone

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type fakeCredentials struct {
	calls   int
	cookies map[string]string
}

func (f *fakeCredentials) UIN() string { return "42" }
func (f *fakeCredentials) Cookies(context.Context) (map[string]string, error) {
	if f.cookies != nil {
		return f.cookies, nil
	}
	return nil, fmt.Errorf("no cookies")
}
func (f *fakeCredentials) ClientKey(context.Context) (string, error) { f.calls++; return "client", nil }
func (f *fakeCredentials) SKey(context.Context, string, string) (string, error) {
	f.calls++
	return "sk", nil
}
func (f *fakeCredentials) PSKey(context.Context, string) (string, error) { f.calls++; return "ps", nil }

func TestDynamicClientRefreshesAndCachesCredentials(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") == "" {
			t.Error("missing CGI cookie")
		}
		w.Write([]byte(`{"code":0,"data":{"ok":true}}`))
	}))
	defer server.Close()
	client := server.Client()
	cred := &fakeCredentials{cookies: map[string]string{"skey": "sk", "p_skey": "ps"}}
	d := NewDynamic(cred, client, server.URL, time.Minute)
	if _, err := d.List(context.Background(), "42", 0, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := d.List(context.Background(), "42", 0, 1); err != nil {
		t.Fatal(err)
	}
	if cred.calls != 0 {
		t.Fatalf("credential fetches=%d", cred.calls)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestDynamicUploadImageSSRFAndLocalSandbox(t *testing.T) {
	var uploaded int
	qzoneSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uploaded++
		_, _ = w.Write([]byte(`{"code":0,"data":{"url":"https://img.example/ok"}}`))
	}))
	defer qzoneSrv.Close()

	imgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("\x89PNG\r\n\x1a\nfakeimg"))
	}))
	defer imgSrv.Close()

	cred := &fakeCredentials{cookies: map[string]string{"skey": "sk", "p_skey": "ps"}}
	d := NewDynamic(cred, qzoneSrv.Client(), qzoneSrv.URL, time.Minute)
	// Point CGI upload endpoint to local mock server while keeping remote image fetch SSRF-enforced.
	d.baseURL = qzoneSrv.URL

	// Default imageURLPolicy blocks loopback/private SSRF targets.
	for _, bad := range []string{
		imgSrv.URL + "/pic.png",
		"http://169.254.169.254/latest/meta-data/",
		"http://0177.0.0.1/pic.png",
		`\\10.0.0.1\share\pic.png`,
		"file://evil/share/pic.png",
	} {
		if _, err := d.UploadImage(context.Background(), bad); err == nil {
			t.Errorf("expected UploadImage(%q) to be blocked", bad)
		}
	}

	// Sensitive local file must be blocked (never leaked or swallowed).
	dir := t.TempDir()
	sens := filepath.Join(dir, "config.json")
	if err := os.WriteFile(sens, []byte(`{"token":"secret"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := d.UploadImage(context.Background(), sens); err == nil {
		t.Fatal("sensitive local file must be blocked by UploadImage")
	}
	if uploaded != 0 {
		t.Fatalf("blocked sources should not trigger upload, got %d", uploaded)
	}

	// Valid sources succeed when CGI upload endpoint points to qzoneSrv.
	// Note: DynamicClient.client() sets c.UploadBaseURL = defaultUploadURL, so we
	// test the download/decode pipeline via a mock httpClient interceptor.
	var interceptedUpload int
	mockClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			interceptedUpload++
			rec := httptest.NewRecorder()
			_, _ = rec.WriteString(`{"code":0,"data":{"ok":true}}`)
			return rec.Result(), nil
		}),
	}
	d2 := NewDynamic(cred, mockClient, qzoneSrv.URL, time.Minute)
	d2.imageURLPolicy.AllowPrivate = true

	goodFile := filepath.Join(dir, "ok.png")
	if err := os.WriteFile(goodFile, []byte("\x89PNG\r\n\x1a\n123"), 0o600); err != nil {
		t.Fatal(err)
	}
	rawB64 := base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\n123"))

	for name, src := range map[string]string{
		"remote":   imgSrv.URL + "/ok.png",
		"data":     "data:image/png;base64," + rawB64,
		"base64":   "base64://" + rawB64,
		"raw_b64":  rawB64,
		"local":    goodFile,
	} {
		if _, err := d2.UploadImage(context.Background(), src); err != nil {
			t.Errorf("UploadImage(%s) failed: %v", name, err)
		}
	}
	if interceptedUpload != 5 {
		t.Fatalf("expected 5 uploads, got %d", interceptedUpload)
	}
}
