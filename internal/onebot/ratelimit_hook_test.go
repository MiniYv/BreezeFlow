package onebot

import (
	"context"
	"errors"
	"testing"
	"time"

	"obrt/internal/model"
	"obrt/internal/ratelimit"
)

type avatarFakeHost struct {
	fakeHost
	avatarPath string
}

func (a *avatarFakeHost) SetQQAvatar(_ context.Context, path string) error {
	a.avatarPath = path
	return nil
}

func TestSendPeerKeyDerivation(t *testing.T) {
	if got := SendPeerKey(model.SendRequest{GroupID: 12345}); got != "group:12345" {
		t.Fatalf("group key=%q", got)
	}
	if got := SendPeerKey(model.SendRequest{PeerID: 67890}); got != "private:67890" {
		t.Fatalf("private key=%q", got)
	}
	if got := SendPeerKey(model.SendRequest{TempGroupID: 111, PeerID: 222}); got != "temp:111:222" {
		t.Fatalf("temp key=%q", got)
	}
	if got := SendPeerKey(model.SendRequest{}); got != "global" {
		t.Fatalf("global key=%q", got)
	}
}

func TestEngineSendLimiterThrottlesPerPeerAndRespectsCancel(t *testing.T) {
	host := &avatarFakeHost{fakeHost: fakeHost{healthy: true}}
	e := newTestEngine(host)
	e.SetOnline(true)

	// Wrapping host must preserve optional interfaces like SetQQAvatar.
	if err := e.SetQQAvatar(context.Background(), "avatar.png"); err != nil || host.avatarPath != "avatar.png" {
		t.Fatalf("SetQQAvatar broken by host wrapper: path=%q err=%v", host.avatarPath, err)
	}

	// Default nil limiter imposes zero delay.
	if e.SendLimiter() != nil {
		t.Fatal("default send limiter must be nil")
	}

	lim := ratelimit.New(ratelimit.Options{
		RatePerSecond:     0.5, // 2s per token
		BurstCapacity:     1,
		Jitter:            0,
		MaxQueuePerBucket: 1,
	})
	defer lim.Close()
	e.SetSendLimiter(lim)

	reqGroupA := model.SendRequest{GroupID: 1001, Elements: []model.Element{{Type: model.ElemText, Text: "a"}}}
	reqGroupB := model.SendRequest{GroupID: 1002, Elements: []model.Element{{Type: model.ElemText, Text: "b"}}}

	// First send to group A consumes its 1 burst token immediately.
	if _, err := e.Send(context.Background(), reqGroupA); err != nil {
		t.Fatalf("first group A send failed: %v", err)
	}
	// Group B has an independent bucket and succeeds immediately.
	if _, err := e.Send(context.Background(), reqGroupB); err != nil {
		t.Fatalf("first group B send failed: %v", err)
	}

	// Second send to group A blocks until context deadline -> canceled cleanly, host not called.
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	_, err := e.Send(ctx, reqGroupA)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline exceeded while throttled, got %v", err)
	}
	if len(host.sent) != 2 {
		t.Fatalf("expected 2 sends to reach host, got %d", len(host.sent))
	}

	// Clearing limiter restores unthrottled sends.
	e.SetSendLimiter(nil)
	if _, err := e.Send(context.Background(), reqGroupA); err != nil {
		t.Fatalf("unthrottled send after clearing limiter failed: %v", err)
	}
	if len(host.sent) != 3 {
		t.Fatalf("expected 3 sends to reach host, got %d", len(host.sent))
	}
}

type extCapHost struct {
	fakeHost
}

func (h *extCapHost) Credentials(_ context.Context, domain string) (CookieData, error) {
	return CookieData{UIN: 10001, SKey: "skey_" + domain}, nil
}

func (h *extCapHost) MediaInfo(_ context.Context, ref string) (MediaInfo, bool, error) {
	return MediaInfo{File: ref, FileName: "a.png"}, true, nil
}

func (h *extCapHost) CleanCache(_ context.Context) (CleanCacheResult, error) {
	return CleanCacheResult{MediaRemoved: 2}, nil
}

func TestSendLimitHostPreservesOptionalCapabilities(t *testing.T) {
	e := newTestEngine(&extCapHost{fakeHost: fakeHost{healthy: true}})
	e.SetOnline(true)

	cd, err := e.Credentials(context.Background(), "qzone.qq.com")
	if err != nil || cd.SKey != "skey_qzone.qq.com" {
		t.Fatalf("Credentials delegation failed: %+v err=%v", cd, err)
	}
	mi, ok, err := e.MediaInfo(context.Background(), "img1")
	if err != nil || !ok || mi.File != "img1" {
		t.Fatalf("MediaInfo delegation failed: %+v ok=%v err=%v", mi, ok, err)
	}
	cc, err := e.CleanCache(context.Background())
	if err != nil || cc.MediaRemoved != 2 {
		t.Fatalf("CleanCache delegation failed: %+v err=%v", cc, err)
	}
}
