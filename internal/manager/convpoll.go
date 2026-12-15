package manager

// convpoll.go — polls known conversations for new messages.
//
// QQ's kernel listener delays the dispatch of messages for conversations that
// are not on screen, sometimes by minutes. The delay is invisible to the user
// but breaks the real-time feed. Polling the same conversations through the
// bridge (recentMsgs) returns their newest records immediately; message ids are
// deduplicated downstream, so records that also arrive through the listener
// produce exactly one event.

import (
	"context"
	"encoding/json"
	"time"

	"obrt/internal/bridge/qqsrc"
	"obrt/internal/host/qq"
)

// learnSelfNick forwards a self nickname seen on a message echo to the identity
// sink, which stores it. Safe to call on every echo; the sink drops repeats.
func (l *qqLink) learnSelfNick(uin int64, nick string) {
	if l.onIdentity == nil || nick == "" {
		return
	}
	l.mu.Lock()
	if l.cfgNick == nick && l.cfgUIN == uin {
		l.mu.Unlock()
		return
	}
	l.cfgNick = nick
	l.mu.Unlock()
	l.onIdentity(qqsrc.Identity{UIN: uin, Nickname: nick})
}

// learnConv records a conversation worth polling (chatType + peerUid).
func (l *qqLink) learnConv(chatType int, peerUID string) {
	if peerUID == "" {
		return
	}
	l.mu.Lock()
	if l.convs == nil {
		l.convs = map[qq.Peer]bool{}
	}
	// Clear-and-refill: once the set outgrows its cap, drop the whole sweep and
	// let the next event rebuild it. The poller only samples a dozen anyway, so
	// losing old conversations costs nothing.
	if len(l.convs) > convCap {
		l.convs = map[qq.Peer]bool{}
	}
	l.convs[qq.Peer{ChatType: chatType, PeerUID: peerUID}] = true
	l.mu.Unlock()
}

// pollConvs sweeps every known conversation for newer records. Runs in its
// own goroutine: each call waits on the bridge and must not block the event
// loop.
func (l *qqLink) pollConvs(ctx context.Context) {
	// Listener events are the primary source; this is only a disconnect/
	// delayed-dispatch fallback. Sweep at a slow beat and skip while events
	// are flowing (polling every 5s starved the serial goq bridge).
	tick := time.NewTicker(120 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if last := l.lastEvtUnix.Load(); last != 0 && time.Now().Unix()-last < 120 {
			continue
		}
		l.mu.Lock()
		convs := make([]qq.Peer, 0, len(l.convs))
		for p := range l.convs {
			convs = append(convs, p)
		}
		svc := l.svc
		emitFn := l.emit
		l.mu.Unlock()
		if svc == nil || emitFn == nil {
			continue
		}
		if len(convs) > 12 {
			convs = convs[:12]
		}
		for _, p := range convs {
			if ctx.Err() != nil {
				return
			}
			msgs, err := svc.MessagesSince(p, 3)
			if err != nil {
				continue
			}
			for _, m := range msgs {
				// The sweep only covers listener downtime gaps. Records older
				// than that window are history replaying after a restart —
				// firstSeenMsg would render each once and spam the feed with
				// October files, so stale rows are dropped here.
				if time.Since(time.Unix(m.MsgTime, 0)) > 10*time.Minute {
					continue
				}
				// Re-shape the structured message into the same raw JSON the
				// listener path feeds, so one projector handles both sources.
				raw, err := json.Marshal(m)
				if err != nil {
					continue
				}
				evs := l.project(qq.RawEvent{
					Name:    "onRecvMsg",
					Payload: []byte("[" + string(raw) + "]"),
				}, svc, l.cfgUIN)
				for _, ev := range evs {
					l.emit(ev)
				}
			}
		}
	}
}
