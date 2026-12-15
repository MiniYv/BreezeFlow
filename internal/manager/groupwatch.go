package manager

// groupwatch.go -- derives group events from state changes instead of gray tips.
//
// QQ does not push a tip to this account when its own admin/owner acts, and some
// tips arrive with empty payloads. Polling the group's name, member roles and
// mute times and diffing them produces the same notices from observed state, so
// events do not depend on whether the client chose to announce a change.

import (
	"context"
	"strconv"
	"time"

	"obrt/internal/host/qq"
	"obrt/internal/model"
)

// groupSnap is the state one poll cycle remembers for a group.
type groupSnap struct {
	name  string
	roles map[int64]int32
	shut  map[int64]int64
	names map[int64]string
	cards map[int64]string
}

// watchGroup adds a group to the poll set; cheap and idempotent.
func (l *qqLink) watchGroup(groupID int64) {
	if groupID <= 0 {
		return
	}
	l.mu.Lock()
	if l.groupWatch == nil {
		l.groupWatch = map[int64]bool{}
	}
	l.groupWatch[groupID] = true
	l.mu.Unlock()
}

// pollGroup refreshes one group and emits the differences since the last cycle.
func (l *qqLink) pollGroup(ctx context.Context, groupID int64, liveName string, emit func(model.Event)) {
	svc := l.service()
	if svc == nil || emit == nil {
		return
	}
	pctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	members, err := svc.GroupMembers(pctx, groupID, true)
	if err != nil || len(members) == 0 {
		return
	}
	name := liveName
	if name == "" {
		name = l.groupName(groupID)
	}
	cur := &groupSnap{name: name, roles: map[int64]int32{}, shut: map[int64]int64{}, names: map[int64]string{}, cards: map[int64]string{}}
	for _, m := range members {
		uin, _ := strconv.ParseInt(m.Uin, 10, 64)
		if uin == 0 {
			continue
		}
		cur.roles[uin] = m.Role
		cur.shut[uin] = m.ShutUp
		if n := firstNonEmpty(m.Nick, m.CardName); n != "" {
			cur.names[uin] = n
		}
		cur.cards[uin] = m.CardName
	}
	if cur.name == "" {
		cur.name = l.groupName(groupID)
	}

	l.mu.Lock()
	prev := l.groupSnaps[groupID]
	if l.groupSnaps == nil {
		l.groupSnaps = map[int64]*groupSnap{}
	}
	l.groupSnaps[groupID] = cur
	l.mu.Unlock()

	// The first snapshot only seeds the baseline; a diff needs a prior state.
	if prev == nil {
		return
	}
	now := time.Now()
	base := model.Event{GroupID: groupID, GroupName: cur.name, Time: now, SelfUIN: l.cfgUIN}
	emitEv := func(ev model.Event) {
		ev.SelfUIN = l.cfgUIN
		emit(ev)
	}

	if cur.name != "" && prev.name != "" && cur.name != prev.name {
		ev := base
		ev.Kind = model.KindGroupNameChange
		ev.NewName = cur.name
		ev.Text = prev.name
		ev.GroupName = ""
		emitEv(ev)
	}
	for uin, role := range cur.roles {
		old, seen := prev.roles[uin]
		if !seen {
			ev := base
			ev.Kind = model.KindMemberJoin
			ev.SubType = "approve"
			ev.UserID = uin
			ev.Nick = cur.names[uin]
			emitEv(ev)
			continue
		}
		if old != role {
			ev := base
			ev.Kind = model.KindGroupAdmin
			ev.UserID = uin
			ev.Nick = cur.names[uin]
			ev.Set = role >= 3
			ev.SubType = "unset"
			if ev.Set {
				ev.SubType = "set"
			}
			emitEv(ev)
		}
	}
	for uin, card := range cur.cards {
		oldCard, seen := prev.cards[uin]
		if !seen || oldCard == card {
			continue
		}
		ev := base
		ev.Kind = model.KindCardChange
		ev.UserID = uin
		ev.Nick = cur.names[uin]
		ev.CardOld = oldCard
		ev.CardNew = card
		emitEv(ev)
	}
	for uin := range prev.roles {
		if _, ok := cur.roles[uin]; !ok {
			ev := base
			ev.Kind = model.KindMemberLeave
			ev.SubType = "leave"
			ev.UserID = uin
			if nm, ok := prev.names[uin]; ok {
				ev.Nick = nm
			}
			emitEv(ev)
		}
	}
	for uin, until := range cur.shut {
		old := prev.shut[uin]
		switch {
		case until > 0 && old == 0:
			ev := base
			ev.Kind = model.KindGroupMute
			ev.UserID = uin
			ev.Nick = cur.names[uin]
			ev.Duration = until - now.Unix()
			if ev.Duration < 0 {
				ev.Duration = 0
			}
			emitEv(ev)
		case until == 0 && old > 0:
			ev := base
			ev.Kind = model.KindGroupMute
			ev.UserID = uin
			if nm, ok := prev.names[uin]; ok {
				ev.Nick = nm
			}
			ev.Duration = 0
			emitEv(ev)
		}
	}
}

// watchGroups runs the poll loop for every watched group on a slow beat.
func (l *qqLink) watchGroups(ctx context.Context, emit func(model.Event)) {
	// Slow fallback only: 15s polling of GroupMembers+Grous(true) starved the
	// serial bridge. Listener gray tips cover normal changes; keep a 120s
	// compensation sweep for self-admin actions QQ does not announce.
	t := time.NewTicker(120 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if last := l.lastEvtUnix.Load(); last != 0 && time.Now().Unix()-last < 120 {
			continue
		}
		l.mu.Lock()
		ids := make([]int64, 0, len(l.groupWatch))
		for id := range l.groupWatch {
			ids = append(ids, id)
			if len(ids) >= 2 {
				break
			}
		}
		svc := l.svc
		l.mu.Unlock()
		if len(ids) == 0 {
			continue
		}
		// Names come from the list every cycle: the cached title only changes
		// when a message happens to carry it, which is never for a rename.
		names := map[int64]string{}
		if svc != nil {
			gctx, gcancel := context.WithTimeout(ctx, 20*time.Second)
			if groups, err := svc.Groups(gctx, true); err == nil {
				for _, g := range groups {
					names[g.Code] = g.Name
					// The full list is also the group-title source: cache every
					// name so identity fill on a code-only event hits it.
					if g.Name != "" {
						l.learnGroupName(g.Code, g.Name)
					}
				}
			}
			gcancel()
		}
		for _, id := range ids {
			l.pollGroup(ctx, id, names[id], emit)
		}
	}
}

// service returns the attached service under the lock.
func (l *qqLink) service() *qq.Service {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.svc
}
