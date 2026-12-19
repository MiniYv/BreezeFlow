package qzone

import "testing"

func TestNormalizeVisitorsFields(t *testing.T) {
	raw := map[string]any{
		"code": float64(0),
		"data": map[string]any{
			"qzone_vip": float64(1),
			"items": []any{
				map[string]any{
					"uin":      float64(10002),
					"name":     "alice",
					"time":     float64(1700000000),
					"online":   float64(1),
					"yellow":   float64(1),
					"supervip": float64(0),
					"mod":      float64(0),
					"src":      float64(2),
					"flag":     float64(0),
				},
			},
			"modvisitcount": []any{
				map[string]any{"mod": float64(0), "todaycount": float64(8), "totalcount": float64(2975)},
			},
			"calvisitcount": []any{float64(0), float64(58), float64(90)},
			"totalcount":    float64(2975),
		},
	}
	out, qzoneVip := NormalizeVisitors(Response{Raw: raw}, false)
	if qzoneVip != 1 {
		t.Fatalf("qzone_vip=%d", qzoneVip)
	}
	if out["qzone_vip"] != int64(1) {
		t.Fatalf("out[qzone_vip]=%v", out["qzone_vip"])
	}
	if out["total"] != int64(2975) {
		t.Fatalf("total=%v", out["total"])
	}
	if out["today_count"] != int64(8) {
		t.Fatalf("today_count=%v", out["today_count"])
	}
	visitors, ok := out["visitors"].([]map[string]any)
	if !ok || len(visitors) != 1 {
		t.Fatalf("visitors=%v", out["visitors"])
	}
	v := visitors[0]
	if v["uin"] != "10002" || v["nickname"] != "alice" || v["time"] != int64(1700000000) ||
		v["online"] != int64(1) || v["yellow"] != int64(1) || v["supervip"] != int64(0) ||
		v["mod"] != int64(0) || v["src"] != int64(2) || v["flag"] != int64(0) {
		t.Fatalf("visitor fields=%v", v)
	}
	cal, ok := out["calvisitcount"].([]int64)
	if !ok || len(cal) != 3 {
		t.Fatalf("calvisitcount=%v", out["calvisitcount"])
	}
}

func TestNormalizeVisitorsNoVipMeansRejectBlocked(t *testing.T) {
	// A non-vip account querying the blocked list gets an empty items array with
	// code 0; qzone_vip must be 0 so the action layer can reject it.
	raw := map[string]any{"code": float64(0), "data": map[string]any{"qzone_vip": float64(0), "items": []any{}}}
	_, qzoneVip := NormalizeVisitors(Response{Raw: raw}, true)
	if qzoneVip != 0 {
		t.Fatal("qzone_vip=0 should let the caller reject blocked visitors")
	}
}

func TestNormalizeFriendFeedsFields(t *testing.T) {
	raw := map[string]any{
		"code": float64(0),
		"data": map[string]any{
			"main": map[string]any{"hasMoreFeeds": true, "externparam": "cur-1"},
			"data": []any{
				map[string]any{
					"uin": float64(10001), "nickname": "bob", "abstime": float64(1700000000),
					"appid": float64(311), "key": "unikey",
					"html":    `<div class="f-info">hello</div><i name="feed_data" data-tid="feed-1"></i><a class="img-item" data-originurl="https://x/u3"></a>`,
					"likecnt": "10", "commentcnt": "3",
				},
			},
		},
	}
	out := NormalizeFriendFeeds(Response{Raw: raw})
	feeds, ok := out["feeds"].([]map[string]any)
	if !ok || len(feeds) != 1 {
		t.Fatalf("feeds=%v", out["feeds"])
	}
	f := feeds[0]
	if f["uin"] != int64(10001) || f["tid"] != "feed-1" || f["content"] != "hello" ||
		f["time"] != int64(1700000000) ||
		f["comment_count"] != int64(3) || f["like_count"] != int64(10) ||
		f["nickname"] != "bob" || f["appid"] != int64(311) || f["key"] != "unikey" {
		t.Fatalf("feed fields=%v", f)
	}
	imgs, ok := f["images"].([]string)
	if !ok || len(imgs) != 1 || imgs[0] != "https://x/u3" {
		t.Fatalf("images=%v", f["images"])
	}
	if out["has_more"] != true || out["next_cursor"] != "cur-1" {
		t.Fatalf("paging=%v %v", out["has_more"], out["next_cursor"])
	}
}

func TestNormalizeFriendFeedsEmptyIsArray(t *testing.T) {
	out := NormalizeFriendFeeds(Response{Raw: map[string]any{"code": float64(0), "data": map[string]any{}}})
	feeds, ok := out["feeds"].([]map[string]any)
	if !ok || len(feeds) != 0 {
		t.Fatalf("empty feeds should be []: %v", out["feeds"])
	}
	if out["has_more"] != false {
		t.Fatalf("has_more default=%v", out["has_more"])
	}
}

func TestNormalizeCellFeedsKeepsCells(t *testing.T) {
	raw := map[string]any{
		"retcode": float64(0),
		"data": map[string]any{
			"feeds": []any{
				map[string]any{"feed": map[string]any{"cell_common": map[string]any{"feed_id": "x"}}},
			},
			"has_more":    true,
			"attach_info": "next",
		},
	}
	out := NormalizeCellFeeds(Response{Raw: raw})
	feeds, ok := out["feeds"].([]any)
	if !ok || len(feeds) != 1 {
		t.Fatalf("feeds=%v", out["feeds"])
	}
	cell, ok := feeds[0].(map[string]any)
	if !ok || cell["cell_common"] == nil {
		t.Fatalf("cell=%v", feeds[0])
	}
	if out["has_more"] != true || out["next_cursor"] != "next" {
		t.Fatalf("paging=%v %v", out["has_more"], out["next_cursor"])
	}
}
