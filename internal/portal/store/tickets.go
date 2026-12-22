package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"strings"
)

// ticketDedupeWindow is the content-hash dedupe window in seconds.
const ticketDedupeWindow = 600

func ticketContentHash(category, title, content, contact string) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{category, title, content, contact}, "\n")))
	return hex.EncodeToString(sum[:])
}

// ValidTicketID reports whether id is a 32-character lowercase hex string.
func ValidTicketID(id string) bool {
	if len(id) != 32 {
		return false
	}
	for _, c := range id {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

// FindTicketDuplicate returns an existing ticket matching id or recent content hash.
func (s *Store) FindTicketDuplicate(in TicketInput) (*Ticket, bool, error) {
	if in.ID != "" {
		t, err := s.GetTicket(in.ID)
		if err == nil {
			return t, true, nil
		}
		if err != ErrNotFound {
			return nil, false, err
		}
	}
	hash := ticketContentHash(in.Category, in.Title, in.Content, in.Contact)
	since := s.nowUnix() - ticketDedupeWindow
	var id string
	err := s.db.QueryRow(`SELECT id FROM tickets WHERE content_hash = ? AND created_at >= ? ORDER BY created_at DESC LIMIT 1`, hash, since).Scan(&id)
	if err == sql.ErrNoRows {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	t, err := s.GetTicket(id)
	if err != nil {
		return nil, false, err
	}
	return t, true, nil
}

// CreateTicket inserts a ticket, deduping by id and content hash.
func (s *Store) CreateTicket(in TicketInput) (*Ticket, bool, error) {
	if existing, dup, err := s.FindTicketDuplicate(in); err != nil {
		return nil, false, err
	} else if dup {
		return existing, true, nil
	}
	contactEnc, err := s.cipher.Encrypt(in.Contact)
	if err != nil {
		return nil, false, err
	}
	diagEnc, err := s.cipher.Encrypt(in.Diagnostics)
	if err != nil {
		return nil, false, err
	}
	now := s.nowUnix()
	hash := ticketContentHash(in.Category, in.Title, in.Content, in.Contact)
	_, err = s.db.Exec(`INSERT INTO tickets(id,category,title,content,contact_enc,diagnostics_enc,app_version,os_info,content_hash,status,user_id,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,'open',?,?,?)`,
		in.ID, in.Category, in.Title, in.Content, contactEnc, diagEnc, in.AppVersion, in.OSInfo, hash, in.UserID, now, now)
	if err != nil {
		if isUniqueErr(err) {
			t, gerr := s.GetTicket(in.ID)
			if gerr == nil {
				return t, true, nil
			}
		}
		return nil, false, err
	}
	t, err := s.GetTicket(in.ID)
	return t, false, err
}

func scanTicket(sc rowScanner, decrypt bool, s *Store) (*Ticket, error) {
	var t Ticket
	var contactEnc, diagEnc string
	err := sc.Scan(&t.ID, &t.Category, &t.Title, &t.Content, &contactEnc, &diagEnc, &t.AppVersion, &t.OSInfo, &t.ContentHash, &t.Status, &t.UserID, &t.CreatedAt, &t.UpdatedAt)
	if err != nil {
		return nil, err
	}
	t.Replies = make([]TicketReply, 0)
	if decrypt {
		if contactEnc != "" {
			c, err := s.cipher.Decrypt(contactEnc)
			if err != nil {
				return nil, err
			}
			t.Contact = c
		}
		if diagEnc != "" {
			d, err := s.cipher.Decrypt(diagEnc)
			if err != nil {
				return nil, err
			}
			t.DiagnosticsRaw = d
			t.Diagnostics = json.RawMessage(d)
			if !json.Valid([]byte(d)) {
				t.Diagnostics = d
			}
		}
	}
	return &t, nil
}

// GetTicket loads a ticket with decrypted fields and replies.
func (s *Store) GetTicket(id string) (*Ticket, error) {
	row := s.db.QueryRow(`SELECT id,category,title,content,contact_enc,diagnostics_enc,app_version,os_info,content_hash,status,user_id,created_at,updated_at FROM tickets WHERE id = ?`, id)
	t, err := scanTicket(row, true, s)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	replies, err := s.ticketReplies(id)
	if err != nil {
		return nil, err
	}
	t.Replies = replies
	return t, nil
}

func (s *Store) ticketReplies(ticketID string) ([]TicketReply, error) {
	rows, err := s.db.Query(`SELECT id,ticket_id,author,bfid,content,created_at FROM ticket_replies WHERE ticket_id = ? ORDER BY created_at ASC, id ASC`, ticketID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]TicketReply, 0)
	for rows.Next() {
		var r TicketReply
		if err := rows.Scan(&r.ID, &r.TicketID, &r.Author, &r.BFID, &r.Content, &r.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// AddTicketReply appends an administrator reply idempotently by replyID.
func (s *Store) AddTicketReply(ticketID, replyID, author string, bfid int, content string) (*TicketReply, bool, error) {
	if _, err := s.GetTicket(ticketID); err != nil {
		return nil, false, err
	}
	if replyID == "" {
		id, err := randomHex(16)
		if err != nil {
			return nil, false, err
		}
		replyID = id
	}
	var existing TicketReply
	err := s.db.QueryRow(`SELECT id,ticket_id,author,bfid,content,created_at FROM ticket_replies WHERE id = ?`, replyID).
		Scan(&existing.ID, &existing.TicketID, &existing.Author, &existing.BFID, &existing.Content, &existing.CreatedAt)
	if err == nil {
		if existing.TicketID != ticketID {
			return nil, false, ErrConflict
		}
		return &existing, true, nil
	}
	if err != sql.ErrNoRows {
		return nil, false, err
	}
	now := s.nowUnix()
	_, err = s.db.Exec(`INSERT INTO ticket_replies(id,ticket_id,author,bfid,content,created_at) VALUES(?,?,?,?,?,?)`,
		replyID, ticketID, author, bfid, content, now)
	if err != nil {
		if isUniqueErr(err) {
			r, gerr := s.getTicketReply(replyID)
			if gerr == nil {
				return r, true, nil
			}
		}
		return nil, false, err
	}
	_, _ = s.db.Exec(`UPDATE tickets SET status = 'replied', updated_at = ? WHERE id = ?`, now, ticketID)
	return &TicketReply{ID: replyID, TicketID: ticketID, Author: author, BFID: bfid, Content: content, CreatedAt: now}, false, nil
}

func (s *Store) getTicketReply(id string) (*TicketReply, error) {
	var r TicketReply
	err := s.db.QueryRow(`SELECT id,ticket_id,author,bfid,content,created_at FROM ticket_replies WHERE id = ?`, id).
		Scan(&r.ID, &r.TicketID, &r.Author, &r.BFID, &r.Content, &r.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// SetTicketStatus validates and stores a ticket status.
func (s *Store) SetTicketStatus(id, status string) (*Ticket, error) {
	switch status {
	case "open", "replied", "closed":
	default:
		return nil, ErrValidation
	}
	res, err := s.db.Exec(`UPDATE tickets SET status = ?, updated_at = ? WHERE id = ?`, status, s.nowUnix(), id)
	if err != nil {
		return nil, err
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		return nil, ErrNotFound
	}
	return s.GetTicket(id)
}

// ListTickets lists tickets for administrators with optional status filter.
func (s *Store) ListTickets(status string, limit, offset int) ([]*Ticket, int, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	where := ""
	args := []any{}
	if status != "" {
		where = ` WHERE status = ?`
		args = append(args, status)
	}
	var total int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM tickets`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	q := `SELECT id,category,title,content,contact_enc,diagnostics_enc,app_version,os_info,content_hash,status,user_id,created_at,updated_at FROM tickets` + where + ` ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?`
	args = append(args, limit, offset)
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := make([]*Ticket, 0)
	for rows.Next() {
		t, err := scanTicket(rows, false, s)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, t)
	}
	return out, total, rows.Err()
}

// ListAdminTickets lists tickets with optional status and keyword filters.
func (s *Store) ListAdminTickets(status, q string, limit, offset int) ([]*Ticket, int, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	where := ` WHERE 1=1`
	args := []any{}
	if status != "" {
		where += ` AND status = ?`
		args = append(args, status)
	}
	if kw := strings.TrimSpace(q); kw != "" {
		where += ` AND (id LIKE ? OR title LIKE ? OR content LIKE ?)`
		like := "%" + kw + "%"
		args = append(args, like, like, like)
	}
	var total int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM tickets`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	query := `SELECT id,category,title,content,contact_enc,diagnostics_enc,app_version,os_info,content_hash,status,user_id,created_at,updated_at FROM tickets` + where + ` ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?`
	args2 := append(append([]any{}, args...), limit, offset)
	rows, err := s.db.Query(query, args2...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := make([]*Ticket, 0)
	for rows.Next() {
		t, err := scanTicket(rows, false, s)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, t)
	}
	return out, total, rows.Err()
}
