package httpapi

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"obrt/internal/portal"
	"obrt/internal/portal/auth"
	"obrt/internal/portal/store"
)

// Server serves the portal HTTP API and WebSocket endpoint.
type Server struct {
	Store   *store.Store
	Cfg     portal.Config
	Hub     *Hub
	limiter *rateLimiter
	mux     *http.ServeMux
}

type ctxKey string

const adminCtxKey ctxKey = "portal-admin"

// New creates a Server and registers all routes.
func New(st *store.Store, cfg portal.Config) *Server {
	if cfg.MaxMediaBytes <= 0 {
		cfg.MaxMediaBytes = 4 << 20
	}
	if cfg.SessionTTL <= 0 {
		cfg.SessionTTL = 30 * 24 * time.Hour
	}
	if cfg.AdminSessionTTL <= 0 {
		cfg.AdminSessionTTL = 7 * 24 * time.Hour
	}
	if cfg.TicketRateWindow <= 0 {
		cfg.TicketRateWindow = time.Hour
	}
	if cfg.LoginFailWindow <= 0 {
		cfg.LoginFailWindow = 15 * time.Minute
	}
	if cfg.MediaDir != "" {
		if err := st.SetMediaDir(cfg.MediaDir); err != nil {
			log.Printf("portal: media dir setup failed: %v", err)
		}
	}
	if admins, err := st.ListAdmins(); err == nil && len(admins) == 0 {
		// The initial password comes from PORTAL_ADMIN_INITIAL_PASSWORD. If unset, generate a
		// random one and print a one-time bootstrap hint instead of using a weak default.
		pw := cfg.AdminInitialPassword
		generated := false
		if pw == "" {
			if id, err := auth.NewID(12); err == nil {
				pw = id
				generated = true
			} else {
				log.Printf("portal: failed to generate bootstrap admin password: %v", err)
			}
		}
		if pw != "" {
			hash, err := auth.HashPassword(pw)
			if err != nil {
				log.Printf("portal: bootstrap admin hash failed: %v", err)
			} else if created, err := st.EnsureDefaultAdmin("admin", hash); err != nil {
				log.Printf("portal: default admin creation failed: %v", err)
			} else if created && generated {
				log.Printf("portal: PORTAL_ADMIN_INITIAL_PASSWORD is unset; generated one-time password for admin (shown once): %s", pw)
			}
		}
	}
	s := &Server{
		Store:   st,
		Cfg:     cfg,
		Hub:     NewHub(),
		limiter: newRateLimiter(),
		mux:     http.NewServeMux(),
	}
	s.routes()
	return s
}

func sameOriginAllowed(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	originURL, err := url.Parse(origin)
	if err != nil || originURL.Host == "" {
		return false
	}
	return strings.EqualFold(originURL.Host, r.Host)
}

func securityHeaders(w http.ResponseWriter, path string) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
	h.Set("Permissions-Policy", "geolocation=(), microphone=(), camera=()")
	if strings.HasPrefix(path, "/api/v1/admin/") {
		h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; base-uri 'none'")
	}
}

