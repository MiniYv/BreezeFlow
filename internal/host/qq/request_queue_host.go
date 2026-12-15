package qq

// request_queue_host.go — request-queue actions (group system notices and
// doubt-friend requests) backed by the bridge.

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// groupNotify is one native group system notice. user2 is the actor who
// handled or triggered the notice; absent when the notice is still pending.
type groupNotify struct {
	Seq    string `json:"seq"`
	Type   int    `json:"type"`
	Status int    `json:"status"`
	Group  struct {
		GroupCode string `json:"groupCode"`
		GroupName string `json:"groupName"`
	} `json:"group"`
	User1 struct {
		UID      string `json:"uid"`
		NickName string `json:"nickName"`
	} `json:"user1"`
	User2 struct {
		UID      string `json:"uid"`
		NickName string `json:"nickName"`
	} `json:"user2"`
	Postscript string `json:"postscript"`
}

// doubtFriend is one doubt-friend request as the buddy listener reports it.
type doubtFriend struct {
	UID       string `json:"uid"`
	Nick      string `json:"nick"`
	Age       int    `json:"age"`
	Sex       int    `json:"sex"`
	ReqTime   string `json:"reqTime"`
	Msg       string `json:"msg"`
	Source    string `json:"source"`
	Reason    string `json:"reason"`
	GroupCode string `json:"groupCode"`
}

// notifyUin resolves a conversation uid to the numeric account number; 0 when
// the account is unknown so the OneBot shape stays numeric.
func (s *Service) notifyUin(uid string) int64 {
	uid = strings.TrimSpace(uid)
	if uid == "" {
		return 0
	}
	uin, err := s.ResolveUin(uid)
	if err != nil {
		return 0
	}
	n, _ := strconv.ParseInt(strings.TrimSpace(uin), 10, 64)
	return n
}

// GroupSystemMsg returns the LLOneBot-shaped invited/join request lists with
// optional status, group and pending filters.
func (s *Service) GroupSystemMsg(ctx context.Context, status string, count int32, groupID int64, onlyPending bool) (map[string]any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if count <= 0 {
		count = 20
	}
	var raw json.RawMessage
	if err := s.Call("getSingleScreenNotifies", false, "0", count).Do(ctx, &raw); err != nil {
		return nil, err
	}
	var notifies []groupNotify
	if err := json.Unmarshal(raw, &notifies); err != nil {
		var wrapper struct {
			Result   int           `json:"result"`
			ErrMsg   string        `json:"errMsg"`
			Notifies []groupNotify `json:"notifies"`
		}
		if err2 := json.Unmarshal(raw, &wrapper); err2 != nil {
			return nil, fmt.Errorf("getSingleScreenNotifies: bad reply: %v", err2)
		}
		if wrapper.Result != 0 {
			return nil, fmt.Errorf("QQ rejected getSingleScreenNotifies: result=%d %s", wrapper.Result, wrapper.ErrMsg)
		}
		notifies = wrapper.Notifies
	}
	wantGroup := ""
	if groupID > 0 {
		wantGroup = strconv.FormatInt(groupID, 10)
	}
	invited := []map[string]any{}
	joins := []map[string]any{}
	for _, n := range notifies {
		if !groupNotifyStatusMatch(status, n.Status) {
			continue
		}
		if onlyPending && n.Status != 1 {
			continue
		}
		if wantGroup != "" && strings.TrimSpace(n.Group.GroupCode) != wantGroup {
			continue
		}
		actor := s.notifyUin(n.User2.UID)
		checked := n.Status != 1
		switch n.Type {
		case 1:
			invited = append(invited, map[string]any{
				"request_id":   parseNumericID(n.Seq),
				"invitor_uin":  s.notifyUin(n.User1.UID),
				"invitor_nick": n.User1.NickName,
				"group_id":     parseNumericID(n.Group.GroupCode),
				"group_name":   n.Group.GroupName,
				"checked":      checked,
				"actor":        actor,
			})
		case 7:
			joins = append(joins, map[string]any{
				"request_id":     parseNumericID(n.Seq),
				"requester_uin":  s.notifyUin(n.User1.UID),
				"requester_nick": n.User1.NickName,
				"message":        n.Postscript,
				"group_id":       parseNumericID(n.Group.GroupCode),
				"group_name":     n.Group.GroupName,
				"checked":        checked,
				"actor":          actor,
			})
		}
	}
	return map[string]any{
		"invited_requests": invited,
		"join_requests":    joins,
	}, nil
}

// DoubtFriendsAddRequest returns the pending suspicious-friend requests.
func (s *Service) DoubtFriendsAddRequest(ctx context.Context, count int32) ([]map[string]any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if count <= 0 {
		count = 20
	}
	var reply struct {
		DoubtList []doubtFriend `json:"doubtList"`
		Err       string        `json:"err"`
	}
	if err := s.Call("getDoubtBuddyReq", count).Do(ctx, &reply); err != nil {
		return nil, err
	}
	if reply.Err != "" {
		return nil, fmt.Errorf("getDoubtBuddyReq: %s", reply.Err)
	}
	out := make([]map[string]any, 0, len(reply.DoubtList))
	for _, d := range reply.DoubtList {
		reqTime, _ := strconv.ParseInt(strings.TrimSpace(d.ReqTime), 10, 64)
		out = append(out, map[string]any{
			"flag":       d.UID,
			"uid":        d.UID,
			"user_id":    s.notifyUin(d.UID),
			"nick":       d.Nick,
			"age":        d.Age,
			"sex":        d.Sex,
			"msg":        d.Msg,
			"source":     d.Source,
			"reason":     d.Reason,
			"group_code": d.GroupCode,
			"time":       d.ReqTime,
			"reqTime":    reqTime,
			"type":       "doubt",
		})
	}
	return out, nil
}

// SetDoubtFriendsAddRequest approves one request; QQ has no native reject for
// doubt friends, so a false approve answers a clear error instead of guessing.
func (s *Service) SetDoubtFriendsAddRequest(ctx context.Context, flag string, approve bool, remark string) error {
	if !approve {
		return fmt.Errorf("rejecting doubt friend requests is not supported")
	}
	return s.groupOp(ctx, "approvalDoubtBuddyReq", flag, remark, "")
}

// groupNotifyStatusMatch applies the get_group_system_msg status filter.
func groupNotifyStatusMatch(filter string, status int) bool {
	switch filter {
	case "pending":
		return status == 1
	case "handled":
		return status != 1
	default:
		return true
	}
}
