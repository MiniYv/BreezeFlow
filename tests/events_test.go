package tests

// events_test.go pins the notice projection for the group-management and
// general events: every Kind must land on the agreed notice_type and fields so
// a consumer sees the OneBot v11 shape without touching a live client.

import (
	"testing"
	"time"

	"obrt/internal/model"
	"obrt/internal/onebot/convert"
)

// evProjector builds a projector whose self id is fixed; reportSelf stays off so
// notices are never suppressed by direction rules.
func evProjector() *convert.Projector {
	return convert.New(10001, "array", false)
}

// evEvent seeds a notice event with a stable timestamp and self id.
func evEvent(kind model.Kind) model.Event {
	return model.Event{Kind: kind, Time: time.Unix(1700000000, 0), SelfUIN: 10001}
}

// evRun projects one event and fails the test on a conversion error.
func evRun(t *testing.T, ev model.Event) map[string]any {
	t.Helper()
	out, err := evProjector().Event(ev)
	if err != nil {
		t.Fatalf("convert %q: %v", ev.Kind, err)
	}
	if out == nil {
		t.Fatalf("convert %q returned nil", ev.Kind)
	}
	return out
}

func TestEvGroupManagementNotices(t *testing.T) {
	cases := []struct {
		name   string
		kind   model.Kind
		mutate func(*model.Event)
		want   map[string]any
	}{
		{"join", model.KindMemberJoin, func(e *model.Event) {
			e.GroupID, e.UserID, e.SubType = 20001, 10002, "approve"
		}, map[string]any{"notice_type": "group_increase", "sub_type": "approve", "group_id": int64(20001), "user_id": int64(10002)}},
		{"join-invite", model.KindMemberJoin, func(e *model.Event) {
			e.GroupID, e.UserID, e.OperatorID, e.SubType = 20001, 10002, 10003, "invite"
		}, map[string]any{"notice_type": "group_increase", "sub_type": "invite", "operator_id": int64(10003)}},
		{"leave-kick", model.KindMemberLeave, func(e *model.Event) {
			e.GroupID, e.UserID, e.OperatorID, e.SubType = 20001, 10002, 10003, "kick"
		}, map[string]any{"notice_type": "group_decrease", "sub_type": "kick", "operator_id": int64(10003)}},
		{"leave-disband", model.KindMemberLeave, func(e *model.Event) {
			e.GroupID, e.SubType = 20001, "disband"
		}, map[string]any{"notice_type": "group_decrease", "sub_type": "disband"}},
		{"mute-ban", model.KindGroupMute, func(e *model.Event) {
			e.GroupID, e.UserID, e.OperatorID, e.Duration = 20001, 10002, 10003, 300
		}, map[string]any{"notice_type": "group_ban", "sub_type": "ban", "duration": int64(300)}},
		{"mute-lift", model.KindGroupMute, func(e *model.Event) {
			e.GroupID, e.UserID, e.OperatorID, e.Duration = 20001, 10002, 10003, 0
		}, map[string]any{"notice_type": "group_ban", "sub_type": "lift_ban"}},
		{"mute-whole-group", model.KindGroupMute, func(e *model.Event) {
			e.GroupID, e.OperatorID, e.Duration = 20001, 10003, -1
		}, map[string]any{"notice_type": "group_ban", "sub_type": "ban", "user_id": int64(0), "duration": int64(-1)}},
		{"admin-set", model.KindGroupAdmin, func(e *model.Event) {
			e.GroupID, e.UserID, e.Set = 20001, 10002, true
		}, map[string]any{"notice_type": "group_admin", "sub_type": "set"}},
		{"admin-unset", model.KindGroupAdmin, func(e *model.Event) {
			e.GroupID, e.UserID, e.Set = 20001, 10002, false
		}, map[string]any{"notice_type": "group_admin", "sub_type": "unset"}},
		{"title", model.KindTitleChange, func(e *model.Event) {
			e.GroupID, e.UserID, e.Title = 20001, 10002, "元老"
		}, map[string]any{"notice_type": "notify", "sub_type": "title", "title": "元老"}},
		{"name", model.KindGroupNameChange, func(e *model.Event) {
			e.GroupID, e.OperatorID, e.NewName = 20001, 10003, "新群名"
		}, map[string]any{"notice_type": "notify", "sub_type": "group_name", "name_new": "新群名"}},
		{"card", model.KindCardChange, func(e *model.Event) {
			e.GroupID, e.UserID, e.CardOld, e.CardNew = 20001, 10002, "旧", "新"
		}, map[string]any{"notice_type": "group_card", "card_old": "旧", "card_new": "新"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ev := evEvent(c.kind)
			c.mutate(&ev)
			out := evRun(t, ev)
			if out["post_type"] != "notice" {
				t.Fatalf("post_type=%v want notice", out["post_type"])
			}
			for k, want := range c.want {
				if out[k] != want {
					t.Fatalf("%s=%v want %v (full %+v)", k, out[k], want, out)
				}
			}
		})
	}
}

