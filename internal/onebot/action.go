package onebot

import (
	"context"
	"encoding/json"
	"fmt"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"time"

	"obrt/internal/manager/permission"
	"obrt/internal/model"
	"obrt/internal/onebot/actions"
	"obrt/internal/onebot/convert"
	"obrt/internal/onebot/msgparse"
)

func nowUnix() int64 { return time.Now().Unix() }

func (e *Engine) registerActions() {
	e.registry = actions.Build(e)
}

func (e *Engine) Execute(ctx context.Context, req model.ActionRequest) (res model.ActionResult) {
	e.actionsIn.Add(1)
	entry, ok := e.registry.Resolve(req.Action)
	if !ok {
		e.actionsFail.Add(1)
		e.noteFailure(req.Action, model.RetUnknownAction, "unknown action")
		if e.perm != nil {
			e.perm.AuditUnknown(ctx, e.cfg.InstanceID, req.Action, req.Params)
		}
		// An unknown name used to bump the counter with no log line, so a panel
		// number could not be traced back to anything. Name it here, but at
		// debug: an internet-exposed endpoint sees these from scanners in bulk.
		if e.log != nil {
			e.log.Debugf("action %s failed retcode=%d wording=%q (not registered)",
				req.Action, model.RetUnknownAction, "unknown action")
		}
		return model.Fail(model.RetUnknownAction, "unknown action: %s", req.Action).WithEcho(req.Echo)
	}
	var lease *permission.Lease
	if e.perm != nil {
		principal, hasPrincipal := model.PrincipalFrom(ctx)
		var dec permission.Decision
		lease, dec = e.perm.Begin(ctx, permission.Request{
			Principal: principal, HasPrincipal: hasPrincipal,
			InstanceID: e.cfg.InstanceID, Action: entry.Doc.Name, Params: req.Params,
		})
		if lease == nil {
			e.actionsFail.Add(1)
			e.noteFailure(entry.Doc.Name, dec.Retcode, dec.Wording)
			if e.log != nil {
				e.log.Warnf("action %s rejected retcode=%d outcome=%s wording=%q",
					entry.Doc.Name, dec.Retcode, dec.Outcome, dec.Wording)
			}
			return model.Fail(dec.Retcode, "%s", dec.Wording).WithEcho(req.Echo)
		}
	}
	defer func() {
		if r := recover(); r != nil {
			e.actionsFail.Add(1)
			if e.log != nil {
				e.log.Errorf("action %s panicked: %v\n%s", req.Action, r, debug.Stack())
			}
			res = model.Fail(model.RetInternal, "internal error").WithEcho(req.Echo)
		}
		if lease != nil {
			lease.Finish(res.Retcode)
		}
	}()

	actx, cancel := context.WithTimeout(ctx, e.cfg.CommandTimeout)
	defer cancel()

	out := e.registry.Execute(actx, entry, req.Params)
	if out.Failed() {
		e.actionsFail.Add(1)
		e.noteFailure(req.Action, out.Retcode, out.Wording)
		if e.log != nil {
			e.log.Warnf("action %s failed retcode=%d wording=%q", req.Action, out.Retcode, out.Wording)
		}
	} else if e.log != nil {
		e.log.Debugf("action %s ok", req.Action)
	}
	return out.WithEcho(req.Echo)
}

func (e *Engine) MessageFormat() string { return e.cfg.MessageFormat }

// InjectEvent makes a constructed message travel the same path a live QQ event
// does: project -> subscribers -> consumer. Replies come back as normal actions
// and leave through the real pipe, so no second client competes for the pipe.
func (e *Engine) InjectEvent(ev model.Event) { e.Event(ev) }

// HasAction reports whether the registry knows this action name (or an alias).
func (e *Engine) HasAction(name string) bool {
	_, ok := e.registry.Resolve(name)
	return ok
}

func (e *Engine) AppVersion() string {
	if e.cfg.AppVersion == "" {
		return "dev"
	}
	return e.cfg.AppVersion
}

