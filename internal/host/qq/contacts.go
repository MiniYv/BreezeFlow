package qq

// contacts.go — friend and group queries.
//
// The services answer with QQ's own shapes: uid lists for friends, a Map of
// members for groups. Those are turned into plain values here, because the
// OneBot layer must not know about uids or Maps.

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Friend is one entry of the friend list.
type Friend struct {
	UIN            int64
	UID            string
	Nickname       string
	Remark         string
	CategoryID     int64
	CategoryName   string
	LongNick       string
	Sex            string
	Age            int32
	Level          int32
	BirthdayYear   int32
	BirthdayMonth  int32
	BirthdayDay    int32
	Country        string
	Province       string
	City           string
	IsQQVip        bool
	IsVip          bool
	IsYearsVip     bool
	VipLevel       int32
	PrivilegeIcons map[string]any
	Qid            string
	LoginDays      int32
}

// Group is one entry of the group list.
type Group struct {
	Code             int64
	Name             string
	MemberCount      int64
	MaxMemberCount   int64
	Remark           string
	CreateTime       int64
	GroupLevel       int64
	GroupMemo        string
	GroupDescription string
	GroupAllShut     int64
}

// GroupMember is one member as the group service reports it.
type GroupMember struct {
	UID        string `json:"uid"`
	Uin        string `json:"uin"`
	Nick       string `json:"nick"`
	CardName   string `json:"cardName"`
	Remark     string `json:"remark"`
	Sex        string `json:"sex"`
	Age        int32  `json:"age"`
	Level      int32  `json:"memberLevel"`
	JoinTime   int64  `json:"joinTime"`
	LastTime   int64  `json:"lastSpeakTime"`
	Role       int32  `json:"role"`
	ShutUp     int64  `json:"shutUpTime"`
	Title      string `json:"specialTitle"`
	TitleExp   int64  `json:"specialTitleExpireTime"`
	Unfriendly bool   `json:"isSpecialShielded"`
	Country    string `json:"country"`
	Province   string `json:"province"`
	City       string `json:"city"`
	IsRobot    bool   `json:"isRobot"`
	QQLevel    int32  `json:"qqLevel"`
	Qage       int32  `json:"qage"`
}

// qqLevelCounts mirrors QQ's icon counters so the numeric level can be derived.
type qqLevelCounts struct {
	PenguinNum int32 `json:"penguinNum"`
	CrownNum   int32 `json:"crownNum"`
	SunNum     int32 `json:"sunNum"`
	MoonNum    int32 `json:"moonNum"`
	StarNum    int32 `json:"starNum"`
}

func (q qqLevelCounts) level() int32 {
	return q.PenguinNum*256 + q.CrownNum*64 + q.SunNum*16 + q.MoonNum*4 + q.StarNum
}

type profileBaseInfo struct {
	Qid           string `json:"qid"`
	LongNick      string `json:"longNick"`
	Nick          string `json:"nick"`
	Remark        string `json:"remark"`
	BirthdayYear  int32  `json:"birthday_year"`
	BirthdayMonth int32  `json:"birthday_month"`
	BirthdayDay   int32  `json:"birthday_day"`
	Age           int32  `json:"age"`
	Sex           int32  `json:"sex"`
	EMail         string `json:"eMail"`
	PhoneNum      string `json:"phoneNum"`
	CategoryID    int64  `json:"categoryId"`
}

type privilegeIconInfo struct {
	JumpURL string           `json:"jump_url"`
	Open    []map[string]any `json:"open"`
	Closed  []map[string]any `json:"closed"`
}

func (p privilegeIconInfo) mapValue() map[string]any {
	open := p.Open
	if open == nil {
		open = []map[string]any{}
	}
	closed := p.Closed
	if closed == nil {
		closed = []map[string]any{}
	}
	return map[string]any{"jump_url": p.JumpURL, "open": open, "closed": closed}
}

type profileVasInfo struct {
	VipFlag       bool              `json:"vipFlag"`
	YearVipFlag   bool              `json:"yearVipFlag"`
	SvipFlag      bool              `json:"svipFlag"`
	VipLevel      int32             `json:"vipLevel"`
	PrivilegeIcon privilegeIconInfo `json:"privilegeIcon"`
}

type profileStatusInfo struct {
	Status        int32 `json:"status"`
	ExtStatus     int32 `json:"extStatus"`
	BatteryStatus int32 `json:"batteryStatus"`
}

type profileCommonExt struct {
	Country  string        `json:"country"`
	Province string        `json:"province"`
	City     string        `json:"city"`
	RegTime  int64         `json:"regTime"`
	QQLevel  qqLevelCounts `json:"qqLevel"`
}

