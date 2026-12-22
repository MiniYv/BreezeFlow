package manager

// identity_probe.go -- actively read the account's own nickname.
//
// The nickname used to arrive only as a side effect of this account sending a
// message: before that the panel showed a "not injected" placeholder even while
// messages were already flowing. Login can also happen long after injection, or
// never (no remembered session), so a single start-up read is not enough. This
// keeps asking until the client can answer, then goes quiet.

import (
	"context"
	"time"
)

// Nicknames are short live text (no display TTL): poll regularly and always
// read fresh, with a faster retry before the first reliable name is known.
const (
	identityPollFast = 30 * time.Second
	identityPollSlow = 5 * time.Minute
)

// selfInfoReply mirrors goq selfInfo. The first call can answer async
// while it primes the profile service, so a second read is what returns the
// cached record.
type selfInfoReply struct {
	OK       bool   `json:"ok"`
	UIN      int64  `json:"uin"`
	Nickname string `json:"nickname"`
	Async    bool   `json:"async"`
	Err      string `json:"err"`
}

// probeSelfIdentity runs until ctx ends. It only issues a call while the name is
// missing, so a healthy account costs nothing.
func (l *qqLink) probeSelfIdentity(ctx context.Context) {
	select {
	case <-ctx.Done():
		return
	case <-time.After(10 * time.Second):
	}

	for {
		l.mu.Lock()
		uin, nick, svc := l.cfgUIN, l.cfgNick, l.svc
		l.mu.Unlock()

		need := svc != nil && uin > 0 && (nick == "" || nick == "breeze-linux")
		if svc != nil && uin > 0 {
			pctx, cancel := context.WithTimeout(ctx, 25*time.Second)
			var got string
			var err error
			// One live read per process start seeds the real name; after that the
			// self-sent message echo keeps it fresh without hammering QQ.
			if l.nickForceOnce.CompareAndSwap(false, true) {
				got, err = svc.SelfNickForce(pctx, uin)
			} else {
				got, err = svc.SelfNick(pctx, uin)
			}
			cancel()
			if err == nil && got != "" {
				l.learnSelfNick(uin, got)
			}
		}

		wait := identityPollSlow
		if need {
			wait = identityPollFast
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}