// Handler returns the wrapped HTTP handler with admin API auth enforcement.
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("portal: recovered panic on %s", r.URL.Path)
				writeError(w, http.StatusInternalServerError, "internal server error")
			}
		}()
		securityHeaders(w, r.URL.Path)
		if origin := r.Header.Get("Origin"); origin != "" {
			if sameOriginAllowed(r) {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Set("Access-Control-Allow-Credentials", "true")
			}
			w.Header().Add("Vary", "Origin")
			if r.Method == http.MethodOptions {
				if !sameOriginAllowed(r) {
					writeError(w, http.StatusForbidden, "origin not allowed")
					return
				}
				w.Header().Set("Access-Control-Allow-Methods", "GET,POST,PATCH,DELETE,OPTIONS")
				w.Header().Set("Access-Control-Allow-Headers", "Authorization,Content-Type,X-Community-Token,X-CSRF-Token,X-Portal-Key,X-Announce-Token")
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		if s.Cfg.APIRateLimit > 0 && strings.HasPrefix(r.URL.Path, "/api/") && r.URL.Path != "/api/v1/community/ws" {
			account := ""
			if tok := bearerToken(r); tok != "" {
				account = auth.HashToken(tok)
				if len(account) > 16 {
					account = account[:16]
				}
			}
			key := "api:" + clientIP(r) + ":" + account + ":" + r.Method + ":" + r.URL.Path
			if !s.limiter.allow(key, s.Cfg.APIRateLimit, time.Minute) {
				writeError(w, http.StatusTooManyRequests, "rate limit exceeded")
				return
			}
		}
		announceOnly := r.URL.Path == "/api/v1/admin/broadcast-announcement" &&
			s.Cfg.AnnounceToken != "" &&
			subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Announce-Token")), []byte(s.Cfg.AnnounceToken)) == 1
		if strings.HasPrefix(r.URL.Path, "/api/v1/admin/") && r.URL.Path != "/api/v1/admin/login" && !announceOnly {
			admin, err := s.authenticateAdmin(r)
			if err != nil {
				if errors.Is(err, errAdminCSRF) {
					writeError(w, http.StatusForbidden, "invalid csrf token")
					return
				}
				if errors.Is(err, store.ErrForbidden) {
					writeError(w, http.StatusForbidden, "forbidden")
					return
				}
				writeError(w, http.StatusUnauthorized, "admin authentication required")
				return
			}
			r = r.WithContext(context.WithValue(r.Context(), adminCtxKey, admin))
		}
		s.mux.ServeHTTP(w, r)
	})
}

