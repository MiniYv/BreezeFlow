package httpapi

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"obrt/internal/portal/auth"
)

func TestRegisterLoginProfileAndGuest(t *testing.T) {
	e := newTestEnv(t, nil)

	// Register + login + me.
	token, user := e.register("alice")
	bfid := bfidOf(user)
	if bfid < 10001 || bfid > 99999 || user["accountType"] != "registered" {
		t.Fatalf("unexpected user %v", user)
	}
	status, out := e.doJSON("GET", "/api/v1/community/me", token, nil)
	assertStatus(t, status, 200, out)
	if out["user"].(map[string]any)["nickname"] != "Nick_alice" {
		t.Fatalf("me nickname=%v", out["user"])
	}
	// X-Community-Token is accepted and prioritized.
	status, _, raw := e.doHeaders("GET", "/api/v1/community/me", nil, map[string]string{"X-Community-Token": token})
	if status != 200 || !strings.Contains(string(raw), `"username":"alice"`) {
		t.Fatalf("X-Community-Token auth failed status=%d body=%s", status, raw)
	}
	status, out = e.doJSON("POST", "/api/v1/community/auth/login", "", map[string]any{"username": "alice", "password": "password123"})
	assertStatus(t, status, 200, out)
	if out["token"] == "" {
		t.Fatal("login returned empty token")
	}
	status, out = e.doJSON("POST", "/api/v1/community/auth/login", "", map[string]any{"username": "alice", "password": "wrong-password"})
	assertStatus(t, status, 401, out)

	// Profile edit, including a guest-like nickname for a real user.
	status, out = e.doJSON("PATCH", "/api/v1/community/me", token, map[string]any{"nickname": "游客55555", "bio": "hello world"})
	assertStatus(t, status, 200, out)
	if out["user"].(map[string]any)["accountType"] != "registered" {
		t.Fatal("nickname must not change account type")
	}
	status, out = e.doJSON("PATCH", "/api/v1/community/me", token, map[string]any{"nickname": strings.Repeat("x", 40)})
	assertStatus(t, status, 400, out)

	// Logout revokes the session.
	status, out = e.doJSON("POST", "/api/v1/community/auth/logout", token, map[string]any{})
	assertStatus(t, status, 200, out)
	status, out = e.doJSON("GET", "/api/v1/community/me", token, nil)
	assertStatus(t, status, 401, out)

	// Guest creation, fixed nickname, forbidden edits.
	gtoken, guest := e.guest()
	gbfid := bfidOf(guest)
	if guest["accountType"] != "guest" || guest["nickname"] != fmt.Sprintf("游客%d", gbfid) {
		t.Fatalf("guest=%v", guest)
	}
	if gbfid < 10001 || gbfid > 99999 {
		t.Fatalf("guest bfid=%d", gbfid)
	}
	status, out = e.doJSON("PATCH", "/api/v1/community/me", gtoken, map[string]any{"nickname": "changed"})
	assertStatus(t, status, 403, out)
	status, out = e.doJSON("PATCH", "/api/v1/community/me", gtoken, map[string]any{"bio": "bio"})
	assertStatus(t, status, 403, out)
	status, out = e.upload(gtoken, "file", "a.png", "image/png", pngBytes, "/api/v1/community/me/avatar")
	assertStatus(t, status, 200, out)
	// Guest can still read its own profile.
	status, out = e.doJSON("GET", "/api/v1/community/me", gtoken, nil)
	assertStatus(t, status, 200, out)

	// Validation and duplicate username.
	status, out = e.doJSON("POST", "/api/v1/community/auth/register", "", map[string]any{"username": "alice", "password": "password123", "nickname": "dup"})
	assertStatus(t, status, 409, out)
	status, out = e.doJSON("POST", "/api/v1/community/auth/register", "", map[string]any{"username": "ab", "password": "password123", "nickname": "short"})
	assertStatus(t, status, 400, out)
	status, out = e.doJSON("POST", "/api/v1/community/auth/register", "", map[string]any{"username": "goodname", "password": "short", "nickname": "pw"})
	assertStatus(t, status, 400, out)
	status, out = e.doJSON("POST", "/api/v1/community/auth/register", "", map[string]any{"username": "goodname", "password": "password123", "nickname": ""})
	assertStatus(t, status, 400, out)
}

func TestBannedUserAndExpiredSession(t *testing.T) {
	e := newTestEnv(t, nil)
	token, user := e.register("banneduser")
	// Simulate a ban at the storage layer and revoke sessions.
	if _, err := e.store.DB().Exec(`UPDATE users SET banned = 1 WHERE user_id = ?`, user["userId"].(string)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.DB().Exec(`DELETE FROM sessions WHERE user_id = ?`, user["userId"].(string)); err != nil {
		t.Fatal(err)
	}
	status, out := e.doJSON("GET", "/api/v1/community/me", token, nil)
	assertStatus(t, status, 401, out)
	status, out = e.doJSON("POST", "/api/v1/community/auth/login", "", map[string]any{"username": "banneduser", "password": "password123"})
	assertStatus(t, status, 403, out)
	// Removing the ban restores login.
	if _, err := e.store.DB().Exec(`UPDATE users SET banned = 0 WHERE user_id = ?`, user["userId"].(string)); err != nil {
		t.Fatal(err)
	}
	status, out = e.doJSON("POST", "/api/v1/community/auth/login", "", map[string]any{"username": "banneduser", "password": "password123"})
	assertStatus(t, status, 200, out)

	// Expired session token returns 401.
	_, expiredUser := e.register("expireduser")
	expiredToken := "expired-session-token-for-test"
	if err := e.store.CreateSession(expiredUser["userId"].(string), auth.HashToken(expiredToken), time.Now().Add(-time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	status, out = e.doJSON("GET", "/api/v1/community/me", expiredToken, nil)
	assertStatus(t, status, 401, out)
}
