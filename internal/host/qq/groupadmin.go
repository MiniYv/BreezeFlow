package qq

// groupadmin.go — group management actions.
//
// Each method turns the caller's account number into the uid the protocol
// addresses, then runs one atomic bridge call. QQ's own rejection text is passed
// back verbatim so the OneBot layer can show why an action failed.

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"obrt/internal/model"
)

// groupOp runs one bridge call and folds any QQ result code into an error.
func (s *Service) groupOp(ctx context.Context, op string, args ...any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	var raw json.RawMessage
	if err := s.Call(op, args...).Do(ctx, &raw); err != nil {
		return err
	}
	return groupReplyError(op, raw)
}

// groupReplyError interprets a reply body that is an object with a result code.
// A void or non-object reply counts as accepted, because those calls answer
// nothing on success.
func groupReplyError(op string, raw json.RawMessage) error {
	if len(raw) == 0 {
		return nil
	}
	var r struct {
		Result  int    `json:"result"`
		ErrCode int    `json:"errCode"`
		ErrMsg  string `json:"errMsg"`
		Err     string `json:"err"`
		Success *bool  `json:"success"`
	}
	if json.Unmarshal(raw, &r) != nil {
		return nil
	}
	if r.Result != 0 || r.ErrCode != 0 {
		msg := r.ErrMsg
		if msg == "" {
			msg = r.Err
		}
		return fmt.Errorf("QQ rejected %s: result=%d code=%d %s", op, r.Result, r.ErrCode, msg)
	}
	if r.Err != "" {
		return fmt.Errorf("QQ rejected %s: %s", op, r.Err)
	}
	if r.Success != nil && !*r.Success {
		return fmt.Errorf("QQ rejected %s", op)
	}
	return nil
}

// uidForUin turns one account number into a uid, keeping the call-site error
// short.
func (s *Service) uidForUin(uin int64) (string, error) {
	uid, err := s.ResolveUID(strconv.FormatInt(uin, 10))
	if err != nil {
		return "", err
	}
	if uid == "" {
		return "", fmt.Errorf("no uid for account %d", uin)
	}
	return uid, nil
}

