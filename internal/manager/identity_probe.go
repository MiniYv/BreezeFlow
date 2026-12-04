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

// identityPollFast is the unlogged-in retry pace; identityPollSlow is the idle
// pace once a real name is known (kept only to notice an account swap).
const (
	identityPollFast = 20 * time.Second
	identityPollSlow = 5 * time.Minute
)

// selfInfoReply mirrors bridge.js selfInfo. The first call can answer async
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
		if need {
			// One call per beat: the profile store is read through the same path
			// friends use, which never touches the native getters that abort.
			pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			got, err := svc.SelfNick(pctx, uin)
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
