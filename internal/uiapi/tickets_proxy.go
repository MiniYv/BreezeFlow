package uiapi

// tickets_proxy.go forwards the public ticket endpoints to the portal.

import (
	"net/http"
	"net/url"
	"strings"
)

func (s *Server) ticketsUsable(w http.ResponseWriter) (PortalConfig, bool) {
	cfg := s.cfg.Portal
	if !cfg.usable() {
		writeErr(w, http.StatusServiceUnavailable, "portal is disabled", "")
		return cfg, false
	}
	if !cfg.TicketsEnabled {
		writeErr(w, http.StatusServiceUnavailable, "tickets are disabled", "")
		return cfg, false
	}
	return cfg, true
}

func (s *Server) handleTicketCreate(w http.ResponseWriter, r *http.Request) {
	cfg, ok := s.ticketsUsable(w)
	if !ok {
		return
	}
	s.forwardPortal(w, r, cfg, "/api/v1/tickets", "", maxTicketBodyBytes)
}

func (s *Server) handleTicketGet(w http.ResponseWriter, r *http.Request) {
	cfg, ok := s.ticketsUsable(w)
	if !ok {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if len(id) == 0 || len(id) > 128 {
		writeErr(w, http.StatusBadRequest, "invalid ticket id", "")
		return
	}
	s.forwardPortal(w, r, cfg, "/api/v1/tickets/"+url.PathEscape(id), "", maxTicketBodyBytes)
}
