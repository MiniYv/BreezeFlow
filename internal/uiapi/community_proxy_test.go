package uiapi

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestCommunityForwardingMethodsQueryAndHeaders(t *testing.T) {
	fp := newFakePortal(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		switch {
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/community/posts":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"post":{"id":"p1"}}`))
		default:
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	})
	_, base := startPortalServer(t, PortalConfig{
		Enabled: true, Endpoint: fp.srv.URL, APIKey: "service-key", TimeoutSec: 5,
		TicketsEnabled: true, CommunityEnabled: true,
	})
	c := login(t, base, "tok")

	cases := []struct {
		method  string
		path    string
		query   string
		body    string
		csrf    bool
		status  int
		wantAPI string
	}{
		{http.MethodGet, "/api/community/channels", "limit=20&cursor=abc", "", false, http.StatusOK, "/api/v1/community/channels"},
		{http.MethodPost, "/api/community/posts", "", `{"title":"hi"}`, true, http.StatusCreated, "/api/v1/community/posts"},
		{http.MethodPatch, "/api/community/posts/p1", "", `{"title":"edit"}`, true, http.StatusOK, "/api/v1/community/posts/p1"},
		{http.MethodPost, "/api/community/posts/p1/like", "", `{}`, true, http.StatusOK, "/api/v1/community/posts/p1/like"},
		{http.MethodDelete, "/api/community/posts/p1", "", "", true, http.StatusNoContent, "/api/v1/community/posts/p1"},
		{http.MethodGet, "/api/community/announcements", "limit=5", "", false, http.StatusOK, "/api/v1/community/announcements"},
	}
	for _, tc := range cases {
		var body io.Reader
		if tc.body != "" {
			body = strings.NewReader(tc.body)
		}
		path := tc.path
		if tc.query != "" {
			path += "?" + tc.query
		}
		headers := map[string]string{
			"Content-Type":      "application/json",
			"Authorization":     "Bearer community-token",
			"X-Community-Token": "community-token-2",
			"X-Portal-Key":      "browser-supplied-key",
			"Accept":            "application/json",
		}
		resp := rawDo(t, c, tc.method, path, body, tc.csrf, headers)
		if resp.StatusCode != tc.status {
			t.Fatalf("%s %s status = %d", tc.method, tc.path, resp.StatusCode)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()

		rec := fp.last(t)
		if rec.method != tc.method || rec.path != tc.wantAPI || rec.query != tc.query {
			t.Fatalf("%s %s -> portal %s %s?%s", tc.method, tc.path, rec.method, rec.path, rec.query)
		}
		if tc.body != "" && string(rec.body) != tc.body {
			t.Fatalf("portal body = %q, want %q", string(rec.body), tc.body)
		}
		if rec.header.Get("Authorization") != "Bearer community-token" {
			t.Fatalf("authorization = %q", rec.header.Get("Authorization"))
		}
		if rec.header.Get("X-Community-Token") != "community-token-2" {
			t.Fatalf("community token = %q", rec.header.Get("X-Community-Token"))
		}
		// Browser headers never override the configured service key.
		if rec.header.Get("X-Portal-Key") != "service-key" {
			t.Fatalf("portal key = %q", rec.header.Get("X-Portal-Key"))
		}
		if rec.header.Get("Content-Type") != "application/json" {
			t.Fatalf("content-type = %q", rec.header.Get("Content-Type"))
		}
	}
}

func TestCommunityMultipartUploadForwarded(t *testing.T) {
	fp := newFakePortal(t, func(w http.ResponseWriter, r *http.Request, body []byte) {
		// Echo what the portal parsed to prove the multipart body arrived intact.
		file, header, err := r.FormFile("file")
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"missing file"}`))
			return
		}
		defer file.Close()
		data, _ := io.ReadAll(file)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"filename": header.Filename, "bytes": len(data), "contentHex": hex.EncodeToString(data),
		})
	})
	_, base := startPortalServer(t, PortalConfig{
		Enabled: true, Endpoint: fp.srv.URL, APIKey: "service-key", TimeoutSec: 5,
		TicketsEnabled: true, CommunityEnabled: true,
	})
	c := login(t, base, "tok")

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", "avatar.png")
	if err != nil {
		t.Fatal(err)
	}
	png := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 1, 2, 3}
	if _, err := fw.Write(png); err != nil {
		t.Fatal(err)
	}
	_ = mw.WriteField("note", "hello")
	_ = mw.Close()
	contentType := mw.FormDataContentType()

	resp := rawDo(t, c, http.MethodPost, "/api/community/me/avatar", bytes.NewReader(buf.Bytes()), true,
		map[string]string{"Content-Type": contentType, "Authorization": "Bearer community-token"})
	if resp.StatusCode != http.StatusOK {
		out := decodeBody(t, resp)
		t.Fatalf("upload status = %d %+v", resp.StatusCode, out)
	}
	out := decodeBody(t, resp)
	if out["filename"] != "avatar.png" || out["bytes"] != float64(len(png)) || out["contentHex"] != hex.EncodeToString(png) {
		t.Fatalf("upload echo = %+v", out)
	}
	rec := fp.last(t)
	if rec.path != "/api/v1/community/me/avatar" || rec.method != http.MethodPost {
		t.Fatalf("upload target = %s %s", rec.method, rec.path)
	}
	if rec.header.Get("Content-Type") != contentType {
		t.Fatalf("multipart content-type not preserved: %q vs %q", rec.header.Get("Content-Type"), contentType)
	}
	if !strings.HasPrefix(rec.header.Get("Content-Type"), "multipart/form-data; boundary=") {
		t.Fatalf("multipart boundary missing: %q", rec.header.Get("Content-Type"))
	}
	if rec.header.Get("Authorization") != "Bearer community-token" {
		t.Fatalf("upload authorization = %q", rec.header.Get("Authorization"))
	}
}

func TestCommunityRejectsAdminRoutes(t *testing.T) {
	fp := newFakePortal(t, nil)
	_, base := startPortalServer(t, PortalConfig{
		Enabled: true, Endpoint: fp.srv.URL, TimeoutSec: 5,
		TicketsEnabled: true, CommunityEnabled: true,
	})
	c := login(t, base, "tok")
	resp := rawDo(t, c, http.MethodGet, "/api/community/admin/users", nil, false, nil)
	out := decodeBody(t, resp)
	if resp.StatusCode != http.StatusForbidden || out["error"] != "admin routes are not available" {
		t.Fatalf("admin route = %d %+v", resp.StatusCode, out)
	}
	if fp.count() != 0 {
		t.Fatalf("admin route reached portal %d times", fp.count())
	}

	// Unit checks cover traversal and case variants the HTTP client would clean.
	bad := []string{
		"/api/community/admin",
		"/api/community/Admin/users",
		"/api/community/a/../admin/users",
		"/api/community/%2e%2e/admin",
		"/api/community//posts",
	}
	for _, rawPath := range bad {
		u, err := url.Parse(rawPath)
		if err != nil {
			t.Fatalf("parse %q: %v", rawPath, err)
		}
		req := &http.Request{URL: &url.URL{Path: rawPath, RawPath: ""}}
		// Build the path the server would see after URL decoding.
		req.URL.Path = u.Path
		req.URL.RawPath = rawPath
		if _, status, _ := communitySubpath(req); status == 0 {
			t.Fatalf("subpath %q must be rejected", rawPath)
		}
	}
}

func TestCommunityRequiresSessionAndCSRF(t *testing.T) {
	fp := newFakePortal(t, nil)
	_, base := startPortalServer(t, PortalConfig{
		Enabled: true, Endpoint: fp.srv.URL, TimeoutSec: 5,
		TicketsEnabled: true, CommunityEnabled: true,
	})
	c := login(t, base, "tok")
	anon := &client{base: base}

	if code, _ := anon.do(http.MethodGet, "/api/community/channels", nil, false); code != http.StatusUnauthorized {
		t.Fatalf("anon GET status = %d", code)
	}
	for _, method := range []string{http.MethodPost, http.MethodPatch, http.MethodPut, http.MethodDelete} {
		resp := rawDo(t, c, method, "/api/community/posts", strings.NewReader(`{}`), false,
			map[string]string{"Content-Type": "application/json"})
		out := decodeBody(t, resp)
		if resp.StatusCode != http.StatusForbidden || out["error"] != "missing or invalid X-OBRT-Token" {
			t.Fatalf("%s without csrf = %d %+v", method, resp.StatusCode, out)
		}
	}
	if fp.count() != 0 {
		t.Fatalf("portal received %d calls without valid auth", fp.count())
	}
	// GET only needs the session.
	resp := rawDo(t, c, http.MethodGet, "/api/community/channels", nil, false, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("authenticated GET status = %d", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestCommunityDisabledNoNetwork(t *testing.T) {
	fp := newFakePortal(t, nil)
	_, base := startPortalServer(t, PortalConfig{
		Enabled: true, Endpoint: fp.srv.URL, TimeoutSec: 5,
		TicketsEnabled: true, CommunityEnabled: false,
	})
	c := login(t, base, "tok")
	resp := rawDo(t, c, http.MethodGet, "/api/community/channels", nil, false, nil)
	out := decodeBody(t, resp)
	if resp.StatusCode != http.StatusServiceUnavailable || out["error"] != "community is disabled" {
		t.Fatalf("community disabled = %d %+v", resp.StatusCode, out)
	}
	if fp.count() != 0 {
		t.Fatalf("disabled community reached portal %d times", fp.count())
	}
}

func TestCommunityBodyTooLarge(t *testing.T) {
	old := maxCommunityBodyBytes
	maxCommunityBodyBytes = 1024
	t.Cleanup(func() { maxCommunityBodyBytes = old })

	fp := newFakePortal(t, nil)
	_, base := startPortalServer(t, PortalConfig{
		Enabled: true, Endpoint: fp.srv.URL, TimeoutSec: 5,
		TicketsEnabled: true, CommunityEnabled: true,
	})
	c := login(t, base, "tok")
	big := bytes.Repeat([]byte("x"), 4096)
	resp := rawDo(t, c, http.MethodPost, "/api/community/posts", bytes.NewReader(big), true,
		map[string]string{"Content-Type": "application/json"})
	out := decodeBody(t, resp)
	if resp.StatusCode != http.StatusRequestEntityTooLarge || out["error"] != "request body too large" {
		t.Fatalf("large upload = %d %+v", resp.StatusCode, out)
	}
	if fp.count() != 0 {
		t.Fatalf("oversized upload reached portal %d times", fp.count())
	}
}

func TestCommunityUpstreamErrorSanitized(t *testing.T) {
	fp := newFakePortal(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("<html>internal portal stack trace</html>"))
	})
	_, base := startPortalServer(t, PortalConfig{
		Enabled: true, Endpoint: fp.srv.URL, TimeoutSec: 5,
		TicketsEnabled: true, CommunityEnabled: true,
	})
	c := login(t, base, "tok")
	resp := rawDo(t, c, http.MethodGet, "/api/community/posts/p1", nil, false, nil)
	out := decodeBody(t, resp)
	if resp.StatusCode != http.StatusBadGateway || out["error"] != "portal service error" || out["detail"] != "" {
		t.Fatalf("upstream 5xx = %d %+v", resp.StatusCode, out)
	}
	if strings.Contains(strings.ToLower(out["error"].(string)), "html") {
		t.Fatal("upstream body leaked")
	}
}

func TestCommunityDoesNotLeakPanelSessionAuthorization(t *testing.T) {
	fp := newFakePortal(t, nil)
	_, base := startPortalServer(t, PortalConfig{
		Enabled: true, Endpoint: fp.srv.URL, TimeoutSec: 5,
		TicketsEnabled: true, CommunityEnabled: true,
	})
	c := login(t, base, "tok")
	resp := rawDo(t, c, http.MethodGet, "/api/community/channels", nil, false,
		map[string]string{"Authorization": "Bearer " + c.session})
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if got := fp.last(t).header.Get("Authorization"); got != "" {
		t.Fatalf("panel session leaked to portal: %q", got)
	}

	// A real community token still passes through.
	resp2 := rawDo(t, c, http.MethodGet, "/api/community/channels", nil, false,
		map[string]string{"Authorization": "Bearer community-token"})
	resp2.Body.Close()
	if got := fp.last(t).header.Get("Authorization"); got != "Bearer community-token" {
		t.Fatalf("community token not forwarded: %q", got)
	}
}

func TestCommunityEmptyAPIKeyOmitsPortalHeader(t *testing.T) {
	fp := newFakePortal(t, nil)
	_, base := startPortalServer(t, PortalConfig{
		Enabled: true, Endpoint: fp.srv.URL, TimeoutSec: 5,
		TicketsEnabled: true, CommunityEnabled: true,
	})
	c := login(t, base, "tok")
	resp := rawDo(t, c, http.MethodGet, "/api/community/channels", nil, false,
		map[string]string{"X-Portal-Key": "evil"})
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	rec := fp.last(t)
	if rec.header.Get("X-Portal-Key") != "" {
		t.Fatalf("portal key leaked: %q", rec.header.Get("X-Portal-Key"))
	}
}
