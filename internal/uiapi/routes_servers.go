package uiapi

// routes_servers.go — adapter CRUD for the instances page.

import (
	"encoding/json"
	"io"
	"net/http"

	"obrt/internal/ui"
)

func (s *Server) handleServers(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	list, err := s.host.Servers(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error(), id)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"servers": list})
}

func (s *Server) handleCreateServer(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	spec, err := readServerSpec(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad request", err.Error())
		return
	}
	if err := s.host.CreateServer(id, spec); err != nil {
		writeErr(w, http.StatusConflict, err.Error(), id)
		return
	}
	list, _ := s.host.Servers(id)
	writeJSON(w, http.StatusOK, map[string]any{"servers": list})
}

func (s *Server) handleUpdateServer(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sid := r.PathValue("sid")
	spec, err := readServerSpec(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad request", err.Error())
		return
	}
	if err := s.host.UpdateServer(id, sid, spec); err != nil {
		writeErr(w, http.StatusConflict, err.Error(), sid)
		return
	}
	list, _ := s.host.Servers(id)
	writeJSON(w, http.StatusOK, map[string]any{"servers": list})
}

func (s *Server) handleDeleteServer(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sid := r.PathValue("sid")
	if err := s.host.DeleteServer(id, sid); err != nil {
		writeErr(w, http.StatusConflict, err.Error(), sid)
		return
	}
	list, _ := s.host.Servers(id)
	writeJSON(w, http.StatusOK, map[string]any{"servers": list})
}

func readServerSpec(r *http.Request) (ui.ServerSpec, error) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<16))
	if err != nil {
		return ui.ServerSpec{}, err
	}
	var spec ui.ServerSpec
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &spec); err != nil {
			return ui.ServerSpec{}, err
		}
	}
	return spec, nil
}
