package uiapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"obrt/internal/mcp"
	"obrt/internal/netsec"
	"obrt/internal/obs"
	"obrt/internal/ratelimit"
	"obrt/internal/ui"
)

type Config struct {
	Host    string
	Port    int
	Token   string
	// TokenPermanent explicitly marks whether Token is an operator-chosen
	// permanent secret (true) or a generated temporary token (false). When nil,
	// New infers temporary mode only for generated 64-char lowercase hex tokens.
	TokenPermanent *bool
	Version        string
	DataDir        string
	// ConfigPath lets the settings page persist a permanent token.
	ConfigPath string
	// SetToken replaces the panel secret at runtime; a nil means read-only.
	SetToken      func(token string) error
	MCPEnabled    bool
	MCPToken      string
	SetMCPEnabled func(enabled bool) error
	SetMCPToken   func(token string) error
	// LoginLimiter overrides the per-IP rate limiter for POST /api/login.
	// When nil, defaults to 5 failed attempts per 60s per client IP.
	LoginLimiter *ratelimit.Limiter
}

type tokenModeState struct {
	permanent bool
}

type Server struct {
	cfg              Config
	host             ui.Host
	log              *obs.Logger
	srv              *http.Server
	ln               net.Listener
	mu               sync.RWMutex
	status           string
	detail           string
	started          time.Time
	sess             *sessionStore
	tokenMode        tokenModeState
	loginLimiter     *ratelimit.Limiter
	ownsLoginLimiter bool
	assets           fs.FS
	dataDir          string
	mcpEnabled       bool
	mcpToken         string
}

