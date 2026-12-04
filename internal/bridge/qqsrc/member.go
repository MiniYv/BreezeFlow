package qqsrc

// member.go turns group member records into model events.
//

import (
	"strconv"
	"strings"
	"time"

	"obrt/internal/model"
)

// memberKey identifies a member within a group.
type memberKey struct {
	group int64
	uin   int64
}

// memberSnap is the part of a member record that decides which event to emit.
type memberSnap struct {
	card string
	role int64
}

// MemberTracker compares successive member records.
type MemberTracker struct {
	seen map[memberKey]memberSnap
	// groups already baselined: the first record for a group lists every
	// existing member, and treating them as arrivals would report a bogus join
	// for accounts that joined years ago.
	baselined map[int64]bool
}

// NewMemberTracker creates an empty tracker.
func NewMemberTracker() *MemberTracker {
	return &MemberTracker{
		seen:      make(map[memberKey]memberSnap),
		baselined: make(map[int64]bool),
	}
}

// Consume reads one record and returns any events implied by it.
//
// A record that shows the same member twice produces nothing; that is the normal
// case, because QQ re-logs the whole member on every unrelated update.
func (t *MemberTracker) Consume(line string, selfUIN int64) []model.Event {
	i := strings.Index(line, "onMemberInfoChange: groupCode=")
	if i < 0 {
		return nil
	}
	rest := line[i+len("onMemberInfoChange: groupCode="):]
	brace := strings.IndexByte(rest, '[')
	if brace <= 0 {
		return nil
	}
	group, err := strconv.ParseInt(strings.TrimSpace(rest[:brace]), 10, 64)
	if err != nil || group <= 0 {
		return nil
	}

	var out []model.Event
	body := rest[brace:]
	for {
		ob := strings.IndexByte(body, '{')
		if ob < 0 {
			break
		}
		cb := strings.IndexByte(body[ob:], '}')
		if cb < 0 {
			break
		}
		rec := body[ob : ob+cb+1]
		body = body[ob+cb+1:]

		uin := jsonInt(rec, "uin")
		if uin <= 0 {
			continue
		}
		key := memberKey{group: group, uin: uin}
		snap := memberSnap{
			card: jsonStr(rec, "cardName"),
			role: jsonInt(rec, "role"),
		}
		deleted := strings.Contains(rec, "\"isDelete\":true")
		prev, known := t.seen[key]

		switch {
		case deleted && known:
			delete(t.seen, key)
			out = append(out, model.Event{
				Kind:    model.KindMemberLeave,
				Time:    time.Now(),
				SelfUIN: selfUIN,
				GroupID: group,
				UserID:  uin,
				SubType: "leave",
			})
		case !deleted && !known:
			t.seen[key] = snap
			// The first record for a group lists every existing member: reporting
			// them all as arrivals would fabricate joins for accounts that have
			// been in the group for years. Baseline silently and report nothing.
			if !t.baselined[group] {
				continue
			}
			// Member lists arrive paginated and refresh after any activity, so
			// a "new" key proves nothing — pages reorder and drop entries
			// constantly, which fabricated every fake join we have seen. Joins
			// are emitted from the 10145 gtip in the message stream instead;
			// the tracker only maintains the roster for leave detection.

		case !deleted && known:
			if prev.role != snap.role {
				t.seen[key] = snap
				out = append(out, model.Event{
					Kind:    model.KindGroupAdmin,
					Time:    time.Now(),
					SelfUIN: selfUIN,
					GroupID: group,
					UserID:  uin,
					Set:     snap.role > prev.role,
				})
			} else if prev.card != snap.card {
				t.seen[key] = snap
				out = append(out, model.Event{
					Kind:     model.KindCardChange,
					Time:     time.Now(),
					SelfUIN:  selfUIN,
					GroupID:  group,
					UserID:   uin,
					CardNew:  snap.card,
					CardOld:  prev.card,
				})
			}
		}
	}
	// Baseline completes only after the whole first sweep: marking earlier
	// would report later records in the same batch as arrivals.
	t.baselined[group] = true
	return out
}

// jsonInt reads an integer field written as either "k":"123" or "k":123.
func jsonInt(rec, k string) int64 {
	for _, pat := range []string{"\"" + k + "\":\"", "\"" + k + "\":"} {
		i := strings.Index(rec, pat)
		if i < 0 {
			continue
		}
		rest := rec[i+len(pat):]
		end := 0
		for end < len(rest) && (rest[end] == '-' || (rest[end] >= '0' && rest[end] <= '9')) {
			end++
		}
		if end == 0 {
			continue
		}
		v, err := strconv.ParseInt(rest[:end], 10, 64)
		if err == nil {
			return v
		}
	}
	return 0
}

// jsonStr reads a string field.
func jsonStr(rec, k string) string {
	i := strings.Index(rec, "\""+k+"\":\"")
	if i < 0 {
		return ""
	}
	rest := rec[i+len("\""+k+"\":\""):]
	end := strings.IndexByte(rest, '"')
	if end < 0 {
		return ""
	}
	return rest[:end]
}
