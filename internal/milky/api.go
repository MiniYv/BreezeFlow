package milky

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"time"

	"obrt/internal/model"
)

// Dispatcher routes Milky 1.0 API endpoints to a BreezeFlow Backend.
type Dispatcher struct {
	be Backend
}

// NewDispatcher creates a Milky API dispatcher over be.
func NewDispatcher(be Backend) *Dispatcher {
	return &Dispatcher{be: be}
}

// Execute invokes a single Milky API endpoint with a JSON object payload.
func (d *Dispatcher) Execute(ctx context.Context, endpoint string, rawParams []byte) Response {
	endpoint = strings.TrimPrefix(strings.TrimSpace(endpoint), "/")
	if endpoint == "" {
		return Fail(-400, "missing milky endpoint")
	}
	params := map[string]json.RawMessage{}
	if len(strings.TrimSpace(string(rawParams))) > 0 {
		if err := json.Unmarshal(rawParams, &params); err != nil {
			return Fail(-400, fmt.Sprintf("invalid json body: %v", err))
		}
	}

	switch endpoint {
	// --- System ---
	case "get_login_info":
		uin, nick := d.be.Identity()
		return OK(map[string]any{
			"uin":      uin,
			"nickname": nick,
		})

	case "get_impl_info":
		return OK(map[string]any{
			"impl_name":          ImplName,
			"impl_version":       d.be.AppVersion(),
			"qq_protocol_version": "NTQQ",
			"qq_protocol_type":   runtime.GOOS,
			"milky_version":      ProtocolVersion,
		})

	case "get_user_profile":
		uid := paramInt64(params, "user_id")
		if uid <= 0 {
			return Fail(-400, "user_id is required")
		}
		nick, err := d.be.UserNick(ctx, uid)
		if err != nil {
			return mapErr(err)
		}
		return OK(map[string]any{
			"nickname": nick,
			"qid":      "",
			"age":      0,
			"sex":      "unknown",
			"remark":   "",
			"bio":      "",
			"level":    0,
			"country":  "",
			"city":     "",
			"school":   "",
		})

	case "get_friend_list":
		friends, err := d.be.Friends(ctx)
		if err != nil {
			return mapErr(err)
		}
		list := make([]map[string]any, 0, len(friends))
		for _, f := range friends {
			list = append(list, map[string]any{
				"user_id":  f.UIN,
				"nickname": f.Nickname,
				"remark":   f.Remark,
				"sex":      "unknown",
				"qid":      "",
			})
		}
		return OK(map[string]any{"friends": list})

	case "get_friend_info":
		uid := paramInt64(params, "user_id")
		if uid <= 0 {
			return Fail(-400, "user_id is required")
		}
		friends, err := d.be.Friends(ctx)
		if err != nil {
			return mapErr(err)
		}
		for _, f := range friends {
			if f.UIN == uid {
				return OK(map[string]any{
					"friend": map[string]any{
						"user_id":  f.UIN,
						"nickname": f.Nickname,
						"remark":   f.Remark,
						"sex":      "unknown",
						"qid":      "",
					},
				})
			}
		}
		return Fail(-404, fmt.Sprintf("friend %d not found", uid))

	case "get_group_list":
		force := paramBool(params, "no_cache")
		groups, err := d.be.Groups(ctx, force)
		if err != nil {
			return mapErr(err)
		}
		list := make([]map[string]any, 0, len(groups))
		for _, g := range groups {
			list = append(list, map[string]any{
				"group_id":         g.Code,
				"group_name":       g.Name,
				"member_count":     0,
				"max_member_count": 0,
			})
		}
		return OK(map[string]any{"groups": list})

	case "get_group_info":
		gid := paramInt64(params, "group_id")
		if gid <= 0 {
			return Fail(-400, "group_id is required")
		}
		force := paramBool(params, "no_cache")
		groups, err := d.be.Groups(ctx, force)
		if err != nil {
			return mapErr(err)
		}
		for _, g := range groups {
			if g.Code == gid {
				return OK(map[string]any{
					"group": map[string]any{
						"group_id":         g.Code,
						"group_name":       g.Name,
						"member_count":     0,
						"max_member_count": 0,
					},
				})
			}
		}
		return Fail(-404, fmt.Sprintf("group %d not found", gid))

	case "get_group_member_list":
		gid := paramInt64(params, "group_id")
		if gid <= 0 {
			return Fail(-400, "group_id is required")
		}
		force := paramBool(params, "no_cache")
		members, err := d.be.GroupMembers(ctx, gid, force)
		if err != nil {
			return mapErr(err)
		}
		list := make([]map[string]any, 0, len(members))
		for _, m := range members {
			list = append(list, formatGroupMember(gid, m))
		}
		return OK(map[string]any{"members": list})

	case "get_group_member_info":
		gid := paramInt64(params, "group_id")
		uid := paramInt64(params, "user_id")
		if gid <= 0 || uid <= 0 {
			return Fail(-400, "group_id and user_id are required")
		}
		force := paramBool(params, "no_cache")
		m, err := d.be.GroupMember(ctx, gid, uid, force)
		if err != nil {
			return mapErr(err)
		}
		return OK(map[string]any{"member": formatGroupMember(gid, m)})

	case "get_cookies":
		domain := paramString(params, "domain")
		if domain == "" {
			domain = "qzone.qq.com"
		}
		pskey, err := d.be.PSKey(ctx, domain)
		if err != nil {
			return mapErr(err)
		}
		uin := d.be.SelfID()
		return OK(map[string]any{
			"cookies": fmt.Sprintf("uin=o%d; p_uin=o%d; p_skey=%s", uin, uin, pskey),
		})

	case "get_csrf_token":
		domain := paramString(params, "domain")
		if domain == "" {
			domain = "qzone.qq.com"
		}
		pskey, err := d.be.PSKey(ctx, domain)
		if err != nil {
			return mapErr(err)
		}
		return OK(map[string]any{
			"csrf_token": fmt.Sprintf("%d", bknHash(pskey)),
		})

	// --- Message ---
	case "send_private_message":
		uid := paramInt64(params, "user_id")
		if uid <= 0 {
			return Fail(-400, "user_id is required")
		}
		segs, err := paramSegments(params, "message")
		if err != nil {
			return Fail(-400, err.Error())
		}
		els := ToModelElements(segs)
		if len(els) == 0 {
			return Fail(-400, "empty message segments")
		}
		res, err := d.be.Send(ctx, model.SendRequest{PeerID: uid, Elements: els})
		if err != nil {
			return mapErr(err)
		}
		seq := res.Seq
		if seq == 0 {
			seq = int64(res.MessageID)
		}
		return OK(map[string]any{
			"message_seq": seq,
			"time":        time.Now().Unix(),
		})

	case "send_group_message":
		gid := paramInt64(params, "group_id")
		if gid <= 0 {
			return Fail(-400, "group_id is required")
		}
		segs, err := paramSegments(params, "message")
		if err != nil {
			return Fail(-400, err.Error())
		}
		els := ToModelElements(segs)
		if len(els) == 0 {
			return Fail(-400, "empty message segments")
		}
		res, err := d.be.Send(ctx, model.SendRequest{GroupID: gid, Elements: els})
		if err != nil {
			return mapErr(err)
		}
		seq := res.Seq
		if seq == 0 {
			seq = int64(res.MessageID)
		}
		return OK(map[string]any{
			"message_seq": seq,
			"time":        time.Now().Unix(),
		})

	case "recall_private_message":
		uid := paramInt64(params, "user_id")
		seq := paramInt64(params, "message_seq")
		if uid <= 0 || seq <= 0 {
			return Fail(-400, "user_id and message_seq are required")
		}
		if err := d.be.Delete(ctx, model.DeleteRequest{PeerID: uid, Seq: seq}); err != nil {
			return mapErr(err)
		}
		return OK(nil)

	case "recall_group_message":
		gid := paramInt64(params, "group_id")
		seq := paramInt64(params, "message_seq")
		if gid <= 0 || seq <= 0 {
			return Fail(-400, "group_id and message_seq are required")
		}
		if err := d.be.Delete(ctx, model.DeleteRequest{GroupID: gid, Seq: seq}); err != nil {
			return mapErr(err)
		}
		return OK(nil)

	case "get_message":
		scene := paramString(params, "message_scene")
		peerID := paramInt64(params, "peer_id")
		seq := paramInt64(params, "message_seq")
		if seq <= 0 {
			return Fail(-400, "message_seq is required")
		}
		if rec, ok := d.be.Lookup(int32(seq)); ok {
			return OK(map[string]any{
				"message": map[string]any{
					"message_scene": sceneOrDefault(scene, rec.GroupID > 0),
					"peer_id":       peerOrDefault(peerID, rec.GroupID, rec.PeerID),
					"message_seq":   rec.Seq,
					"sender_id":     rec.UserID,
					"time":          rec.Time,
					"segments":      []Segment{},
				},
			})
		}
		return Fail(-404, fmt.Sprintf("message seq %d not found in local index", seq))

	case "get_history_messages":
		scene := paramString(params, "message_scene")
		peerID := paramInt64(params, "peer_id")
		limit := int(paramInt64(params, "limit"))
		if limit <= 0 {
			limit = 20
		}
		if peerID <= 0 {
			return Fail(-400, "peer_id is required")
		}
		var evs []model.Event
		var err error
		if scene == "group" {
			evs, err = d.be.HistoryEvents(ctx, peerID, limit)
		} else {
			evs, err = d.be.PrivateHistoryEvents(ctx, peerID, limit)
		}
		if err != nil {
			return mapErr(err)
		}
		msgs := make([]map[string]any, 0, len(evs))
		var nextSeq int64
		for _, ev := range evs {
			msgs = append(msgs, projectIncomingMessage(ev, ev.Time.Unix()))
			if nextSeq == 0 || (ev.Seq > 0 && ev.Seq < nextSeq) {
				nextSeq = ev.Seq
			}
		}
		out := map[string]any{"messages": msgs}
		if nextSeq > 1 {
			out["next_message_seq"] = nextSeq - 1
		}
		return OK(out)

	case "get_resource_temp_url", "get_private_file_download_url", "get_group_file_download_url":
		ref := paramString(params, "resource_id")
		if ref == "" {
			ref = paramString(params, "file_id")
		}
		if ref == "" {
			return Fail(-400, "resource_id or file_id is required")
		}
		if u, ok := d.be.MediaURL(ref); ok {
			if endpoint == "get_resource_temp_url" {
				return OK(map[string]any{"url": u})
			}
			return OK(map[string]any{"download_url": u})
		}
		return Fail(-404, "resource url not cached")

	case "mark_message_as_read":
		return OK(nil)

	// --- Friend ---
	case "send_friend_nudge":
		uid := paramInt64(params, "user_id")
		if uid <= 0 {
			return Fail(-400, "user_id is required")
		}
		target := uid
		if paramBool(params, "is_self") {
			target = d.be.SelfID()
		}
		if err := d.be.Poke(ctx, model.PokeRequest{PeerID: uid, TargetID: target}); err != nil {
			return mapErr(err)
		}
		return OK(nil)

	case "send_profile_like":
		uid := paramInt64(params, "user_id")
		count := int(paramInt64(params, "count"))
		if uid <= 0 {
			return Fail(-400, "user_id is required")
		}
		if count <= 0 {
			count = 1
		}
		if _, err := d.be.Like(ctx, model.LikeRequest{PeerID: uid, Times: count}); err != nil {
			return mapErr(err)
		}
		return OK(nil)

	// --- Group ---
	case "set_group_name":
		gid := paramInt64(params, "group_id")
		name := paramString(params, "new_group_name")
		if name == "" {
			name = paramString(params, "name")
		}
		if gid <= 0 || name == "" {
			return Fail(-400, "group_id and new_group_name are required")
		}
		if err := d.be.RenameGroup(ctx, gid, name); err != nil {
			return mapErr(err)
		}
		return OK(nil)

	case "set_group_member_card":
		gid := paramInt64(params, "group_id")
		uid := paramInt64(params, "user_id")
		card := paramString(params, "card")
		if gid <= 0 || uid <= 0 {
			return Fail(-400, "group_id and user_id are required")
		}
		if err := d.be.SetMemberCard(ctx, gid, uid, card); err != nil {
			return mapErr(err)
		}
		return OK(nil)

	case "set_group_member_admin":
		gid := paramInt64(params, "group_id")
		uid := paramInt64(params, "user_id")
		isSet := paramBool(params, "is_set")
		if gid <= 0 || uid <= 0 {
			return Fail(-400, "group_id and user_id are required")
		}
		if err := d.be.SetGroupAdmin(ctx, gid, uid, isSet); err != nil {
			return mapErr(err)
		}
		return OK(nil)

	case "set_group_member_mute":
		gid := paramInt64(params, "group_id")
		uid := paramInt64(params, "user_id")
		dur := int32(paramInt64(params, "duration"))
		if gid <= 0 || uid <= 0 {
			return Fail(-400, "group_id and user_id are required")
		}
		if err := d.be.BanMember(ctx, gid, uid, dur); err != nil {
			return mapErr(err)
		}
		return OK(nil)

	case "set_group_whole_mute", "set_group_mute":
		gid := paramInt64(params, "group_id")
		mute := paramBool(params, "is_mute") || paramBool(params, "mute")
		if gid <= 0 {
			return Fail(-400, "group_id is required")
		}
		if err := d.be.WholeBan(ctx, gid, mute); err != nil {
			return mapErr(err)
		}
		return OK(nil)

	case "kick_group_member":
		gid := paramInt64(params, "group_id")
		uid := paramInt64(params, "user_id")
		reject := paramBool(params, "reject_add_request")
		if gid <= 0 || uid <= 0 {
			return Fail(-400, "group_id and user_id are required")
		}
		if err := d.be.KickMember(ctx, gid, uid, reject); err != nil {
			return mapErr(err)
		}
		return OK(nil)

	case "quit_group", "leave_group":
		gid := paramInt64(params, "group_id")
		if gid <= 0 {
			return Fail(-400, "group_id is required")
		}
		if err := d.be.LeaveGroup(ctx, gid, false); err != nil {
			return mapErr(err)
		}
		return OK(nil)

	case "send_group_nudge":
		gid := paramInt64(params, "group_id")
		uid := paramInt64(params, "user_id")
		if gid <= 0 || uid <= 0 {
			return Fail(-400, "group_id and user_id are required")
		}
		if err := d.be.Poke(ctx, model.PokeRequest{GroupID: gid, PeerID: gid, TargetID: uid}); err != nil {
			return mapErr(err)
		}
		return OK(nil)

	case "accept_group_request", "reject_group_request", "accept_group_invitation", "reject_group_invitation":
		gid := paramInt64(params, "group_id")
		seq := paramInt64(params, "notification_seq")
		if seq == 0 {
			seq = paramInt64(params, "invitation_seq")
		}
		if gid <= 0 || seq <= 0 {
			return Fail(-400, "group_id and notification_seq/invitation_seq are required")
		}
		approve := strings.HasPrefix(endpoint, "accept_")
		reason := paramString(params, "reason")
		evType := 84
		if strings.Contains(endpoint, "invitation") {
			evType = 87
		}
		flag := fmt.Sprintf("%d:%d:%d", gid, seq, evType)
		if err := d.be.HandleGroupRequest(ctx, flag, approve, reason); err != nil {
			return mapErr(err)
		}
		return OK(nil)

	default:
		return Fail(-404, fmt.Sprintf("unsupported milky endpoint: %s", endpoint))
	}
}

