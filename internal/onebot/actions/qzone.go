package actions

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"obrt/internal/model"
	"obrt/internal/onebot/actionkit"
	"obrt/internal/qzone"
)

type qzoneDeps interface{ QzoneProvider() qzone.Provider }

func qzoneActions(deps Deps) []def {
	run := func(ctx context.Context, p map[string]json.RawMessage, action string) model.ActionResult {
		b := actionkit.New(p)
		str := func(k string, required bool) string {
			v, _ := b.Str(k)
			if required && v == "" {
				b.Required(k)
			}
			return strings.TrimSpace(v)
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
		var err error
		switch action {
		case "get_qzone_msg_list":
			u := str("uin", false)
			if u == "" {
				u = self
			}
			pos := int(integer("pos", 0))
			n := int(integer("num", 20))
			if pos < 0 || n < 1 || n > 100 {
				return model.Fail(model.RetBadRequest, "pos must be non-negative and num in 1..100")
			}
			res, err = q.List(ctx, u, pos, n)
		case "get_qzone_msg_detail":
			u := str("uin", false)
			if u == "" {
				u = self
			}
			tid := str("tid", true)
			res, err = q.Detail(ctx, u, tid, int(integer("num", 20)))
		case "get_qzone_profile":
			u := str("uin", false)
			if u == "" {
				u = self
			}
			res, err = q.Profile(ctx, u)
		case "send_qzone_msg":
			content := str("content", true)
			right := int(integer("ugc_right", 64))
			res, err = q.PublishText(ctx, content, right, list("target_uins"))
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
		case "comment_qzone":
			u := str("host_uin", true)
			tid := str("tid", true)
			content := str("content", true)
			rv := str("richval", false)
			res, err = q.Comment(ctx, u, tid, content, rv)
		case "reply_qzone_comment":
			u := str("host_uin", true)
			tid := str("tid", true)
			content := str("content", true)
			cid := str("comment_id", true)
			cu := str("comment_uin", true)
			var to struct {
				UIN  string `json:"uin"`
				Name string `json:"name"`
			}
			if b.Has("reply_to") {
				_ = json.Unmarshal(p["reply_to"], &to)
			}
			res, err = q.Reply(ctx, u, tid, content, cid, cu, to.Name)
		case "set_qzone_msg_right":
			tid := str("tid", true)
			right := int(integer("ugc_right", 1))
			res, err = q.Rights(ctx, tid, right, list("target_uins"))
		case "get_cookies":
			cookies, bkn, cerr := q.CookieString(ctx)
			if cerr != nil {
				return model.Fail(model.RetFailed, "qzone get_cookies: %v", cerr)
			}
			return model.OK(map[string]any{"cookies": cookies, "bkn": bkn})
		}
		if b.Failed() {
			return model.Fail(model.RetBadRequest, "%s", b.Error())
		}
		if err != nil {
			return model.Fail(model.RetFailed, "qzone %s: %v", action, err)
		}
		return model.OK(res.Raw)
	}
	defs := []def{}
	for _, d := range []struct {
		name, summary string
		params        []ParamDoc
	}{
		{"get_qzone_msg_list", "获取说说列表", []ParamDoc{{Name: "uin", Type: "string", Desc: "QQ 号，不填使用当前账号"}, {Name: "pos", Type: "integer", Desc: "起始位置，默认 0"}, {Name: "num", Type: "integer", Desc: "条数，默认 20，上限 100"}}},
		{"get_qzone_msg_detail", "获取说说详情", []ParamDoc{{Name: "uin", Type: "string", Desc: "QQ 号，不填使用当前账号"}, {Name: "tid", Type: "string", Required: true, Desc: "说说 ID"}, {Name: "num", Type: "integer", Desc: "评论条数，默认 20"}}},
		{"get_qzone_profile", "获取 QQ 空间资料", []ParamDoc{{Name: "uin", Type: "string", Desc: "QQ 号，不填使用当前账号"}}},
		{"send_qzone_msg", "发表文字说说，默认仅自己可见", []ParamDoc{{Name: "content", Type: "string", Required: true, Desc: "说说内容"}, {Name: "ugc_right", Type: "integer", Desc: "可见范围，1 所有人，4 好友，64 仅自己可见"}, {Name: "target_uins", Type: "string[]", Desc: "部分可见时的 QQ 号列表"}}},
		{"send_qzone_msg_full", "发表带图片的说说", []ParamDoc{{Name: "content", Type: "string", Required: true, Desc: "说说内容"}, {Name: "richvals", Type: "string[]", Desc: "上传图片返回的 richval 列表"}, {Name: "ugc_right", Type: "integer", Desc: "可见范围，默认仅自己可见"}}},
		{"upload_qzone_image", "上传 QQ 空间图片", []ParamDoc{{Name: "file", Type: "string", Required: true, Desc: "本地路径、Base64、Data URI 或 HTTP 地址"}}},
		{"delete_qzone_msg", "删除说说", []ParamDoc{{Name: "tid", Type: "string", Required: true, Desc: "说说 ID"}}},
		{"set_qzone_like", "给说说点赞或取消点赞", []ParamDoc{{Name: "target_uin", Type: "string", Required: true, Desc: "说说作者 QQ 号"}, {Name: "tid", Type: "string", Required: true, Desc: "说说 ID"}, {Name: "like", Type: "boolean", Desc: "是否点赞，默认 true"}, {Name: "abstime", Type: "integer", Desc: "说说发布时间，秒级时间戳"}}},
		{"comment_qzone", "评论说说", []ParamDoc{{Name: "host_uin", Type: "string", Required: true, Desc: "说说作者 QQ 号"}, {Name: "tid", Type: "string", Required: true, Desc: "说说 ID"}, {Name: "content", Type: "string", Required: true, Desc: "评论内容"}, {Name: "richval", Type: "string", Desc: "图片评论 richval"}}},
		{"reply_qzone_comment", "回复说说评论", []ParamDoc{{Name: "host_uin", Type: "string", Required: true, Desc: "说说作者 QQ 号"}, {Name: "tid", Type: "string", Required: true, Desc: "说说 ID"}, {Name: "content", Type: "string", Required: true, Desc: "回复内容"}, {Name: "comment_id", Type: "string", Required: true, Desc: "评论 ID"}, {Name: "comment_uin", Type: "string", Required: true, Desc: "被回复者 QQ 号"}}},
		{"set_qzone_msg_right", "修改说说可见范围", []ParamDoc{{Name: "tid", Type: "string", Required: true, Desc: "说说 ID"}, {Name: "ugc_right", Type: "integer", Required: true, Desc: "可见范围"}, {Name: "target_uins", Type: "string[]", Desc: "部分可见或不可见时的 QQ 号列表"}}},
		{"get_cookies", "获取 QQ 空间登录 Cookies", []ParamDoc{{Name: "domain", Type: "string", Desc: "域名，默认 qzone.qq.com"}}},
	} {
		d := d
		defs = append(defs, def{doc: Doc{Name: d.name, Category: "QQ空间", Summary: d.summary, Params: d.params}, run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult { return run(ctx, p, d.name) }})
	}
	return defs
}

func strconvFormat(v int64) string { return fmt.Sprintf("%d", v) }
