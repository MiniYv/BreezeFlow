package uiapi

// portal_proxy.go is the single outbound HTTP path to the portal service.
// It never imports portal code; everything goes over the configured endpoint.

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Request body ceilings; variables so tests can lower them without big payloads.
var (
	maxTicketBodyBytes    int64 = 256 << 10
	maxCommunityBodyBytes int64 = 16 << 20
)

// Shared transport; redirects are not followed so the portal key header is
// never forwarded to another host.
var portalHTTPClient = &http.Client{
	Transport: &http.Transport{
		Proxy:           http.ProxyFromEnvironment,
		MaxIdleConns:    32,
		IdleConnTimeout: 60 * time.Second,
	},
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// joinPortalPath appends an absolute API path onto the endpoint's base path.
func joinPortalPath(base *url.URL, apiPath string) string {
	u := *base
	u.Path = strings.TrimSuffix(u.Path, "/") + apiPath
	u.RawPath = ""
	return u.String()
}

// panelAuthorization reports whether Authorization carries the panel's own
// session rather than a community token; that secret must not reach the portal.
func panelAuthorization(r *http.Request) bool {
	a := r.Header.Get("Authorization")
	if a == "" {
		return false
	}
	if c, err := r.Cookie("obrt_session"); err == nil && c.Value != "" {
		return a == "Bearer "+c.Value || a == c.Value
	}
	// Without the cookie the guard authenticated the panel session from this
	// header, so it is never a community token.
	return true
}

// forwardPortal proxies one request to the portal and maps transport failures
// to short English JSON errors. Upstream 5xx bodies are replaced so internal
// traces never reach the browser.
func (s *Server) forwardPortal(w http.ResponseWriter, r *http.Request, cfg PortalConfig, apiPath, rawQuery string, maxBody int64) {
	base, ok := cfg.baseURL()
	if !ok {
		writeErr(w, http.StatusServiceUnavailable, "portal is not configured", "")
		return
	}
	target := joinPortalPath(base, apiPath)
	if rawQuery != "" {
		target += "?" + rawQuery
	}
	ctx, cancel := context.WithTimeout(r.Context(), cfg.timeout())
	defer cancel()

	var body io.Reader
	if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Body != nil {
		if r.ContentLength > maxBody {
			writeErr(w, http.StatusRequestEntityTooLarge, "request body too large", "")
			return
		}
		// Buffer up to the ceiling so an oversized upload is rejected before any
		// byte reaches the portal (and multipart bodies stay byte-identical).
		data, readErr := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
		if readErr != nil {
			writeErr(w, http.StatusBadRequest, "read request body failed", "")
			return
		}
		if int64(len(data)) > maxBody {
			writeErr(w, http.StatusRequestEntityTooLarge, "request body too large", "")
			return
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, r.Method, target, body)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "portal request failed", "")
		return
	}
	if ct := r.Header.Get("Content-Type"); ct != "" {
		req.Header.Set("Content-Type", ct)
	}
	if a := r.Header.Get("Authorization"); a != "" && !panelAuthorization(r) {
		req.Header.Set("Authorization", a)
	}
	if tok := r.Header.Get("X-Community-Token"); tok != "" {
		req.Header.Set("X-Community-Token", tok)
	}
	if acc := r.Header.Get("Accept"); acc != "" {
		req.Header.Set("Accept", acc)
	}
	// The browser never supplies the portal service key; only the config does.
	if cfg.APIKey != "" {
		req.Header.Set("X-Portal-Key", cfg.APIKey)
	}

	resp, err := portalHTTPClient.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || ctx.Err() == context.DeadlineExceeded {
			writeErr(w, http.StatusGatewayTimeout, "portal request timeout", "")
		} else {
			writeErr(w, http.StatusBadGateway, "portal unreachable", "")
		}
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode >= http.StatusInternalServerError {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		writeErr(w, resp.StatusCode, "portal service error", "")
		return
	}
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}