// profileValue is the decoded value object of one coreInfo entry.
type profileValue struct {
	UID      string `json:"uid"`
	Uin      string `json:"uin"`
	CoreInfo struct {
		UID    string `json:"uid"`
		Uin    string `json:"uin"`
		Nick   string `json:"nick"`
		Remark string `json:"remark"`
	} `json:"coreInfo"`
	BaseInfo  profileBaseInfo   `json:"baseInfo"`
	VasInfo   profileVasInfo    `json:"vasInfo"`
	Status    profileStatusInfo `json:"status"`
	CommonExt profileCommonExt  `json:"commonExt"`
	QQLevel   qqLevelCounts     `json:"qqLevel"`
	LoginDays int32             `json:"loginDays"`
}

// profileEntryFromValue maps the native profile object onto the host cache.
func profileEntryFromValue(v profileValue) profileEntry {
	nick := v.CoreInfo.Nick
	if nick == "" {
		nick = v.BaseInfo.Nick
	}
	remark := v.CoreInfo.Remark
	if remark == "" {
		remark = v.BaseInfo.Remark
	}
	level := v.CommonExt.QQLevel.level()
	if level == 0 {
		level = v.QQLevel.level()
	}
	uid := v.UID
	if uid == "" {
		uid = v.CoreInfo.UID
	}
	uin := v.Uin
	if uin == "" {
		uin = v.CoreInfo.Uin
	}
	return profileEntry{
		Nick:           nick,
		Remark:         remark,
		UID:            uid,
		Uin:            uin,
		Qid:            v.BaseInfo.Qid,
		LongNick:       v.BaseInfo.LongNick,
		Sex:            v.BaseInfo.Sex,
		Age:            v.BaseInfo.Age,
		Level:          level,
		BirthdayYear:   v.BaseInfo.BirthdayYear,
		BirthdayMonth:  v.BaseInfo.BirthdayMonth,
		BirthdayDay:    v.BaseInfo.BirthdayDay,
		Country:        v.CommonExt.Country,
		Province:       v.CommonExt.Province,
		City:           v.CommonExt.City,
		IsQQVip:        v.VasInfo.VipFlag,
		IsVip:          v.VasInfo.SvipFlag,
		IsYearsVip:     v.VasInfo.YearVipFlag,
		VipLevel:       v.VasInfo.VipLevel,
		PrivilegeIcons: v.VasInfo.PrivilegeIcon.mapValue(),
		CategoryID:     v.BaseInfo.CategoryID,
		RegTime:        v.CommonExt.RegTime,
		LoginDays:      v.LoginDays,
	}
}

// Friends returns the friend list with account numbers resolved.
//
// The service reports 418 friends in its category summary but returns at most
// 200 uids per request on this build; both request types truncate the same way,
// so 200 is what this call can deliver.
func (s *Service) Friends(ctx context.Context) ([]Friend, error) {
	return s.FriendsOptions(ctx, false, false)
}

// FriendsOptions carries the list flags into the buddy service and joins the
// category metadata with each friend's profile.
func (s *Service) FriendsOptions(ctx context.Context, withProfile, noCache bool) ([]Friend, error) {
	var reply struct {
		Result     int      `json:"result"`
		ErrMsg     string   `json:"errMsg"`
		BuddyUids  []string `json:"buddyUids"`
		Categories []struct {
			ID   any      `json:"id"`
			Name string   `json:"name"`
			Uids []string `json:"uids"`
		} `json:"categories"`
	}
	if err := s.Call("buddyList", noCache).Do(ctx, &reply); err != nil {
		return nil, err
	}
	uids := reply.BuddyUids
	if len(uids) == 0 && len(reply.Categories) > 0 {
		for _, c := range reply.Categories {
			uids = append(uids, c.Uids...)
		}
	}
	if withProfile {
		for _, uid := range uids {
			hostProfileCache.Delete(uid)
		}
	}
	type catInfo struct {
		id   int64
		name string
	}
	cats := make(map[string]catInfo, len(uids))
	for _, c := range reply.Categories {
		info := catInfo{id: categoryID(c.ID), name: c.Name}
		for _, uid := range c.Uids {
			cats[uid] = info
		}
	}
	source := 0
	if withProfile || noCache {
		source = 1
	}
	details := s.profileDetailsMap(ctx, uids, source, withProfile || noCache)
	var needNames []string
	for _, uid := range uids {
		if p, ok := details[uid]; !ok || p.Nick == "" {
			needNames = append(needNames, uid)
		}
	}
	names := s.profileNames(ctx, needNames)
	out := make([]Friend, 0, len(uids))
	uinStrings := make([]string, 0, len(uids))
	for _, uid := range uids {
		f := Friend{UID: uid}
		uinStr := ""
		if uin, err := s.ResolveUin(uid); err == nil {
			uinStr = uin
			f.UIN = parseNumericID(uin)
		}
		p := details[uid]
		if n, ok := names[uid]; ok {
			if p.Nick == "" {
				p.Nick = n.Nick
			}
			if p.Remark == "" {
				p.Remark = n.Remark
			}
			if p.LongNick == "" {
				p.LongNick = n.LongNick
			}
			if p.Sex == 0 {
				p.Sex = n.Sex
			}
			if p.Age == 0 {
				p.Age = n.Age
			}
			if p.BirthdayYear == 0 && p.BirthdayMonth == 0 && p.BirthdayDay == 0 {
				p.BirthdayYear, p.BirthdayMonth, p.BirthdayDay = n.BirthdayYear, n.BirthdayMonth, n.BirthdayDay
			}
			if p.Qid == "" {
				p.Qid = n.Qid
			}
			if p.CategoryID == 0 {
				p.CategoryID = n.CategoryID
			}
		}
		f.Nickname = p.Nick
		f.Remark = p.Remark
		f.LongNick = p.LongNick
		f.Sex = sexName(strconv.Itoa(int(p.Sex)))
		f.Age = p.Age
		f.Level = p.Level
		f.BirthdayYear = p.BirthdayYear
		f.BirthdayMonth = p.BirthdayMonth
		f.BirthdayDay = p.BirthdayDay
		f.Country = p.Country
		f.Province = p.Province
		f.City = p.City
		f.IsQQVip = p.IsQQVip
		f.IsVip = p.IsVip
		f.IsYearsVip = p.IsYearsVip
		f.VipLevel = p.VipLevel
		f.PrivilegeIcons = p.PrivilegeIcons
		f.Qid = p.Qid
		f.LoginDays = p.LoginDays
		f.CategoryID = p.CategoryID
		if c, ok := cats[uid]; ok {
			if c.id != 0 {
				f.CategoryID = c.id
			}
			f.CategoryName = c.name
		}
		if uinStr != "" && uinStr != "0" {
			uinStrings = append(uinStrings, uinStr)
		}
		out = append(out, f)
	}
	loginDays := s.loginDaysMap(ctx, uinStrings)
	for i := range out {
		if out[i].UIN <= 0 {
			continue
		}
		if days, ok := loginDays[strconv.FormatInt(out[i].UIN, 10)]; ok {
			out[i].LoginDays = days
		}
	}
	return out, nil
}

