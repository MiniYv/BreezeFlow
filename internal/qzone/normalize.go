package qzone

import (
	"encoding/json"
	"strconv"
	"strings"
)

func rawMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func rawSlice(v any) []any {
	a, _ := v.([]any)
	return a
}

func valueString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatInt(int64(x), 10)
	case float32:
		return strconv.FormatInt(int64(x), 10)
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case json.Number:
		return x.String()
	case bool:
		if x {
			return "true"
		}
		return "false"
	default:
		return ""
	}
}

func rawInt(v any) (int64, bool) {
	switch x := v.(type) {
	case float64:
		return int64(x), true
	case float32:
		return int64(x), true
	case int:
		return int64(x), true
	case int64:
		return x, true
	case json.Number:
		if n, err := x.Int64(); err == nil {
			return n, true
		}
		return 0, false
	case string:
		n, err := strconv.ParseInt(strings.TrimSpace(x), 10, 64)
		return n, err == nil
	default:
		return 0, false
	}
}

func rawIntOr(v any, fallback int64) int64 {
	if n, ok := rawInt(v); ok {
		return n
	}
	return fallback
}

func parseUIN(s string) int64 {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil {
		return 0
	}
	return n
}

func rawTime(v any) (int64, bool) {
	if s, ok := v.(string); ok {
		s = strings.TrimSpace(s)
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil || n <= 0 {
			return 0, false
		}
		return n, true
	}
	n, ok := rawInt(v)
	if !ok || n <= 0 {
		return 0, false
	}
	return n, true
}

func imageURLs(v any) []string {
	out := []string{}
	for _, item := range rawSlice(v) {
		if s, ok := item.(string); ok {
			if s != "" {
				out = append(out, s)
			}
			continue
		}
		m := rawMap(item)
		if m == nil {
			continue
		}
		for _, key := range []string{"url3", "url2", "url1", "smallurl", "url"} {
			if s := valueString(m[key]); s != "" {
				out = append(out, s)
				break
			}
		}
	}
	return out
}

func commentTime(raw map[string]any) int64 {
	if n, ok := rawInt(raw["create_time"]); ok {
		return n
	}
	return rawIntOr(raw["created_time"], 0)
}

func mapComment(raw map[string]any) map[string]any {
	return map[string]any{
		"uin":        rawIntOr(raw["uin"], 0),
		"name":       valueString(raw["name"]),
		"time":       commentTime(raw),
		"content":    valueString(raw["content"]),
		"comment_id": valueString(raw["tid"]),
		"replies":    []map[string]any{},
	}
}

func mapReplies(raw map[string]any, parent map[string]any, key string) []map[string]any {
	out := []map[string]any{}
	for _, item := range rawSlice(raw[key]) {
		rm := rawMap(item)
		if rm == nil {
			continue
		}
		reply := mapComment(rm)
		reply["parent_comment_id"] = parent["comment_id"]
		reply["parent_comment_uin"] = parent["uin"]
		out = append(out, reply)
	}
	return out
}

func mapComments(raw map[string]any, key string) []map[string]any {
	out := []map[string]any{}
	for _, item := range rawSlice(raw[key]) {
		cm := rawMap(item)
		if cm == nil {
			continue
		}
		c := mapComment(cm)
		replies := mapReplies(cm, c, "list_3")
		if len(replies) == 0 {
			replies = mapReplies(cm, c, "replies")
		}
		c["replies"] = replies
		out = append(out, c)
	}
	return out
}

// NormalizeMsgList maps the raw msglist CGI envelope to the OneBot fields.
func NormalizeMsgList(res Response, pos, num int) map[string]any {
	raw := res.Raw
	if raw == nil {
		raw = map[string]any{}
	}
	items := []map[string]any{}
	for _, rawItem := range rawSlice(raw["msglist"]) {
		item := rawMap(rawItem)
		if item == nil {
			continue
		}
		commentNum, ok := rawInt(item["cmtnum"])
		if !ok {
			commentNum = int64(len(rawSlice(item["commentlist"])))
		}
		private := false
		if n, ok := rawInt(item["secret"]); ok {
			private = n != 0
		} else if n, ok := rawInt(item["ugc_right"]); ok {
			private = n == 64
		}
		items = append(items, map[string]any{
			"tid":         valueString(item["tid"]),
			"content":     valueString(item["content"]),
			"time":        rawIntOr(item["created_time"], 0),
			"comment_num": commentNum,
			"is_private":  private,
			"images":      imageURLs(item["pic"]),
		})
	}
	total, ok := rawInt(raw["total"])
	if !ok {
		total = int64(len(items))
	}
	outPos, ok := rawInt(raw["pos"])
	if !ok {
		outPos = int64(pos)
	}
	outNum, ok := rawInt(raw["num"])
	if !ok {
		outNum = int64(num)
	}
	return map[string]any{"total": total, "pos": outPos, "num": outNum, "msglist": items}
}

