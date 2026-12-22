package uiapi

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type portalRecord struct {
	method string
	path   string
	query  string
	header http.Header
	body   []byte
}

type fakePortal struct {
	srv     *httptest.Server
	mu      sync.Mutex
	records []portalRecord
	hits    atomic.Int32
}

func newFakePortal(t *testing.T, handler func(w http.ResponseWriter, r *http.Request, body []byte)) *fakePortal {
	t.Helper()
	fp := &fakePortal{}
	fp.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fp.hits.Add(1)
		body, _ := io.ReadAll(r.Body)
		// Restore the body so handler-side parsers (e.g. FormFile) see it too.
		r.Body = io.NopCloser(bytes.NewReader(body))
		fp.mu.Lock()
		fp.records = append(fp.records, portalRecord{
			method: r.Method, path: r.URL.Path, query: r.URL.RawQuery,
			header: r.Header.Clone(), body: body,
		})
		fp.mu.Unlock()
		if handler != nil {
			handler(w, r, body)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(fp.srv.Close)
	return fp
}

func (f *fakePortal) last(t *testing.T) portalRecord {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.records) == 0 {
		t.Fatal("portal received no request")
	}
	return f.records[len(f.records)-1]
}

func (f *fakePortal) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.records)
}

func TestTicketCreateForwarded(t *testing.T) {
	fp := newFakePortal(t, func(w http.ResponseWriter, _ *http.Request, body []byte) {
		var in map[string]any
		_ = json.Unmarshal(body, &in)
		in["duplicate"] = false
		in["created"] = true
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(in)
	})
	_, base := startPortalServer(t, PortalConfig{
		Enabled: true, Endpoint: fp.srv.URL, APIKey: "service-key", TimeoutSec: 5,
		TicketsEnabled: true, CommunityEnabled: true,
	})
	c := login(t, base, "tok")
	payload := `{"id":"0123456789abcdef0123456789abcdef","category":"bug","title":"t","content":"c"}`
	resp := rawDo(t, c, http.MethodPost, "/api/tickets", strings.NewReader(payload), true,
		map[string]string{"Content-Type": "application/json"})
	if resp.StatusCode != http.StatusCreated {
		out := decodeBody(t, resp)
		t.Fatalf("create status = %d %+v", resp.StatusCode, out)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
		t.Fatalf("content-type = %q", ct)
	}
	out := decodeBody(t, resp)
	if out["created"] != true || out["duplicate"] != false || out["id"] != "0123456789abcdef0123456789abcdef" {
		t.Fatalf("create response = %+v", out)
	}
	rec := fp.last(t)
	if rec.method != http.MethodPost || rec.path != "/api/v1/tickets" {
		t.Fatalf("portal saw %s %s", rec.method, rec.path)
	}
	if string(rec.body) != payload {
		t.Fatalf("portal body = %q", string(rec.body))
	}
	if rec.header.Get("Content-Type") != "application/json" {
		t.Fatalf("content-type not forwarded: %q", rec.header.Get("Content-Type"))
	}
	if rec.header.Get("X-Portal-Key") != "service-key" {
		t.Fatalf("portal key = %q", rec.header.Get("X-Portal-Key"))
	}
}

func TestTicketGetForwarded(t *testing.T) {
	fp := newFakePortal(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ticket":{"id":"` + r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:] + `","replies":[]}}`))
	})
	_, base := startPortalServer(t, PortalConfig{
		Enabled: true, Endpoint: fp.srv.URL, TimeoutSec: 5,
		TicketsEnabled: true, CommunityEnabled: true,
	})
	c := login(t, base, "tok")
	id := "0123456789abcdef0123456789abcdef"
	resp := rawDo(t, c, http.MethodGet, "/api/tickets/"+id, nil, false, nil)
	if resp.StatusCode != http.StatusOK {
		out := decodeBody(t, resp)
		t.Fatalf("get status = %d %+v", resp.StatusCode, out)
	}
	out := decodeBody(t, resp)
	ticket, _ := out["ticket"].(map[string]any)
	if ticket == nil || ticket["id"] != id {
		t.Fatalf("ticket response = %+v", out)
	}
	rec := fp.last(t)
	if rec.method != http.MethodGet || rec.path != "/api/v1/tickets/"+id {
		t.Fatalf("portal saw %s %s", rec.method, rec.path)
	}
	if rec.header.Get("X-Portal-Key") != "" {
		t.Fatalf("empty apiKey must not send header: %q", rec.header.Get("X-Portal-Key"))
	}
}

func TestTicketsRequireSessionAndCSRF(t *testing.T) {
	fp := newFakePortal(t, nil)
	_, base := startPortalServer(t, PortalConfig{
		Enabled: true, Endpoint: fp.srv.URL, TimeoutSec: 5,
		TicketsEnabled: true, CommunityEnabled: true,
	})
	c := login(t, base, "tok")
	anon := &client{base: base}

	if code, _ := anon.do(http.MethodPost, "/api/tickets", map[string]any{"id": "x"}, true); code != http.StatusUnauthorized {
		t.Fatalf("anon POST status = %d", code)
	}
	if code, _ := anon.do(http.MethodGet, "/api/tickets/abc", nil, false); code != http.StatusUnauthorized {
		t.Fatalf("anon GET status = %d", code)
	}
	resp := rawDo(t, c, http.MethodPost, "/api/tickets", strings.NewReader(`{}`), false,
		map[string]string{"Content-Type": "application/json"})
	out := decodeBody(t, resp)
	if resp.StatusCode != http.StatusForbidden || out["error"] != "missing or invalid X-OBRT-Token" {
		t.Fatalf("csrf check = %d %+v", resp.StatusCode, out)
	}
	if fp.count() != 0 {
		t.Fatalf("portal received %d calls without valid auth", fp.count())
	}
}

