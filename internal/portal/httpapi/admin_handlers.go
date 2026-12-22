package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"obrt/internal/portal/auth"
	"obrt/internal/portal/store"
)

func (s *Server) handleAdminLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &req, 16<<10) {
		return
	}
	username := strings.TrimSpace(req.Username)
	key := "admin-login:" + clientIP(r) + "|" + strings.ToLower(username)
	acctKey := "admin-login-account:" + strings.ToLower(username)
	if s.limiter.blocked(key, s.Cfg.LoginFailLimit, s.Cfg.LoginFailWindow) ||
		s.limiter.blocked(acctKey, s.Cfg.LoginFailLimit, s.Cfg.LoginFailWindow) {
		writeError(w, http.StatusTooManyRequests, "too many failed login attempts")
		return
	}
	admin, err := s.Store.GetAdminByUsername(username)
	if err != nil || !auth.VerifyPassword(admin.PasswordHash, req.Password) {
		s.limiter.add(key, s.Cfg.LoginFailWindow)
		s.limiter.add(acctKey, s.Cfg.LoginFailWindow)
		writeError(w, http.StatusUnauthorized, "invalid credentials")
		return
	}
	if admin.Status != "active" {
		writeError(w, http.StatusForbidden, "admin disabled")
		return
	}
	s.limiter.reset(key)
	s.limiter.reset(acctKey)
	token, tokenHash, err := auth.NewToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	csrf, _, err := auth.NewToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	expires := time.Now().Add(s.Cfg.AdminSessionTTL)
	if err := s.Store.CreateAdminSession(admin.ID, tokenHash, csrf, expires.Unix()); err != nil {
		s.storeError(w, err)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: "portal_admin_session", Value: token, Path: "/",
		HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode,
		Expires: expires, MaxAge: int(s.Cfg.AdminSessionTTL.Seconds()),
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"token": token, "admin": admin, "csrfToken": csrf,
	})
}

