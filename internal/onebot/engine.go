package onebot

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"obrt/internal/manager/permission"
	"obrt/internal/model"
	"obrt/internal/obs"
	"obrt/internal/onebot/actions"
	"obrt/internal/onebot/convert"
	"obrt/internal/qzone"
	"obrt/internal/store"
)

type Host interface {
	Send(ctx context.Context, req model.SendRequest) (model.SendResult, error)
	Delete(ctx context.Context, req model.DeleteRequest) error
	Poke(ctx context.Context, req model.PokeRequest) error
	Like(ctx context.Context, req model.LikeRequest) (model.LikeResult, error)
	ReplyTarget(messageID int32) (int64, bool)
	UserNick(ctx context.Context, uin int64) (string, error)
	Friends(ctx context.Context) ([]model.Friend, error)
	Groups(ctx context.Context, force bool) ([]model.Group, error)
	GroupMembers(ctx context.Context, groupID int64, force bool) ([]model.GroupMember, error)
	GroupMember(ctx context.Context, groupID, userID int64, force bool) (model.GroupMember, error)
	KickMember(ctx context.Context, groupID, userID int64, rejectAdd bool) error
	BanMember(ctx context.Context, groupID, userID int64, durationSec int32) error
	WholeBan(ctx context.Context, groupID int64, enable bool) error
	RenameGroup(ctx context.Context, groupID int64, name string) error
	SetMemberCard(ctx context.Context, groupID, userID int64, card string) error
	SetGroupAdmin(ctx context.Context, groupID, userID int64, enable bool) error
	LeaveGroup(ctx context.Context, groupID int64, dismiss bool) error
	HandleGroupRequest(ctx context.Context, flag string, approve bool, reason string) error
	// History reads a group's recent messages, already projected to events.
	History(ctx context.Context, groupID int64, count int) ([]model.Event, error)
	// HistoryPrivate does the same for one private conversation.
	HistoryPrivate(ctx context.Context, userID int64, count int) ([]model.Event, error)
	Healthy() bool
	Describe() string
}

type Config struct {
	InstanceID          string
	MessageFormat       string // "array" | "string"
	ReportSelfMessage   bool
	RouteStatusCommands bool
	CommandTimeout      time.Duration
	AppVersion          string
	RuntimeInfo         func() RuntimeInfo
	// Permission enforces group policy, rate limits and concurrency on every action.
	Permission *permission.Service
}

type LoginInfo struct {
	UIN      int64  `json:"user_id"`
	Nickname string `json:"nickname"`
}

type Status struct {
	Online bool  `json:"online"`
	Good   bool  `json:"good"`
	Time   int64 `json:"time"`
}

type Stats struct {
	EventsIn     int64 `json:"eventsIn"`
	EventsOut    int64 `json:"eventsOut"`
	Actions      int64 `json:"actions"`
	ActionFailed int64 `json:"actionFailed"`
	Subscribers  int   `json:"subscribers"`
	// FailedBy explains where the failure counter came from: action name, count
	// and the last wording, so an operator can trace a number without grepping
	// a log that may not even record the line.
	FailedBy []ActionFailure `json:"failedBy,omitempty"`
}

// ActionFailure is one row of the failure breakdown.
type ActionFailure struct {
	Action  string `json:"action"`
	Count   int64  `json:"count"`
	Retcode int    `json:"retcode"`
	Wording string `json:"wording"`
}

type subscriber struct {
	ch     chan []byte
	closed bool
	drops  int
	// format is the render style this consumer asked for. Each OneBot endpoint
	// carries its own preference (a CQ-string bot and an array bot can talk to
	// the same runtime), so the event is projected once per distinct value.
	format string
	// protocol is the OneBot version this consumer speaks: 11 or 12. The two
	// differ in event shape, not only in how a message is rendered.
	protocol string
}

type Engine struct {
	cfg  Config
	host Host
	st   store.Store
	log  *obs.Logger
	perm *permission.Service

	mu       sync.RWMutex
	login    LoginInfo
	online   atomic.Bool
	started  time.Time
	subs     map[int64]*subscriber
	subNext  int64
	registry *actions.Registry

	eventsIn    atomic.Int64
	eventsOut   atomic.Int64
	actionsIn   atomic.Int64
	actionsFail atomic.Int64
	failMu      sync.Mutex
	failBy      map[string]*ActionFailure

	hbStop chan struct{}
	hbOnce sync.Once
	// evRing keeps recent events for the V12 get_latest_events action. The
	// notify channel is replaced and closed on every append, which wakes a
	// poller waiting on an empty buffer.
	evMu     sync.Mutex
	evRing   []eventRecord
	evNotify chan struct{}
	eventSeq atomic.Int64
	// mediaURL resolves a file reference to an http address a consumer can
	// fetch. Optional: without it the file-url actions report unsupported.
	mediaURL func(path string) (string, bool)
	// syntheticSends holds the placeholder records awaiting their real seq from
	// the listener echo; the key is the id handed to the client.
	syntheticSends map[int32]sentMemo
	// seqIDs keeps the stable OneBot message id for each authoritative seq.
	seqIDs map[int64]int32
	// pendingEcho holds seqs whose echo arrived before the send was registered.
	pendingEcho map[convKey][]pendingEchoRef
	qzoneMu     sync.RWMutex
	qzone       qzone.Provider
}

