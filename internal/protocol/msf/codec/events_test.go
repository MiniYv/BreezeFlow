package codec

import (
	"encoding/binary"
	"errors"
	"testing"

	"obrt/internal/model"
	"obrt/internal/protocol/msf/pb"
)

type stubUIDResolver struct {
	uidToUIN map[string]int64
	uinToUID map[int64]string
}

func (s *stubUIDResolver) GetUIN(uid string) (int64, bool) {
	u, ok := s.uidToUIN[uid]
	return u, ok
}

func (s *stubUIDResolver) GetUID(uin int64) (string, bool) {
	u, ok := s.uinToUID[uin]
	return u, ok
}

func wrapPushMsg(msg []byte) []byte {
	return pb.NewWriter().BytesField(1, msg).Bytes()
}

func wrap7BGroupSysHeader(groupCode uint32, typ byte, payload []byte) []byte {
	hdr := make([]byte, 7+len(payload))
	binary.BigEndian.PutUint32(hdr[0:4], groupCode)
	hdr[4] = typ
	binary.BigEndian.PutUint16(hdr[5:7], uint16(len(payload)))
	copy(hdr[7:], payload)
	return hdr
}

func TestDecodeInboundPushPrivateAndGroupMessages(t *testing.T) {
	resolver := &stubUIDResolver{
		uidToUIN: map[string]int64{"u_alice": 10001, "u_bob": 10002, "u_bot": 20002},
		uinToUID: map[int64]string{10001: "u_alice", 10002: "u_bob", 20002: "u_bot"},
	}

	// 1. 私聊 (166, 141 temp, 208)
	for _, tc := range []struct {
		msgType  uint64
		wantKind model.Kind
	}{
		{166, model.KindFriendMessage},
		{141, model.KindTempMessage},
		{208, model.KindFriendMessage},
	} {
		msg := pb.NewWriter().
			Message(1, func(rh *pb.Writer) {
				rh.Varint(1, 10001).String(2, "u_alice").Varint(5, 20002).String(6, "u_bot").
					Message(7, func(c *pb.Writer) { c.String(1, "Alice") })
			}).
			Message(2, func(ch *pb.Writer) {
				ch.Varint(1, tc.msgType).Varint(4, 123).Varint(5, 50).Varint(6, 1700000100).Varint(11, 500).Varint(12, 99999)
			}).
			Message(3, func(mb *pb.Writer) {
				mb.Message(1, func(rt *pb.Writer) {
					rt.Message(2, func(el *pb.Writer) {
						el.Message(1, func(tx *pb.Writer) { tx.String(1, "hi private") })
					})
				})
			}).Bytes()

		res, err := DecodeInboundPush(wrapPushMsg(msg), 20002, resolver)
		if err != nil || res == nil {
			t.Fatalf("msgType=%d failed: res=%v err=%v", tc.msgType, res, err)
		}
		if res.Event.Kind != tc.wantKind || res.Event.UserID != 10001 || res.Event.PeerID != 10001 || res.Event.Seq != 500 || res.IsSelf {
			t.Fatalf("msgType=%d unexpected event: %+v", tc.msgType, res.Event)
		}
		if len(res.UIDBindings) != 2 {
			t.Fatalf("expected 2 UIDBindings, got %+v", res.UIDBindings)
		}
	}

	// 2. 群聊 (82) 含自发消息 fromUin == selfUin 标记
	grpSelfMsg := pb.NewWriter().
		Message(1, func(rh *pb.Writer) {
			rh.Varint(1, 20002).String(2, "u_bot").
				Message(8, func(g *pb.Writer) { g.Varint(1, 500001).String(4, "BotCard").String(7, "TestGroup").Varint(9, 3) })
		}).
		Message(2, func(ch *pb.Writer) {
			ch.Varint(1, 82).Varint(5, 88).Varint(6, 1700000200)
		}).
		Message(3, func(mb *pb.Writer) {
			mb.Message(1, func(rt *pb.Writer) {
				rt.Message(2, func(el *pb.Writer) {
					el.Message(1, func(tx *pb.Writer) { tx.String(1, "self echo") })
				})
			})
		}).Bytes()

	res, err := DecodeInboundPush(wrapPushMsg(grpSelfMsg), 20002, resolver)
	if err != nil || res == nil {
		t.Fatalf("group self push failed: %v", err)
	}
	if !res.IsSelf || !res.Event.BySelf || !res.Event.IsSelfSent() || res.Event.Kind != model.KindGroupMessage || res.Event.GroupID != 500001 || res.Event.Role != "admin" {
		t.Fatalf("unexpected group self event: isSelf=%v ev=%+v", res.IsSelf, res.Event)
	}
}