func TestEvGeneralNotices(t *testing.T) {
	cases := []struct {
		name   string
		kind   model.Kind
		mutate func(*model.Event)
		want   map[string]any
	}{
		{"friend-delete", model.KindFriendDelete, func(e *model.Event) {
			e.UserID = 10002
		}, map[string]any{"notice_type": "friend_delete", "user_id": int64(10002)}},
		{"device-online", model.KindDeviceOnline, func(e *model.Event) {
			e.UserID, e.DeviceName, e.DeviceType = 10002, "手机", "android"
		}, map[string]any{"notice_type": "notify", "sub_type": "device_online", "device_name": "手机", "device_type": "android"}},
		{"device-offline", model.KindDeviceOffline, func(e *model.Event) {
			e.UserID, e.DeviceName = 10002, "手机"
		}, map[string]any{"notice_type": "notify", "sub_type": "device_offline", "device_name": "手机"}},
		{"announcement", model.KindGroupAnnouncement, func(e *model.Event) {
			e.GroupID, e.OperatorID, e.Text = 20001, 10003, "公告正文"
		}, map[string]any{"notice_type": "notify", "sub_type": "group_announcement", "group_id": int64(20001), "user_id": int64(10003), "text": "公告正文"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ev := evEvent(c.kind)
			c.mutate(&ev)
			out := evRun(t, ev)
			if out["post_type"] != "notice" {
				t.Fatalf("post_type=%v want notice", out["post_type"])
			}
			for k, want := range c.want {
				if out[k] != want {
					t.Fatalf("%s=%v want %v (full %+v)", k, out[k], want, out)
				}
			}
		})
	}
}

func TestEvRequestProjections(t *testing.T) {
	fr := evEvent(model.KindFriendRequest)
	fr.UserID, fr.Text, fr.Flag = 10002, "hi", "flag-1"
	out := evRun(t, fr)
	if out["post_type"] != "request" || out["request_type"] != "friend" || out["flag"] != "flag-1" {
		t.Fatalf("friend request: %+v", out)
	}

	gr := evEvent(model.KindGroupAddRequest)
	gr.GroupID, gr.UserID, gr.Text, gr.Flag = 20001, 10002, "入群", "flag-2"
	out = evRun(t, gr)
	if out["request_type"] != "group" || out["sub_type"] != "add" || out["group_id"] != int64(20001) {
		t.Fatalf("group add request: %+v", out)
	}

	gi := evEvent(model.KindGroupInvite)
	gi.GroupID, gi.UserID, gi.InvitedID, gi.SubType = 20001, 10003, 10002, "invite"
	out = evRun(t, gi)
	if out["request_type"] != "group" || out["sub_type"] != "invite" || out["invited_id"] != int64(10002) {
		t.Fatalf("group invite: %+v", out)
	}
}

func TestEvUnknownKindDropped(t *testing.T) {
	out, err := evProjector().Event(evEvent(model.KindUnknown))
	if err != nil || out != nil {
		t.Fatalf("unknown kind must drop silently: out=%+v err=%v", out, err)
	}
}
