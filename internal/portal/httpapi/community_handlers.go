package httpapi

import (
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"obrt/internal/portal/store"
)

func (s *Server) handleChannels(w http.ResponseWriter, r *http.Request) {
	channels, err := s.Store.ListChannels()
	if err != nil {
		s.storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"channels": channels})
}

func (s *Server) handleChannelPosts(w http.ResponseWriter, r *http.Request) {
	channelID := r.PathValue("id")
	if _, err := s.Store.GetChannel(channelID); err != nil {
		s.storeError(w, err)
		return
	}
	viewerID := ""
	if u, ok := s.currentUser(r); ok {
		viewerID = u.UserID
	}
	limit := 20
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > 50 {
		limit = 50
	}
	posts, next, err := s.Store.ListChannelPosts(channelID, viewerID, r.URL.Query().Get("cursor"), limit)
	if err != nil {
		s.storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"posts": posts, "nextCursor": next})
}

func (s *Server) handlePostCreate(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	if u.MutedUntil > nowUnix() {
		writeError(w, http.StatusForbidden, "user is muted")
		return
	}
	var req struct {
		ID              string   `json:"id"`
		ChannelID       string   `json:"channelId"`
		Title           string   `json:"title"`
		ContentMarkdown string   `json:"contentMarkdown"`
		ImageIDs        []string `json:"imageIds"`
		Visibility      string   `json:"visibility"`
	}
	if !decodeJSON(w, r, &req, 512<<10) {
		return
	}
	title := strings.TrimSpace(req.Title)
	if n := utf8.RuneCountInString(title); n < 1 || n > 120 {
		writeError(w, http.StatusBadRequest, "invalid title")
		return
	}
	if n := utf8.RuneCountInString(req.ContentMarkdown); n < 1 || n > 20000 {
		writeError(w, http.StatusBadRequest, "invalid content")
		return
	}
	if req.Visibility == "" {
		req.Visibility = "public"
	}
	if req.Visibility != "public" && req.Visibility != "private" {
		writeError(w, http.StatusBadRequest, "invalid visibility")
		return
	}
	if len(req.ImageIDs) > 4 {
		writeError(w, http.StatusBadRequest, "too many images")
		return
	}
	ch, err := s.Store.GetChannel(req.ChannelID)
	if err != nil {
		s.storeError(w, err)
		return
	}
	if !ch.PostingEnabled {
		writeError(w, http.StatusForbidden, "channel is read-only")
		return
	}
	if req.ID != "" && (len(req.ID) < 8 || len(req.ID) > 64) {
		writeError(w, http.StatusBadRequest, "invalid post id")
		return
	}
	in := store.PostInput{
		ID:              req.ID,
		ChannelID:       req.ChannelID,
		UserID:          u.UserID,
		Title:           title,
		ContentMarkdown: req.ContentMarkdown,
		ImageIDs:        req.ImageIDs,
		Visibility:      req.Visibility,
	}
	post, err := s.Store.CreatePost(in)
	if err != nil {
		s.storeError(w, err)
		return
	}
	if post.Visibility == "public" {
		s.fanoutNewPost(post, u)
	}
	s.emitPostEvent("post.created", post, u)
	writeJSON(w, http.StatusOK, map[string]any{"post": post})
}

func (s *Server) fanoutNewPost(post *store.Post, author *store.User) {
	followers, err := s.Store.ListFollowerIDs(author.UserID)
	if err != nil {
		return
	}
	payload := map[string]any{
		"postId": post.ID, "channelId": post.ChannelID, "title": post.Title,
		"author": author.Summary(),
	}
	for _, id := range followers {
		if id == author.UserID {
			continue
		}
		s.notify(id, "post.created", payload)
	}
}

func (s *Server) emitPostEvent(typ string, post *store.Post, author *store.User) {
	if post.Visibility == "private" {
		s.emit(typ, post, author.UserID)
		return
	}
	s.emit(typ, post, "")
}

