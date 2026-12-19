package api

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"obrt/internal/model"
	"obrt/internal/onebot/actions"
)

// afHost answers the contact actions with every new field populated and records
// the parameters that reached the host.
type afHost struct {
	friend        model.Friend
	group         model.Group
	member        model.GroupMember
	stranger      model.StrangerInfo
	categories    []map[string]any
	withProfile   []bool
	noCache       []bool
	groupForce    []bool
	memberForce   []bool
	deleteBlock   []bool
	deleteUserID  int64
	deleteUID     string
	oldDeleteCall int
}

func (h *afHost) SelfID() int64             { return 10001 }
func (h *afHost) Identity() (int64, string) { return 10001, "tester" }
func (h *afHost) Runtime() (bool, bool, int64) {
	return true, true, 1
}
func (h *afHost) Send(context.Context, model.SendRequest) (model.SendResult, error) {
	return model.SendResult{}, nil
}
func (h *afHost) SendForward(context.Context, model.ForwardRequest) (model.SendResult, error) {
	return model.SendResult{}, nil
}
func (h *afHost) Delete(context.Context, model.DeleteRequest) error { return nil }
func (h *afHost) Poke(context.Context, model.PokeRequest) error     { return nil }
func (h *afHost) Like(context.Context, model.LikeRequest) (model.LikeResult, error) {
	return model.LikeResult{}, nil
}
func (h *afHost) ReplyTarget(int32) (int64, bool)                 { return 0, false }
func (h *afHost) UserNick(context.Context, int64) (string, error) { return "", nil }

func (h *afHost) Friends(context.Context) ([]model.Friend, error) {
	return []model.Friend{h.friend}, nil
}

func (h *afHost) FriendsWithOptions(_ context.Context, withProfile, noCache bool) ([]model.Friend, error) {
	h.withProfile = append(h.withProfile, withProfile)
	h.noCache = append(h.noCache, noCache)
	return []model.Friend{h.friend}, nil
}

func (h *afHost) Groups(_ context.Context, force bool) ([]model.Group, error) {
	h.groupForce = append(h.groupForce, force)
	return []model.Group{h.group}, nil
}

func (h *afHost) GroupMembers(_ context.Context, _ int64, force bool) ([]model.GroupMember, error) {
	h.memberForce = append(h.memberForce, force)
	return []model.GroupMember{h.member}, nil
}

func (h *afHost) GroupMember(_ context.Context, _, _ int64, force bool) (model.GroupMember, error) {
	h.memberForce = append(h.memberForce, force)
	return h.member, nil
}

func (h *afHost) StrangerInfo(context.Context, int64) (model.StrangerInfo, error) {
	return h.stranger, nil
}

func (h *afHost) KickMember(context.Context, int64, int64, bool) error { return nil }
func (h *afHost) BanMember(context.Context, int64, int64, int32) error { return nil }
func (h *afHost) WholeBan(context.Context, int64, bool) error          { return nil }
func (h *afHost) RenameGroup(context.Context, int64, string) error     { return nil }
func (h *afHost) SetMemberCard(context.Context, int64, int64, string) error {
	return nil
}
func (h *afHost) SetGroupAdmin(context.Context, int64, int64, bool) error { return nil }
func (h *afHost) LeaveGroup(context.Context, int64, bool) error           { return nil }
func (h *afHost) HandleGroupRequest(context.Context, string, bool, string) error {
	return nil
}
func (h *afHost) History(context.Context, int64, int) ([]map[string]any, error) {
	return nil, nil
}
func (h *afHost) PrivateHistory(context.Context, int64, int) ([]map[string]any, error) {
	return nil, nil
}
func (h *afHost) Lookup(int32) (model.MessageRecord, bool) { return model.MessageRecord{}, false }
func (h *afHost) FetchForward(context.Context, model.MessageRecord) ([]map[string]any, error) {
	return nil, nil
}
func (h *afHost) MediaURL(string) (string, bool) { return "", false }
func (h *afHost) MessageFormat() string          { return "array" }
func (h *afHost) AppVersion() string             { return "test" }
func (h *afHost) InjectEvent(model.Event)        {}
func (h *afHost) HasAction(string) bool          { return true }