func TestTicketUpstreamErrorIsSanitized(t *testing.T) {
	fp := newFakePortal(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("panic: runtime error at internal/portal/store/tickets.go:42 secret stack"))
	})
	_, base := startPortalServer(t, PortalConfig{
		Enabled: true, Endpoint: fp.srv.URL, TimeoutSec: 5,
		TicketsEnabled: true, CommunityEnabled: true,
	})
	c := login(t, base, "tok")
	resp := rawDo(t, c, http.MethodGet, "/api/tickets/abc", nil, false, nil)
	out := decodeBody(t, resp)
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if out["error"] != "portal service error" || out["detail"] != "" {
		t.Fatalf("error body = %+v", out)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("sanitized error content-type = %q", ct)
	}
}

func TestTicketClientErrorPassesThrough(t *testing.T) {
	fp := newFakePortal(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"title is required"}`))
	})
	_, base := startPortalServer(t, PortalConfig{
		Enabled: true, Endpoint: fp.srv.URL, TimeoutSec: 5,
		TicketsEnabled: true, CommunityEnabled: true,
	})
	c := login(t, base, "tok")
	resp := rawDo(t, c, http.MethodPost, "/api/tickets", strings.NewReader(`{}`), true,
		map[string]string{"Content-Type": "application/json"})
	out := decodeBody(t, resp)
	if resp.StatusCode != http.StatusBadRequest || out["error"] != "title is required" {
		t.Fatalf("client error = %d %+v", resp.StatusCode, out)
	}
}

func TestTicketBodyTooLarge(t *testing.T) {
	old := maxTicketBodyBytes
	maxTicketBodyBytes = 512
	t.Cleanup(func() { maxTicketBodyBytes = old })

	fp := newFakePortal(t, nil)
	_, base := startPortalServer(t, PortalConfig{
		Enabled: true, Endpoint: fp.srv.URL, TimeoutSec: 5,
		TicketsEnabled: true, CommunityEnabled: true,
	})
	c := login(t, base, "tok")

	// Known Content-Length: rejected before any byte is sent upstream.
	big := bytes.Repeat([]byte("a"), 4096)
	resp := rawDo(t, c, http.MethodPost, "/api/tickets", bytes.NewReader(big), true,
		map[string]string{"Content-Type": "application/json"})
	out := decodeBody(t, resp)
	if resp.StatusCode != http.StatusRequestEntityTooLarge || out["error"] != "request body too large" {
		t.Fatalf("large body = %d %+v", resp.StatusCode, out)
	}

	// Unknown length (streamed/chunked): the limit reader aborts the upload.
	stream := io.NopCloser(bytes.NewReader(big))
	resp2 := rawDo(t, c, http.MethodPost, "/api/tickets", stream, true,
		map[string]string{"Content-Type": "application/json"})
	out2 := decodeBody(t, resp2)
	if resp2.StatusCode != http.StatusRequestEntityTooLarge || out2["error"] != "request body too large" {
		t.Fatalf("streamed large body = %d %+v", resp2.StatusCode, out2)
	}
	if fp.count() != 0 {
		t.Fatalf("oversized body reached portal %d times", fp.count())
	}
}

func TestTicketTimeout(t *testing.T) {
	block := make(chan struct{})
	fp := newFakePortal(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		select {
		case <-r.Context().Done():
		case <-block:
		case <-time.After(3 * time.Second):
		}
		w.WriteHeader(http.StatusOK)
	})
	t.Cleanup(func() { close(block) })
	_, base := startPortalServer(t, PortalConfig{
		Enabled: true, Endpoint: fp.srv.URL, TimeoutSec: 1,
		TicketsEnabled: true, CommunityEnabled: true,
	})
	c := login(t, base, "tok")
	start := time.Now()
	resp := rawDo(t, c, http.MethodGet, "/api/tickets/abc", nil, false, nil)
	out := decodeBody(t, resp)
	if resp.StatusCode != http.StatusGatewayTimeout || out["error"] != "portal request timeout" {
		t.Fatalf("timeout = %d %+v", resp.StatusCode, out)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("timeout took too long: %v", elapsed)
	}
}

func TestTicketsFeatureDisabledNoNetwork(t *testing.T) {
	fp := newFakePortal(t, nil)
	_, base := startPortalServer(t, PortalConfig{
		Enabled: true, Endpoint: fp.srv.URL, TimeoutSec: 5,
		TicketsEnabled: false, CommunityEnabled: true,
	})
	c := login(t, base, "tok")
	resp := rawDo(t, c, http.MethodGet, "/api/tickets/abc", nil, false, nil)
	out := decodeBody(t, resp)
	if resp.StatusCode != http.StatusServiceUnavailable || out["error"] != "tickets are disabled" {
		t.Fatalf("tickets disabled = %d %+v", resp.StatusCode, out)
	}
	if fp.count() != 0 {
		t.Fatalf("disabled tickets reached portal %d times", fp.count())
	}
}

func TestTicketPortalUnreachable(t *testing.T) {
	fp := newFakePortal(t, nil)
	dead := fp.srv.URL
	fp.srv.Close()
	_, base := startPortalServer(t, PortalConfig{
		Enabled: true, Endpoint: dead, TimeoutSec: 2,
		TicketsEnabled: true, CommunityEnabled: true,
	})
	c := login(t, base, "tok")
	resp := rawDo(t, c, http.MethodGet, "/api/tickets/abc", nil, false, nil)
	out := decodeBody(t, resp)
	if resp.StatusCode != http.StatusBadGateway || out["error"] != "portal unreachable" {
		t.Fatalf("unreachable = %d %+v", resp.StatusCode, out)
	}
}