func isGeneratedHexToken(tok string) bool {
	if len(tok) != 64 {
		return false
	}
	for i := 0; i < len(tok); i++ {
		c := tok[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func New(cfg Config, host ui.Host, log *obs.Logger) *Server {
	if cfg.Host == "" {
		cfg.Host = "127.0.0.1"
	}
	if log != nil {
		log = log.Scope("webui")
	}
	sess := newSessionStore(cfg.Token)
	generated := cfg.Token == ""
	if generated {
		cfg.Token = sess.currentToken()
	}
	permanent := false
	if cfg.TokenPermanent != nil {
		permanent = *cfg.TokenPermanent
	} else if !generated {
		permanent = !isGeneratedHexToken(cfg.Token)
	}
	limiter := cfg.LoginLimiter
	ownsLimiter := false
	if limiter == nil {
		limiter = ratelimit.New(ratelimit.Options{
			RatePerSecond: 5.0 / 60.0,
			BurstCapacity: 5,
			Jitter:        0,
			MaxBuckets:    2048,
			IdleTTL:       10 * time.Minute,
		})
		ownsLimiter = true
	}
	// Prime the cpu counters so the card's first paint is a real number.
	go warmCPU()
	return &Server{
		cfg: cfg, host: host, log: log, status: "disabled",
		started:          time.Now(),
		sess:             sess,
		tokenMode:        tokenModeState{permanent: permanent},
		loginLimiter:     limiter,
		ownsLoginLimiter: ownsLimiter,
		assets:           ui.Assets(),
		dataDir:          cfg.DataDir,
		mcpEnabled:       cfg.MCPEnabled,
		mcpToken:         cfg.MCPToken,
	}
}

func (s *Server) Addr() string { return net.JoinHostPort(s.cfg.Host, fmt.Sprint(s.cfg.Port)) }

// BindHost and BindPort expose what the panel was configured to listen on, so the
// startup log can enumerate the addresses users may actually reach.
func (s *Server) BindHost() string { return s.cfg.Host }
func (s *Server) BindPort() int    { return s.cfg.Port }

func (s *Server) Start() error {
	mux := http.NewServeMux()
	s.routes(mux)
	ln, err := net.Listen("tcp", s.Addr())
	if err != nil {
		s.setStatus("down", "listen failed: "+err.Error())
		return fmt.Errorf("uiapi: listen %s: %w", s.Addr(), err)
	}
	s.ln = ln
	s.srv = &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	s.setStatus("ok", "listening "+ln.Addr().String())
	go func() {
		if serr := s.srv.Serve(ln); serr != nil && !strings.Contains(serr.Error(), "closed") {
			s.setStatus("down", "serve failed: "+serr.Error())
			if s.log != nil {
				s.log.Errorf("serve failed: %v", serr)
			}
		}
	}()
	if s.log != nil {
		s.log.Infof("listening %s", ln.Addr())
	}
	return nil
}

func (s *Server) URL() string {
	addr := s.Addr()
	if s.ln != nil {
		addr = s.ln.Addr().String()
	}
	return "http://" + addr + "/"
}

func (s *Server) Token() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg.Token
}

// AdoptToken swaps the live secret and invalidates existing sessions atomically,
// so the new value takes effect without a restart. An empty value marks the
// panel to mint a temporary token on next start; the current token stays valid
// until then.
func (s *Server) AdoptToken(token string) {
	s.AdoptTokenWithMode(token, token != "")
}

// AdoptTokenWithMode updates the live token and explicitly sets whether it is permanent.
func (s *Server) AdoptTokenWithMode(token string, permanent bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.cfg.Token
	s.tokenMode.permanent = permanent
	if token != "" {
		s.cfg.Token = token
		if !netsec.ConstantTimeTokenEqual(token, old) {
			s.sess.rotateToken(token)
		}
	}
}

// TokenMode reports whether the panel is guarded by an operator-chosen secret.
func (s *Server) TokenMode() (permanent bool, preview string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	permanent = s.tokenMode.permanent
	p := s.cfg.Token
	if len(p) > 4 {
		preview = "..." + p[len(p)-4:]
	}
	return
}

func (s *Server) Stop(ctx context.Context) error {
	s.setStatus("disabled", "stopped")
	var err error
	if s.srv != nil {
		err = s.srv.Shutdown(ctx)
	}
	if s.ownsLoginLimiter && s.loginLimiter != nil {
		s.loginLimiter.Close()
	}
	return err
}

func (s *Server) Status() (string, string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.status, s.detail
}

func (s *Server) setStatus(status, detail string) {
	s.mu.Lock()
	s.status = status
	s.detail = detail
	s.mu.Unlock()
}

func (s *Server) routes(mux *http.ServeMux) {
	// MCP clients (DSH, Claude Desktop, Cursor) speak JSON-RPC at one path. The
	// adapter behind it reads the live action catalog, so no tool name is fixed
	// here.
	mux.Handle("POST /mcp", s.mcpHandler())
	mux.Handle("GET /mcp", s.mcpHandler())
	mux.HandleFunc("GET /api/health", s.handleHealth)
	mux.HandleFunc("GET /api/system", s.guard(s.handleSystem, false))
	mux.HandleFunc("POST /api/login", s.handleLogin)
	mux.HandleFunc("POST /api/logout", s.guard(s.handleLogout, false))

	mux.HandleFunc("GET /api/state", s.guard(s.handleState, false))
	mux.HandleFunc("GET /api/instances", s.guard(s.handleInstances, false))
	mux.HandleFunc("POST /api/instances", s.guard(s.handleCreateInstance, true))
	mux.HandleFunc("PATCH /api/instances/{id}", s.guard(s.handlePatchInstance, true))
	mux.HandleFunc("DELETE /api/instances/{id}", s.guard(s.handleDeleteInstance, true))
	mux.HandleFunc("POST /api/instances/{id}/restart", s.guard(s.handleRestartInstance, true))
	mux.HandleFunc("GET /api/instances/{id}/logs", s.guard(s.handleLogs, false))
	mux.HandleFunc("GET /api/instances/{id}/logs/stream", s.guard(s.handleLogStream, false))
	mux.HandleFunc("GET /api/instances/{id}/actions", s.guard(s.handleActionNames, false))
	mux.HandleFunc("GET /api/instances/{id}/screen/qr", s.guard(s.handleScreenQR, false))
	mux.HandleFunc("POST /api/instances/{id}/screen/click", s.guard(s.handleScreenClick, true))
	mux.HandleFunc("GET /api/instances/{id}/screen/state", s.guard(s.handleScreenState, false))
	mux.HandleFunc("POST /api/instances/{id}/action", s.guard(s.handleAction, true))
	mux.HandleFunc("GET /api/settings/token", s.guard(s.handleGetToken, false))
	mux.HandleFunc("POST /api/settings/token", s.guard(s.handleSetToken, true))
	mux.HandleFunc("GET /api/settings/mcp", s.guard(s.handleGetMCP, false))
	mux.HandleFunc("POST /api/settings/mcp", s.guard(s.handleSetMCP, true))
	mux.HandleFunc("GET /api/settings/mcp-token", s.guard(s.handleGetMCPToken, false))
	mux.HandleFunc("POST /api/settings/mcp-token", s.guard(s.handleSetMCPToken, true))
	mux.HandleFunc("GET /api/logs/level", s.guard(s.handleGetLevel, false))
	mux.HandleFunc("POST /api/logs/level", s.guard(s.handleSetLevel, true))

	mux.HandleFunc("GET /api/qq/scan", s.guard(s.handleQQScan, false))
	mux.HandleFunc("POST /api/qq/inject", s.guard(s.handleQQInject, true))
	mux.HandleFunc("POST /api/qq/detach", s.guard(s.handleQQDetach, true))
	mux.HandleFunc("GET /api/qq/avatar/{uin}", s.handleAvatar)

	mux.HandleFunc("GET /api/instances/{id}/servers", s.guard(s.handleServers, false))
	mux.HandleFunc("POST /api/instances/{id}/servers", s.guard(s.handleCreateServer, true))
	mux.HandleFunc("PATCH /api/instances/{id}/servers/{sid}", s.guard(s.handleUpdateServer, true))
	mux.HandleFunc("DELETE /api/instances/{id}/servers/{sid}", s.guard(s.handleDeleteServer, true))

	mux.HandleFunc("/", s.handleStatic)
}

func (s *Server) guard(next http.HandlerFunc, write bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sess, ok := s.sess.validate(r)
		if !ok {
			writeErr(w, http.StatusUnauthorized, "unauthorized", "")
			return
		}
		if write {
			if !netsec.ConstantTimeTokenEqual(r.Header.Get("X-OBRT-Token"), sess) {
				writeErr(w, http.StatusForbidden, "missing or invalid X-OBRT-Token", "")
				return
			}
		}
		next(w, r)
	}
}

// handleSystem answers the dashboard system card: one snapshot per call.
func (s *Server) handleSystem(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, collectSystem())
}
func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"version":   s.cfg.Version,
		"uptimeSec": int64(time.Since(s.started).Seconds()),
	})
}