func New(cfg Config, host Host, st store.Store, log *obs.Logger) *Engine {
	if cfg.CommandTimeout <= 0 {
		cfg.CommandTimeout = 90 * time.Second
	}
	if cfg.MessageFormat != "string" {
		cfg.MessageFormat = "array"
	}
	if log != nil {
		log = log.Scope("onebot").With("instance", cfg.InstanceID)
	}
	e := &Engine{
		cfg:            cfg,
		host:           host,
		st:             st,
		log:            log,
		perm:           cfg.Permission,
		started:        time.Now(),
		subs:           make(map[int64]*subscriber),
		syntheticSends: make(map[int32]sentMemo),
		seqIDs:         make(map[int64]int32),
		pendingEcho:    make(map[convKey][]pendingEchoRef),
		evNotify:       make(chan struct{}),
	}
	e.registerActions()
	return e
}

// SetQzoneProvider installs the optional Qzone capability after the QQ session exists.
func (e *Engine) SetQzoneProvider(p qzone.Provider) {
	e.qzoneMu.Lock()
	e.qzone = p
	e.qzoneMu.Unlock()
}

// QzoneProvider returns the current optional Qzone capability.
func (e *Engine) QzoneProvider() qzone.Provider {
	e.qzoneMu.RLock()
	defer e.qzoneMu.RUnlock()
	return e.qzone
}

// SetQQAvatar delegates to QQ hosts that support profile mutation.
func (e *Engine) SetQQAvatar(ctx context.Context, path string) error {
	h, ok := e.host.(interface {
		SetQQAvatar(context.Context, string) error
	})
	if !ok {
		return fmt.Errorf("QQ avatar update is unsupported by this source")
	}
	return h.SetQQAvatar(ctx, path)
}

// StrangerInfo delegates to hosts that expose stranger profiles; other sources
// report unsupported so get_stranger_info falls back to an unknown sex.
func (e *Engine) StrangerInfo(ctx context.Context, uin int64) (model.StrangerInfo, error) {
	h, ok := e.host.(interface {
		StrangerInfo(context.Context, int64) (model.StrangerInfo, error)
	})
	if !ok {
		return model.StrangerInfo{}, fmt.Errorf("stranger profile unsupported by this source")
	}
	return h.StrangerInfo(ctx, uin)
}

// GroupHonor delegates to hosts that expose group honor leaderboards; other
// sources report unsupported so get_group_honor_info fails cleanly.
func (e *Engine) GroupHonor(ctx context.Context, groupID int64, honorType string) (model.GroupHonorInfo, error) {
	h, ok := e.host.(interface {
		GroupHonor(context.Context, int64, string) (model.GroupHonorInfo, error)
	})
	if !ok {
		return model.GroupHonorInfo{}, fmt.Errorf("group honor unsupported by this source")
	}
	return h.GroupHonor(ctx, groupID, honorType)
}

// GroupInfo delegates to hosts that expose group profiles; other sources report
// unsupported so get_group_info and get_group_detail_info fail cleanly.
func (e *Engine) GroupInfo(ctx context.Context, groupID int64, force bool) (model.GroupInfo, error) {
	h, ok := e.host.(interface {
		GroupInfo(context.Context, int64, bool) (model.GroupInfo, error)
	})
	if !ok {
		return model.GroupInfo{}, fmt.Errorf("group info unsupported by this source")
	}
	return h.GroupInfo(ctx, groupID, force)
}

// GroupAtAllRemain delegates to hosts that expose the @all budget; other sources
// report unsupported so get_group_at_all_remain fails cleanly.
func (e *Engine) GroupAtAllRemain(ctx context.Context, groupID int64) (model.GroupAtAllRemain, error) {
	h, ok := e.host.(interface {
		GroupAtAllRemain(context.Context, int64) (model.GroupAtAllRemain, error)
	})
	if !ok {
		return model.GroupAtAllRemain{}, fmt.Errorf("group @all query unsupported by this source")
	}
	return h.GroupAtAllRemain(ctx, groupID)
}

func (e *Engine) Start() {
	e.mu.Lock()
	e.started = time.Now()
	e.mu.Unlock()
	e.hbStop = make(chan struct{})
	go e.heartbeatLoop()
	if e.log != nil {
		e.log.Infof("engine started format=%s reportSelf=%v", e.cfg.MessageFormat, e.cfg.ReportSelfMessage)
	}
}

