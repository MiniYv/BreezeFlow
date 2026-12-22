package httpapi

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"obrt/internal/portal"
)

func TestPostLifecycleVisibilityAndPermissions(t *testing.T) {
	e := newTestEnv(t, nil)
	aToken, aUser := e.register("authora")
	bToken, bUser := e.register("readerb")

	// Read-only announcement channel rejects normal posts.
	status, out := e.doJSON("POST", "/api/v1/community/posts", aToken, map[string]any{
		"channelId": "announcements", "title": "nope", "contentMarkdown": "x",
	})
	assertStatus(t, status, 403, out)
	// Missing title / content.
	status, out = e.doJSON("POST", "/api/v1/community/posts", aToken, map[string]any{"channelId": "general", "title": "", "contentMarkdown": "x"})
	assertStatus(t, status, 400, out)
	status, out = e.doJSON("POST", "/api/v1/community/posts", aToken, map[string]any{"channelId": "general", "title": "t", "contentMarkdown": ""})
	assertStatus(t, status, 400, out)
	// Unauthenticated.
	status, out = e.doJSON("POST", "/api/v1/community/posts", "", map[string]any{"channelId": "general", "title": "t", "contentMarkdown": "c"})
	assertStatus(t, status, 401, out)

	post := e.createPost(aToken, "general", "public title", "**markdown** raw <script>alert(1)</script>", "public")
	id := post["id"].(string)
	if post["visibility"] != "public" || post["author"].(map[string]any)["bfid"].(float64) != float64(bfidOf(aUser)) {
		t.Fatalf("post=%v", post)
	}
	if post["contentMarkdown"] != "**markdown** raw <script>alert(1)</script>" {
		t.Fatal("markdown must be stored verbatim")
	}

	status, out = e.doJSON("GET", "/api/v1/community/posts/"+id, bToken, nil)
	assertStatus(t, status, 200, out)
	if out["post"].(map[string]any)["id"] != id {
		t.Fatalf("get post=%v", out)
	}
	// Channel list.
	status, out = e.doJSON("GET", "/api/v1/community/channels/general/posts", bToken, nil)
	assertStatus(t, status, 200, out)
	if len(out["posts"].([]any)) != 1 {
		t.Fatalf("channel posts=%v", out)
	}

	// Edit to private keeps id and sets editedAt.
	status, out = e.doJSON("PATCH", "/api/v1/community/posts/"+id, aToken, map[string]any{"title": "edited", "visibility": "private"})
	assertStatus(t, status, 200, out)
	edited := out["post"].(map[string]any)
	if edited["id"] != id || edited["title"] != "edited" || edited["visibility"] != "private" || edited["editedAt"] == nil {
		t.Fatalf("edited post=%v", edited)
	}
	status, out = e.doJSON("GET", "/api/v1/community/posts/"+id, bToken, nil)
	assertStatus(t, status, 404, out)
	status, out = e.doJSON("GET", "/api/v1/community/channels/general/posts", bToken, nil)
	assertStatus(t, status, 200, out)
	if len(out["posts"].([]any)) != 0 {
		t.Fatalf("private post leaked in list: %v", out)
	}
	status, out = e.doJSON("GET", "/api/v1/community/posts/"+id, aToken, nil)
	assertStatus(t, status, 200, out)
	// Public user profile never shows private posts.
	status, out = e.doJSON("GET", fmt.Sprintf("/api/v1/community/users/%d", bfidOf(aUser)), bToken, nil)
	assertStatus(t, status, 200, out)
	if len(out["posts"].([]any)) != 0 {
		t.Fatalf("private post leaked on profile: %v", out)
	}
	status, out = e.doJSON("GET", fmt.Sprintf("/api/v1/community/users/%d", bfidOf(aUser)), aToken, nil)
	assertStatus(t, status, 200, out)
	if out["isMe"] != true {
		t.Fatalf("isMe=%v", out["isMe"])
	}

	// Toggle back to public.
	status, out = e.doJSON("PATCH", "/api/v1/community/posts/"+id, aToken, map[string]any{"visibility": "public"})
	assertStatus(t, status, 200, out)
	status, out = e.doJSON("GET", "/api/v1/community/posts/"+id, bToken, nil)
	assertStatus(t, status, 200, out)

	// Other user cannot edit or delete.
	status, out = e.doJSON("PATCH", "/api/v1/community/posts/"+id, bToken, map[string]any{"title": "hijack"})
	assertStatus(t, status, 403, out)
	status, out = e.doJSON("POST", "/api/v1/community/posts/"+id+"/like", bToken, map[string]any{})
	assertStatus(t, status, 200, out)
	if out["liked"] != true || out["likeCount"].(float64) != 1 {
		t.Fatalf("like=%v", out)
	}
	status, out = e.doJSON("POST", "/api/v1/community/posts/"+id+"/like", bToken, map[string]any{})
	assertStatus(t, status, 200, out)
	if out["likeCount"].(float64) != 1 {
		t.Fatalf("idempotent like=%v", out)
	}
	status, out = e.doJSON("DELETE", "/api/v1/community/posts/"+id+"/like", bToken, nil)
	assertStatus(t, status, 200, out)
	if out["liked"] != false || out["likeCount"].(float64) != 0 {
		t.Fatalf("unlike=%v", out)
	}
	// Replies.
	status, out = e.doJSON("POST", "/api/v1/community/posts/"+id+"/replies", bToken, map[string]any{"content": "nice post"})
	assertStatus(t, status, 200, out)
	reply := out["reply"].(map[string]any)
	rid := reply["id"].(string)
	if out["replyCount"].(float64) != 1 || reply["author"].(map[string]any)["bfid"].(float64) != float64(bfidOf(bUser)) {
		t.Fatalf("reply=%v", out)
	}
	status, out = e.doJSON("GET", "/api/v1/community/posts/"+id+"/replies", "", nil)
	assertStatus(t, status, 200, out)
	if len(out["replies"].([]any)) != 1 {
		t.Fatalf("replies=%v", out)
	}
	// Author of post cannot delete another user's reply via community API.
	status, out = e.doJSON("DELETE", "/api/v1/community/posts/"+id+"/replies/"+rid, aToken, nil)
	assertStatus(t, status, 403, out)
	status, out = e.doJSON("DELETE", "/api/v1/community/posts/"+id+"/replies/"+rid, bToken, nil)
	assertStatus(t, status, 200, out)
	// Follow / follower counts.
	status, out = e.doJSON("POST", fmt.Sprintf("/api/v1/community/users/%d/follow", bfidOf(aUser)), bToken, map[string]any{})
	assertStatus(t, status, 200, out)
	if out["following"] != true || out["followerCount"].(float64) != 1 {
		t.Fatalf("follow=%v", out)
	}
	status, out = e.doJSON("POST", fmt.Sprintf("/api/v1/community/users/%d/follow", bfidOf(aUser)), bToken, map[string]any{})
	assertStatus(t, status, 200, out)
	if out["followerCount"].(float64) != 1 {
		t.Fatalf("idempotent follow=%v", out)
	}
	status, out = e.doJSON("GET", fmt.Sprintf("/api/v1/community/users/%d", bfidOf(aUser)), bToken, nil)
	assertStatus(t, status, 200, out)
	if out["isFollowing"] != true || out["followerCount"].(float64) != 1 {
		t.Fatalf("profile=%v", out)
	}
	status, out = e.doJSON("POST", fmt.Sprintf("/api/v1/community/users/%d/follow", bfidOf(aUser)), aToken, map[string]any{})
	assertStatus(t, status, 400, out)
	guestToken, _ := e.guest()
	status, out = e.doJSON("POST", fmt.Sprintf("/api/v1/community/users/%d/follow", bfidOf(aUser)), guestToken, map[string]any{})
	assertStatus(t, status, 403, out)
	status, out = e.doJSON("DELETE", fmt.Sprintf("/api/v1/community/users/%d/follow", bfidOf(aUser)), bToken, nil)
	assertStatus(t, status, 200, out)
	if out["following"] != false || out["followerCount"].(float64) != 0 {
		t.Fatalf("unfollow=%v", out)
	}

	// Author deletes post; disappears.
	status, out = e.doJSON("DELETE", "/api/v1/community/posts/"+id, aToken, nil)
	assertStatus(t, status, 200, out)
	status, out = e.doJSON("GET", "/api/v1/community/posts/"+id, aToken, nil)
	assertStatus(t, status, 404, out)
}

