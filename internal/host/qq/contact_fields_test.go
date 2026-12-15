package qq

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
)

type afCall struct {
	action string
	params []json.RawMessage
}

func afBridge(t *testing.T, routes map[string]any) (*Service, *[]afCall, *sync.Mutex) {
	t.Helper()
	hostProfileCache.Range(func(k, _ any) bool {
		hostProfileCache.Delete(k)
		return true
	})
	loginDaysCache.Range(func(k, _ any) bool {
		loginDaysCache.Delete(k)
		return true
	})
	groupDetailCache.Range(func(k, _ any) bool {
		groupDetailCache.Delete(k)
		return true
	})
	var mu sync.Mutex
	var calls []afCall
	svc := startFakeBridge(t, func(action string, params []json.RawMessage) any {
		mu.Lock()
		calls = append(calls, afCall{action: action, params: params})
		mu.Unlock()
		if v, ok := routes[action]; ok {
			return v
		}
		return nil
	})
	return svc, &calls, &mu
}

func afCallParams(calls *[]afCall, mu *sync.Mutex, action string) [][]json.RawMessage {
	mu.Lock()
	defer mu.Unlock()
	var out [][]json.RawMessage
	for _, c := range *calls {
		if c.action == action {
			out = append(out, c.params)
		}
	}
	return out
}

func afProfileValue(uid, uin string) map[string]any {
	return map[string]any{
		"uid": uid, "uin": uin,
		"coreInfo": map[string]any{"uid": uid, "uin": uin, "nick": "bob", "remark": "rm"},
		"baseInfo": map[string]any{
			"qid": "q1", "longNick": "ln",
			"birthday_year": 2001, "birthday_month": 2, "birthday_day": 3,
			"age": 24, "sex": 1, "eMail": "a@b", "phoneNum": "1", "categoryId": 0,
		},
		"vasInfo": map[string]any{
			"vipFlag": true, "yearVipFlag": true, "svipFlag": true, "vipLevel": 5,
			"privilegeIcon": map[string]any{"jump_url": "j", "open": []any{}, "closed": []any{}},
		},
		"commonExt": map[string]any{
			"country": "CN", "province": "ZJ", "city": "HZ", "regTime": 123,
			"qqLevel": map[string]any{"crownNum": 1},
		},
		"qqLevel":   map[string]any{"crownNum": 2},
		"loginDays": 12,
	}
}

