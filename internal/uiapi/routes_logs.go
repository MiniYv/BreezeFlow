package uiapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"obrt/internal/manager/permission"
	"obrt/internal/model"
	"obrt/internal/ui"
)

func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	level := r.URL.Query().Get("level")
	after := parseInt64(r.URL.Query().Get("after"))
	limit := int(parseInt64(r.URL.Query().Get("limit")))
	entries, err := s.host.Logs(id, level, after, limit)
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error(), id)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"logs": entries})
}

func (s *Server) handleLogStream(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	level := r.URL.Query().Get("level")
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "streaming unsupported", "")
		return
	}
	ch, cancel, err := s.host.SubscribeLogs(id, level)
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error(), id)
		return
	}
	defer cancel()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	enc := json.NewEncoder(w)
	history, _ := s.host.Logs(id, level, 0, 50)
	for _, e := range history {
		writeSSE(w, enc, e)
	}
	flusher.Flush()

	// A quiet stream is dropped by proxies and browsers within a minute, which
	// showed up as a permanent "reconnecting" badge, so ping on a fixed beat.
	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ping.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case e, ok := <-ch:
			if !ok {
				return
			}
			writeSSE(w, enc, e)
			flusher.Flush()
		}
	}
}

func writeSSE(w http.ResponseWriter, enc *json.Encoder, e ui.LogEntry) {
	raw, err := json.Marshal(e)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(w, "data: %s\n\n", raw)
}

func (s *Server) handleGetLevel(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"level": s.host.State().LogLevel})
}

func (s *Server) handleSetLevel(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Level string `json:"level"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json", err.Error())
		return
	}
	if err := s.host.SetLogLevel(body.Level); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error(), "")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "level": body.Level})
}

func parseInt64(s string) int64 {
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0
	}
	return v
}

// handleGetToken reports how the panel is guarded: a permanent operator secret or
// a generated temporary one, plus a short preview never enough to log in with.
func (s *Server) handleGetToken(w http.ResponseWriter, r *http.Request) {
	permanent, preview := s.TokenMode()
	writeJSON(w, http.StatusOK, map[string]any{"permanent": permanent, "preview": preview})
}

// handleSetToken stores a permanent secret, or clears it so the next start
// generates a temporary one. An empty token means "go back to temporary".
func (s *Server) handleGetMCP(w http.ResponseWriter, _ *http.Request) {
	s.mu.RLock()
	enabled := s.mcpEnabled
	s.mu.RUnlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled": enabled, "permissionGroupId": s.mcpPermissionGroupID(),
	})
}

func (s *Server) handleGetMCPToken(w http.ResponseWriter, _ *http.Request) {
	s.mu.RLock()
	token := s.mcpToken
	s.mu.RUnlock()
	preview := ""
	if len(token) >= 4 {
		preview = "..." + token[len(token)-4:]
	}
	writeJSON(w, http.StatusOK, map[string]any{"configured": token != "", "preview": preview})
}

func (s *Server) handleSetMCPToken(w http.ResponseWriter, r *http.Request) {
	if s.cfg.SetMCPToken == nil {
		writeErr(w, http.StatusNotImplemented, "MCP token cannot be changed", "")
		return
	}
	var body struct {
		Token string `json:"token"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json", err.Error())
		return
	}
	if err := s.cfg.SetMCPToken(body.Token); err != nil {
		writeErr(w, http.StatusBadRequest, "MCP token rejected", err.Error())
		return
	}
	s.mu.Lock()
	s.mcpToken = body.Token
	s.mu.Unlock()
	preview := ""
	if len(body.Token) >= 4 {
		preview = "..." + body.Token[len(body.Token)-4:]
	}
	writeJSON(w, http.StatusOK, map[string]any{"configured": body.Token != "", "preview": preview})
}

func (s *Server) handleSetMCP(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Enabled           *bool   `json:"enabled"`
		PermissionGroupID *string `json:"permissionGroupId"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, errMsgInvalidJSON, err.Error())
		return
	}
	if body.Enabled == nil && body.PermissionGroupID == nil {
		writeErr(w, http.StatusBadRequest, "enabled or permissionGroupId is required", "")
		return
	}
	if body.PermissionGroupID != nil {
		groupID := strings.TrimSpace(*body.PermissionGroupID)
		if groupID == "" {
			groupID = model.MCPDefaultGroupID
		}
		group, ok := s.host.PermissionGroup(groupID)
		if !ok {
			writeErr(w, http.StatusNotFound, permission.ErrGroupNotFound.Error(), groupID)
			return
		}
		if group.Protocol != model.GroupProtocolMCP {
			writeErr(w, http.StatusBadRequest, permission.ErrWrongProtocol.Error(), groupID)
			return
		}
		if err := s.host.SetMCPPermissionGroup(groupID); err != nil {
			writeErr(w, permissionErrStatus(err), err.Error(), "")
			return
		}
	}
	if body.Enabled != nil {
		if s.cfg.SetMCPEnabled == nil {
			writeErr(w, http.StatusNotImplemented, "MCP cannot be changed at runtime", "")
			return
		}
		if err := s.cfg.SetMCPEnabled(*body.Enabled); err != nil {
			writeErr(w, http.StatusBadRequest, "MCP setting rejected", err.Error())
			return
		}
		s.mu.Lock()
		s.mcpEnabled = *body.Enabled
		s.mu.Unlock()
	}
	s.mu.RLock()
	enabled := s.mcpEnabled
	s.mu.RUnlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled": enabled, "permissionGroupId": s.mcpPermissionGroupID(),
	})
}

func (s *Server) handleSetToken(w http.ResponseWriter, r *http.Request) {
	if s.cfg.SetToken == nil {
		writeErr(w, http.StatusNotImplemented, "token cannot be changed at runtime", "")
		return
	}
	var body struct {
		Token string `json:"token"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json", err.Error())
		return
	}
	if err := s.cfg.SetToken(body.Token); err != nil {
		writeErr(w, http.StatusBadRequest, "token rejected", err.Error())
		return
	}
	permanent, preview := s.TokenMode()
	writeJSON(w, http.StatusOK, map[string]any{"permanent": permanent, "preview": preview})
}