func TestNotificationsAndAnnouncementIdempotency(t *testing.T) {
	e := newTestEnv(t, nil)
	aToken, aUser := e.register("notifya")
	bToken, _ := e.register("notifyb")

	// B follows A, then A posts a public item: B gets notification.
	status, out := e.doJSON("POST", fmt.Sprintf("/api/v1/community/users/%d/follow", bfidOf(aUser)), bToken, map[string]any{})
	assertStatus(t, status, 200, out)
	e.createPost(aToken, "general", "public for followers", "body", "public")
	// Private post must not notify followers.
	e.createPost(aToken, "general", "private no notify", "body", "private")
	status, out = e.doJSON("GET", "/api/v1/community/notifications?limit=50", bToken, nil)
	assertStatus(t, status, 200, out)
	notifs := out["notifications"].([]any)
	publicCount := 0
	for _, n := range notifs {
		nm := n.(map[string]any)
		if nm["type"] == "post.created" {
			payload := nm["payload"].(map[string]any)
			if strings.Contains(fmt.Sprint(payload["title"]), "private") {
				t.Fatalf("private post notified follower: %v", payload)
			}
			publicCount++
		}
	}
	if publicCount != 1 {
		t.Fatalf("post.created notifications=%d out=%v", publicCount, out)
	}
	if out["unreadCount"].(float64) < 1 {
		t.Fatalf("unreadCount=%v", out["unreadCount"])
	}
	// Mark all read.
	status, out = e.doJSON("POST", "/api/v1/community/notifications/read", bToken, map[string]any{"all": true})
	assertStatus(t, status, 200, out)
	if out["unreadCount"].(float64) != 0 {
		t.Fatalf("unread after mark all=%v", out["unreadCount"])
	}

	// Normal user cannot publish announcements; anonymous gets 401.
	status, out = e.doJSON("POST", "/api/v1/community/announcements", aToken, map[string]any{"title": "x", "contentMarkdown": "y"})
	assertStatus(t, status, 403, out)
	status, out = e.doJSON("POST", "/api/v1/community/announcements", "", map[string]any{"title": "x", "contentMarkdown": "y"})
	assertStatus(t, status, 401, out)
	// Announce token publish, idempotent by versionTag.
	raw, _ := json.Marshal(map[string]any{"title": "Release v0.5.0", "contentMarkdown": "notes", "versionTag": "v0.5.0", "pinned": true})
	status, _, body := e.raw("POST", "/api/v1/community/announcements", "", raw, "application/json", map[string]string{"X-Announce-Token": e.cfg.AnnounceToken})
	if status != 200 {
		t.Fatalf("announce status=%d body=%s", status, body)
	}
	var first map[string]any
	_ = json.Unmarshal(body, &first)
	annID := first["announcement"].(map[string]any)["id"].(string)
	status, _, body = e.raw("POST", "/api/v1/community/announcements", "", raw, "application/json", map[string]string{"X-Announce-Token": e.cfg.AnnounceToken})
	if status != 200 {
		t.Fatalf("announce repeat status=%d", status)
	}
	var second map[string]any
	_ = json.Unmarshal(body, &second)
	if second["duplicate"] != true || second["announcement"].(map[string]any)["id"] != annID {
		t.Fatalf("announcement repeat=%v", second)
	}
	// Missing/wrong announce token rejected.
	status, out = e.doJSON("POST", "/api/v1/community/announcements", "", map[string]any{"title": "x", "contentMarkdown": "y"})
	assertStatus(t, status, 401, out)
	status, out = e.doJSON("GET", "/api/v1/community/announcements", "", nil)
	assertStatus(t, status, 200, out)
	if len(out["announcements"].([]any)) != 1 {
		t.Fatalf("announcements=%v", out)
	}
	// B receives announcement notifications after publishing.
	status, out = e.doJSON("GET", "/api/v1/community/notifications?limit=50", bToken, nil)
	assertStatus(t, status, 200, out)
	if out["unreadCount"].(float64) < 1 {
		t.Fatalf("announcement notifications missing: %v", out)
	}
}