func (s *Server) routes() {
	m := s.mux
	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})
	m.HandleFunc("GET /media/{id}", s.handleMedia)

	// Tickets public/admin endpoints.
	m.HandleFunc("POST /api/v1/tickets", s.handleTicketCreate)
	m.HandleFunc("GET /api/v1/tickets/{id}", s.handleTicketGet)
	m.HandleFunc("POST /api/v1/tickets/{id}/replies", s.handleTicketReply)
	m.HandleFunc("GET /api/v1/tickets", s.handleTicketList)
	m.HandleFunc("PATCH /api/v1/tickets/{id}", s.handleTicketPatch)

	// Community auth and profile.
	m.HandleFunc("POST /api/v1/community/auth/register", s.handleRegister)
	m.HandleFunc("POST /api/v1/community/auth/login", s.handleLogin)
	m.HandleFunc("POST /api/v1/community/auth/guest", s.handleGuest)
	m.HandleFunc("POST /api/v1/community/auth/logout", s.handleLogout)
	m.HandleFunc("GET /api/v1/community/me", s.handleMe)
	m.HandleFunc("PATCH /api/v1/community/me", s.handleUpdateMe)
	m.HandleFunc("POST /api/v1/community/me/avatar", s.handleAvatarUpload)

	// Channels/posts/replies/likes/follows.
	m.HandleFunc("GET /api/v1/community/channels", s.handleChannels)
	m.HandleFunc("GET /api/v1/community/channels/{id}/posts", s.handleChannelPosts)
	m.HandleFunc("POST /api/v1/community/posts", s.handlePostCreate)
	m.HandleFunc("GET /api/v1/community/posts/{id}", s.handlePostGet)
	m.HandleFunc("PATCH /api/v1/community/posts/{id}", s.handlePostPatch)
	m.HandleFunc("DELETE /api/v1/community/posts/{id}", s.handlePostDelete)
	m.HandleFunc("POST /api/v1/community/posts/{id}/like", s.handleLike)
	m.HandleFunc("DELETE /api/v1/community/posts/{id}/like", s.handleLike)
	m.HandleFunc("GET /api/v1/community/posts/{id}/replies", s.handleRepliesList)
	m.HandleFunc("POST /api/v1/community/posts/{id}/replies", s.handleReplyCreate)
	m.HandleFunc("DELETE /api/v1/community/posts/{id}/replies/{replyId}", s.handleReplyDelete)
	m.HandleFunc("POST /api/v1/community/media", s.handleMediaUpload)
	m.HandleFunc("GET /api/v1/community/users/{bfid}", s.handleUserProfile)
	m.HandleFunc("POST /api/v1/community/users/{bfid}/follow", s.handleFollow)
	m.HandleFunc("DELETE /api/v1/community/users/{bfid}/follow", s.handleFollow)

	// Announcements, notifications, consent, telemetry, websocket.
	m.HandleFunc("GET /api/v1/community/announcements", s.handleAnnouncementsList)
	m.HandleFunc("POST /api/v1/community/announcements", s.handleAnnouncementPublish)
	m.HandleFunc("GET /api/v1/community/notifications", s.handleNotifications)
	m.HandleFunc("POST /api/v1/community/notifications/read", s.handleNotificationsRead)
	m.HandleFunc("GET /api/v1/community/consent", s.handleConsentGet)
	m.HandleFunc("POST /api/v1/community/consent", s.handleConsentSet)
	m.HandleFunc("POST /api/v1/community/telemetry", s.handleTelemetry)
	m.HandleFunc("GET /api/v1/community/ws", s.handleWS)

	// Admin panel UI is not served from the public portal; admin APIs only.

	// Admin API.
	m.HandleFunc("POST /api/v1/admin/login", s.handleAdminLogin)
	m.HandleFunc("POST /api/v1/admin/logout", s.handleAdminLogout)
	m.HandleFunc("GET /api/v1/admin/me", s.handleAdminMe)
	m.HandleFunc("GET /api/v1/admin/stats", s.handleAdminStats)
	m.HandleFunc("GET /api/v1/admin/users", s.handleAdminUsers)
	m.HandleFunc("GET /api/v1/admin/users/{bfid}", s.handleAdminUserGet)
	m.HandleFunc("PATCH /api/v1/admin/users/{bfid}", s.handleAdminUserPatch)
	m.HandleFunc("DELETE /api/v1/admin/users/{bfid}", s.handleAdminUserDelete)
	m.HandleFunc("POST /api/v1/admin/users/{bfid}/ban", s.handleAdminUserBan)
	m.HandleFunc("POST /api/v1/admin/users/{bfid}/unban", s.handleAdminUserUnban)
	m.HandleFunc("POST /api/v1/admin/users/{bfid}/mute", s.handleAdminUserMute)
	m.HandleFunc("POST /api/v1/admin/users/{bfid}/unmute", s.handleAdminUserUnmute)
	m.HandleFunc("POST /api/v1/admin/password", s.handleAdminChangePassword)
	m.HandleFunc("GET /api/v1/admin/admins", s.handleAdminAdminsList)
	m.HandleFunc("POST /api/v1/admin/admins", s.handleAdminAdminsCreate)
	m.HandleFunc("DELETE /api/v1/admin/admins/{id}", s.handleAdminAdminsDelete)
	m.HandleFunc("GET /api/v1/admin/channels", s.handleAdminChannelsList)
	m.HandleFunc("POST /api/v1/admin/channels", s.handleAdminChannelCreate)
	m.HandleFunc("PATCH /api/v1/admin/channels/{id}", s.handleAdminChannelPatch)
	m.HandleFunc("DELETE /api/v1/admin/channels/{id}", s.handleAdminChannelDelete)
	m.HandleFunc("GET /api/v1/admin/posts", s.handleAdminPosts)
	m.HandleFunc("PATCH /api/v1/admin/posts/{id}", s.handleAdminPostPatch)
	m.HandleFunc("DELETE /api/v1/admin/posts/{id}", s.handleAdminPostDelete)
	m.HandleFunc("POST /api/v1/admin/posts/{id}/replies", s.handleAdminPostReply)
	m.HandleFunc("GET /api/v1/admin/replies", s.handleAdminReplies)
	m.HandleFunc("DELETE /api/v1/admin/replies/{id}", s.handleAdminReplyDelete)
	m.HandleFunc("GET /api/v1/admin/tickets", s.handleAdminTickets)
	m.HandleFunc("GET /api/v1/admin/tickets/{id}", s.handleAdminTicketGet)
	m.HandleFunc("POST /api/v1/admin/tickets/{id}/replies", s.handleAdminTicketReply)
	m.HandleFunc("PATCH /api/v1/admin/tickets/{id}", s.handleAdminTicketPatch)
	m.HandleFunc("GET /api/v1/admin/announcements", s.handleAdminAnnouncements)
	m.HandleFunc("POST /api/v1/admin/announcements", s.handleAnnouncementPublish)
	m.HandleFunc("PATCH /api/v1/admin/announcements/{id}", s.handleAdminAnnouncementPatch)
	m.HandleFunc("DELETE /api/v1/admin/announcements/{id}", s.handleAdminAnnouncementDelete)
	m.HandleFunc("POST /api/v1/admin/broadcast-announcement", s.handleAnnouncementPublish)
	m.HandleFunc("GET /api/v1/admin/audit", s.handleAdminAudit)
}

