package store

import (
	"testing"
)

func TestChannelsAndPostPaging(t *testing.T) {
	st := newTestStore(t)
	channels, err := st.ListChannels()
	if err != nil || len(channels) < 3 {
		t.Fatalf("default channels=%d err=%v", len(channels), err)
	}
	if _, err := st.GetChannel("general"); err != nil {
		t.Fatal(err)
	}
	if ro, _ := st.GetChannel("announcements"); ro == nil || ro.PostingEnabled {
		t.Fatal("announcements channel must be read-only by default")
	}
	u, _ := st.CreateRegisteredUser("pager", "hash", "Pager")
	for i := 0; i < 5; i++ {
		if _, err := st.CreatePost(PostInput{ChannelID: "general", UserID: u.UserID, Title: string(rune('a' + i)), ContentMarkdown: "body"}); err != nil {
			t.Fatal(err)
		}
	}
	page1, cursor, err := st.ListChannelPosts("general", u.UserID, "", 2)
	if err != nil || len(page1) != 2 || cursor == "" {
		t.Fatalf("page1 len=%d cursor=%q err=%v", len(page1), cursor, err)
	}
	page2, cursor2, err := st.ListChannelPosts("general", u.UserID, cursor, 2)
	if err != nil || len(page2) != 2 || cursor2 == "" {
		t.Fatalf("page2 len=%d cursor=%q err=%v", len(page2), cursor2, err)
	}
	seen := map[string]bool{}
	for _, p := range append(page1, page2...) {
		if seen[p.ID] {
			t.Fatal("duplicate post across pages")
		}
		seen[p.ID] = true
	}
	if len(seen) != 4 {
		t.Fatalf("unique posts=%d", len(seen))
	}
	// Channel IDs are immutable through update.
	ch, err := st.CreateChannel(Channel{ID: "ch-test", Name: "Test", PostingEnabled: true})
	if err != nil {
		t.Fatal(err)
	}
	newName := "Renamed"
	updated, err := st.UpdateChannel(ch.ID, ChannelPatch{Name: &newName})
	if err != nil || updated.ID != "ch-test" || updated.Name != "Renamed" {
		t.Fatalf("channel update %+v err=%v", updated, err)
	}
	if _, err := st.CreateChannel(Channel{ID: "ch-test", Name: "Dup", PostingEnabled: true}); err != ErrConflict {
		t.Fatalf("duplicate channel err=%v", err)
	}
}