func TestFriendOptionsDecodesNativeProfile(t *testing.T) {
	svc, calls, mu := afBridge(t, map[string]any{
		"buddyList": map[string]any{
			"result":    0,
			"buddyUids": []string{"u_b"},
			"categories": []map[string]any{
				{"id": 1, "name": "grp", "uids": []string{"u_b"}},
			},
		},
		"profileDetails": []map[string]any{
			{"key": "u_b", "value": afProfileValue("u_b", "10002")},
		},
		"loginDays": map[string]any{"10002": 77},
	})

	list, err := svc.FriendsOptions(context.Background(), false, true)
	if err != nil {
		t.Fatalf("FriendsOptions: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("friends len=%d", len(list))
	}
	f := list[0]
	if f.UIN != 10002 || f.Nickname != "bob" || f.Remark != "rm" {
		t.Fatalf("base fields: %+v", f)
	}
	if f.CategoryID != 1 || f.CategoryName != "grp" {
		t.Fatalf("category: %+v", f)
	}
	if f.Qid != "q1" || f.LongNick != "ln" || f.Sex != "male" || f.Age != 24 {
		t.Fatalf("profile fields: %+v", f)
	}
	if f.BirthdayYear != 2001 || f.BirthdayMonth != 2 || f.BirthdayDay != 3 {
		t.Fatalf("birthday: %+v", f)
	}
	if f.Country != "CN" || f.Province != "ZJ" || f.City != "HZ" {
		t.Fatalf("location: %+v", f)
	}
	if !f.IsQQVip || !f.IsVip || !f.IsYearsVip || f.VipLevel != 5 {
		t.Fatalf("vip: %+v", f)
	}
	if f.Level != 64 {
		t.Fatalf("level=%d want 64", f.Level)
	}
	if f.PrivilegeIcons["jump_url"] != "j" {
		t.Fatalf("privilege icons: %+v", f.PrivilegeIcons)
	}
	if f.LoginDays != 77 {
		t.Fatalf("login days=%d want 77", f.LoginDays)
	}
	args := afCallParams(calls, mu, "buddyList")
	if len(args) != 1 || !boolArg(t, args[0][0]) {
		t.Fatalf("buddyList no_cache arg: %s", rawJSON(args[0]))
	}
	pd := afCallParams(calls, mu, "profileDetails")
	if len(pd) != 1 {
		t.Fatalf("profileDetails calls=%d", len(pd))
	}
	var src int
	if err := json.Unmarshal(pd[0][1], &src); err != nil || src != 1 {
		t.Fatalf("profileDetails source=%s err=%v", pd[0][1], err)
	}
}

func TestFriendsWithCategoryAddsCamelFields(t *testing.T) {
	svc, _, _ := afBridge(t, map[string]any{
		"friendsWithCategory": map[string]any{
			"result": 0,
			"categories": []map[string]any{
				{"id": 1, "name": "默认分组", "count": 2, "uids": []string{"u_b"}},
			},
		},
		"profileDetails": []map[string]any{
			{"key": "u_b", "value": afProfileValue("u_b", "10002")},
		},
		"loginDays": map[string]any{"10002": 55},
	})

	got, err := svc.FriendsWithCategory(context.Background())
	if err != nil {
		t.Fatalf("FriendsWithCategory: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("categories=%d", len(got))
	}
	cat := got[0]
	if cat["categoryId"] != int64(1) || cat["categoryName"] != "默认分组" || cat["categoryMbCount"] != 2 {
		t.Fatalf("camel category: %#v", cat)
	}
	buddies, ok := cat["buddyList"].([]map[string]any)
	if !ok || len(buddies) != 1 {
		t.Fatalf("buddyList: %#v", cat["buddyList"])
	}
	b := buddies[0]
	if b["user_id"] != int64(10002) || b["qid"] != "q1" || b["sex"] != "male" ||
		b["level"] != int32(64) || b["country"] != "CN" || b["login_days"] != int32(55) {
		t.Fatalf("buddy profile: %#v", b)
	}
}

func TestGroupMemberDecodesNativeExtras(t *testing.T) {
	svc, _, _ := afBridge(t, map[string]any{
		"groupMembers": map[string]any{
			"errCode": 0,
			"members": []map[string]any{{
				"uid": "u_b", "uin": "10002", "nick": "bob", "cardName": "c",
				"sex": "1", "age": 24, "memberLevel": 5, "joinTime": 1, "lastSpeakTime": 2,
				"role": 2, "shutUpTime": 99, "isRobot": true, "qqLevel": 42, "qage": 7,
				"specialTitle": "t", "country": "CN", "province": "P", "city": "C",
			}},
		},
		"profileDetails": []map[string]any{
			{"key": "u_b", "value": map[string]any{
				"uid": "u_b", "uin": "10002",
				"commonExt": map[string]any{
					"country": "CN", "province": "P", "city": "C", "regTime": 1500000000,
					"qqLevel": map[string]any{"crownNum": 1, "sunNum": 2},
				},
			}},
		},
	})
	list, err := svc.GroupMembers(context.Background(), 30001, false)
	if err != nil {
		t.Fatalf("GroupMembers: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("members=%d", len(list))
	}
	m := list[0]
	if !m.IsRobot || m.ShutUp != 99 || m.QQLevel != 96 || m.Qage == 0 {
		t.Fatalf("member extras: %+v", m)
	}
}

func TestGroupListDecodesNativeExtras(t *testing.T) {
	svc, calls, mu := afBridge(t, map[string]any{
		"groupList": map[string]any{
			"groups": []map[string]any{{
				"groupCode": "30001", "groupName": "g", "memberCount": 5, "maxMember": 200,
				"remarkName": "r",
			}},
		},
		"groupDetails": map[string]any{
			"30001": map[string]any{
				"groupCreateTime": 1700000000, "groupGrade": 4,
				"groupMemo": "memo", "richFingerMemo": "desc", "shutUpAllTimestamp": 123,
			},
		},
	})
	list, err := svc.Groups(context.Background(), false)
	if err != nil {
		t.Fatalf("Groups: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("groups=%d", len(list))
	}
	g := list[0]
	if g.CreateTime != 1700000000 || g.GroupLevel != 4 || g.GroupMemo != "memo" ||
		g.GroupDescription != "desc" || g.GroupAllShut != -1 {
		t.Fatalf("group extras: %+v", g)
	}
	if got := afCallParams(calls, mu, "groupDetails"); len(got) != 1 {
		t.Fatalf("groupDetails calls=%d", len(got))
	}
}

func TestStrangerProfileDecodesNativeExtras(t *testing.T) {
	svc, _, _ := afBridge(t, map[string]any{
		"strangerProfile": map[string]any{
			"uid": "u_***********_1000000003", "uin": "10003", "nick": "alice", "sex": 2, "age": 23,
			"qid": "q", "remark": "r", "long_nick": "ln", "qq_level": 0,
			"reg_time": 1500000000, "birthday_year": 2000, "birthday_month": 2,
			"birthday_day": 3, "is_qq_vip": false, "is_vip": false, "is_years_vip": false,
			"vip_level": 0, "country": "CN", "province": "P", "city": "C",
		},
		"uidFromConverter": "u_real",
		"profileDetails": []map[string]any{
			{"key": "u_real", "value": map[string]any{
				"uid": "u_real", "uin": "10003",
				"coreInfo": map[string]any{"nick": "alice", "remark": "r"},
				"baseInfo": map[string]any{"qid": "q", "longNick": "ln"},
				"vasInfo": map[string]any{
					"vipFlag": true, "svipFlag": true, "yearVipFlag": true, "vipLevel": 6,
				},
				"commonExt": map[string]any{
					"country": "CN", "province": "P", "city": "C", "regTime": 1500000000,
					"qqLevel": map[string]any{"crownNum": 1, "sunNum": 2},
				},
			}},
		},
	})
	p, err := svc.StrangerProfile(context.Background(), 10003)
	if err != nil {
		t.Fatalf("StrangerProfile: %v", err)
	}
	if p.UID != "u_real" || p.Qid != "q" || p.LongNick != "ln" || p.QQLevel != 96 || p.RegTime != 1500000000 {
		t.Fatalf("stranger extras: %+v", p)
	}
	if p.BirthdayYear != 2000 || p.BirthdayMonth != 2 || p.BirthdayDay != 3 ||
		!p.IsQQVip || !p.IsVip || !p.IsYearsVip || p.VipLevel != 6 {
		t.Fatalf("stranger flags: %+v", p)
	}
}

func TestDeleteFriendBlockForwardsFlag(t *testing.T) {
	svc, calls, mu := afBridge(t, map[string]any{"friendDelete": map[string]any{"result": 0, "errMsg": ""}})
	if err := svc.DeleteFriendBlock(context.Background(), 0, "u_b", true); err != nil {
		t.Fatalf("DeleteFriendBlock: %v", err)
	}
	del := afCallParams(calls, mu, "friendDelete")
	if len(del) != 1 || strArg(t, del[0][0]) != "u_b" || !boolArg(t, del[0][1]) {
		t.Fatalf("friendDelete args: %s", rawJSON(del[0]))
	}
}