func (s *Server) handleAdminLogout(w http.ResponseWriter, r *http.Request) {
	admin := adminFrom(r)
	if admin != nil && admin.SessionHash != "" {
		_ = s.Store.DeleteAdminSession(admin.SessionHash)
	}
	http.SetCookie(w, &http.Cookie{
		Name: "portal_admin_session", Value: "", Path: "/",
		HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode, MaxAge: -1,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAdminMe(w http.ResponseWriter, r *http.Request) {
	admin := adminFrom(r)
	writeJSON(w, http.StatusOK, map[string]any{"admin": map[string]any{
		"id": admin.ID, "username": admin.Username, "role": admin.Role, "system": admin.System,
	}})
}

func (s *Server) handleAdminStats(w http.ResponseWriter, r *http.Request) {
	stats, err := s.Store.AdminStats()
	if err != nil {
		s.storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, stats)
}

func (s *Server) handleAdminUsers(w http.ResponseWriter, r *http.Request) {
	page, limit := parsePageParams(r)
	q := r.URL.Query()
	filter := store.AdminUserFilter{
		Page: page, Limit: limit,
		Q: q.Get("q"), Type: q.Get("type"), OS: q.Get("os"),
		Online: q.Get("online"), Banned: q.Get("banned"), Muted: q.Get("muted"),
	}
	items, total, err := s.Store.ListAdminUsers(filter)
	if err != nil {
		s.storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": items, "total": total, "page": page, "pageSize": limit,
		"totalPages": totalPages(total, limit),
	})
}

func parseBFID(r *http.Request) (int, bool) {
	n, err := strconv.Atoi(r.PathValue("bfid"))
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

func (s *Server) audit(r *http.Request, action, target string) {
	if admin := adminFrom(r); admin != nil {
		s.Store.AddAudit(admin.ID, admin.Username, action, target)
	}
}

func (s *Server) handleAdminUserGet(w http.ResponseWriter, r *http.Request) {
	bfid, ok := parseBFID(r)
	if !ok {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	u, err := s.Store.GetUserByBFID(bfid)
	if err != nil || u.DeletedAt != 0 {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	view := s.Store.AdminUserViewFromUser(u, nowUnix())
	writeJSON(w, http.StatusOK, map[string]any{"user": view})
}

func (s *Server) handleAdminUserPatch(w http.ResponseWriter, r *http.Request) {
	bfid, ok := parseBFID(r)
	if !ok {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	var req struct {
		Banned     *bool  `json:"banned"`
		Muted      *bool  `json:"muted"`
		MutedUntil *int64 `json:"mutedUntil"`
		Minutes    *int   `json:"minutes"`
	}
	if !decodeJSON(w, r, &req, 16<<10) {
		return
	}
	if req.Banned != nil {
		if _, err := s.Store.SetUserBanned(bfid, *req.Banned); err != nil {
			s.storeError(w, err)
			return
		}
	}
	if req.MutedUntil != nil {
		if _, err := s.Store.SetUserMutedUntil(bfid, *req.MutedUntil); err != nil {
			s.storeError(w, err)
			return
		}
	} else if req.Minutes != nil {
		until := nowUnix() + int64(*req.Minutes)*60
		if *req.Minutes <= 0 {
			until = 0
		}
		if _, err := s.Store.SetUserMutedUntil(bfid, until); err != nil {
			s.storeError(w, err)
			return
		}
	} else if req.Muted != nil {
		until := int64(0)
		if *req.Muted {
			until = nowUnix() + 24*3600
		}
		if _, err := s.Store.SetUserMutedUntil(bfid, until); err != nil {
			s.storeError(w, err)
			return
		}
	}
	s.audit(r, "user.patch", strconv.Itoa(bfid))
	u, err := s.Store.GetUserByBFID(bfid)
	if err != nil {
		s.storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": s.Store.AdminUserViewFromUser(u, nowUnix())})
}

func (s *Server) handleAdminUserBan(w http.ResponseWriter, r *http.Request) {
	bfid, ok := parseBFID(r)
	if !ok {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	u, err := s.Store.SetUserBanned(bfid, true)
	if err != nil {
		s.storeError(w, err)
		return
	}
	s.audit(r, "user.ban", strconv.Itoa(bfid))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "user": s.Store.AdminUserViewFromUser(u, nowUnix())})
}

func (s *Server) handleAdminUserUnban(w http.ResponseWriter, r *http.Request) {
	bfid, ok := parseBFID(r)
	if !ok {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	u, err := s.Store.SetUserBanned(bfid, false)
	if err != nil {
		s.storeError(w, err)
		return
	}
	s.audit(r, "user.unban", strconv.Itoa(bfid))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "user": s.Store.AdminUserViewFromUser(u, nowUnix())})
}

func decodeOptionalJSON(r *http.Request, dst any, max int64) error {
	body, err := io.ReadAll(io.LimitReader(r.Body, max+1))
	if err != nil {
		return err
	}
	if int64(len(body)) > max {
		return &http.MaxBytesError{Limit: max}
	}
	if len(strings.TrimSpace(string(body))) == 0 {
		return nil
	}
	return json.Unmarshal(body, dst)
}

func (s *Server) handleAdminUserMute(w http.ResponseWriter, r *http.Request) {
	bfid, ok := parseBFID(r)
	if !ok {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	var req struct {
		Minutes    int   `json:"minutes"`
		MutedUntil int64 `json:"mutedUntil"`
		Until      int64 `json:"until"`
		Muted      *bool `json:"muted"`
	}
	if err := decodeOptionalJSON(r, &req, 16<<10); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	until := req.MutedUntil
	if until == 0 {
		until = req.Until
	}
	if until == 0 && req.Minutes > 0 {
		until = nowUnix() + int64(req.Minutes)*60
	}
	if until == 0 {
		if req.Muted != nil && !*req.Muted {
			until = 0
		} else {
			until = nowUnix() + 24*3600
		}
	}
	u, err := s.Store.SetUserMutedUntil(bfid, until)
	if err != nil {
		s.storeError(w, err)
		return
	}
	s.audit(r, "user.mute", strconv.Itoa(bfid))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "user": s.Store.AdminUserViewFromUser(u, nowUnix())})
}

func (s *Server) handleAdminUserUnmute(w http.ResponseWriter, r *http.Request) {
	bfid, ok := parseBFID(r)
	if !ok {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	u, err := s.Store.SetUserMutedUntil(bfid, 0)
	if err != nil {
		s.storeError(w, err)
		return
	}
	s.audit(r, "user.unmute", strconv.Itoa(bfid))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "user": s.Store.AdminUserViewFromUser(u, nowUnix())})
}

func (s *Server) handleAdminUserDelete(w http.ResponseWriter, r *http.Request) {
	bfid, ok := parseBFID(r)
	if !ok {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	if err := s.Store.DeleteUser(bfid); err != nil {
		s.storeError(w, err)
		return
	}
	s.audit(r, "user.delete", strconv.Itoa(bfid))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAdminAdminsList(w http.ResponseWriter, r *http.Request) {
	admins, err := s.Store.ListAdmins()
	if err != nil {
		s.storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"admins": admins})
}

func (s *Server) handleAdminAdminsCreate(w http.ResponseWriter, r *http.Request) {
	if cur := adminFrom(r); cur == nil || cur.Role != "superadmin" {
		writeError(w, http.StatusForbidden, "只有开发管理员可以创建管理员")
		return
	}
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Role     string `json:"role"`
	}
	if !decodeJSON(w, r, &req, 16<<10) {
		return
	}
	username := strings.TrimSpace(req.Username)
	if !usernamePattern.MatchString(username) {
		writeError(w, http.StatusBadRequest, "invalid username")
		return
	}
	if len(req.Password) < 8 || len(req.Password) > 72 {
		writeError(w, http.StatusBadRequest, "invalid password")
		return
	}
	// There is exactly one developer administrator; every other account is a
	// plain administrator that cannot create or delete administrators.
	role := strings.TrimSpace(req.Role)
	if role == "" || role == "superadmin" {
		role = "admin"
	}
	if role != "admin" {
		writeError(w, http.StatusBadRequest, "invalid role")
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	admin, err := s.Store.CreateAdmin(username, hash, role)
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeError(w, http.StatusConflict, "admin already exists")
			return
		}
		s.storeError(w, err)
		return
	}
	s.audit(r, "admin.create", admin.ID)
	writeJSON(w, http.StatusOK, map[string]any{"admin": admin})
}

func (s *Server) handleAdminChangePassword(w http.ResponseWriter, r *http.Request) {
	cur := adminFrom(r)
	if cur == nil {
		writeError(w, http.StatusUnauthorized, "admin authentication required")
		return
	}
	var req struct {
		CurrentPassword string `json:"currentPassword"`
		NewPassword     string `json:"newPassword"`
	}
	if !decodeJSON(w, r, &req, 16<<10) {
		return
	}
	if len(req.NewPassword) < 8 || len(req.NewPassword) > 72 {
		writeError(w, http.StatusBadRequest, "invalid password")
		return
	}
	admin, err := s.Store.GetAdminByID(cur.ID)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "admin authentication required")
		return
	}
	if !auth.VerifyPassword(admin.PasswordHash, req.CurrentPassword) {
		writeError(w, http.StatusForbidden, "当前密码不正确")
		return
	}
	hash, err := auth.HashPassword(req.NewPassword)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "password hash failed")
		return
	}
	if err := s.Store.UpdateAdminPassword(cur.ID, hash); err != nil {
		s.storeError(w, err)
		return
	}
	s.audit(r, "admin.password", cur.ID)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAdminAdminsDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	cur := adminFrom(r)
	if cur == nil || cur.Role != "superadmin" {
		writeError(w, http.StatusForbidden, "只有开发管理员可以删除管理员")
		return
	}
	if cur.ID == id {
		writeError(w, http.StatusBadRequest, "开发管理员不能删除自己")
		return
	}
	target, err := s.Store.GetAdminByID(id)
	if err != nil {
		s.storeError(w, err)
		return
	}
	if target.Role != "admin" {
		writeError(w, http.StatusForbidden, "开发管理员只能删除普通管理员")
		return
	}
	if err := s.Store.DeleteAdmin(id); err != nil {
		s.storeError(w, err)
		return
	}
	s.audit(r, "admin.delete", id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAdminChannelsList(w http.ResponseWriter, r *http.Request) {
	channels, err := s.Store.ListChannels()
	if err != nil {
		s.storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"channels": channels})
}

