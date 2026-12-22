package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"obrt/internal/portal/store"
)

var ticketCategories = map[string]bool{
	"bug":           true,
	"suggestion":    true,
	"compatibility": true,
	"other":         true,
}

type ticketCreateRequest struct {
	ID              string          `json:"id"`
	Category        string          `json:"category"`
	Title           string          `json:"title"`
	Content         string          `json:"content"`
	Contact         string          `json:"contact"`
	Diagnostics     json.RawMessage `json:"diagnostics"`
	AppVersion      string          `json:"app_version"`
	OS              string          `json:"os"`
	AppVersionCamel string          `json:"appVersion"`
	OSCamel         string          `json:"osVersion"`
}

func (s *Server) handleTicketCreate(w http.ResponseWriter, r *http.Request) {
	var req ticketCreateRequest
	if !decodeJSON(w, r, &req, 128<<10) {
		return
	}
	if !store.ValidTicketID(req.ID) {
		writeError(w, http.StatusBadRequest, "invalid ticket id")
		return
	}
	if !ticketCategories[req.Category] {
		writeError(w, http.StatusBadRequest, "invalid ticket category")
		return
	}
	title := strings.TrimSpace(req.Title)
	if n := utf8.RuneCountInString(title); n < 1 || n > 100 {
		writeError(w, http.StatusBadRequest, "invalid ticket title")
		return
	}
	if n := utf8.RuneCountInString(req.Content); n < 1 || n > 4000 {
		writeError(w, http.StatusBadRequest, "invalid ticket content")
		return
	}
	if utf8.RuneCountInString(req.Contact) > 200 {
		writeError(w, http.StatusBadRequest, "contact too long")
		return
	}
	diag := ""
	if len(req.Diagnostics) > 0 && string(req.Diagnostics) != "null" {
		diag = string(req.Diagnostics)
		if len(diag) > 96<<10 {
			writeError(w, http.StatusRequestEntityTooLarge, "diagnostics too large")
			return
		}
	}
	appVersion := req.AppVersion
	if appVersion == "" {
		appVersion = req.AppVersionCamel
	}
	osInfo := req.OS
	if osInfo == "" {
		osInfo = req.OSCamel
	}
	var userID string
	if u, ok := s.currentUser(r); ok {
		userID = u.UserID
	}
	in := store.TicketInput{
		ID:          req.ID,
		Category:    req.Category,
		Title:       title,
		Content:     req.Content,
		Contact:     req.Contact,
		Diagnostics: diag,
		AppVersion:  appVersion,
		OSInfo:      osInfo,
		UserID:      userID,
	}
	if existing, dup, err := s.Store.FindTicketDuplicate(in); err != nil {
		s.storeError(w, err)
		return
	} else if dup {
		writeJSON(w, http.StatusOK, map[string]any{
			"id": existing.ID, "created": false, "duplicate": true,
			"status": existing.Status, "created_at": existing.CreatedAt,
		})
		return
	}
	if s.Cfg.TicketRateLimit > 0 && !s.limiter.allow("ticket:"+clientIP(r), s.Cfg.TicketRateLimit, s.Cfg.TicketRateWindow) {
		writeError(w, http.StatusTooManyRequests, "too many tickets")
		return
	}
	t, dup, err := s.Store.CreateTicket(in)
	if err != nil {
		s.storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id": t.ID, "created": !dup, "duplicate": dup,
		"status": t.Status, "created_at": t.CreatedAt,
	})
}

func (s *Server) handleTicketGet(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !store.ValidTicketID(id) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	t, err := s.Store.GetTicket(id)
	if err != nil {
		s.storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ticket": t})
}

// requireTicketAdmin authenticates an administrator via bearer token/session/cookie.
func (s *Server) requireTicketAdmin(w http.ResponseWriter, r *http.Request) (*adminPrincipal, bool) {
	admin, err := s.authenticateAdmin(r)
	if err != nil {
		if errors.Is(err, errAdminCSRF) {
			writeError(w, http.StatusForbidden, "invalid csrf token")
			return nil, false
		}
		writeError(w, http.StatusUnauthorized, "admin authentication required")
		return nil, false
	}
	return admin, true
}

func (s *Server) handleTicketReply(w http.ResponseWriter, r *http.Request) {
	admin, ok := s.requireTicketAdmin(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !store.ValidTicketID(id) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	var req struct {
		ReplyID      string `json:"reply_id"`
		Author       string `json:"author"`
		Content      string `json:"content"`
		ReplyIDCamel string `json:"replyId"`
	}
	if !decodeJSON(w, r, &req, 64<<10) {
		return
	}
	if req.ReplyID == "" {
		req.ReplyID = req.ReplyIDCamel
	}
	if req.ReplyID != "" && !store.ValidTicketID(req.ReplyID) {
		writeError(w, http.StatusBadRequest, "invalid reply id")
		return
	}
	if n := utf8.RuneCountInString(req.Content); n < 1 || n > 4000 {
		writeError(w, http.StatusBadRequest, "invalid reply content")
		return
	}
	author := strings.TrimSpace(req.Author)
	if author == "" {
		author = store.SystemAdminName
	}
	reply, dup, err := s.Store.AddTicketReply(id, req.ReplyID, author, store.SystemAdminBFID, req.Content)
	if err != nil {
		s.storeError(w, err)
		return
	}
	t, err := s.Store.GetTicket(id)
	if err != nil {
		s.storeError(w, err)
		return
	}
	if !dup && t.UserID != "" {
		s.notify(t.UserID, "ticket.reply", map[string]any{
			"ticketId": t.ID, "replyId": reply.ID, "author": reply.Author, "content": reply.Content,
		})
	}
	if admin != nil {
		s.Store.AddAudit(admin.ID, admin.Username, "ticket.reply", t.ID)
	}
	writeJSON(w, http.StatusOK, map[string]any{"reply": reply, "duplicate": dup, "status": t.Status})
}

func (s *Server) handleTicketList(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireTicketAdmin(w, r); !ok {
		return
	}
	status := r.URL.Query().Get("status")
	limit := 20
	offset := 0
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > 100 {
		limit = 100
	}
	if v := r.URL.Query().Get("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			offset = n
		}
	}
	tickets, total, err := s.Store.ListTickets(status, limit, offset)
	if err != nil {
		s.storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tickets": tickets, "total": total})
}

func (s *Server) handleTicketPatch(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireTicketAdmin(w, r); !ok {
		return
	}
	id := r.PathValue("id")
	if !store.ValidTicketID(id) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	var req struct {
		Status string `json:"status"`
	}
	if !decodeJSON(w, r, &req, 16<<10) {
		return
	}
	t, err := s.Store.SetTicketStatus(id, req.Status)
	if err != nil {
		s.storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ticket": t})
}