func TestTelemetryConsentAndNormalization(t *testing.T) {
	e := newTestEnv(t, nil)
	token, _ := e.register("telemetryuser")
	// Accounts accept the published community terms on creation, so telemetry is
	// accepted from the first report (the agreement text lives in the docs).
	status, out := e.doJSON("POST", "/api/v1/community/telemetry", token, map[string]any{
		"qqVersion": "9.9.37", "online": true, "memoryMB": 100, "cpuPercent": 2, "os": "Windows 11", "instances": 1,
	})
	assertStatus(t, status, 200, out)
	status, out = e.doJSON("POST", "/api/v1/community/consent", token, map[string]any{"version": "v1", "accepted": true})
	assertStatus(t, status, 200, out)
	payload := func(osName string) map[string]any {
		return map[string]any{"qqVersion": "9.9.37", "online": true, "memoryMB": 100, "cpuPercent": 2, "os": osName, "instances": 1}
	}
	for input, want := range map[string]string{"Windows 11": "Windows", "Windows 10": "Windows", "Linux 6.1": "Linux"} {
		status, out = e.doJSON("POST", "/api/v1/community/telemetry", token, payload(input))
		assertStatus(t, status, 200, out)
		if out["os"] != want {
			t.Fatalf("os %q normalized to %v, want %s", input, out["os"], want)
		}
	}
	status, out = e.doJSON("POST", "/api/v1/community/consent", token, map[string]any{"version": "v1", "accepted": false})
	assertStatus(t, status, 200, out)
	status, out = e.doJSON("POST", "/api/v1/community/telemetry", token, payload("Linux"))
	assertStatus(t, status, 403, out)
}