func (e *Engine) Stop() {
	e.hbOnce.Do(func() {
		if e.hbStop != nil {
			close(e.hbStop)
		}
	})
	e.BroadcastLifecycle("disable")
	e.mu.Lock()
	for id, s := range e.subs {
		if !s.closed {
			s.closed = true
			close(s.ch)
		}
		delete(e.subs, id)
	}
	e.mu.Unlock()
	if e.log != nil {
		e.log.Infof("engine stopped")
	}
}

func (e *Engine) SetOnline(v bool) {
	e.online.Store(v)
	if v {
		e.BroadcastLifecycle("enable")
	}
}

func (e *Engine) SetLogin(uin int64, nickname string) {
	e.mu.Lock()
	e.login = LoginInfo{UIN: uin, Nickname: nickname}
	e.mu.Unlock()
	if e.st != nil {
		if err := e.st.SetIdentity(store.Identity{UIN: uin, Nickname: nickname,
			BoundAt: time.Now().UnixMilli()}); err != nil && e.log != nil {
			e.log.Warnf("persist identity failed: %v", err)
		}
	}
}

func (e *Engine) Login() LoginInfo {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.login
}

func (e *Engine) SelfID() int64 { return e.Login().UIN }

func (e *Engine) Status() Status {
	online := e.online.Load()
	good := online && e.host != nil && e.host.Healthy()
	e.mu.RLock()
	up := int64(time.Since(e.started).Seconds())
	e.mu.RUnlock()
	return Status{Online: online, Good: good, Time: up}
}

// noteFailure records one failure per action so Stats can explain the counter.
func (e *Engine) noteFailure(action string, retcode int, wording string) {
	e.failMu.Lock()
	if e.failBy == nil {
		e.failBy = map[string]*ActionFailure{}
	}
	row, ok := e.failBy[action]
	if !ok {
		row = &ActionFailure{Action: action}
		e.failBy[action] = row
	}
	row.Count++
	row.Retcode = retcode
	row.Wording = wording
	e.failMu.Unlock()
}

// failureSnapshot copies the breakdown ordered by count, largest first.
func (e *Engine) failureSnapshot() []ActionFailure {
	e.failMu.Lock()
	defer e.failMu.Unlock()
	out := make([]ActionFailure, 0, len(e.failBy))
	for _, row := range e.failBy {
		out = append(out, *row)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Action < out[j].Action
	})
	return out
}

func (e *Engine) Stats() Stats {
	e.mu.RLock()
	n := len(e.subs)
	e.mu.RUnlock()
	return Stats{
		EventsIn:     e.eventsIn.Load(),
		EventsOut:    e.eventsOut.Load(),
		Actions:      e.actionsIn.Load(),
		ActionFailed: e.actionsFail.Load(),
		Subscribers:  n,
		FailedBy:     e.failureSnapshot(),
	}
}

func (e *Engine) Subscribe(buf int) (<-chan []byte, func()) {
	return e.SubscribeFormat(buf, e.cfg.MessageFormat)
}

// ProtocolV11 and ProtocolV12 are the two wire shapes the runtime speaks. V12
// changes the event model itself: detail_type instead of post_type plus
// message_type, string ids, and no CQ-string message form.
const (
	ProtocolV11 = "11"
	ProtocolV12 = "12"
)

// NormalizeProtocol maps an unset or unknown value onto V11, which stays the
// default so an existing config keeps its behaviour.
func NormalizeProtocol(p string) string {
	if p == ProtocolV12 {
		return ProtocolV12
	}
	return ProtocolV11
}

func normalizeFormat(protocol, format string) string {
	if protocol == ProtocolV12 {
		// V12 defines the message field as a segment array only.
		return "array"
	}
	if format != "string" {
		return "array"
	}
	return format
}

// style is one render target: a protocol version plus, for V11, the message
// form. Two consumers on one runtime may speak different protocols.
type style struct {
	protocol string
	format   string
}

func (s style) label() string {
	if s.protocol == ProtocolV12 {
		return ProtocolV12
	}
	return ProtocolV11 + ":" + s.format
}

// SubscribeFormat subscribes with an explicit render style for OneBot 11. An
// endpoint that serves a CQ-string bot passes "string"; anything else gets the
// default.
func (e *Engine) SubscribeFormat(buf int, format string) (<-chan []byte, func()) {
	return e.SubscribeStyle(buf, ProtocolV11, format)
}

// SubscribeStyle subscribes for one protocol version and render style.
func (e *Engine) SubscribeStyle(buf int, protocol, format string) (<-chan []byte, func()) {
	if buf <= 0 {
		buf = 128
	}
	protocol = NormalizeProtocol(protocol)
	format = normalizeFormat(protocol, format)
	e.mu.Lock()
	id := e.subNext
	e.subNext++
	s := &subscriber{ch: make(chan []byte, buf), format: format, protocol: protocol}
	e.subs[id] = s
	e.mu.Unlock()
	return s.ch, func() {
		e.mu.Lock()
		if cur, ok := e.subs[id]; ok {
			if !cur.closed {
				cur.closed = true
				close(cur.ch)
			}
			delete(e.subs, id)
		}
		e.mu.Unlock()
	}
}

