package store

import (
	"database/sql"
	"strings"
)

// NormalizeOS maps client OS strings into display buckets. Windows versions collapse to Windows.
func NormalizeOS(raw string) string {
	v := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case v == "":
		return ""
	case strings.Contains(v, "windows") || strings.HasPrefix(v, "win"):
		return "Windows"
	case strings.Contains(v, "linux"):
		return "Linux"
	case strings.Contains(v, "darwin") || strings.Contains(v, "macos") || strings.Contains(v, "mac os"):
		return "macOS"
	case strings.Contains(v, "android"):
		return "Android"
	case strings.Contains(v, "ios"):
		return "iOS"
	default:
		return strings.TrimSpace(raw)
	}
}

// EnsureDefaultAdmin creates the bootstrap administrator when no admins exist.
func (s *Store) EnsureDefaultAdmin(username, passwordHash string) (bool, error) {
	if username == "" {
		username = "admin"
	}
	var count int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM admins`).Scan(&count); err != nil {
		return false, err
	}
	if count > 0 {
		return false, nil
	}
	_, err := s.CreateAdmin(username, passwordHash, "superadmin")
	if err == ErrConflict {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// CreateAdmin inserts a portal administrator.
func (s *Store) CreateAdmin(username, passwordHash, role string) (*Admin, error) {
	if role == "" {
		role = "admin"
	}
	var one int
	err := s.db.QueryRow(`SELECT 1 FROM admins WHERE username = ? COLLATE NOCASE`, username).Scan(&one)
	if err == nil {
		return nil, ErrConflict
	}
	if err != sql.ErrNoRows {
		return nil, err
	}
	id, err := randomHex(16)
	if err != nil {
		return nil, err
	}
	now := s.nowUnix()
	if _, err := s.db.Exec(`INSERT INTO admins(id,username,password_hash,role,status,created_at) VALUES(?,?,?,?,'active',?)`,
		id, username, passwordHash, role, now); err != nil {
		if isUniqueErr(err) {
			return nil, ErrConflict
		}
		return nil, err
	}
	return &Admin{ID: id, Username: username, PasswordHash: passwordHash, Role: role, Status: "active", CreatedAt: now}, nil
}

// GetAdminByID loads an administrator by its id.
func (s *Store) GetAdminByID(id string) (*Admin, error) {
	return s.getAdmin(`WHERE id = ?`, id)
}

// GetAdminByUsername loads an administrator by username.
func (s *Store) GetAdminByUsername(username string) (*Admin, error) {
	return s.getAdmin(`WHERE username = ? COLLATE NOCASE`, username)
}

func (s *Store) getAdmin(where string, arg any) (*Admin, error) {
	var a Admin
	var lastLogin int64
	err := s.db.QueryRow(`SELECT id,username,password_hash,role,status,created_at,last_login FROM admins `+where, arg).
		Scan(&a.ID, &a.Username, &a.PasswordHash, &a.Role, &a.Status, &a.CreatedAt, &lastLogin)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	a.LastLogin = lastLogin
	return &a, nil
}

// ListAdmins returns all administrators (without password hashes in JSON).
func (s *Store) ListAdmins() ([]*Admin, error) {
	rows, err := s.db.Query(`SELECT id,username,password_hash,role,status,created_at,last_login FROM admins ORDER BY created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*Admin, 0)
	for rows.Next() {
		var a Admin
		var lastLogin int64
		if err := rows.Scan(&a.ID, &a.Username, &a.PasswordHash, &a.Role, &a.Status, &a.CreatedAt, &lastLogin); err != nil {
			return nil, err
		}
		a.LastLogin = lastLogin
		out = append(out, &a)
	}
	return out, rows.Err()
}