func validChannelID(id string) bool {
	if len(id) < 1 || len(id) > 32 {
		return false
	}
	for i, c := range id {
		if i == 0 {
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')) {
				return false
			}
		} else if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func (s *Server) handleAdminChannelCreate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID             string `json:"id"`
		Name           string `json:"name"`
		Description    string `json:"description"`
		SortOrder      int    `json:"sortOrder"`
		PostingEnabled *bool  `json:"postingEnabled"`
		ReadOnly       *bool  `json:"readOnly"`
		IsAnnouncement bool   `json:"isAnnouncement"`
	}
	if !decodeJSON(w, r, &req, 32<<10) {
		return
	}
	name := strings.TrimSpace(req.Name)
	if n := utf8.RuneCountInString(name); n < 1 || n > 64 {
		writeError(w, http.StatusBadRequest, "invalid channel name")
		return
	}
	if req.ID != "" && !validChannelID(req.ID) {
		writeError(w, http.StatusBadRequest, "invalid channel id")
		return
	}
	posting := true
	if req.PostingEnabled != nil {
		posting = *req.PostingEnabled
	}
	if req.ReadOnly != nil {
		posting = !*req.ReadOnly
	}
	ch, err := s.Store.CreateChannel(store.Channel{
		ID: req.ID, Name: name, Description: req.Description, SortOrder: req.SortOrder,
		PostingEnabled: posting, IsAnnouncement: req.IsAnnouncement,
	})
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeError(w, http.StatusConflict, "channel already exists")
			return
		}
		s.storeError(w, err)
		return
	}
	s.audit(r, "channel.create", ch.ID)
	writeJSON(w, http.StatusOK, map[string]any{"channel": ch})
}

