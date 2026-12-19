package onebot

import (
	"context"
	"encoding/json"
	"fmt"
	"runtime/debug"
	"strings"
	"time"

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
	if req.Action == "" {
		e.actionsFail.Add(1)
		e.noteFailure("", model.RetBadRequest, "action is required")
		return model.Fail(model.RetBadRequest, "action is required").WithEcho(req.Echo)
	}
	if len(req.Action) > maxActionNameLen {
		e.actionsFail.Add(1)
		e.noteFailure(req.Action[:maxActionNameLen], model.RetBadRequest, "action name too long")
		return model.Fail(model.RetBadRequest, "action name exceeds %d characters", maxActionNameLen).WithEcho(req.Echo)
	}
	entry, _, async, ok := e.resolveAction(req.Action)
	if !ok {
		e.actionsFail.Add(1)
		e.noteFailure(req.Action, model.RetUnknownAction, "unknown action")
		// An unknown name used to bump the counter with no log line, so a panel
		// number could not be traced back to anything. Name it here.
		if e.log != nil {
			e.log.Warnf("action %s failed retcode=%d wording=%q (not registered)",
				req.Action, model.RetUnknownAction, "unknown action")
		}
		return model.Fail(model.RetUnknownAction, "unknown action: %s", req.Action).WithEcho(req.Echo)
	}
	if async {
		if !e.dispatchAsync(ctx, req.Action, entry, req.Params) {
			e.actionsFail.Add(1)
			e.noteFailure(req.Action, model.RetFailed, "async action queue full")
			if e.log != nil {
				e.log.Warnf("action %s rejected: async capacity (%d) saturated", req.Action, maxAsyncConcurrency)
			}
			return model.Fail(model.RetFailed, "async action queue full").WithEcho(req.Echo)
		}
		return model.Async().WithEcho(req.Echo)
	}
	defer func() {
		if r := recover(); r != nil {
			e.actionsFail.Add(1)
			if e.log != nil {
				e.log.Errorf("action %s panicked: %v\n%s", req.Action, r, debug.Stack())
			}
			res = model.Fail(model.RetInternal, "internal error").WithEcho(req.Echo)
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

// HasAction reports whether the registry knows this action name (or an alias / suffix).
func (e *Engine) HasAction(name string) bool {
	_, _, _, ok := e.resolveAction(name)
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

func (e *Engine) Send(ctx context.Context, req model.SendRequest) (model.SendResult, error) {
	if !e.online.Load() {
		return model.SendResult{}, fmt.Errorf("%w: %v", model.ErrOffline, "no active session")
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
		if rec, ok := e.findBySeq(req); ok {
			if err := e.st.DeleteMessage(rec.MessageID); err != nil && e.log != nil {
				e.log.Debugf("delete index %d: %v", rec.MessageID, err)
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
		payload, perr := e.project(ev)
		if perr != nil {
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
	if format != "string" {
		format = "array"
	}
	p := convert.New(e.SelfID(), format, e.cfg.ReportSelfMessage)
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
		var partial struct {
			Echo json.RawMessage `json:"echo"`
		}
		_ = json.Unmarshal(raw, &partial)
		return model.Fail(model.RetBadRequest, "invalid json: %v", err).WithEcho(partial.Echo)
	}
	req.Action = strings.TrimSpace(req.Action)
	if req.Action == "" {
		return model.Fail(model.RetBadRequest, "action is required").WithEcho(req.Echo)
	}
	if len(req.Action) > maxActionNameLen {
		return model.Fail(model.RetBadRequest, "action name exceeds %d characters", maxActionNameLen).WithEcho(req.Echo)
	}
	return e.Execute(ctx, req)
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
		payload, perr := e.project(ev)
		if perr != nil {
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
