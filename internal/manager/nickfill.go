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
	"obrt/internal/model"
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
	// Nickname lookup calls coreInfo on the serial bridge. Keep it slow and
	// bounded so resident polling never starves interactive actions.
	beat := time.NewTicker(20 * time.Second)
	defer beat.Stop()
	pending := make([]int64, 0, 32)
	for {
		select {
		case <-ctx.Done():
			return
		case uin := <-l.nickQueue:
			pending = append(pending, uin)
			if len(pending) < 32 {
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
		// Process at most 8 names per cycle; leave the rest queued for later.
		batch := pending
		if len(batch) > 8 {
			batch = append([]int64(nil), pending[:8]...)
			pending = pending[8:]
		} else {
			pending = make([]int64, 0, 32)
		}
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
				// Keep nickAsked so a stranger is looked up once, not re-queued.
				continue
			}
			l.learnFriendNick(strconv.FormatInt(uin, 10), nick)
		}
	}
}

// resolvePeerNick is the fallback behind peerNickFor on a cache miss: the uid
// route first (friends and group members), then the by-uin stranger route for a
// deleted friend the friend list no longer reports. A hit fills friendNicks so
// the next render is instant.
func (l *qqLink) resolvePeerNick(svc *qq.Service, uin string, peerID int64) string {
	if nick := l.nickForUin(svc, uin); nick != "" {
		return nick
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	p, err := svc.StrangerProfile(ctx, peerID)
	if err != nil || p.Nick == "" {
		return ""
	}
	l.learnFriendNick(uin, p.Nick)
	return p.Nick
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

// fillEventIdentity is the single identity-completion point every event passes
// through. It only reads and writes the caches synchronously, so the event loop
// never blocks and no service is hammered. A name a record carries is learned;
// a missing name is read back from the cache. Background fills stay with the
// existing rate-limited workers (runNickFill for private self-sent peers, and
// watchGroups' full group-list sweep for group titles).
func (l *qqLink) fillEventIdentity(ev *model.Event, svc *qq.Service) {
	if ev == nil {
		return
	}
	// Group title: learn what a record carries, else read the cache. A miss is
	// left empty here; watchGroups sweeps the full group list and fills it.
	if ev.GroupID > 0 {
		if ev.GroupName != "" {
			l.learnGroupName(ev.GroupID, ev.GroupName)
		} else {
			ev.GroupName = l.groupName(ev.GroupID)
		}
	}
	// Primary name maps UserID in almost every event (sender, joiner, mute
	// target); OperatorID is the fallback for operator-only events like a group
	// rename where UserID is zero, then the private peer.
	nameID := ev.UserID
	if nameID == 0 {
		nameID = ev.OperatorID
	}
	if nameID == 0 {
		nameID = ev.PeerID
	}
	if ev.Nick != "" {
		if nameID > 0 {
			l.learnFriendNick(strconv.FormatInt(nameID, 10), ev.Nick)
		}
	} else if nameID > 0 {
		ev.Nick = l.nickForUin(svc, strconv.FormatInt(nameID, 10))
	}
	// Target name maps TargetID (poke target, inviter) and falls back to
	// OperatorID (the actor whose name opWho renders as TargetNick).
	targetID := ev.TargetID
	if targetID == 0 {
		targetID = ev.OperatorID
	}
	if targetID > 0 {
		if ev.TargetNick != "" {
			l.learnFriendNick(strconv.FormatInt(targetID, 10), ev.TargetNick)
		} else {
			ev.TargetNick = l.nickForUin(svc, strconv.FormatInt(targetID, 10))
		}
	}
	// Private self-sent echoes carry no peer name: the rate-limited worker fills
	// it later, same as before.
	if ev.GroupID == 0 && ev.IsSelfSent() && ev.PeerID > 0 {
		ev.Nick = l.nickForUin(svc, strconv.FormatInt(ev.PeerID, 10))
	}
}
