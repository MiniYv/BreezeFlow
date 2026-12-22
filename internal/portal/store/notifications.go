package store

import (
	"encoding/json"
)

// Notify inserts a notification for a user.
func (s *Store) Notify(userID, typ string, payload any) (*Notification, error) {
	if userID == "" {
		return nil, ErrValidation
	}
	id, err := randomHex(16)
	if err != nil {
		return nil, err
	}
	raw := marshalJSON(payload)
	now := s.nowUnix()
	if _, err := s.db.Exec(`INSERT INTO notifications(id,user_id,type,payload,read_at,created_at) VALUES(?,?,?,?,0,?)`,
		id, userID, typ, raw, now); err != nil {
		return nil, err
	}
	return &Notification{ID: id, UserID: userID, Type: typ, Payload: json.RawMessage(raw), Read: false, CreatedAt: now}, nil
}

// ListNotifications returns the newest notifications and unread count.
func (s *Store) ListNotifications(userID string, limit int) ([]*Notification, int, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	rows, err := s.db.Query(`SELECT id,user_id,type,payload,read_at,created_at FROM notifications WHERE user_id = ? ORDER BY created_at DESC, id DESC LIMIT ?`, userID, limit)
	if err != nil {
		return nil, 0, err
	}
	out := make([]*Notification, 0)
	for rows.Next() {
		var n Notification
		var payload string
		var readAt int64
		if err := rows.Scan(&n.ID, &n.UserID, &n.Type, &payload, &readAt, &n.CreatedAt); err != nil {
			rows.Close()
			return nil, 0, err
		}
		n.Payload = json.RawMessage(payload)
		n.Read = readAt != 0
		out = append(out, &n)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, 0, err
	}
	rows.Close()
	unread, err := s.UnreadCount(userID)
	if err != nil {
		return nil, 0, err
	}
	return out, unread, nil
}

// UnreadCount counts unread notifications.
func (s *Store) UnreadCount(userID string) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM notifications WHERE user_id = ? AND read_at = 0`, userID).Scan(&n)
	return n, err
}

// MarkNotificationsRead marks selected or all notifications read.
func (s *Store) MarkNotificationsRead(userID string, ids []string, all bool) (int, error) {
	now := s.nowUnix()
	if all {
		if _, err := s.db.Exec(`UPDATE notifications SET read_at = ? WHERE user_id = ? AND read_at = 0`, now, userID); err != nil {
			return 0, err
		}
	} else {
		for _, id := range ids {
			if _, err := s.db.Exec(`UPDATE notifications SET read_at = ? WHERE user_id = ? AND id = ? AND read_at = 0`, now, userID, id); err != nil {
				return 0, err
			}
		}
	}
	return s.UnreadCount(userID)
}

// AddEvent records a realtime event for resume support.
func (s *Store) AddEvent(typ string, data any, audienceUserID string) (Event, error) {
	raw := marshalJSON(data)
	audience := "public"
	if audienceUserID != "" {
		audience = "user"
	}
	res, err := s.db.Exec(`INSERT INTO events(type,data,audience,user_id,created_at) VALUES(?,?,?,?,?)`,
		typ, raw, audience, audienceUserID, s.nowUnix())
	if err != nil {
		return Event{}, err
	}
	seq, _ := res.LastInsertId()
	if seq > 20000 {
		_, _ = s.db.Exec(`DELETE FROM events WHERE seq <= ?`, seq-10000)
	}
	return Event{Seq: seq, Type: typ, Data: json.RawMessage(raw), AudienceUserID: audienceUserID}, nil
}

// ListEventsAfter returns events visible to userID with seq greater than sinceSeq.
func (s *Store) ListEventsAfter(sinceSeq int64, userID string, limit int) ([]Event, error) {
	if limit <= 0 {
		limit = 500
	}
	if limit > 2000 {
		limit = 2000
	}
	rows, err := s.db.Query(`SELECT seq,type,data,user_id FROM events WHERE seq > ? AND (audience = 'public' OR (audience = 'user' AND user_id = ?)) ORDER BY seq ASC LIMIT ?`,
		sinceSeq, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Event, 0)
	for rows.Next() {
		var e Event
		var data string
		if err := rows.Scan(&e.Seq, &e.Type, &data, &e.AudienceUserID); err != nil {
			return nil, err
		}
		e.Data = json.RawMessage(data)
		out = append(out, e)
	}
	return out, rows.Err()
}

// AddAudit records an administrator write action.
func (s *Store) AddAudit(adminID, adminName, action, target string) {
	_, _ = s.db.Exec(`INSERT INTO audit_log(admin_id,admin_name,action,target,created_at) VALUES(?,?,?,?,?)`,
		adminID, adminName, action, target, s.nowUnix())
}

// ListAudit lists recent audit entries.
func (s *Store) ListAudit(limit int) ([]AuditEntry, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	rows, err := s.db.Query(`SELECT id,admin_id,admin_name,action,target,created_at FROM audit_log ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]AuditEntry, 0)
	for rows.Next() {
		var a AuditEntry
		if err := rows.Scan(&a.ID, &a.AdminID, &a.AdminName, &a.Action, &a.Target, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
