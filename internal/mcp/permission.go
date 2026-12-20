package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

// Guard is the per-request permission hook for MCP. Visibility filters
// tools/list; Authorize gates tools/call before the execution layer, which
// still rechecks permission, rate limits and concurrency.
type Guard interface {
	// Visible reports whether action may be listed for this request.
	Visible(ctx context.Context, action string) bool
	// Authorize returns nil when a call may reach the execution layer. Locked
	// local actions must always pass.
	Authorize(ctx context.Context, action string) error
}

// WithGuard attaches a permission guard; nil clears it.
func (s *Server) WithGuard(g Guard) *Server {
	s.guard = g
	return s
}

// guardFailure maps a guard error to the structured isError result body.
func guardFailure(err error) map[string]any {
	if errors.Is(err, ErrUnknownTool) {
		return map[string]any{"status": "failed", "error": "unknown_tool", "wording": "unknown tool"}
	}
	return map[string]any{
		"status": "failed", "error": "permission_denied", "retcode": 1403, "wording": err.Error(),
	}
}

// actionFailed reports whether an execution result is a failed action envelope.
func actionFailed(out map[string]any) bool {
	if out == nil {
		return false
	}
	if status, _ := out["status"].(string); strings.EqualFold(status, "failed") {
		return true
	}
	switch v := out["retcode"].(type) {
	case int:
		return v != 0
	case int64:
		return v != 0
	case float64:
		return v != 0
	case json.Number:
		n, err := v.Int64()
		return err != nil || n != 0
	}
	return false
}
