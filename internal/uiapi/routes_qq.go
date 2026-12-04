package uiapi

// routes_qq.go — the endpoints the dashboard needs to drive injection.

import (
	"encoding/json"
	"io"
	"net/http"

	"obrt/internal/ui"
)

func (s *Server) handleQQScan(w http.ResponseWriter, _ *http.Request) {
	scan, err := s.host.Scan()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "scan failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, scan)
}

func (s *Server) handleQQInject(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<16))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "read body failed", err.Error())
		return
	}
	var req ui.InjectRequest
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &req); err != nil {
            writeErr(w, http.StatusBadRequest, "bad request", err.Error())
			return
		}
	}
	result, err := s.host.Inject(req)
	if err != nil {
		writeErr(w, http.StatusConflict, "inject failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleQQDetach(w http.ResponseWriter, _ *http.Request) {
	if err := s.host.Detach(); err != nil {
		writeErr(w, http.StatusConflict, "detach failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
