package uiapi

// community_proxy.go forwards /api/community/* to the portal's community API.
// Admin routes are never reachable through the panel proxy.

import (
	"net/http"
	"net/url"
	"strings"
)

const communityProxyPrefix = "/api/community/"

func (s *Server) handleCommunityProxy(w http.ResponseWriter, r *http.Request) {
	cfg := s.cfg.Portal
	if !cfg.usable() {
		writeErr(w, http.StatusServiceUnavailable, "portal is disabled", "")
		return
	}
	if !cfg.CommunityEnabled {
		writeErr(w, http.StatusServiceUnavailable, "community is disabled", "")
		return
	}
	rel, status, msg := communitySubpath(r)
	if status != 0 {
		writeErr(w, status, msg, "")
		return
	}
	s.forwardPortal(w, r, cfg, "/api/v1/community/"+rel, r.URL.RawQuery, maxCommunityBodyBytes)
}

// communitySubpath extracts the escaped path below /api/community/. It rejects
// traversal segments and the admin namespace.
func communitySubpath(r *http.Request) (string, int, string) {
	escaped := r.URL.EscapedPath()
	if !strings.HasPrefix(escaped, communityProxyPrefix) {
		return "", http.StatusNotFound, "not found"
	}
	rel := strings.TrimPrefix(escaped, communityProxyPrefix)
	if rel == "" || strings.HasPrefix(rel, "/") {
		return "", http.StatusNotFound, "not found"
	}
	decoded, err := url.PathUnescape(rel)
	if err != nil {
		return "", http.StatusBadRequest, "invalid path"
	}
	for _, seg := range strings.Split(decoded, "/") {
		if seg == "." || seg == ".." {
			return "", http.StatusBadRequest, "invalid path"
		}
	}
	first := decoded
	if i := strings.IndexByte(first, '/'); i >= 0 {
		first = first[:i]
	}
	if strings.EqualFold(first, "admin") {
		return "", http.StatusForbidden, "admin routes are not available"
	}
	return rel, 0, ""
}
