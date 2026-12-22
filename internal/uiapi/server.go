package uiapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"obrt/internal/manager/permission"
	"obrt/internal/mcp"
	"obrt/internal/model"
	"obrt/internal/obs"
	"obrt/internal/ui"
)

type Config struct {
	Host    string
	Port    int
	Token   string
	Version string
	DataDir string
	// ConfigPath lets the settings page persist a permanent token.
	ConfigPath string
	// SetToken replaces the panel secret at runtime; a nil means read-only.
	SetToken      func(token string) error
	MCPEnabled    bool
	MCPToken      string
	SetMCPEnabled func(enabled bool) error
	SetMCPToken   func(token string) error
}

type Server struct {
	cfg        Config
	host       ui.Host
	log        *obs.Logger
	srv        *http.Server
	ln         net.Listener
	mu         sync.RWMutex
	status     string
	detail     string
	started    time.Time
	sess       *sessionStore
	assets     fs.FS
	dataDir    string
	mcpEnabled bool
	mcpToken   string

	// scopeMu guards the panel's currently selected instance, the fallback the
	// MCP endpoint uses when a request carries no instanceId.
	scopeMu         sync.RWMutex
	currentInstance string
}

func New(cfg Config, host ui.Host, log *obs.Logger) *Server {
	if cfg.Host == "" {
		cfg.Host = "127.0.0.1"
	}
	if log != nil {
		log = log.Scope("webui")
	}
	// Prime the cpu counters so the card's first paint is a real number.
	go warmCPU()
	return &Server{
		cfg: cfg, host: host, log: log, status: "disabled",
		started:    time.Now(),
		sess:       newSessionStore(cfg.Token),
		assets:     ui.Assets(),
		dataDir:    cfg.DataDir,
		mcpEnabled: cfg.MCPEnabled,
		mcpToken:   cfg.MCPToken,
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
	// No WriteTimeout: the log stream keeps one response open for as long as the
	// panel is connected, and a write deadline would tear it down every interval.
	s.srv = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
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

// AdoptToken swaps the live secret and restarts the session store, so the new
// value takes effect without a restart. An empty value asks the next start for a
// freshly generated temporary token; the current one stays valid until then.
func (s *Server) AdoptToken(token string) {
	s.mu.Lock()
	old := s.cfg.Token
	if token != "" {
		s.cfg.Token = token
	}
	s.mu.Unlock()
	if token != "" && token != old {
		s.sess = newSessionStore(token)
	}
}

// TokenMode reports whether the panel is guarded by an operator-chosen secret.
func (s *Server) TokenMode() (permanent bool, preview string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	// A generated token is a long hex string; a chosen one is short by comparison.
	permanent = len(s.cfg.Token) < 48
	p := s.cfg.Token
	if len(p) > 4 {
		preview = "..." + p[len(p)-4:]
	}
	return
}

func (s *Server) Stop(ctx context.Context) error {
	s.setStatus("disabled", "stopped")
	if s.srv == nil {
		return nil
	}
	return s.srv.Shutdown(ctx)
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
	mux.HandleFunc("GET /api/scope/instance", s.guard(s.handleGetScopeInstance, false))
	mux.HandleFunc("POST /api/scope/instance", s.guard(s.handleSetScopeInstance, true))
	mux.HandleFunc("GET /api/registry/accounts", s.guard(s.handleRegistryAccounts, false))
	mux.HandleFunc("POST /api/registry/accounts", s.guard(s.handleAddRegistryAccount, true))
	mux.HandleFunc("PATCH /api/registry/accounts/{uin}", s.guard(s.handleSetRegistryAutoInject, true))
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

	mux.HandleFunc("GET /api/permissions/actions", s.guard(s.handlePermissionActions, false))
	mux.HandleFunc("GET /api/permissions/groups", s.guard(s.handlePermissionGroups, false))
	mux.HandleFunc("POST /api/permissions/groups", s.guard(s.handleCreatePermissionGroup, true))
	mux.HandleFunc("GET /api/permissions/groups/{id}", s.guard(s.handlePermissionGroup, false))
	mux.HandleFunc("PATCH /api/permissions/groups/{id}", s.guard(s.handleUpdatePermissionGroup, true))
	mux.HandleFunc("DELETE /api/permissions/groups/{id}", s.guard(s.handleDeletePermissionGroup, true))
	mux.HandleFunc("GET /api/event-filter", s.guard(s.handleEventFilter, false))
	mux.HandleFunc("PUT /api/event-filter", s.guard(s.handleSetEventFilter, true))
	mux.HandleFunc("POST /api/event-filter/entries", s.guard(s.handleAddEventFilterEntries, true))
	mux.HandleFunc("PATCH /api/event-filter/entries/{kind}/{uin}", s.guard(s.handleRenameEventFilterEntry, true))
	mux.HandleFunc("DELETE /api/event-filter/entries/{kind}/{uin}", s.guard(s.handleDeleteEventFilterEntry, true))
	mux.HandleFunc("POST /api/event-filter/refresh", s.guard(s.handleRefreshEventFilter, true))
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
		if !allowedOrigin(r) {
			writeErr(w, http.StatusForbidden, errMsgForbiddenOrigin, "")
			return
		}
		sess, ok := s.sess.validate(r)
		if !ok {
			writeErr(w, http.StatusUnauthorized, "unauthorized", "")
			return
		}
		if write {
			if r.Header.Get("X-OBRT-Token") != sess {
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

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if !allowedOrigin(r) {
		writeErr(w, http.StatusForbidden, errMsgForbiddenOrigin, "")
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

// mcpHandler wires the MCP server to the instance named by the request. The
// request body may carry an instanceId; when omitted, the panel's selected
// instance is used. With neither, the request is refused with a clear error.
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

		instanceID, scopeErr := s.mcpInstanceForRequest(r)
		if scopeErr != nil {
			writeErr(w, http.StatusBadRequest, scopeErr.Error(),
				"Pass instanceId in the JSON-RPC request or select an instance in the panel.")
			return
		}
		if instanceID == "" {
			// A GET probe with no instance at all: the MCP handler answers 405.
			instanceID = s.mcpFirstInstance()
		}

		groupID := s.mcpPermissionGroupID()
		// The principal keeps the live instance: total concurrency is counted per
		// QQ instance, while the endpoint policy is looked up as a shared key.
		principal := model.Principal{
			Protocol: model.ProtocolMCP, InstanceID: instanceID,
			EndpointID: permission.MCPEndpointID, PermissionGroupID: groupID,
		}
		core := mcp.New(mcp.NewOneBot(managerExecutor{s.host}, instanceID), "breezeflow", s.cfg.Version).
			WithGuard(mcpPermissionGuard{host: s.host, groupID: groupID})
		inner := mcp.NewHandler(core, token)
		inner.ServeHTTP(w, r.WithContext(model.WithPrincipal(r.Context(), principal)))
	})
}

// mcpInstanceForRequest resolves the instance an MCP request targets. The body's
// instanceId wins; otherwise the panel's current selection; otherwise an error.
// For a POST it also restores the body so the MCP handler can read it again.
func (s *Server) mcpInstanceForRequest(r *http.Request) (string, error) {
	if r.Method == http.MethodPost && r.Body != nil {
		body, err := io.ReadAll(io.LimitReader(r.Body, mcp.MaxBody+1))
		if err == nil {
			r.Body = io.NopCloser(bytes.NewReader(body))
			var probe struct {
				InstanceID string `json:"instanceId"`
			}
			if json.Unmarshal(body, &probe) == nil {
				if id := strings.TrimSpace(probe.InstanceID); id != "" {
					if !s.instanceExists(id) {
						return "", fmt.Errorf("instance %q not found", id)
					}
					return id, nil
				}
			}
		}
	}
	cur := s.CurrentInstance()
	if cur != "" {
		if s.instanceExists(cur) {
			return cur, nil
		}
		return "", fmt.Errorf("selected instance %q not found", cur)
	}
	// A single-account deployment keeps the pre-multi-account behaviour: the
	// only instance is the obvious target and needs no explicit scope.
	if views := s.host.Instances(); len(views) == 1 {
		return views[0].ID, nil
	}
	return "", errors.New("instance not specified")
}

// mcpFirstInstance is the fallback for a GET probe when nothing is selected.
func (s *Server) mcpFirstInstance() string {
	views := s.host.Instances()
	if len(views) == 0 {
		return ""
	}
	return views[0].ID
}

// SetCurrentInstance records the instance the panel currently shows. It is the
// fallback for MCP requests that omit instanceId. An empty id clears it.
func (s *Server) SetCurrentInstance(id string) error {
	if id != "" && !s.instanceExists(id) {
		return fmt.Errorf("instance %q not found", id)
	}
	s.scopeMu.Lock()
	s.currentInstance = id
	s.scopeMu.Unlock()
	return nil
}

// CurrentInstance returns the panel's selected instance, or "".
func (s *Server) CurrentInstance() string {
	s.scopeMu.RLock()
	defer s.scopeMu.RUnlock()
	return s.currentInstance
}

func (s *Server) instanceExists(id string) bool {
	if id == "" {
		return false
	}
	for _, v := range s.host.Instances() {
		if v.ID == id {
			return true
		}
	}
	return false
}

func (s *Server) handleGetScopeInstance(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"instanceId": s.CurrentInstance()})
}

func (s *Server) handleSetScopeInstance(w http.ResponseWriter, r *http.Request) {
	var body struct {
		InstanceID string `json:"instanceId"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json", err.Error())
		return
	}
	if err := s.SetCurrentInstance(body.InstanceID); err != nil {
		writeErr(w, http.StatusNotFound, err.Error(), "")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "instanceId": s.CurrentInstance()})
}

// managerExecutor adapts the host to the MCP adapter's small interface.
type managerExecutor struct{ host ui.Host }

// contextActionExecutor is implemented by the real manager; the context carries
// the MCP Principal so the execution layer enforces permission and limits.
type contextActionExecutor interface {
	ExecuteAction(ctx context.Context, instanceID string, raw []byte) (map[string]any, error)
}

func (e managerExecutor) ExecuteAction(ctx context.Context, instanceID string, raw []byte) (map[string]any, error) {
	if instanceID == "" {
		return nil, errors.New("no instance available")
	}
	if exec, ok := e.host.(contextActionExecutor); ok {
		return exec.ExecuteAction(ctx, instanceID, raw)
	}
	return e.host.Action(instanceID, raw)
}
