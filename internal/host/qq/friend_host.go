package qq

// friend_host.go — friend management backed by the buddy service.

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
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
	return s.DeleteFriendBlock(ctx, userID, uid, false)
}

// DeleteFriendBlock removes a friend and optionally blocks them.
func (s *Service) DeleteFriendBlock(ctx context.Context, userID int64, uid string, block bool) error {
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
	if err := s.friendOp(ctx, "friendDelete", uid, block); err != nil {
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
	return s.FriendsWithCategoryProfile(ctx, false)
}

// FriendsWithCategoryProfile is the profile-aware variant of FriendsWithCategory.
func (s *Service) FriendsWithCategoryProfile(ctx context.Context, withProfile bool) ([]map[string]any, error) {
	var reply struct {
		Result     int    `json:"result"`
		ErrMsg     string `json:"errMsg"`
		Categories []struct {
			ID    any      `json:"id"`
			Name  string   `json:"name"`
			Count int      `json:"count"`
			Uids  []string `json:"uids"`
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
	source := 0
	if withProfile {
		source = 1
	}
	details := s.profileDetailsMap(ctx, all, source, withProfile)
	var needNames []string
	for _, uid := range all {
		if p, ok := details[uid]; !ok || p.Nick == "" {
			needNames = append(needNames, uid)
		}
	}
	names := s.profileNames(ctx, needNames)
	uinOf := make(map[string]int64, len(all))
	uins := make([]string, 0, len(all))
	for _, uid := range all {
		if v, err := s.ResolveUin(uid); err == nil {
			if uin := parseNumericID(v); uin > 0 {
				uinOf[uid] = uin
				uins = append(uins, strconv.FormatInt(uin, 10))
			}
		}
	}
	loginDays := s.loginDaysMap(ctx, uins)
	out := make([]map[string]any, 0, len(reply.Categories))
	for _, c := range reply.Categories {
		id := categoryID(c.ID)
		friends := make([]map[string]any, 0, len(c.Uids))
		for _, uid := range c.Uids {
			p := details[uid]
			if n, ok := names[uid]; ok {
				if p.Nick == "" {
					p.Nick = n.Nick
				}
				if p.Remark == "" {
					p.Remark = n.Remark
				}
				if p.LongNick == "" {
					p.LongNick = n.LongNick
				}
				if p.Sex == 0 {
					p.Sex = n.Sex
				}
				if p.Age == 0 {
					p.Age = n.Age
				}
				if p.BirthdayYear == 0 && p.BirthdayMonth == 0 && p.BirthdayDay == 0 {
					p.BirthdayYear, p.BirthdayMonth, p.BirthdayDay = n.BirthdayYear, n.BirthdayMonth, n.BirthdayDay
				}
				if p.Qid == "" {
					p.Qid = n.Qid
				}
				if p.CategoryID == 0 {
					p.CategoryID = n.CategoryID
				}
			}
			uin := uinOf[uid]
			if uin > 0 {
				if days, ok := loginDays[strconv.FormatInt(uin, 10)]; ok {
					p.LoginDays = days
				}
			}
			friends = append(friends, friendCategoryMap(uin, p, id, c.Name))
		}
		count := c.Count
		if count == 0 {
			count = len(c.Uids)
		}
		out = append(out, map[string]any{
			"category_id":     id,
			"category_name":   c.Name,
			"friends":         friends,
			"categoryId":      id,
			"categoryName":    c.Name,
			"categoryMbCount": count,
			"buddyList":       friends,
		})
	}
	return out, nil
}

// friendCategoryMap projects one friend into the OneBot shape with profile fields.
func friendCategoryMap(uin int64, p profileEntry, categoryID int64, categoryName string) map[string]any {
	icons := p.PrivilegeIcons
	if icons == nil {
		icons = map[string]any{"jump_url": "", "open": []map[string]any{}, "closed": []map[string]any{}}
	}
	catID := p.CategoryID
	if catID == 0 {
		catID = categoryID
	}
	return map[string]any{
		"user_id":         uin,
		"nickname":        p.Nick,
		"remark":          p.Remark,
		"category_id":     catID,
		"categoryId":      catID,
		"categroyName":    categoryName,
		"long_nick":       p.LongNick,
		"sex":             sexName(strconv.Itoa(int(p.Sex))),
		"age":             p.Age,
		"level":           p.Level,
		"birthday_year":   p.BirthdayYear,
		"birthday_month":  p.BirthdayMonth,
		"birthday_day":    p.BirthdayDay,
		"country":         p.Country,
		"province":        p.Province,
		"city":            p.City,
		"is_qq_vip":       p.IsQQVip,
		"is_vip":          p.IsVip,
		"is_years_vip":    p.IsYearsVip,
		"vip_level":       p.VipLevel,
		"privilege_icons": icons,
		"qid":             p.Qid,
		"login_days":      p.LoginDays,
	}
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
