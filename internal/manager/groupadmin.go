package manager

// groupadmin.go maps the group-management Host methods onto the QQ service.
//

import (
	"context"

	"obrt/internal/host/qq"
	"obrt/internal/model"
)

// service returns the attached QQ service or ErrOffline when the pipe is down.
func (l *qqLink) groupSvc() (*qq.Service, error) {
	l.mu.Lock()
	svc := l.svc
	l.mu.Unlock()
	if svc == nil {
		return nil, model.ErrOffline
	}
	return svc, nil
}

// KickMember removes a member from a group.
func (l *qqLink) KickMember(ctx context.Context, groupID, userID int64, rejectAdd bool) error {
	l.watchGroup(groupID)
	svc, err := l.groupSvc()
	if err != nil {
		return err
	}
	return svc.KickMember(ctx, groupID, userID, rejectAdd)
}

// BanMember mutes a member. durationSec is in seconds and 0 lifts the mute.
func (l *qqLink) BanMember(ctx context.Context, groupID, userID int64, durationSec int32) error {
	l.watchGroup(groupID)
	svc, err := l.groupSvc()
	if err != nil {
		return err
	}
	return svc.BanMember(ctx, groupID, userID, durationSec)
}

// WholeBan toggles the group-wide mute.
func (l *qqLink) WholeBan(ctx context.Context, groupID int64, enable bool) error {
	l.watchGroup(groupID)
	svc, err := l.groupSvc()
	if err != nil {
		return err
	}
	return svc.WholeBan(ctx, groupID, enable)
}

// RenameGroup changes the group title.
func (l *qqLink) RenameGroup(ctx context.Context, groupID int64, name string) error {
	l.watchGroup(groupID)
	svc, err := l.groupSvc()
	if err != nil {
		return err
	}
	return svc.RenameGroup(ctx, groupID, name)
}

// SetGroupAdmin grants or revokes a member's administrator role.
func (l *qqLink) SetGroupAdmin(ctx context.Context, groupID, userID int64, enable bool) error {
	l.watchGroup(groupID)
	svc, err := l.groupSvc()
	if err != nil {
		return err
	}
	return svc.SetGroupAdmin(ctx, groupID, userID, enable)
}

// LeaveGroup leaves the group, or dissolves it when dismiss is set.
// SetMemberCard renames a member's group card.
func (l *qqLink) SetMemberCard(ctx context.Context, groupID, userID int64, card string) error {
	l.watchGroup(groupID)
	svc, err := l.groupSvc()
	if err != nil {
		return err
	}
	return svc.SetMemberCard(ctx, groupID, userID, card)
}

func (l *qqLink) LeaveGroup(ctx context.Context, groupID int64, dismiss bool) error {
	l.watchGroup(groupID)
	svc, err := l.groupSvc()
	if err != nil {
		return err
	}
	return svc.LeaveGroup(ctx, groupID, dismiss)
}

// HandleGroupRequest approves or rejects a pending group join request.
func (l *qqLink) HandleGroupRequest(ctx context.Context, flag string, approve bool, reason string) error {
	return l.HandleGroupRequestTyped(ctx, flag, "", "", approve, reason)
}

// HandleGroupRequestTyped forwards the OneBot request type/sub_type for validation.
func (l *qqLink) HandleGroupRequestTyped(ctx context.Context, flag, reqType, subType string, approve bool, reason string) error {
	if gid, _, _, ok := model.DecodeGroupFlag(flag); ok {
		l.watchGroup(gid)
	}
	svc, err := l.groupSvc()
	if err != nil {
		return err
	}
	return svc.HandleGroupRequestTyped(ctx, flag, reqType, subType, approve, reason)
}

// UserNick answers get_stranger_info; a failure yields an empty nick rather
// than an error, so a consumer keeps the segment instead of dropping it.
func (l *qqLink) UserNick(ctx context.Context, uin int64) (string, error) {
	svc, err := l.groupSvc()
	if err != nil {
		return "", nil
	}
	return svc.StrangerNick(ctx, uin)
}
