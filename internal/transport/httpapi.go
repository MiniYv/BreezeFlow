package transport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"obrt/internal/manager/permission"
	"obrt/internal/model"
	"obrt/internal/obs"
)

type HTTPConfig struct {
	Host        string
	Port        int
	Path        string
	AccessToken string
	MaxBody     int64
	// Principal binding used for permission checks on every action.
	InstanceID        string
	ServerID          string
	PermissionGroupID string
}

type HTTPServer struct {
	cfg    HTTPConfig
	be     Backend
	log    *obs.Logger
	srv    *http.Server
	ln     net.Listener
	mu     sync.RWMutex
	status string
	detail string
}

func NewHTTP(cfg HTTPConfig, be Backend, log *obs.Logger) *HTTPServer {
	if cfg.Path == "" {
		cfg.Path = "/"
	}
	if cfg.MaxBody <= 0 {
		cfg.MaxBody = model.DefaultHTTPMaxBodyBytes
	}
	if cfg.InstanceID == "" {
		cfg.InstanceID = "default"
	}
	if cfg.ServerID == "" {
		cfg.ServerID = "http"
	}
	if cfg.PermissionGroupID == "" {
		cfg.PermissionGroupID = permission.DefaultGroupID
	}
	if log != nil {
		log = log.Scope("onebot.http")
	}
	return &HTTPServer{cfg: cfg, be: be, log: log, status: StatusDisabled}
}

func (h *HTTPServer) Addr() string { return net.JoinHostPort(h.cfg.Host, fmt.Sprint(h.cfg.Port)) }

func (h *HTTPServer) principal() model.Principal {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return endpointPrincipal(h.cfg.InstanceID, h.cfg.ServerID, h.cfg.PermissionGroupID)
}

// SetPermissionGroup rebinds this endpoint without restarting the listener; the
// next request is checked against the new group.
func (h *HTTPServer) SetPermissionGroup(groupID string) {
	if groupID == "" {
		groupID = permission.DefaultGroupID
	}
	h.mu.Lock()
	h.cfg.PermissionGroupID = groupID
	h.mu.Unlock()
}

// PermissionGroup reports the binding currently enforced on requests.
func (h *HTTPServer) PermissionGroup() string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.cfg.PermissionGroupID
}

func (h *HTTPServer) Start() error {
	if h.cfg.Port == 0 {
		h.cfg.Port = 3000
	}
	ln, err := net.Listen("tcp", h.Addr())
	if err != nil {
		h.setStatus(StatusDown, "listen failed: "+err.Error())
		return fmt.Errorf("transport: http listen %s: %w", h.Addr(), err)
	}
	h.ln = ln
	mux := http.NewServeMux()
	mux.HandleFunc("/", h.handle)
	// The body of an action is a small JSON frame, so the request side can be
	// bounded. The write side is left open on purpose: a media send may run for
	// the whole command timeout, and a write deadline would cut the reply off.
	h.srv = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       60 * time.Second,
		IdleTimeout:       90 * time.Second,
	}
	h.setStatus(StatusOK, "listening "+ln.Addr().String())
	if h.log != nil {
		h.log.Infof("listening %s path=%s", ln.Addr(), h.cfg.Path)
	}
	go func() {
		if serr := h.srv.Serve(ln); serr != nil && !errors.Is(serr, http.ErrServerClosed) {
			h.setStatus(StatusDown, "serve failed: "+serr.Error())
			if h.log != nil {
				h.log.Errorf("serve failed: %v", serr)
			}
		}
	}()
	return nil
}

func (h *HTTPServer) Stop(ctx context.Context) error {
	h.setStatus(StatusDisabled, "stopped")
	if h.srv == nil {
		return nil
	}
	return h.srv.Shutdown(ctx)
}

func (h *HTTPServer) Status() AdapterStatus {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return AdapterStatus{Kind: "http", Name: "onebot-http", Status: h.status, Detail: h.detail}
}

func (h *HTTPServer) setStatus(status, detail string) {
	h.mu.Lock()
	h.status = status
	h.detail = detail
	h.mu.Unlock()
}

func (h *HTTPServer) handle(w http.ResponseWriter, r *http.Request) {
	if !pathMatches(r.URL.Path, h.cfg.Path) {
		writeJSON(w, http.StatusNotFound, model.Fail(model.RetUnknownAction, "not found"))
		return
	}
	if !authorized(r, h.cfg.AccessToken) {
		writeJSON(w, http.StatusUnauthorized, model.Fail(model.RetUnauthorized, "unauthorized"))
		return
	}
	r = r.WithContext(model.WithPrincipal(r.Context(), h.principal()))
	// Path-style OneBot: POST /get_status is the same call as POST / with an
	// action field, and many clients (status cards, SDKs) only use this form.
	pathAction := actionFromPath(r.URL.Path, h.cfg.Path)
	switch r.Method {
	case http.MethodGet:
		if action := r.URL.Query().Get("action"); action != "" {
			h.execute(w, r, encodedQueryAction(action, r))
			return
		}
		if pathAction != "" {
			h.execute(w, r, encodedQueryAction(pathAction, r))
			return
		}
		writeJSON(w, http.StatusOK, model.OK(map[string]any{"online": true}))
	case http.MethodPost:
		body, err := io.ReadAll(io.LimitReader(r.Body, h.cfg.MaxBody+1))
		if err != nil {
			writeJSON(w, http.StatusBadRequest, model.Fail(model.RetBadRequest, "read body: %v", err))
			return
		}
		if int64(len(body)) > h.cfg.MaxBody {
			writeJSON(w, http.StatusRequestEntityTooLarge, model.Fail(model.RetBadRequest, "body too large"))
			return
		}
		if pathAction != "" && !hasActionField(body) {
			body = wrapPathAction(pathAction, body)
		}
		h.execute(w, r, body)
	default:
		writeJSON(w, http.StatusMethodNotAllowed, model.Fail(model.RetBadRequest, "method not allowed"))
	}
}

func (h *HTTPServer) execute(w http.ResponseWriter, r *http.Request, body []byte) {
	res := h.be.ExecuteJSON(r.Context(), body)
	writeJSON(w, http.StatusOK, res)
}

func encodedQueryAction(action string, r *http.Request) []byte {
	params := map[string]any{}
	for k, v := range r.URL.Query() {
		if k == "action" || k == "access_token" {
			continue
		}
		if len(v) > 0 {
			params[k] = v[0]
		}
	}
	raw, _ := json.Marshal(map[string]any{"action": action, "params": params})
	return raw
}

func pathMatches(actual, configured string) bool {
	configured = strings.TrimSuffix(configured, "/")
	if configured == "" {
		return true
	}
	return actual == configured || actual == configured+"/"
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

// actionFromPath returns the action named by the request path, if any.
func actionFromPath(actual, configured string) string {
	configured = strings.TrimSuffix(configured, "/")
	rest := strings.TrimPrefix(actual, configured)
	rest = strings.Trim(rest, "/")
	if rest == "" || strings.Contains(rest, "/") {
		return ""
	}
	return rest
}

func hasActionField(body []byte) bool {
	var probe struct {
		Action string `json:"action"`
	}
	if json.Unmarshal(body, &probe) != nil {
		return false
	}
	return probe.Action != ""
}

// wrapPathAction turns a bare params object into the action request shape.
func wrapPathAction(action string, body []byte) []byte {
	params := map[string]any{}
	if len(body) > 0 {
		if err := json.Unmarshal(body, &params); err != nil {
			params = map[string]any{}
		}
	}
	raw, _ := json.Marshal(map[string]any{"action": action, "params": params})
	return raw
}
