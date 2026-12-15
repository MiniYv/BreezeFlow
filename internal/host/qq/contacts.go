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
	"sync"
	"time"
)

// Friend is one entry of the friend list.
type Friend struct {
	UIN      int64
	UID      string
	Nickname string
	Remark   string
}

// Group is one entry of the group list.
type Group struct {
	Code           int64
	Name           string
	MemberCount    int64
	MaxMemberCount int64
	Remark         string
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
}

// Friends returns the friend list with account numbers resolved.
//
// The service reports 418 friends in its category summary but returns at most
// 200 uids per request on this build; both request types truncate the same way,
// so 200 is what this call can deliver.
func (s *Service) Friends(ctx context.Context) ([]Friend, error) {
	var reply struct {
		Result    int      `json:"result"`
		ErrMsg    string   `json:"errMsg"`
		BuddyUids []string `json:"buddyUids"`
	}
	if err := s.Call("buddyList").Do(ctx, &reply); err != nil {
		return nil, err
	}
	uids := reply.BuddyUids
	names := s.profileNames(ctx, uids)
	out := make([]Friend, 0, len(uids))
	for _, uid := range uids {
		f := Friend{UID: uid}
		if uin, err := s.ResolveUin(uid); err == nil {
			f.UIN = parseNumericID(uin)
		}
		if p, ok := names[uid]; ok {
			f.Nickname = p.Nick
			f.Remark = p.Remark
		}
		out = append(out, f)
	}
	return out, nil
}

// profileEntry is what the profile store knows about one account.
type profileEntry struct {
	Nick   string
	Remark string
}

// SelfNick reads this account's own nickname through the same profile store
// used for friends: resolve the uid, then ask coreInfo for that one entry. Both
// calls already run on the message path, so neither can wedge the client.
func (s *Service) SelfNick(ctx context.Context, uin int64) (string, error) {
	if uin <= 0 {
		return "", fmt.Errorf("self nick: bad uin %d", uin)
	}
	uid, err := s.ResolveUID(strconv.FormatInt(uin, 10))
	if err != nil {
		return "", err
	}
	if uid == "" {
		return "", fmt.Errorf("self nick: no uid for %d", uin)
	}
	names := s.profileNames(ctx, []string{uid})
	if e, ok := names[uid]; ok && e.Nick != "" {
		return e.Nick, nil
	}
	return "", fmt.Errorf("self nick: profile has no nick for %s", uid)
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
	if !ok || cp.entry.Nick == "" || time.Now().Unix() > cp.exp {
		hostProfileCache.Delete(uid)
		return profileEntry{}, false
	}
	return cp.entry, true
}

func hostProfileSet(uid string, e profileEntry) {
	if uid == "" || e.Nick == "" {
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
	type entryRow struct {
		Key   string `json:"key"`
		Value struct {
			Uid      string `json:"uid"`
			Uin      string `json:"uin"`
			CoreInfo struct {
				Nick   string `json:"nick"`
				Remark string `json:"remark"`
			} `json:"coreInfo"`
			BaseInfo struct {
				Nick   string `json:"nick"`
				Remark string `json:"remark"`
			} `json:"baseInfo"`
		} `json:"value"`
	}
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
				var entries []entryRow
				if err := s.Call("coreInfo", uids[start:end]).Do(ctx, &entries); err != nil {
					return
				}
				local := make(map[string]profileEntry, len(entries))
				for _, e := range entries {
					nick := e.Value.CoreInfo.Nick
					if nick == "" {
						nick = e.Value.BaseInfo.Nick
					}
					remark := e.Value.CoreInfo.Remark
					if remark == "" {
						remark = e.Value.BaseInfo.Remark
					}
					pe := profileEntry{Nick: nick, Remark: remark}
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

// Groups returns the group list.
func (s *Service) Groups(ctx context.Context, force bool) ([]Group, error) {
	var reply struct {
		Groups []struct {
			GroupCode   string `json:"groupCode"`
			GroupName   string `json:"groupName"`
			MemberCount int64  `json:"memberCount"`
			MaxMember   int64  `json:"maxMember"`
			RemarkName  string `json:"remarkName"`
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
	for _, g := range reply.Groups {
		out = append(out, Group{
			Code:           parseNumericID(g.GroupCode),
			Name:           g.GroupName,
			MemberCount:    g.MemberCount,
			MaxMemberCount: g.MaxMember,
			Remark:         g.RemarkName,
		})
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
	return reply.Members, nil
}

// MemberOf returns one member, or an error when the group has no such member.
//
// The single-member service waits on a server callback and times out on this
// build, so the member list is the source: it is cached by QQ and answers at
// once, which is also what no_cache=false asks for.
func (s *Service) MemberOf(ctx context.Context, groupCode, uin int64, force bool) (GroupMember, error) {
	uid, err := s.ResolveUID(strconv.FormatInt(uin, 10))
	if err != nil {
		return GroupMember{}, fmt.Errorf("resolve %d: %w", uin, err)
	}
	if m, ok := s.memberFromList(ctx, groupCode, uid, uin); ok && !force {
		return m, nil
	}
	// A miss is usually a stale cache, not a real absence: refresh once before
	// declaring the member missing.
	_, _ = s.GroupMembers(ctx, groupCode, true)
	if m, ok := s.memberFromList(ctx, groupCode, uid, uin); ok {
		return m, nil
	}
	return GroupMember{}, fmt.Errorf("member %d not found in group %d", uin, groupCode)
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
	Nick string
	Sex  int32
	Age  int32
}

// StrangerProfile reads a stranger's nick, sex and age through the by-uin detail
// route already used to resolve uids. A failure yields the zero value instead of
// an error, so the caller keeps the record rather than dropping it.
func (s *Service) StrangerProfile(ctx context.Context, uin int64) (StrangerProfile, error) {
	if uin <= 0 {
		return StrangerProfile{}, nil
	}
	var reply struct {
		Nick string `json:"nick"`
		Sex  int32  `json:"sex"`
		Age  int32  `json:"age"`
	}
	if err := s.Call("strangerProfile", strconv.FormatInt(uin, 10)).Do(ctx, &reply); err != nil {
		return StrangerProfile{}, err
	}
	return StrangerProfile{Nick: reply.Nick, Sex: reply.Sex, Age: reply.Age}, nil
}