// profileEntry is what the profile store knows about one account.
type profileEntry struct {
	Nick           string
	Remark         string
	UID            string
	Uin            string
	Qid            string
	LongNick       string
	Sex            int32
	Age            int32
	Level          int32
	BirthdayYear   int32
	BirthdayMonth  int32
	BirthdayDay    int32
	Country        string
	Province       string
	City           string
	IsQQVip        bool
	IsVip          bool
	IsYearsVip     bool
	VipLevel       int32
	PrivilegeIcons map[string]any
	CategoryID     int64
	RegTime        int64
	LoginDays      int32
	Full           bool
}

// profileEntryRow is one {key, value} pair from the profile atoms.
type profileEntryRow struct {
	Key   string       `json:"key"`
	Value profileValue `json:"value"`
}

// SelfNick reads this account's own nickname through the same profile store
// used for friends: resolve the uid, then ask coreInfo for that one entry. Both
// calls already run on the message path, so neither can wedge the client.
func (s *Service) SelfNick(ctx context.Context, uin int64) (string, error) {
	if uin <= 0 {
		return "", fmt.Errorf("self nick: bad uin %d", uin)
	}
	// Event-driven only: no forced group member refresh here. Pulling the member
	// list every few seconds risks a QQ ban; the self-sent message echo updates
	// the live name instantly and these cached sources cover the gaps.
	var self struct {
		Nickname string `json:"nickname"`
		Uin      string `json:"uin"`
	}
	selfErr := s.Call("getSelfUin").Do(ctx, &self)
	if selfErr == nil && self.Nickname != "" && self.Nickname != "breeze-linux" {
		s.logSelfNick(uin, "self-atom", self.Nickname)
		return self.Nickname, nil
	}
	uid, err := s.ResolveUID(strconv.FormatInt(uin, 10))
	if err != nil || uid == "" {
		if selfErr == nil {
			return "", fmt.Errorf("self nick: getSelfUin returned empty nickname (uin=%s)", self.Uin)
		}
		if err != nil {
			return "", err
		}
		return "", fmt.Errorf("self nick: no uid for %d", uin)
	}
	names := s.profileNames(ctx, []string{uid})
	if e, ok := names[uid]; ok && e.Nick != "" && e.Nick != "breeze-linux" {
		s.logSelfNick(uin, "profile", e.Nick)
		return e.Nick, nil
	}
	if groups, gerr := s.Groups(ctx, false); gerr == nil {
		for i, group := range groups {
			if i >= 2 {
				break
			}
			if m, merr := s.MemberOf(ctx, group.Code, uin, false); merr == nil {
				if nick := strings.TrimSpace(m.Nick); nick != "" && nick != "breeze-linux" {
					s.logSelfNick(uin, "group-cache", nick)
					return nick, nil
				}
			}
		}
	}
	if selfErr != nil {
		return "", fmt.Errorf("self nick: profile has no nick for %s (fallback: %w)", uid, selfErr)
	}
	return "", fmt.Errorf("self nick: no nickname for %s", uid)
}