// NormalizeMsgDetail maps one feed detail and its comment page to top-level fields.
func NormalizeMsgDetail(res Response, targetUin string) map[string]any {
	raw := res.Raw
	if raw == nil {
		raw = map[string]any{}
	}
	comments := mapComments(raw, "commentlist")
	commentNum, ok := rawInt(raw["cmtnum"])
	if !ok {
		commentNum = int64(len(comments))
	}
	uin, ok := rawInt(raw["uin"])
	if !ok {
		uin = parseUIN(targetUin)
	}
	return map[string]any{
		"tid":         valueString(raw["tid"]),
		"uin":         uin,
		"content":     valueString(raw["content"]),
		"time":        rawIntOr(raw["created_time"], 0),
		"images":      imageURLs(raw["pic"]),
		"comment_num": commentNum,
		"comments":    comments,
	}
}

// NormalizeProfile exposes the space name and description at top level.
func NormalizeProfile(res Response, targetUin string) map[string]any {
	raw := res.Raw
	if raw == nil {
		raw = map[string]any{}
	}
	data := rawMap(raw["data"])
	if data == nil {
		data = raw
	}
	name := valueString(data["spacename"])
	if name == "" {
		name = valueString(raw["spacename"])
	}
	description := valueString(data["desc"])
	if description == "" {
		description = valueString(data["description"])
	}
	if description == "" {
		description = valueString(raw["desc"])
	}
	if description == "" {
		description = valueString(raw["description"])
	}
	avatar := valueString(raw["avatar"])
	if avatar == "" {
		avatar = valueString(data["avatar"])
	}
	uin, ok := rawInt(data["uin"])
	if !ok {
		uin, ok = rawInt(raw["uin"])
	}
	if !ok {
		uin = parseUIN(targetUin)
	}
	signature := valueString(raw["signature"])
	if signature == "" {
		signature = valueString(data["signature"])
	}
	return map[string]any{
		"name":        name,
		"description": description,
		"avatar":      avatar,
		"signature":   signature,
		"uin":         uin,
	}
}

func nestedString(raw map[string]any, keys ...string) string {
	for _, key := range keys {
		if s := valueString(raw[key]); s != "" {
			return s
		}
	}
	return ""
}

// NormalizeComment returns the comment id reported by the CGI (empty if absent).
func NormalizeComment(res Response) map[string]any {
	raw := res.Raw
	id := ""
	if raw != nil {
		id = nestedString(raw, "commentid", "commentId", "comment_id")
		if id == "" {
			if data := rawMap(raw["data"]); data != nil {
				id = nestedString(data, "commentid", "commentId", "comment_id")
			}
		}
	}
	return map[string]any{
		"comment_id":         id,
		"parent_comment_id":  "",
		"parent_comment_uin": int64(0),
	}
}

// NormalizeReply returns the new reply id plus the parent it answered.
func NormalizeReply(res Response, parentID, parentUin string) map[string]any {
	raw := res.Raw
	id := ""
	if raw != nil {
		data := rawMap(raw["data"])
		if data != nil {
			id = nestedString(data, "id", "commentid", "commentId")
		}
		if id == "" {
			id = nestedString(raw, "commentid", "commentId", "id")
		}
	}
	return map[string]any{
		"comment_id":         id,
		"parent_comment_id":  parentID,
		"parent_comment_uin": parseUIN(parentUin),
	}
}

func publishTID(raw map[string]any) string {
	if raw == nil {
		return ""
	}
	if tid := nestedString(raw, "t1_tid", "tid"); tid != "" {
		return tid
	}
	if data := rawMap(raw["data"]); data != nil {
		return nestedString(data, "t1_tid", "tid")
	}
	return ""
}

// NormalizePublish returns the new feed id and publish time from the CGI body.
func NormalizePublish(res Response, fallbackTime int64) map[string]any {
	raw := res.Raw
	if raw == nil {
		raw = map[string]any{}
	}
	tid := publishTID(raw)
	published := fallbackTime
	if t, ok := rawTime(raw["t1_time"]); ok {
		published = t
	} else if t, ok := rawInt(raw["now"]); ok {
		published = t
	}
	return map[string]any{"tid": tid, "time": published}
}

