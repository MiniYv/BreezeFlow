package uiapi

// routes_avatar.go — profile avatar with a disk cache.
//
// The avatar is fetched from QQ's public CDN once and stored under data/avatar,
// so the panel never reads QQ's folders and the runtime never re-downloads it.

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// avatarURL is QQ's public avatar endpoint; the size suffix keeps files small.
func avatarURL(uin int64) string {
	return fmt.Sprintf("https://q1.qlogo.cn/g?b=qq&nk=%d&s=100", uin)
}

// groupAvatarURL is the group avatar endpoint used by the event filter list.
func groupAvatarURL(groupID int64) string {
	return fmt.Sprintf("https://p.qlogo.cn/gh/%d/%d/100", groupID, groupID)
}

// avatarTTL is the single server-side avatar freshness window. The panel
// refreshes avatar URLs on the same cadence; browser caching is disabled so a
// changed picture appears without manually clearing browser cache.
const avatarTTL = 5 * time.Minute

// avatarPath resolves the cache file for an account.
func avatarPath(dataDir string, uin int64) string {
	return filepath.Join(dataDir, "avatar", fmt.Sprintf("%d.png", uin))
}

// pathInt reads a positive integer path value.
func pathInt(r *http.Request, name string) int64 {
	v, _ := strconv.ParseInt(r.PathValue(name), 10, 64)
	return v
}

func (s *Server) handleAvatar(w http.ResponseWriter, r *http.Request) {
	uin := pathInt(r, "uin")
	if uin <= 0 {
		writeErr(w, http.StatusBadRequest, "bad uin", "")
		return
	}
	cache := avatarPath(s.dataDir, uin)
	url := avatarURL(uin)
	if r.URL.Query().Get("kind") == "group" {
		// Group avatars live in a separate cache file so a group id can never
		// collide with a friend id.
		cache = avatarPath(s.dataDir, -uin)
		url = groupAvatarURL(uin)
	}

	// Refresh on a short TTL instead of caching forever: an account that changes
	// its picture kept showing the old one until the cache file was deleted by
	// hand. A same-day window is long enough that ordinary panel loads never hit
	// the CDN, yet short enough that a new picture shows up on its own.
	stale := true
	if st, err := os.Stat(cache); err == nil {
		stale = time.Since(st.ModTime()) > avatarTTL
	}
	// refresh=1 forces a re-fetch regardless of age, for the "I just changed it"
	// case where waiting out the TTL is pointless.
	force := r.URL.Query().Get("refresh") != ""
	if stale || force {
		fetchURL := url
		sep := "?"
		if containsQuery(fetchURL) {
			sep = "&"
		}
		fetchURL += fmt.Sprintf("%s_ts=%d", sep, time.Now().UnixNano())
		if err := downloadAvatar(fetchURL, cache); err != nil {
			// A stale file is better than a broken image, so serve the old bytes.
			if _, statErr := os.Stat(cache); statErr != nil {
				writeErr(w, http.StatusBadGateway, "fetch avatar failed", err.Error())
				return
			}
		}
	}

	f, err := os.Open(cache)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "open cache failed", err.Error())
		return
	}
	defer f.Close()

	w.Header().Set("Content-Type", "image/png")
	// Force revalidation so the browser never hides a refreshed avatar behind
	// its own cache; the frontend also versions the URL every five minutes.
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate, max-age=0")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Expires", "0")
	_, _ = io.Copy(w, f)
}

// downloadAvatar writes the CDN image into the cache, creating the folder first.
func downloadAvatar(url, target string) error {
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("avatar http %d", resp.StatusCode)
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	tmp := target + ".tmp"
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, target)
}

func containsQuery(raw string) bool {
	for i := 0; i < len(raw); i++ {
		if raw[i] == '?' {
			return true
		}
	}
	return false
}