func (e *Engine) Identity() (int64, string) {
	l := e.Login()
	return l.UIN, l.Nickname
}

func (e *Engine) Runtime() (online, good bool, uptimeSec int64) {
	st := e.Status()
	return st.Online, st.Good, st.Time
}

func (e *Engine) Lookup(messageID int32) (model.MessageRecord, bool) {
	return e.lookupMessage(messageID)
}

func (e *Engine) FetchForward(ctx context.Context, rec model.MessageRecord) ([]map[string]any, error) {
	h, ok := e.host.(interface {
		FetchForward(context.Context, model.MessageRecord) ([]map[string]any, error)
	})
	if !ok {
		return nil, fmt.Errorf("forward fetch unsupported by source")
	}
	return h.FetchForward(ctx, rec)
}

// SetMediaURL installs the resolver used by the file-url actions.
func (e *Engine) SetMediaURL(fn func(path string) (string, bool)) { e.mediaURL = fn }

// MediaURL resolves one file reference for the file-url actions.
func (e *Engine) MediaURL(path string) (string, bool) {
	if e.mediaURL == nil || path == "" {
		return "", false
	}
	return e.mediaURL(path)
}

func (e *Engine) StatusTuple() (online, good bool, uptimeSec int64) {
	st := e.Status()
	return st.Online, st.Good, st.Time
}

func (e *Engine) SendForward(ctx context.Context, req model.ForwardRequest) (model.SendResult, error) {
	if !e.online.Load() {
		return model.SendResult{}, fmt.Errorf("%w: no active session", model.ErrOffline)
	}
	for i := range req.Nodes {
		if req.Nodes[i].Custom != nil {
			continue
		}
		id, err := strconv.ParseInt(req.Nodes[i].ID, 10, 32)
		if err != nil {
			return model.SendResult{}, fmt.Errorf("forward node %d: invalid runtime message id", i)
		}
		rec, ok := e.lookupMessage(int32(id))
		if !ok || rec.ServerMsgID == "" {
			return model.SendResult{}, fmt.Errorf("forward node %d: server message id unavailable", i)
		}
		req.Nodes[i].ServerMsgID = rec.ServerMsgID
		var payload map[string]any
		if len(rec.Payload) > 0 {
			_ = json.Unmarshal(rec.Payload, &payload)
		}
		if sender, ok := payload["sender"].(map[string]any); ok {
			req.Nodes[i].SenderShowName, _ = sender["nickname"].(string)
		}
		if req.Nodes[i].SenderShowName == "" {
			req.Nodes[i].SenderShowName = strconv.FormatInt(rec.UserID, 10)
		}
		req.Nodes[i].SourceMeta = map[string]any{"msgId": rec.ServerMsgID, "msgSeq": rec.Seq, "msgTime": rec.Time, "senderUin": rec.UserID, "senderShowName": req.Nodes[i].SenderShowName}
		if m, ok := payload["message"]; ok {
			req.Nodes[i].SourceMeta["message"] = m
		}
		if rec.GroupID > 0 {
			req.Nodes[i].SourceChatType = 2
			req.Nodes[i].SourcePeer = strconv.FormatInt(rec.GroupID, 10)
		} else {
			req.Nodes[i].SourceChatType = 1
			req.Nodes[i].SourcePeer = strconv.FormatInt(rec.PeerID, 10)
		}
	}
	host, ok := e.host.(interface {
		SendForward(context.Context, model.ForwardRequest) (model.SendResult, error)
	})
	if !ok {
		return model.SendResult{}, fmt.Errorf("forward nodes are unsupported by this source")
	}
	res, err := host.SendForward(ctx, req)
	if err != nil {
		return model.SendResult{}, err
	}
	if res.ServerMsgID != "" && res.Seq > 0 {
		e.rememberForward(req, res)
	}
	return res, nil
}

