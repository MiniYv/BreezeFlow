package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"obrt/internal/model"
	"obrt/internal/obs"
)

const (
	// DefaultHTTPMaxBody bounds inbound OneBot HTTP request bodies to 10 MiB.
	DefaultHTTPMaxBody int64 = 10 << 20
)

type HTTPConfig struct {
	Host        string
	Port        int
	Path        string
	AccessToken string
	MaxBody     int64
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
		cfg.MaxBody = DefaultHTTPMaxBody
	}
	if log != nil {
		log = log.Scope("onebot.http")
	}
	return &HTTPServer{cfg: cfg, be: be, log: log, status: StatusDisabled}
}

func (h *HTTPServer) Addr() string { return net.JoinHostPort(h.cfg.Host, fmt.Sprint(h.cfg.Port)) }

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
	h.srv = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 15 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       60 * time.Second,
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
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	if !pathMatches(r.URL.Path, h.cfg.Path) {
		writeJSON(w, http.StatusNotFound, model.Fail(model.RetUnknownAction, "not found"))
		return
	}
	if h.cfg.AccessToken == "" && !isAllowedOrigin(r.Header.Get("Origin")) {
		writeJSON(w, http.StatusForbidden, model.Fail(model.RetUnauthorized, "forbidden origin"))
		return
	}
	if !authorized(r, h.cfg.AccessToken) {
		writeJSON(w, http.StatusUnauthorized, model.Fail(model.RetUnauthorized, "unauthorized"))
		return
	}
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
			w.Header().Set("Connection", "close")
			writeJSON(w, http.StatusRequestEntityTooLarge, model.Fail(model.RetBadRequest, "body too large"))
			return
		}
		if isFormURLEncoded(r.Header.Get("Content-Type")) {
			encoded, ferr := encodeFormAction(pathAction, body)
			if ferr != nil {
				writeJSON(w, http.StatusOK, model.Fail(model.RetBadRequest, "invalid form body: %v", ferr))
				return
			}
			h.execute(w, r, encoded)
			return
		}
		if pathAction != "" && !hasActionField(body) {
			wrapped, werr := wrapPathAction(pathAction, body)
			if werr != nil {
				writeJSON(w, http.StatusOK, model.Fail(model.RetBadRequest, "invalid json: %v", werr))
				return
			}
			body = wrapped
		}
		h.execute(w, r, body)
	default:
		writeJSON(w, http.StatusMethodNotAllowed, model.Fail(model.RetBadRequest, "method not allowed"))
	}
}

func (h *HTTPServer) execute(w http.ResponseWriter, r *http.Request, body []byte) {
	res := h.be.ExecuteJSON(r.Context(), body)
	if len(res.Echo) == 0 {
		if echo := extractEcho(body); len(echo) > 0 {
			res = res.WithEcho(echo)
		}
	}
	writeJSON(w, http.StatusOK, res)
}

func encodedQueryAction(action string, r *http.Request) []byte {
	params := map[string]any{}
	var echo string
	hasEcho := false
	for k, v := range r.URL.Query() {
		if k == "action" || k == "access_token" {
			continue
		}
		if k == "echo" {
			if len(v) > 0 && v[0] != "" {
				echo = v[0]
				hasEcho = true
			}
			continue
		}
		if len(v) > 0 {
			params[k] = v[0]
		}
	}
	payload := map[string]any{"action": action, "params": params}
	if hasEcho {
		payload["echo"] = echo
	}
	raw, _ := json.Marshal(payload)
	return raw
}

func isFormURLEncoded(contentType string) bool {
	if strings.TrimSpace(contentType) == "" {
		return false
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return false
	}
	return strings.EqualFold(mediaType, "application/x-www-form-urlencoded")
}

// encodeFormAction converts an application/x-www-form-urlencoded OneBot v11
// request into the standard JSON action envelope while preserving echo.
func encodeFormAction(pathAction string, body []byte) ([]byte, error) {
	vals, err := url.ParseQuery(string(body))
	if err != nil {
		return nil, err
	}
	action := strings.TrimSpace(vals.Get("action"))
	if action == "" {
		action = pathAction
	}
	params := map[string]any{}
	paramsExpanded := false
	if rawParams := strings.TrimSpace(vals.Get("params")); rawParams != "" && strings.HasPrefix(rawParams, "{") {
		var nested map[string]any
		if json.Unmarshal([]byte(rawParams), &nested) == nil && nested != nil {
			for k, v := range nested {
				params[k] = v
			}
			paramsExpanded = true
		}
	}
	var echo string
	hasEcho := false
	for k, v := range vals {
		if len(v) == 0 {
			continue
		}
		switch k {
		case "action", "access_token":
			continue
		case "echo":
			if v[0] != "" {
				echo = v[0]
				hasEcho = true
			}
			continue
		case "params":
			if paramsExpanded {
				continue
			}
		}
		val := v[0]
		if k == "message" {
			trimmed := strings.TrimSpace(val)
			if strings.HasPrefix(trimmed, "[") && json.Valid([]byte(trimmed)) {
				var segs []map[string]any
				if json.Unmarshal([]byte(trimmed), &segs) == nil {
					params[k] = json.RawMessage(trimmed)
					continue
				}
			}
		}
		params[k] = val
	}
	payload := map[string]any{"action": action, "params": params}
	if hasEcho {
		payload["echo"] = echo
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return raw, nil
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
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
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

// wrapPathAction turns a bare params object into the action request shape while
// preserving any top-level echo field.
func wrapPathAction(action string, body []byte) ([]byte, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		raw, _ := json.Marshal(map[string]any{"action": action, "params": map[string]any{}})
		return raw, nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return nil, err
	}
	if obj == nil {
		obj = map[string]json.RawMessage{}
	}
	var echo json.RawMessage
	if rawEcho, ok := obj["echo"]; ok {
		e := bytes.TrimSpace(rawEcho)
		if len(e) > 0 && !bytes.Equal(e, []byte("null")) {
			echo = e
		}
		delete(obj, "echo")
	}
	// If the caller already wrapped params inside {"params": {...}}, unwrap it
	// rather than double-nesting under params.params.
	var params any = obj
	if len(obj) == 1 {
		if rawParams, ok := obj["params"]; ok {
			var nested map[string]json.RawMessage
			if json.Unmarshal(rawParams, &nested) == nil && nested != nil {
				params = nested
			}
		}
	}
	payload := map[string]any{"action": action, "params": params}
	if len(echo) > 0 {
		payload["echo"] = echo
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return raw, nil
}
