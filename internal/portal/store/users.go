package store

import (
	"crypto/rand"
	"database/sql"
	"fmt"
	"math/big"
	"strings"
)

const userSelect = `SELECT u.user_id, u.bfid, COALESCE(u.username,''), u.password_hash, u.nickname,
 u.avatar_media, u.bio, u.account_type, u.role, u.banned, u.muted_until, u.deleted_at,
 u.consent_version, u.consented_at, u.last_seen, u.qq_version, u.online, u.memory_mb,
 u.cpu_percent, u.os, u.instances, u.telemetry_at, u.created_at,
 (SELECT COUNT(*) FROM follows f WHERE f.followee_id = u.user_id),
 (SELECT COUNT(*) FROM follows f WHERE f.follower_id = u.user_id)
 FROM users u `

type rowScanner interface {
	Scan(dest ...any) error
}

func scanUser(sc rowScanner) (*User, error) {
	var u User
	var username, avatarMedia string
	var banned, online int
	err := sc.Scan(&u.UserID, &u.BFID, &username, &u.PasswordHash, &u.Nickname,
		&avatarMedia, &u.Bio, &u.AccountType, &u.Role, &banned, &u.MutedUntil, &u.DeletedAt,
		&u.ConsentVersion, &u.ConsentedAt, &u.LastSeen, &u.QQVersion, &online, &u.MemoryMB,
		&u.CPUPercent, &u.OS, &u.Instances, &u.TelemetryAt, &u.CreatedAt,
		&u.FollowerCount, &u.FollowingCount)
	if err != nil {
		return nil, err
	}
	u.Username = username
	u.AvatarMedia = avatarMedia
	if avatarMedia != "" {
		u.AvatarURL = "/media/" + avatarMedia
	}
	u.Banned = banned != 0
	u.Online = online != 0
	return &u, nil
}

func randomBFID() (int, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(90000-10001))
	if err != nil {
		return 0, err
	}
	return int(n.Int64()) + 10001, nil
}

// ValidUserBFID reports whether bfid can belong to a community account.
func ValidUserBFID(bfid int) bool { return bfid >= 10001 && bfid <= 99999 }

// CreateRegisteredUser inserts a registered account with a unique random BFID.
func (s *Store) CreateRegisteredUser(username, passwordHash, nickname string) (*User, error) {
	return s.createUser(username, passwordHash, nickname, "registered", "user")
}

// CreateGuest inserts a guest account with nickname 游客<BFID>.
func (s *Store) CreateGuest() (*User, error) {
	return s.createUser("", "", "", "guest", "user")
}

func validUsername(username string) bool {
	if len(username) < 3 || len(username) > 32 {
		return false
	}
	for _, c := range username {
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '.' || c == '-') {
			return false
		}
	}
	return true
}