// KickMember removes a member. rejectAdd also blocks that account from rejoining.
func (s *Service) KickMember(ctx context.Context, groupID, userID int64, rejectAdd bool) error {
	uid, err := s.ResolveUID(strconv.FormatInt(userID, 10))
	if err != nil {
		return err
	}
	// kickMember answers void, so a silent refusal looks like success. Check the
	// member list before and after: absent before means nothing happened, and
	// still present after means QQ refused.
	before, berr := s.GroupMembers(ctx, groupID, false)
	if berr == nil {
		found := false
		for _, m := range before {
			if m.Uin == strconv.FormatInt(userID, 10) {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("%d is not a member of group %d", userID, groupID)
		}
	}
	_ = s.groupOp(ctx, "kickMember", strconv.FormatInt(groupID, 10), []string{uid}, rejectAdd, "")
	members, merr := s.GroupMembers(ctx, groupID, true)
	if merr != nil {
		return nil
	}
	for _, m := range members {
		if m.Uin == strconv.FormatInt(userID, 10) {
			return fmt.Errorf("QQ did not remove %d from group %d", userID, groupID)
		}
	}
	return nil
}

// BanMember mutes a member for durationSec seconds; 0 lifts the mute.
func (s *Service) BanMember(ctx context.Context, groupID, userID int64, durationSec int32) error {
	uid, err := s.uidForUin(userID)
	if err != nil {
		return fmt.Errorf("ban %d: %w", userID, err)
	}
	return s.groupOp(ctx, "setMemberShutUp", strconv.FormatInt(groupID, 10),
		[]map[string]any{{"uid": uid, "timeStamp": durationSec}})
}

// WholeBan toggles the group-wide mute.
func (s *Service) WholeBan(ctx context.Context, groupID int64, enable bool) error {
	return s.groupOp(ctx, "setGroupShutUp", strconv.FormatInt(groupID, 10), enable)
}

// RenameGroup changes the group title. The caller is an admin, so the
// normal-member flag is false.
func (s *Service) RenameGroup(ctx context.Context, groupID int64, name string) error {
	return s.groupOp(ctx, "modifyGroupName", strconv.FormatInt(groupID, 10), name, false)
}

// SetGroupAdmin grants (role 3) or revokes (role 2) administrator rights.
func (s *Service) SetGroupAdmin(ctx context.Context, groupID, userID int64, enable bool) error {
	uid, err := s.uidForUin(userID)
	if err != nil {
		return fmt.Errorf("set admin %d: %w", userID, err)
	}
	role := 2
	if enable {
		role = 3
	}
	return s.groupOp(ctx, "modifyMemberRole", strconv.FormatInt(groupID, 10), uid, role)
}

// SetMemberCard changes a member's group card; the owner or an admin may only
// change their own card.
func (s *Service) SetMemberCard(ctx context.Context, groupID, userID int64, card string) error {
	uid, err := s.ResolveUID(strconv.FormatInt(userID, 10))
	if err != nil {
		return err
	}
	return s.groupOp(ctx, "modifyMemberCardName", strconv.FormatInt(groupID, 10), uid, card)
}

// LeaveGroup leaves the group, or dissolves it when dismiss is set. Only an
// owner can dissolve; QQ answers a permission error otherwise.
func (s *Service) LeaveGroup(ctx context.Context, groupID int64, dismiss bool) error {
	op := "quitGroup"
	if dismiss {
		op = "destroyGroup"
	}
	return s.groupOp(ctx, op, strconv.FormatInt(groupID, 10))
}

// HandleGroupRequest answers one pending group request (join or invitation).
// QQ wants the numeric notice type, so the flag carries it as text.
func (s *Service) HandleGroupRequest(ctx context.Context, flag string, approve bool, reason string) error {
	return s.HandleGroupRequestTyped(ctx, flag, "", "", approve, reason)
}

// HandleGroupRequestTyped validates the OneBot request type/sub_type against the
// notice type encoded in the flag so a mismatched caller fails before QQ is hit.
func (s *Service) HandleGroupRequestTyped(ctx context.Context, flag, reqType, subType string, approve bool, reason string) error {
	groupCode, seq, typeText, ok := model.DecodeGroupFlag(flag)
	if !ok || seq == "" {
		return fmt.Errorf("bad group request flag: %q", flag)
	}
	if err := checkGroupRequestKind(reqType, subType, typeText); err != nil {
		return err
	}
	noticeType, _ := strconv.Atoi(typeText)
	operateType := 2
	if approve {
		operateType = 1
	}
	// QQ rejects an empty postscript; one space means "no reason".
	postscript := strings.TrimSpace(reason)
	if postscript == "" {
		postscript = " "
	}
	return s.groupOp(ctx, "operateSysNotify", false, map[string]any{
		"operateType": operateType,
		"targetMsg": map[string]any{
			"seq":        seq,
			"type":       noticeType,
			"groupCode":  strconv.FormatInt(groupCode, 10),
			"postscript": postscript,
		},
	})
}

// checkGroupRequestKind maps OneBot request kind names onto the notice type the
// flag carries; empty names keep the legacy flag-only behavior.
func checkGroupRequestKind(reqType, subType, notifyType string) error {
	switch reqType {
	case "", "add", "invite":
	default:
		return fmt.Errorf("bad group request type: %q", reqType)
	}
	switch subType {
	case "", "add", "approve", "invite":
	default:
		return fmt.Errorf("bad group request sub_type: %q", subType)
	}
	effective := subType
	if effective == "" {
		effective = reqType
	}
	wantType := ""
	switch effective {
	case "":
		return nil
	case "invite":
		// Kernel GroupNotifyType 1 is an invitation addressed to this account.
		wantType = "1"
	case "add", "approve":
		wantType = "7"
	}
	if notifyType != wantType {
		return fmt.Errorf("request kind %q does not match flag notice type %q", effective, notifyType)
	}
	return nil
}