func formatGroupMember(gid int64, m model.GroupMember) map[string]any {
	role := m.Role
	if role == "" {
		role = "member"
	}
	lvl, _ := strconv.Atoi(m.Level)
	return map[string]any{
		"group_id":       gid,
		"user_id":        m.UIN,
		"nickname":       m.Nickname,
		"card":           m.Card,
		"title":          m.Title,
		"level":          lvl,
		"role":           role,
		"join_time":      m.JoinTime,
		"last_sent_time": m.LastSentTime,
		"sex":            m.Sex,
	}
}

func mapErr(err error) Response {
	if errors.Is(err, model.ErrOffline) {
		return Fail(-503, err.Error())
	}
	if errors.Is(err, model.ErrHostTimeout) {
		return Fail(-504, err.Error())
	}
	return Fail(-500, err.Error())
}

func bknHash(skey string) int64 {
	var hash int64 = 5381
	for i := 0; i < len(skey); i++ {
		hash += (hash << 5) + int64(skey[i])
	}
	return hash & 0x7fffffff
}

func sceneOrDefault(scene string, isGroup bool) string {
	if scene != "" {
		return scene
	}
	if isGroup {
		return "group"
	}
	return "friend"
}

func peerOrDefault(peer, groupID, friendID int64) int64 {
	if peer > 0 {
		return peer
	}
	if groupID > 0 {
		return groupID
	}
	return friendID
}

func paramInt64(m map[string]json.RawMessage, key string) int64 {
	raw, ok := m[key]
	if !ok {
		return 0
	}
	var n int64
	if json.Unmarshal(raw, &n) == nil {
		return n
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		v, _ := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
		return v
	}
	return 0
}

func paramString(m map[string]json.RawMessage, key string) string {
	raw, ok := m[key]
	if !ok {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return ""
}

func paramBool(m map[string]json.RawMessage, key string) bool {
	raw, ok := m[key]
	if !ok {
		return false
	}
	var b bool
	if json.Unmarshal(raw, &b) == nil {
		return b
	}
	return false
}

func paramSegments(m map[string]json.RawMessage, key string) ([]Segment, error) {
	raw, ok := m[key]
	if !ok {
		return nil, fmt.Errorf("missing %s", key)
	}
	var segs []Segment
	if err := json.Unmarshal(raw, &segs); err == nil {
		return segs, nil
	}
	var plain string
	if err := json.Unmarshal(raw, &plain); err == nil {
		return []Segment{{Type: "text", Data: map[string]any{"text": plain}}}, nil
	}
	return nil, fmt.Errorf("invalid %s segments", key)
}
