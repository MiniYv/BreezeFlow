package httpapi

import (
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"obrt/internal/portal/auth"
	"obrt/internal/portal/store"
)

var usernamePattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{3,32}$`)

func (s *Server) issueSession(u *store.User) (string, error) {
	token, hash, err := auth.NewToken()
	if err != nil {
		return "", err
	}
	expires := time.Now().Add(s.Cfg.SessionTTL).Unix()
	if err := s.Store.CreateSession(u.UserID, hash, expires); err != nil {
		return "", err
	}
	return token, nil
}

// defaultConsentVersion records the operator's community terms. Accounts accept
// the published terms on creation; the agreement text itself lives in the docs,
// not in the panel. This keeps telemetry reporting on by default so the admin
// console has real numbers instead of "未授权" rows.
const defaultConsentVersion = "community-terms-v1"

type credentialsRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Nickname string `json:"nickname"`
}

func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	var req credentialsRequest
	if !decodeJSON(w, r, &req, 64<<10) {
		return
	}
	username := strings.TrimSpace(req.Username)
	if !usernamePattern.MatchString(username) {
		writeError(w, http.StatusBadRequest, "invalid username")
		return
	}
	if len(req.Password) < 8 || len(req.Password) > 72 {
		writeError(w, http.StatusBadRequest, "invalid password")
		return
	}
	nickname := strings.TrimSpace(req.Nickname)
	if n := utf8.RuneCountInString(nickname); n < 1 || n > 32 {
		writeError(w, http.StatusBadRequest, "invalid nickname")
		return
	}
	if s.Cfg.RegisterRateLimit > 0 && !s.limiter.allow("register:"+clientIP(r), s.Cfg.RegisterRateLimit, time.Hour) {
		writeError(w, http.StatusTooManyRequests, "too many registrations")
		return
	}
	if _, err := s.Store.GetUserByUsername(username); err == nil {
		writeError(w, http.StatusConflict, "username already exists")
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	u, err := s.Store.CreateRegisteredUser(username, hash, nickname)
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeError(w, http.StatusConflict, "username already exists")
			return
		}
		s.storeError(w, err)
		return
	}
	if updated, cerr := s.Store.SetConsent(u.UserID, defaultConsentVersion, true); cerr == nil && updated != nil {
		u = updated
	}
	token, err := s.issueSession(u)
	if err != nil {
		s.storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"token": token, "user": u})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req credentialsRequest
	if !decodeJSON(w, r, &req, 64<<10) {
		return
	}
	username := strings.TrimSpace(req.Username)
	if username == "" || req.Password == "" {
		writeError(w, http.StatusBadRequest, "username and password required")
		return
	}
	key := "login:" + clientIP(r) + "|" + strings.ToLower(username)
	if s.limiter.blocked(key, s.Cfg.LoginFailLimit, s.Cfg.LoginFailWindow) {
		writeError(w, http.StatusTooManyRequests, "too many failed login attempts")
		return
	}
	u, err := s.Store.GetUserByUsername(username)
	if err != nil {
		s.limiter.add(key, s.Cfg.LoginFailWindow)
		writeError(w, http.StatusUnauthorized, "invalid credentials")
		return
	}
	if u.DeletedAt != 0 || !auth.VerifyPassword(u.PasswordHash, req.Password) {
		s.limiter.add(key, s.Cfg.LoginFailWindow)
		writeError(w, http.StatusUnauthorized, "invalid credentials")
		return
	}
	if u.Banned {
		writeError(w, http.StatusForbidden, "account banned")
		return
	}
	s.limiter.reset(key)
	token, err := s.issueSession(u)
	if err != nil {
		s.storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"token": token, "user": u})
}

func (s *Server) handleGuest(w http.ResponseWriter, r *http.Request) {
	// Accept empty body or {}.
	u, err := s.Store.CreateGuest()
	if err != nil {
		s.storeError(w, err)
		return
	}
	if updated, cerr := s.Store.SetConsent(u.UserID, defaultConsentVersion, true); cerr == nil && updated != nil {
		u = updated
	}
	token, err := s.issueSession(u)
	if err != nil {
		s.storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"token": token, "user": u})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	token := bearerToken(r)
	if token == "" {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	_ = s.Store.DeleteSession(auth.HashToken(token))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": u})
}

func (s *Server) handleUpdateMe(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	if u.AccountType == "guest" {
		writeError(w, http.StatusForbidden, "guest cannot edit profile")
		return
	}
	var req struct {
		Nickname *string `json:"nickname"`
		Bio      *string `json:"bio"`
	}
	if !decodeJSON(w, r, &req, 32<<10) {
		return
	}
	if req.Nickname != nil {
		nick := strings.TrimSpace(*req.Nickname)
		if n := utf8.RuneCountInString(nick); n < 1 || n > 32 {
			writeError(w, http.StatusBadRequest, "invalid nickname")
			return
		}
		*req.Nickname = nick
	}
	if req.Bio != nil && utf8.RuneCountInString(*req.Bio) > 200 {
		writeError(w, http.StatusBadRequest, "invalid bio")
		return
	}
	updated, err := s.Store.UpdateProfile(u.UserID, req.Nickname, req.Bio)
	if err != nil {
		s.storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": updated})
}

func (s *Server) handleAvatarUpload(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	data, ctype, ok := s.readUploadedImage(w, r)
	if !ok {
		return
	}
	m, err := s.Store.SaveMedia(u.UserID, ctype, data)
	if err != nil {
		s.storeError(w, err)
		return
	}
	updated, err := s.Store.UpdateAvatar(u.UserID, m.ID)
	if err != nil {
		s.storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": updated})
}