func (s *Store) createUser(username, passwordHash, nickname, accountType, role string) (*User, error) {
	if accountType != "guest" {
		if !validUsername(username) {
			return nil, ErrValidation
		}
		if n := len([]rune(nickname)); n < 1 || n > 32 {
			return nil, ErrValidation
		}
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	if username != "" {
		var one int
		err := tx.QueryRow(`SELECT 1 FROM users WHERE username = ? COLLATE NOCASE`, username).Scan(&one)
		if err == nil {
			return nil, ErrConflict
		}
		if err != sql.ErrNoRows {
			return nil, err
		}
	}

	var bfid int
	var userID string
	now := s.nowUnix()
	for attempt := 0; attempt < 50; attempt++ {
		bfid, err = randomBFID()
		if err != nil {
			return nil, err
		}
		if !ValidUserBFID(bfid) {
			return nil, ErrBFIDExhausted
		}
		id, err := randomHex(16)
		if err != nil {
			return nil, err
		}
		userID = id
		nick := nickname
		if accountType == "guest" {
			nick = fmt.Sprintf("游客%d", bfid)
		}
		var usernameArg any
		if username != "" {
			usernameArg = username
		}
		_, err = tx.Exec(`INSERT INTO users(user_id,bfid,username,password_hash,nickname,account_type,role,created_at,last_seen) VALUES(?,?,?,?,?,?,?,?,?)`,
			userID, bfid, usernameArg, passwordHash, nick, accountType, role, now, now)
		if err == nil {
			break
		}
		if !isUniqueErr(err) {
			return nil, err
		}
		// Retry only when the collision is on bfid.
		var exists int
		qerr := tx.QueryRow(`SELECT 1 FROM users WHERE bfid = ?`, bfid).Scan(&exists)
		if qerr == nil {
			userID = ""
			continue
		}
		if strings.Contains(strings.ToLower(err.Error()), "username") {
			return nil, ErrConflict
		}
		if strings.Contains(strings.ToLower(err.Error()), "user_id") {
			userID = ""
			continue
		}
		userID = ""
	}
	if userID == "" {
		return nil, ErrBFIDExhausted
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetUserByID(userID)
}

func (s *Store) GetUserByID(userID string) (*User, error) {
	return s.getUser(userSelect+`WHERE u.user_id = ?`, userID)
}

func (s *Store) GetUserByUsername(username string) (*User, error) {
	return s.getUser(userSelect+`WHERE u.username = ? COLLATE NOCASE`, username)
}

func (s *Store) GetUserByBFID(bfid int) (*User, error) {
	return s.getUser(userSelect+`WHERE u.bfid = ?`, bfid)
}

func (s *Store) getUser(query string, args ...any) (*User, error) {
	u, err := scanUser(s.db.QueryRow(query, args...))
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return u, nil
}

// UpdateProfile updates the editable fields of a non-guest account.
func (s *Store) UpdateProfile(userID string, nickname, bio *string) (*User, error) {
	u, err := s.GetUserByID(userID)
	if err != nil {
		return nil, err
	}
	if u.DeletedAt != 0 {
		return nil, ErrNotFound
	}
	if u.AccountType == "guest" {
		return nil, ErrForbidden
	}
	if nickname != nil {
		if _, err := s.db.Exec(`UPDATE users SET nickname = ? WHERE user_id = ?`, *nickname, userID); err != nil {
			return nil, err
		}
	}
	if bio != nil {
		if _, err := s.db.Exec(`UPDATE users SET bio = ? WHERE user_id = ?`, *bio, userID); err != nil {
			return nil, err
		}
	}
	return s.GetUserByID(userID)
}

// UpdateAvatar stores the media id used as the user's avatar.
func (s *Store) UpdateAvatar(userID, mediaID string) (*User, error) {
	if _, err := s.GetUserByID(userID); err != nil {
		return nil, err
	}
	if _, err := s.db.Exec(`UPDATE users SET avatar_media = ? WHERE user_id = ?`, mediaID, userID); err != nil {
		return nil, err
	}
	return s.GetUserByID(userID)
}

// TouchUser updates last_seen.
func (s *Store) TouchUser(userID string) {
	_, _ = s.db.Exec(`UPDATE users SET last_seen = ? WHERE user_id = ?`, s.nowUnix(), userID)
}

// CreateSession stores a hashed session token.
func (s *Store) CreateSession(userID, tokenHash string, expiresAt int64) error {
	_, err := s.db.Exec(`INSERT INTO sessions(token_hash,user_id,created_at,expires_at) VALUES(?,?,?,?)`,
		tokenHash, userID, s.nowUnix(), expiresAt)
	return err
}

// GetUserBySession returns the owner of a valid session token hash.
func (s *Store) GetUserBySession(tokenHash string, now int64) (*User, error) {
	var userID string
	var expires int64
	err := s.db.QueryRow(`SELECT user_id, expires_at FROM sessions WHERE token_hash = ?`, tokenHash).Scan(&userID, &expires)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if expires <= now {
		_, _ = s.db.Exec(`DELETE FROM sessions WHERE token_hash = ?`, tokenHash)
		return nil, ErrNotFound
	}
	u, err := s.GetUserByID(userID)
	if err != nil {
		return nil, ErrNotFound
	}
	if u.DeletedAt != 0 {
		return nil, ErrNotFound
	}
	if u.Banned {
		return nil, ErrForbidden
	}
	return u, nil
}

// DeleteSession revokes one session.
func (s *Store) DeleteSession(tokenHash string) error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE token_hash = ?`, tokenHash)
	return err
}

// DeleteUserSessions revokes all sessions for a user.
func (s *Store) DeleteUserSessions(userID string) error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE user_id = ?`, userID)
	return err
}

