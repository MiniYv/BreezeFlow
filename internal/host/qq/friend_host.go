package qq

// friend_host.go — friend management backed by the buddy service.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// friendOp runs one bridge call and folds any QQ result code into an error.
func (s *Service) friendOp(ctx context.Context, op string, args ...any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	var raw json.RawMessage
	if err := s.Call(op, args...).Do(ctx, &raw); err != nil {
		return err
	}
	return groupReplyError(op, raw)
}

// HandleFriendRequest answers one pending friend request. The flag carries the
// requester uid and the request time, separated by '|'.
func (s *Service) HandleFriendRequest(ctx context.Context, flag string, approve bool, remark string) error {
	uid, reqTime, ok := parseFriendFlag(flag)
	if !ok {
		return fmt.Errorf("bad friend request flag: %q", flag)
	}
	if err := s.friendOp(ctx, "friendApply", uid, reqTime, approve); err != nil {
		return err
	}
	if approve && strings.TrimSpace(remark) != "" {
		if err := s.friendOp(ctx, "friendRemark", uid, remark); err != nil {
			return err
		}
	}
	return nil
}

// DeleteFriend removes a friend. uid wins over userID when both are given.
func (s *Service) DeleteFriend(ctx context.Context, userID int64, uid string) error {
	uid = strings.TrimSpace(uid)
	if uid == "" {
		if userID <= 0 {
			return fmt.Errorf("delete friend: no target")
		}
		var err error
		if uid, err = s.uidForUin(userID); err != nil {
			return fmt.Errorf("delete friend %d: %w", userID, err)
		}
	}
	if err := s.friendOp(ctx, "friendDelete", uid); err != nil {
		return err
	}
	hostProfileCache.Delete(uid)
	return nil
}

// SetFriendRemark changes a friend's display remark.
func (s *Service) SetFriendRemark(ctx context.Context, userID int64, remark string) error {
	if userID <= 0 {
		return fmt.Errorf("set friend remark: bad uin %d", userID)
	}
	uid, err := s.uidForUin(userID)
	if err != nil {
		return fmt.Errorf("set friend remark %d: %w", userID, err)
	}
	if err := s.friendOp(ctx, "friendRemark", uid, remark); err != nil {
		return err
	}
	// Keep the profile memo in sync: only the remark changed; keep the cached
	// nickname so the next friend-list read stays warm.
	if e, ok := hostProfileGet(uid); ok {
		e.Remark = remark
		hostProfileSet(uid, e)
	}
	return nil
}

// FriendsWithCategory returns friends grouped by their buddy category, shaped
// for the OneBot action.
func (s *Service) FriendsWithCategory(ctx context.Context) ([]map[string]any, error) {
	var reply struct {
		Result     int    `json:"result"`
		ErrMsg     string `json:"errMsg"`
		Categories []struct {
			ID   any      `json:"id"`
			Name string   `json:"name"`
			Uids []string `json:"uids"`
		} `json:"categories"`
	}
	if err := s.Call("friendsWithCategory", false).Do(ctx, &reply); err != nil {
		return nil, err
	}
	if reply.Result != 0 {
		return nil, fmt.Errorf("QQ rejected friendsWithCategory: result=%d %s", reply.Result, reply.ErrMsg)
	}
	var all []string
	for _, c := range reply.Categories {
		all = append(all, c.Uids...)
	}
	names := s.profileNames(ctx, all)
	out := make([]map[string]any, 0, len(reply.Categories))
	for _, c := range reply.Categories {
		friends := make([]map[string]any, 0, len(c.Uids))
		for _, uid := range c.Uids {
			entry := map[string]any{"user_id": int64(0), "nickname": "", "remark": ""}
			if uin, err := s.ResolveUin(uid); err == nil {
				entry["user_id"] = parseNumericID(uin)
			}
			if p, ok := names[uid]; ok {
				entry["nickname"] = p.Nick
				entry["remark"] = p.Remark
			}
			friends = append(friends, entry)
		}
		out = append(out, map[string]any{
			"category_id":   categoryID(c.ID),
			"category_name": c.Name,
			"friends":       friends,
		})
	}
	return out, nil
}

// categoryID reads a buddy category id that may arrive as a number or a string.
func categoryID(v any) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case string:
		return parseNumericID(n)
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return i
		}
	}
	return 0
}

// parseFriendFlag splits a friend-request flag into uid and request time.
func parseFriendFlag(flag string) (uid, reqTime string, ok bool) {
	parts := strings.Split(flag, "|")
	if len(parts) != 2 {
		return "", "", false
	}
	uid = strings.TrimSpace(parts[0])
	reqTime = strings.TrimSpace(parts[1])
	return uid, reqTime, uid != "" && reqTime != ""
}
