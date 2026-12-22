package store

import (
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"obrt/internal/portal/auth"
)

func TestBFIDFiveDigitUniqueConcurrent(t *testing.T) {
	st := newTestStore(t)
	const n = 24
	var wg sync.WaitGroup
	var mu sync.Mutex
	seen := map[int]bool{}
	errs := make(chan error, n*2)
	for i := 0; i < n; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			u, err := st.CreateRegisteredUser(fmt.Sprintf("user%02d", i), "dummy-hash", fmt.Sprintf("nick%02d", i))
			if err != nil {
				errs <- err
				return
			}
			mu.Lock()
			if u.BFID < 10001 || u.BFID > 99999 || u.BFID == 10000 {
				errs <- fmt.Errorf("invalid bfid %d", u.BFID)
			}
			if seen[u.BFID] {
				errs <- fmt.Errorf("duplicate bfid %d", u.BFID)
			}
			seen[u.BFID] = true
			mu.Unlock()
		}(i)
		go func() {
			defer wg.Done()
			u, err := st.CreateGuest()
			if err != nil {
				errs <- err
				return
			}
			mu.Lock()
			if u.BFID < 10001 || u.BFID > 99999 || u.BFID == 10000 {
				errs <- fmt.Errorf("invalid guest bfid %d", u.BFID)
			}
			if seen[u.BFID] {
				errs <- fmt.Errorf("duplicate bfid %d", u.BFID)
			}
			seen[u.BFID] = true
			mu.Unlock()
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if len(seen) != n*2 {
		t.Fatalf("unique bfids=%d, want %d", len(seen), n*2)
	}
	// Registered usernames must remain unique.
	if _, err := st.CreateRegisteredUser("user00", "dummy-hash", "dup"); err != ErrConflict {
		t.Fatalf("duplicate username err=%v", err)
	}
}

func TestGuestRestrictionsAndType(t *testing.T) {
	st := newTestStore(t)
	g, err := st.CreateGuest()
	if err != nil {
		t.Fatal(err)
	}
	if g.AccountType != "guest" || g.Nickname != fmt.Sprintf("游客%d", g.BFID) {
		t.Fatalf("unexpected guest %+v", g)
	}
	if g.Username != "" || g.PasswordHash != "" {
		t.Fatal("guest must not have username/password")
	}
	nick := "hacked"
	bio := "bio"
	if _, err := st.UpdateProfile(g.UserID, &nick, &bio); err != ErrForbidden {
		t.Fatalf("guest profile update err=%v", err)
	}
	// Guests are the default identity and may keep an avatar too.
	if _, err := st.UpdateAvatar(g.UserID, "abc"); err != nil {
		t.Fatalf("guest avatar update err=%v", err)
	}
	// A real user with a guest-like nickname is still distinct.
	u, err := st.CreateRegisteredUser("realuser", "hash", fmt.Sprintf("游客%d", g.BFID))
	if err != nil {
		t.Fatal(err)
	}
	if u.AccountType != "registered" {
		t.Fatalf("account type=%s", u.AccountType)
	}
	got, err := st.GetUserByUsername("REALUSER")
	if err != nil || got.UserID != u.UserID {
		t.Fatalf("username lookup must be case-insensitive: %v", err)
	}
}