func (e *Engine) Send(ctx context.Context, req model.SendRequest) (model.SendResult, error) {
	if !e.online.Load() {
		return model.SendResult{}, fmt.Errorf("%w: %v", model.ErrOffline, "no active session")
	}
	for _, el := range req.Elements {
		if el.Type != model.ElemForward {
			continue
		}
		if len(req.Elements) != 1 || req.TempGroupID != 0 {
			return model.SendResult{}, fmt.Errorf("a forward segment must be sent alone to a group or friend conversation")
		}
		rec, ok := e.LookupForward(el.FileID)
		if !ok {
			return model.SendResult{}, fmt.Errorf("forward source not found: %s", el.FileID)
		}
		if rec.GroupID <= 0 && rec.PeerID <= 0 {
			return model.SendResult{}, fmt.Errorf("forward source conversation unavailable")
		}
		return e.SendForward(ctx, model.ForwardRequest{GroupID: req.GroupID, PeerID: req.PeerID,
			Nodes: []model.ForwardNode{{ID: strconv.FormatInt(int64(rec.MessageID), 10)}}})
	}
	res, err := e.host.Send(ctx, req)
	if err != nil {
		return model.SendResult{}, err
	}
	// Persist the content too, so get_msg answers a sent message with its body.
	e.rememberSent(req, res, e.sentPayload(req, res))
	return res, nil
}

func (e *Engine) Delete(ctx context.Context, req model.DeleteRequest) error {
	if !e.online.Load() {
		return fmt.Errorf("%w: no active session", model.ErrOffline)
	}
	if err := e.host.Delete(ctx, req); err != nil {
		return err
	}
	if e.st != nil {
		id := req.MessageID
		if id == 0 {
			e.mu.RLock()
			if mapped, exists := e.seqIDs[req.Seq]; exists {
				id = mapped
			}
			e.mu.RUnlock()
		}
		if id == 0 {
			if rec, ok := e.findBySeq(req); ok {
				id = rec.MessageID
			}
		}
		if id != 0 {
			if err := e.st.DeleteMessage(id); err != nil && e.log != nil {
				e.log.Debugf("delete index %d: %v", id, err)
			}
		}
	}
	return nil
}

func (e *Engine) Poke(ctx context.Context, req model.PokeRequest) error {
	if !e.online.Load() {
		return fmt.Errorf("%w: no active session", model.ErrOffline)
	}
	return e.host.Poke(ctx, req)
}

func (e *Engine) Like(ctx context.Context, req model.LikeRequest) (model.LikeResult, error) {
	if !e.online.Load() {
		return model.LikeResult{}, fmt.Errorf("%w: no active session", model.ErrOffline)
	}
	return e.host.Like(ctx, req)
}

// ReplyTarget resolves the server seq a reply element points at. The host knows
// the mapping because it sees the echo of every send; the store alone may still
// carry a synthesised seq at that point.
func (e *Engine) ReplyTarget(messageID int32) (int64, bool) {
	return e.host.ReplyTarget(messageID)
}

func (e *Engine) Friends(ctx context.Context) ([]model.Friend, error) {
	if !e.online.Load() {
		return nil, fmt.Errorf("%w: no active session", model.ErrOffline)
	}
	return e.host.Friends(ctx)
}

// FriendsWithOptions applies the profile/cache flags when the host supports them.
func (e *Engine) FriendsWithOptions(ctx context.Context, withProfile, noCache bool) ([]model.Friend, error) {
	if !e.online.Load() {
		return nil, fmt.Errorf("%w: no active session", model.ErrOffline)
	}
	if h, ok := e.host.(interface {
		FriendsWithOptions(context.Context, bool, bool) ([]model.Friend, error)
	}); ok {
		return h.FriendsWithOptions(ctx, withProfile, noCache)
	}
	return e.host.Friends(ctx)
}

func (e *Engine) Groups(ctx context.Context, force bool) ([]model.Group, error) {
	if !e.online.Load() {
		return nil, fmt.Errorf("%w: no active session", model.ErrOffline)
	}
	return e.host.Groups(ctx, force)
}

func (e *Engine) GroupMembers(ctx context.Context, groupID int64, force bool) ([]model.GroupMember, error) {
	if !e.online.Load() {
		return nil, fmt.Errorf("%w: no active session", model.ErrOffline)
	}
	return e.host.GroupMembers(ctx, groupID, force)
}