// SelfNickForce reads the live member list once. It is expensive and rate
// limited by QQ, so callers use it at most once per process start; steady-state
// updates come from the self-sent message echo.
func (s *Service) SelfNickForce(ctx context.Context, uin int64) (string, error) {
	if uin <= 0 {
		return "", fmt.Errorf("self nick: bad uin %d", uin)
	}
	if groups, gerr := s.Groups(ctx, false); gerr == nil {
		for i, group := range groups {
			if i >= 2 {
				break
			}
			fctx, cancel := context.WithTimeout(ctx, 20*time.Second)
			m, merr := s.MemberOf(fctx, group.Code, uin, true)
			cancel()
			if merr == nil {
				if nick := strings.TrimSpace(m.Nick); nick != "" && nick != "breeze-linux" {
					s.logSelfNick(uin, "group-fresh-once", nick)
					return nick, nil
				}
			}
		}
	}
	return s.SelfNick(ctx, uin)
}

// logSelfNick records which source produced the current self nickname so a
// stale value can be traced without guessing.
func (s *Service) logSelfNick(uin int64, source, nick string) {
	if s.log == nil {
		return
	}
	if source == "group-member" {
		s.log.Debugf("self nick uin=%d nick=%q source=%s (cached)", uin, nick, source)
		return
	}
	s.log.Debugf("self nick uin=%d nick=%q source=%s", uin, nick, source)
}

// hostProfileCache memoizes coreInfo lookups so repeated friend-list reads do
// not re-fetch 400+ profiles; mutations update/remove the affected entry.
type hostProfileCacheEntry struct {
	entry profileEntry
	exp   int64
}

var hostProfileCache sync.Map

func hostProfileGet(uid string) (profileEntry, bool) {
	v, ok := hostProfileCache.Load(uid)
	if !ok {
		return profileEntry{}, false
	}
	cp, ok := v.(hostProfileCacheEntry)
	if !ok || (cp.entry.Nick == "" && !cp.entry.Full) || time.Now().Unix() > cp.exp {
		hostProfileCache.Delete(uid)
		return profileEntry{}, false
	}
	return cp.entry, true
}

func hostProfileSet(uid string, e profileEntry) {
	if uid == "" || (e.Nick == "" && !e.Full) {
		return
	}
	hostProfileCache.Store(uid, hostProfileCacheEntry{entry: e, exp: time.Now().Add(5 * time.Minute).Unix()})
}

// profileNames resolves display names for a batch of uids in one call.
//
// The buddy service only reports uids; nicknames live in the profile store, and
// asking per uid would cost one round trip each.
func (s *Service) profileNames(ctx context.Context, uids []string) map[string]profileEntry {
	out := make(map[string]profileEntry, len(uids))
	if len(uids) == 0 {
		return out
	}
	missing := make([]string, 0, len(uids))
	seen := make(map[string]bool, len(uids))
	for _, uid := range uids {
		if uid == "" || seen[uid] {
			continue
		}
		seen[uid] = true
		if e, ok := hostProfileGet(uid); ok {
			out[uid] = e
			continue
		}
		missing = append(missing, uid)
	}
	uids = missing
	// One oversized batch times out on QQ's side, so it is split. The goq
	// bridge serializes each uid through individual napi calls, so keep the
	// batch small enough that one coreInfo call stays well under the ack timeout.
	const batch = 20
	nBatches := (len(uids) + batch - 1) / batch
	results := make([]map[string]profileEntry, nBatches)
	if nBatches > 0 {
		var wg sync.WaitGroup
		sem := make(chan struct{}, 6)
		for bi := 0; bi < nBatches; bi++ {
			start := bi * batch
			end := start + batch
			if end > len(uids) {
				end = len(uids)
			}
			wg.Add(1)
			go func(bi, start, end int) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				var entries []profileEntryRow
				if err := s.Call("coreInfo", uids[start:end]).Do(ctx, &entries); err != nil {
					return
				}
				local := make(map[string]profileEntry, len(entries))
				for _, e := range entries {
					pe := profileEntryFromValue(e.Value)
					local[e.Key] = pe
					hostProfileSet(e.Key, pe)
				}
				results[bi] = local
			}(bi, start, end)
		}
		wg.Wait()
	}
	for _, local := range results {
		for k, v := range local {
			out[k] = v
		}
	}
	return out
}