func (s *Server) handleAdminChannelPatch(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		ID             *string `json:"id"`
		Name           *string `json:"name"`
		Description    *string `json:"description"`
		SortOrder      *int    `json:"sortOrder"`
		PostingEnabled *bool   `json:"postingEnabled"`
		ReadOnly       *bool   `json:"readOnly"`
		IsAnnouncement *bool   `json:"isAnnouncement"`
	}
	if !decodeJSON(w, r, &req, 32<<10) {
		return
	}
	if req.ID != nil && *req.ID != id {
		writeError(w, http.StatusBadRequest, "channel id is immutable")
		return
	}
	patch := store.ChannelPatch{
		Name: req.Name, Description: req.Description, SortOrder: req.SortOrder,
		PostingEnabled: req.PostingEnabled, IsAnnouncement: req.IsAnnouncement,
	}
	if req.ReadOnly != nil && req.PostingEnabled == nil {
		v := !*req.ReadOnly
		patch.PostingEnabled = &v
	}
	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if n := utf8.RuneCountInString(name); n < 1 || n > 64 {
			writeError(w, http.StatusBadRequest, "invalid channel name")
			return
		}
		patch.Name = &name
	}
	ch, err := s.Store.UpdateChannel(id, patch)
	if err != nil {
		s.storeError(w, err)
		return
	}
	s.audit(r, "channel.update", id)
	writeJSON(w, http.StatusOK, map[string]any{"channel": ch})
}

func (s *Server) handleAdminChannelDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.Store.DeleteChannel(id); err != nil {
		s.storeError(w, err)
		return
	}
	s.audit(r, "channel.delete", id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAdminPosts(w http.ResponseWriter, r *http.Request) {
	page, limit := parsePageParams(r)
	q := r.URL.Query()
	f := store.AdminPostFilter{
		Page: page, Limit: limit, Q: q.Get("q"), ChannelID: q.Get("channelId"),
		Visibility: q.Get("visibility"), AuthorBFID: q.Get("author"), Status: q.Get("status"),
	}
	items, total, err := s.Store.ListAdminPosts(f)
	if err != nil {
		s.storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": items, "total": total, "page": page, "pageSize": limit,
		"totalPages": totalPages(total, limit),
	})
}

