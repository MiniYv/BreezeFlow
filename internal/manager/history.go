package manager

// history.go -- reading a conversation's recent messages on demand.
//
// Live events only carry what passed the listener. A consumer that wants to page
// back through a group asks for history instead, and the answer must look exactly
// like a live message: same element projection (so an @ stays an at segment),
// same message id scheme (so get_msg on one of them works).

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"

	"obrt/internal/host/qq"
	"obrt/internal/model"
)

// historyMaxPages bounds one request so a consumer cannot ask for an unbounded
// read; the command timeout in the engine is the other half of that guard.
const historyMaxPages = 200

// History reads the newest messages of a group and projects them the same way a
// live event is projected. The caller stores them, which is what makes a later
// get_msg for one of those ids answer with the real body.
func (l *qqLink) History(ctx context.Context, groupID int64, count int) ([]model.Event, error) {
	l.mu.Lock()
	svc := l.svc
	selfUIN := l.selfUIN
	l.mu.Unlock()
	if svc == nil {
		return nil, fmt.Errorf("qq link: pipe not attached")
	}
	if count <= 0 {
		count = 20
	}
	if count > historyMaxPages {
		count = historyMaxPages
	}
	// A group's peer uid is its group number on this platform, which is also how
	// the live path addresses a group.
	return l.recentEvents(ctx, svc, qq.ChatGroup, strconv.FormatInt(groupID, 10), selfUIN, count)
}

// HistoryPrivate addresses the native conversation by UID.
func (l *qqLink) HistoryPrivate(ctx context.Context, userID int64, count int) ([]model.Event, error) {
	l.mu.Lock()
	svc := l.svc
	selfUIN := l.selfUIN
	l.mu.Unlock()
	if svc == nil {
		return nil, fmt.Errorf("qq link: pipe not attached")
	}
	if count <= 0 {
		count = 20
	}
	if count > historyMaxPages {
		count = historyMaxPages
	}
	peerUID, err := svc.ResolveUID(strconv.FormatInt(userID, 10))
	if err != nil {
		return nil, fmt.Errorf("resolve private history peer: %w", err)
	}
	return l.recentEvents(ctx, svc, qq.ChatPrivate, peerUID, selfUIN, count)
}

// HistoryAt reads a group page anchored at a sequence; reverse selects older
// messages, otherwise newer ones. The page is returned in ascending time order.
func (l *qqLink) HistoryAt(ctx context.Context, groupID int64, count int, anchorSeq int64, reverse bool) ([]model.Event, error) {
	l.mu.Lock()
	svc := l.svc
	selfUIN := l.selfUIN
	l.mu.Unlock()
	if svc == nil {
		return nil, fmt.Errorf("qq link: pipe not attached")
	}
	count = clampHistoryCount(count)
	if anchorSeq <= 0 {
		return l.recentEvents(ctx, svc, qq.ChatGroup, strconv.FormatInt(groupID, 10), selfUIN, count)
	}
	return l.anchoredEvents(ctx, svc, qq.ChatGroup, strconv.FormatInt(groupID, 10), selfUIN, count, anchorSeq, reverse)
}

// HistoryPrivateAt reads a private page anchored at a sequence.
func (l *qqLink) HistoryPrivateAt(ctx context.Context, userID int64, count int, anchorSeq int64, reverse bool) ([]model.Event, error) {
	l.mu.Lock()
	svc := l.svc
	selfUIN := l.selfUIN
	l.mu.Unlock()
	if svc == nil {
		return nil, fmt.Errorf("qq link: pipe not attached")
	}
	count = clampHistoryCount(count)
	peerUID, err := svc.ResolveUID(strconv.FormatInt(userID, 10))
	if err != nil {
		return nil, fmt.Errorf("resolve private history peer: %w", err)
	}
	if anchorSeq <= 0 {
		return l.recentEvents(ctx, svc, qq.ChatPrivate, peerUID, selfUIN, count)
	}
	return l.anchoredEvents(ctx, svc, qq.ChatPrivate, peerUID, selfUIN, count, anchorSeq, reverse)
}

func clampHistoryCount(count int) int {
	if count <= 0 {
		count = 20
	}
	if count > historyMaxPages {
		count = historyMaxPages
	}
	return count
}

// anchoredEvents fetches messages around anchorSeq, filters by direction, and
// falls back to the recent window when the native seq read is unavailable.
func (l *qqLink) anchoredEvents(ctx context.Context, svc *qq.Service, chatType int, peerUID string, selfUIN int64, count int, anchorSeq int64, reverse bool) ([]model.Event, error) {
	limit := count * historyOverfetch
	if limit > historyMaxPages {
		limit = historyMaxPages
	}
	if limit < count {
		limit = count
	}
	seq := strconv.FormatInt(anchorSeq, 10)
	var lastErr error
	// The native desc flag decides which side of the anchor is fetched; retry
	// the opposite side once in case the runtime build interprets it inverted.
	for i, desc := range []bool{reverse, !reverse} {
		raw, err := svc.RawMsgsFromSeq(ctx, chatType, peerUID, seq, limit, desc)
		if err != nil {
			if i == 0 {
				lastErr = err
			}
			continue
		}
		var rows []json.RawMessage
		if err := json.Unmarshal(raw, &rows); err != nil {
			if i == 0 {
				lastErr = fmt.Errorf("qq link: history reply: %w", err)
			}
			continue
		}
		page := pickAnchored(l.sortHistoryEvents(l.historyEvents(rows, chatType, svc, selfUIN)), count, anchorSeq, reverse)
		if len(page) > 0 {
			return page, nil
		}
	}
	recent, err := l.recentEvents(ctx, svc, chatType, peerUID, selfUIN, historyMaxPages)
	if err != nil {
		if lastErr != nil {
			return nil, lastErr
		}
		return nil, err
	}
	return pickAnchored(l.sortHistoryEvents(recent), count, anchorSeq, reverse), nil
}

