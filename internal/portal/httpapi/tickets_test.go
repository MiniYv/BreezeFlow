package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"obrt/internal/portal"
)

func TestTicketSubmitIdempotentAndGet(t *testing.T) {
	e := newTestEnv(t, nil)
	id := newTicketID(t, 1)
	body := map[string]any{
		"id": id, "category": "bug", "title": "crash on start", "content": "details here",
		"contact": "secret-contact@example.com", "diagnostics": []map[string]any{{"level": "WARN", "msg": "warn line"}},
		"app_version": "0.5.0", "os": "Windows 11",
	}
	status, out := e.doJSON("POST", "/api/v1/tickets", "", body)
	assertStatus(t, status, 200, out)
	if out["id"] != id || out["created"] != true || out["duplicate"] != false || out["status"] != "open" {
		t.Fatalf("first submit out=%v", out)
	}
	status, out = e.doJSON("POST", "/api/v1/tickets", "", body)
	assertStatus(t, status, 200, out)
	if out["duplicate"] != true || out["created"] != false || out["id"] != id {
		t.Fatalf("second submit out=%v", out)
	}
	var rows int
	if err := e.store.DB().QueryRow(`SELECT COUNT(*) FROM tickets`).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("rows=%d err=%v", rows, err)
	}
	var contactEnc string
	if err := e.store.DB().QueryRow(`SELECT contact_enc FROM tickets WHERE id=?`, id).Scan(&contactEnc); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(contactEnc, "secret-contact") {
		t.Fatal("contact stored in plaintext")
	}

	// Content hash dedupe with a different id.
	body2 := map[string]any{
		"id": newTicketID(t, 2), "category": "bug", "title": "crash on start", "content": "details here",
		"contact": "secret-contact@example.com", "app_version": "0.5.0", "os": "Windows 11",
	}
	status, out = e.doJSON("POST", "/api/v1/tickets", "", body2)
	assertStatus(t, status, 200, out)
	if out["duplicate"] != true || out["id"] != id {
		t.Fatalf("content dedupe out=%v", out)
	}

	// Public GET never returns contact; diagnostics and encrypted fields round-trip.
	status, out = e.doJSON("GET", "/api/v1/tickets/"+id, "", nil)
	assertStatus(t, status, 200, out)
	tk := out["ticket"].(map[string]any)
	if _, exists := tk["contact"]; exists {
		t.Fatalf("public ticket leaked contact: %v", tk)
	}
	if tk["title"] != "crash on start" || tk["status"] != "open" {
		t.Fatalf("ticket=%v", tk)
	}
	if tk["diagnostics"] == nil {
		t.Fatal("diagnostics missing")
	}
	status, out = e.doJSON("GET", "/api/v1/tickets/"+newTicketID(t, 9), "", nil)
	assertStatus(t, status, 404, out)
	status, out = e.doJSON("GET", "/api/v1/tickets/nothex", "", nil)
	assertStatus(t, status, 404, out)
	status, out = e.doJSON("POST", "/api/v1/tickets", "", map[string]any{"id": "short", "category": "bug", "title": "t", "content": "c"})
	assertStatus(t, status, 400, out)
	status, out = e.doJSON("POST", "/api/v1/tickets", "", map[string]any{"id": newTicketID(t, 3), "category": "nope", "title": "t", "content": "c"})
	assertStatus(t, status, 400, out)
}

func TestTicketRateLimitAndBodyLimit(t *testing.T) {
	e := newTestEnv(t, func(cfg *portal.Config) { cfg.TicketRateLimit = 2 })
	for i := 0; i < 3; i++ {
		status, out := e.doJSON("POST", "/api/v1/tickets", "", map[string]any{
			"id": newTicketID(t, byte(6+i)), "category": "other",
			"title": "limit", "content": "unique body " + string(rune('a'+i)),
		})
		if i < 2 {
			assertStatus(t, status, 200, out)
		} else if status != http.StatusTooManyRequests {
			t.Fatalf("expected 429, got %d out=%v", status, out)
		}
	}

	big := bytes.Repeat([]byte("x"), 200<<10)
	body, _ := json.Marshal(map[string]any{
		"id": newTicketID(t, 7), "category": "bug", "title": "big", "content": "c", "diagnostics": string(big),
	})
	status, _, raw := e.raw("POST", "/api/v1/tickets", "", body, "application/json", nil)
	if status != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body status=%d body=%s", status, raw)
	}
	// Invalid JSON.
	status, _, _ = e.raw("POST", "/api/v1/tickets", "", []byte("{"), "application/json", nil)
	if status != http.StatusBadRequest {
		t.Fatalf("invalid json status=%d", status)
	}
}