func (s *Server) handlePostGet(w http.ResponseWriter, r *http.Request) {
	viewerID := ""
	if u, ok := s.currentUser(r); ok {
		viewerID = u.UserID
	}
	post, err := s.Store.GetPost(r.PathValue("id"), viewerID, false)
	if err != nil {
		s.storeError(w, err)
		return
	}
	replies, err := s.Store.ListReplies(post.ID)
	if err != nil {
		s.storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"post": post, "replies": replies})
}

func (s *Server) handlePostPatch(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	if u.MutedUntil > nowUnix() {
		writeError(w, http.StatusForbidden, "user is muted")
		return
	}
	id := r.PathValue("id")
	before, err := s.Store.GetPost(id, u.UserID, false)
	if err != nil {
		s.storeError(w, err)
		return
	}
	if before.UserID != u.UserID {
		writeError(w, http.StatusForbidden, "not the author")
		return
	}
	var req struct {
		Title           *string   `json:"title"`
		ContentMarkdown *string   `json:"contentMarkdown"`
		ImageIDs        *[]string `json:"imageIds"`
		Visibility      *string   `json:"visibility"`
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
	if req.ImageIDs != nil && len(*req.ImageIDs) > 4 {
		writeError(w, http.StatusBadRequest, "too many images")
		return
	}
	patch := store.PostPatch{
		Title:           req.Title,
		ContentMarkdown: req.ContentMarkdown,
		ImageIDs:        req.ImageIDs,
		Visibility:      req.Visibility,
	}
	post, err := s.Store.UpdatePost(id, u.UserID, false, patch)
	if err != nil {
		s.storeError(w, err)
		return
	}
	if before.Visibility == "public" && post.Visibility == "private" {
		// Other clients must drop the post; only the author gets the private update.
		s.emit("post.deleted", map[string]any{"id": post.ID}, "")
		s.emit("post.updated", post, u.UserID)
	} else {
		s.emitPostEvent("post.updated", post, u)
		if before.Visibility == "private" && post.Visibility == "public" {
			s.fanoutNewPost(post, u)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"post": post})
}

// actor resolves either a community user or an administrator token.
func (s *Server) actor(r *http.Request) (*store.User, *adminPrincipal, bool) {
	if u, ok := s.currentUser(r); ok {
		return u, nil, true
	}
	if admin, err := s.authenticateAdmin(r); err == nil && admin != nil {
		return nil, admin, true
	}
	return nil, nil, false
}

func (s *Server) handlePostDelete(w http.ResponseWriter, r *http.Request) {
	u, admin, ok := s.actor(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	id := r.PathValue("id")
	actorID := ""
	isAdmin := admin != nil
	if u != nil {
		actorID = u.UserID
		if u.MutedUntil > nowUnix() {
			writeError(w, http.StatusForbidden, "user is muted")
			return
		}
	}
	before, err := s.Store.GetPost(id, actorID, isAdmin)
	if err != nil {
		s.storeError(w, err)
		return
	}
	if !isAdmin && before.UserID != actorID {
		writeError(w, http.StatusForbidden, "not the author")
		return
	}
	post, err := s.Store.DeletePost(id, actorID, isAdmin)
	if err != nil {
		s.storeError(w, err)
		return
	}
	if post.Visibility == "private" {
		s.emit("post.deleted", map[string]any{"id": post.ID}, post.UserID)
	} else {
		s.emit("post.deleted", map[string]any{"id": post.ID}, "")
	}
	if admin != nil {
		s.Store.AddAudit(admin.ID, admin.Username, "post.delete", post.ID)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleLike(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	post, err := s.Store.GetPost(id, u.UserID, false)
	if err != nil {
		s.storeError(w, err)
		return
	}
	like := r.Method == http.MethodPost
	changed, count, authorID, err := s.Store.SetLike(id, u.UserID, like)
	if err != nil {
		s.storeError(w, err)
		return
	}
	audience := ""
	if post.Visibility == "private" {
		audience = post.UserID
	}
	if changed {
		s.emit("post.liked", map[string]any{
			"postId": id, "liked": like, "likeCount": count,
			"userId": u.UserID, "bfid": u.BFID,
		}, audience)
		if like && authorID != u.UserID {
			s.notify(authorID, "post.liked", map[string]any{
				"postId": id, "by": u.Summary(),
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"liked": like, "likeCount": count})
}

func (s *Server) handleRepliesList(w http.ResponseWriter, r *http.Request) {
	viewerID := ""
	if u, ok := s.currentUser(r); ok {
		viewerID = u.UserID
	}
	post, err := s.Store.GetPost(r.PathValue("id"), viewerID, false)
	if err != nil {
		s.storeError(w, err)
		return
	}
	replies, err := s.Store.ListReplies(post.ID)
	if err != nil {
		s.storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"replies": replies})
}

func (s *Server) handleReplyCreate(w http.ResponseWriter, r *http.Request) {
	u, admin, ok := s.actor(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	isAdmin := admin != nil
	userID := ""
	if u != nil {
		userID = u.UserID
		if u.MutedUntil > nowUnix() {
			writeError(w, http.StatusForbidden, "user is muted")
			return
		}
	}
	postID := r.PathValue("id")
	post, err := s.Store.GetPost(postID, userID, isAdmin)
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
	if req.ID != "" && (len(req.ID) < 8 || len(req.ID) > 64) {
		writeError(w, http.StatusBadRequest, "invalid reply id")
		return
	}
	if req.ID != "" {
		if existing, err := s.Store.GetReply(req.ID); err == nil {
			if existing.PostID != postID {
				writeError(w, http.StatusConflict, "reply id conflict")
				return
			}
			count, _ := s.Store.ReplyCount(postID)
			writeJSON(w, http.StatusOK, map[string]any{"reply": existing, "replyCount": count})
			return
		}
	}
	reply, err := s.Store.CreateReply(postID, req.ID, userID, isAdmin, req.Content)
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
	if post.UserID != userID {
		s.notify(post.UserID, "reply.created", map[string]any{
			"postId": postID, "replyId": reply.ID, "by": reply.Author, "content": reply.Content,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"reply": reply, "replyCount": count})
}

func (s *Server) handleReplyDelete(w http.ResponseWriter, r *http.Request) {
	u, admin, ok := s.actor(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	userID := ""
	isAdmin := admin != nil
	if u != nil {
		userID = u.UserID
	}
	postID := r.PathValue("id")
	replyID := r.PathValue("replyId")
	reply, err := s.Store.DeleteReply(replyID, postID, userID, isAdmin)
	if err != nil {
		s.storeError(w, err)
		return
	}
	_ = reply
	if admin != nil {
		s.Store.AddAudit(admin.ID, admin.Username, "reply.delete", replyID)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleUserProfile(w http.ResponseWriter, r *http.Request) {
	bfid, err := strconv.Atoi(r.PathValue("bfid"))
	if err != nil || bfid <= 0 {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	target, err := s.Store.GetUserByBFID(bfid)
	if err != nil {
		s.storeError(w, err)
		return
	}
	if target.DeletedAt != 0 {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	viewerID := ""
	if u, ok := s.currentUser(r); ok {
		viewerID = u.UserID
	}
	posts, err := s.Store.ListUserPublicPosts(target.UserID, viewerID)
	if err != nil {
		s.storeError(w, err)
		return
	}
	isFollowing := viewerID != "" && s.Store.IsFollowing(viewerID, target.UserID)
	writeJSON(w, http.StatusOK, map[string]any{
		"user": target, "posts": posts, "isFollowing": isFollowing,
		"followerCount": target.FollowerCount, "followingCount": target.FollowingCount,
		"isMe": viewerID != "" && viewerID == target.UserID,
	})
}

func (s *Server) handleFollow(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	if u.AccountType == "guest" {
		writeError(w, http.StatusForbidden, "guest cannot follow users")
		return
	}
	bfid, err := strconv.Atoi(r.PathValue("bfid"))
	if err != nil {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	target, err := s.Store.GetUserByBFID(bfid)
	if err != nil || target.DeletedAt != 0 {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	if target.UserID == u.UserID {
		writeError(w, http.StatusBadRequest, "cannot follow yourself")
		return
	}
	if r.Method == http.MethodPost {
		created, count, err := s.Store.Follow(u.UserID, target.UserID)
		if err != nil {
			s.storeError(w, err)
			return
		}
		if created {
			s.notify(target.UserID, "follow.created", map[string]any{
				"follower": u.Summary(), "followerBfid": u.BFID,
			})
			s.emit("follow.created", map[string]any{
				"followerId": u.UserID, "followerBfid": u.BFID,
				"followeeId": target.UserID, "followeeBfid": target.BFID,
			}, "")
		}
		writeJSON(w, http.StatusOK, map[string]any{"following": true, "followerCount": count})
		return
	}
	count, err := s.Store.Unfollow(u.UserID, target.UserID)
	if err != nil {
		s.storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"following": false, "followerCount": count})
}

func (s *Server) handleAnnouncementsList(w http.ResponseWriter, r *http.Request) {
	limit := 20
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > 100 {
		limit = 100
	}
	anns, err := s.Store.ListAnnouncements(limit)
	if err != nil {
		s.storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"announcements": anns})
}

func (s *Server) handleAnnouncementPublish(w http.ResponseWriter, r *http.Request) {
	if !s.authorizeAnnounce(r) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("X-Community-Token") != "" || r.Header.Get("X-Announce-Token") != "" {
			writeError(w, http.StatusForbidden, "forbidden")
		} else {
			writeError(w, http.StatusUnauthorized, "announcement authentication required")
		}
		return
	}
	var req struct {
		ID                   string `json:"id"`
		Title                string `json:"title"`
		ContentMarkdown      string `json:"contentMarkdown"`
		ContentMarkdownSnake string `json:"content_markdown"`
		Content              string `json:"content"`
		VersionTag           string `json:"versionTag"`
		VersionTagSnake      string `json:"version_tag"`
		Pinned               bool   `json:"pinned"`
		PublishedAt          int64  `json:"publishedAt"`
		PublishedAtSnake     int64  `json:"published_at"`
	}
	if !decodeJSON(w, r, &req, 256<<10) {
		return
	}
	title := strings.TrimSpace(req.Title)
	if n := utf8.RuneCountInString(title); n < 1 || n > 200 {
		writeError(w, http.StatusBadRequest, "invalid title")
		return
	}
	content := req.ContentMarkdown
	if content == "" {
		content = req.ContentMarkdownSnake
	}
	if content == "" {
		content = req.Content
	}
	if n := utf8.RuneCountInString(content); n < 1 || n > 50000 {
		writeError(w, http.StatusBadRequest, "invalid content")
		return
	}
	versionTag := req.VersionTag
	if versionTag == "" {
		versionTag = req.VersionTagSnake
	}
	if len(versionTag) > 64 {
		writeError(w, http.StatusBadRequest, "invalid version tag")
		return
	}
	if req.ID != "" && (len(req.ID) < 4 || len(req.ID) > 64) {
		writeError(w, http.StatusBadRequest, "invalid id")
		return
	}
	createdAt := req.PublishedAt
	if createdAt == 0 {
		createdAt = req.PublishedAtSnake
	}
	ann, dup, err := s.Store.CreateAnnouncement(store.AnnouncementInput{
		ID: req.ID, Title: title, ContentMarkdown: content,
		VersionTag: versionTag, Pinned: req.Pinned, CreatedAt: createdAt,
	})
	if err != nil {
		s.storeError(w, err)
		return
	}
	if !dup {
		s.emit("announcement.published", ann, "")
		if ids, err := s.Store.ListAllUserIDs(); err == nil {
			for _, uid := range ids {
				s.notify(uid, "announcement.published", map[string]any{
					"announcementId": ann.ID, "title": ann.Title, "versionTag": ann.VersionTag,
				})
			}
		}
	}
	if admin := adminFrom(r); admin != nil {
		s.Store.AddAudit(admin.ID, admin.Username, "announcement.publish", ann.ID)
	} else if admin, err := s.authenticateAdmin(r); err == nil && admin != nil {
		s.Store.AddAudit(admin.ID, admin.Username, "announcement.publish", ann.ID)
	}
	writeJSON(w, http.StatusOK, map[string]any{"announcement": ann, "duplicate": dup, "id": ann.ID})
}

func (s *Server) handleNotifications(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	limit := 20
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > 100 {
		limit = 100
	}
	list, unread, err := s.Store.ListNotifications(u.UserID, limit)
	if err != nil {
		s.storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"notifications": list, "unreadCount": unread})
}

func (s *Server) handleNotificationsRead(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var req struct {
		IDs []string `json:"ids"`
		All bool     `json:"all"`
	}
	if !decodeJSON(w, r, &req, 64<<10) {
		return
	}
	unread, err := s.Store.MarkNotificationsRead(u.UserID, req.IDs, req.All)
	if err != nil {
		s.storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"unreadCount": unread})
}

func (s *Server) handleConsentGet(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"consentVersion": u.ConsentVersion, "consentedAt": u.ConsentedAt,
		"accepted": u.ConsentVersion != "",
	})
}

func (s *Server) handleConsentSet(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Version  string `json:"version"`
		Accepted bool   `json:"accepted"`
	}
	if !decodeJSON(w, r, &req, 16<<10) {
		return
	}
	version := strings.TrimSpace(req.Version)
	if req.Accepted && (version == "" || len(version) > 64) {
		writeError(w, http.StatusBadRequest, "invalid consent version")
		return
	}
	updated, err := s.Store.SetConsent(u.UserID, version, req.Accepted)
	if err != nil {
		s.storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "accepted": updated.ConsentVersion != "",
		"consentVersion": updated.ConsentVersion, "consentedAt": updated.ConsentedAt,
	})
}

func (s *Server) handleTelemetry(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var req struct {
		QQVersion  string  `json:"qqVersion"`
		Online     bool    `json:"online"`
		MemoryMB   float64 `json:"memoryMB"`
		CPUPercent float64 `json:"cpuPercent"`
		OS         string  `json:"os"`
		Instances  int     `json:"instances"`
	}
	if !decodeJSON(w, r, &req, 32<<10) {
		return
	}
	if len(req.QQVersion) > 64 || len(req.OS) > 64 {
		writeError(w, http.StatusBadRequest, "invalid telemetry")
		return
	}
	if req.MemoryMB < 0 || req.MemoryMB > 1<<20 || req.CPUPercent < 0 || req.CPUPercent > 100 || req.Instances < 0 || req.Instances > 1000 {
		writeError(w, http.StatusBadRequest, "invalid telemetry values")
		return
	}
	if u.ConsentVersion == "" {
		writeError(w, http.StatusForbidden, "consent required")
		return
	}
	normalized := store.NormalizeOS(req.OS)
	_, err := s.Store.UpdateTelemetry(u.UserID, store.TelemetrySnapshot{
		QQVersion: req.QQVersion, Online: req.Online, MemoryMB: req.MemoryMB,
		CPUPercent: req.CPUPercent, OS: normalized, Instances: req.Instances,
	})
	if err != nil {
		s.storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "os": normalized, "normalizedOS": normalized})
}