func TestCreatePostWithImagesAndDelete(t *testing.T) {
	st := newTestStore(t)
	u, _ := st.CreateRegisteredUser("imagepost", "hash", "Image")
	png := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00}
	m, err := st.SaveMedia(u.UserID, "image/png", png)
	if err != nil {
		t.Fatal(err)
	}
	post, err := st.CreatePost(PostInput{ChannelID: "general", UserID: u.UserID, Title: "with image", ContentMarkdown: "![x](/media/a)", ImageIDs: []string{m.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if len(post.Images) != 1 || post.Images[0].ID != m.ID || post.Images[0].URL != "/media/"+m.ID {
		t.Fatalf("images %+v", post.Images)
	}
	if _, err := st.DeletePost(post.ID, u.UserID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetPost(post.ID, u.UserID, false); err != ErrNotFound {
		t.Fatalf("delete failed: %v", err)
	}
}

func TestAnnouncementVersionIdempotent(t *testing.T) {
	st := newTestStore(t)
	in := AnnouncementInput{Title: "v1", ContentMarkdown: "notes", VersionTag: "v0.5.0", Pinned: true}
	a1, dup, err := st.CreateAnnouncement(in)
	if err != nil || dup {
		t.Fatalf("create dup=%v err=%v", dup, err)
	}
	a2, dup, err := st.CreateAnnouncement(AnnouncementInput{Title: "other", ContentMarkdown: "other", VersionTag: "v0.5.0"})
	if err != nil || !dup || a2.ID != a1.ID || a2.Title != "v1" {
		t.Fatalf("idempotent version dup=%v a2=%+v err=%v", dup, a2, err)
	}
	list, err := st.ListAnnouncements(10)
	if err != nil || len(list) != 1 {
		t.Fatalf("announcements=%d err=%v", len(list), err)
	}
	newTitle := "v1-edited"
	upd, err := st.UpdateAnnouncement(a1.ID, &newTitle, nil, nil)
	if err != nil || upd.Title != "v1-edited" {
		t.Fatalf("update err=%v", err)
	}
	if err := st.DeleteAnnouncement(a1.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetAnnouncement(a1.ID); err != ErrNotFound {
		t.Fatalf("deleted announcement err=%v", err)
	}
}

func TestNotificationsAndReadState(t *testing.T) {
	st := newTestStore(t)
	u, _ := st.CreateRegisteredUser("notify", "hash", "Notify")
	n1, err := st.Notify(u.UserID, "announcement.published", map[string]any{"title": "hi"})
	if err != nil || n1.Read {
		t.Fatalf("notify err=%v", err)
	}
	if _, err := st.Notify(u.UserID, "ticket.reply", map[string]any{"ticketId": ticketID('a')}); err != nil {
		t.Fatal(err)
	}
	list, unread, err := st.ListNotifications(u.UserID, 10)
	if err != nil || len(list) != 2 || unread != 2 {
		t.Fatalf("list len=%d unread=%d err=%v", len(list), unread, err)
	}
	unread, err = st.MarkNotificationsRead(u.UserID, []string{n1.ID}, false)
	if err != nil || unread != 1 {
		t.Fatalf("mark one unread=%d err=%v", unread, err)
	}
	unread, err = st.MarkNotificationsRead(u.UserID, nil, true)
	if err != nil || unread != 0 {
		t.Fatalf("mark all unread=%d err=%v", unread, err)
	}
}

func TestTelemetryStorage(t *testing.T) {
	st := newTestStore(t)
	reg, _ := st.CreateRegisteredUser("statreg", "hash", "Reg")
	if _, err := st.SetConsent(reg.UserID, "v1", true); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateTelemetry(reg.UserID, TelemetrySnapshot{QQVersion: "9.9.37", Online: true, MemoryMB: 120.5, CPUPercent: 3.2, OS: NormalizeOS("Windows 11"), Instances: 2}); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetUserByID(reg.UserID)
	if err != nil {
		t.Fatal(err)
	}
	if got.OS != "Windows" || got.QQVersion != "9.9.37" || !got.Online || got.MemoryMB != 120.5 || got.CPUPercent != 3.2 || got.Instances != 2 {
		t.Fatalf("stored telemetry %+v", got)
	}
	// Without consent telemetry updates are rejected.
	guest, _ := st.CreateGuest()
	if _, err := st.UpdateTelemetry(guest.UserID, TelemetrySnapshot{QQVersion: "x", Online: true}); err != ErrForbidden {
		t.Fatalf("unconsented telemetry err=%v", err)
	}
	if _, err := st.SetConsent(guest.UserID, "v1", true); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateTelemetry(guest.UserID, TelemetrySnapshot{QQVersion: "9.9.37", Online: false}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetConsent(guest.UserID, "", false); err != nil {
		t.Fatal(err)
	}
	g, _ := st.GetUserByID(guest.UserID)
	if g.ConsentVersion != "" || g.ConsentedAt != 0 {
		t.Fatalf("consent not withdrawn: %+v", g)
	}
}

func TestOSNormalization(t *testing.T) {
	cases := map[string]string{
		"Windows 10": "Windows",
		"Windows 11": "Windows",
		"windows":    "Windows",
		"Linux":      "Linux",
		"linux 6.1":  "Linux",
		"":           "",
	}
	for in, want := range cases {
		if got := NormalizeOS(in); got != want {
			t.Fatalf("NormalizeOS(%q)=%q want %q", in, got, want)
		}
	}
}
