package httpapi

import (
	"errors"
	"io"
	"net/http"
	"os"
	"strings"

	"obrt/internal/portal/store"
)

// readUploadedImage parses multipart field "file" and validates magic/limits.
func (s *Server) readUploadedImage(w http.ResponseWriter, r *http.Request) ([]byte, string, bool) {
	max := s.Cfg.MaxMediaBytes
	if max <= 0 {
		max = 4 << 20
	}
	// Allow multipart overhead on top of the file limit.
	r.Body = http.MaxBytesReader(w, r.Body, max+(1<<20))
	if err := r.ParseMultipartForm(max + (1 << 20)); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			writeError(w, http.StatusRequestEntityTooLarge, "file too large")
			return nil, "", false
		}
		writeError(w, http.StatusBadRequest, "invalid multipart form")
		return nil, "", false
	}
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}
	file, hdr, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "file field required")
		return nil, "", false
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, max+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "failed to read file")
		return nil, "", false
	}
	if int64(len(data)) > max {
		writeError(w, http.StatusRequestEntityTooLarge, "file too large")
		return nil, "", false
	}
	if len(data) == 0 {
		writeError(w, http.StatusBadRequest, "empty file")
		return nil, "", false
	}
	detected := sniffImageType(data)
	if detected == "" {
		writeError(w, http.StatusBadRequest, "unsupported image type")
		return nil, "", false
	}
	declared := strings.ToLower(strings.TrimSpace(hdr.Header.Get("Content-Type")))
	if idx := strings.IndexByte(declared, ';'); idx >= 0 {
		declared = strings.TrimSpace(declared[:idx])
	}
	if declared != "" && declared != "application/octet-stream" && declared != detected {
		writeError(w, http.StatusBadRequest, "content type mismatch")
		return nil, "", false
	}
	return data, detected, true
}

func (s *Server) handleMediaUpload(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	if u.MutedUntil > nowUnix() {
		writeError(w, http.StatusForbidden, "user is muted")
		return
	}
	data, ctype, ok := s.readUploadedImage(w, r)
	if !ok {
		return
	}
	m, err := s.Store.SaveMedia(u.UserID, ctype, data)
	if err != nil {
		s.storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": m.ID, "url": m.URL})
}

func (s *Server) handleMedia(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !hexIDValid(id) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	m, err := s.Store.GetMedia(id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not found")
			return
		}
		s.storeError(w, err)
		return
	}
	path, err := s.Store.MediaFilePath(id)
	if err != nil {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	w.Header().Set("Content-Type", m.ContentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}
