package main

import (
	"encoding/json"
	"testing"
)

func TestFlattenProfileUsesCommonExtQQLevel(t *testing.T) {
	picked := map[string]any{
		"uid": "u_test", "uin": "10002",
		"coreInfo": map[string]any{"nick": "bob", "remark": "rm"},
		"baseInfo": map[string]any{"qid": "q", "longNick": "ln", "sex": json.Number("1"), "age": json.Number("24")},
		"vasInfo":  map[string]any{"vipFlag": true, "svipFlag": true, "yearVipFlag": true, "vipLevel": json.Number("5")},
		"commonExt": map[string]any{
			"country": "CN", "province": "ZJ", "city": "HZ", "regTime": json.Number("1500000000"),
			"qqLevel": map[string]any{"crownNum": json.Number("1"), "sunNum": json.Number("2")},
		},
		"qqLevel": map[string]any{"crownNum": json.Number("0"), "sunNum": json.Number("0")},
	}
	out := flattenProfile(picked)
	if out["level"] != int32(96) || out["qq_level"] != int32(96) || out["qqLevel"] != int32(96) {
		t.Fatalf("level fallback failed: %+v", out)
	}
	if out["is_qq_vip"] != true || out["is_vip"] != true || out["vip_level"] != int32(5) {
		t.Fatalf("vip fields: %+v", out)
	}
	if out["country"] != "CN" || out["province"] != "ZJ" || out["city"] != "HZ" {
		t.Fatalf("location fields: %+v", out)
	}
	if out["uid"] != "u_test" || out["qid"] != "q" || out["reg_time"] != int64(1500000000) {
		t.Fatalf("identity fields: %+v", out)
	}
}

func TestProfileDetailsCacheHitIsNonBlocking(t *testing.T) {
	a := &friendAtom{}
	a.detailCache.Store("u_x", detailCacheEntry{value: map[string]any{"uid": "u_x"}, exp: 1 << 60})
	res, err := a.profileDetails(json.RawMessage(`[["u_x"],0]`))
	if err != nil {
		t.Fatalf("profileDetails: %v", err)
	}
	arr, _ := res.([]any)
	if len(arr) != 1 {
		t.Fatalf("cached entries=%d want 1", len(arr))
	}
	out, err := a.profileDetails(json.RawMessage(`[["u_missing"],0]`))
	if err != nil {
		t.Fatalf("profileDetails miss: %v", err)
	}
	if arr, _ := out.([]any); len(arr) != 0 {
		t.Fatalf("miss must return empty without native call, got %d", len(arr))
	}
}

func TestLoginDaysCacheHitIsNonBlocking(t *testing.T) {
	a := &friendAtom{}
	a.loginCache.Store("10002", loginCacheEntry{days: 77, exp: 1 << 60})
	res, err := a.loginDays(json.RawMessage(`[["10002","10003"]]`))
	if err != nil {
		t.Fatalf("loginDays: %v", err)
	}
	m, _ := res.(map[string]any)
	if m["10002"] != int32(77) {
		t.Fatalf("cached login days: %+v", m)
	}
	if _, exists := m["10003"]; exists {
		t.Fatalf("uncached uid must not be fabricated: %+v", m)
	}
}

func TestGroupDetailsCacheHitIsNonBlocking(t *testing.T) {
	a := &groupAtom{}
	a.gdetailCache.Store("30001", gdetailEntry{
		value: map[string]any{
			"groupCreateTime": float64(1700000000), "groupGrade": float64(4),
			"groupMemo": "m", "richFingerMemo": "d", "shutUpAllTimestamp": float64(0),
		},
		exp: 1 << 60,
	})
	res, err := a.groupDetails(json.RawMessage(`[["30001","30002"]]`))
	if err != nil {
		t.Fatalf("groupDetails: %v", err)
	}
	m, _ := res.(map[string]any)
	if _, ok := m["30001"]; !ok {
		t.Fatalf("cached group missing: %+v", m)
	}
	if _, ok := m["30002"]; ok {
		t.Fatalf("uncached group must not be fabricated: %+v", m)
	}
}

func TestLoginDaysJSONExtraction(t *testing.T) {
	js := `{"msg_rsp_basic_info":{"rpt_msg_basic_info":[{"uint64_uin":10002,"uint32_login_days":321}]}}`
	raw := pbStr(4, js)
	if got := loginDaysJSON(raw); got != js {
		t.Fatalf("raw extraction: %q", got)
	}
	env := pbStr(1, "x")
	env = append(env, pbBytes(4, raw)...)
	if got := loginDaysJSON(env); got != js {
		t.Fatalf("envelope extraction: %q", got)
	}
}
