package actions

import (
	"strings"
	"testing"
)

func TestQZoneDocsListReturnFields(t *testing.T) {
	want := map[string][]string{
		"get_qzone_msg_list":         {"msglist", "tid", "comment_num"},
		"get_qzone_msg_detail":       {"comments", "comment_id", "uin"},
		"get_qzone_profile":          {"name", "description", "avatar", "signature", "uin"},
		"send_qzone_msg":             {"tid", "time"},
		"send_qzone_msg_full":        {"t1_tid", "t1_time"},
		"upload_qzone_image":         {"url", "richval", "pic_id"},
		"delete_qzone_msg":           {"code", "message"},
		"set_qzone_like":             {"code", "message"},
		"like_qzone":                 {"code", "message"},
		"unlike_qzone":               {"code", "message"},
		"comment_qzone":              {"comment_id", "parent_comment_id", "parent_comment_uin"},
		"reply_qzone_comment":        {"comment_id", "parent_comment_id", "parent_comment_uin"},
		"set_qzone_msg_right":        {"tid", "ugc_right", "target_uins", "confirmed"},
		"get_qzone_feeds":            {"feeds", "has_more", "next_cursor"},
		"get_qzone_home_feeds":       {"feeds", "has_more", "next_cursor"},
		"get_qzone_public_feeds":     {"feeds", "has_more", "next_cursor"},
		"get_qzone_visitors":         {"visitors", "total", "today_count", "next_cursor"},
		"get_qzone_blocked_visitors": {"visitors", "total", "today_count", "next_cursor"},
		"get_cookies":                {"cookies", "bkn"},
	}
	seen := 0
	for _, d := range DescribeAll() {
		if d.Category != "QQ空间" {
			continue
		}
		fields, ok := want[d.Name]
		if !ok {
			t.Errorf("unexpected QQ空间 action in docs: %s", d.Name)
			continue
		}
		seen++
		if strings.TrimSpace(d.Returns) == "" || d.Returns == "-" {
			t.Errorf("%s has empty Returns", d.Name)
			continue
		}
		for _, f := range fields {
			if !strings.Contains(d.Returns, f) {
				t.Errorf("%s Returns %q missing field %q", d.Name, d.Returns, f)
			}
		}
	}
	if seen != len(want) {
		t.Fatalf("QQ空间 docs seen=%d want=%d", seen, len(want))
	}
}