// CleanupExpiredSessions removes stale sessions.
func (s *Store) CleanupExpiredSessions(now int64) {
	_, _ = s.db.Exec(`DELETE FROM sessions WHERE expires_at <= ?`, now)
}

// IsFollowing reports whether follower follows followee.
func (s *Store) IsFollowing(followerID, followeeID string) bool {
	var one int
	err := s.db.QueryRow(`SELECT 1 FROM follows WHERE follower_id = ? AND followee_id = ?`, followerID, followeeID).Scan(&one)
	return err == nil
}

// Follow creates a follow edge; created is false when it already existed.
func (s *Store) Follow(followerID, followeeID string) (bool, int, error) {
	if followerID == followeeID {
		return false, 0, ErrValidation
	}
	if _, err := s.GetUserByID(followeeID); err != nil {
		return false, 0, ErrNotFound
	}
	res, err := s.db.Exec(`INSERT OR IGNORE INTO follows(follower_id,followee_id,created_at) VALUES(?,?,?)`,
		followerID, followeeID, s.nowUnix())
	if err != nil {
		return false, 0, err
	}
	affected, _ := res.RowsAffected()
	var count int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM follows WHERE followee_id = ?`, followeeID).Scan(&count); err != nil {
		return false, 0, err
	}
	return affected > 0, count, nil
}

// Unfollow removes a follow edge.
func (s *Store) Unfollow(followerID, followeeID string) (int, error) {
	if _, err := s.db.Exec(`DELETE FROM follows WHERE follower_id = ? AND followee_id = ?`, followerID, followeeID); err != nil {
		return 0, err
	}
	var count int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM follows WHERE followee_id = ?`, followeeID).Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}

// ListFollowerIDs returns followers of userID.
func (s *Store) ListFollowerIDs(userID string) ([]string, error) {
	rows, err := s.db.Query(`SELECT follower_id FROM follows WHERE followee_id = ?`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// SetConsent records or withdraws telemetry consent.
func (s *Store) SetConsent(userID, version string, accepted bool) (*User, error) {
	now := s.nowUnix()
	if accepted {
		_, err := s.db.Exec(`UPDATE users SET consent_version = ?, consented_at = ? WHERE user_id = ?`, version, now, userID)
		if err != nil {
			return nil, err
		}
	} else {
		_, err := s.db.Exec(`UPDATE users SET consent_version = '', consented_at = 0, telemetry_at = 0 WHERE user_id = ?`, userID)
		if err != nil {
			return nil, err
		}
	}
	return s.GetUserByID(userID)
}

// TelemetrySnapshot is the latest client runtime report.
type TelemetrySnapshot struct {
	QQVersion  string
	Online     bool
	MemoryMB   float64
	CPUPercent float64
	OS         string
	Instances  int
}

// UpdateTelemetry stores the latest telemetry snapshot for a consented user.
func (s *Store) UpdateTelemetry(userID string, snap TelemetrySnapshot) (*User, error) {
	u, err := s.GetUserByID(userID)
	if err != nil {
		return nil, err
	}
	if u.DeletedAt != 0 {
		return nil, ErrNotFound
	}
	if u.ConsentVersion == "" {
		return nil, ErrForbidden
	}
	now := s.nowUnix()
	_, err = s.db.Exec(`UPDATE users SET qq_version=?, online=?, memory_mb=?, cpu_percent=?, os=?, instances=?, telemetry_at=?, last_seen=? WHERE user_id=?`,
		snap.QQVersion, boolInt(snap.Online), snap.MemoryMB, snap.CPUPercent, snap.OS, snap.Instances, now, now, userID)
	if err != nil {
		return nil, err
	}
	return s.GetUserByID(userID)
}

func randomHex(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	const hexdigits = "0123456789abcdef"
	out := make([]byte, n*2)
	for i, b := range buf {
		out[i*2] = hexdigits[b>>4]
		out[i*2+1] = hexdigits[b&0x0f]
	}
	return string(out), nil
}