// NormalizeScheduledPublish reports the timer feed id and the QQ schedule time.
func NormalizeScheduledPublish(res Response, publishAt int64) map[string]any {
	raw := res.Raw
	if raw == nil {
		raw = map[string]any{}
	}
	when := publishAt
	if t, ok := rawTime(raw["time"]); ok {
		when = t
	} else if t, ok := rawTime(raw["t1_time"]); ok {
		when = t
	} else if data := rawMap(raw["data"]); data != nil {
		if t, ok := rawTime(data["time"]); ok {
			when = t
		} else if t, ok := rawTime(data["t1_time"]); ok {
			when = t
		}
	}
	return map[string]any{"tid": publishTID(raw), "time": when}
}

// NormalizeRights echoes the requested right and whether the CGI confirmed it.
func NormalizeRights(res Response, tid string, right int, targetUins []string) map[string]any {
	raw := res.Raw
	confirmed := false
	effective := int64(right)
	if raw != nil {
		if n, ok := rawInt(raw["ugc_right"]); ok {
			effective = n
			confirmed = n == int64(right)
		}
	}
	targets := []string{}
	if effective == 16 || effective == 128 {
		targets = append(targets, targetUins...)
	}
	return map[string]any{
		"tid":         tid,
		"ugc_right":   effective,
		"target_uins": targets,
		"confirmed":   confirmed,
	}
}

// UploadURL reads the direct image URL from an upload CGI response.
func UploadURL(res Response) string {
	raw := res.Raw
	if raw == nil {
		return ""
	}
	if data := rawMap(raw["data"]); data != nil {
		if u := valueString(data["url"]); u != "" {
			return u
		}
	}
	return valueString(raw["url"])
}

// FindCommentID locates a just-posted comment in a detail read-back.
func FindCommentID(res Response, self, content string, since int64) string {
	raw := res.Raw
	if raw == nil {
		return ""
	}
	bestID := ""
	var bestTime int64 = -1
	for _, item := range rawSlice(raw["commentlist"]) {
		cm := rawMap(item)
		if cm == nil {
			continue
		}
		if valueString(cm["uin"]) != self || valueString(cm["content"]) != content {
			continue
		}
		t := rawIntOr(cm["create_time"], 0)
		if t != 0 && since > 60 && t < since-60 {
			continue
		}
		if t >= bestTime {
			bestTime = t
			bestID = valueString(cm["tid"])
		}
	}
	return bestID
}

// NormalizeVisitors maps the friendshow visitor CGI to a stable OneBot shape.
// The second return value is qzone_vip (0 = no yellow diamond), which the caller
// uses to reject a blocked-visitor request from a non-vip account: the CGI does
// not itself refuse a mod=8 (blocked) query, it just returns an empty items list,
// so qzone_vip is the only reliable signal that the list was hidden by privilege.
func NormalizeVisitors(res Response, blocked bool) (map[string]any, int64) {
	raw := res.Raw
	if raw == nil {
		raw = map[string]any{}
	}
	data := rawMap(raw["data"])
	if data == nil {
		data = raw
	}
	visitors := []map[string]any{}
	if items, ok := data["items"].([]any); ok {
		for _, item := range items {
			im := rawMap(item)
			if im == nil {
				continue
			}
			visitors = append(visitors, map[string]any{
				"uin":      valueString(im["uin"]),
				"nickname": valueString(im["name"]),
				"time":     rawIntOr(im["time"], 0),
				"online":   rawIntOr(im["online"], 0),
				"yellow":   rawIntOr(im["yellow"], 0),
				"supervip": rawIntOr(im["supervip"], 0),
				"mod":      rawIntOr(im["mod"], 0),
				"src":      rawIntOr(im["src"], 0),
				"flag":     rawIntOr(im["flag"], 0),
			})
		}
	}
	todayCount := int64(0)
	mods := []map[string]any{}
	for _, m := range rawSlice(data["modvisitcount"]) {
		mm := rawMap(m)
		if mm == nil {
			continue
		}
		todayCount += rawIntOr(mm["todaycount"], 0)
		mods = append(mods, map[string]any{
			"mod":        rawIntOr(mm["mod"], 0),
			"todaycount": rawIntOr(mm["todaycount"], 0),
			"totalcount": rawIntOr(mm["totalcount"], 0),
		})
	}
	total := rawIntOr(data["totalcount"], 0)
	if total == 0 && len(mods) > 0 {
		total = rawIntOr(mods[0]["totalcount"], 0)
	}
	cal := []int64{}
	for _, v := range rawSlice(data["calvisitcount"]) {
		if n, ok := rawInt(v); ok {
			cal = append(cal, n)
		}
	}
	out := map[string]any{
		"total":         total,
		"today_count":   todayCount,
		"visitors":      visitors,
		"has_more":      false,
		"next_cursor":   valueString(data["next_cursor"]),
		"modvisitcount": mods,
		"calvisitcount": cal,
		"qzone_vip":     rawIntOr(data["qzone_vip"], 0),
	}
	return out, rawIntOr(data["qzone_vip"], 0)
}

