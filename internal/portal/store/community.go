package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// ChannelPatch contains optional channel edits.
type ChannelPatch struct {
	Name           *string
	Description    *string
	SortOrder      *int
	PostingEnabled *bool
	IsAnnouncement *bool
}

// SetMediaDir configures where media blobs are stored.
func (s *Store) SetMediaDir(dir string) error {
	if dir == "" {
		return errors.New("empty media dir")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	s.mediaDir = dir
	return nil
}

// MediaDir returns the configured media directory.
func (s *Store) MediaDir() string { return s.mediaDir }

// SaveMedia persists an uploaded blob and metadata row.
func (s *Store) SaveMedia(ownerID, contentType string, data []byte) (*Media, error) {
	if s.mediaDir == "" {
		return nil, errors.New("media dir not configured")
	}
	switch contentType {
	case "image/png", "image/jpeg", "image/webp":
	default:
		return nil, ErrValidation
	}
	id, err := randomHex(16)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(s.mediaDir, id), data, 0o644); err != nil {
		return nil, err
	}
	now := s.nowUnix()
	if _, err := s.db.Exec(`INSERT INTO media(id,owner_id,content_type,size,created_at) VALUES(?,?,?,?,?)`,
		id, ownerID, contentType, len(data), now); err != nil {
		_ = os.Remove(filepath.Join(s.mediaDir, id))
		return nil, err
	}
	return &Media{ID: id, URL: "/media/" + id, OwnerID: ownerID, ContentType: contentType, Size: int64(len(data)), CreatedAt: now}, nil
}