func (s *Server) handleAdminPostPatch(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	before, err := s.Store.GetPost(id, "", true)
	if err != nil {
		s.storeError(w, err)
		return
	}
	var req struct {
		Title           *string `json:"title"`
		ContentMarkdown *string `json:"contentMarkdown"`
		Visibility      *string `json:"visibility"`
		Pinned          *bool   `json:"pinned"`
		ChannelID       *string `json:"channelId"`
	}
	if !decodeJSON(w, r, &req, 512<<10) {
		return
	}
	if req.Title != nil {
		t := strings.TrimSpace(*req.Title)
		if n := utf8.RuneCountInString(t); n < 1 || n > 120 {
			writeError(w, http.StatusBadRequest, "invalid title")
			return
		}
		req.Title = &t
	}
	if req.ContentMarkdown != nil {
		if n := utf8.RuneCountInString(*req.ContentMarkdown); n < 1 || n > 20000 {
			writeError(w, http.StatusBadRequest, "invalid content")
			return
		}
	}
	if req.Visibility != nil && *req.Visibility != "public" && *req.Visibility != "private" {
		writeError(w, http.StatusBadRequest, "invalid visibility")
		return
	}
	post, err := s.Store.UpdatePost(id, "", true, store.PostPatch{
		Title: req.Title, ContentMarkdown: req.ContentMarkdown, Visibility: req.Visibility,
		Pinned: req.Pinned, ChannelID: req.ChannelID,
	})
	if err != nil {
		s.storeError(w, err)
		return
	}
	if before.Visibility == "public" && post.Visibility == "private" {
		s.emit("post.deleted", map[string]any{"id": post.ID}, "")
		s.emit("post.updated", post, post.UserID)
	} else if post.Visibility == "private" {
		s.emit("post.updated", post, post.UserID)
	} else {
		s.emit("post.updated", post, "")
	}
	s.audit(r, "post.update", id)
	writeJSON(w, http.StatusOK, map[string]any{"post": post})
}

func (s *Server) handleAdminPostDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	post, err := s.Store.DeletePost(id, "", true)
	if err != nil {
		s.storeError(w, err)
		return
	}
	if post.Visibility == "private" {
		s.emit("post.deleted", map[string]any{"id": post.ID}, post.UserID)
	} else {
		s.emit("post.deleted", map[string]any{"id": post.ID}, "")
	}
	s.audit(r, "post.delete", id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAdminPostReply(w http.ResponseWriter, r *http.Request) {
	postID := r.PathValue("id")
	post, err := s.Store.GetPost(postID, "", true)
	if err != nil {
		s.storeError(w, err)
		return
	}
	var req struct {
		ID      string `json:"id"`
		Content string `json:"content"`
	}
	if !decodeJSON(w, r, &req, 64<<10) {
		return
	}
	if n := utf8.RuneCountInString(req.Content); n < 1 || n > 2000 {
		writeError(w, http.StatusBadRequest, "invalid content")
		return
	}
	reply, err := s.Store.CreateReply(postID, req.ID, "", true, req.Content)
	if err != nil {
		s.storeError(w, err)
		return
	}
	count, _ := s.Store.ReplyCount(postID)
	audience := ""
	if post.Visibility == "private" {
		audience = post.UserID
	}
	s.emit("reply.created", reply, audience)
	if post.UserID != "" {
		s.notify(post.UserID, "reply.created", map[string]any{
			"postId": postID, "replyId": reply.ID, "by": reply.Author, "content": reply.Content,
		})
	}
	s.audit(r, "post.reply", postID)
	writeJSON(w, http.StatusOK, map[string]any{"reply": reply, "replyCount": count})
}

func (s *Server) handleAdminReplies(w http.ResponseWriter, r *http.Request) {
	page, limit := parsePageParams(r)
	items, total, err := s.Store.ListAdminReplies(r.URL.Query().Get("postId"), r.URL.Query().Get("q"), page, limit)
	if err != nil {
		s.storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": items, "total": total, "page": page, "pageSize": limit,
		"totalPages": totalPages(total, limit),
	})
}

func (s *Server) handleAdminReplyDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	reply, err := s.Store.GetReply(id)
	if err != nil {
		s.storeError(w, err)
		return
	}
	if _, err := s.Store.DeleteReply(id, reply.PostID, "", true); err != nil {
		s.storeError(w, err)
		return
	}
	s.audit(r, "reply.delete", id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAdminTickets(w http.ResponseWriter, r *http.Request) {
	page, limit := parsePageParams(r)
	offset := (page - 1) * limit
	tickets, total, err := s.Store.ListAdminTickets(r.URL.Query().Get("status"), r.URL.Query().Get("q"), limit, offset)
	if err != nil {
		s.storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": tickets, "tickets": tickets, "total": total, "page": page,
		"pageSize": limit, "totalPages": totalPages(total, limit),
	})
}