// NormalizeFriendFeeds maps a feeds3_html_more reply (parsed by parseJsLiteral
// into res.Raw) to the get_qzone_feeds contract: feeds[] of flat friend-feed
// objects, has_more and next_cursor.
//
// Feed item fields (aligned to the SnowLuma get_qzone_feeds schema):
//
//	uin, nickname, time, appid, key, html are always present;
//	tid, content, content_complete, images, like_count, comment_count may be null.
func NormalizeFriendFeeds(res Response) map[string]any {
	raw := res.Raw
	if raw == nil {
		raw = map[string]any{}
	}
	data := rawMap(raw["data"])
	if data == nil {
		data = raw
	}
	main := rawMap(data["main"])

	feeds := []map[string]any{}
	for _, item := range rawSlice(data["data"]) {
		im := rawMap(item)
		if im == nil {
			continue
		}
		uin := rawIntOr(im["uin"], 0)
		appid := rawIntOr(im["appid"], 0)
		key := valueString(im["key"])
		if key == "" {
			key = valueString(im["feedskey"])
		}
		html := valueString(im["html"])
		parsed := parseFeedHTML(html)

		feed := map[string]any{
			"uin":      uin,
			"nickname": valueString(im["nickname"]),
			"time":     rawIntOr(im["abstime"], 0),
			"appid":    appid,
			"key":      key,
			"html":     html,
			"tid":      nullableString(parsed.tid),
			"content":  nullableString(parsed.content),
			// content_complete is true unless the HTML carries a fold marker.
			"content_complete": parsed.complete,
			"images":           nullableStringSlice(parsed.images),
			"like_count":       nullableCount(firstNonEmpty(valueString(im["likecnt"]), parsed.likeCnt)),
			"comment_count":    nullableCount(valueString(im["commentcnt"])),
		}
		feeds = append(feeds, feed)
	}

	hasMore := false
	if main != nil {
		if v, ok := main["hasMoreFeeds"]; ok {
			hasMore = truthy(v)
		}
	}
	nextCursor := ""
	if main != nil {
		nextCursor = valueString(main["externparam"])
	}
	return map[string]any{
		"feeds":       feeds,
		"has_more":    hasMore,
		"next_cursor": nullableString(nextCursor),
	}
}

// NormalizeCellFeeds maps a gotrpc FeedsReader reply (GetMainPageFeeds or
// GetPublicRecomFeeds) to the {feeds, has_more, next_cursor} contract. Each feed
// entry keeps the full cell object (entry.feed) verbatim so callers can pass it
// to share/detail/like/comment actions unchanged.
func NormalizeCellFeeds(res Response) map[string]any {
	raw := res.Raw
	if raw == nil {
		raw = map[string]any{}
	}
	data := rawMap(raw["data"])
	if data == nil {
		data = raw
	}
	feeds := []any{}
	for _, entry := range rawSlice(data["feeds"]) {
		em := rawMap(entry)
		if em == nil {
			continue
		}
		if feed := em["feed"]; feed != nil {
			feeds = append(feeds, feed)
		}
	}
	hasMore := false
	if v, ok := data["has_more"].(bool); ok {
		hasMore = v
	}
	nextCursor := valueString(data["attach_info"])
	return map[string]any{
		"feeds":       feeds,
		"has_more":    hasMore,
		"next_cursor": nullableString(nextCursor),
	}
}

func nullableString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullableStringSlice(s []string) any {
	if s == nil {
		return nil
	}
	out := make([]string, 0, len(s))
	out = append(out, s...)
	return out
}

// nullableCount converts a numeric-ish string to an int64, or nil when absent.
func nullableCount(s string) any {
	if s == "" {
		return nil
	}
	if n, ok := rawInt(s); ok {
		return n
	}
	return nil
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func truthy(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case float64:
		return x != 0
	case int64:
		return x != 0
	case string:
		return x == "1" || x == "true"
	default:
		return false
	}
}
