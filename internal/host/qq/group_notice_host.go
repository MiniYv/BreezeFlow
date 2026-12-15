package qq

// group_notice_host.go — the group notice and mute-list sources. The bulletin
// calls live on NodeIKernelGroupService; the mute list is derived from the
// member list's shutUpTime (an absolute mute deadline in seconds).

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"obrt/internal/model"
)

// groupNoticeImageBase is the public notice picture host used by QQ web pages.
const groupNoticeImageBase = "https://gdynamic.qpic.cn/gdynamic/"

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
	Fid         string          `json:"feedId"`
	FidAlt      string          `json:"fid"`
	Uin         string          `json:"uin"`
	PublishTime string          `json:"publishTime"`
	Type        *int            `json:"type"`
	Pinned      *int            `json:"pinned"`
	ReadNum     int             `json:"readNum"`
	Settings    json.RawMessage `json:"settings"`
	Msg         bulletinMsg     `json:"msg"`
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
func (s *Service) GroupNotice(ctx context.Context, groupID int64, count int32) ([]map[string]any, error) {
	var reply struct {
		Feeds json.RawMessage `json:"feeds"`
		Inst  json.RawMessage `json:"inst"`
		Err   string          `json:"err"`
	}
	if err := s.Call("groupBulletinList", strconv.FormatInt(groupID, 10), count).Do(ctx, &reply); err != nil {
		return nil, err
	}
	feeds, err := decodeBulletinFeeds(reply.Feeds)
	if err != nil {
		return nil, fmt.Errorf("group notice: %w", err)
	}
	inst, _ := decodeBulletinFeeds(reply.Inst)
	if reply.Err != "" && len(feeds) == 0 && len(inst) == 0 {
		return nil, fmt.Errorf("group notice: %s", reply.Err)
	}
	return shapeNotices(feeds, inst), nil
}

// decodeBulletinFeeds accepts QQ's array form and the object form keyed by id.
func decodeBulletinFeeds(raw json.RawMessage) ([]bulletinFeed, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var arr []bulletinFeed
	if err := json.Unmarshal(raw, &arr); err == nil {
		return arr, nil
	}
	var obj map[string]bulletinFeed
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, fmt.Errorf("bad feeds: %v", err)
	}
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]bulletinFeed, 0, len(keys))
	for _, k := range keys {
		out = append(out, obj[k])
	}
	return out, nil
}

// shapeNotices merges regular and new-member feeds into the OneBot shape.
func shapeNotices(feeds, inst []bulletinFeed) []map[string]any {
	out := []map[string]any{}
	index := map[string]int{}
	appendList := func(list []bulletinFeed, sendToNew bool) {
		for _, f := range list {
			images := []map[string]any{}
			for _, p := range f.Msg.Pics {
				images = append(images, map[string]any{
					"id":     p.ID,
					"url":    groupNoticeImageURL(p.ID),
					"width":  formatDim(p.Width),
					"height": formatDim(p.Height),
				})
			}
			fid := f.Fid
			if fid == "" {
				fid = f.FidAlt
			}
			noticeType := 1
			if sendToNew {
				noticeType = 20
			}
			if f.Type != nil && *f.Type > 0 {
				noticeType = *f.Type
			}
			pinned := 0
			if f.Pinned != nil {
				pinned = *f.Pinned
			}
			var settings any
			if len(f.Settings) > 0 && string(f.Settings) != "null" {
				_ = json.Unmarshal(f.Settings, &settings)
			}
			row := map[string]any{
				"notice_id":    fid,
				"sender_id":    parseNumericID(f.Uin),
				"publish_time": parseNumericID(f.PublishTime),
				"message": map[string]any{
					"text":   f.Msg.Text,
					"image":  images,
					"images": images,
				},
				"settings":            settings,
				"read_num":            f.ReadNum,
				"type":                noticeType,
				"pinned":              pinned,
				"send_to_new_members": sendToNew || noticeType == 20,
			}
			if idx, ok := index[fid]; ok && fid != "" {
				// The inst collection is authoritative when the same feed is in both.
				if sendToNew {
					out[idx] = row
				}
				continue
			}
			if fid != "" {
				index[fid] = len(out)
			}
			out = append(out, row)
		}
	}
	appendList(feeds, false)
	appendList(inst, true)
	return out
}

// groupNoticeImageURL turns a notice picture id into its public download URL.
func groupNoticeImageURL(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return ""
	}
	return groupNoticeImageBase + url.PathEscape(id) + "/0"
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

// SendGroupNotice publishes one notice and returns the notice_id found in the
// refreshed notice list, since the native publish reply carries no id.
func (s *Service) SendGroupNotice(ctx context.Context, groupID int64, opt model.GroupNoticeOptions) (string, error) {
	var reply struct {
		Result int    `json:"result"`
		ErrMsg string `json:"errMsg"`
	}
	opts := map[string]any{}
	if opt.Pinned != nil {
		opts["pinned"] = *opt.Pinned
	}
	if opt.Type != nil {
		opts["type"] = *opt.Type
	}
	if opt.SendToNewMembers != nil {
		opts["send_to_new_members"] = *opt.SendToNewMembers
	}
	if opt.IsShowEditCard != nil {
		opts["is_show_edit_card"] = *opt.IsShowEditCard
	}
	if opt.TipWindowType != nil {
		opts["tip_window_type"] = *opt.TipWindowType
	}
	if opt.ConfirmRequired != nil {
		opts["confirm_required"] = *opt.ConfirmRequired
	}
	args := []any{strconv.FormatInt(groupID, 10), opt.Content, strings.TrimSpace(opt.Image)}
	if len(opts) > 0 {
		args = append(args, opts)
	}
	if err := s.Call("publishGroupBulletin", args...).Do(ctx, &reply); err != nil {
		return "", err
	}
	if reply.Result != 0 {
		return "", fmt.Errorf("QQ rejected group notice: result=%d %s", reply.Result, reply.ErrMsg)
	}
	// The publish reply has no id, so resolve it from the refreshed list.
	list, err := s.GroupNotice(ctx, groupID, 20)
	if err != nil {
		return "", nil
	}
	want := strings.TrimSpace(opt.Content)
	for _, row := range list {
		msg, _ := row["message"].(map[string]any)
		if msg == nil {
			continue
		}
		text, _ := msg["text"].(string)
		if noticeTextMatches(text, want) {
			if id, _ := row["notice_id"].(string); id != "" {
				return id, nil
			}
		}
	}
	return "", nil
}

// noticeTextMatches compares notice text after undoing QQ's URL encoding.
func noticeTextMatches(got, want string) bool {
	got = strings.TrimSpace(got)
	if got == want {
		return true
	}
	if unescaped, err := url.QueryUnescape(got); err == nil && strings.TrimSpace(unescaped) == want {
		return true
	}
	return false
}
