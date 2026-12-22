package transport

import (
	"context"
	"net/http"
	"strings"

	"obrt/internal/model"
)

// ProtocolV11 and ProtocolV12 are the two wire shapes an endpoint may speak.
const (
	ProtocolV11 = "11"
	ProtocolV12 = "12"
)

// normalizeProtocol keeps V11 as the default for an unset or unknown value.
func normalizeProtocol(p string) string {
	if p == ProtocolV12 {
		return ProtocolV12
	}
	return ProtocolV11
}

type Backend interface {
	ExecuteJSON(ctx context.Context, raw []byte) model.ActionResult
	// ExecuteV12JSON answers one OneBot 12 action request and returns the
	// response bytes; V12 keeps its own retcodes and envelope.
	ExecuteV12JSON(ctx context.Context, raw []byte) []byte
	Subscribe(buf int) (<-chan []byte, func())
	// SubscribeFormat subscribes with an explicit render style so each endpoint
	// can receive array or CQ-string events independently.
	SubscribeFormat(buf int, format string) (<-chan []byte, func())
	// SubscribeStyle subscribes for one protocol version and render style.
	SubscribeStyle(buf int, protocol, format string) (<-chan []byte, func())
	LifecycleFrame(protocol, subType string) []byte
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
	if v := r.Header.Get("Authorization"); v != "" {
		parts := strings.SplitN(v, " ", 2)
		if len(parts) == 2 {
			scheme := strings.ToLower(strings.TrimSpace(parts[0]))
			if scheme == "bearer" || scheme == "token" {
				if strings.TrimSpace(parts[1]) == token {
					return true
				}
			}
		}
	}
	if v := r.URL.Query().Get("access_token"); v == token {
		return true
	}
	return false
}

func isLoopback(host string) bool {
	switch host {
	case "", "127.0.0.1", "localhost", "::1":
		return true
	}
	return strings.HasPrefix(host, "127.")
}