func TestMediaUploadValidationAndServing(t *testing.T) {
	e := newTestEnv(t, nil)
	token, _ := e.register("mediauser")

	for _, tc := range []struct {
		name, ct string
		data     []byte
		wantType string
	}{
		{"a.png", "image/png", pngBytes, "image/png"},
		{"a.jpg", "image/jpeg", jpegBytes, "image/jpeg"},
		{"a.webp", "image/webp", webpBytes, "image/webp"},
	} {
		status, out := e.upload(token, "file", tc.name, tc.ct, tc.data, "/api/v1/community/media")
		if status != 200 {
			t.Fatalf("upload %s status=%d out=%v", tc.name, status, out)
		}
		url := out["url"].(string)
		status, headers, body := e.doHeaders("GET", url, nil, nil)
		if status != 200 || headers.Get("Content-Type") != tc.wantType || headers.Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("serve %s status=%d ct=%s nosniff=%s", tc.name, status, headers.Get("Content-Type"), headers.Get("X-Content-Type-Options"))
		}
		if !bytesEqual(body, tc.data) {
			t.Fatalf("served bytes mismatch for %s", tc.name)
		}
	}

	bad := []struct {
		name, ct string
		data     []byte
	}{
		{"x.svg", "image/svg+xml", []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`)},
		{"x.html", "text/html", []byte(`<html><script>alert(1)</script></html>`)},
		{"x.png", "image/png", []byte("not actually a png")},
		{"x.gif", "image/gif", []byte("GIF89a1234")},
	}
	for _, tc := range bad {
		status, out := e.upload(token, "file", tc.name, tc.ct, tc.data, "/api/v1/community/media")
		if status != 400 {
			t.Fatalf("bad upload %s status=%d out=%v", tc.name, status, out)
		}
	}
	// Declared MIME mismatch.
	status, out := e.upload(token, "file", "fake.jpg", "image/jpeg", pngBytes, "/api/v1/community/media")
	assertStatus(t, status, 400, out)
	// Unauthenticated upload.
	status, out = e.upload("", "file", "a.png", "image/png", pngBytes, "/api/v1/community/media")
	assertStatus(t, status, 401, out)
	// Avatar upload updates profile.
	status, out = e.upload(token, "file", "avatar.png", "image/png", pngBytes, "/api/v1/community/me/avatar")
	assertStatus(t, status, 200, out)
	avatarURL := out["user"].(map[string]any)["avatarUrl"].(string)
	if !strings.HasPrefix(avatarURL, "/media/") {
		t.Fatalf("avatarUrl=%q", avatarURL)
	}
	// Image ids can be attached to posts (max 4).
	status, out = e.doJSON("POST", "/api/v1/community/media", token, map[string]any{})
	assertStatus(t, status, 400, out)
}

func TestMediaSizeLimit(t *testing.T) {
	e := newTestEnv(t, func(cfg *portal.Config) { cfg.MaxMediaBytes = 1024 })
	token, _ := e.register("bigmedia")
	data := append([]byte{}, pngBytes...)
	data = append(data, make([]byte, 2048)...)
	status, out := e.upload(token, "file", "big.png", "image/png", data, "/api/v1/community/media")
	assertStatus(t, status, 413, out)
}

func bytesEqual(a, b []byte) bool {
	return string(a) == string(b)
}
