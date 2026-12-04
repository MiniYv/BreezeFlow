package manager

// nickfill.go — resolves peer nicknames that QQ's own-send echo omits.
//
// A self-sent private record carries the local profile nick, never the peer's,
// and the friend list answers at most 200 entries per call, so accounts outside
// that window have no name at all. The fix is a slow background resolver: every
// private line queues its peer, a worker batches the uids and asks the profile
// service, and the result lands in the same cache the feed reads.

import (
	"context"
	"strconv"
	"time"

	"obrt/internal/host/qq"
)

// queuePeerNick schedules a nickname lookup, skipping uids already known.
func (l *qqLink) queuePeerNick(uin int64) {
	if uin <= 0 {
		return
	}
	key := strconv.FormatInt(uin, 10)
	if _, done := l.nickAsked.Load(key); done {
		return
	}
	if l.friendNick(key) != "" {
		return
	}
	l.nickAsked.Store(key, true)
	select {
	case l.nickQueue <- uin:
	default:
		// Queue full: the next line for that peer retries.
		l.nickAsked.Delete(key)
	}
}

// runNickFill drains the queue and resolves names in small batches.
func (l *qqLink) runNickFill(ctx context.Context) {
	beat := time.NewTicker(3 * time.Second)
	defer beat.Stop()
	pending := make([]int64, 0, 32)
	for {
		select {
		case <-ctx.Done():
			return
		case uin := <-l.nickQueue:
			pending = append(pending, uin)
			if len(pending) < 16 {
				continue
			}
		case <-beat.C:
			if len(pending) == 0 {
				continue
			}
		}

		l.mu.Lock()
		svc := l.svc
		l.mu.Unlock()
		if svc == nil {
			pending = pending[:0]
			continue
		}
		batch := pending
		pending = make([]int64, 0, 32)
		for _, uin := range batch {
			uid := svc.UIDCached(uin)
			if uid == "" {
				// No uid yet: the pair arrives with a later record.
				l.nickAsked.Delete(strconv.FormatInt(uin, 10))
				continue
			}
			callCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			nick, err := svc.PeerNick(callCtx, uid)
			cancel()
			if err != nil || nick == "" {
				l.nickAsked.Delete(strconv.FormatInt(uin, 10))
				continue
			}
			l.learnFriendNick(strconv.FormatInt(uin, 10), nick)
		}
	}
}
// peerNickSync resolves a nickname synchronously (profile service, 3s cap),
// caching the result so the feed shows real names on the first event.
func (l *qqLink) peerNickSync(svc *qq.Service, uid, uin string) string {
	if svc == nil || uid == "" {
		return ""
	}
	if n := l.friendNick(uin); n != "" {
		return n
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	nick, err := svc.PeerNick(ctx, uid)
	if err != nil || nick == "" {
		return ""
	}
	l.learnFriendNick(uin, nick)
	return nick
}