package actions

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

	"obrt/internal/model"
	"obrt/internal/onebot/actionkit"
	"obrt/internal/qzone"
)

type qzoneDeps interface{ QzoneProvider() qzone.Provider }

func qzoneScalarString(raw json.RawMessage) (string, bool) {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return "", false
	}
	if s[0] == '"' {
		var v string
		if err := json.Unmarshal(raw, &v); err == nil {
			return v, true
		}
		return "", false
	}
	if s[0] == '{' || s[0] == '[' || s[0] == 't' || s[0] == 'f' {
		return "", false
	}
	return s, true
}

func qzoneActions(deps Deps) []def {
	run := func(ctx context.Context, p map[string]json.RawMessage, action string) model.ActionResult {
		b := actionkit.New(p)
		str := func(k string, required bool) string {
			v := ""
			if b.Has(k) {
				if parsed, ok := qzoneScalarString(p[k]); ok {
					v = parsed
				} else {
					b.Str(k)
				}
			}
			v = strings.TrimSpace(v)
			if required && v == "" && !b.Failed() {
				b.Required(k)
			}
			return v
		}
		pick := func(primary, alias string, required bool) string {
			if b.Has(primary) {
				return str(primary, required)
			}
			if alias != "" && b.Has(alias) {
				return str(alias, required)
			}
			if required {
				b.Required(primary)
			}
			return ""
		}
		integer := func(k string, d int64) int64 {
			if !b.Has(k) {
				return d
			}
			v, _ := b.Int(k)
			return v
		}
		list := func(k string) []string {
			var v []string
			if b.Has(k) {
				if err := json.Unmarshal(p[k], &v); err != nil {
					b.Required(k)
				}
			}
			return v
		}
		uin, _ := deps.Identity()
		self := strconvFormat(uin)
		if b.Failed() {
			return model.Fail(model.RetBadRequest, "%s", b.Error())
		}
		qd, ok := deps.(qzoneDeps)
		if !ok || qd.QzoneProvider() == nil {
			return model.Fail(model.RetFailed, "qzone disabled or QQ session offline")
		}
		q := qd.QzoneProvider()
		var res qzone.Response
		var normalized map[string]any
		var err error
		switch action {
		case "get_qzone_msg_list":
			u := pick("target_uin", "uin", false)
			if u == "" {
				u = self
			}
			pos := int(integer("pos", 0))
			n := int(integer("num", 20))
			if pos < 0 || n < 1 || n > 100 {
				return model.Fail(model.RetBadRequest, "pos must be non-negative and num in 1..100")
			}
			if b.Failed() {
				return model.Fail(model.RetBadRequest, "%s", b.Error())
			}
			res, err = q.List(ctx, u, pos, n)
			if err == nil {
				normalized = qzone.NormalizeMsgList(res, pos, n)
			}
		case "get_qzone_msg_detail":
			u := pick("target_uin", "uin", false)
			if u == "" {
				u = self
			}
			tid := str("tid", true)
			pos := int(integer("pos", 0))
			n := int(integer("num", 20))
			if b.Failed() {
				return model.Fail(model.RetBadRequest, "%s", b.Error())
			}
			if pos < 0 || n < 1 || n > 100 {
				return model.Fail(model.RetBadRequest, "pos must be non-negative and num in 1..100")
			}
			res, err = q.Detail(ctx, u, tid, pos, n)
			if err == nil {
				normalized = qzone.NormalizeMsgDetail(res, u)
			}
		case "get_qzone_profile":
			u := pick("target_uin", "uin", false)
			if u == "" {
				u = self
			}
			if b.Failed() {
				return model.Fail(model.RetBadRequest, "%s", b.Error())
			}
			res, err = q.Profile(ctx, u)
			if err == nil {
				normalized = qzone.NormalizeProfile(res, u)
			}
		case "send_qzone_msg":
			content := str("content", true)
			right := int(integer("ugc_right", 64))
			targets := list("target_uins")
			b.AtMostOne("publish_time", "delay")
			var publishAt int64
			scheduled := false
			if b.Has("publish_time") {
				publishAt, _ = b.Int("publish_time", actionkit.Positive())
				scheduled = true
			} else if b.Has("delay") {
				delay, _ := b.Int("delay", actionkit.Positive())
				publishAt = time.Now().Unix() + delay
				scheduled = true
			}
			if b.Failed() {
				return model.Fail(model.RetBadRequest, "%s", b.Error())
			}
			if scheduled {
				res, err = q.PublishScheduled(ctx, content, right, targets, nil, publishAt)
			} else {
				res, err = q.PublishText(ctx, content, right, targets)
			}
			if err == nil {
				if scheduled {
					normalized = qzone.NormalizeScheduledPublish(res, publishAt)
				} else {
					normalized = qzone.NormalizePublish(res, 0)
				}
			}
		case "send_qzone_msg_full":
			content := str("content", true)
			right := int(integer("ugc_right", 64))
			res, err = q.PublishFull(ctx, content, right, list("target_uins"), list("richvals"))
		case "upload_qzone_image":
			file := str("file", true)
			res, err = q.UploadImage(ctx, file)
		case "delete_qzone_msg":
			tid := str("tid", true)
			res, err = q.Delete(ctx, tid)
		case "set_qzone_like":
			u := str("target_uin", true)
			tid := str("tid", true)
			abstime := integer("abstime", 0)
			like := true
			if b.Has("like") {
				like = b.BoolDefault("like", true)
			}
			res, err = q.Like(ctx, u, tid, abstime, !like)
		case "like_qzone":
			u := pick("target_uin", "", false)
			if u == "" {
				u = self
			}
			tid := str("tid", true)
			abstime := integer("abstime", 0)
			if b.Failed() {
				return model.Fail(model.RetBadRequest, "%s", b.Error())
			}
			res, err = q.Like(ctx, u, tid, abstime, false)
		case "unlike_qzone":
			u := pick("target_uin", "", false)
			if u == "" {
				u = self
			}
			tid := str("tid", true)
			abstime := integer("abstime", 0)
			if b.Failed() {
				return model.Fail(model.RetBadRequest, "%s", b.Error())
			}
			res, err = q.Like(ctx, u, tid, abstime, true)
		case "comment_qzone":
			u := pick("target_uin", "host_uin", false)
			if u == "" {
				u = self
			}
			tid := str("tid", true)
			content := str("content", true)
			cid := str("comment_id", false)
			cui := str("comment_uin", false)
			replyUin := str("reply_uin", false)
			replyName := str("reply_name", false)
			images := list("images")
			richval := str("richval", false)
			if b.Failed() {
				return model.Fail(model.RetBadRequest, "%s", b.Error())
			}
			if (cid == "") != (cui == "") {
				return model.Fail(model.RetBadRequest, "comment_id and comment_uin must be provided together")
			}
			if (replyUin == "") != (replyName == "") {
				return model.Fail(model.RetBadRequest, "reply_uin and reply_name must be provided together")
			}
			if replyUin != "" && cid == "" {
				return model.Fail(model.RetBadRequest, "reply_uin/reply_name require comment_id/comment_uin")
			}
			isReply := cid != ""
			if isReply && len(images) > 0 {
				return model.Fail(model.RetBadRequest, "images are not supported for comment replies")
			}
			if isReply {
				res, err = q.Reply(ctx, u, tid, content, cid, cui, replyUin, replyName)
				if err == nil {
					normalized = qzone.NormalizeReply(res, cid, cui)
				}
			} else {
				if len(images) > 0 {
					urls := make([]string, 0, len(images))
					for i, source := range images {
						uploaded, uerr := q.UploadImage(ctx, source)
						if uerr != nil {
							return model.Fail(model.RetFailed, "qzone %s: image %d upload: %v", action, i+1, uerr)
						}
						url := qzone.UploadURL(uploaded)
						if url == "" {
							return model.Fail(model.RetFailed, "qzone %s: image %d upload returned no url", action, i+1)
						}
						urls = append(urls, url)
					}
					richval = strings.Join(urls, "\t")
				}
				sentAt := time.Now().Unix()
				res, err = q.Comment(ctx, u, tid, content, richval)
				if err == nil {
					normalized = qzone.NormalizeComment(res)
					if normalized["comment_id"] == "" {
						// The comment CGI omits the id, so read the page back to recover it.
						if detail, derr := q.Detail(ctx, u, tid, 0, 40); derr == nil {
							if found := qzone.FindCommentID(detail, self, content, sentAt); found != "" {
								normalized["comment_id"] = found
							}
						}
					}
				}
			}
		case "reply_qzone_comment":
			u := pick("target_uin", "host_uin", true)
			tid := str("tid", true)
			content := str("content", true)
			cid := str("comment_id", true)
			cu := str("comment_uin", true)
			replyUin := str("reply_uin", false)
			replyName := str("reply_name", false)
			if b.Has("reply_to") {
				var to struct {
					UIN  string `json:"uin"`
					Name string `json:"name"`
				}
				if json.Unmarshal(p["reply_to"], &to) == nil {
					if replyUin == "" {
						replyUin = to.UIN
					}
					if replyName == "" {
						replyName = to.Name
					}
				}
			}
			if b.Failed() {
				return model.Fail(model.RetBadRequest, "%s", b.Error())
			}
			res, err = q.Reply(ctx, u, tid, content, cid, cu, replyUin, replyName)
			if err == nil {
				normalized = qzone.NormalizeReply(res, cid, cu)
			}
		case "set_qzone_msg_right":
			tid := str("tid", true)
			right := int(integer("ugc_right", 1))
			targets := list("target_uins")
			if b.Failed() {
				return model.Fail(model.RetBadRequest, "%s", b.Error())
			}
			res, err = q.Rights(ctx, tid, right, targets)
			if err == nil {
				normalized = qzone.NormalizeRights(res, tid, right, targets)
			}
		case "get_qzone_feeds":
			pageNum := int(integer("page_num", 1))
			count := int(integer("count", 10))
			cursor := str("cursor", false)
			if pageNum < 1 || count < 1 || count > 50 {
				return model.Fail(model.RetBadRequest, "page_num must be >= 1 and count in 1..50")
			}
			if b.Failed() {
				return model.Fail(model.RetBadRequest, "%s", b.Error())
			}
			res, err = q.FriendFeeds(ctx, pageNum, count, cursor)
			if err == nil {
				normalized = qzone.NormalizeFriendFeeds(res)
			}
		case "get_qzone_home_feeds":
			u := pick("target_uin", "uin", false)
			if u == "" {
				u = self
			}
			cursor := str("cursor", false)
			if b.Failed() {
				return model.Fail(model.RetBadRequest, "%s", b.Error())
			}
			res, err = q.HomeFeeds(ctx, u, cursor)
			if err == nil {
				normalized = qzone.NormalizeCellFeeds(res)
			}
		case "get_qzone_public_feeds":
			cursor := str("cursor", false)
			if b.Failed() {
				return model.Fail(model.RetBadRequest, "%s", b.Error())
			}
			res, err = q.PublicFeeds(ctx, cursor)
			if err == nil {
				normalized = qzone.NormalizeCellFeeds(res)
			}
		case "get_qzone_visitors":
			vtype := str("type", false)
			if vtype == "" {
				vtype = "normal"
			}
			blocked := vtype == "blocked"
			if vtype != "normal" && vtype != "blocked" {
				return model.Fail(model.RetBadRequest, "type must be normal or blocked")
			}
			pos := int(integer("pos", 0))
			num := int(integer("num", 20))
			mask := int(integer("mask", 2))
			mod := int(integer("mod", 0))
			clear := int(integer("clear", 0))
			fupdate := int(integer("fupdate", 1))
			cursor := str("cursor", false)
			if pos < 0 || num < 1 || num > 100 {
				return model.Fail(model.RetBadRequest, "pos must be non-negative and num in 1..100")
			}
			if b.Failed() {
				return model.Fail(model.RetBadRequest, "%s", b.Error())
			}
			res, err = q.Visitors(ctx, blocked, mask, mod, clear, fupdate, pos, num, cursor)
			if err == nil {
				var qzoneVip int64
				normalized, qzoneVip = qzone.NormalizeVisitors(res, blocked)
				if blocked && qzoneVip == 0 {
					return model.Fail(model.RetFailed, "blocked visitors require yellow diamond")
				}
			}
		case "get_qzone_blocked_visitors":
			pos := int(integer("pos", 0))
			num := int(integer("num", 20))
			mod := int(integer("mod", 0))
			clear := int(integer("clear", 0))
			fupdate := int(integer("fupdate", 1))
			cursor := str("cursor", false)
			if pos < 0 || num < 1 || num > 100 {
				return model.Fail(model.RetBadRequest, "pos must be non-negative and num in 1..100")
			}
			if b.Failed() {
				return model.Fail(model.RetBadRequest, "%s", b.Error())
			}
			res, err = q.Visitors(ctx, true, 0, mod, clear, fupdate, pos, num, cursor)
			if err == nil {
				var qzoneVip int64
				normalized, qzoneVip = qzone.NormalizeVisitors(res, true)
				if qzoneVip == 0 {
					return model.Fail(model.RetFailed, "blocked visitors require yellow diamond")
				}
			}
		case "get_cookies":
			domain, derr := normalizeCookieDomain(str("domain", false))
			if derr != nil {
				return model.Fail(model.RetBadRequest, "qzone get_cookies: %v", derr)
			}
			cookieMap := map[string]string{}
			var qerr error
			if cp, ok := q.(interface {
				CookiesForDomain(context.Context, string) (map[string]string, error)
			}); ok {
				m, cerr := cp.CookiesForDomain(ctx, domain)
				if cerr != nil {
					qerr = cerr
				} else {
					for k, v := range m {
						cookieMap[k] = v
					}
				}
			} else if domain != "qzone.qq.com" {
				qerr = fmt.Errorf("domain cookie lookup is not supported")
			}
			// Qzone keeps its credential fallback (jump/pskey); other domains
			// never fall back to Qzone cookies.
			if domain == "qzone.qq.com" {
				needCred := cookieMap["p_skey"] == "" || cookieMap["skey"] == "" ||
					(cookieMap["uin"] == "" && cookieMap["p_uin"] == "")
				if needCred {
					if line, _, cerr := q.CookieString(ctx); cerr == nil {
						for k, v := range parseCookieLine(line) {
							if _, exists := cookieMap[k]; !exists {
								cookieMap[k] = v
							}
						}
					} else if len(cookieMap) == 0 && qerr == nil {
						qerr = cerr
					}
				}
			}
			if len(cookieMap) == 0 {
				if qerr != nil {
					return model.Fail(model.RetFailed, "qzone get_cookies: %v", qerr)
				}
				return model.Fail(model.RetFailed, "qzone get_cookies: no cookies for domain %s", domain)
			}
			return model.OK(map[string]any{
				"cookies": formatCookieMap(cookieMap),
				"bkn":     cookieBKN(cookieMap),
			})
		}
		if b.Failed() {
			return model.Fail(model.RetBadRequest, "%s", b.Error())
		}
		if err != nil {
			return model.Fail(model.RetFailed, "qzone %s: %v", action, err)
		}
		if normalized != nil {
			return model.OK(normalized)
		}
		return model.OK(res.Raw)
	}
	defs := []def{}
	for _, d := range []struct {
		name, summary, returns string
		params                 []ParamDoc
	}{
		{"get_qzone_msg_list", "获取说说列表", "{ total, pos, num, msglist: [{ tid, content, time, comment_num, is_private, images }] }", []ParamDoc{{Name: "target_uin", Type: "string", Desc: "目标 QQ 号，不填使用当前账号"}, {Name: "pos", Type: "integer", Desc: "起始位置，默认 0"}, {Name: "num", Type: "integer", Desc: "条数，默认 20，上限 100"}}},
		{"get_qzone_msg_detail", "获取说说详情", "{ tid, uin, content, time, images, comment_num, comments: [{ uin, name, time, content, comment_id, replies: [{ uin, name, time, content, comment_id, parent_comment_id, parent_comment_uin }] }] }", []ParamDoc{{Name: "target_uin", Type: "string", Desc: "说说所属 QQ 号，不填使用当前账号"}, {Name: "tid", Type: "string", Required: true, Desc: "说说 ID"}, {Name: "pos", Type: "integer", Desc: "评论起始位置，默认 0"}, {Name: "num", Type: "integer", Desc: "评论条数，默认 20"}}},
		{"get_qzone_profile", "获取 QQ 空间资料", "{ name, description, avatar, signature, uin }", []ParamDoc{{Name: "target_uin", Type: "string", Desc: "目标 QQ 号，不填使用当前账号"}}},
		{"send_qzone_msg", "发表文字说说，默认仅自己可见", "{ tid, time }", []ParamDoc{{Name: "content", Type: "string", Required: true, Desc: "说说内容"}, {Name: "ugc_right", Type: "integer", Desc: "可见范围，1 所有人，4 好友，64 仅自己可见"}, {Name: "target_uins", Type: "string[]", Desc: "部分可见时的 QQ 号列表"}, {Name: "publish_time", Type: "integer", Desc: "定时发布 Unix 时间戳（秒），与 delay 互斥"}, {Name: "delay", Type: "integer", Desc: "延迟发布秒数，与 publish_time 互斥"}}},
		{"send_qzone_msg_full", "发表带图片的说说", "{ code, tid, t1_tid, t1_time }", []ParamDoc{{Name: "content", Type: "string", Required: true, Desc: "说说内容"}, {Name: "richvals", Type: "string[]", Desc: "上传图片返回的 richval 列表"}, {Name: "ugc_right", Type: "integer", Desc: "可见范围，默认仅自己可见"}}},
		{"upload_qzone_image", "上传 QQ 空间图片", "{ code, data: { url, richval, pic_id } }", []ParamDoc{{Name: "file", Type: "string", Required: true, Desc: "本地路径、Base64、Data URI 或 HTTP 地址"}}},
		{"delete_qzone_msg", "删除说说", "{ code, message }", []ParamDoc{{Name: "tid", Type: "string", Required: true, Desc: "说说 ID"}}},
		{"set_qzone_like", "给说说点赞或取消点赞", "{ code, message }", []ParamDoc{{Name: "target_uin", Type: "string", Required: true, Desc: "说说作者 QQ 号"}, {Name: "tid", Type: "string", Required: true, Desc: "说说 ID"}, {Name: "like", Type: "boolean", Desc: "是否点赞，默认 true"}, {Name: "abstime", Type: "integer", Desc: "说说发布时间，秒级时间戳"}}},
		{"like_qzone", "给说说点赞", "{ code, message }", []ParamDoc{{Name: "tid", Type: "string", Required: true, Desc: "说说 ID"}, {Name: "target_uin", Type: "string", Desc: "说说作者 QQ 号，不填使用当前账号"}, {Name: "abstime", Type: "integer", Desc: "说说发布时间，秒级时间戳"}}},
		{"unlike_qzone", "取消说说点赞", "{ code, message }", []ParamDoc{{Name: "tid", Type: "string", Required: true, Desc: "说说 ID"}, {Name: "target_uin", Type: "string", Desc: "说说作者 QQ 号，不填使用当前账号"}, {Name: "abstime", Type: "integer", Desc: "说说发布时间，秒级时间戳"}}},
		{"comment_qzone", "评论说说", "{ comment_id, parent_comment_id, parent_comment_uin }", []ParamDoc{{Name: "target_uin", Type: "string", Desc: "说说作者 QQ 号，不填使用当前账号"}, {Name: "tid", Type: "string", Required: true, Desc: "说说 ID"}, {Name: "content", Type: "string", Required: true, Desc: "评论内容"}, {Name: "comment_id", Type: "string", Desc: "一级父评论 ID，与 comment_uin 同时提供"}, {Name: "comment_uin", Type: "string", Desc: "一级父评论作者 QQ 号，与 comment_id 同时提供"}, {Name: "reply_uin", Type: "string", Desc: "楼中楼被回复者 QQ 号，与 reply_name 同时提供"}, {Name: "reply_name", Type: "string", Desc: "楼中楼被回复者昵称，与 reply_uin 同时提供"}, {Name: "images", Type: "string[]", Desc: "图片数组，本地路径、Base64、Data URI 或 HTTP 地址"}, {Name: "richval", Type: "string", Desc: "图片评论 richval"}}},
		{"reply_qzone_comment", "回复说说评论", "{ comment_id, parent_comment_id, parent_comment_uin }", []ParamDoc{{Name: "target_uin", Type: "string", Required: true, Desc: "说说作者 QQ 号，兼容 host_uin"}, {Name: "tid", Type: "string", Required: true, Desc: "说说 ID"}, {Name: "content", Type: "string", Required: true, Desc: "回复内容"}, {Name: "comment_id", Type: "string", Required: true, Desc: "评论 ID"}, {Name: "comment_uin", Type: "string", Required: true, Desc: "被回复者 QQ 号"}, {Name: "reply_uin", Type: "string", Desc: "楼中楼被回复者 QQ 号"}, {Name: "reply_name", Type: "string", Desc: "楼中楼被回复者昵称"}}},
		{"set_qzone_msg_right", "修改说说可见范围", "{ tid, ugc_right, target_uins, confirmed }", []ParamDoc{{Name: "tid", Type: "string", Required: true, Desc: "说说 ID"}, {Name: "ugc_right", Type: "integer", Required: true, Desc: "可见范围"}, {Name: "target_uins", Type: "string[]", Desc: "部分可见或不可见时的 QQ 号列表"}}},
		{"get_qzone_feeds", "获取好友动态", "{ feeds: [{ uin, nickname, time, appid, key, html, tid, content, content_complete, images, like_count, comment_count }], has_more, next_cursor }", []ParamDoc{{Name: "page_num", Type: "integer", Desc: "页码，默认 1"}, {Name: "count", Type: "integer", Desc: "每页条数，默认 10，上限 50"}, {Name: "cursor", Type: "string", Desc: "翻页游标"}}},
		{"get_qzone_home_feeds", "获取主页动态", "{ feeds: [cell], has_more, next_cursor }", []ParamDoc{{Name: "target_uin", Type: "string", Desc: "目标 QQ 号，不填使用当前账号"}, {Name: "cursor", Type: "string", Desc: "翻页游标"}}},
		{"get_qzone_public_feeds", "获取公域动态", "{ feeds: [cell], has_more, next_cursor }", []ParamDoc{{Name: "cursor", Type: "string", Desc: "翻页游标"}}},
		{"get_qzone_visitors", "获取空间访客", "{ total, today_count, visitors: [{ uin, nickname, time, online, yellow, supervip, mod, src, flag }], has_more, next_cursor, modvisitcount, calvisitcount, qzone_vip }", []ParamDoc{{Name: "type", Type: "string", Desc: "访客类型：normal 看过我的，blocked 被挡访客（黄钻专属），默认 normal"}, {Name: "pos", Type: "integer", Desc: "起始位置，默认 0"}, {Name: "num", Type: "integer", Desc: "条数，默认 20，上限 100"}, {Name: "mask", Type: "integer", Desc: "来源过滤位掩码，默认 2"}, {Name: "mod", Type: "integer", Desc: "访问模块维度，默认 0"}, {Name: "clear", Type: "integer", Desc: "是否清除未读标记，默认 0"}, {Name: "fupdate", Type: "integer", Desc: "是否强制刷新，默认 1"}, {Name: "cursor", Type: "string", Desc: "翻页游标"}}},
		{"get_qzone_blocked_visitors", "获取被挡访客（黄钻专属）", "{ total, today_count, visitors: [{ uin, nickname, time, online, yellow, supervip, mod, src, flag }], has_more, next_cursor, modvisitcount, calvisitcount, qzone_vip }", []ParamDoc{{Name: "pos", Type: "integer", Desc: "起始位置，默认 0"}, {Name: "num", Type: "integer", Desc: "条数，默认 20，上限 100"}, {Name: "mod", Type: "integer", Desc: "访问模块维度，默认 0"}, {Name: "clear", Type: "integer", Desc: "是否清除未读标记，默认 0"}, {Name: "fupdate", Type: "integer", Desc: "是否强制刷新，默认 1"}, {Name: "cursor", Type: "string", Desc: "翻页游标"}}},
		{"get_cookies", "获取指定域名的 Cookies（默认 QQ 空间）", "{ cookies, bkn }", []ParamDoc{{Name: "domain", Type: "string", Desc: "域名或 URL，默认 qzone.qq.com；其他域名读取 QQ 会话 Cookies，不回退 QQ 空间"}}},
	} {
		d := d
		defs = append(defs, def{doc: Doc{Name: d.name, Category: "QQ空间", Summary: d.summary, Params: d.params, Returns: d.returns}, run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult { return run(ctx, p, d.name) }})
	}
	return defs
}

