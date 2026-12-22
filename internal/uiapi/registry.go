package uiapi

// registry.go serves the account index: list registered QQ accounts, add one by
// uin, and toggle autoInject. It reads and writes config/instances/ directly;
// the manager is deliberately not involved because the composition root owns
// these files. Every write is session+CSRF guarded.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"

	"obrt/internal/boot/config"
	"obrt/internal/ui"
)

// registryPaths resolves the config layout from the panel's obrt.json path.
func (s *Server) registryPaths() (config.Paths, error) {
	return config.Resolve(s.cfg.ConfigPath)
}

func (s *Server) handleRegistryAccounts(w http.ResponseWriter, _ *http.Request) {
	paths, err := s.registryPaths()
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error(), "")
		return
	}
	reg, err := config.LoadRegistry(paths.Registry)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error(), "")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"accounts": reg.Accounts})
}

func (s *Server) handleAddRegistryAccount(w http.ResponseWriter, r *http.Request) {
	var body struct {
		UIN        int64  `json:"uin"`
		Nickname   string `json:"nickname"`
		ProfileDir string `json:"profileDir"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request body", "")
		return
	}
	if body.UIN <= 0 {
		writeErr(w, http.StatusBadRequest, "uin must be a positive number", "")
		return
	}
	paths, err := s.registryPaths()
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error(), "")
		return
	}
	if s.host == nil {
		writeErr(w, http.StatusInternalServerError, "host unavailable", "")
		return
	}
	if err := s.host.CreateQQAccount(ui.QQAccountRequest{UIN: body.UIN, Nickname: body.Nickname, ProfileDir: body.ProfileDir}); err != nil {
		writeErr(w, conflictStatus(err), err.Error(), "")
		return
	}
	reg, err := config.LoadRegistry(paths.Registry)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error(), "")
		return
	}
	acc, ok := reg.FindByUIN(body.UIN)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "account was not written to registry", "")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"account": acc})
}

func (s *Server) handleSetRegistryAutoInject(w http.ResponseWriter, r *http.Request) {
	uin, _ := strconv.ParseInt(r.PathValue("uin"), 10, 64)
	if uin <= 0 {
		writeErr(w, http.StatusBadRequest, "bad uin", "")
		return
	}
	var body struct {
		AutoInject bool `json:"autoInject"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request body", "")
		return
	}
	paths, err := s.registryPaths()
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error(), "")
		return
	}
	reg, err := config.LoadRegistry(paths.Registry)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error(), "")
		return
	}
	acc, ok := reg.FindByUIN(uin)
	if !ok {
		writeErr(w, http.StatusNotFound, fmt.Sprintf("account %d not registered", uin), "")
		return
	}
	acc.AutoInject = body.AutoInject
	if !reg.Update(acc) {
		writeErr(w, http.StatusNotFound, fmt.Sprintf("account %d not registered", uin), "")
		return
	}
	if err := config.SaveRegistry(paths.Registry, reg); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error(), "")
		return
	}
	// Mirror the flag into the account's instance.json so the next boot honours it.
	if inst, lerr := config.LoadInstanceFile(paths.InstanceFile(acc.InstanceID)); lerr == nil {
		inst.Source.AutoInject = body.AutoInject
		_ = config.SaveInstanceFile(paths.InstanceFile(acc.InstanceID), inst)
	}
	// Push it into the running manager too, so a standalone API call takes
	// effect without a daemon restart; a same-value push is a no-op there.
	if s.host != nil {
		v := body.AutoInject
		_ = s.host.UpdateInstance(acc.InstanceID, ui.InstancePatch{AutoInject: &v})
	}
	writeJSON(w, http.StatusOK, map[string]any{"account": acc})
}