// broadcastFrame delivers one already-rendered frame. Only subscribers of the
// same style receive it; callers project once per style, not once per
// connection.
func (e *Engine) broadcast(frame []byte, st style) {
	e.mu.Lock()
	var dead []int64
	for id, s := range e.subs {
		if s.closed || s.protocol != st.protocol || s.format != st.format {
			continue
		}
		select {
		case s.ch <- frame:
			s.drops = 0
		default:
			s.drops++
			if s.drops > 8 {
				s.closed = true
				close(s.ch)
				dead = append(dead, id)
			}
		}
	}
	for _, id := range dead {
		delete(e.subs, id)
	}
	count := len(e.subs)
	e.mu.Unlock()
	if count > 0 {
		e.eventsOut.Add(1)
	}
}

// stylesInUse reports the distinct render targets currently subscribed, so an
// event is projected once per style instead of once per connection.
func (e *Engine) stylesInUse() []style {
	e.mu.Lock()
	defer e.mu.Unlock()
	seen := map[style]bool{}
	out := make([]style, 0, 2)
	for _, s := range e.subs {
		if s.closed {
			continue
		}
		st := style{protocol: s.protocol, format: s.format}
		if seen[st] {
			continue
		}
		seen[st] = true
		out = append(out, st)
	}
	if len(out) == 0 {
		out = append(out, style{protocol: ProtocolV11, format: normalizeFormat(ProtocolV11, e.cfg.MessageFormat)})
	}
	return out
}

func (e *Engine) encode(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("onebot: encode event: %w", err)
	}
	return raw, nil
}

func (e *Engine) ActionNames() []string {
	return e.registry.Names()
}

func (e *Engine) ActionDocs() []actions.Doc {
	return e.registry.Docs()
}

// HeartbeatInterval is the heartbeat broadcast period.
const HeartbeatInterval = 30 * time.Second

func (e *Engine) heartbeatLoop() {
	t := time.NewTicker(HeartbeatInterval)
	defer t.Stop()
	for {
		select {
		case <-e.hbStop:
			return
		case <-t.C:
			e.BroadcastHeartbeat(HeartbeatInterval)
		}
	}
}

// LifecycleFrame renders the frame a transport sends right after a connection
// is established. V12 requires meta.connect as the first event and names the
// implementation version; V11 keeps its meta_event lifecycle form.
func (e *Engine) LifecycleFrame(protocol, lifecycle string) []byte {
	if NormalizeProtocol(protocol) == ProtocolV12 {
		frame := map[string]any{
			"id":          e.newEventID(),
			"time":        float64(time.Now().UnixMilli()) / 1000,
			"type":        "meta",
			"detail_type": "connect",
			"sub_type":    "",
			"version": map[string]any{
				"impl":           "BreezeFlow",
				"version":        e.cfg.AppVersion,
				"onebot_version": ProtocolV12,
			},
		}
		if lifecycle != "connect" {
			// enable/disable have no standard V12 detail type; the extension
			// keeps the lifecycle visible without pretending to be a connect.
			frame["detail_type"] = "qq.lifecycle"
			frame["sub_type"] = lifecycle
			delete(frame, "version")
		}
		f, err := json.Marshal(frame)
		if err != nil {
			return nil
		}
		return f
	}
	_, body := e.statusBody()
	f, err := json.Marshal(map[string]any{
		"time":            time.Now().Unix(),
		"self_id":         e.SelfID(),
		"post_type":       "meta_event",
		"meta_event_type": "lifecycle",
		"sub_type":        lifecycle,
		"_body":           body,
	})
	_ = err
	return f
}

func (e *Engine) BroadcastLifecycle(lifecycle string) {
	for _, st := range e.stylesInUse() {
		if f := e.LifecycleFrame(st.protocol, lifecycle); f != nil {
			e.broadcast(f, st)
		}
	}
}

func (e *Engine) BroadcastHeartbeat(interval time.Duration) {
	for _, st := range e.stylesInUse() {
		var f []byte
		var err error
		if st.protocol == ProtocolV12 {
			f, err = json.Marshal(map[string]any{
				"id":          e.newEventID(),
				"time":        float64(time.Now().UnixMilli()) / 1000,
				"type":        "meta",
				"detail_type": "heartbeat",
				"sub_type":    "",
				"interval":    int64(interval / time.Millisecond),
			})
		} else {
			f, err = json.Marshal(map[string]any{
				"time":            time.Now().Unix(),
				"self_id":         e.SelfID(),
				"post_type":       "meta_event",
				"meta_event_type": "heartbeat",
				"status":          e.statusBodyMap(),
				"interval":        int64(interval / time.Millisecond),
			})
		}
		if err != nil {
			continue
		}
		e.broadcast(f, st)
	}
}

