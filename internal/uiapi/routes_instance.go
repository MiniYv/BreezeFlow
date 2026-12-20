package uiapi

import (
	"net/http"
	"strings"

	"obrt/internal/ui"
)

func (s *Server) handleState(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.host.State())
}

func (s *Server) handleInstances(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"instances": s.host.Instances()})
}

func (s *Server) handleCreateInstance(w http.ResponseWriter, r *http.Request) {
	var spec ui.InstanceSpec
	if err := readJSON(r, &spec); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json", err.Error())
		return
	}
	if err := s.host.CreateInstance(spec); err != nil {
		writeErr(w, conflictStatus(err), err.Error(), "")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "id": spec.ID})
}

func (s *Server) handlePatchInstance(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var patch ui.InstancePatch
	if err := readJSON(r, &patch); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json", err.Error())
		return
	}
	if err := s.host.UpdateInstance(id, patch); err != nil {
		status := http.StatusBadRequest
		if strings.Contains(strings.ToLower(err.Error()), "not found") {
			status = http.StatusNotFound
		}
		writeErr(w, status, err.Error(), id)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
}

func (s *Server) handleDeleteInstance(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.host.DeleteInstance(id); err != nil {
		writeErr(w, http.StatusNotFound, err.Error(), id)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
}

func (s *Server) handleRestartInstance(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.host.RestartInstance(id); err != nil {
		writeErr(w, http.StatusNotFound, err.Error(), id)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
}

func conflictStatus(err error) int {
	msg := err.Error()
	for _, needle := range []string{"already exists", "duplicate", "conflict"} {
		if contains(msg, needle) {
			return http.StatusConflict
		}
	}
	return http.StatusBadRequest
}

func contains(s, sub string) bool {
	if len(sub) == 0 {
		return true
	}
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
