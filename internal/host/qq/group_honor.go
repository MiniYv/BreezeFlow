package qq

// group_honor.go — the get_group_honor_info source. Group honor leaderboards
// live behind qun.qq.com, reached with the login cookies the bridge reads.

import (
	"context"
	"fmt"
	"strconv"

	"obrt/internal/model"
)

// honorCategories maps one OneBot honor type onto the numeric web categories.
// strong_newbie has no endpoint left, so it answers an empty list.
var honorCategories = map[string][]int{
	"talkative":     {1},
	"performer":     {2},
	"legend":        {3},
	"emotion":       {6},
	"strong_newbie": {},
	"all":           {1, 2, 3, 6},
}

// GroupHonor reads one group's honor leaderboards and projects them into the
// OneBot shape. Categories the type does not name stay empty lists.
func (s *Service) GroupHonor(ctx context.Context, groupID int64, honorType string, selfUIN int64) (model.GroupHonorInfo, error) {
	info := model.GroupHonorInfo{
		GroupID:          groupID,
		TalkativeList:    []model.HonorItem{},
		PerformerList:    []model.HonorItem{},
		LegendList:       []model.HonorItem{},
		StrongNewbieList: []model.HonorItem{},
		EmotionList:      []model.HonorItem{},
	}
	cats, ok := honorCategories[honorType]
	if !ok {
		return info, fmt.Errorf("unknown honor type %q", honorType)
	}
	uin, err := s.honorUin(ctx, selfUIN)
	if err != nil {
		return info, err
	}
	if honorType == "all" {
		var reply struct {
			Categories map[string][]struct {
				Uin      int64  `json:"uin"`
				Name     string `json:"name"`
				Avatar   string `json:"avatar"`
				Desc     string `json:"desc"`
				DayCount int32  `json:"day_count"`
			} `json:"categories"`
		}
		if err := s.Call("groupHonorAll", strconv.FormatInt(groupID, 10), uin).Do(ctx, &reply); err != nil {
			return info, err
		}
		conv := func(key string) []model.HonorItem {
			rows := reply.Categories[key]
			out := make([]model.HonorItem, 0, len(rows))
			for _, e := range rows {
				out = append(out, model.HonorItem{UserID: e.Uin, Nickname: e.Name, Avatar: e.Avatar, Description: e.Desc, DayCount: e.DayCount})
			}
			return out
		}
		info.TalkativeList = conv("1")
		if len(info.TalkativeList) > 0 {
			first := info.TalkativeList[0]
			info.CurrentTalkative = &first
		}
		info.PerformerList = conv("2")
		info.LegendList = conv("3")
		info.EmotionList = conv("6")
		return info, nil
	}
	for _, cat := range cats {
		list, err := s.honorList(ctx, groupID, cat, uin)
		if err != nil {
			return info, fmt.Errorf("honor category %d: %w", cat, err)
		}
		switch cat {
		case 1:
			info.TalkativeList = list
			if len(list) > 0 {
				first := list[0]
				info.CurrentTalkative = &first
			}
		case 2:
			info.PerformerList = list
		case 3:
			info.LegendList = list
		case 6:
			info.EmotionList = list
		}
	}
	return info, nil
}

// honorUin resolves the account uin when the manager has not filled it yet.
func (s *Service) honorUin(ctx context.Context, selfUIN int64) (string, error) {
	if selfUIN > 0 {
		return strconv.FormatInt(selfUIN, 10), nil
	}
	var self struct {
		OK  bool   `json:"ok"`
		Uin string `json:"uin"`
	}
	if err := s.Call("getSelfUin").Do(ctx, &self); err != nil {
		return "", fmt.Errorf("resolve self uin: %w", err)
	}
	if self.Uin == "" || self.Uin == "0" {
		return "", fmt.Errorf("resolve self uin: empty uin")
	}
	return self.Uin, nil
}

// honorList fetches one numeric honor category and shapes it into items.
func (s *Service) honorList(ctx context.Context, groupID int64, category int, uin string) ([]model.HonorItem, error) {
	var reply struct {
		List []struct {
			Uin      int64  `json:"uin"`
			Name     string `json:"name"`
			Avatar   string `json:"avatar"`
			Desc     string `json:"desc"`
			DayCount int32  `json:"day_count"`
		} `json:"list"`
	}
	if err := s.Call("groupHonorList", strconv.FormatInt(groupID, 10), category, uin).Do(ctx, &reply); err != nil {
		return nil, err
	}
	out := make([]model.HonorItem, 0, len(reply.List))
	for _, e := range reply.List {
		out = append(out, model.HonorItem{
			UserID: e.Uin, Nickname: e.Name, Avatar: e.Avatar,
			Description: e.Desc, DayCount: e.DayCount,
		})
	}
	return out, nil
}