func TestDecodeInboundPushC2CSysEvents(t *testing.T) {
	resolver := &stubUIDResolver{uidToUIN: map[string]int64{"u_alice": 10001}}

	// 528/138 -> friend_recall
	recallBody := pb.NewWriter().Message(1, func(info *pb.Writer) {
		info.Varint(1, 10001).Varint(2, 20002).Varint(3, 77).Varint(4, 123456).Varint(5, 1700000300)
	}).Bytes()
	pushRecall := pb.NewWriter().
		Message(2, func(ch *pb.Writer) { ch.Varint(1, 528).Varint(3, 138).Varint(6, 1700000300) }).
		Message(3, func(mb *pb.Writer) { mb.BytesField(2, recallBody) }).Bytes()

	res, err := DecodeInboundPush(wrapPushMsg(pushRecall), 20002, resolver)
	if err != nil || res == nil {
		t.Fatalf("528/138 failed: %v", err)
	}
	if res.Event.Kind != model.KindFriendRecall || res.Event.UserID != 10001 || res.Event.Seq != 77 || res.Recall == nil || res.Recall.MsgUID != "123456" {
		t.Fatalf("unexpected 528/138: %+v", res)
	}

	// 528/35 & 528/68 -> friend_request
	for _, subCmd := range []uint64{35, 68} {
		reqBody := pb.NewWriter().Message(1, func(b *pb.Writer) {
			b.String(2, "u_alice").Varint(3, 10001).String(10, "let's be friends").String(11, "group").Varint(12, 900)
		}).Bytes()
		pushReq := pb.NewWriter().
			Message(2, func(ch *pb.Writer) { ch.Varint(1, 528).Varint(3, subCmd).Varint(6, 1700000400) }).
			Message(3, func(mb *pb.Writer) { mb.BytesField(2, reqBody) }).Bytes()

		r, err := DecodeInboundPush(wrapPushMsg(pushReq), 20002, resolver)
		if err != nil || r == nil {
			t.Fatalf("528/%d failed: %v", subCmd, err)
		}
		if r.Event.Kind != model.KindFriendRequest || r.Event.UserID != 10001 || r.Event.Text != "let's be friends" || r.Request == nil {
			t.Fatalf("unexpected 528/%d: %+v", subCmd, r)
		}
		if pf, ok := ParseFriendRequestFlag(r.Event.Flag); !ok || pf.UserID != 10001 || pf.Seq != 900 {
			t.Fatalf("invalid friend flag %q", r.Event.Flag)
		}
	}
}