// Event projects a runtime event into every subscribed protocol shape and
// broadcasts it. The V11 projection is always computed first because message
// bookkeeping (get_msg, recall ids) is defined in terms of it, even when only a
// V12 consumer is attached.
func (e *Engine) Event(ev model.Event) {
	e.eventsIn.Add(1)
	statusCommand := e.handleStatusCommand(ev)
	// One debug line per emitted event, so an operator can confirm what the
	// runtime reported without attaching a client to the websocket.
	if e.log != nil {
		e.log.Debugf("emit %s group=%d user=%d", ev.Kind, ev.GroupID, ev.UserID)
	}
	id := e.newEventID()
	e.rememberEvent(ev, id)

	v11, _ := e.project(ev)
	for _, st := range e.stylesInUse() {
		out, err := e.projectStyle(ev, st, id)
		if err != nil {
			if e.log != nil {
				e.log.Warnf("project event failed: %v", err)
			}
			continue
		}
		if out == nil {
			continue
		}
		b, err := e.encode(out)
		if err != nil {
			continue
		}
		e.broadcast(b, st)
	}
	if v11 == nil {
		return
	}
	if statusCommand && !e.cfg.RouteStatusCommands {
		return
	}
	switch ev.Kind {
	case model.KindFriendMessage, model.KindGroupMessage, model.KindTempMessage:
		// Persist off the event path: BoltDB commits fsync, which would otherwise
		// stall the next inbound event by the full write latency. History paths
		// call rememberMessage synchronously themselves.
		go e.rememberMessage(ev, v11)
		e.updateSentSeq(ev)
	}
}

// projectStyle renders one event for a specific protocol and message form.
func (e *Engine) projectStyle(ev model.Event, st style, id string) (map[string]any, error) {
	if st.protocol == ProtocolV12 {
		return convert.NewV12(e.SelfID(), e.cfg.ReportSelfMessage).Event(ev, id)
	}
	return e.projectWith(ev, st.format)
}

func (e *Engine) statusBody() (int64, map[string]any) {
	st := e.Status()
	sp := e.Stats()
	body := map[string]any{
		"online": st.Online, "good": st.Good, "time": st.Time,
		"eventsIn": sp.EventsIn, "eventsOut": sp.EventsOut,
	}
	return st.Time, body
}

func (e *Engine) statusBodyMap() map[string]any {
	_, m := e.statusBody()
	return m
}

// CallStart places one outbound voice call; a host without call control is
// reported as unsupported.
func (e *Engine) CallStart(ctx context.Context, userID int64, opts model.CallOptions) (model.CallState, error) {
	h, ok := e.host.(interface {
		CallStart(ctx context.Context, userID int64, opts model.CallOptions) (model.CallState, error)
	})
	if !ok {
		return model.CallState{}, fmt.Errorf("call control is not supported by this host")
	}
	return h.CallStart(ctx, userID, opts)
}

// CallHangup ends one call; the host keeps this idempotent.
func (e *Engine) CallHangup(ctx context.Context, callID string) (model.CallState, error) {
	h, ok := e.host.(interface {
		CallHangup(ctx context.Context, callID string) (model.CallState, error)
	})
	if !ok {
		return model.CallState{}, fmt.Errorf("call control is not supported by this host")
	}
	return h.CallHangup(ctx, callID)
}

// CallState queries one call without changing it.
func (e *Engine) CallState(ctx context.Context, callID string) (model.CallState, error) {
	h, ok := e.host.(interface {
		CallState(ctx context.Context, callID string) (model.CallState, error)
	})
	if !ok {
		return model.CallState{}, fmt.Errorf("call control is not supported by this host")
	}
	return h.CallState(ctx, callID)
}

// EmitCallState projects one host transition as a bf_call_state event.
func (e *Engine) EmitCallState(s model.CallState) {
	e.InjectEvent(model.Event{
		Kind:      model.KindBFCallState,
		Time:      time.Now(),
		SelfUIN:   e.SelfID(),
		UserID:    s.UserID,
		CallID:    s.CallID,
		Direction: s.Direction,
		State:     s.State,
		RawCode:   s.RawCode,
		Message:   s.Message,
	})
}

// FetchCustomFaces lists the account's saved stickers; a host without the
// capability is reported as unsupported.
func (e *Engine) FetchCustomFaces(ctx context.Context, count int) ([]model.CustomFace, error) {
	h, ok := e.host.(interface {
		FetchCustomFaces(context.Context, int) ([]model.CustomFace, error)
	})
	if !ok {
		return nil, fmt.Errorf("custom face is not supported by this source")
	}
	return h.FetchCustomFaces(ctx, count)
}

