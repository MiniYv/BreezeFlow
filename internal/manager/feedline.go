package manager

// event.go — the human-readable event feed: one line per protocol event, the
// format agreed with the operator. Debug extras and raw records stay out unless
// the level is debug.

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"obrt/internal/model"
	"obrt/internal/obs"
)

// Event symbols: SYS uses the four-pointed star, MSG a direction arrow and EVNT
// a filled circle, each coloured by role.
// directionGlyph picks the arrow and colour for a message by direction.
func directionGlyph(sent bool) (string, string) {
	if sent {
		return "→", obs.AnsiSakura // outgoing: sakura pink
	}
	return "←", obs.AnsiBlue // incoming: blue
}

// conversation renders [群:名(号)] or [私] for the event target.
func conversation(ev model.Event) string {
	if ev.GroupID > 0 {
		name := ev.GroupName
		if name == "" {
			name = "?"
		}
		return fmt.Sprintf("[群:%s(%d)]", name, ev.GroupID)
	}
	return "[私]"
}

// person renders 昵称(号), falling back to whichever part exists.
func person(nick string, uin int64) string {
	switch {
	case nick != "" && uin > 0:
		return fmt.Sprintf("%s(%d)", nick, uin)
	case uin > 0:
		return fmt.Sprintf("(%d)", uin)
	case nick != "":
		return nick
	}
	return "?"
}

// textOf collapses the element list into one short, safe line: rich media
// becomes a summary, links are truncated, control bytes are stripped.
func textOf(ev model.Event) string {
	if ev.Text != "" {
		return sanitise(ev.Text)
	}
	parts := make([]string, 0, len(ev.Elements))
	for _, el := range ev.Elements {
		switch el.Type {
		case model.ElemImage:
			parts = append(parts, mediaLabel("图片", el.Size))
		case model.ElemFile:
			parts = append(parts, mediaLabel("文件 "+el.Name, el.Size))
		case model.ElemRecord:
			parts = append(parts, fmt.Sprintf("[语音 %ds]", el.Duration))
		case model.ElemVideo:
			parts = append(parts, fmt.Sprintf("[视频 %ds]", el.Duration))
		case model.ElemFace:
			parts = append(parts, fmt.Sprintf("[表情 %d]", el.FaceID))
		case model.ElemForward:
			label := el.Summary
			if label == "" {
				label = "[聊天记录]"
			}
			parts = append(parts, label)
		case model.ElemJSON, model.ElemXML, model.ElemMarkdown:
			// Cards show their extracted label; no CQ codes, no raw JSON.
			label := el.Text
			if el.Type == model.ElemJSON {
				label = arkCardLabel(el.Text)
			}
			if label != "" {
				parts = append(parts, "[卡片 "+label+"]")
			} else {
				parts = append(parts, "[卡片]")
			}
		}
	}
	if len(parts) == 0 {
		return "[空消息]"
	}
	return sanitise(strings.Join(parts, " "))
}

// mediaLabel appends a human size when one is known.
func mediaLabel(label string, size int64) string {
	if size <= 0 {
		return "[" + label + "]"
	}
	return fmt.Sprintf("[%s %s]", label, humanSize(size))
}

func humanSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1fMB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1fKB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%dB", n)
	}
}

// sanitise strips control bytes and collapses newlines so one event stays one
// line in the console.
func sanitise(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r == '\n' || r == '\r' || r == '\t' {
			b.WriteByte(' ')
			continue
		}
		if r < 0x20 || r == 0x7f {
			continue
		}
		b.WriteRune(r)
	}
	// No length cap: cutting a UTF-8 string by bytes splits characters, and the
	// operator wants full text.
	return b.String()
}