func strconvFormat(v int64) string { return fmt.Sprintf("%d", v) }

// normalizeCookieDomain turns a bare host, wildcard suffix, or full URL into a
// lowercase hostname. An empty input selects the legacy Qzone domain.
func normalizeCookieDomain(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "qzone.qq.com", nil
	}
	var host string
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil || u.Hostname() == "" {
			return "", fmt.Errorf("invalid domain %q", raw)
		}
		host = u.Hostname()
	} else {
		u, err := url.Parse("//" + raw)
		if err != nil || u.Hostname() == "" {
			return "", fmt.Errorf("invalid domain %q", raw)
		}
		host = u.Hostname()
	}
	host = strings.ToLower(host)
	host = strings.TrimPrefix(host, "*.")
	host = strings.TrimPrefix(host, ".")
	host = strings.TrimSuffix(host, ".")
	if host == "" || strings.ContainsAny(host, " \t\r\n") {
		return "", fmt.Errorf("invalid domain %q", raw)
	}
	return host, nil
}

func parseCookieLine(line string) map[string]string {
	out := map[string]string{}
	for _, part := range strings.Split(line, ";") {
		name, val, ok := strings.Cut(strings.TrimSpace(part), "=")
		name = strings.TrimSpace(name)
		if !ok || name == "" {
			continue
		}
		out[name] = strings.TrimSpace(val)
	}
	return out
}

func formatCookieMap(m map[string]string) string {
	names := make([]string, 0, len(m))
	for name, val := range m {
		if name != "" && val != "" {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	parts := make([]string, 0, len(names))
	for _, name := range names {
		parts = append(parts, name+"="+m[name])
	}
	return strings.Join(parts, "; ")
}

func cookieBKN(m map[string]string) string {
	key := m["p_skey"]
	if key == "" {
		key = m["skey"]
	}
	if key == "" {
		return "0"
	}
	return fmt.Sprintf("%d", qzone.Credential{PSKey: key}.BKN())
}