func TestSessionTokenHashedAndExpiry(t *testing.T) {
	st := newTestStore(t)
	u, err := st.CreateRegisteredUser("sessionuser", "hash", "session")
	if err != nil {
		t.Fatal(err)
	}
	token, hash, err := auth.NewToken()
	if err != nil {
		t.Fatal(err)
	}
	base := time.Now().Unix()
	if err := st.CreateSession(u.UserID, hash, base+3600); err != nil {
		t.Fatal(err)
	}
	var stored string
	if err := st.DB().QueryRow(`SELECT token_hash FROM sessions WHERE user_id = ?`, u.UserID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored == token || stored != hash {
		t.Fatal("session must store token hash only")
	}
	got, err := st.GetUserBySession(hash, base)
	if err != nil || got.UserID != u.UserID {
		t.Fatalf("session lookup err=%v", err)
	}
	if _, err := st.GetUserBySession(hash, base+7200); err != ErrNotFound {
		t.Fatalf("expired session err=%v", err)
	}
}

func TestProfileFollowAndLikes(t *testing.T) {
	st := newTestStore(t)
	a, _ := st.CreateRegisteredUser("alice", "hash", "Alice")
	b, _ := st.CreateRegisteredUser("bob", "hash", "Bob")
	nick := "Alice2"
	bio := "hello"
	updated, err := st.UpdateProfile(a.UserID, &nick, &bio)
	if err != nil || updated.Nickname != "Alice2" || updated.Bio != "hello" {
		t.Fatalf("profile update err=%v", err)
	}
	if _, _, err := st.Follow(a.UserID, a.UserID); err != ErrValidation {
		t.Fatalf("self follow err=%v", err)
	}
	created, count, err := st.Follow(a.UserID, b.UserID)
	if err != nil || !created || count != 1 {
		t.Fatalf("follow created=%v count=%d err=%v", created, count, err)
	}
	created, count, err = st.Follow(a.UserID, b.UserID)
	if err != nil || created || count != 1 {
		t.Fatalf("idempotent follow created=%v count=%d err=%v", created, count, err)
	}
	if got, _ := st.GetUserByBFID(b.BFID); got.FollowerCount != 1 || got.FollowingCount != 0 {
		t.Fatalf("follower counts %+v", got)
	}
	if got, _ := st.GetUserByBFID(a.BFID); got.FollowingCount != 1 {
		t.Fatalf("following counts %+v", got)
	}
	if _, err := st.Unfollow(a.UserID, b.UserID); err != nil {
		t.Fatal(err)
	}
}

func TestPrivatePostVisibilityAndLifecycle(t *testing.T) {
	st := newTestStore(t)
	a, _ := st.CreateRegisteredUser("author", "hash", "Author")
	b, _ := st.CreateRegisteredUser("other", "hash", "Other")
	post, err := st.CreatePost(PostInput{ChannelID: "general", UserID: a.UserID, Title: "secret", ContentMarkdown: "only me", Visibility: "private"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetPost(post.ID, b.UserID, false); err != ErrNotFound {
		t.Fatalf("private post visible to other: %v", err)
	}
	if _, err := st.GetPost(post.ID, a.UserID, false); err != nil {
		t.Fatalf("private post not visible to author: %v", err)
	}
	posts, _, err := st.ListChannelPosts("general", b.UserID, "", 20)
	if err != nil || len(posts) != 0 {
		t.Fatalf("private post leaked in list: len=%d err=%v", len(posts), err)
	}
	posts, _, err = st.ListChannelPosts("general", a.UserID, "", 20)
	if err != nil || len(posts) != 1 {
		t.Fatalf("author should see private post in list: len=%d err=%v", len(posts), err)
	}
	if _, err := st.UpdatePost(post.ID, b.UserID, false, PostPatch{}); err != ErrForbidden {
		t.Fatalf("non-author edit err=%v", err)
	}
	title := "updated"
	pub := "public"
	edited, err := st.UpdatePost(post.ID, a.UserID, false, PostPatch{Title: &title, Visibility: &pub})
	if err != nil || edited.ID != post.ID || edited.Title != "updated" || edited.Visibility != "public" || edited.EditedAt == 0 {
		t.Fatalf("edit failed: %+v err=%v", edited, err)
	}
	if _, err := st.GetPost(post.ID, b.UserID, false); err != nil {
		t.Fatalf("public post not visible: %v", err)
	}
	if _, err := st.DeletePost(post.ID, b.UserID, false); err != ErrForbidden {
		t.Fatalf("non-author delete err=%v", err)
	}
	if _, err := st.DeletePost(post.ID, a.UserID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetPost(post.ID, a.UserID, false); err != ErrNotFound {
		t.Fatalf("soft deleted post still visible: %v", err)
	}
}

func TestLikesAndRepliesIdempotent(t *testing.T) {
	st := newTestStore(t)
	a, _ := st.CreateRegisteredUser("likea", "hash", "A")
	b, _ := st.CreateRegisteredUser("likeb", "hash", "B")
	post, err := st.CreatePost(PostInput{ChannelID: "general", UserID: a.UserID, Title: "t", ContentMarkdown: "c"})
	if err != nil {
		t.Fatal(err)
	}
	changed, count, author, err := st.SetLike(post.ID, b.UserID, true)
	if err != nil || !changed || count != 1 || author != a.UserID {
		t.Fatalf("like changed=%v count=%d author=%s err=%v", changed, count, author, err)
	}
	changed, count, _, err = st.SetLike(post.ID, b.UserID, true)
	if err != nil || changed || count != 1 {
		t.Fatalf("idempotent like changed=%v count=%d err=%v", changed, count, err)
	}
	changed, count, _, err = st.SetLike(post.ID, b.UserID, false)
	if err != nil || !changed || count != 0 {
		t.Fatalf("unlike changed=%v count=%d err=%v", changed, count, err)
	}
	rid := ticketID('e')
	r1, err := st.CreateReply(post.ID, rid, b.UserID, false, "first")
	if err != nil || r1.Author.BFID != b.BFID {
		t.Fatalf("reply err=%v r=%+v", err, r1)
	}
	r2, err := st.CreateReply(post.ID, rid, b.UserID, false, "first")
	if err != nil || r2.ID != r1.ID {
		t.Fatalf("idempotent reply err=%v", err)
	}
	if n, _ := st.ReplyCount(post.ID); n != 1 {
		t.Fatalf("reply count=%d", n)
	}
	if _, err := st.DeleteReply(rid, post.ID, a.UserID, false); err != ErrForbidden {
		t.Fatalf("non-owner reply delete err=%v", err)
	}
	if _, err := st.DeleteReply(rid, post.ID, b.UserID, false); err != nil {
		t.Fatal(err)
	}
	if n, _ := st.ReplyCount(post.ID); n != 0 {
		t.Fatalf("reply count after delete=%d", n)
	}
}

func TestImageCacheDirIsolation(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "db.sqlite"), testKey())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetMediaDir(filepath.Join(t.TempDir(), "media")); err != nil {
		t.Fatal(err)
	}
	u, _ := st.CreateRegisteredUser("mediauser", "hash", "Media")
	png := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00}
	m, err := st.SaveMedia(u.UserID, "image/png", png)
	if err != nil {
		t.Fatal(err)
	}
	got, err := st.GetMedia(m.ID)
	if err != nil || got.ContentType != "image/png" {
		t.Fatalf("media lookup err=%v", err)
	}
	if _, err := st.SaveMedia(u.UserID, "image/svg+xml", []byte("<svg/>")); err != ErrValidation {
		t.Fatalf("svg save err=%v", err)
	}
}