// AddCustomFace uploads one image into the saved stickers.
func (e *Engine) AddCustomFace(ctx context.Context, source, name string) (string, error) {
	h, ok := e.host.(interface {
		AddCustomFace(context.Context, string, string) (string, error)
	})
	if !ok {
		return "", fmt.Errorf("custom face is not supported by this source")
	}
	return h.AddCustomFace(ctx, source, name)
}

// DeleteCustomFace removes one saved sticker.
func (e *Engine) DeleteCustomFace(ctx context.Context, faceID string) error {
	h, ok := e.host.(interface {
		DeleteCustomFace(context.Context, string) error
	})
	if !ok {
		return fmt.Errorf("custom face is not supported by this source")
	}
	return h.DeleteCustomFace(ctx, faceID)
}

// ModifyCustomFace rewrites one sticker's remark.
func (e *Engine) ModifyCustomFace(ctx context.Context, faceID, name string) error {
	h, ok := e.host.(interface {
		ModifyCustomFace(context.Context, string, string) error
	})
	if !ok {
		return fmt.Errorf("custom face is not supported by this source")
	}
	return h.ModifyCustomFace(ctx, faceID, name)
}

// MoveCustomFaceToFront moves one sticker to the front of the list.
func (e *Engine) MoveCustomFaceToFront(ctx context.Context, faceID string) error {
	h, ok := e.host.(interface {
		MoveCustomFaceToFront(context.Context, string) error
	})
	if !ok {
		return fmt.Errorf("custom face is not supported by this source")
	}
	return h.MoveCustomFaceToFront(ctx, faceID)
}

// HandleFriendRequest delegates friend-request handling to capable hosts.
func (e *Engine) HandleFriendRequest(ctx context.Context, flag string, approve bool, remark string) error {
	h, ok := e.host.(interface {
		HandleFriendRequest(context.Context, string, bool, string) error
	})
	if !ok {
		return fmt.Errorf("friend requests unsupported by this source")
	}
	return h.HandleFriendRequest(ctx, flag, approve, remark)
}

// DeleteFriend delegates friend deletion to capable hosts.
func (e *Engine) DeleteFriend(ctx context.Context, userID int64, uid string) error {
	return e.DeleteFriendBlock(ctx, userID, uid, false)
}

// DeleteFriendBlock removes a friend and applies the optional block flag.
func (e *Engine) DeleteFriendBlock(ctx context.Context, userID int64, uid string, block bool) error {
	if h, ok := e.host.(interface {
		DeleteFriendBlock(context.Context, int64, string, bool) error
	}); ok {
		return h.DeleteFriendBlock(ctx, userID, uid, block)
	}
	h, ok := e.host.(interface {
		DeleteFriend(context.Context, int64, string) error
	})
	if !ok {
		return fmt.Errorf("friend deletion unavailable on this source")
	}
	return h.DeleteFriend(ctx, userID, uid)
}

// SetFriendRemark delegates friend remark updates to capable hosts.
func (e *Engine) SetFriendRemark(ctx context.Context, userID int64, remark string) error {
	h, ok := e.host.(interface {
		SetFriendRemark(context.Context, int64, string) error
	})
	if !ok {
		return fmt.Errorf("friend remark unsupported by this source")
	}
	return h.SetFriendRemark(ctx, userID, remark)
}

// FriendsWithCategory delegates the categorized friend list to capable hosts.
func (e *Engine) FriendsWithCategory(ctx context.Context) ([]map[string]any, error) {
	return e.FriendsWithCategoryProfile(ctx, false)
}

// FriendsWithCategoryProfile passes with_profile when the host accepts it.
func (e *Engine) FriendsWithCategoryProfile(ctx context.Context, withProfile bool) ([]map[string]any, error) {
	if h, ok := e.host.(interface {
		FriendsWithCategoryProfile(context.Context, bool) ([]map[string]any, error)
	}); ok {
		return h.FriendsWithCategoryProfile(ctx, withProfile)
	}
	h, ok := e.host.(interface {
		FriendsWithCategory(context.Context) ([]map[string]any, error)
	})
	if !ok {
		return nil, fmt.Errorf("categorized friends unavailable on this source")
	}
	return h.FriendsWithCategory(ctx)
}

// UploadGroupFile delegates group file upload to capable hosts.
func (e *Engine) UploadGroupFile(ctx context.Context, groupID int64, file, name, folder string, uploadFile bool) (string, error) {
	h, ok := e.host.(interface {
		UploadGroupFile(context.Context, int64, string, string, string, bool) (string, error)
	})
	if !ok {
		return "", fmt.Errorf("group files unsupported by this source")
	}
	return h.UploadGroupFile(ctx, groupID, file, name, folder, uploadFile)
}