func (e *Engine) GroupMember(ctx context.Context, groupID, userID int64, force bool) (model.GroupMember, error) {
	if !e.online.Load() {
		return model.GroupMember{}, fmt.Errorf("%w: no active session", model.ErrOffline)
	}
	return e.host.GroupMember(ctx, groupID, userID, force)
}

func (e *Engine) KickMember(ctx context.Context, groupID, userID int64, rejectAdd bool) error {
	if !e.online.Load() {
		return fmt.Errorf("%w: no active session", model.ErrOffline)
	}
	return e.host.KickMember(ctx, groupID, userID, rejectAdd)
}

func (e *Engine) BanMember(ctx context.Context, groupID, userID int64, durationSec int32) error {
	if !e.online.Load() {
		return fmt.Errorf("%w: no active session", model.ErrOffline)
	}
	return e.host.BanMember(ctx, groupID, userID, durationSec)
}

func (e *Engine) WholeBan(ctx context.Context, groupID int64, enable bool) error {
	if !e.online.Load() {
		return fmt.Errorf("%w: no active session", model.ErrOffline)
	}
	return e.host.WholeBan(ctx, groupID, enable)
}

func (e *Engine) RenameGroup(ctx context.Context, groupID int64, name string) error {
	if !e.online.Load() {
		return fmt.Errorf("%w: no active session", model.ErrOffline)
	}
	return e.host.RenameGroup(ctx, groupID, name)
}

func (e *Engine) SetGroupAdmin(ctx context.Context, groupID, userID int64, enable bool) error {
	if !e.online.Load() {
		return fmt.Errorf("%w: no active session", model.ErrOffline)
	}
	return e.host.SetGroupAdmin(ctx, groupID, userID, enable)
}

func (e *Engine) SetMemberCard(ctx context.Context, groupID, userID int64, card string) error {
	if !e.online.Load() {
		return fmt.Errorf("%w: no active session", model.ErrOffline)
	}
	return e.host.SetMemberCard(ctx, groupID, userID, card)
}

func (e *Engine) LeaveGroup(ctx context.Context, groupID int64, dismiss bool) error {
	if !e.online.Load() {
		return fmt.Errorf("%w: no active session", model.ErrOffline)
	}
	return e.host.LeaveGroup(ctx, groupID, dismiss)
}

func (e *Engine) HandleGroupRequest(ctx context.Context, flag string, approve bool, reason string) error {
	if !e.online.Load() {
		return fmt.Errorf("%w: no active session", model.ErrOffline)
	}
	return e.host.HandleGroupRequest(ctx, flag, approve, reason)
}

// HandleGroupRequestTyped forwards the OneBot request type/sub_type to hosts that validate them.
func (e *Engine) HandleGroupRequestTyped(ctx context.Context, flag, reqType, subType string, approve bool, reason string) error {
	if !e.online.Load() {
		return fmt.Errorf("%w: no active session", model.ErrOffline)
	}
	if h, ok := e.host.(interface {
		HandleGroupRequestTyped(context.Context, string, string, string, bool, string) error
	}); ok {
		return h.HandleGroupRequestTyped(ctx, flag, reqType, subType, approve, reason)
	}
	// Hosts that only know flags still get the authoritative kind from the flag.
	return e.host.HandleGroupRequest(ctx, flag, approve, reason)
}

// History answers a history request with projected messages, newest first as the
// client returns them. Each one is stored under the same id the live path would
// give it, so a consumer can follow up with get_msg on any of them.
func (e *Engine) History(ctx context.Context, groupID int64, count int) ([]map[string]any, error) {
	if !e.online.Load() {
		return nil, fmt.Errorf("%w: no active session", model.ErrOffline)
	}
	evs, err := e.host.History(ctx, groupID, count)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(evs))
	for _, ev := range evs {
		payload, perr := e.projectWithSelf(ev, e.cfg.MessageFormat, true)
		if perr != nil || payload == nil {
			continue
		}
		e.rememberMessage(ev, payload)
		out = append(out, payload)
	}
	return out, nil
}

