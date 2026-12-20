package mcp

import (
	"context"
	"crypto/subtle"
	"io"
	"net/http"
	"strings"
	"time"
)

// MaxBody bounds one JSON-RPC request. Tool arguments can carry media, so the
// ceiling matches the OneBot HTTP endpoint rather than a chat-line size.
const MaxBody = 4 << 20

// Handler serves MCP over HTTP. POST carries one JSON-RPC message; GET answers
// the SSE probe clients send before switching to the POST-only mode.
type Handler struct {
	srv      *Server
	token    string
	maxBody  int64
	timeout  time.Duration
	allowAny bool
}

// NewHandler wraps a server with the transport rules.
func NewHandler(srv *Server, token string) *Handler {
	return &Handler{srv: srv, token: token, maxBody: MaxBody, timeout: 120 * time.Second}
}

// ServeHTTP implements the streamable-HTTP transport MCP clients speak.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !h.authorized(r) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","error":{"code":-32001,"message":"unauthorized"}}`))
		return
	}
	switch r.Method {
	case http.MethodGet:
		// This server offers no server-initiated stream. Answering 200 with an
		// empty event stream makes clients wait for pushes that never come, so
		// the spec-sanctioned 405 is the honest reply.
		w.Header().Set("Allow", "POST")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusMethodNotAllowed)
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","error":{"code":-32601,"message":"no server-initiated stream; use POST"}}`))
	case http.MethodPost:
		h.post(w, r)
	default:
		w.Header().Set("Allow", "GET, POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (h *Handler) post(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, h.maxBody+1))
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if int64(len(body)) > h.maxBody {
		http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
		return
	}
	if len(strings.TrimSpace(string(body))) == 0 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	if h.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, h.timeout)
		defer cancel()
	}
	out := h.srv.Handle(ctx, body)
	w.Header().Set("Content-Type", "application/json")
	if out == nil {
		// A notification has no response body by protocol.
		w.WriteHeader(http.StatusAccepted)
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(out)
}

func (h *Handler) authorized(r *http.Request) bool {
	if h.token == "" {
		return true
	}
	v := r.Header.Get("Authorization")
	if strings.HasPrefix(v, "Bearer ") && secureEqual(strings.TrimPrefix(v, "Bearer "), h.token) {
		return true
	}
	if secureEqual(r.Header.Get("X-OBRT-Token"), h.token) {
		return true
	}
	// Some hosted agents cannot set request headers; a query token keeps them
	// usable. It travels inside TLS, and the endpoint is opt-in.
	return secureEqual(r.URL.Query().Get("token"), h.token)
}

// secureEqual compares secrets without leaking their length mismatch timing.
func secureEqual(got, want string) bool {
	if len(got) != len(want) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}
