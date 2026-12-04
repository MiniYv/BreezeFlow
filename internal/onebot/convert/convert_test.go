package convert

import (
	"testing"
	"time"

	"obrt/internal/model"
)

func newProjector(format string, reportSelf bool) *Projector {
	return New(10001, format, reportSelf)
}

func baseEvent(kind model.Kind) model.Event {
	return model.Event{Kind: kind, Time: time.Unix(1700000000, 0), SelfUIN: 10001}
}

func TestGroupMessageProjection(t *testing.T) {
	ev := baseEvent(model.KindGroupMessage)
	ev.GroupID = 20001
	ev.GroupName = "g"
	ev.UserID = 10002
	ev.Nick = "alice"
	ev.Card = "a"
	ev.Role = "admin"
	ev.Seq = 7
	ev.Elements = []model.Element{
		{Type: model.ElemText, Text: "hi"},
		{Type: model.ElemAt, UIN: 10001},
	}
	out, err := newProjector("array", false).Event(ev)
	if err != nil {
		t.Fatalf("project: %v", err)
	}
	if out["post_type"] != "message" || out["message_type"] != "group" || out["sub_type"] != "normal" {
		t.Fatalf("bad envelope: %+v", out)
	}
	if out["group_id"] != int64(20001) || out["user_id"] != int64(10002) {
		t.Fatalf("bad ids: %+v", out)
	}
	if out["raw_message"] != "hi[CQ:at,qq=10001]" {
		t.Fatalf("raw_message: %q", out["raw_message"])
	}
	sender := out["sender"].(map[string]any)
	if sender["role"] != "admin" || sender["card"] != "a" {
		t.Fatalf("sender: %+v", sender)
	}
	if out["anonymous"] != nil {
		t.Fatalf("anonymous must be nil: %+v", out["anonymous"])
	}
	if out["message_id"].(int32) == 0 {
		t.Fatal("message id must be set")
	}
}

func TestPrivateMessageProjection(t *testing.T) {
	ev := baseEvent(model.KindFriendMessage)
	ev.PeerID = 10002
	ev.UserID = 10002
	ev.Nick = "bob"
	ev.Seq = 3
	ev.Elements = []model.Element{{Type: model.ElemText, Text: "yo"}}

	out, _ := newProjector("array", false).Event(ev)
	if out["message_type"] != "private" || out["sub_type"] != "friend" {
		t.Fatalf("envelope: %+v", out)
	}
	sender := out["sender"].(map[string]any)
	if sender["user_id"] != int64(10002) {
		t.Fatalf("sender: %+v", sender)
	}
}

func TestTempMessageCarriesGroup(t *testing.T) {
	ev := baseEvent(model.KindTempMessage)
	ev.PeerID = 10002
	ev.UserID = 10002
	ev.GroupID = 20001
	ev.Seq = 4
	ev.Elements = []model.Element{{Type: model.ElemText, Text: "t"}}

	out, _ := newProjector("array", false).Event(ev)
	if out["sub_type"] != "group" {
		t.Fatalf("sub_type: %+v", out["sub_type"])
	}
	sender := out["sender"].(map[string]any)
	if sender["group_id"] != int64(20001) {
		t.Fatalf("sender.group_id: %+v", sender)
	}
}

func TestSelfMessageFiltering(t *testing.T) {
	ev := baseEvent(model.KindGroupMessage)
	ev.GroupID = 20001
	ev.UserID = 10001
	ev.Seq = 1
	ev.Elements = []model.Element{{Type: model.ElemText, Text: "self"}}

	out, _ := newProjector("array", false).Event(ev)
	if out != nil {
		t.Fatalf("self message must be suppressed by default: %+v", out)
	}

	out, _ = newProjector("array", true).Event(ev)
	if out == nil || out["post_type"] != "message" {
		t.Fatalf("reportSelf must switch post_type: %+v", out)
	}
}

func TestSelfPrivateTargetID(t *testing.T) {
	ev := baseEvent(model.KindFriendMessage)
	ev.PeerID = 10002
	ev.UserID = 10001
	ev.Seq = 2
	ev.Elements = []model.Element{{Type: model.ElemText, Text: "x"}}
	out, _ := newProjector("array", true).Event(ev)
	if out["target_id"] != int64(10002) {
		t.Fatalf("target_id: %+v", out)
	}
}

func TestStringFormat(t *testing.T) {
	ev := baseEvent(model.KindGroupMessage)
	ev.GroupID = 20001
	ev.UserID = 10002
	ev.Seq = 5
	ev.Elements = []model.Element{{Type: model.ElemText, Text: "a"}, {Type: model.ElemFace, FaceID: 1}}
	out, _ := newProjector("string", false).Event(ev)
	if _, ok := out["message"].(string); !ok {
		t.Fatalf("string format must render CQ text: %+v", out["message"])
	}
}