// UpdateAdminPassword stores a new password hash for one administrator.
func (s *Store) UpdateAdminPassword(id, passwordHash string) error {
	res, err := s.db.Exec(`UPDATE admins SET password_hash = ? WHERE id = ?`, passwordHash, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteAdmin removes an administrator and its sessions.
func (s *Store) DeleteAdmin(id string) error {
	res, err := s.db.Exec(`DELETE FROM admins WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	_, _ = s.db.Exec(`DELETE FROM admin_sessions WHERE admin_id = ?`, id)
	return nil
}

// CreateAdminSession stores a hashed admin session token.
func (s *Store) CreateAdminSession(adminID, tokenHash, csrf string, expiresAt int64) error {
	_, err := s.db.Exec(`INSERT INTO admin_sessions(token_hash,admin_id,csrf,created_at,expires_at) VALUES(?,?,?,?,?)`,
		tokenHash, adminID, csrf, s.nowUnix(), expiresAt)
	if err == nil {
		_, _ = s.db.Exec(`UPDATE admins SET last_login = ? WHERE id = ?`, s.nowUnix(), adminID)
	}
	return err
}

// GetAdminSession returns the active admin session for a token hash.
func (s *Store) GetAdminSession(tokenHash string, now int64) (*AdminSession, error) {
	var adminID, csrf string
	var expires int64
	err := s.db.QueryRow(`SELECT admin_id,csrf,expires_at FROM admin_sessions WHERE token_hash = ?`, tokenHash).Scan(&adminID, &csrf, &expires)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if expires <= now {
		_, _ = s.db.Exec(`DELETE FROM admin_sessions WHERE token_hash = ?`, tokenHash)
		return nil, ErrNotFound
	}
	a, err := s.GetAdminByID(adminID)
	if err != nil {
		return nil, ErrNotFound
	}
	if a.Status != "active" {
		return nil, ErrForbidden
	}
	return &AdminSession{TokenHash: tokenHash, CSRF: csrf, Admin: a, ExpiresAt: expires}, nil
}

// DeleteAdminSession revokes one admin session.
func (s *Store) DeleteAdminSession(tokenHash string) error {
	_, err := s.db.Exec(`DELETE FROM admin_sessions WHERE token_hash = ?`, tokenHash)
	return err
}

// AdminUserViewFromUser converts a user into the admin list row.
func (s *Store) AdminUserViewFromUser(u *User, now int64) AdminUserView {
	v := AdminUserView{
		UserID:         u.UserID,
		BFID:           u.BFID,
		Username:       u.Username,
		Nickname:       u.Nickname,
		AvatarURL:      u.AvatarURL,
		Bio:            u.Bio,
		AccountType:    u.AccountType,
		Role:           u.Role,
		CreatedAt:      u.CreatedAt,
		LastSeen:       u.LastSeen,
		Banned:         u.Banned,
		Muted:          u.MutedUntil > now,
		MutedUntil:     u.MutedUntil,
		Consent:        u.ConsentVersion != "",
		ConsentVersion: u.ConsentVersion,
		ConsentedAt:    u.ConsentedAt,
	}
	v.TelemetryAuthorized = v.Consent
	v.TelemetryAt = u.TelemetryAt
	if v.Consent {
		v.OS = NormalizeOS(u.OS)
		v.QQVersion = u.QQVersion
		// A stale telemetry row must not keep an account "online" forever: the
		// daemon reports every 45s, so five minutes without a report means offline.
		v.Online = u.Online && u.TelemetryAt > 0 && now-u.TelemetryAt <= 300
		v.MemoryMB = u.MemoryMB
		v.CPUPercent = u.CPUPercent
		v.Instances = u.Instances
	}
	var posts int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM posts WHERE user_id = ? AND deleted_at = 0`, u.UserID).Scan(&posts)
	v.PostCount = posts
	return v
}

// AdminUserFilter filters the admin user list.
type AdminUserFilter struct {
	Page, Limit int
	Q           string
	Type        string
	OS          string
	Online      string
	Banned      string
	Muted       string
}

func filterBool(v string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "online":
		return true, true
	case "0", "false", "no", "offline":
		return false, true
	}
	return false, false
}

// ListAdminUsers lists users with filters and capped page size.
func (s *Store) ListAdminUsers(f AdminUserFilter) ([]AdminUserView, int, error) {
	if f.Page < 1 {
		f.Page = 1
	}
	if f.Limit <= 0 {
		f.Limit = 20
	}
	if f.Limit > 20 {
		f.Limit = 20
	}
	where := ` WHERE u.deleted_at = 0`
	args := []any{}
	if q := strings.TrimSpace(f.Q); q != "" {
		where += ` AND (u.nickname LIKE ? OR COALESCE(u.username,'') LIKE ? OR CAST(u.bfid AS TEXT) LIKE ?)`
		like := "%" + q + "%"
		args = append(args, like, like, like)
	}
	switch f.Type {
	case "registered", "guest":
		where += ` AND u.account_type = ?`
		args = append(args, f.Type)
	}
	if osFilter := NormalizeOS(f.OS); osFilter != "" {
		where += ` AND u.consent_version <> '' AND u.os = ?`
		args = append(args, osFilter)
	}
	if set, val := filterBool(f.Online); set {
		if val {
			where += ` AND u.consent_version <> '' AND u.online = 1 AND u.telemetry_at > strftime('%s','now') - 300`
		} else {
			where += ` AND (u.consent_version = '' OR u.online = 0 OR u.telemetry_at <= strftime('%s','now') - 300)`
		}
	}
	if set, val := filterBool(f.Banned); set {
		if val {
			where += ` AND u.banned = 1`
		} else {
			where += ` AND u.banned = 0`
		}
	}
	if set, val := filterBool(f.Muted); set {
		if val {
			where += ` AND u.muted_until > ?`
			args = append(args, s.nowUnix())
		} else {
			where += ` AND u.muted_until <= ?`
			args = append(args, s.nowUnix())
		}
	}
	var total int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM users u`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	offset := (f.Page - 1) * f.Limit
	q := userSelect + where + ` ORDER BY u.created_at DESC, u.bfid DESC LIMIT ? OFFSET ?`
	args2 := append(append([]any{}, args...), f.Limit, offset)
	rows, err := s.db.Query(q, args2...)
	if err != nil {
		return nil, 0, err
	}
	var users []*User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			rows.Close()
			return nil, 0, err
		}
		users = append(users, u)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, 0, err
	}
	rows.Close()
	out := make([]AdminUserView, 0, len(users))
	now := s.nowUnix()
	for _, u := range users {
		out = append(out, s.AdminUserViewFromUser(u, now))
	}
	return out, total, nil
}

// GetAdminUserByBFID loads a user detail view by BFID.
func (s *Store) GetAdminUserByBFID(bfid int) (*AdminUserView, error) {
	u, err := s.GetUserByBFID(bfid)
	if err != nil {
		return nil, err
	}
	v := s.AdminUserViewFromUser(u, s.nowUnix())
	return &v, nil
}

// SetUserBanned toggles the ban flag and revokes sessions when banning.
func (s *Store) SetUserBanned(bfid int, banned bool) (*User, error) {
	u, err := s.GetUserByBFID(bfid)
	if err != nil {
		return nil, err
	}
	if u.DeletedAt != 0 {
		return nil, ErrNotFound
	}
	if _, err := s.db.Exec(`UPDATE users SET banned = ? WHERE user_id = ?`, boolInt(banned), u.UserID); err != nil {
		return nil, err
	}
	if banned {
		_ = s.DeleteUserSessions(u.UserID)
	}
	return s.GetUserByID(u.UserID)
}

// SetUserMutedUntil sets muted_until (unix seconds; 0 unmutes).
func (s *Store) SetUserMutedUntil(bfid int, until int64) (*User, error) {
	u, err := s.GetUserByBFID(bfid)
	if err != nil {
		return nil, err
	}
	if u.DeletedAt != 0 {
		return nil, ErrNotFound
	}
	if _, err := s.db.Exec(`UPDATE users SET muted_until = ? WHERE user_id = ?`, until, u.UserID); err != nil {
		return nil, err
	}
	return s.GetUserByID(u.UserID)
}

// DeleteUser soft-deletes a user and revokes sessions.
func (s *Store) DeleteUser(bfid int) error {
	u, err := s.GetUserByBFID(bfid)
	if err != nil {
		return err
	}
	if u.DeletedAt != 0 {
		return ErrNotFound
	}
	if _, err := s.db.Exec(`UPDATE users SET deleted_at = ?, banned = 1 WHERE user_id = ?`, s.nowUnix(), u.UserID); err != nil {
		return err
	}
	return s.DeleteUserSessions(u.UserID)
}

// AdminPostFilter filters admin post listing.
type AdminPostFilter struct {
	Page, Limit int
	Q           string
	ChannelID   string
	Visibility  string
	AuthorBFID  string
	Status      string // active (default), deleted, all, private
}

// ListAdminPosts lists posts (including deleted) for administrators.
func (s *Store) ListAdminPosts(f AdminPostFilter) ([]*Post, int, error) {
	if f.Page < 1 {
		f.Page = 1
	}
	if f.Limit <= 0 {
		f.Limit = 20
	}
	if f.Limit > 20 {
		f.Limit = 20
	}
	where := ` WHERE 1=1`
	args := []any{}
	switch f.Status {
	case "deleted":
		where += ` AND p.deleted_at <> 0`
	case "all":
	case "private":
		where += ` AND p.visibility = 'private' AND p.deleted_at = 0`
	default:
		where += ` AND p.deleted_at = 0`
	}
	if q := strings.TrimSpace(f.Q); q != "" {
		where += ` AND (p.title LIKE ? OR p.content_markdown LIKE ?)`
		like := "%" + q + "%"
		args = append(args, like, like)
	}
	if f.ChannelID != "" {
		where += ` AND p.channel_id = ?`
		args = append(args, f.ChannelID)
	}
	if f.Visibility == "public" || f.Visibility == "private" {
		where += ` AND p.visibility = ?`
		args = append(args, f.Visibility)
	}
	if f.AuthorBFID != "" {
		where += ` AND p.user_id IN (SELECT user_id FROM users WHERE CAST(bfid AS TEXT) = ?)`
		args = append(args, f.AuthorBFID)
	}
	var total int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM posts p`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	offset := (f.Page - 1) * f.Limit
	q := `SELECT p.id FROM posts p` + where + ` ORDER BY p.created_at DESC, p.id DESC LIMIT ? OFFSET ?`
	args2 := append(append([]any{}, args...), f.Limit, offset)
	rows, err := s.db.Query(q, args2...)
	if err != nil {
		return nil, 0, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, 0, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, 0, err
	}
	rows.Close()
	out := make([]*Post, 0, len(ids))
	for _, id := range ids {
		ps, err := s.queryPosts(`SELECT `+postSelectCols+` FROM posts p WHERE p.id = ?`, "", id)
		if err != nil {
			return nil, 0, err
		}
		if len(ps) > 0 {
			p := ps[0]
			p.Deleted = p.DeletedAt != 0
			out = append(out, p)
		}
	}
	return out, total, nil
}

// ListAdminReplies lists replies (including deleted) with paging.
func (s *Store) ListAdminReplies(postID, q string, page, limit int) ([]*Reply, int, error) {
	if page < 1 {
		page = 1
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 20 {
		limit = 20
	}
	where := ` WHERE 1=1`
	args := []any{}
	if postID != "" {
		where += ` AND post_id = ?`
		args = append(args, postID)
	}
	if q = strings.TrimSpace(q); q != "" {
		where += ` AND content LIKE ?`
		args = append(args, "%"+q+"%")
	}
	var total int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM post_replies`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	offset := (page - 1) * limit
	query := `SELECT id,post_id,user_id,content,created_at,edited_at,deleted_at FROM post_replies` + where + ` ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?`
	args2 := append(append([]any{}, args...), limit, offset)
	rows, err := s.db.Query(query, args2...)
	if err != nil {
		return nil, 0, err
	}
	var bases []Reply
	for rows.Next() {
		var r Reply
		var userID sql.NullString
		var deleted int
		if err := rows.Scan(&r.ID, &r.PostID, &userID, &r.Content, &r.CreatedAt, &r.EditedAt, &deleted); err != nil {
			rows.Close()
			return nil, 0, err
		}
		if userID.Valid {
			r.UserID = userID.String
		}
		r.Deleted = deleted != 0
		bases = append(bases, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, 0, err
	}
	rows.Close()
	out := make([]*Reply, 0, len(bases))
	for _, b := range bases {
		r, err := s.hydrateReply(b)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, r)
	}
	return out, total, nil
}

// ListAllUserIDs returns ids of all non-deleted users.
func (s *Store) ListAllUserIDs() ([]string, error) {
	rows, err := s.db.Query(`SELECT user_id FROM users WHERE deleted_at = 0`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]string, 0)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// Stats is the admin overview counters payload.
type Stats struct {
	RegisteredUsers int64 `json:"registeredUsers"`
	Guests          int64 `json:"guests"`
	OnlineInstances int64 `json:"onlineInstances"`
	PendingTickets  int64 `json:"pendingTickets"`
	Tickets         int64 `json:"tickets"`
	Posts           int64 `json:"posts"`
	PrivatePosts    int64 `json:"privatePosts"`
	Replies         int64 `json:"replies"`
	Announcements   int64 `json:"announcements"`
	Channels        int64 `json:"channels"`
	Admins          int64 `json:"admins"`
	BannedUsers     int64 `json:"bannedUsers"`
	MutedUsers      int64 `json:"mutedUsers"`
}

// AdminStats computes overview counters.
func (s *Store) AdminStats() (*Stats, error) {
	st := &Stats{}
	now := s.nowUnix()
	queries := []struct {
		dst *int64
		q   string
		arg any
	}{
		{&st.RegisteredUsers, `SELECT COUNT(*) FROM users WHERE account_type='registered' AND deleted_at=0`, nil},
		{&st.Guests, `SELECT COUNT(*) FROM users WHERE account_type='guest' AND deleted_at=0`, nil},
		{&st.OnlineInstances, `SELECT COUNT(*) FROM users WHERE online=1 AND telemetry_at > strftime('%s','now') - 300 AND consent_version<>'' AND deleted_at=0`, nil},
		{&st.PendingTickets, `SELECT COUNT(*) FROM tickets WHERE status='open'`, nil},
		{&st.Tickets, `SELECT COUNT(*) FROM tickets`, nil},
		{&st.Posts, `SELECT COUNT(*) FROM posts WHERE deleted_at=0`, nil},
		{&st.PrivatePosts, `SELECT COUNT(*) FROM posts WHERE deleted_at=0 AND visibility='private'`, nil},
		{&st.Replies, `SELECT COUNT(*) FROM post_replies WHERE deleted_at=0`, nil},
		{&st.Announcements, `SELECT COUNT(*) FROM announcements`, nil},
		{&st.Channels, `SELECT COUNT(*) FROM channels`, nil},
		{&st.Admins, `SELECT COUNT(*) FROM admins`, nil},
		{&st.BannedUsers, `SELECT COUNT(*) FROM users WHERE banned=1 AND deleted_at=0`, nil},
		{&st.MutedUsers, `SELECT COUNT(*) FROM users WHERE muted_until > ? AND deleted_at=0`, now},
	}
	for _, item := range queries {
		var err error
		if item.arg != nil {
			err = s.db.QueryRow(item.q, item.arg).Scan(item.dst)
		} else {
			err = s.db.QueryRow(item.q).Scan(item.dst)
		}
		if err != nil {
			return nil, err
		}
	}
	return st, nil
}
