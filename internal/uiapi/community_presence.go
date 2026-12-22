package uiapi

// community_presence.go keeps the panel's community identity alive from the
// daemon instead of the browser tab: presence (last_seen/online) and telemetry
// keep reporting while the WebUI is closed.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

type communitySessionFile struct {
	Token   string          `json:"token"`
	User    json.RawMessage `json:"user"`
	SavedAt int64           `json:"savedAt"`
}

func (s *Server) communitySessionPath() string {
	dir := s.dataDir
	if dir == "" {
		dir = "data"
	}
	return filepath.Join(dir, "community-session.json")
}

func (s *Server) loadCommunitySession() *communitySessionFile {
	raw, err := os.ReadFile(s.communitySessionPath())
	if err != nil || len(raw) == 0 {
		return nil
	}
	var out communitySessionFile
	if json.Unmarshal(raw, &out) != nil || strings.TrimSpace(out.Token) == "" {
		return nil
	}
	return &out
}

func (s *Server) saveCommunitySession(sess communitySessionFile) error {
	path := s.communitySessionPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	raw, err := json.Marshal(sess)
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o600)
}

func (s *Server) clearCommunitySession() {
	_ = os.Remove(s.communitySessionPath())
}

func (s *Server) handleCommunitySessionGet(w http.ResponseWriter, _ *http.Request) {
	sess := s.loadCommunitySession()
	if sess == nil {
		writeJSON(w, http.StatusOK, map[string]any{"hasSession": false})
		return
	}
	var user any
	_ = json.Unmarshal(sess.User, &user)
	writeJSON(w, http.StatusOK, map[string]any{
		"hasSession": true, "token": sess.Token, "user": user, "savedAt": sess.SavedAt,
	})
}