// UploadPrivateFile delegates private file upload to capable hosts.
func (e *Engine) UploadPrivateFile(ctx context.Context, userID int64, file, name string, uploadFile bool) (string, error) {
	h, ok := e.host.(interface {
		UploadPrivateFile(context.Context, int64, string, string, bool) (string, error)
	})
	if !ok {
		return "", fmt.Errorf("private files unsupported by this source")
	}
	return h.UploadPrivateFile(ctx, userID, file, name, uploadFile)
}

// GroupRootFiles delegates root directory listing to capable hosts.
func (e *Engine) GroupRootFiles(ctx context.Context, groupID int64) (model.GroupFileListing, error) {
	h, ok := e.host.(interface {
		GroupRootFiles(context.Context, int64) (model.GroupFileListing, error)
	})
	if !ok {
		return model.GroupFileListing{}, fmt.Errorf("group files unsupported by this source")
	}
	return h.GroupRootFiles(ctx, groupID)
}

// GroupFilesByFolder delegates directory listing to capable hosts.
func (e *Engine) GroupFilesByFolder(ctx context.Context, groupID int64, folderID string) (model.GroupFileListing, error) {
	h, ok := e.host.(interface {
		GroupFilesByFolder(context.Context, int64, string) (model.GroupFileListing, error)
	})
	if !ok {
		return model.GroupFileListing{}, fmt.Errorf("group files unsupported by this source")
	}
	return h.GroupFilesByFolder(ctx, groupID, folderID)
}

// CreateGroupFolder delegates folder creation to capable hosts.
func (e *Engine) CreateGroupFolder(ctx context.Context, groupID int64, name, parentID string) (model.GroupFolderInfo, error) {
	h, ok := e.host.(interface {
		CreateGroupFolder(context.Context, int64, string, string) (model.GroupFolderInfo, error)
	})
	if !ok {
		return model.GroupFolderInfo{}, fmt.Errorf("group files unsupported by this source")
	}
	return h.CreateGroupFolder(ctx, groupID, name, parentID)
}

// MoveGroupFile delegates file move to capable hosts.
func (e *Engine) MoveGroupFile(ctx context.Context, groupID int64, fileID, parentDirectory, targetDirectory string) error {
	h, ok := e.host.(interface {
		MoveGroupFile(context.Context, int64, string, string, string) error
	})
	if !ok {
		return fmt.Errorf("group files unsupported by this source")
	}
	return h.MoveGroupFile(ctx, groupID, fileID, parentDirectory, targetDirectory)
}

// GroupFileURL delegates group file download URL lookup to capable hosts.
func (e *Engine) GroupFileURL(ctx context.Context, groupID int64, fileID string) (string, error) {
	h, ok := e.host.(interface {
		GroupFileURL(context.Context, int64, string) (string, error)
	})
	if !ok {
		return "", fmt.Errorf("group file url requires a live QQ session")
	}
	return h.GroupFileURL(ctx, groupID, fileID)
}

// GroupFileURLBus delegates a group file URL lookup pinned to an explicit bus
// id, falling back to automatic detection when the source has no bus variant.
func (e *Engine) GroupFileURLBus(ctx context.Context, groupID int64, fileID string, busID int32) (string, error) {
	h, ok := e.host.(interface {
		GroupFileURLBus(context.Context, int64, string, int32) (string, error)
	})
	if !ok {
		return e.GroupFileURL(ctx, groupID, fileID)
	}
	return h.GroupFileURLBus(ctx, groupID, fileID, busID)
}

// PrivateFileURL delegates the native private-file download URL lookup.
func (e *Engine) PrivateFileURL(ctx context.Context, userID int64, fileID, fileHash string) (string, error) {
	h, ok := e.host.(interface {
		PrivateFileURL(context.Context, int64, string, string) (string, error)
	})
	if !ok {
		if u, found := e.MediaURL(fileHash); found && u != "" {
			return u, nil
		}
		return "", fmt.Errorf("private file url requires a live QQ session")
	}
	return h.PrivateFileURL(ctx, userID, fileID, fileHash)
}

// GroupSystemMsg delegates group system-message queries to capable hosts.
func (e *Engine) GroupSystemMsg(ctx context.Context, status string, count int32, groupID int64, onlyPending bool) (map[string]any, error) {
	h, ok := e.host.(interface {
		GroupSystemMsg(context.Context, string, int32, int64, bool) (map[string]any, error)
	})
	if !ok {
		return nil, fmt.Errorf("request queue unsupported by this source")
	}
	return h.GroupSystemMsg(ctx, status, count, groupID, onlyPending)
}

// DoubtFriendsAddRequest delegates doubt-friend request queries to capable hosts.
func (e *Engine) DoubtFriendsAddRequest(ctx context.Context, count int32) ([]map[string]any, error) {
	h, ok := e.host.(interface {
		DoubtFriendsAddRequest(context.Context, int32) ([]map[string]any, error)
	})
	if !ok {
		return nil, fmt.Errorf("request queue unsupported by this source")
	}
	return h.DoubtFriendsAddRequest(ctx, count)
}

