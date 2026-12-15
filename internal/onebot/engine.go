package onebot

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"obrt/internal/model"
	"obrt/internal/obs"
	"obrt/internal/onebot/actions"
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
}

type rawSubscriber struct {
	ch     chan model.Event
	closed bool
	drops  int
}

type Engine struct {
	cfg  Config
	host Host
	st   store.Store
	log  *obs.Logger

	mu       sync.RWMutex
	login    LoginInfo
	online   atomic.Bool
	started  time.Time
	subs     map[int64]*subscriber
	rawSubs  map[int64]*rawSubscriber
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
	// mediaURL resolves a file reference to an http address a consumer can
	// fetch. Optional: without it the file-url actions report unsupported.
	mediaURL func(path string) (string, bool)
	// syntheticSends holds the placeholder records awaiting their real seq from
	// the listener echo; the key is the id handed to the client.
	syntheticSends map[int32]sentMemo
	// pendingEcho holds seqs whose echo arrived before the send was registered.
	pendingEcho map[convKey][]int64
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
		started:        time.Now(),
		subs:           make(map[int64]*subscriber),
		rawSubs:        make(map[int64]*rawSubscriber),
		syntheticSends: make(map[int32]sentMemo),
		pendingEcho:    make(map[convKey][]int64),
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
	for id, rs := range e.rawSubs {
		if !rs.closed {
			rs.closed = true
			close(rs.ch)
		}
		delete(e.rawSubs, id)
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

// SubscribeFormat subscribes with an explicit render style. An endpoint that
// serves a CQ-string bot passes "string"; anything else gets the default.
func (e *Engine) SubscribeFormat(buf int, format string) (<-chan []byte, func()) {
	if buf <= 0 {
		buf = 128
	}
	if format != "string" {
		format = "array"
	}
	e.mu.Lock()
	id := e.subNext
	e.subNext++
	s := &subscriber{ch: make(chan []byte, buf), format: format}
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

// broadcastFrame delivers one already-rendered frame. Only subscribers whose
// format matches receive it; callers use broadcastEvent when both styles may be
// needed.
func (e *Engine) broadcast(frame []byte, format string) {
	e.mu.Lock()
	var dead []int64
	for id, s := range e.subs {
		if s.closed || s.format != format {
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

// broadcastAll delivers one frame to every subscriber regardless of format; it is
// for lifecycle and heartbeat frames, which carry no message payload.
func (e *Engine) broadcastAll(frame []byte) {
	e.mu.Lock()
	var dead []int64
	for id, s := range e.subs {
		if s.closed {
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
	e.mu.Unlock()
}

// formatsInUse reports the distinct render styles currently subscribed, so an
// event is projected once per style instead of once per connection.
func (e *Engine) formatsInUse() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	seen := map[string]bool{}
	out := make([]string, 0, 2)
	for _, s := range e.subs {
		if s.closed || seen[s.format] {
			continue
		}
		seen[s.format] = true
		out = append(out, s.format)
	}
	if len(out) == 0 {
		out = append(out, e.cfg.MessageFormat)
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

func (e *Engine) LifecycleFrame(lifecycle string) []byte {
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
	e.broadcastAll(e.LifecycleFrame(lifecycle))
}

func (e *Engine) BroadcastHeartbeat(interval time.Duration) {
	f, err := json.Marshal(map[string]any{
		"time":            time.Now().Unix(),
		"self_id":         e.SelfID(),
		"post_type":       "meta_event",
		"meta_event_type": "heartbeat",
		"status":          e.statusBodyMap(),
		"interval":        int64(interval / time.Millisecond),
	})
	if err != nil {
		return
	}
	e.broadcastAll(f)
}

// SubscribeRaw subscribes to raw domain events before protocol-specific
// projection (used by multi-protocol adapters such as Milky).
func (e *Engine) SubscribeRaw(buf int) (<-chan model.Event, func()) {
	if buf <= 0 {
		buf = 128
	}
	e.mu.Lock()
	id := e.subNext
	e.subNext++
	rs := &rawSubscriber{ch: make(chan model.Event, buf)}
	e.rawSubs[id] = rs
	e.mu.Unlock()
	return rs.ch, func() {
		e.mu.Lock()
		if cur, ok := e.rawSubs[id]; ok {
			if !cur.closed {
				cur.closed = true
				close(cur.ch)
			}
			delete(e.rawSubs, id)
		}
		e.mu.Unlock()
	}
}

func (e *Engine) broadcastRaw(ev model.Event) {
	e.mu.Lock()
	if len(e.rawSubs) == 0 {
		e.mu.Unlock()
		return
	}
	var dead []int64
	for id, rs := range e.rawSubs {
		if rs.closed {
			continue
		}
		select {
		case rs.ch <- ev.Clone():
			rs.drops = 0
		default:
			rs.drops++
			if rs.drops > 8 {
				rs.closed = true
				close(rs.ch)
				dead = append(dead, id)
			}
		}
	}
	for _, id := range dead {
		delete(e.rawSubs, id)
	}
	e.mu.Unlock()
}

// Event projects a runtime event into the OneBot v11 event form and
// broadcasts it. MessageFormat selects array or CQ string form.
func (e *Engine) Event(ev model.Event) {
	e.eventsIn.Add(1)
	e.broadcastRaw(ev)
	statusCommand := e.handleStatusCommand(ev)
	// One debug line per emitted event, so an operator can confirm what the
	// runtime reported without attaching a client to the websocket.
	if e.log != nil {
		e.log.Debugf("emit %s post_type=%s group=%d user=%d", ev.Kind, ev.Kind, ev.GroupID, ev.UserID)
	}
	var firstOut map[string]any
	for _, format := range e.formatsInUse() {
		out, err := e.projectWith(ev, format)
		if err != nil {
			if e.log != nil {
				e.log.Warnf("project event failed: %v", err)
			}
			continue
		}
		if firstOut == nil {
			firstOut = out
		}
		b, err := e.encode(out)
		if err != nil {
			continue
		}
		e.broadcast(b, format)
	}
	if firstOut == nil {
		return
	}
	if statusCommand && !e.cfg.RouteStatusCommands {
		return
	}
	switch ev.Kind {
	case model.KindFriendMessage, model.KindGroupMessage, model.KindTempMessage:
		e.rememberMessage(ev, firstOut)
		e.updateSentSeq(ev)
	}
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