// profileDetailsMap fills full native detail records for uids, using the host
// cache unless force asks for fresh data. source 0 is the local store, 1 is the
// server source.
func (s *Service) profileDetailsMap(ctx context.Context, uids []string, source int, force bool) map[string]profileEntry {
	out := make(map[string]profileEntry, len(uids))
	if len(uids) == 0 {
		return out
	}
	missing := make([]string, 0, len(uids))
	seen := make(map[string]bool, len(uids))
	for _, uid := range uids {
		if uid == "" || seen[uid] {
			continue
		}
		seen[uid] = true
		if !force {
			if e, ok := hostProfileGet(uid); ok && e.Full {
				out[uid] = e
				continue
			}
		}
		missing = append(missing, uid)
	}
	const batch = 20
	nBatches := (len(missing) + batch - 1) / batch
	results := make([]map[string]profileEntry, nBatches)
	if nBatches > 0 {
		var wg sync.WaitGroup
		sem := make(chan struct{}, 4)
		for bi := 0; bi < nBatches; bi++ {
			start := bi * batch
			end := start + batch
			if end > len(missing) {
				end = len(missing)
			}
			wg.Add(1)
			go func(bi, start, end int) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				var entries []profileEntryRow
				if err := s.Call("profileDetails", missing[start:end], source).Do(ctx, &entries); err != nil {
					return
				}
				local := make(map[string]profileEntry, len(entries))
				for _, e := range entries {
					pe := profileEntryFromValue(e.Value)
					pe.Full = true
					local[e.Key] = pe
					hostProfileSet(e.Key, pe)
				}
				results[bi] = local
			}(bi, start, end)
		}
		wg.Wait()
	}
	for _, local := range results {
		for k, v := range local {
			out[k] = v
		}
	}
	return out
}

// loginDaysMap returns login-day counts for uins, caching each for 30 minutes.
func (s *Service) loginDaysMap(ctx context.Context, uins []string) map[string]int32 {
	out := make(map[string]int32, len(uins))
	missing := make([]string, 0, len(uins))
	seen := make(map[string]bool, len(uins))
	for _, u := range uins {
		if u == "" || seen[u] {
			continue
		}
		seen[u] = true
		if v, ok := loginDaysCache.Load(u); ok {
			if ent, ok := v.(loginDaysEntry); ok && time.Now().Unix() < ent.exp {
				out[u] = ent.days
				continue
			}
		}
		missing = append(missing, u)
	}
	if len(missing) == 0 {
		return out
	}
	for start := 0; start < len(missing); start += 50 {
		end := start + 50
		if end > len(missing) {
			end = len(missing)
		}
		var got map[string]int32
		if err := s.Call("loginDays", missing[start:end]).Do(ctx, &got); err != nil {
			continue
		}
		for u, days := range got {
			out[u] = days
			loginDaysCache.Store(u, loginDaysEntry{days: days, exp: time.Now().Add(30 * time.Minute).Unix()})
		}
	}
	return out
}

type loginDaysEntry struct {
	days int32
	exp  int64
}

var loginDaysCache sync.Map

// accountAge returns completed UTC calendar years since registration.
func accountAge(regTime int64) int32 {
	if regTime <= 0 {
		return 0
	}
	now := time.Now().UTC()
	registered := time.Unix(regTime, 0).UTC()
	if registered.After(now) {
		return 0
	}
	years := now.Year() - registered.Year()
	anniv := time.Date(now.Year(), registered.Month(), registered.Day(), registered.Hour(), registered.Minute(), registered.Second(), 0, time.UTC)
	if anniv.After(now) {
		years--
	}
	if years < 0 {
		return 0
	}
	return int32(years)
}

// sexName maps QQ's numeric sex code onto OneBot's words.
func sexName(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "male", "1":
		return "male"
	case "female", "2":
		return "female"
	}
	return "unknown"
}

func anyInt64(v any) int64 {
	switch x := v.(type) {
	case float64:
		return int64(x)
	case int64:
		return x
	case int:
		return int64(x)
	case string:
		return parseNumericID(x)
	}
	return 0
}