func (e *Engine) findBySeq(req model.DeleteRequest) (model.MessageRecord, bool) {
	candidates := []string{model.NSGroup, model.NSPrivateNT, model.NSPrivate, model.NSPrivateSent, model.NSGroupTemp}
	session := model.SessionKey(req.GroupID, req.PeerID)
	for _, ns := range candidates {
		id := model.MessageID(req.Seq, session, ns)
		if rec, ok := e.lookupMessage(id); ok {
			return rec, true
		}
	}
	return model.MessageRecord{}, false
}

func (e *Engine) project(ev model.Event) (map[string]any, error) {
	return e.projectWith(ev, e.cfg.MessageFormat)
}

// projectWith renders one event for a specific consumer style.
func (e *Engine) projectWith(ev model.Event, format string) (map[string]any, error) {
	return e.projectWithSelf(ev, format, e.cfg.ReportSelfMessage)
}

// History includes both directions without changing live self-message reporting.
func (e *Engine) projectWithSelf(ev model.Event, format string, reportSelf bool) (map[string]any, error) {
	if format != "string" {
		format = "array"
	}
	p := convert.New(e.SelfID(), format, reportSelf)
	// Reply ids must match the stored record; the store decides the namespace.
	p.SetReplyLookup(func(id int32) bool {
		_, ok := e.lookupMessage(id)
		return ok
	})
	return p.Event(ev)
}

func (e *Engine) ExecuteJSON(ctx context.Context, raw []byte) model.ActionResult {
	var req model.ActionRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return model.Fail(model.RetBadRequest, "invalid json: %v", err)
	}
	if req.Action == "" {
		return model.Fail(model.RetBadRequest, "action is required")
	}
	return e.Execute(ctx, req)
}

// GroupHistoryAt reads a group page anchored at a sequence. Hosts without native
// seq paging fall back to a recent window filtered here.
func (e *Engine) GroupHistoryAt(ctx context.Context, groupID int64, count int, anchorSeq int64, reverse bool) ([]map[string]any, error) {
	if !e.online.Load() {
		return nil, fmt.Errorf("%w: no active session", model.ErrOffline)
	}
	if p, ok := e.host.(interface {
		HistoryAt(context.Context, int64, int, int64, bool) ([]model.Event, error)
	}); ok {
		evs, err := p.HistoryAt(ctx, groupID, count, anchorSeq, reverse)
		if err != nil {
			return nil, err
		}
		return e.projectHistoryEvents(evs), nil
	}
	msgs, err := e.History(ctx, groupID, 200)
	if err != nil {
		return nil, err
	}
	return filterProjectedHistory(msgs, count, anchorSeq, reverse), nil
}

// PrivateHistoryAt reads a private page anchored at a sequence.
func (e *Engine) PrivateHistoryAt(ctx context.Context, userID int64, count int, anchorSeq int64, reverse bool) ([]map[string]any, error) {
	if !e.online.Load() {
		return nil, fmt.Errorf("%w: no active session", model.ErrOffline)
	}
	if p, ok := e.host.(interface {
		HistoryPrivateAt(context.Context, int64, int, int64, bool) ([]model.Event, error)
	}); ok {
		evs, err := p.HistoryPrivateAt(ctx, userID, count, anchorSeq, reverse)
		if err != nil {
			return nil, err
		}
		return e.projectHistoryEvents(evs), nil
	}
	msgs, err := e.PrivateHistory(ctx, userID, 200)
	if err != nil {
		return nil, err
	}
	return filterProjectedHistory(msgs, count, anchorSeq, reverse), nil
}

// projectHistoryEvents projects and stores history events like live messages.
func (e *Engine) projectHistoryEvents(evs []model.Event) []map[string]any {
	out := make([]map[string]any, 0, len(evs))
	for _, ev := range evs {
		payload, perr := e.projectWithSelf(ev, e.cfg.MessageFormat, true)
		if perr != nil || payload == nil {
			continue
		}
		e.rememberMessage(ev, payload)
		out = append(out, payload)
	}
	return out
}