func (s *Server) handleCommunitySessionSave(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token string          `json:"token"`
		User  json.RawMessage `json:"user"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json", err.Error())
		return
	}
	if strings.TrimSpace(req.Token) == "" {
		writeErr(w, http.StatusBadRequest, "token is required", "")
		return
	}
	sess := communitySessionFile{Token: req.Token, User: req.User, SavedAt: time.Now().UnixMilli()}
	if err := s.saveCommunitySession(sess); err != nil {
		writeErr(w, http.StatusInternalServerError, "save community session failed", err.Error())
		return
	}
	// Send one immediate presence beat so the account turns online at once.
	go s.communityPresenceBeat()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleCommunitySessionClear(w http.ResponseWriter, _ *http.Request) {
	s.clearCommunitySession()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

var communityPresenceOnce sync.Once

// startCommunityPresence keeps the stored community session warm. It runs for
// the life of the daemon, so the account stays online and its last-seen keeps
// advancing even when no browser is open.
func (s *Server) startCommunityPresence() {
	communityPresenceOnce.Do(func() {
		go func() {
			tick := time.NewTicker(45 * time.Second)
			defer tick.Stop()
			for {
				s.communityPresenceBeat()
				<-tick.C
			}
		}()
		go s.communityWSKeepAlive()
	})
}

func (s *Server) communityPresenceBeat() {
	cfg := s.cfg.Portal
	if !cfg.usable() || !cfg.CommunityEnabled {
		return
	}
	sess := s.loadCommunitySession()
	if sess == nil {
		return
	}
	base, ok := cfg.baseURL()
	if !ok {
		return
	}
	client := &http.Client{Timeout: 20 * time.Second}
	// Touch last_seen through an authenticated read. 401 means the session is
	// gone; clear it so the panel can create a fresh guest identity.
	meURL := strings.TrimSuffix(base.String(), "/") + "/api/v1/community/me"
	req, err := http.NewRequest(http.MethodGet, meURL, nil)
	if err == nil {
		req.Header.Set("X-Community-Token", sess.Token)
		if cfg.APIKey != "" {
			req.Header.Set("X-Portal-Key", cfg.APIKey)
		}
		resp, gerr := client.Do(req)
		if gerr == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
			resp.Body.Close()
			if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
				s.clearCommunitySession()
				return
			}
		}
	}
	// Telemetry: presence plus runtime shape. Report regardless of browser.
	instances := s.host.Instances()
	onlineCount := 0
	qqVersion := ""
	for _, inst := range instances {
		if inst.Online {
			onlineCount++
		}
		if qqVersion == "" && inst.QQVersion != "" {
			qqVersion = inst.QQVersion
		}
	}
	online := onlineCount > 0
	osName := runtime.GOOS
	switch osName {
	case "windows":
		osName = "Windows"
	case "linux":
		osName = "Linux"
	}
	sys := collectSystem()
	if sys.OS != "" {
		osName = sys.OS
	}
	snapshot := map[string]any{
		"qqVersion":  qqVersion,
		"online":     online,
		"memoryMB":   float64(sys.MemUsed) / (1024 * 1024),
		"cpuPercent": sys.CPUPercent,
		"os":         osName,
		"instances":  onlineCount,
	}
	body, _ := json.Marshal(snapshot)
	telURL := strings.TrimSuffix(base.String(), "/") + "/api/v1/community/telemetry"
	req2, err := http.NewRequest(http.MethodPost, telURL, bytes.NewReader(body))
	if err != nil {
		return
	}
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("X-Community-Token", sess.Token)
	if cfg.APIKey != "" {
		req2.Header.Set("X-Portal-Key", cfg.APIKey)
	}
	resp2, err := client.Do(req2)
	if err == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp2.Body, 64<<10))
		resp2.Body.Close()
	}
}

// StartCommunityPresence is exported for tests to trigger one beat directly.
func (s *Server) BeatCommunityPresenceForTest() { s.communityPresenceBeat() }

var _ = context.Background
var _ = fmt.Sprintf

// communityWSKeepAlive holds one daemon-side WebSocket to the portal for as long
// as a stored session exists, so the account is "online" even when no browser
// tab is open and the server keeps its resume sequence warm.
func (s *Server) communityWSKeepAlive() {
	for {
		sess := s.loadCommunitySession()
		cfg := s.cfg.Portal
		if sess == nil || !cfg.usable() || !cfg.CommunityEnabled {
			time.Sleep(5 * time.Second)
			continue
		}
		base, ok := cfg.baseURL()
		if !ok {
			time.Sleep(5 * time.Second)
			continue
		}
		u, err := url.Parse(base.String())
		if err != nil {
			time.Sleep(5 * time.Second)
			continue
		}
		scheme := "ws"
		if u.Scheme == "https" {
			scheme = "wss"
		}
		target := url.URL{
			Scheme:   scheme,
			Host:     u.Host,
			Path:     strings.TrimSuffix(u.Path, "/") + "/api/v1/community/ws",
			RawQuery: "token=" + url.QueryEscape(sess.Token),
		}
		header := http.Header{}
		origin := "http://" + u.Host
		if u.Scheme == "https" {
			origin = "https://" + u.Host
		}
		header.Set("Origin", origin)
		dialer := websocket.Dialer{HandshakeTimeout: 15 * time.Second}
		conn, _, derr := dialer.Dial(target.String(), header)
		if derr != nil {
			time.Sleep(5 * time.Second)
			continue
		}
		_ = conn.SetReadDeadline(time.Now().Add(90 * time.Second))
		conn.SetPongHandler(func(string) error {
			return conn.SetReadDeadline(time.Now().Add(90 * time.Second))
		})
		stop := make(chan struct{})
		go func() {
			tick := time.NewTicker(25 * time.Second)
			defer tick.Stop()
			for {
				select {
				case <-stop:
					return
				case <-tick.C:
					_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
					if err := conn.WriteMessage(websocket.PingMessage, nil); err != nil {
						return
					}
				}
			}
		}()
		for {
			if _, _, rerr := conn.ReadMessage(); rerr != nil {
				break
			}
			_ = conn.SetReadDeadline(time.Now().Add(90 * time.Second))
		}
		close(stop)
		_ = conn.Close()
		time.Sleep(5 * time.Second)
	}
}
