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
// strong_newbie has no web endpoint, so it answers an empty list.
var honorCategories = map[string][]int{
	"talkative":     {1},
	"performer":     {2},
	"legend":        {3},
	"emotion":       {6},
	"strong_newbie": {},
	"all":           {1, 2, 3, 6},
}

// GroupHonor reads one group's honor leaderboards and projects them into the
// OneBot shape. Categories the type does not name stay empty.
func (s *Service) GroupHonor(ctx context.Context, groupID int64, honorType string, selfUIN int64) (model.GroupHonorInfo, error) {
	info := model.GroupHonorInfo{GroupID: groupID}
	cats, ok := honorCategories[honorType]
	if !ok {
		return info, fmt.Errorf("unknown honor type %q", honorType)
	}
	for _, cat := range cats {
		list, err := s.honorList(ctx, groupID, cat, selfUIN)
		if err != nil {
			return info, err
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

// honorList fetches one numeric honor category and shapes it into items.
func (s *Service) honorList(ctx context.Context, groupID int64, category int, selfUIN int64) ([]model.HonorItem, error) {
	var reply struct {
		List []struct {
			Uin    int64  `json:"uin"`
			Name   string `json:"name"`
			Avatar string `json:"avatar"`
			Desc   string `json:"desc"`
		} `json:"list"`
	}
	if err := s.Call("groupHonorList", strconv.FormatInt(groupID, 10), category, selfUIN).Do(ctx, &reply); err != nil {
		return nil, err
	}
	out := make([]model.HonorItem, 0, len(reply.List))
	for _, e := range reply.List {
		out = append(out, model.HonorItem{
			UserID: e.Uin, Nickname: e.Name, Avatar: e.Avatar, Description: e.Desc,
		})
	}
	return out, nil
}