func (s *Server) handleAdminTicketGet(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !store.ValidTicketID(id) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	t, err := s.Store.GetTicket(id)
	if err != nil {
		s.storeError(w, err)
		return
	}
	t.ContactAdmin = t.Contact
	writeJSON(w, http.StatusOK, map[string]any{"ticket": t})
}

func (s *Server) handleAdminTicketReply(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !store.ValidTicketID(id) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	var req struct {
		ReplyID      string `json:"reply_id"`
		ReplyIDCamel string `json:"replyId"`
		Author       string `json:"author"`
		Content      string `json:"content"`
	}
	if !decodeJSON(w, r, &req, 64<<10) {
		return
	}
	if req.ReplyID == "" {
		req.ReplyID = req.ReplyIDCamel
	}
	if req.ReplyID != "" && !store.ValidTicketID(req.ReplyID) {
		writeError(w, http.StatusBadRequest, "invalid reply id")
		return
	}
	if n := utf8.RuneCountInString(req.Content); n < 1 || n > 4000 {
		writeError(w, http.StatusBadRequest, "invalid reply content")
		return
	}
	author := strings.TrimSpace(req.Author)
	if author == "" {
		author = store.SystemAdminName
	}
	reply, dup, err := s.Store.AddTicketReply(id, req.ReplyID, author, store.SystemAdminBFID, req.Content)
	if err != nil {
		s.storeError(w, err)
		return
	}
	t, err := s.Store.GetTicket(id)
	if err != nil {
		s.storeError(w, err)
		return
	}
	if !dup && t.UserID != "" {
		s.notify(t.UserID, "ticket.reply", map[string]any{
			"ticketId": t.ID, "replyId": reply.ID, "author": reply.Author, "content": reply.Content,
		})
	}
	s.audit(r, "ticket.reply", id)
	writeJSON(w, http.StatusOK, map[string]any{"reply": reply, "duplicate": dup, "status": t.Status})
}

func (s *Server) handleAdminTicketPatch(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !store.ValidTicketID(id) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	var req struct {
		Status string `json:"status"`
	}
	if !decodeJSON(w, r, &req, 16<<10) {
		return
	}
	t, err := s.Store.SetTicketStatus(id, req.Status)
	if err != nil {
		s.storeError(w, err)
		return
	}
	s.audit(r, "ticket.status", id)
	writeJSON(w, http.StatusOK, map[string]any{"ticket": t})
}

func (s *Server) handleAdminAnnouncements(w http.ResponseWriter, r *http.Request) {
	anns, err := s.Store.ListAnnouncements(100)
	if err != nil {
		s.storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"announcements": anns})
}

func (s *Server) handleAdminAnnouncementPatch(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Title                *string `json:"title"`
		ContentMarkdown      *string `json:"contentMarkdown"`
		ContentMarkdownSnake *string `json:"content_markdown"`
		Pinned               *bool   `json:"pinned"`
	}
	if !decodeJSON(w, r, &req, 256<<10) {
		return
	}
	content := req.ContentMarkdown
	if content == nil {
		content = req.ContentMarkdownSnake
	}
	if req.Title != nil {
		t := strings.TrimSpace(*req.Title)
		if n := utf8.RuneCountInString(t); n < 1 || n > 200 {
			writeError(w, http.StatusBadRequest, "invalid title")
			return
		}
		req.Title = &t
	}
	if content != nil {
		if n := utf8.RuneCountInString(*content); n < 1 || n > 50000 {
			writeError(w, http.StatusBadRequest, "invalid content")
			return
		}
	}
	ann, err := s.Store.UpdateAnnouncement(id, req.Title, content, req.Pinned)
	if err != nil {
		s.storeError(w, err)
		return
	}
	s.audit(r, "announcement.update", id)
	writeJSON(w, http.StatusOK, map[string]any{"announcement": ann})
}

func (s *Server) handleAdminAnnouncementDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.Store.DeleteAnnouncement(id); err != nil {
		s.storeError(w, err)
		return
	}
	_ = s.Store.DeleteAnnouncementNotifications(id)
	s.audit(r, "announcement.delete", id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAdminAudit(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	entries, err := s.Store.ListAudit(limit)
	if err != nil {
		s.storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
}