func clientIPFromRequest(r *http.Request) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	clientIP := clientIPFromRequest(r)
	if s.loginLimiter != nil && !s.loginLimiter.TryAcquire(clientIP, 1) {
		retrySec := int(math.Ceil(s.loginLimiter.RetryAfter(clientIP, 1).Seconds()))
		if retrySec < 1 {
			retrySec = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(retrySec))
		writeErr(w, http.StatusTooManyRequests, "too many login attempts", fmt.Sprintf("retry after %ds", retrySec))
		return
	}
	var body struct {
		Token string `json:"token"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json", err.Error())
		return
	}
	sess, ok := s.sess.login(body.Token)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "invalid token", "")
		return
	}
	if s.loginLimiter != nil {
		s.loginLimiter.Refund(clientIP, 1)
	}
	http.SetCookie(w, &http.Cookie{
		// HttpOnly is off on purpose: the panel reads the session back as its CSRF
		// token, and the loopback-only listener keeps that safe.
		Name: "obrt_session", Value: sess, Path: "/", SameSite: http.SameSiteStrictMode,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "token": sess})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	s.sess.logout(r)
	http.SetCookie(w, &http.Cookie{Name: "obrt_session", Value: "", Path: "/", MaxAge: -1})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleStatic(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeErr(w, http.StatusNotFound, "not found", "")
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/")
	if path == "" {
		path = "index.html"
	}
	data, err := fs.ReadFile(s.assets, path)
	if err != nil {
		// Unknown client routes belong to the single page app: the router renders
		// the 404 view, so the shell is served instead of a bare error.
		if !strings.Contains(path, ".") {
			if shell, shellErr := fs.ReadFile(s.assets, "index.html"); shellErr == nil {
				path = "index.html"
				data, err = shell, nil
			}
		}
		if err != nil {
			writeErr(w, http.StatusNotFound, "not found", path)
			return
		}
	}
	switch {
	case strings.HasSuffix(path, ".html"):
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
	case strings.HasSuffix(path, ".js"):
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	case strings.HasSuffix(path, ".css"):
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
	default:
		w.Header().Set("Content-Type", "application/octet-stream")
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func loopbackRemote(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	if host == "::1" || host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func readJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	return dec.Decode(v)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg, detail string) {
	writeJSON(w, code, map[string]any{"error": msg, "detail": detail})
}

func randomToken() string {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf)
}

// mcpHandler wires the MCP server to the first enabled instance. The adapter
// asks the runtime for bf_list_actions on every discovery call, which is what
// keeps the tool surface in sync with the action registry.
func (s *Server) mcpHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.RLock()
		enabled := s.mcpEnabled
		token := s.mcpToken
		panelToken := s.cfg.Token
		s.mu.RUnlock()
		if !enabled {
			writeErr(w, http.StatusServiceUnavailable, "MCP service stopped", "Enable it in Settings to accept MCP requests.")
			return
		}
		if token == "" {
			token = strings.TrimSpace(os.Getenv("OBRT_MCP_TOKEN"))
		}
		if token == "" {
			token = panelToken
		}
		inner := mcp.NewHandler(mcp.New(mcp.NewOneBot(managerExecutor{s.host}, s.mcpInstance()), "breezeflow", s.cfg.Version), token)
		inner.ServeHTTP(w, r)
	})
}

// mcpInstance picks the instance tools are exposed for: the first one the host
// reports, so a renamed instance needs no configuration here.
func (s *Server) mcpInstance() string {
	views := s.host.Instances()
	if len(views) == 0 {
		return ""
	}
	return views[0].ID
}

// managerExecutor adapts the host to the MCP adapter's small interface.
type managerExecutor struct{ host ui.Host }

func (e managerExecutor) ExecuteAction(ctx context.Context, instanceID string, raw []byte) (map[string]any, error) {
	if instanceID == "" {
		return nil, errors.New("no instance available")
	}
	return e.host.Action(instanceID, raw)
}