func anyStr(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func detailValueInt64(m map[string]any, key string) int64 {
	if m == nil {
		return 0
	}
	return anyInt64(m[key])
}

func detailValueStr(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	return anyStr(m[key])
}

// groupDetailUsable reports whether a cached record carries every detail field.
func groupDetailUsable(d map[string]any) bool {
	if d == nil {
		return false
	}
	for _, k := range []string{"groupCreateTime", "groupGrade", "groupMemo", "richFingerMemo", "shutUpAllTimestamp"} {
		if _, ok := d[k]; !ok {
			return false
		}
	}
	return true
}

// Groups returns the group list.
func (s *Service) Groups(ctx context.Context, force bool) ([]Group, error) {
	var reply struct {
		Groups []struct {
			GroupCode             any    `json:"groupCode"`
			GroupName             string `json:"groupName"`
			MemberCount           any    `json:"memberCount"`
			MaxMember             any    `json:"maxMember"`
			RemarkName            string `json:"remarkName"`
			CreateTime            any    `json:"createTime"`
			GroupCreateTime       any    `json:"groupCreateTime"`
			GroupShutupExpireTime any    `json:"groupShutupExpireTime"`
			ShutUpAllTimestamp    any    `json:"shutUpAllTimestamp"`
			GroupMemo             string `json:"groupMemo"`
			RichFingerMemo        string `json:"richFingerMemo"`
			GroupGrade            any    `json:"groupGrade"`
		} `json:"groups"`
		Err string `json:"err"`
	}
	if err := s.Call("groupList", force).Do(ctx, &reply); err != nil {
		return nil, err
	}
	if reply.Err != "" && len(reply.Groups) == 0 {
		return nil, fmt.Errorf("group list: %s", reply.Err)
	}
	out := make([]Group, 0, len(reply.Groups))
	var needCodes []string
	for _, g := range reply.Groups {
		code := parseNumericID(anyStr(g.GroupCode))
		if code == 0 {
			code = anyInt64(g.GroupCode)
		}
		row := Group{
			Code:             code,
			Name:             g.GroupName,
			MemberCount:      anyInt64(g.MemberCount),
			MaxMemberCount:   anyInt64(g.MaxMember),
			Remark:           g.RemarkName,
			CreateTime:       anyInt64(g.CreateTime),
			GroupMemo:        g.GroupMemo,
			GroupDescription: g.RichFingerMemo,
			GroupLevel:       anyInt64(g.GroupGrade),
		}
		if row.CreateTime == 0 {
			row.CreateTime = anyInt64(g.GroupCreateTime)
		}
		if anyInt64(g.GroupShutupExpireTime) > 0 {
			row.GroupAllShut = -1
		} else if v := anyInt64(g.ShutUpAllTimestamp); v > 0 && v != 0xFFFFFFFF {
			row.GroupAllShut = -1
		}
		if code > 0 {
			skip := false
			if v, ok := groupDetailCache.Load(code); ok {
				if d, ok := v.(map[string]any); ok && groupDetailUsable(d) {
					skip = true
				}
			}
			if !skip {
				needCodes = append(needCodes, strconv.FormatInt(code, 10))
			}
		}
		out = append(out, row)
	}
	if len(needCodes) > 0 {
		var details map[string]map[string]any
		if err := s.Call("groupDetails", needCodes).Do(ctx, &details); err == nil {
			for codeStr, d := range details {
				if code := parseNumericID(codeStr); code > 0 && groupDetailUsable(d) {
					groupDetailCache.Store(code, map[string]any(d))
				}
			}
		}
	}
	for i := range out {
		row := &out[i]
		if v, ok := groupDetailCache.Load(row.Code); ok {
			if d, ok := v.(map[string]any); ok {
				if row.CreateTime == 0 {
					row.CreateTime = detailValueInt64(d, "groupCreateTime")
				}
				if row.GroupLevel == 0 {
					row.GroupLevel = detailValueInt64(d, "groupGrade")
				}
				if row.GroupMemo == "" {
					row.GroupMemo = detailValueStr(d, "groupMemo")
				}
				if row.GroupDescription == "" {
					row.GroupDescription = detailValueStr(d, "richFingerMemo")
				}
				if row.GroupAllShut == 0 {
					if v := detailValueInt64(d, "shutUpAllTimestamp"); v > 0 && v != 0xFFFFFFFF {
						row.GroupAllShut = -1
					}
				}
			}
		}
	}
	return out, nil
}

// GroupMembers returns every member of a group.
func (s *Service) GroupMembers(ctx context.Context, groupCode int64, force bool) ([]GroupMember, error) {
	var reply struct {
		ErrCode int           `json:"errCode"`
		ErrMsg  string        `json:"errMsg"`
		Members []GroupMember `json:"members"`
	}
	if err := s.Call("groupMembers", strconv.FormatInt(groupCode, 10), force).Do(ctx, &reply); err != nil {
		return nil, err
	}
	if reply.ErrCode != 0 {
		return nil, fmt.Errorf("QQ rejected the member list: code=%d %s", reply.ErrCode, reply.ErrMsg)
	}
	s.enrichMembers(ctx, reply.Members, force)
	return reply.Members, nil
}

// enrichMembers fills QQ-level and account-age fields from native profiles.
func (s *Service) enrichMembers(ctx context.Context, members []GroupMember, force bool) {
	if len(members) == 0 {
		return
	}
	uids := make([]string, 0, len(members))
	for i := range members {
		if members[i].UID == "" && members[i].Uin != "" {
			if uid, err := s.ResolveUID(members[i].Uin); err == nil {
				members[i].UID = uid
			}
		}
		if members[i].UID != "" {
			uids = append(uids, members[i].UID)
		}
	}
	source := 0
	if force {
		source = 1
	}
	details := s.profileDetailsMap(ctx, uids, source, force)
	if source == 0 {
		var fallback []string
		for i := range members {
			p, ok := details[members[i].UID]
			if !ok || (p.Level == 0 && p.RegTime == 0) {
				if members[i].UID != "" {
					fallback = append(fallback, members[i].UID)
				}
			}
		}
		if len(fallback) > 0 {
			for uid, p := range s.profileDetailsMap(ctx, fallback, 1, true) {
				details[uid] = p
			}
		}
	}
	// Wait briefly for the background profile fill so a one-shot member list
	// request sees complete fields without blocking the napi executor.
	deadline := time.Now().Add(1500 * time.Millisecond)
	for {
		pending := make([]string, 0)
		for i := range members {
			uid := members[i].UID
			if uid == "" {
				continue
			}
			p, ok := details[uid]
			if !ok || (p.Level == 0 && p.RegTime == 0) {
				pending = append(pending, uid)
			}
		}
		if len(pending) == 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(120 * time.Millisecond)
		if more := s.profileDetailsMap(ctx, pending, source, false); len(more) > 0 {
			for uid, p := range more {
				details[uid] = p
			}
		}
	}
	for i := range members {
		p, ok := details[members[i].UID]
		if !ok {
			continue
		}
		if p.Level > 0 {
			members[i].QQLevel = p.Level
		}
		if p.RegTime > 0 {
			members[i].Qage = accountAge(p.RegTime)
		}
	}
}

// MemberOf returns one member, or an error when the group has no such member.
//
// no_cache=false first tries the single-member fast path: goq's per-member
// cache (mi:<group>:<uid>) backed by getMemberInfoCache for just that uid. That
// keeps AstrBot's per-@ lookups off the serialized full-list lane. Only a miss
// falls back to the group list, and force=true keeps the old refresh behavior.
func (s *Service) MemberOf(ctx context.Context, groupCode, uin int64, force bool) (GroupMember, error) {
	uid, err := s.ResolveUID(strconv.FormatInt(uin, 10))
	if err != nil {
		return GroupMember{}, fmt.Errorf("resolve %d: %w", uin, err)
	}
	if !force {
		if m, ok := s.memberFast(ctx, groupCode, uid); ok {
			return s.memberWithProfile(ctx, m, force), nil
		}
	}
	if m, ok := s.memberFromList(ctx, groupCode, uid, uin); ok && !force {
		return s.memberWithProfile(ctx, m, force), nil
	}
	// A miss is usually a stale cache, not a real absence: refresh once before
	// declaring the member missing.
	_, _ = s.GroupMembers(ctx, groupCode, true)
	if m, ok := s.memberFromList(ctx, groupCode, uid, uin); ok {
		return s.memberWithProfile(ctx, m, force), nil
	}
	return GroupMember{}, fmt.Errorf("member %d not found in group %d", uin, groupCode)
}

// memberWithProfile enriches one member with profile-derived fields.
func (s *Service) memberWithProfile(ctx context.Context, m GroupMember, force bool) GroupMember {
	list := []GroupMember{m}
	s.enrichMembers(ctx, list, force)
	return list[0]
}

// memberFastTimeout bounds the single-member lookup so a slow QQ call cannot
// stall an event dispatch; a timeout just falls back to the list path.
const memberFastTimeout = 3 * time.Second

// memberFast asks goq for one member through the per-member cache only.
func (s *Service) memberFast(ctx context.Context, groupCode int64, uid string) (GroupMember, bool) {
	var reply struct {
		ErrCode int           `json:"errCode"`
		ErrMsg  string        `json:"errMsg"`
		Members []GroupMember `json:"members"`
	}
	fctx, cancel := context.WithTimeout(ctx, memberFastTimeout)
	defer cancel()
	if err := s.Call("groupMemberFast", strconv.FormatInt(groupCode, 10), uid).Do(fctx, &reply); err != nil {
		return GroupMember{}, false
	}
	if reply.ErrCode != 0 || len(reply.Members) == 0 {
		return GroupMember{}, false
	}
	return reply.Members[0], true
}

// memberFromList looks the member up in the group's member list.
func (s *Service) memberFromList(ctx context.Context, groupCode int64, uid string, uin int64) (GroupMember, bool) {
	list, err := s.GroupMembers(ctx, groupCode, false)
	if err != nil {
		return GroupMember{}, false
	}
	for _, m := range list {
		if m.UID == uid {
			return m, true
		}
		if parseNumericID(m.Uin) == uin {
			return m, true
		}
	}
	return GroupMember{}, false
}

// PeerNick resolves the current nickname of one account by its uid.
func (s *Service) PeerNick(ctx context.Context, uid string) (string, error) {
	entries := s.profileNames(ctx, []string{uid})
	if e, ok := entries[uid]; ok && e.Nick != "" {
		return e.Nick, nil
	}
	return "", fmt.Errorf("nick not found for %s", uid)
}

// StrangerNick resolves a stranger's nickname by account number through the
// profile route already proven safe for SelfNick.
func (s *Service) StrangerNick(ctx context.Context, uin int64) (string, error) {
	if uin <= 0 {
		return "", nil
	}
	uid, err := s.ResolveUID(strconv.FormatInt(uin, 10))
	if err != nil || uid == "" {
		return "", nil
	}
	names := s.profileNames(ctx, []string{uid})
	if e, ok := names[uid]; ok {
		return e.Nick, nil
	}
	return "", nil
}

// StrangerProfile is what the profile store reports about one stranger. Sex and
// Age are QQ's raw numbers: 1 is male, 2 female, anything else unknown.
type StrangerProfile struct {
	Nick          string
	Uin           string
	UID           string
	Qid           string
	Remark        string
	LongNick      string
	Sex           int32
	Age           int32
	QQLevel       int32
	RegTime       int64
	BirthdayYear  int32
	BirthdayMonth int32
	BirthdayDay   int32
	IsQQVip       bool
	IsVip         bool
	IsYearsVip    bool
	VipLevel      int32
	Country       string
	Province      string
	City          string
}

// StrangerProfile reads a stranger's native detail profile through the by-uin
// route already used to resolve uids.
func (s *Service) StrangerProfile(ctx context.Context, uin int64) (StrangerProfile, error) {
	if uin <= 0 {
		return StrangerProfile{}, nil
	}
	var reply struct {
		Nick          string `json:"nick"`
		Sex           int32  `json:"sex"`
		Age           int32  `json:"age"`
		Uin           string `json:"uin"`
		UID           string `json:"uid"`
		Qid           string `json:"qid"`
		Remark        string `json:"remark"`
		LongNick      string `json:"long_nick"`
		Level         int32  `json:"qq_level"`
		RegTime       int64  `json:"reg_time"`
		BirthdayYear  int32  `json:"birthday_year"`
		BirthdayMonth int32  `json:"birthday_month"`
		BirthdayDay   int32  `json:"birthday_day"`
		IsQQVip       bool   `json:"is_qq_vip"`
		IsVip         bool   `json:"is_vip"`
		IsYearsVip    bool   `json:"is_years_vip"`
		VipLevel      int32  `json:"vip_level"`
		Country       string `json:"country"`
		Province      string `json:"province"`
		City          string `json:"city"`
	}
	if err := s.Call("strangerProfile", strconv.FormatInt(uin, 10)).Do(ctx, &reply); err != nil {
		return StrangerProfile{}, err
	}
	p := StrangerProfile{
		Nick: reply.Nick, Uin: reply.Uin, UID: reply.UID, Qid: reply.Qid,
		Remark: reply.Remark, LongNick: reply.LongNick, Sex: reply.Sex, Age: reply.Age,
		QQLevel: reply.Level, RegTime: reply.RegTime,
		BirthdayYear: reply.BirthdayYear, BirthdayMonth: reply.BirthdayMonth, BirthdayDay: reply.BirthdayDay,
		IsQQVip: reply.IsQQVip, IsVip: reply.IsVip, IsYearsVip: reply.IsYearsVip, VipLevel: reply.VipLevel,
		Country: reply.Country, Province: reply.Province, City: reply.City,
	}
	uid := reply.UID
	if resolved, err := s.ResolveUID(strconv.FormatInt(uin, 10)); err == nil && resolved != "" && !strings.Contains(resolved, "*") {
		uid = resolved
	}
	if uid != "" && !strings.Contains(uid, "*") {
		merge := func(d profileEntry) {
			if d.Nick != "" {
				p.Nick = d.Nick
			}
			if d.Qid != "" {
				p.Qid = d.Qid
			}
			if d.Remark != "" {
				p.Remark = d.Remark
			}
			if d.LongNick != "" {
				p.LongNick = d.LongNick
			}
			if d.Sex != 0 {
				p.Sex = d.Sex
			}
			if d.Age != 0 {
				p.Age = d.Age
			}
			if d.Level != 0 {
				p.QQLevel = d.Level
			}
			if d.RegTime != 0 {
				p.RegTime = d.RegTime
			}
			if d.BirthdayYear != 0 || d.BirthdayMonth != 0 || d.BirthdayDay != 0 {
				p.BirthdayYear, p.BirthdayMonth, p.BirthdayDay = d.BirthdayYear, d.BirthdayMonth, d.BirthdayDay
			}
			if d.IsQQVip {
				p.IsQQVip = true
			}
			if d.IsVip {
				p.IsVip = true
			}
			if d.IsYearsVip {
				p.IsYearsVip = true
			}
			if d.VipLevel != 0 {
				p.VipLevel = d.VipLevel
			}
			if d.Country != "" {
				p.Country = d.Country
			}
			if d.Province != "" {
				p.Province = d.Province
			}
			if d.City != "" {
				p.City = d.City
			}
		}
		details := s.profileDetailsMap(ctx, []string{uid}, 0, false)
		if d, ok := details[uid]; ok {
			merge(d)
		}
		if p.QQLevel == 0 || p.RegTime == 0 {
			if d, ok := s.profileDetailsMap(ctx, []string{uid}, 1, true)[uid]; ok {
				merge(d)
			}
		}
		p.UID = uid
	}
	return p, nil
}