func TestDecodeInboundPush732GroupSysEventsAnd7BHeader(t *testing.T) {
	resolver := &stubUIDResolver{
		uidToUIN: map[string]int64{"u_alice": 10001, "u_bob": 10002, "u_admin": 10003},
	}

	build732 := func(subType byte, withHeader bool, inner []byte) []byte {
		content := inner
		if withHeader {
			content = wrap7BGroupSysHeader(500001, subType, inner)
		}
		return wrapPushMsg(pb.NewWriter().
			Message(2, func(ch *pb.Writer) { ch.Varint(1, 732).Varint(2, uint64(subType)).Varint(6, 1700000500) }).
			Message(3, func(mb *pb.Writer) { mb.BytesField(2, content) }).Bytes())
	}

	// 732/17 group_recall (with 7B header & without f4 groupId so header hint proves stripping!)
	recallInner := pb.NewWriter().Message(11, func(r *pb.Writer) {
		r.String(1, "u_admin").Message(3, func(item *pb.Writer) {
			item.Varint(1, 321).Varint(2, 1700000501).String(6, "u_alice")
		})
	}).Bytes()
	res, err := DecodeInboundPush(build732(17, true, recallInner), 20002, resolver)
	if err != nil || res == nil {
		t.Fatalf("732/17 failed: %v", err)
	}
	if res.Event.Kind != model.KindGroupRecall || res.Event.GroupID != 500001 || res.Event.UserID != 10001 || res.Event.OperatorID != 10003 || res.Event.Seq != 321 {
		t.Fatalf("unexpected 732/17: %+v", res.Event)
	}

	// 732/12 group_ban (member mute & whole-group mute)
	banInner := pb.NewWriter().Varint(1, 500001).String(4, "u_admin").Message(5, func(d *pb.Writer) {
		d.Varint(1, 1700000502).Message(3, func(st *pb.Writer) { st.String(1, "u_alice").Varint(2, 600) })
	}).Bytes()
	resBan, err := DecodeInboundPush(build732(12, false, banInner), 20002, resolver)
	if err != nil || resBan == nil || resBan.Event.Kind != model.KindGroupMute || resBan.Event.UserID != 10001 || resBan.Event.Duration != 600 || resBan.Event.SubType != "ban" {
		t.Fatalf("unexpected 732/12 member ban: %+v err=%v", resBan, err)
	}
	wholeBanInner := pb.NewWriter().Varint(1, 500001).String(4, "u_admin").Message(5, func(d *pb.Writer) {
		d.Varint(1, 1700000503).Message(3, func(st *pb.Writer) { st.String(1, "").Varint(2, 1) })
	}).Bytes()
	resWhole, err := DecodeInboundPush(build732(12, true, wholeBanInner), 20002, resolver)
	if err != nil || resWhole == nil || resWhole.Event.UserID != 0 || resWhole.Event.Duration != -1 || resWhole.Event.SubType != "ban" {
		t.Fatalf("unexpected 732/12 whole ban: %+v err=%v", resWhole, err)
	}

	// 732/16 emoji_like
	emojiInner := pb.NewWriter().Varint(4, 500001).Message(44, func(f44 *pb.Writer) {
		f44.Message(1, func(f1 *pb.Writer) {
			f1.Message(1, func(r *pb.Writer) {
				r.Varint(1, 8888).Message(2, func(m *pb.Writer) { m.Varint(1, 456) }).
					Message(3, func(d *pb.Writer) { d.String(1, "128077").Varint(2, 2).Varint(3, 3).String(4, "u_alice").Varint(5, 1) })
			})
		})
	}).Bytes()
	resEmoji, err := DecodeInboundPush(build732(16, true, emojiInner), 20002, resolver)
	if err != nil || resEmoji == nil || resEmoji.Event.Kind != model.KindReaction || !resEmoji.Event.Add || resEmoji.Event.EmojiID != "128077" || resEmoji.Event.Count != 3 || resEmoji.Event.OperatorID != 10001 {
		t.Fatalf("unexpected 732/16: %+v err=%v", resEmoji, err)
	}

	// 732/21 essence (add & delete)
	essInner := pb.NewWriter().Message(33, func(e *pb.Writer) {
		e.Varint(1, 500001).Varint(2, 789).Varint(4, 1).Varint(5, 10001).Varint(6, 10003).Varint(7, 1700000600)
	}).Bytes()
	resEss, err := DecodeInboundPush(build732(21, true, essInner), 20002, resolver)
	if err != nil || resEss == nil || resEss.Event.Kind != model.KindEssence || !resEss.Event.Set || resEss.Event.UserID != 10001 || resEss.Event.OperatorID != 10003 {
		t.Fatalf("unexpected 732/21: %+v err=%v", resEss, err)
	}

	// 732/20 poke (busiId=1061) & poke_recall
	pokeInner := pb.NewWriter().Varint(4, 500001).Message(26, func(g *pb.Writer) {
		g.Varint(2, 1061).
			Message(7, func(p *pb.Writer) { p.String(1, "uin_str1").String(2, "u_alice") }).
			Message(7, func(p *pb.Writer) { p.String(1, "uin_str2").String(2, "u_bob") }).
			Message(7, func(p *pb.Writer) { p.String(1, "action_str").String(2, "戳了戳") }).
			Message(7, func(p *pb.Writer) { p.String(1, "suffix_str").String(2, "的头") }).
			String(8, `<gtip><qq uin="10001"/>戳了戳<qq uin="10002"/></gtip>`).
			Varint(10, 9991)
	}).Bytes()
	resPoke, err := DecodeInboundPush(build732(20, true, pokeInner), 20002, resolver)
	if err != nil || resPoke == nil || resPoke.Event.Kind != model.KindPoke || resPoke.Event.SubType != "poke" || resPoke.Event.UserID != 10001 || resPoke.Event.TargetID != 10002 || resPoke.Event.Action != "戳了戳" {
		t.Fatalf("unexpected 732/20 poke: %+v err=%v", resPoke, err)
	}

	pokeRecallInner := pb.NewWriter().Varint(4, 500001).Message(26, func(g *pb.Writer) {
		g.Varint(2, 1061).String(8, `<gtip><qq uin="10001"/>撤回了一个戳一戳<qq uin="10002"/></gtip>`).Varint(10, 9992)
	}).Bytes()
	resPokeRec, err := DecodeInboundPush(build732(20, false, pokeRecallInner), 20002, resolver)
	if err != nil || resPokeRec == nil || resPokeRec.Event.SubType != "poke_recall" || resPokeRec.Event.UserID != 10001 || resPokeRec.Event.TargetID != 10002 {
		t.Fatalf("unexpected 732/20 poke_recall: %+v err=%v", resPokeRec, err)
	}
}