// FeedLine renders one event in the agreed console format:
//
//	02:08:29 [INFO] ● MSG [群:技术交流(234567890)] 李四(10086) → 群: 吃饭去不去
func (l *qqLink) FeedLine(ev model.Event) string {
	level := "INFO"
	colour := obs.AnsiTeal
	if ev.Kind.IsMessage() && !ev.IsSelfSent() {
		// Incoming messages read slightly dimmer than system lines.
		colour = obs.AnsiMute
	}

	var body string
	switch ev.Kind {
	case model.KindFriendMessage, model.KindGroupMessage, model.KindTempMessage:
		body = l.messageBody(ev)
	case model.KindFriendRecall, model.KindGroupRecall:
		body = recallBody(ev)
	case model.KindPoke:
		body = pokeBody(ev)
	case model.KindProfileLike:
		body = likeBody(ev)
	case model.KindInputStatus:
		body = fmt.Sprintf("输入状态: %s %s", person(ev.Nick, ev.UserID), ev.Text)
	case model.KindFriendAdd:
		body = fmt.Sprintf("好友添加: %s", person(ev.Nick, ev.UserID))
	case model.KindFriendRequest:
		body = fmt.Sprintf("好友申请: %s", person(ev.Nick, ev.UserID))
		if ev.Text != "" {
			body += fmt.Sprintf(" 留言: %s", sanitise(ev.Text))
		}
	case model.KindGroupAddRequest:
		body = fmt.Sprintf("加群申请: %s 申请加入 %s", person(ev.Nick, ev.UserID), conversation(ev))
		if ev.Text != "" {
			body += fmt.Sprintf(" 留言: %s", sanitise(ev.Text))
		}
	case model.KindGroupInvite:
		body = fmt.Sprintf("入群邀请: %s 邀请加入 %s", person(ev.Nick, ev.UserID), conversation(ev))
		if ev.Text != "" {
			body += fmt.Sprintf(" 留言: %s", sanitise(ev.Text))
		}
	case model.KindMemberJoin:
		body = fmt.Sprintf("入群: %s 加入 %s", person(ev.Nick, ev.UserID), conversation(ev))
		if ev.SubType == "invite" && ev.TargetNick != "" {
			body += fmt.Sprintf("（邀请人 %s）", ev.TargetNick)
		}
	case model.KindMemberLeave:
		body = fmt.Sprintf("退群: %s 离开 %s", person(ev.Nick, ev.UserID), conversation(ev))
		if op := opWho(ev); op != "" {
			body += fmt.Sprintf("（操作 %s）", op)
		}
	case model.KindGroupMute:
		body = muteBody(ev)
	case model.KindGroupAdmin:
		if ev.Set {
			body = fmt.Sprintf("管理员: %s 在%s被设为管理员", person(ev.Nick, ev.UserID), conversation(ev))
		} else {
			body = fmt.Sprintf("管理员: %s 在%s被取消管理员", person(ev.Nick, ev.UserID), conversation(ev))
		}
		if op := opWho(ev); op != "" {
			body += fmt.Sprintf("（操作 %s）", op)
		}
	case model.KindCardChange:
		oldCard, newCard := ev.CardOld, ev.CardNew
		if oldCard == "" {
			oldCard = "无"
		}
		if newCard == "" {
			newCard = "无"
		}
		body = fmt.Sprintf("名片: %s 在%s 名片 %s → %s", person(ev.Nick, ev.UserID), conversation(ev), oldCard, newCard)
	case model.KindTitleChange:
		title := ev.Title
		if title == "" {
			title = "无"
		}
		body = fmt.Sprintf("头衔: %s 在%s 头衔变更为 %s", person(ev.Nick, ev.UserID), conversation(ev), title)
	case model.KindGroupNameChange:
		oldName := ev.Text
		if oldName == "" {
			oldName = "?"
		}
		if ev.OperatorID > 0 {
			body = fmt.Sprintf("群名变更: %s 在%s 改名 %s → %s", person(ev.Nick, ev.OperatorID), conversation(ev), oldName, ev.NewName)
		} else {
			body = fmt.Sprintf("群名变更: [群:%d] %s → %s", ev.GroupID, oldName, ev.NewName)
		}
	case model.KindBotOffline:
		body = "协议端掉线: " + ev.Text
	case model.KindFriendDelete:
		body = fmt.Sprintf("好友删除: %s", person(ev.Nick, ev.UserID))
	case model.KindDeviceOnline:
		body = fmt.Sprintf("设备上线: %s", person(ev.DeviceName, ev.UserID))
	case model.KindDeviceOffline:
		body = fmt.Sprintf("设备下线: %s", person(ev.DeviceName, ev.UserID))
	case model.KindGroupAnnouncement:
		body = fmt.Sprintf("群公告: %s 在%s发布公告: %s", person(ev.Nick, ev.OperatorID), conversation(ev), sanitise(ev.Text))
	case model.KindBFCallState:
		body = l.callBody(ev)
	default:
		// Undefined kinds stay out of the feed at info level.
		return ""
	}

	// The line header shows when the runtime saw the event: QQ server clocks can
	// drift, and mixed sources used to render out of order.
	ts := time.Now().Format("15:04:05.000")
	mark := obs.EvntMark
	if ev.Kind.IsMessage() {
		mark = obs.MsgMark
	}
	return "[" + strings.ToUpper(level) + "] [" + ts + "] " + mark + " " + classify(ev) + " " + colour + body + obs.AnsiReset
}

