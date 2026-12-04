package uiapi

// screen.go — headless QQ window interaction for the Linux deployment.
//
// The panel drives the QQ login window remotely: it polls a cropped QR image
// and clicks window-relative coordinates (refresh button, auto-login check).
// All work happens through the X11 tools present on the server; on Windows
// these endpoints answer 501 because the tools do not exist there.

import (
	"fmt"
	"net/http"
	"os/exec"
	"strings"
	"time"
)

// Window-relative geometry of the 320x460 login window: the QR box, the
// refresh button (shown in place of the QR when expired) and the auto-login
// check circle.
const (
	qrCropX      = 55
	qrCropY      = 85
	qrCropW      = 210
	qrCropH      = 205
	refreshClickX = 160
	refreshClickY = 242
	autoLoginClickX = 108
	autoLoginClickY = 303
)

func qqWindowID() (string, error) {
	out, err := exec.Command("bash", "-c",
		`DISPLAY=:99 xwininfo -root -tree 2>/dev/null | grep '"QQ"' | grep -oE "0x[0-9a-f]+" | head -1`).Output()
	id := strings.TrimSpace(string(out))
	if err != nil || id == "" {
		return "", fmt.Errorf("qq window not found")
	}
	return id, nil
}

// handleScreenQR serves the cropped QR region as PNG.
func (s *Server) handleScreenQR(w http.ResponseWriter, _ *http.Request) {
	wid, err := qqWindowID()
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "qq window not found", err.Error())
		return
	}
	// xwd the window, crop the QR box, convert to png — one pipeline.
	script := fmt.Sprintf(
		`DISPLAY=:99 xwd -id %s -silent 2>/dev/null | convert xwd:- -crop %dx%d+%d+%d +repage png:- 2>/dev/null`,
		wid, qrCropW, qrCropH, qrCropX, qrCropY)
	out, err := exec.Command("bash", "-c", script).Output()
	if err != nil || len(out) < 100 {
		writeErr(w, http.StatusServiceUnavailable, "screen capture failed", fmt.Sprintf("%v", err))
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(out)
}

// handleScreenClick forwards a window-relative click to the QQ window.
func (s *Server) handleScreenClick(w http.ResponseWriter, r *http.Request) {
	var body struct {
		X int `json:"x"`
		Y int `json:"y"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json", err.Error())
		return
	}
	wid, err := qqWindowID()
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "qq window not found", err.Error())
		return
	}
	if body.X < 0 || body.Y < 0 || body.X > 400 || body.Y > 500 {
		writeErr(w, http.StatusBadRequest, "coordinates out of the login window", "")
		return
	}
	cmd := fmt.Sprintf(`DISPLAY=:99 xdotool mousemove --window %s %d %d click 1`, wid, body.X, body.Y)
	if out, err := exec.Command("bash", "-c", cmd).CombinedOutput(); err != nil {
		writeErr(w, http.StatusServiceUnavailable, "click failed", strings.TrimSpace(string(out)))
		return
	}
	// Give QQ a moment to repaint before the panel refreshes the image.
	time.Sleep(600 * time.Millisecond)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleScreenState reports whether the login window is present.
func (s *Server) handleScreenState(w http.ResponseWriter, _ *http.Request) {
	_, err := qqWindowID()
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"window": false})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"window": true})
}