// ---------------------------------------------------------------------------
// Helpers

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(true)
	_ = enc.Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": msg})
}

func (s *Server) storeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "not found")
	case errors.Is(err, store.ErrConflict):
		writeError(w, http.StatusConflict, "conflict")
	case errors.Is(err, store.ErrForbidden):
		writeError(w, http.StatusForbidden, "forbidden")
	case errors.Is(err, store.ErrValidation):
		writeError(w, http.StatusBadRequest, "invalid request")
	case errors.Is(err, store.ErrBFIDExhausted):
		writeError(w, http.StatusServiceUnavailable, "bfid pool exhausted")
	default:
		log.Printf("portal: internal error: %v", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
	}
}

// decodeJSON reads a size-limited JSON body. It writes an error response on failure.
func decodeJSON(w http.ResponseWriter, r *http.Request, dst any, max int64) bool {
	if max <= 0 {
		max = 1 << 20
	}
	r.Body = http.MaxBytesReader(w, r.Body, max)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
			return false
		}
		if errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, "request body required")
			return false
		}
		writeError(w, http.StatusBadRequest, "invalid json")
		return false
	}
	return true
}

func bearerToken(r *http.Request) string {
	// The panel proxy passes the community token via X-Community-Token.
	if v := r.Header.Get("X-Community-Token"); strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	authz := r.Header.Get("Authorization")
	if strings.HasPrefix(strings.ToLower(authz), "bearer ") {
		return strings.TrimSpace(authz[7:])
	}
	return ""
}

