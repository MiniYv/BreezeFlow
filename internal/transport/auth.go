package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	"obrt/internal/model"
	"obrt/internal/netsec"
)

type Backend interface {
	ExecuteJSON(ctx context.Context, raw []byte) model.ActionResult
	Subscribe(buf int) (<-chan []byte, func())
	// SubscribeFormat subscribes with an explicit render style so each endpoint
	// can receive array or CQ-string events independently.
	SubscribeFormat(buf int, format string) (<-chan []byte, func())
	LifecycleFrame(subType string) []byte
	SelfID() int64
	StatusTuple() (online, good bool, uptimeSec int64)
}

const (
	StatusOK       = "ok"
	StatusDown     = "down"
	StatusDisabled = "disabled"
)

type AdapterStatus struct {
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail"`
}

func authorized(r *http.Request, token string) bool {
	if token == "" {
		return true
	}
	if v := strings.TrimSpace(r.Header.Get("Authorization")); v != "" {
		parts := strings.SplitN(v, " ", 2)
		if len(parts) == 2 {
			scheme := strings.ToLower(strings.TrimSpace(parts[0]))
			if scheme == "bearer" || scheme == "token" {
				if netsec.VerifyAccessToken(strings.TrimSpace(parts[1]), token) {
					return true
				}
			}
		}
		if netsec.VerifyAccessToken(v, token) {
			return true
		}
	}
	if v := r.URL.Query().Get("access_token"); v != "" {
		if netsec.VerifyAccessToken(v, token) {
			return true
		}
	}
	return false
}

func isLoopback(host string) bool {
	host = strings.Trim(strings.TrimSpace(strings.ToLower(host)), "[]")
	switch host {
	case "", "127.0.0.1", "localhost", "::1":
		return true
	}
	return strings.HasPrefix(host, "127.")
}

// isAllowedOrigin allows non-browser requests (no Origin) and loopback origins
// when no access token is configured, blocking cross-site browser requests.
func isAllowedOrigin(origin string) bool {
	origin = strings.TrimSpace(origin)
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return false
	}
	return isLoopback(u.Hostname())
}

// safeURLForLog strips query parameters, fragments, and userinfo so credentials
// or access tokens embedded in a URL never leak into logs or status strings.
func safeURLForLog(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		if idx := strings.IndexAny(raw, "?#"); idx >= 0 {
			return raw[:idx]
		}
		return raw
	}
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}

// extractEcho reads the top-level "echo" field from a JSON object payload.
func extractEcho(raw []byte) json.RawMessage {
	var probe struct {
		Echo json.RawMessage `json:"echo"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return nil
	}
	trimmed := bytes.TrimSpace(probe.Echo)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	return trimmed
}