func (h *afHost) HandleFriendRequest(context.Context, string, bool, string) error { return nil }
func (h *afHost) DeleteFriend(_ context.Context, _ int64, _ string) error {
	h.oldDeleteCall++
	return nil
}
func (h *afHost) DeleteFriendBlock(_ context.Context, userID int64, uid string, block bool) error {
	h.deleteBlock = append(h.deleteBlock, block)
	h.deleteUserID = userID
	h.deleteUID = uid
	return nil
}
func (h *afHost) SetFriendRemark(context.Context, int64, string) error { return nil }
func (h *afHost) FriendsWithCategory(context.Context) ([]map[string]any, error) {
	return h.categories, nil
}
func (h *afHost) FriendsWithCategoryProfile(_ context.Context, withProfile bool) ([]map[string]any, error) {
	h.withProfile = append(h.withProfile, withProfile)
	return h.categories, nil
}

func afExec(t *testing.T, host *afHost, action string, params map[string]any) model.ActionResult {
	t.Helper()
	raw := map[string]json.RawMessage{}
	for k, v := range params {
		b, err := json.Marshal(v)
		require.NoError(t, err)
		raw[k] = b
	}
	reg := actions.Build(host)
	entry, ok := reg.Resolve(action)
	require.True(t, ok, "action %s must be registered", action)
	return reg.Execute(context.Background(), entry, raw)
}

func afDocParamNames(t *testing.T, action string) []string {
	t.Helper()
	reg := actions.Build(nil)
	entry, ok := reg.Resolve(action)
	require.True(t, ok)
	out := make([]string, 0, len(entry.Doc.Params))
	for _, p := range entry.Doc.Params {
		out = append(out, p.Name)
	}
	return out
}

func sampleAFHost() *afHost {
	friend := model.Friend{
		UIN: 10002, Nickname: "bob", Remark: "buddy",
		CategoryID: 3, CategoryName: "friends", LongNick: "hello",
		Sex: "male", Age: 24, Level: 42,
		BirthdayYear: 2001, BirthdayMonth: 5, BirthdayDay: 6,
		Country: "CN", Province: "Zhejiang", City: "Hangzhou",
		IsQQVip: true, IsVip: true, IsYearsVip: true, VipLevel: 7,
		PrivilegeIcons: map[string]any{"jump_url": "https://x", "open": []map[string]any{}, "closed": []map[string]any{}},
		Qid:            "bobq", LoginDays: 99,
	}
	friendMap := map[string]any{
		"user_id": int64(10002), "nickname": "bob", "remark": "buddy",
		"category_id": int64(3), "categoryId": int64(3), "categroyName": "friends",
		"long_nick": "hello", "sex": "male", "age": int32(24), "level": int32(42),
		"birthday_year": int32(2001), "birthday_month": int32(5), "birthday_day": int32(6),
		"country": "CN", "province": "Zhejiang", "city": "Hangzhou",
		"is_qq_vip": true, "is_vip": true, "is_years_vip": true, "vip_level": int32(7),
		"privilege_icons": friend.PrivilegeIcons, "qid": "bobq", "login_days": int32(99),
	}
	return &afHost{
		friend: friend,
		group: model.Group{
			Code: 30001, Name: "group", MemberCount: 10, MaxMemberCount: 200, Remark: "r",
			CreateTime: 1700000000, GroupLevel: 5, GroupMemo: "memo",
			GroupDescription: "desc", GroupAllShut: -1,
		},
		member: model.GroupMember{
			UIN: 10002, Nickname: "bob", Card: "bcard", Sex: "male", Age: 24,
			Area: "CN Zhejiang Hangzhou", JoinTime: 100, LastSentTime: 200, Level: "8",
			Role: "admin", Unfriendly: true, Title: "t", TitleExpire: 300, CardChangeable: true,
			IsRobot: true, ShutUpTimestamp: 400, QQLevel: 42, Qage: 6,
		},
		stranger: model.StrangerInfo{
			Nickname: "alice", Sex: "female", Age: 23,
			UID: "u_alice", Qid: "aliceq", Remark: "rm", LongNick: "sign",
			Level: 42, QQLevel: 42, RegTime: 1500000000,
			BirthdayYear: 2000, BirthdayMonth: 2, BirthdayDay: 3,
			Country: "CN", Province: "Guangdong", City: "Shenzhen",
			IsQQVip: true, IsVip: true, IsYearsVip: true, VipLevel: 6,
		},
		categories: []map[string]any{{
			"category_id": int64(3), "category_name": "friends",
			"friends":    []map[string]any{friendMap},
			"categoryId": int64(3), "categoryName": "friends",
			"categoryMbCount": 1, "buddyList": []map[string]any{friendMap},
		}},
	}
}

