package uiapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"obrt/internal/manager/permission"
	"obrt/internal/mcp"
	"obrt/internal/model"
	"obrt/internal/ui"
)

// Shared management API error wording.
const (
	errMsgInvalidJSON     = "invalid json"
	errMsgForbiddenOrigin = "forbidden origin"
)

// allowedOrigin rejects cross-site browser callers; missing Origin stays valid
// for CLI clients that authenticate with a session header.
func allowedOrigin(r *http.Request) bool {
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "cross-site") {
		return false
	}
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}

// permissionErrStatus maps host permission failures onto HTTP status codes.
func permissionErrStatus(err error) int {
	if err == nil {
		return http.StatusOK
	}
	switch {
	case errors.Is(err, permission.ErrDefaultGroup):
		return http.StatusForbidden
	case errors.Is(err, permission.ErrGroupInUse):
		return http.StatusConflict
	case errors.Is(err, permission.ErrGroupNotFound):
		return http.StatusNotFound
	case errors.Is(err, permission.ErrInvalidGroup), errors.Is(err, permission.ErrLockedAction):
		return http.StatusBadRequest
	}
	lower := strings.ToLower(err.Error())
	switch {
	case strings.Contains(lower, permission.ErrDefaultGroup.Error()),
		strings.Contains(lower, "default permission group cannot be deleted"):
		return http.StatusForbidden
	case strings.Contains(lower, permission.ErrGroupInUse.Error()),
		strings.Contains(lower, "bound to an endpoint"):
		return http.StatusConflict
	case strings.Contains(lower, permission.ErrGroupNotFound.Error()):
		return http.StatusNotFound
	default:
		return http.StatusBadRequest
	}
}

func (s *Server) handlePermissionActions(w http.ResponseWriter, _ *http.Request) {
	actions, err := s.host.PermissionActions()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to list permission actions", err.Error())
		return
	}
	if actions == nil {
		actions = []model.PermissionActionInfo{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"actions": actions})
}

func (s *Server) handlePermissionGroups(w http.ResponseWriter, _ *http.Request) {
	groups := s.host.PermissionGroups()
	if groups == nil {
		groups = []model.PermissionGroup{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"groups": groups, "bindings": s.host.PermissionBindings(),
	})
}

func (s *Server) handlePermissionGroup(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	group, ok := s.host.PermissionGroup(id)
	if !ok {
		writeErr(w, http.StatusNotFound, permission.ErrGroupNotFound.Error(), id)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"group": group})
}

func (s *Server) handleCreatePermissionGroup(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Protocol    string `json:"protocol"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, errMsgInvalidJSON, err.Error())
		return
	}
	if body.Protocol == "" {
		body.Protocol = model.GroupProtocolOneBot
	}
	if body.Protocol != model.GroupProtocolOneBot && body.Protocol != model.GroupProtocolMCP {
		writeErr(w, http.StatusBadRequest, "invalid permission protocol", body.Protocol)
		return
	}
	group, err := s.host.CreatePermissionGroupFor(body.Protocol, body.Name, body.Description)
	if err != nil {
		writeErr(w, permissionErrStatus(err), err.Error(), "")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"group": group, "bindings": s.host.PermissionBindings(),
	})
}

// validateGroupActions rejects unknown action names before they reach the store.
func (s *Server) validateGroupActions(group model.PermissionGroup) error {
	if len(group.Actions) == 0 {
		return nil
	}
	actions, err := s.host.PermissionActions()
	if err != nil {
		return fmt.Errorf("list permission actions: %w", err)
	}
	known := make(map[string]bool, len(actions))
	for _, action := range actions {
		known[action.Name] = true
	}
	for name := range group.Actions {
		if !known[name] {
			return fmt.Errorf("%w: unknown action %q", permission.ErrInvalidGroup, name)
		}
	}
	return nil
}

func (s *Server) handleUpdatePermissionGroup(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var group model.PermissionGroup
	if err := readJSON(r, &group); err != nil {
		writeErr(w, http.StatusBadRequest, errMsgInvalidJSON, err.Error())
		return
	}
	group.ID = id
	if err := s.validateGroupActions(group); err != nil {
		writeErr(w, permissionErrStatus(err), err.Error(), "")
		return
	}
	updated, err := s.host.UpdatePermissionGroup(id, group)
	if err != nil {
		writeErr(w, permissionErrStatus(err), err.Error(), "")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"group": updated, "bindings": s.host.PermissionBindings(),
	})
}

func (s *Server) handleDeletePermissionGroup(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	force, _ := strconv.ParseBool(r.URL.Query().Get("force"))
	if err := s.host.DeletePermissionGroup(id, force); err != nil {
		writeErr(w, permissionErrStatus(err), err.Error(), "")
		return
	}
	// A force delete must not leave the MCP endpoint pointing at a dead group.
	if s.host.PermissionBindings().MCPPermissionGroupID == id {
		if err := s.host.SetMCPPermissionGroup(model.MCPDefaultGroupID); err != nil {
			writeErr(w, http.StatusInternalServerError, "failed to rebind MCP permission group", err.Error())
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "bindings": s.host.PermissionBindings()})
}

// mcpPermissionGroupID resolves the live MCP binding, defaulting when empty.
func (s *Server) mcpPermissionGroupID() string {
	id := strings.TrimSpace(s.host.PermissionBindings().MCPPermissionGroupID)
	if id == "" {
		return model.MCPDefaultGroupID
	}
	return id
}

// mcpActionAllowed delegates to the model: locked actions are allowed, an
// action absent from the group is denied.
func mcpActionAllowed(group model.PermissionGroup, action string) bool {
	return group.ActionEnabled(action)
}

// mcpPermissionGuard filters MCP tools and gates calls before execution.
type mcpPermissionGuard struct {
	host    ui.Host
	groupID string
}

func (g mcpPermissionGuard) effectiveGroupID() string {
	id := strings.TrimSpace(g.groupID)
	if id == "" {
		return model.MCPDefaultGroupID
	}
	return id
}

func (g mcpPermissionGuard) Visible(_ context.Context, action string) bool {
	if model.IsLockedAction(action) {
		return true
	}
	group, ok := g.host.PermissionGroup(g.effectiveGroupID())
	if !ok {
		return false
	}
	return mcpActionAllowed(group, action)
}

func (g mcpPermissionGuard) Authorize(_ context.Context, action string) error {
	if model.IsLockedAction(action) {
		return nil
	}
	actions, err := g.host.PermissionActions()
	if err != nil {
		return fmt.Errorf("permission check failed: %w", err)
	}
	known := false
	for _, info := range actions {
		if info.Name == action {
			known = true
			break
		}
	}
	if !known {
		return mcp.ErrUnknownTool
	}
	group, ok := g.host.PermissionGroup(g.effectiveGroupID())
	if !ok {
		return errors.New(permission.WordingGroupNotFound)
	}
	if !mcpActionAllowed(group, action) {
		return errors.New(permission.WordingPermissionDenied)
	}
	return nil
}

// ---- event filter management ----

// eventFilterAccount reads the optional account scope from the query string.
func eventFilterAccount(r *http.Request) uint64 {
	v, err := strconv.ParseUint(strings.TrimSpace(r.URL.Query().Get("account")), 10, 64)
	if err != nil {
		return 0
	}
	return v
}

func (s *Server) handleEventFilter(w http.ResponseWriter, _ *http.Request) {
	policy := s.host.EventFilter()
	writeJSON(w, http.StatusOK, eventFilterView(policy))
}

func eventFilterView(policy model.EventFilter) map[string]any {
	entries := policy.Entries
	if entries == nil {
		entries = []model.EventFilterEntry{}
	}
	counts := map[string]int{"private": 0, "group": 0}
	for _, e := range entries {
		counts[e.Kind]++
	}
	return map[string]any{
		"enabled": policy.Enabled,
		"mode":    policy.Mode,
		"entries": entries,
		"counts":  counts,
	}
}

func (s *Server) handleSetEventFilter(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Enabled *bool   `json:"enabled"`
		Mode    *string `json:"mode"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, errMsgInvalidJSON, err.Error())
		return
	}
	policy := s.host.EventFilter()
	if body.Enabled != nil {
		policy.Enabled = *body.Enabled
	}
	if body.Mode != nil {
		policy.Mode = *body.Mode
	}
	if err := s.host.SaveEventFilter(policy); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error(), "")
		return
	}
	writeJSON(w, http.StatusOK, eventFilterView(s.host.EventFilter()))
}