func TestDecodeInboundPushGroupMembershipAndRequests(t *testing.T) {
	resolver := &stubUIDResolver{
		uidToUIN: map[string]int64{"u_alice": 10001, "u_admin": 10003, "u_bot": 20002},
	}

	// 33 -> group_member_join (invite)
	joinBody := pb.NewWriter().Varint(1, 500001).String(3, "u_alice").Varint(4, 131).
		BytesField(5, pb.NewWriter().String(1, "u_admin").Bytes()).Bytes()
	push33 := wrapPushMsg(pb.NewWriter().
		Message(2, func(ch *pb.Writer) { ch.Varint(1, 33).Varint(5, 11).Varint(6, 1700000700) }).
		Message(3, func(mb *pb.Writer) { mb.BytesField(2, joinBody) }).Bytes())
	r33, err := DecodeInboundPush(push33, 20002, resolver)
	if err != nil || r33 == nil || r33.Event.Kind != model.KindMemberJoin || r33.Event.SubType != "invite" || r33.Event.UserID != 10001 || r33.Event.OperatorID != 10003 {
		t.Fatalf("unexpected 33: %+v err=%v", r33, err)
	}

	// 34 -> group_member_leave (kick_me)
	kickMeBody := pb.NewWriter().Varint(1, 500001).String(3, "u_bot").Varint(4, 131).String(5, "u_admin").Bytes()
	push34 := wrapPushMsg(pb.NewWriter().
		Message(2, func(ch *pb.Writer) { ch.Varint(1, 34).Varint(5, 12).Varint(6, 1700000701) }).
		Message(3, func(mb *pb.Writer) { mb.BytesField(2, kickMeBody) }).Bytes())
	r34, err := DecodeInboundPush(push34, 20002, resolver)
	if err != nil || r34 == nil || r34.Event.Kind != model.KindMemberLeave || r34.Event.SubType != "kick_me" || r34.Event.UserID != 20002 || r34.Event.OperatorID != 10003 {
		t.Fatalf("unexpected 34: %+v err=%v", r34, err)
	}

	// 84 -> group_add_request
	addBody := pb.NewWriter().Varint(1, 500001).String(3, "u_alice").String(4, "u_admin").String(5, "please accept").Varint(6, 555).Bytes()
	push84 := wrapPushMsg(pb.NewWriter().
		Message(2, func(ch *pb.Writer) { ch.Varint(1, 84).Varint(6, 1700000702) }).
		Message(3, func(mb *pb.Writer) { mb.BytesField(2, addBody) }).Bytes())
	r84, err := DecodeInboundPush(push84, 20002, resolver)
	if err != nil || r84 == nil || r84.Event.Kind != model.KindGroupAddRequest || r84.Event.GroupID != 500001 || r84.Event.UserID != 10001 || r84.Event.Text != "please accept" {
		t.Fatalf("unexpected 84: %+v err=%v", r84, err)
	}

	// 525/22 & 87 -> group_invite
	invBody := pb.NewWriter().Varint(1, 500001).Varint(2, 666).String(5, "u_admin").String(6, "u_bot").String(10, "welcome").Bytes()
	push525 := wrapPushMsg(pb.NewWriter().
		Message(2, func(ch *pb.Writer) { ch.Varint(1, 525).Varint(2, 22).Varint(6, 1700000703) }).
		Message(3, func(mb *pb.Writer) { mb.BytesField(2, invBody) }).Bytes())
	r525, err := DecodeInboundPush(push525, 20002, resolver)
	if err != nil || r525 == nil || r525.Event.Kind != model.KindGroupInvite || r525.Event.EventType != 22 || r525.Event.InvitorID != 10003 || r525.Event.InvitedID != 20002 {
		t.Fatalf("unexpected 525/22: %+v err=%v", r525, err)
	}

	push87 := wrapPushMsg(pb.NewWriter().
		Message(2, func(ch *pb.Writer) { ch.Varint(1, 87).Varint(6, 1700000704) }).
		Message(3, func(mb *pb.Writer) { mb.BytesField(2, invBody) }).Bytes())
	r87, err := DecodeInboundPush(push87, 20002, resolver)
	if err != nil || r87 == nil || r87.Event.Kind != model.KindGroupInvite || r87.Event.EventType != 2 {
		t.Fatalf("unexpected 87: %+v err=%v", r87, err)
	}

	// 525 with subType != 22 ignored cleanly
	push525Other := wrapPushMsg(pb.NewWriter().
		Message(2, func(ch *pb.Writer) { ch.Varint(1, 525).Varint(2, 99) }).
		Message(3, func(mb *pb.Writer) { mb.BytesField(2, invBody) }).Bytes())
	if rIgn, err := DecodeInboundPush(push525Other, 20002, resolver); err != nil || rIgn != nil {
		t.Fatalf("expected (nil,nil) for 525/99, got (%+v,%v)", rIgn, err)
	}

	// Empty body -> (nil, nil), malformed protobuf -> *pb.DecodeError
	if rEmpty, err := DecodeInboundPush(nil, 20002, resolver); err != nil || rEmpty != nil {
		t.Fatalf("empty body expected (nil,nil), got (%v,%v)", rEmpty, err)
	}
	_, err = DecodeInboundPush([]byte{0x0b}, 20002, resolver) // illegal wire type 3
	var de *pb.DecodeError
	if !errors.As(err, &de) {
		t.Fatalf("expected *pb.DecodeError, got %v", err)
	}
}