func TestAFriendListFieldsAndParams(t *testing.T) {
	t.Parallel()
	assert.ElementsMatch(t, []string{"with_profile", "no_cache"}, afDocParamNames(t, "get_friend_list"))

	host := sampleAFHost()
	res := afExec(t, host, "get_friend_list", map[string]any{"with_profile": true, "no_cache": true})
	require.Equal(t, "ok", res.Status, res.Wording)
	require.Equal(t, []bool{true}, host.withProfile)
	require.Equal(t, []bool{true}, host.noCache)

	rows, ok := res.Data.([]map[string]any)
	require.True(t, ok)
	require.Len(t, rows, 1)
	row := rows[0]
	for _, k := range []string{
		"user_id", "nickname", "remark", "category_id", "long_nick", "sex", "age", "level",
		"birthday_year", "birthday_month", "birthday_day", "country", "province", "city",
		"is_qq_vip", "is_vip", "is_years_vip", "vip_level", "privilege_icons", "qid",
		"login_days",
	} {
		_, present := row[k]
		assert.True(t, present, "get_friend_list must expose %s", k)
	}
	assert.Equal(t, int64(10002), row["user_id"])
	assert.Equal(t, "bobq", row["qid"])
	assert.Equal(t, int32(99), row["login_days"])
	assert.Equal(t, int64(3), row["category_id"])
	for _, excluded := range []string{"phone_num", "email", "college", "categoryId", "categroyName"} {
		_, present := row[excluded]
		assert.False(t, present, "get_friend_list must not expose %s", excluded)
	}
}

func TestAFriendsWithCategoryFieldsAndParam(t *testing.T) {
	t.Parallel()
	assert.Contains(t, afDocParamNames(t, "get_friends_with_category"), "with_profile")

	host := sampleAFHost()
	res := afExec(t, host, "get_friends_with_category", map[string]any{"with_profile": true})
	require.Equal(t, "ok", res.Status, res.Wording)
	require.Equal(t, []bool{true}, host.withProfile)

	cats, ok := res.Data.([]map[string]any)
	require.True(t, ok)
	require.Len(t, cats, 1)
	cat := cats[0]
	for _, k := range []string{
		"category_id", "category_name", "friends",
		"categoryId", "categoryName", "categoryMbCount", "buddyList",
	} {
		_, present := cat[k]
		assert.True(t, present, "get_friends_with_category must expose %s", k)
	}
	buddyList, ok := cat["buddyList"].([]map[string]any)
	require.True(t, ok)
	require.Len(t, buddyList, 1)
	assert.Equal(t, "bobq", buddyList[0]["qid"])
	assert.Equal(t, int32(99), buddyList[0]["login_days"])
}

func TestAStrangerInfoFields(t *testing.T) {
	t.Parallel()
	host := sampleAFHost()
	res := afExec(t, host, "get_stranger_info", map[string]any{"user_id": 10003})
	require.Equal(t, "ok", res.Status, res.Wording)
	body, ok := res.Data.(map[string]any)
	require.True(t, ok)
	for _, k := range []string{
		"user_id", "nickname", "sex", "age", "uid", "qid", "remark", "long_nick",
		"level", "qq_level", "qqLevel", "reg_time", "birthday_year", "birthday_month",
		"birthday_day", "country", "province", "city", "is_vip", "is_years_vip", "vip_level", "is_qq_vip",
	} {
		_, present := body[k]
		assert.True(t, present, "get_stranger_info must expose %s", k)
	}
	assert.Equal(t, "u_alice", body["uid"])
	assert.Equal(t, int32(42), body["level"])
	assert.Equal(t, int64(1500000000), body["reg_time"])
	assert.Equal(t, true, body["is_qq_vip"])
	assert.Equal(t, int32(6), body["vip_level"])
	assert.Equal(t, "CN", body["country"])
	assert.Equal(t, "Guangdong", body["province"])
	assert.Equal(t, "Shenzhen", body["city"])
	for _, excluded := range []string{
		"qidian_master_flag", "qidian_crew_flag", "qidian_crew_flag_2", "qidian_enterprise_name",
		"status", "extStatus", "ext_status", "batteryStatus", "customStatus", "customStatusDescInfo",
		"phone_num", "email", "college", "privilege_icons",
	} {
		_, present := body[excluded]
		assert.False(t, present, "get_stranger_info must not expose %s", excluded)
	}
}