func classify(ev model.Event) string {
	if ev.Kind.IsMessage() {
		return "MSG "
	}
	return "EVNT"
}

func (l *qqLink) messageBody(ev model.Event) string {
	arrow, colour := directionGlyph(ev.IsSelfSent())
	// A private line reads sender then receiver: self sends show the peer as
	// target, incoming show the peer as sender. The peer nick comes with the
	// record; the account side collapses to 我.
	if ev.GroupID == 0 {
		// A self-sent echo's ev.Nick is the local profile nick (QQ fills it
		// wrongly), so the peer side comes from the nickfill cache and shows
		// the bare number until the resolver answers.
		if ev.IsSelfSent() {
			peer := l.peerNickFor(ev.PeerID)
			return fmt.Sprintf("%s[私] 我 %s %s: %s", colour, arrow, peer, textOf(ev))
		}
		peer := person(ev.Nick, ev.UserID)
		return fmt.Sprintf("%s[私] %s %s 我: %s", colour, peer, arrow, textOf(ev))
	}
	who := person(ev.Nick, ev.UserID)
	if ev.IsSelfSent() {
		who = "我"
	}
	at := ""
	for _, el := range ev.Elements {
		if el.Type == model.ElemAt {
			at = " @"
			break
		}
	}
	return fmt.Sprintf("%s%s %s → 群%s: %s", colour, conversation(ev), who, at, textOf(ev))
}
func recallBody(ev model.Event) string {
	// The operator is who pulled the trigger; the original author is only the
	// context. An unresolved operator must show as unknown, never as 我.
	who := ""
	switch {
	case ev.OperatorID == ev.SelfUIN && ev.SelfUIN > 0:
		who = "我"
	case ev.OperatorID > 0:
		who = person(ev.Nick, ev.OperatorID)
	case ev.UserID == ev.SelfUIN && ev.SelfUIN > 0:
		// Only when the author himself recalled (private chats have no operator
		// field) does 我 actually mean this account.
		who = "我"
	default:
		who = person(ev.Nick, ev.OperatorID)
		if who == "?" {
			who = "未知"
		}
	}
	return fmt.Sprintf("撤回: %s 在%s撤回消息", who, conversation(ev))
}

func pokeBody(ev model.Event) string {
	target := person(ev.TargetNick, ev.TargetID)
	if target == "?" {
		target = fmt.Sprintf("(%d)", ev.TargetID)
	}
	// A self poke shows as 我: QQ's poke JSON nick can carry a stale or
	// group-scoped title that is not the account's current nickname.
	if ev.SelfUIN > 0 && ev.UserID == ev.SelfUIN {
		return fmt.Sprintf("戳一戳: 我 戳了戳 %s", target)
	}
	return fmt.Sprintf("戳一戳: %s 戳了戳 %s", person(ev.Nick, ev.UserID), target)
}

