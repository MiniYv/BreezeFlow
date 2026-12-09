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
	raw, err := svc.RecentRaw(ctx, qq.ChatGroup, strconv.FormatInt(groupID, 10), count)
	if err != nil {
		return nil, err
	}
	var arr []json.RawMessage
	if err := json.Unmarshal(raw, &arr); err != nil {
		return nil, fmt.Errorf("qq link: history reply: %w", err)
	}
	msgs := collectMessages(arr, 0)
	out := make([]model.Event, 0, len(msgs))
	for _, m := range msgs {
		if m.ChatType != qq.ChatGroup {
			continue
		}
		ev, ok := l.msgEvent(m, svc, selfUIN)
		if !ok {
			continue
		}
		out = append(out, ev)
	}
	return out, nil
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
	raw, err := svc.RecentRaw(ctx, qq.ChatPrivate, peerUID, count)
	if err != nil {
		return nil, err
	}
	var arr []json.RawMessage
	if err := json.Unmarshal(raw, &arr); err != nil {
		return nil, fmt.Errorf("qq link: history reply: %w", err)
	}
	msgs := collectMessages(arr, 0)
	out := make([]model.Event, 0, len(msgs))
	for _, m := range msgs {
		if m.ChatType != qq.ChatPrivate {
			continue
		}
		ev, ok := l.msgEvent(m, svc, selfUIN)
		if !ok {
			continue
		}
		out = append(out, ev)
	}
	return out, nil
}