func TestGroupNoticeProjections(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*model.Event)
		want   map[string]any
	}{
		{"increase", func(e *model.Event) {
			e.Kind = model.KindMemberJoin
			e.GroupID, e.UserID, e.OperatorID, e.SubType = 1, 2, 3, "invite"
		}, map[string]any{"notice_type": "group_increase", "sub_type": "invite"}},
		{"leave-kick-me", func(e *model.Event) {
			e.Kind = model.KindMemberLeave
			e.GroupID, e.UserID, e.OperatorID, e.SubType = 1, 10001, 3, "kick"
		}, map[string]any{"notice_type": "group_decrease", "sub_type": "kick_me"}},
		{"ban", func(e *model.Event) {
			e.Kind = model.KindGroupMute
			e.GroupID, e.UserID, e.OperatorID, e.Duration = 1, 2, 3, 60
		}, map[string]any{"notice_type": "group_ban", "sub_type": "ban", "duration": int64(60)}},
		{"unban", func(e *model.Event) {
			e.Kind = model.KindGroupMute
			e.GroupID, e.UserID, e.OperatorID, e.Duration = 1, 2, 3, 0
		}, map[string]any{"notice_type": "group_ban", "sub_type": "lift_ban"}},
		{"admin", func(e *model.Event) {
			e.Kind = model.KindGroupAdmin
			e.GroupID, e.UserID, e.Set = 1, 2, true
		}, map[string]any{"notice_type": "group_admin", "sub_type": "set"}},
		{"recall", func(e *model.Event) {
			e.Kind = model.KindGroupRecall
			e.GroupID, e.UserID, e.OperatorID, e.Seq = 1, 2, 3, 4
		}, map[string]any{"notice_type": "group_recall"}},
		{"poke", func(e *model.Event) {
			e.Kind = model.KindPoke
			e.GroupID, e.UserID, e.OperatorID, e.TargetID = 1, 2, 2, 3
		}, map[string]any{"notice_type": "notify", "sub_type": "poke"}},
		{"essence", func(e *model.Event) {
			e.Kind = model.KindEssence
			e.GroupID, e.UserID, e.OperatorID, e.Seq, e.Set = 1, 2, 3, 4, true
		}, map[string]any{"notice_type": "essence", "sub_type": "add"}},
		{"card", func(e *model.Event) {
			e.Kind = model.KindCardChange
			e.GroupID, e.UserID, e.CardNew, e.CardOld = 1, 2, "n", "o"
		}, map[string]any{"notice_type": "group_card"}},
		{"reaction", func(e *model.Event) {
			e.Kind = model.KindReaction
			e.GroupID, e.OperatorID, e.Seq, e.EmojiID, e.Count, e.Add = 1, 2, 3, "128", 1, true
		}, map[string]any{"notice_type": "group_msg_emoji_like", "sub_type": "add"}},
		{"file", func(e *model.Event) {
			e.Kind = model.KindFileUpload
			e.GroupID, e.UserID = 1, 2
			e.File = &model.FileInfo{ID: "f", Name: "n", Size: 3, BusID: 4}
		}, map[string]any{"notice_type": "group_upload"}},
		{"offline", func(e *model.Event) {
			e.Kind = model.KindBotOffline
			e.Tag, e.Text = "t", "m"
		}, map[string]any{"notice_type": "bot_offline"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ev := baseEvent(model.KindGroupMessage)
			c.mutate(&ev)
			out, err := newProjector("array", false).Event(ev)
			if err != nil {
				t.Fatalf("project: %v", err)
			}
			if out["post_type"] != "notice" {
				t.Fatalf("post_type: %+v", out)
			}
			for k, want := range c.want {
				if out[k] != want {
					t.Fatalf("%s = %+v want %+v (event %+v)", k, out[k], want, out)
				}
			}
		})
	}
}

func TestRequestProjections(t *testing.T) {
	fr := baseEvent(model.KindFriendRequest)
	fr.UserID, fr.Text, fr.Flag = 10002, "hi", "flag-1"
	out, _ := newProjector("array", false).Event(fr)
	if out["post_type"] != "request" || out["request_type"] != "friend" || out["flag"] != "flag-1" {
		t.Fatalf("friend request: %+v", out)
	}

	gi := baseEvent(model.KindGroupInvite)
	gi.GroupID, gi.UserID, gi.InvitedID, gi.SubType, gi.Text, gi.Flag = 1, 2, 3, "add", "c", "f"
	out, _ = newProjector("array", false).Event(gi)
	if out["request_type"] != "group" || out["invited_id"] != int64(3) {
		t.Fatalf("group invite: %+v", out)
	}
}

func TestMetaProjection(t *testing.T) {
	ev := baseEvent(model.KindMeta)
	ev.Phase = "enable"
	out, _ := newProjector("array", false).Event(ev)
	if out["meta_event_type"] != "lifecycle" || out["sub_type"] != "enable" {
		t.Fatalf("meta: %+v", out)
	}

	ev.Phase = "bogus"
	out, _ = newProjector("array", false).Event(ev)
	if out != nil {
		t.Fatalf("unknown phase must be dropped: %+v", out)
	}
}