func likeBody(ev model.Event) string {
	return fmt.Sprintf("点赞: 来自 %s(%d) ×%d", ev.Nick, ev.OperatorID, ev.Times)
}

// callBody renders one voice-call control transition for the console feed. The
// state is the closed set from model.CallState; the peer side is the call target
// with its cached nickname resolved like every other event.
func (l *qqLink) callBody(ev model.Event) string {
	peer := l.peerNickFor(ev.UserID)
	switch ev.State {
	case model.CallStateCalling:
		return fmt.Sprintf("音频通话: 正在呼叫 %s ...", peer)
	case model.CallStateRinging:
		return fmt.Sprintf("音频通话: %s 来电响铃...", peer)
	case model.CallStateConnected:
		return fmt.Sprintf("音频通话: 与 %s 通话中...", peer)
	case model.CallStateHangup, model.CallStateEnded:
		return fmt.Sprintf("音频通话: 与 %s 已挂断", peer)
	case model.CallStateFailed:
		return fmt.Sprintf("音频通话: 向 %s 发起失败", peer)
	case model.CallStateTimeout:
		return fmt.Sprintf("音频通话: 向 %s 呼叫超时", peer)
	default: // dialing, requested, unverified
		return fmt.Sprintf("音频通话: 向 %s 发起通话中...", peer)
	}
}

// opWho renders the operator side of a group notice: "我" when this account
// acted, the resolved nickname otherwise, or empty when no operator is known.
func opWho(ev model.Event) string {
	if ev.OperatorID == 0 {
		return ""
	}
	if ev.SelfUIN > 0 && ev.OperatorID == ev.SelfUIN {
		return "我"
	}
	return person(ev.TargetNick, ev.OperatorID)
}

func muteBody(ev model.Event) string {
	// Whole-group mute rides user 0 with a negative duration (on) or zero (off).
	if ev.UserID == 0 {
		op := opWho(ev)
		if ev.Duration < 0 {
			if op != "" {
				return fmt.Sprintf("全体禁言: 在%s（操作 %s）", conversation(ev), op)
			}
			return fmt.Sprintf("全体禁言: 在%s", conversation(ev))
		}
		if op != "" {
			return fmt.Sprintf("解除全体禁言: 在%s（操作 %s）", conversation(ev), op)
		}
		return fmt.Sprintf("解除全体禁言: 在%s", conversation(ev))
	}
	who := person(ev.Nick, ev.UserID)
	op := opWho(ev)
	if ev.Duration <= 0 {
		if op != "" {
			return fmt.Sprintf("解除禁言: %s 在%s（操作 %s）", who, conversation(ev), op)
		}
		return fmt.Sprintf("解除禁言: %s 在%s", who, conversation(ev))
	}
	if op != "" {
		return fmt.Sprintf("禁言: %s 在%s %d分钟（操作 %s）", who, conversation(ev), ev.Duration/60, op)
	}
	return fmt.Sprintf("禁言: %s 在%s %d分钟", who, conversation(ev), ev.Duration/60)
}

// stamp renders the [LEVEL] tag that follows the timestamp.
func stamp(level string) string {
	return "[" + strings.ToUpper(level) + "]"
}

var _ = time.Now

// peerNickFor returns the cached nickname of a self-send peer, or the bare
// number when the peer is still unresolved. A cache miss now asks the profile
// store once instead of falling straight through, so a deleted friend on a call
// event still resolves a name.
func (l *qqLink) peerNickFor(peerID int64) string {
	uin := strconv.FormatInt(peerID, 10)
	if nick := l.friendNick(uin); nick != "" {
		return fmt.Sprintf("%s(%d)", nick, peerID)
	}
	if svc, err := l.groupSvc(); err == nil {
		if nick := l.resolvePeerNick(svc, uin, peerID); nick != "" {
			return fmt.Sprintf("%s(%d)", nick, peerID)
		}
	}
	return fmt.Sprintf("(%d)", peerID)
}