func (s *Server) handleAddEventFilterEntries(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Kind    string   `json:"kind"`
		UINs    []uint64 `json:"uins"`
		Raw     string   `json:"raw"`
		Account uint64   `json:"account"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, errMsgInvalidJSON, err.Error())
		return
	}
	if body.Kind != model.EventFilterPrivate && body.Kind != model.EventFilterGroup {
		writeErr(w, http.StatusBadRequest, "invalid event filter kind", body.Kind)
		return
	}
	uins := body.UINs
	var invalid []string
	if len(uins) == 0 && strings.TrimSpace(body.Raw) != "" {
		uins, invalid = model.ParseEventFilterUINs(body.Raw)
	}
	added, skipped, err := s.host.AddEventFilterEntries(body.Kind, uins, body.Account)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error(), "")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"added": added, "skipped": skipped, "invalid": invalid,
		"filter": eventFilterView(s.host.EventFilter()),
	})
}

func (s *Server) handleRenameEventFilterEntry(w http.ResponseWriter, r *http.Request) {
	kind := r.PathValue("kind")
	uin, err := strconv.ParseUint(r.PathValue("uin"), 10, 64)
	if err != nil || uin == 0 {
		writeErr(w, http.StatusBadRequest, "invalid uin", "")
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, errMsgInvalidJSON, err.Error())
		return
	}
	if err := s.host.RenameEventFilterEntry(kind, uin, body.Name, eventFilterAccount(r)); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error(), "")
		return
	}
	writeJSON(w, http.StatusOK, eventFilterView(s.host.EventFilter()))
}

func (s *Server) handleDeleteEventFilterEntry(w http.ResponseWriter, r *http.Request) {
	kind := r.PathValue("kind")
	uin, err := strconv.ParseUint(r.PathValue("uin"), 10, 64)
	if err != nil || uin == 0 {
		writeErr(w, http.StatusBadRequest, "invalid uin", "")
		return
	}
	if err := s.host.RemoveEventFilterEntry(kind, uin, eventFilterAccount(r)); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error(), "")
		return
	}
	writeJSON(w, http.StatusOK, eventFilterView(s.host.EventFilter()))
}

func (s *Server) handleRefreshEventFilter(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Kind string `json:"kind"`
		UIN  uint64 `json:"uin"`
	}
	_ = readJSON(r, &body)
	refreshed, failed, err := s.host.RefreshEventFilter(body.Kind, body.UIN)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error(), "")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"refreshed": refreshed, "failed": failed, "filter": eventFilterView(s.host.EventFilter()),
	})
}