func (l *qqLink) sortHistoryEvents(events []model.Event) []model.Event {
	out := dedupeHistory(events)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Seq != out[j].Seq && out[i].Seq != 0 && out[j].Seq != 0 {
			return out[i].Seq < out[j].Seq
		}
		return out[i].Time.Before(out[j].Time)
	})
	return out
}

// pickAnchored keeps seqs on the requested side of the anchor and trims to the
// count closest to the anchor.
func pickAnchored(events []model.Event, count int, anchorSeq int64, reverse bool) []model.Event {
	kept := make([]model.Event, 0, len(events))
	for _, ev := range events {
		if ev.Seq <= 0 {
			continue
		}
		if reverse {
			if ev.Seq > anchorSeq {
				continue
			}
		} else if ev.Seq < anchorSeq {
			continue
		}
		kept = append(kept, ev)
	}
	if reverse {
		if len(kept) > count {
			kept = kept[len(kept)-count:]
		}
	} else if len(kept) > count {
		kept = kept[:count]
	}
	return kept
}

// historyOverfetch is how many raw DB rows to read per requested message. The
// local DB stores gray tips and null records alongside real messages, and the
// native read type-filters some of them away, so a 1:1 read returns a short
// page. Over-reading and trimming to the newest `count` real messages covers it.
const historyOverfetch = 4

// recentEvents reads a widened window and keeps the newest count real messages.
func (l *qqLink) recentEvents(ctx context.Context, svc *qq.Service, chatType int, peerUID string, selfUIN int64, count int) ([]model.Event, error) {
	limit := count * historyOverfetch
	if limit > historyMaxPages {
		limit = historyMaxPages
	}
	if limit < count {
		limit = count
	}
	raw, err := svc.RecentRaw(ctx, chatType, peerUID, limit)
	if err != nil {
		return nil, err
	}
	var rows []json.RawMessage
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, fmt.Errorf("qq link: history reply: %w", err)
	}
	events := l.historyEvents(rows, chatType, svc, selfUIN)
	// SQLite row order is not guaranteed; sort by sequence and time ascending.
	sort.SliceStable(events, func(i, j int) bool {
		if events[i].Seq != events[j].Seq && events[i].Seq != 0 && events[j].Seq != 0 {
			return events[i].Seq < events[j].Seq
		}
		return events[i].Time.Before(events[j].Time)
	})
	events = dedupeHistory(events)
	if len(events) > count {
		events = events[len(events)-count:]
	}
	for i, j := 0, len(events)-1; i < j; i, j = i+1, j-1 {
		events[i], events[j] = events[j], events[i]
	}
	return events, nil
}

// historyEvents keeps only real messages of the conversation. Gray tips (a
// rename notice, a recall, a join) are events for the live feed, never
// message-history entries. Seq-level dedupe happens after sorting.
func (l *qqLink) historyEvents(rows []json.RawMessage, chatType int, svc *qq.Service, selfUIN int64) []model.Event {
	msgs := collectMessages(rows, 0)
	out := make([]model.Event, 0, len(msgs))
	for _, m := range msgs {
		if m.ChatType != chatType {
			continue
		}
		ev, ok := l.msgEvent(m, svc, selfUIN)
		if !ok || !isHistoryMessage(ev.Kind, chatType) {
			continue
		}
		out = append(out, ev)
	}
	return out
}

// dedupeHistory drops rows repeating the same conversation seq: QQ may store
// two rows with different server ids but the same OneBot message id. The newest
// row wins; server id is the fallback key when no seq is present.
func dedupeHistory(events []model.Event) []model.Event {
	dedup := events[:0]
	seen := make(map[string]int, len(events))
	for _, ev := range events {
		key := "seq:" + strconv.FormatInt(ev.Seq, 10)
		if ev.Seq == 0 {
			key = "msg:" + ev.ServerMsgID
		}
		if ev.Seq != 0 || ev.ServerMsgID != "" {
			if idx, ok := seen[key]; ok {
				if ev.Time.After(dedup[idx].Time) {
					dedup[idx] = ev
				}
				continue
			}
			seen[key] = len(dedup)
		}
		dedup = append(dedup, ev)
	}
	return dedup
}

func isHistoryMessage(kind model.Kind, chatType int) bool {
	if chatType == qq.ChatGroup {
		return kind == model.KindGroupMessage
	}
	return kind == model.KindFriendMessage || kind == model.KindTempMessage
}