// SetDoubtFriendsAddRequest delegates doubt-friend request handling to capable hosts.
func (e *Engine) SetDoubtFriendsAddRequest(ctx context.Context, flag string, approve bool, remark string) error {
	h, ok := e.host.(interface {
		SetDoubtFriendsAddRequest(context.Context, string, bool, string) error
	})
	if !ok {
		return fmt.Errorf("request queue unsupported by this source")
	}
	return h.SetDoubtFriendsAddRequest(ctx, flag, approve, remark)
}

// OnlineClients delegates online-device queries to capable hosts.
func (e *Engine) OnlineClients(ctx context.Context) ([]map[string]any, error) {
	h, ok := e.host.(interface {
		OnlineClients(context.Context) ([]map[string]any, error)
	})
	if !ok {
		return nil, fmt.Errorf("online status unsupported by this source")
	}
	return h.OnlineClients(ctx)
}

// OnlineClientsNoCache asks the host for a fresh device snapshot when no_cache is set.
func (e *Engine) OnlineClientsNoCache(ctx context.Context, noCache bool) ([]map[string]any, error) {
	if noCache {
		if h, ok := e.host.(interface {
			OnlineClientsNoCache(context.Context, bool) ([]map[string]any, error)
		}); ok {
			return h.OnlineClientsNoCache(ctx, noCache)
		}
	}
	// Hosts without a device cache always answer live queries.
	return e.OnlineClients(ctx)
}

// SetOnlineStatus delegates online-status updates to capable hosts.
func (e *Engine) SetOnlineStatus(ctx context.Context, status, extStatus, batteryStatus int) error {
	h, ok := e.host.(interface {
		SetOnlineStatus(context.Context, int, int, int) error
	})
	if !ok {
		return fmt.Errorf("online status unsupported by this source")
	}
	return h.SetOnlineStatus(ctx, status, extStatus, batteryStatus)
}

// SetInputStatus delegates input-status requests to capable hosts.
func (e *Engine) SetInputStatus(ctx context.Context, chatType int, toUID int64, eventType int) error {
	h, ok := e.host.(interface {
		SetInputStatus(context.Context, int, int64, int) error
	})
	if !ok {
		return fmt.Errorf("input status unsupported by this source")
	}
	return h.SetInputStatus(ctx, chatType, toUID, eventType)
}

// SetSelfLongNick delegates long-nick updates to capable hosts.
func (e *Engine) SetSelfLongNick(ctx context.Context, longNick string) error {
	h, ok := e.host.(interface {
		SetSelfLongNick(context.Context, string) error
	})
	if !ok {
		return fmt.Errorf("profile updates unsupported by this source")
	}
	return h.SetSelfLongNick(ctx, longNick)
}

// SetQQProfile delegates profile updates to capable hosts.
func (e *Engine) SetQQProfile(ctx context.Context, nickname, personalNote string, sex int, birthday string) error {
	h, ok := e.host.(interface {
		SetQQProfile(context.Context, string, string, int, string) error
	})
	if !ok {
		return fmt.Errorf("profile updates unsupported by this source")
	}
	return h.SetQQProfile(ctx, nickname, personalNote, sex, birthday)
}

// GroupShutList delegates mute-list queries to capable hosts.
func (e *Engine) GroupShutList(ctx context.Context, groupID int64) ([]map[string]any, error) {
	h, ok := e.host.(interface {
		GroupShutList(context.Context, int64) ([]map[string]any, error)
	})
	if !ok {
		return nil, fmt.Errorf("group notices unsupported by this source")
	}
	return h.GroupShutList(ctx, groupID)
}

// GroupNotice delegates group-notice queries to capable hosts.
func (e *Engine) GroupNotice(ctx context.Context, groupID int64, count int32) ([]map[string]any, error) {
	h, ok := e.host.(interface {
		GroupNotice(context.Context, int64, int32) ([]map[string]any, error)
	})
	if !ok {
		return nil, fmt.Errorf("group notices unsupported by this source")
	}
	return h.GroupNotice(ctx, groupID, count)
}

// SendGroupNotice delegates group-notice publishing to capable hosts.
func (e *Engine) SendGroupNotice(ctx context.Context, groupID int64, opt model.GroupNoticeOptions) (string, error) {
	h, ok := e.host.(interface {
		SendGroupNotice(context.Context, int64, model.GroupNoticeOptions) (string, error)
	})
	if !ok {
		return "", fmt.Errorf("group notices unsupported by this source")
	}
	return h.SendGroupNotice(ctx, groupID, opt)
}

// PttText delegates voice transcription to capable hosts.
func (e *Engine) PttText(ctx context.Context, messageID int64) (string, error) {
	h, ok := e.host.(interface {
		PttText(context.Context, int64) (string, error)
	})
	if !ok {
		return "", fmt.Errorf("voice transcription unsupported by this source")
	}
	return h.PttText(ctx, messageID)
}
