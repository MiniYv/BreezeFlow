package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"obrt/internal/portal"
	"obrt/internal/portal/store"
)

type testEnv struct {
	t     *testing.T
	dir   string
	cfg   portal.Config
	srv   *Server
	http  *httptest.Server
	store *store.Store
}

func defaultTestConfig(dir string) portal.Config {
	return portal.Config{
		DBPath:            filepath.Join(dir, "portal.db"),
		MediaDir:          filepath.Join(dir, "media"),
		MasterKey:         []byte("0123456789abcdef0123456789abcdef"),
		AnnounceToken:     "test-announce-token",
		MaxMediaBytes:     4 << 20,
		SessionTTL:        24 * time.Hour,
		TicketRateLimit:   1000,
		TicketRateWindow:  time.Hour,
		RegisterRateLimit: 1000,
		LoginFailLimit:    5,
		LoginFailWindow:   15 * time.Minute,
		APIRateLimit:      0,
	}
}

func newTestEnv(t *testing.T, mutate func(*portal.Config)) *testEnv {
	t.Helper()
	dir := t.TempDir()
	cfg := defaultTestConfig(dir)
	if mutate != nil {
		mutate(&cfg)
	}
	st, err := store.Open(cfg.DBPath, cfg.MasterKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetMediaDir(cfg.MediaDir); err != nil {
		st.Close()
		t.Fatal(err)
	}
	s := New(st, cfg)
	ts := httptest.NewServer(s.Handler())
	e := &testEnv{t: t, dir: dir, cfg: cfg, srv: s, http: ts, store: st}
	t.Cleanup(func() {
		ts.Close()
		_ = st.Close()
	})
	return e
}

func (e *testEnv) doHeaders(method, path string, body []byte, headers map[string]string) (int, http.Header, []byte) {
	e.t.Helper()
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, e.http.URL+path, rdr)
	if err != nil {
		e.t.Fatal(err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, raw
}

func (e *testEnv) raw(method, path, token string, body []byte, contentType string, extra map[string]string) (int, http.Header, []byte) {
	headers := map[string]string{}
	if token != "" {
		headers["Authorization"] = "Bearer " + token
	}
	if contentType != "" {
		headers["Content-Type"] = contentType
	}
	for k, v := range extra {
		headers[k] = v
	}
	return e.doHeaders(method, path, body, headers)
}

func (e *testEnv) doJSON(method, path, token string, body any) (int, map[string]any) {
	e.t.Helper()
	var raw []byte
	var err error
	if body != nil {
		raw, err = json.Marshal(body)
		if err != nil {
			e.t.Fatal(err)
		}
	}
	status, _, out := e.raw(method, path, token, raw, "application/json", nil)
	var m map[string]any
	if len(out) > 0 {
		if err := json.Unmarshal(out, &m); err != nil {
			e.t.Fatalf("decode response %s %s (status %d): %v body=%s", method, path, status, err, string(out))
		}
	}
	return status, m
}

func (e *testEnv) register(username string) (string, map[string]any) {
	e.t.Helper()
	status, out := e.doJSON("POST", "/api/v1/community/auth/register", "", map[string]any{
		"username": username, "password": "password123", "nickname": "Nick_" + username,
	})
	if status != http.StatusOK {
		e.t.Fatalf("register %s status=%d out=%v", username, status, out)
	}
	return out["token"].(string), out["user"].(map[string]any)
}

func (e *testEnv) guest() (string, map[string]any) {
	e.t.Helper()
	status, out := e.doJSON("POST", "/api/v1/community/auth/guest", "", map[string]any{})
	if status != http.StatusOK {
		e.t.Fatalf("guest status=%d out=%v", status, out)
	}
	return out["token"].(string), out["user"].(map[string]any)
}

func bfidOf(user map[string]any) int {
	return int(user["bfid"].(float64))
}

func (e *testEnv) createPost(token, channelID, title, content, visibility string) map[string]any {
	e.t.Helper()
	status, out := e.doJSON("POST", "/api/v1/community/posts", token, map[string]any{
		"channelId": channelID, "title": title, "contentMarkdown": content, "visibility": visibility,
	})
	if status != http.StatusOK {
		e.t.Fatalf("create post status=%d out=%v", status, out)
	}
	return out["post"].(map[string]any)
}

func (e *testEnv) upload(token, field, filename, contentType string, data []byte, path string) (int, map[string]any) {
	e.t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	if contentType != "" {
		h := make(map[string][]string)
		h["Content-Disposition"] = []string{fmt.Sprintf(`form-data; name=%q; filename=%q`, field, filename)}
		h["Content-Type"] = []string{contentType}
		part, err := w.CreatePart(h)
		if err != nil {
			e.t.Fatal(err)
		}
		_, _ = part.Write(data)
	} else {
		fw, err := w.CreateFormFile(field, filename)
		if err != nil {
			e.t.Fatal(err)
		}
		_, _ = fw.Write(data)
	}
	_ = w.Close()
	headers := map[string]string{"Content-Type": w.FormDataContentType()}
	if token != "" {
		headers["Authorization"] = "Bearer " + token
	}
	status, _, raw := e.doHeaders("POST", path, buf.Bytes(), headers)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return status, out
}

var pngBytes = []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00, 0x00, 0x0D, 'I', 'H', 'D', 'R'}
var jpegBytes = []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F'}
var webpBytes = append(append([]byte("RIFF"), 0, 0, 0, 0), []byte("WEBPVP8 ")...)

func newTicketID(t *testing.T, n byte) string {
	t.Helper()
	return strings.Repeat(string("0123456789abcdef"[n%16]), 32)
}

func assertStatus(t *testing.T, got, want int, out map[string]any) {
	t.Helper()
	if got != want {
		t.Fatalf("status=%d want=%d out=%v", got, want, out)
	}
}
