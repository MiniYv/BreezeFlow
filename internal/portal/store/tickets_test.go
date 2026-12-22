package store

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testKey() []byte { return []byte("0123456789abcdef0123456789abcdef") }

func newTestStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "portal.db"), testKey())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetMediaDir(filepath.Join(t.TempDir(), "media")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func ticketID(c byte) string {
	return strings.Repeat(string(c), 32)
}

func TestTicketCreateIdempotent(t *testing.T) {
	st := newTestStore(t)
	in := TicketInput{ID: ticketID('a'), Category: "bug", Title: "title", Content: "body", Contact: "secret-contact", Diagnostics: `[{"level":"WARN"}]`}
	t1, dup, err := st.CreateTicket(in)
	if err != nil || dup {
		t.Fatalf("first create dup=%v err=%v", dup, err)
	}
	if t1.ID != in.ID || t1.Status != "open" {
		t.Fatalf("unexpected ticket %+v", t1)
	}
	t2, dup, err := st.CreateTicket(in)
	if err != nil || !dup {
		t.Fatalf("second create dup=%v err=%v", dup, err)
	}
	if t2.ID != t1.ID {
		t.Fatal("duplicate must return existing ticket")
	}
	var n int
	if err := st.DB().QueryRow(`SELECT COUNT(*) FROM tickets`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("rows=%d, want 1", n)
	}
}

func TestTicketContentHashDedupe(t *testing.T) {
	st := newTestStore(t)
	in := TicketInput{ID: ticketID('b'), Category: "bug", Title: "same", Content: "same body"}
	if _, dup, err := st.CreateTicket(in); err != nil || dup {
		t.Fatalf("create err=%v dup=%v", err, dup)
	}
	in.ID = ticketID('c')
	t2, dup, err := st.CreateTicket(in)
	if err != nil || !dup {
		t.Fatalf("content dedupe dup=%v err=%v", dup, err)
	}
	if t2.ID != ticketID('b') {
		t.Fatalf("dedupe returned %s, want original id", t2.ID)
	}
	// Outside the 10 minute window a new ticket is created.
	base := time.Now()
	st.SetNow(func() time.Time { return base.Add(11 * time.Minute) })
	in.ID = ticketID('9')
	t3, dup, err := st.CreateTicket(in)
	if err != nil || dup {
		t.Fatalf("window-expired create dup=%v err=%v", dup, err)
	}
	if t3.ID != ticketID('9') {
		t.Fatalf("new ticket id=%s", t3.ID)
	}
}

func TestTicketStateTransitions(t *testing.T) {
	st := newTestStore(t)
	if _, _, err := st.CreateTicket(TicketInput{ID: ticketID('f'), Category: "bug", Title: "t", Content: "c"}); err != nil {
		t.Fatal(err)
	}
	for _, status := range []string{"replied", "closed", "open"} {
		tk, err := st.SetTicketStatus(ticketID('f'), status)
		if err != nil {
			t.Fatalf("status %s: %v", status, err)
		}
		if tk.Status != status {
			t.Fatalf("status=%s, want %s", tk.Status, status)
		}
	}
	if _, err := st.SetTicketStatus(ticketID('f'), "bogus"); err != ErrValidation {
		t.Fatalf("invalid status err=%v", err)
	}
}

func TestContactEncryptedAtRest(t *testing.T) {
	st := newTestStore(t)
	in := TicketInput{
		ID: ticketID('1'), Category: "bug", Title: "t", Content: "c",
		Contact: "plain-contact@example.com", Diagnostics: `[{"msg":"secret-log-line"}]`,
	}
	if _, _, err := st.CreateTicket(in); err != nil {
		t.Fatal(err)
	}
	var contactEnc, diagEnc string
	if err := st.DB().QueryRow(`SELECT contact_enc, diagnostics_enc FROM tickets WHERE id = ?`, in.ID).Scan(&contactEnc, &diagEnc); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(contactEnc, in.Contact) || strings.Contains(diagEnc, "secret-log-line") {
		t.Fatal("sensitive fields stored in plaintext")
	}
	tk, err := st.GetTicket(in.ID)
	if err != nil {
		t.Fatal(err)
	}
	if tk.Contact != in.Contact {
		t.Fatalf("contact decrypt=%q", tk.Contact)
	}
	if tk.DiagnosticsRaw != in.Diagnostics {
		t.Fatalf("diagnostics decrypt=%q", tk.DiagnosticsRaw)
	}
	if !ValidTicketID(in.ID) || ValidTicketID("short") || ValidTicketID(strings.ToUpper(ticketID('a'))) || !ValidTicketID(ticketID('a')) {
		t.Fatal("ticket id validation failed")
	}
}