func clientIP(r *http.Request) string {
	if v := r.Header.Get("X-Forwarded-For"); v != "" {
		if idx := strings.IndexByte(v, ','); idx >= 0 {
			v = v[:idx]
		}
		if ip := strings.TrimSpace(v); ip != "" {
			return ip
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil {
		return host
	}
	return r.RemoteAddr
}

// currentUser resolves the community user from the request token.
func (s *Server) currentUser(r *http.Request) (*store.User, bool) {
	token := bearerToken(r)
	if token == "" {
		return nil, false
	}
	u, err := s.Store.GetUserBySession(auth.HashToken(token), time.Now().Unix())
	if err != nil {
		return nil, false
	}
	s.Store.TouchUser(u.UserID)
	return u, true
}

func (s *Server) requireUser(w http.ResponseWriter, r *http.Request) (*store.User, bool) {
	u, ok := s.currentUser(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return nil, false
	}
	return u, true
}

func (s *Server) requireAdminUser(w http.ResponseWriter, r *http.Request) (any, bool) {
	// placeholder retained for symmetry; admin auth is enforced in Handler wrapper.
	return nil, false
}

var errAdminCSRF = errors.New("invalid csrf token")

type adminPrincipal struct {
	ID          string
	Username    string
	Role        string
	System      bool
	ViaCookie   bool
	SessionHash string
}

func (s *Server) authenticateAdmin(r *http.Request) (*adminPrincipal, error) {
	now := time.Now().Unix()
	if token := bearerToken(r); token != "" {
		if s.Cfg.AdminToken != "" && subtle.ConstantTimeCompare([]byte(token), []byte(s.Cfg.AdminToken)) == 1 {
			return &adminPrincipal{ID: "token-admin", Username: "admin", Role: "superadmin", System: true}, nil
		}
		sess, err := s.Store.GetAdminSession(auth.HashToken(token), now)
		if err != nil {
			return nil, err
		}
		return &adminPrincipal{ID: sess.Admin.ID, Username: sess.Admin.Username, Role: sess.Admin.Role, SessionHash: sess.TokenHash}, nil
	}
	if c, err := r.Cookie("portal_admin_session"); err == nil && c.Value != "" {
		sess, err := s.Store.GetAdminSession(auth.HashToken(c.Value), now)
		if err != nil {
			return nil, err
		}
		mutating := r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions
		if mutating {
			got := r.Header.Get("X-CSRF-Token")
			if subtle.ConstantTimeCompare([]byte(got), []byte(sess.CSRF)) != 1 {
				return nil, errAdminCSRF
			}
		}
		return &adminPrincipal{ID: sess.Admin.ID, Username: sess.Admin.Username, Role: sess.Admin.Role, ViaCookie: true, SessionHash: sess.TokenHash}, nil
	}
	return nil, store.ErrNotFound
}

func adminFrom(r *http.Request) *adminPrincipal {
	v, _ := r.Context().Value(adminCtxKey).(*adminPrincipal)
	return v
}

func (s *Server) authorizeAnnounce(r *http.Request) bool {
	if admin, err := s.authenticateAdmin(r); err == nil && admin != nil {
		return true
	}
	token := r.Header.Get("X-Announce-Token")
	if token != "" && s.Cfg.AnnounceToken != "" && subtle.ConstantTimeCompare([]byte(token), []byte(s.Cfg.AnnounceToken)) == 1 {
		return true
	}
	return false
}

func hashCompare(a, b string) bool {
	ha := sha256.Sum256([]byte(a))
	hb := sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(ha[:], hb[:]) == 1
}

func parsePageParams(r *http.Request) (page, limit int) {
	page = 1
	limit = 20
	if v := r.URL.Query().Get("page"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			page = n
		}
	}
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > 20 {
		limit = 20
	}
	return page, limit
}

func totalPages(total, limit int) int {
	if total <= 0 || limit <= 0 {
		return 0
	}
	return (total + limit - 1) / limit
}

// emit persists and broadcasts a realtime event.
func (s *Server) emit(typ string, data any, audienceUserID string) {
	ev, err := s.Store.AddEvent(typ, data, audienceUserID)
	if err != nil {
		log.Printf("portal: event insert failed: %v", err)
		return
	}
	s.Hub.Publish(ev)
}

// notify creates a notification and emits notification.created to the user.
func (s *Server) notify(userID, typ string, payload any) {
	n, err := s.Store.Notify(userID, typ, payload)
	if err != nil {
		return
	}
	s.emit("notification.created", n, userID)
}

// rateLimiter is a small in-memory sliding-window limiter.
type rateLimiter struct {
	mu     sync.Mutex
	events map[string][]time.Time
}

func newRateLimiter() *rateLimiter {
	return &rateLimiter{events: make(map[string][]time.Time)}
}

func (l *rateLimiter) prune(key string, window time.Duration, now time.Time) []time.Time {
	cutoff := now.Add(-window)
	list := l.events[key]
	kept := list[:0]
	for _, t := range list {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) == 0 {
		delete(l.events, key)
		return nil
	}
	l.events[key] = kept
	return kept
}

func (l *rateLimiter) blocked(key string, limit int, window time.Duration) bool {
	if limit <= 0 {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.prune(key, window, time.Now())) >= limit
}

func (l *rateLimiter) allow(key string, limit int, window time.Duration) bool {
	if limit <= 0 {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	list := l.prune(key, window, now)
	if len(list) >= limit {
		return false
	}
	l.events[key] = append(list, now)
	return true
}

func (l *rateLimiter) add(key string, window time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	list := l.prune(key, window, now)
	l.events[key] = append(list, now)
}

func (l *rateLimiter) reset(key string) {
	l.mu.Lock()
	delete(l.events, key)
	l.mu.Unlock()
}

// sniffImageType validates magic bytes for allowed image types.
func sniffImageType(data []byte) string {
	if len(data) >= 8 && data[0] == 0x89 && data[1] == 0x50 && data[2] == 0x4E && data[3] == 0x47 && data[4] == 0x0D && data[5] == 0x0A && data[6] == 0x1A && data[7] == 0x0A {
		return "image/png"
	}
	if len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF {
		return "image/jpeg"
	}
	if len(data) >= 12 && string(data[0:4]) == "RIFF" && string(data[8:12]) == "WEBP" {
		return "image/webp"
	}
	return ""
}

func hexIDValid(id string) bool {
	if len(id) < 8 || len(id) > 64 {
		return false
	}
	for _, c := range id {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func nowUnix() int64 { return time.Now().Unix() }