// filterProjectedHistory keeps one seq direction and orders the page ascending.
func filterProjectedHistory(msgs []map[string]any, count int, anchorSeq int64, reverse bool) []map[string]any {
	type row struct {
		seq int64
		msg map[string]any
	}
	rows := make([]row, 0, len(msgs))
	for _, m := range msgs {
		seq, ok := projectedSeq(m)
		if !ok || seq <= 0 {
			continue
		}
		if reverse {
			if seq > anchorSeq {
				continue
			}
		} else if seq < anchorSeq {
			continue
		}
		rows = append(rows, row{seq: seq, msg: m})
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].seq < rows[j].seq })
	if reverse {
		if len(rows) > count {
			rows = rows[len(rows)-count:]
		}
	} else if len(rows) > count {
		rows = rows[:count]
	}
	out := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.msg)
	}
	return out
}

func projectedSeq(m map[string]any) (int64, bool) {
	v, ok := m["message_seq"]
	if !ok {
		return 0, false
	}
	switch n := v.(type) {
	case float64:
		return int64(n), true
	case int:
		return int64(n), true
	case int64:
		return n, true
	case json.Number:
		i, err := n.Int64()
		return i, err == nil
	case string:
		i, err := strconv.ParseInt(strings.TrimSpace(n), 10, 64)
		return i, err == nil
	}
	return 0, false
}

// sentPayload mirrors the event shape so a sent message is queryable by get_msg.
// sentPayload projects a message this account just sent. Media references are
// resolved through the same cache the receive path uses, otherwise get_msg and
// every consumer of the sent record receive a bare local path with no url.
func (e *Engine) sentPayload(req model.SendRequest, res model.SendResult) map[string]any {
	typ := "private"
	if req.GroupID > 0 {
		typ = "group"
	}
	return map[string]any{
		"message_id":   res.MessageID,
		"message":      e.sentSegments(req.Elements),
		"raw_message":  plainOf(req.Elements),
		"message_type": typ,
		"time":         nowUnix(),
	}
}

// plainOf joins the text elements, the same value the event's raw_message holds.
func plainOf(els []model.Element) string {
	var b strings.Builder
	for _, el := range els {
		if el.Type == model.ElemText {
			b.WriteString(el.Text)
		}
	}
	return b.String()
}

func (e *Engine) UserNick(ctx context.Context, uin int64) (string, error) {
	return e.host.UserNick(ctx, uin)
}

// PrivateHistory answers a private-conversation history request, projected and
// stored exactly like the group path so get_msg keeps working on those ids.
func (e *Engine) PrivateHistory(ctx context.Context, userID int64, count int) ([]map[string]any, error) {
	if !e.online.Load() {
		return nil, fmt.Errorf("%w: no active session", model.ErrOffline)
	}
	evs, err := e.host.HistoryPrivate(ctx, userID, count)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(evs))
	for _, ev := range evs {
		payload, perr := e.projectWithSelf(ev, e.cfg.MessageFormat, true)
		if perr != nil || payload == nil {
			continue
		}
		e.rememberMessage(ev, payload)
		out = append(out, payload)
	}
	return out, nil
}

// sentSegments renders the sent elements and fills the url of every media
// segment the cache can serve. A picture sent from this account is written to
// disk by the client, so it resolves the moment the send returns.
func (e *Engine) sentSegments(els []model.Element) []map[string]any {
	out := msgparse.Segments(els)
	for i := range els {
		el := els[i]
		if el.Type != model.ElemImage && el.Type != model.ElemRecord &&
			el.Type != model.ElemVideo && el.Type != model.ElemFile {
			continue
		}
		if el.URL != "" || el.FileID == "" {
			continue
		}
		url, ok := e.MediaURL(el.FileID)
		if !ok || url == "" {
			continue
		}
		if i < len(out) {
			out[i]["data"].(map[string]any)["url"] = url
		}
	}
	return out
}
