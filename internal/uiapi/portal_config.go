package uiapi

// portal_config.go isolates the optional portal integration: the panel only
// learns whether tickets/community are enabled and where to reach them.

import (
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	defaultPortalTimeoutSec = 15
	maxPortalTimeoutSec     = 300
)

// PortalConfig is the panel-side view of the external portal service.
type PortalConfig struct {
	Enabled          bool
	Endpoint         string
	APIKey           string
	TimeoutSec       int
	TicketsEnabled   bool
	CommunityEnabled bool
}

func (c PortalConfig) timeout() time.Duration {
	sec := c.TimeoutSec
	if sec <= 0 {
		sec = defaultPortalTimeoutSec
	}
	if sec > maxPortalTimeoutSec {
		sec = maxPortalTimeoutSec
	}
	return time.Duration(sec) * time.Second
}

// baseURL parses the configured endpoint; empty or non-http(s) is unusable.
func (c PortalConfig) baseURL() (*url.URL, bool) {
	raw := strings.TrimSpace(c.Endpoint)
	if raw == "" {
		return nil, false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return nil, false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, false
	}
	u.Scheme = scheme
	u.RawQuery = ""
	u.Fragment = ""
	return u, true
}

func (c PortalConfig) usable() bool {
	if !c.Enabled {
		return false
	}
	_, ok := c.baseURL()
	return ok
}

// communityWSURL maps the endpoint scheme to ws/wss and appends the WS route.
func (c PortalConfig) communityWSURL() string {
	u, ok := c.communityWSUpstream("")
	if !ok {
		return ""
	}
	return u
}

// communityWSUpstream builds the upstream ws(s) URL, keeping the endpoint base
// path and appending the browser's query string (community token etc).
func (c PortalConfig) communityWSUpstream(rawQuery string) (string, bool) {
	u, ok := c.baseURL()
	if !ok {
		return "", false
	}
	switch u.Scheme {
	case "http":
		u.Scheme = "ws"
	case "https":
		u.Scheme = "wss"
	default:
		return "", false
	}
	u.User = nil
	u.Path = strings.TrimSuffix(u.Path, "/") + "/api/v1/community/ws"
	u.RawQuery = rawQuery
	u.Fragment = ""
	return u.String(), true
}

// origin returns the endpoint's scheme://host for the upstream Origin header so
// the portal's same-origin check accepts the proxy handshake.
func (c PortalConfig) origin() string {
	u, ok := c.baseURL()
	if !ok {
		return ""
	}
	u.User = nil
	u.Path = ""
	u.RawQuery = ""
	u.Fragment = ""
	return u.Scheme + "://" + u.Host
}

// registerPortalRoutes mounts the protected proxy routes. Removing the portal
// files and this call leaves the rest of the panel untouched.
func (s *Server) registerPortalRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/portal/config", s.guard(s.handlePortalConfig, false))
	mux.HandleFunc("POST /api/tickets", s.guard(s.handleTicketCreate, true))
	mux.HandleFunc("GET /api/tickets/{id}", s.guard(s.handleTicketGet, false))
	mux.HandleFunc("GET /api/community/ws", s.handleCommunityWS)
	mux.HandleFunc("/api/community/", s.guardPortalCommunity(s.handleCommunityProxy))
	mux.HandleFunc("GET /media/{id}", s.handlePortalMedia)
	mux.HandleFunc("GET /api/community/session", s.guard(s.handleCommunitySessionGet, false))
	mux.HandleFunc("POST /api/community/session", s.guard(s.handleCommunitySessionSave, true))
	mux.HandleFunc("DELETE /api/community/session", s.guard(s.handleCommunitySessionClear, true))
}

// guardPortalCommunity requires CSRF for any state-changing method.
func (s *Server) guardPortalCommunity(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		write := r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions
		s.guard(next, write)(w, r)
	}
}

func (s *Server) handlePortalConfig(w http.ResponseWriter, _ *http.Request) {
	cfg := s.cfg.Portal
	out := struct {
		Enabled          bool   `json:"enabled"`
		TicketsEnabled   bool   `json:"ticketsEnabled"`
		CommunityEnabled bool   `json:"communityEnabled"`
		CommunityWSURL   string `json:"communityWsUrl"`
	}{}
	if cfg.usable() {
		out.Enabled = true
		out.TicketsEnabled = cfg.TicketsEnabled
		out.CommunityEnabled = cfg.CommunityEnabled
		// Same-origin path; the browser derives ws/wss from window.location.
		out.CommunityWSURL = "/api/community/ws"
	}
	writeJSON(w, http.StatusOK, out)
}

// handlePortalMedia proxies community media under the panel origin so relative
// /media URLs returned by the portal render in the local panel.
func (s *Server) handlePortalMedia(w http.ResponseWriter, r *http.Request) {
	cfg := s.cfg.Portal
	if !cfg.usable() || !cfg.CommunityEnabled {
		writeErr(w, http.StatusNotFound, "community is disabled", "")
		return
	}
	s.forwardPortal(w, r, cfg, "/media/"+r.PathValue("id"), r.URL.RawQuery, 0)
}
