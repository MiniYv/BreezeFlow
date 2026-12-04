package uiapi

import (
	"io"
	"net/http"
)

func (s *Server) handleActionNames(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	names, err := s.host.ActionNames(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error(), id)
		return
	}
	// The debugger needs more than names: one action may be OneBot core and the
	// next a BreezeFlow extension, and their templates differ.
	docs, derr := s.host.ActionDocs(id)
	if derr != nil {
		docs = nil
	}
	writeJSON(w, http.StatusOK, map[string]any{"actions": names, "docs": docs})
}

func (s *Server) handleAction(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "read body failed", err.Error())
		return
	}
	res, err := s.host.Action(id, raw)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error(), "")
		return
	}
	writeJSON(w, http.StatusOK, res)
}