func TestAGroupMemberFields(t *testing.T) {
	t.Parallel()
	assert.Contains(t, afDocParamNames(t, "get_group_member_list"), "no_cache")

	host := sampleAFHost()
	res := afExec(t, host, "get_group_member_info", map[string]any{"group_id": 30001, "user_id": 10002})
	require.Equal(t, "ok", res.Status, res.Wording)
	body, ok := res.Data.(map[string]any)
	require.True(t, ok)
	for _, k := range []string{"is_robot", "shut_up_timestamp", "qq_level", "qage"} {
		_, present := body[k]
		assert.True(t, present, "get_group_member_info must expose %s", k)
	}
	assert.Equal(t, true, body["is_robot"])
	assert.Equal(t, int64(400), body["shut_up_timestamp"])
	assert.Equal(t, int32(42), body["qq_level"])
	assert.Equal(t, int32(6), body["qage"])
	for _, excluded := range []string{"qidian_master_flag", "qidian_crew_flag", "qidian_crew_flag_2"} {
		_, present := body[excluded]
		assert.False(t, present, "get_group_member_info must not expose %s", excluded)
	}

	res = afExec(t, host, "get_group_member_list", map[string]any{"group_id": 30001, "no_cache": true})
	require.Equal(t, "ok", res.Status, res.Wording)
	require.Equal(t, []bool{false, true}, host.memberForce)
	rows, ok := res.Data.([]map[string]any)
	require.True(t, ok)
	require.Len(t, rows, 1)
	for _, k := range []string{"is_robot", "shut_up_timestamp", "qq_level", "qage"} {
		_, present := rows[0][k]
		assert.True(t, present, "get_group_member_list must expose %s", k)
	}
}

func TestAGroupListFieldsAndParam(t *testing.T) {
	t.Parallel()
	assert.Contains(t, afDocParamNames(t, "get_group_list"), "no_cache")

	host := sampleAFHost()
	res := afExec(t, host, "get_group_list", map[string]any{"no_cache": true})
	require.Equal(t, "ok", res.Status, res.Wording)
	require.Equal(t, []bool{true}, host.groupForce)
	rows, ok := res.Data.([]map[string]any)
	require.True(t, ok)
	require.Len(t, rows, 1)
	row := rows[0]
	for _, k := range []string{
		"group_id", "group_name", "member_count", "max_member_count", "group_remark",
		"group_create_time", "group_level", "group_memo", "group_description", "group_all_shut",
	} {
		_, present := row[k]
		assert.True(t, present, "get_group_list must expose %s", k)
	}
	assert.Equal(t, int64(1700000000), row["group_create_time"])
	assert.Equal(t, int64(5), row["group_level"])
	assert.Equal(t, "memo", row["group_memo"])
	assert.Equal(t, "desc", row["group_description"])
	assert.Equal(t, int64(-1), row["group_all_shut"])
}

func TestADeleteFriendBlockParam(t *testing.T) {
	t.Parallel()
	assert.Contains(t, afDocParamNames(t, "delete_friend"), "block")

	host := sampleAFHost()
	res := afExec(t, host, "delete_friend", map[string]any{"user_id": 10002, "block": true})
	require.Equal(t, "ok", res.Status, res.Wording)
	require.Equal(t, []bool{true}, host.deleteBlock)
	assert.Equal(t, int64(10002), host.deleteUserID)
	assert.Zero(t, host.oldDeleteCall)

	res = afExec(t, host, "delete_friend", map[string]any{"uid": "u_abc"})
	require.Equal(t, "ok", res.Status, res.Wording)
	require.Equal(t, []bool{true, false}, host.deleteBlock)
	assert.Equal(t, "u_abc", host.deleteUID)
}