// GetMedia loads media metadata.
func (s *Store) GetMedia(id string) (*Media, error) {
	var m Media
	err := s.db.QueryRow(`SELECT id,owner_id,content_type,size,created_at FROM media WHERE id = ?`, id).
		Scan(&m.ID, &m.OwnerID, &m.ContentType, &m.Size, &m.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	m.URL = "/media/" + m.ID
	return &m, nil
}

// MediaFilePath returns the on-disk path for a media id after validation.
func (s *Store) MediaFilePath(id string) (string, error) {
	if !validHexID(id) {
		return "", ErrValidation
	}
	return filepath.Join(s.mediaDir, id), nil
}

func validHexID(id string) bool {
	if len(id) < 8 || len(id) > 64 {
		return false
	}
	for _, c := range id {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

// ListChannels returns all channels ordered by sort_order then id.
func (s *Store) ListChannels() ([]Channel, error) {
	rows, err := s.db.Query(`SELECT id,name,description,sort_order,posting_enabled,is_announcement,created_at FROM channels ORDER BY sort_order ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Channel, 0)
	for rows.Next() {
		var c Channel
		var posting, ann int
		if err := rows.Scan(&c.ID, &c.Name, &c.Description, &c.SortOrder, &posting, &ann, &c.CreatedAt); err != nil {
			return nil, err
		}
		c.PostingEnabled = posting != 0
		c.ReadOnly = !c.PostingEnabled
		c.IsAnnouncement = ann != 0
		out = append(out, c)
	}
	return out, rows.Err()
}

// GetChannel loads one channel.
func (s *Store) GetChannel(id string) (*Channel, error) {
	var c Channel
	var posting, ann int
	err := s.db.QueryRow(`SELECT id,name,description,sort_order,posting_enabled,is_announcement,created_at FROM channels WHERE id = ?`, id).
		Scan(&c.ID, &c.Name, &c.Description, &c.SortOrder, &posting, &ann, &c.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	c.PostingEnabled = posting != 0
	c.ReadOnly = !c.PostingEnabled
	c.IsAnnouncement = ann != 0
	return &c, nil
}

// CreateChannel inserts a channel with a stable id.
func (s *Store) CreateChannel(c Channel) (*Channel, error) {
	if c.ID == "" {
		id, err := randomHex(4)
		if err != nil {
			return nil, err
		}
		c.ID = "ch-" + id
	}
	if _, err := s.GetChannel(c.ID); err == nil {
		return nil, ErrConflict
	}
	now := s.nowUnix()
	_, err := s.db.Exec(`INSERT INTO channels(id,name,description,sort_order,posting_enabled,is_announcement,created_at) VALUES(?,?,?,?,?,?,?)`,
		c.ID, c.Name, c.Description, c.SortOrder, boolInt(c.PostingEnabled), boolInt(c.IsAnnouncement), now)
	if err != nil {
		if isUniqueErr(err) {
			return nil, ErrConflict
		}
		return nil, err
	}
	return s.GetChannel(c.ID)
}

// UpdateChannel edits mutable channel fields; the id never changes.
func (s *Store) UpdateChannel(id string, patch ChannelPatch) (*Channel, error) {
	c, err := s.GetChannel(id)
	if err != nil {
		return nil, err
	}
	if patch.Name != nil {
		c.Name = *patch.Name
	}
	if patch.Description != nil {
		c.Description = *patch.Description
	}
	if patch.SortOrder != nil {
		c.SortOrder = *patch.SortOrder
	}
	if patch.PostingEnabled != nil {
		c.PostingEnabled = *patch.PostingEnabled
	}
	if patch.IsAnnouncement != nil {
		c.IsAnnouncement = *patch.IsAnnouncement
	}
	if _, err := s.db.Exec(`UPDATE channels SET name=?, description=?, sort_order=?, posting_enabled=?, is_announcement=? WHERE id=?`,
		c.Name, c.Description, c.SortOrder, boolInt(c.PostingEnabled), boolInt(c.IsAnnouncement), id); err != nil {
		return nil, err
	}
	return s.GetChannel(id)
}

// DeleteChannel removes a channel and its posts.
func (s *Store) DeleteChannel(id string) error {
	if _, err := s.GetChannel(id); err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM post_images WHERE post_id IN (SELECT id FROM posts WHERE channel_id = ?)`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM post_likes WHERE post_id IN (SELECT id FROM posts WHERE channel_id = ?)`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM post_replies WHERE post_id IN (SELECT id FROM posts WHERE channel_id = ?)`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM posts WHERE channel_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM channels WHERE id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// SetMediaDirInternal keeps the field assignment private to this file.
func (s *Store) setMediaDirField(dir string) { s.mediaDir = dir }

// ---------------------------------------------------------------------------
// Posts

type postRow struct {
	Post
	liked int
}

func (s *Store) queryPosts(query string, args ...any) ([]*Post, error) {
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	var base []postRow
	for rows.Next() {
		var r postRow
		var pinned, deleted, liked int
		err := rows.Scan(&r.ID, &r.ChannelID, &r.UserID, &r.Title, &r.ContentMarkdown, &r.Visibility, &pinned, &r.CreatedAt, &r.EditedAt, &deleted, &r.LikeCount, &r.ReplyCount, &liked)
		if err != nil {
			rows.Close()
			return nil, err
		}
		r.Pinned = pinned != 0
		r.Deleted = deleted != 0
		r.DeletedAt = int64(deleted)
		r.liked = liked
		base = append(base, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	out := make([]*Post, 0, len(base))
	for _, r := range base {
		p := r.Post
		p.LikedByMe = r.liked > 0
		if u, err := s.GetUserByID(p.UserID); err == nil {
			p.Author = u.Summary()
		} else {
			p.Author = UserSummary{UserID: p.UserID, Nickname: "已删除用户"}
		}
		imgs, err := s.postImages(p.ID)
		if err != nil {
			return nil, err
		}
		p.Images = imgs
		out = append(out, &p)
	}
	return out, nil
}

func (s *Store) postImages(postID string) ([]Image, error) {
	rows, err := s.db.Query(`SELECT media_id FROM post_images WHERE post_id = ? ORDER BY sort_order ASC`, postID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Image, 0)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, Image{ID: id, URL: "/media/" + id})
	}
	return out, rows.Err()
}

const postSelectCols = `p.id,p.channel_id,p.user_id,p.title,p.content_markdown,p.visibility,p.pinned,p.created_at,p.edited_at,p.deleted_at,
 (SELECT COUNT(*) FROM post_likes l WHERE l.post_id=p.id),
 (SELECT COUNT(*) FROM post_replies r WHERE r.post_id=p.id AND r.deleted_at=0),
 (SELECT COUNT(*) FROM post_likes l WHERE l.post_id=p.id AND l.user_id=?)`

// CreatePost inserts a post and its images.
func (s *Store) CreatePost(in PostInput) (*Post, error) {
	if in.Visibility == "" {
		in.Visibility = "public"
	}
	if in.Visibility != "public" && in.Visibility != "private" {
		return nil, ErrValidation
	}
	if in.ID == "" {
		id, err := randomHex(16)
		if err != nil {
			return nil, err
		}
		in.ID = id
	}
	if len(in.ImageIDs) > 4 {
		return nil, ErrValidation
	}
	for _, mid := range in.ImageIDs {
		if _, err := s.GetMedia(mid); err != nil {
			return nil, ErrValidation
		}
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO posts(id,channel_id,user_id,title,content_markdown,visibility,pinned,created_at) VALUES(?,?,?,?,?,?,?,?)`,
		in.ID, in.ChannelID, in.UserID, in.Title, in.ContentMarkdown, in.Visibility, boolInt(in.Pinned), s.nowUnix()); err != nil {
		if isUniqueErr(err) {
			return nil, ErrConflict
		}
		return nil, err
	}
	for i, mid := range in.ImageIDs {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO post_images(post_id,media_id,sort_order) VALUES(?,?,?)`, in.ID, mid, i); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetPost(in.ID, in.UserID, false)
}

// GetPost returns a post if visible to viewerID; admin bypasses privacy checks.
func (s *Store) GetPost(id, viewerID string, admin bool) (*Post, error) {
	posts, err := s.queryPosts(`SELECT `+postSelectCols+` FROM posts p WHERE p.id = ?`, viewerID, id)
	if err != nil {
		return nil, err
	}
	if len(posts) == 0 {
		return nil, ErrNotFound
	}
	p := posts[0]
	if p.Deleted {
		return nil, ErrNotFound
	}
	if p.Visibility == "private" && !admin && p.UserID != viewerID {
		return nil, ErrNotFound
	}
	return p, nil
}

// ListChannelPosts returns visible posts in a channel with cursor paging.
func (s *Store) ListChannelPosts(channelID, viewerID, cursor string, limit int) ([]*Post, string, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	where := ` WHERE p.channel_id = ? AND p.deleted_at = 0 AND (p.visibility = 'public' OR p.user_id = ?)`
	args := []any{viewerID, channelID, viewerID}
	if cursor != "" {
		var pinned, created int64
		err := s.db.QueryRow(`SELECT pinned, created_at FROM posts WHERE id = ? AND channel_id = ?`, cursor, channelID).Scan(&pinned, &created)
		if err != nil {
			return nil, "", ErrValidation
		}
		where += ` AND (p.pinned < ? OR (p.pinned = ? AND (p.created_at < ? OR (p.created_at = ? AND p.id < ?))))`
		args = append(args, pinned, pinned, created, created, cursor)
	}
	q := `SELECT ` + postSelectCols + ` FROM posts p` + where + ` ORDER BY p.pinned DESC, p.created_at DESC, p.id DESC LIMIT ?`
	args = append(args, limit+1)
	posts, err := s.queryPosts(q, args...)
	if err != nil {
		return nil, "", err
	}
	next := ""
	if len(posts) > limit {
		posts = posts[:limit]
		next = posts[len(posts)-1].ID
	}
	return posts, next, nil
}

// ListUserPublicPosts returns public, non-deleted posts of a user.
func (s *Store) ListUserPublicPosts(userID, viewerID string) ([]*Post, error) {
	q := `SELECT ` + postSelectCols + ` FROM posts p WHERE p.user_id = ? AND p.deleted_at = 0 AND p.visibility = 'public' ORDER BY p.created_at DESC, p.id DESC LIMIT 100`
	return s.queryPosts(q, viewerID, userID)
}

// UpdatePost edits a post in place, preserving its id.
func (s *Store) UpdatePost(id, editorID string, admin bool, patch PostPatch) (*Post, error) {
	p, err := s.GetPost(id, editorID, true)
	if err != nil {
		return nil, err
	}
	if !admin && p.UserID != editorID {
		return nil, ErrForbidden
	}
	if patch.Title != nil {
		p.Title = *patch.Title
	}
	if patch.ContentMarkdown != nil {
		p.ContentMarkdown = *patch.ContentMarkdown
	}
	if patch.Visibility != nil {
		if *patch.Visibility != "public" && *patch.Visibility != "private" {
			return nil, ErrValidation
		}
		p.Visibility = *patch.Visibility
	}
	if patch.Pinned != nil && admin {
		p.Pinned = *patch.Pinned
	}
	if patch.ChannelID != nil && admin {
		if _, err := s.GetChannel(*patch.ChannelID); err != nil {
			return nil, ErrValidation
		}
		p.ChannelID = *patch.ChannelID
	}
	if patch.ImageIDs != nil {
		if len(*patch.ImageIDs) > 4 {
			return nil, ErrValidation
		}
		for _, mid := range *patch.ImageIDs {
			if _, err := s.GetMedia(mid); err != nil {
				return nil, ErrValidation
			}
		}
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE posts SET title=?, content_markdown=?, visibility=?, pinned=?, channel_id=?, edited_at=? WHERE id=?`,
		p.Title, p.ContentMarkdown, p.Visibility, boolInt(p.Pinned), p.ChannelID, s.nowUnix(), id); err != nil {
		return nil, err
	}
	if patch.ImageIDs != nil {
		if _, err := tx.Exec(`DELETE FROM post_images WHERE post_id = ?`, id); err != nil {
			return nil, err
		}
		for i, mid := range *patch.ImageIDs {
			if _, err := tx.Exec(`INSERT OR IGNORE INTO post_images(post_id,media_id,sort_order) VALUES(?,?,?)`, id, mid, i); err != nil {
				return nil, err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetPost(id, editorID, true)
}

// DeletePost soft-deletes a post.
func (s *Store) DeletePost(id, actorID string, admin bool) (*Post, error) {
	p, err := s.GetPost(id, actorID, true)
	if err != nil {
		return nil, err
	}
	if !admin && p.UserID != actorID {
		return nil, ErrForbidden
	}
	if _, err := s.db.Exec(`UPDATE posts SET deleted_at = ? WHERE id = ?`, s.nowUnix(), id); err != nil {
		return nil, err
	}
	return p, nil
}

// SetLike adds or removes a like idempotently.
func (s *Store) SetLike(postID, userID string, like bool) (changed bool, likeCount int, authorID string, err error) {
	var one int
	err = s.db.QueryRow(`SELECT 1 FROM posts WHERE id = ? AND deleted_at = 0`, postID).Scan(&one)
	if err == sql.ErrNoRows {
		return false, 0, "", ErrNotFound
	}
	if err != nil {
		return false, 0, "", err
	}
	if err := s.db.QueryRow(`SELECT user_id FROM posts WHERE id = ?`, postID).Scan(&authorID); err != nil {
		return false, 0, "", err
	}
	if like {
		res, err := s.db.Exec(`INSERT OR IGNORE INTO post_likes(post_id,user_id,created_at) VALUES(?,?,?)`, postID, userID, s.nowUnix())
		if err != nil {
			return false, 0, "", err
		}
		n, _ := res.RowsAffected()
		changed = n > 0
	} else {
		res, err := s.db.Exec(`DELETE FROM post_likes WHERE post_id = ? AND user_id = ?`, postID, userID)
		if err != nil {
			return false, 0, "", err
		}
		n, _ := res.RowsAffected()
		changed = n > 0
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM post_likes WHERE post_id = ?`, postID).Scan(&likeCount); err != nil {
		return false, 0, "", err
	}
	return changed, likeCount, authorID, nil
}

// ---------------------------------------------------------------------------
// Replies

func (s *Store) hydrateReply(base Reply) (*Reply, error) {
	if base.UserID == "" {
		// Administrator/system reply.
		base.Author = SystemAdminSummary()
		return &base, nil
	}
	if u, err := s.GetUserByID(base.UserID); err == nil {
		base.Author = u.Summary()
	} else {
		base.Author = UserSummary{UserID: base.UserID, Nickname: "已删除用户"}
	}
	return &base, nil
}

func (s *Store) queryReply(query string, args ...any) (*Reply, error) {
	var r Reply
	var userID sql.NullString
	var deleted int
	err := s.db.QueryRow(query, args...).Scan(&r.ID, &r.PostID, &userID, &r.Content, &r.CreatedAt, &r.EditedAt, &deleted)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if userID.Valid {
		r.UserID = userID.String
	}
	r.Deleted = deleted != 0
	return s.hydrateReply(r)
}

// GetReply loads one reply.
func (s *Store) GetReply(id string) (*Reply, error) {
	return s.queryReply(`SELECT id,post_id,user_id,content,created_at,edited_at,deleted_at FROM post_replies WHERE id = ?`, id)
}

// ListReplies lists non-deleted replies of a post.
func (s *Store) ListReplies(postID string) ([]*Reply, error) {
	rows, err := s.db.Query(`SELECT id,post_id,user_id,content,created_at,edited_at,deleted_at FROM post_replies WHERE post_id = ? AND deleted_at = 0 ORDER BY created_at ASC, id ASC`, postID)
	if err != nil {
		return nil, err
	}
	var bases []Reply
	for rows.Next() {
		var r Reply
		var userID sql.NullString
		var deleted int
		if err := rows.Scan(&r.ID, &r.PostID, &userID, &r.Content, &r.CreatedAt, &r.EditedAt, &deleted); err != nil {
			rows.Close()
			return nil, err
		}
		if userID.Valid {
			r.UserID = userID.String
		}
		r.Deleted = deleted != 0
		bases = append(bases, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	out := make([]*Reply, 0, len(bases))
	for _, b := range bases {
		r, err := s.hydrateReply(b)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

// CreateReply inserts a reply; admin replies use the system administrator identity.
func (s *Store) CreateReply(postID, replyID, userID string, admin bool, content string) (*Reply, error) {
	if replyID == "" {
		id, err := randomHex(16)
		if err != nil {
			return nil, err
		}
		replyID = id
	}
	var existingPost string
	err := s.db.QueryRow(`SELECT post_id FROM post_replies WHERE id = ?`, replyID).Scan(&existingPost)
	if err == nil {
		if existingPost != postID {
			return nil, ErrConflict
		}
		return s.GetReply(replyID)
	}
	if err != sql.ErrNoRows {
		return nil, err
	}
	var userArg any
	authorType := "user"
	display := ""
	bfid := 0
	if admin {
		authorType = "admin"
		display = SystemAdminName
		bfid = SystemAdminBFID
		userArg = nil
	} else {
		userArg = userID
	}
	_, err = s.db.Exec(`INSERT INTO post_replies(id,post_id,user_id,author_type,author_display,author_bfid,content,created_at) VALUES(?,?,?,?,?,?,?,?)`,
		replyID, postID, userArg, authorType, display, bfid, content, s.nowUnix())
	if err != nil {
		if isUniqueErr(err) {
			return s.GetReply(replyID)
		}
		return nil, err
	}
	return s.GetReply(replyID)
}

// DeleteReply soft-deletes a reply (author or admin).
func (s *Store) DeleteReply(replyID, postID, actorID string, admin bool) (*Reply, error) {
	r, err := s.GetReply(replyID)
	if err != nil {
		return nil, err
	}
	if r.PostID != postID || r.Deleted {
		return nil, ErrNotFound
	}
	if !admin && (r.UserID == "" || r.UserID != actorID) {
		return nil, ErrForbidden
	}
	if _, err := s.db.Exec(`UPDATE post_replies SET deleted_at = ? WHERE id = ?`, s.nowUnix(), replyID); err != nil {
		return nil, err
	}
	return r, nil
}

// ReplyCount counts non-deleted replies for a post.
func (s *Store) ReplyCount(postID string) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM post_replies WHERE post_id = ? AND deleted_at = 0`, postID).Scan(&n)
	return n, err
}

// ---------------------------------------------------------------------------
// Announcements

const annCols = `id,title,content_markdown,version_tag,pinned,created_at,updated_at`

func scanAnnouncement(sc rowScanner) (*Announcement, error) {
	var a Announcement
	var pinned int
	if err := sc.Scan(&a.ID, &a.Title, &a.ContentMarkdown, &a.VersionTag, &pinned, &a.CreatedAt, &a.UpdatedAt); err != nil {
		return nil, err
	}
	a.Pinned = pinned != 0
	return &a, nil
}

// CreateAnnouncement publishes an announcement, idempotent by versionTag and id.
func (s *Store) CreateAnnouncement(in AnnouncementInput) (*Announcement, bool, error) {
	if in.ID != "" {
		if a, err := s.GetAnnouncement(in.ID); err == nil {
			return a, true, nil
		}
	}
	if in.VersionTag != "" {
		var id string
		err := s.db.QueryRow(`SELECT id FROM announcements WHERE version_tag = ?`, in.VersionTag).Scan(&id)
		if err == nil {
			a, gerr := s.GetAnnouncement(id)
			if gerr != nil {
				return nil, false, gerr
			}
			return a, true, nil
		}
		if err != sql.ErrNoRows {
			return nil, false, err
		}
	}
	if in.ID == "" {
		id, err := randomHex(16)
		if err != nil {
			return nil, false, err
		}
		in.ID = id
	}
	now := s.nowUnix()
	created := in.CreatedAt
	if created <= 0 {
		created = now
	}
	_, err := s.db.Exec(`INSERT INTO announcements(id,title,content_markdown,version_tag,pinned,created_at,updated_at) VALUES(?,?,?,?,?,?,?)`,
		in.ID, in.Title, in.ContentMarkdown, in.VersionTag, boolInt(in.Pinned), created, now)
	if err != nil {
		if isUniqueErr(err) {
			if in.VersionTag != "" {
				var id string
				if qerr := s.db.QueryRow(`SELECT id FROM announcements WHERE version_tag = ?`, in.VersionTag).Scan(&id); qerr == nil {
					a, gerr := s.GetAnnouncement(id)
					if gerr == nil {
						return a, true, nil
					}
				}
			}
			if a, gerr := s.GetAnnouncement(in.ID); gerr == nil {
				return a, true, nil
			}
		}
		return nil, false, err
	}
	a, err := s.GetAnnouncement(in.ID)
	return a, false, err
}

// DeleteAnnouncementNotifications removes per-user notices that point at an
// announcement which no longer exists, so the inbox cannot show a dead entry.
func (s *Store) DeleteAnnouncementNotifications(id string) error {
	_, err := s.db.Exec(`DELETE FROM notifications WHERE type = 'announcement.published' AND json_extract(payload, '$.announcementId') = ?`, id)
	return err
}

// GetAnnouncement loads one announcement.
func (s *Store) GetAnnouncement(id string) (*Announcement, error) {
	a, err := scanAnnouncement(s.db.QueryRow(`SELECT `+annCols+` FROM announcements WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	return a, err
}

// ListAnnouncements lists announcements ordered by pinned then newest.
func (s *Store) ListAnnouncements(limit int) ([]*Announcement, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	rows, err := s.db.Query(`SELECT `+annCols+` FROM announcements ORDER BY pinned DESC, created_at DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*Announcement, 0)
	for rows.Next() {
		a, err := scanAnnouncement(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// UpdateAnnouncement edits title/content/pinned.
func (s *Store) UpdateAnnouncement(id string, title, content *string, pinned *bool) (*Announcement, error) {
	a, err := s.GetAnnouncement(id)
	if err != nil {
		return nil, err
	}
	if title != nil {
		a.Title = *title
	}
	if content != nil {
		a.ContentMarkdown = *content
	}
	if pinned != nil {
		a.Pinned = *pinned
	}
	if _, err := s.db.Exec(`UPDATE announcements SET title=?, content_markdown=?, pinned=?, updated_at=? WHERE id=?`,
		a.Title, a.ContentMarkdown, boolInt(a.Pinned), s.nowUnix(), id); err != nil {
		return nil, err
	}
	return s.GetAnnouncement(id)
}

// DeleteAnnouncement removes an announcement.
func (s *Store) DeleteAnnouncement(id string) error {
	res, err := s.db.Exec(`DELETE FROM announcements WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func marshalJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(b)
}
