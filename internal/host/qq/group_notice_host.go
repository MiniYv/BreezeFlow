package qq

// group_notice_host.go — the group notice and mute-list sources. The bulletin
// calls live on NodeIKernelGroupService; the mute list is derived from the
// member list's shutUpTime (an absolute mute deadline in seconds).

import (
	"context"
	"fmt"
	"strconv"
	"time"
)

// GroupShutList returns the members still muted at this instant, each shaped to
// the OneBot field names. A member is muted while shutUpTime is past now.
func (s *Service) GroupShutList(ctx context.Context, groupID int64) ([]map[string]any, error) {
	// Force refresh: the member cache keeps the pre-mute shutUpTime otherwise.
	members, err := s.GroupMembers(ctx, groupID, true)
	if err != nil {
		return nil, err
	}
	return shapeShutList(members, time.Now().Unix()), nil
}

// shapeShutList keeps the members whose mute deadline is still in the future.
func shapeShutList(members []GroupMember, nowSec int64) []map[string]any {
	out := []map[string]any{}
	for _, m := range members {
		if m.ShutUp <= 0 || m.ShutUp <= nowSec {
			continue
		}
		uin := parseNumericID(m.Uin)
		if uin == 0 {
			continue
		}
		nick := m.Nick
		if nick == "" {
			nick = m.CardName
		}
		out = append(out, map[string]any{
			"user_id":      uin,
			"nickname":     nick,
			"shut_up_time": m.ShutUp,
		})
	}
	return out
}

// bulletinFeed is one raw notice the group service reports.
type bulletinFeed struct {
	Uin         string      `json:"uin"`
	PublishTime string      `json:"publishTime"`
	Msg         bulletinMsg `json:"msg"`
}

// bulletinMsg is the text and images of one notice.
type bulletinMsg struct {
	Text string        `json:"text"`
	Pics []bulletinPic `json:"pics"`
}

// bulletinPic is one image inside a notice; dimensions may arrive as numbers.
type bulletinPic struct {
	ID     string `json:"id"`
	Width  any    `json:"width"`
	Height any    `json:"height"`
}

// GroupNotice reads a group's notices and shapes them for the OneBot layer.
func (s *Service) GroupNotice(ctx context.Context, groupID int64) ([]map[string]any, error) {
	var reply struct {
		Feeds []bulletinFeed `json:"feeds"`
		Err   string         `json:"err"`
	}
	if err := s.Call("groupBulletinList", strconv.FormatInt(groupID, 10)).Do(ctx, &reply); err != nil {
		return nil, err
	}
	if reply.Err != "" && len(reply.Feeds) == 0 {
		return nil, fmt.Errorf("group notice: %s", reply.Err)
	}
	return shapeNotices(reply.Feeds), nil
}

// shapeNotices projects raw feeds into {sender_id, publish_time, message}.
func shapeNotices(feeds []bulletinFeed) []map[string]any {
	out := []map[string]any{}
	for _, f := range feeds {
		images := []map[string]any{}
		for _, p := range f.Msg.Pics {
			images = append(images, map[string]any{
				"id":     p.ID,
				"width":  formatDim(p.Width),
				"height": formatDim(p.Height),
			})
		}
		out = append(out, map[string]any{
			"sender_id":    parseNumericID(f.Uin),
			"publish_time": parseNumericID(f.PublishTime),
			"message": map[string]any{
				"text":   f.Msg.Text,
				"images": images,
			},
		})
	}
	return out
}

// formatDim renders a picture dimension that may be a string or a number.
func formatDim(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case float64:
		return strconv.FormatInt(int64(t), 10)
	case int64:
		return strconv.FormatInt(t, 10)
	case int:
		return strconv.Itoa(t)
	default:
		return ""
	}
}

// SendGroupNotice publishes one notice, uploading its image first when given.
func (s *Service) SendGroupNotice(ctx context.Context, groupID int64, content, image string) error {
	var reply struct {
		Result int    `json:"result"`
		ErrMsg string `json:"errMsg"`
	}
	if err := s.Call("publishGroupBulletin", strconv.FormatInt(groupID, 10), content, image).Do(ctx, &reply); err != nil {
		return err
	}
	if reply.Result != 0 {
		return fmt.Errorf("QQ rejected group notice: result=%d %s", reply.Result, reply.ErrMsg)
	}
	return nil
}
