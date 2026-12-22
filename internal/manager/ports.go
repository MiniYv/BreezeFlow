package manager

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"obrt/internal/bridge/qqsrc"
	"obrt/internal/host/qq"
	"obrt/internal/model"
	"obrt/internal/obs"
	"obrt/internal/onebot/msgparse"
	"obrt/internal/protocol/wire"
	"obrt/internal/session"
)

type proxySidecarReleaser interface {
	ProxySidecarReady()
}

// installGoqBinderFor installs the goq binder when a qq-kind instance exists,
// and also on a fresh install with zero instances so account discovery can run
// (fake/tcp-only test configs still never start the named-pipe accept loop).
func (m *Manager) installGoqBinderFor(cfgs []Config) {
	for _, cfg := range cfgs {
		if cfg.Source.Kind == "qq" {
			m.installGoqBinder()
			return
		}
	}
	if len(cfgs) == 0 {
		m.installGoqBinder()
	}
}

// installGoqBinder registers the uin->instance resolver with the shared goq hub.
// The closure reads live instance state, so a re-announced hello always resolves
// against the current registry even after an identity is learned at runtime.
func (m *Manager) installGoqBinder() {
	hub := qq.StartGoqServer()
	hub.SetLogger(m.log)
	hub.SetBinder(func(uin int64) string {
		if uin <= 0 {
			return ""
		}
		m.mu.RLock()
		defer m.mu.RUnlock()
		for _, id := range m.order {
			inst := m.insts[id]
			if inst == nil {
				continue
			}
			if inst.cfg.UIN == uin {
				return id
			}
			if inst.eng != nil {
				if cu, _ := inst.eng.Identity(); cu == uin {
					return id
				}
			}
		}
		return ""
	})
	// A goq hello before login carries uin=0 and stays pending; the watcher
	// reads login.enc off the default profile and binds the connection by pid
	// once the account is known, so a freshly injected QQ becomes ready without
	// any operator step.
	qq.StartGoqServer().SetPIDBinder(func(pid uint32) (int64, string) {
		if pid == 0 {
			return 0, ""
		}
		profile, _ := qq.ProcessProfileDir(pid)
		m.mu.RLock()
		defer m.mu.RUnlock()
		for _, id := range m.order {
			inst := m.insts[id]
			if inst == nil || inst.cfg.Source.Kind != "qq" || inst.cfg.UIN <= 0 {
				continue
			}
			if inst.qqlnk != nil && inst.qqlnk.HookedPID() == pid {
				return inst.cfg.UIN, id
			}
			if profile != "" && inst.cfg.Source.ProfileDir != "" &&
				qq.SameProfileDir(inst.cfg.Source.ProfileDir, profile) {
				return inst.cfg.UIN, id
			}
		}
		return 0, ""
	})
	m.goqWatchOnce.Do(func() {
		m.goqWatchDone = make(chan struct{})
		go m.watchGoqPending()
	})
}

// watchGoqPending periodically resolves the accounts on every running QQ main
// process and binds any pending goq connection by pid. It exits when the
// manager stops.
func (m *Manager) watchGoqPending() {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-m.goqWatchDone:
			return
		case <-ticker.C:
			m.bindPendingByProfiles()
		}
	}
}

// bindPendingByProfiles walks every QQ main process (one per --user-data-dir
// instance), reads each instance's user-data-dir, and binds a pending goq
// connection for each logged-in account found there. It replaces the single
// default-profile fast path so multi-open accounts are discovered too.
func (m *Manager) bindPendingByProfiles() {
	mains, err := qq.MainProcesses(qq.ProcessName())
	if err != nil {
		m.log.Debugf("goq pending bind: main processes err=%v", err)
		return
	}
	for _, main := range mains {
		m.bindPendingForMain(main)
	}
}

func (m *Manager) bindPendingForMain(main qq.Process) {
	args, err := qq.ProcessArgs(main.PID)
	if err != nil {
		m.log.Debugf("goq pending bind: cmdline pid=%d err=%v", main.PID, err)
		return
	}
	dir := qq.ExtractUserDataDir(args)
	if dir == "" {
		dir = qq.DefaultProfileDir()
	}
	if dir == "" {
		return
	}
	// Partitions is the per-instance signal (one qqnt_<uin> per user-data-dir,
	// newest wins); login.enc is shared on Windows and only reports the last
	// account that logged in anywhere, so it is a fallback, not the source.
	uin := qq.DiscoverUINFromPartitions(dir)
	nickname := ""
	if uin <= 0 {
		acc, aerr := qq.DiscoverAccount(dir)
		if aerr != nil {
			m.log.Debugf("goq pending bind: discover %s err=%v", dir, aerr)
			return
		}
		uin, err = strconv.ParseInt(acc.UIN, 10, 64)
		nickname = acc.Nickname
	} else {
		nickname = qq.NicknameFor(uin)
	}
	if err != nil || uin <= 0 {
		m.log.Debugf("goq pending bind: uin invalid: %v", err)
		return
	}
	// Register first: discovery must land the account even when it is not
	// injected (no pending goq connection yet). Upsert is idempotent by uin, so
	// this also covers a connection that announced its uin in the hello frame
	// and was bound before the watcher saw it.
	if m.registerAccount != nil {
		if uerr := m.registerAccount(uin, nickname, dir); uerr != nil && m.log != nil {
			m.log.Debugf("goq register account uin=%d: %v", uin, uerr)
		}
	}
	hub := qq.StartGoqServer()
	// Skip already-bound uins: BindByPID takes over (and closes) the previous
	// connection, which makes QQ's reconnectLoop redial endlessly. Only bind a
	// pending connection once.
	if hub.BoundInstance(uin) != "" {
		return
	}
	inst, berr := hub.BindByPID(main.PID, uin)
	if berr != nil {
		m.log.Debugf("goq pending bind: pid=%d uin=%d err=%v", main.PID, uin, berr)
		return
	}
	m.log.Infof("goq pending bound: pid=%d uin=%d instance=%s", main.PID, uin, inst)
}

func openEndpoint(cfg SourceConfig, log *obs.Logger) (session.Endpoint, error) {
	max := wire.ClampMaxFrameBytes(cfg.MaxFrameBytes)
	switch cfg.Kind {
	case "tcp":
		addr := cfg.Addr
		if addr == "" {
			addr = "127.0.0.1:6700"
		}
		return session.ListenTCP(addr, max)
	case "unix":
		if cfg.Addr == "" {
			return nil, fmt.Errorf("manager: unix source requires addr")
		}
		return session.ListenUnix(cfg.Addr, max)
	case "stdio":
		if cfg.Addr == "" {
			return nil, fmt.Errorf("manager: stdio source requires a command")
		}
		return session.StartStdio(cfg.Addr, max)
	case "qq":
		// External-style modes never inject inside obrtd (Linux start.sh owns
		// injection), so a dllPath is only required for local-injection modes.
		if cfg.DLLPath == "" && !qq.IsExternalInjectMode(cfg.InjectMode) {
			return nil, fmt.Errorf("manager: qq source requires source.dllPath")
		}
		return qq.New(qq.Config{
			ProcessName: cfg.ProcessName, DLLPath: cfg.DLLPath, PipeName: cfg.PipeName,
			QQPath: cfg.QQPath, PID: cfg.PID, MaxFrameBytes: max, Log: log,
			InjectMode: cfg.InjectMode, SessionAddr: cfg.SessionAddr,
			ProfileDir: cfg.ProfileDir,
		}), nil
	case "fake":
		return session.NewFake(), nil
	default:
		return nil, fmt.Errorf("manager: unknown source kind %q", cfg.Kind)
	}
}

// allocPortPair assigns the HTTP and WS ports for one instance.
//
// wantHTTP/wantWS are the explicitly configured ports; 0 means auto-assign. The
// auto rule follows the plan: account index n gets http=3000+2n, ws=3001+2n.
// A port already claimed by another instance is a hard error — it is never
// silently shifted, so an operator mistake stays visible.
func allocPortPair(index int, used map[int]string, wantHTTP, wantWS int) (int, int, error) {
	httpPort := wantHTTP
	wsPort := wantWS
	if httpPort <= 0 {
		httpPort = 3000 + 2*index
	}
	if wsPort <= 0 {
		wsPort = 3001 + 2*index
	}
	if owner, ok := used[httpPort]; ok {
		return 0, 0, fmt.Errorf("http port %d already used by instance %s", httpPort, owner)
	}
	if owner, ok := used[wsPort]; ok {
		return 0, 0, fmt.Errorf("ws port %d already used by instance %s", wsPort, owner)
	}
	if httpPort == wsPort {
		return 0, 0, fmt.Errorf("http and ws ports collide at %d", httpPort)
	}
	return httpPort, wsPort, nil
}

// Cache caps for the per-message and per-conversation state below. Each entry
// only matters for recent traffic, so bounding keeps RSS flat over a long
// session without touching recall, reply or lookup behaviour on live traffic.
const (
	msgRefCap  = 8192 // msgRefs / msgRefsByID / msgRefsByRuntime
	sentRefCap = 4096 // most recent self-sent messages
	convCap    = 8192 // distinct conversations the poller sweeps
)

// qqLink bridges a hook-pipe source into the event pipeline: accepts the
// pipe connection, runs the capture reader and forwards model events to
type qqLink struct {
	src         session.Endpoint
	log         *obs.Logger
	onIdentity  func(qqsrc.Identity)
	onConnected func(bool)
	// mediaLog paces the media failure lines so a burst cannot flood the log.
	mediaLog *mediaLog

	mu sync.Mutex
	// cfgUIN is the account this instance is bound to. The bridge needs it before
	// any identity record arrives: a send is reported as self-sent only when
	// UserID equals SelfUIN, and a zero SelfUIN would file it as an incoming
	// message instead.
	cfgUIN  int64
	cfgNick string
	// loginMode/autoLogin come from the instance source config.
	loginMode  string
	autoLogin  *bool
	profileDir string
	// recent holds the newest messages per conversation. A client recalls by the
	// id it was given, and the service needs the server's id, so the mapping has
	// to be kept.
	recent map[string][]qq.Message
	// groupNames caches group titles seen on any record, so member and gray
	// events that carry only a group code still render a real name.
	groupNames sync.Map
	// convs lists conversations seen on any event; the poller sweeps them for
	// records QQ's listener delays or drops.
	convs map[qq.Peer]bool
	// friendNicks caches peer titles seen on private records, so self-sent
	// lines can name the other side (QQ's own-send echo carries none).
	friendNicks sync.Map
	// nickQueue holds peers waiting for a name lookup; nickAsked guards repeats.
	nickQueue chan int64
	nickAsked sync.Map
	// nickForceOnce allows exactly one live member-list read per process start.
	nickForceOnce atomic.Bool
	// sentRefs maps the seq this runtime handed out to the id the server assigned
	// and the conversation it lives in. A recall needs all three, and the send
	// reply carries none of them: they are learned from the listener, which
	// reports this account's own messages.
	sentRefs map[int64]sentRef
	// sentRefOrder records insertion order so sentRefs can evict the oldest.
	sentRefOrder []int64
	// pending holds sends whose server id has not come back yet.
	pending []pendingSend
	// earlyEcho holds listener records that arrived before the send reply.
	earlyEcho map[convKey][]sentRef
	// groupWatch is the poll set; groupSnaps is the last observed state.
	groupWatch map[int64]bool
	groupSnaps map[int64]*groupSnap
	// msgRefs maps the server seq of every message seen this session to its id
	// and sender, which is what a reply element needs.
	msgRefs          map[int64]msgRef
	msgRefsByID      map[string]int64
	msgRefsByRuntime map[int32]msgRef
	// lastInput* dedupes QQ's occasional double dispatch of onInputStatusPush.
	lastInputUin  int64
	lastInputType int64
	lastInputTS   string
	// cache holds originals by content hash, so a consumer never depends on the
	// client having finished its own download.
	cache *mediaCache
	// qr caches the last login picture; see qrserve.go.
	qr *qrCache
	// qrSrv is the loopback login page, kept so it can be closed the moment login
	// succeeds: the page hands out a login credential and has no use afterwards.
	qrSrv   *http.Server
	qrSrvMu sync.Mutex
	// qrPage keeps the login page off unless this run was asked for it.
	qrPage atomic.Bool
	reader *qqsrc.Reader
	svc    *qq.Service
	// call owns the voice-call control plane; callEmit is its event sink.
	call     *qq.CallManager
	callEmit func(model.CallState)
	// seenMsgs holds the message ids already reported: QQ delivers one message
	// through several callbacks, and only the server id is common to all of them.
	seenMsgs map[string]struct{}
	// lastEvtUnix is the unix time of the last pushed listener event; pollers
	// back off while events are flowing and only sweep after a long silence.
	lastEvtUnix atomic.Int64
	// startedUni is when this process began. A list-update callback replays the
	// whole conversation, so a message timestamped before this moment is history
	// the client re-sent, not news.
	startedUni int64
	// evCh carries events pushed from QQ. The file tail stays as a fallback for
	// when a push fails, so neither transport is a single point of loss.
	evCh    chan qq.RawEvent
	emit    func(model.Event)
	selfUIN int64
	nick    string
	// attachedPID is the client this bridge holds a pipe to, 0 when detached.
	attachedPID uint32
	healthy     atomic.Bool
	desc        atomic.Value
}

// msgRef is the reply target: the server id, the sender and the text QQ shows
// inside the quote box. It also carries the conversation, because a recall of
// somebody else's message needs the same three fields a send reply never
// provides.
type pttMeta struct {
	MD5      string
	Size     int64
	Duration int64
	Format   int64
	UUID     string
	FileID   int64
}

type msgRef struct {
	Seq        int64
	MsgID      string
	SenderNick string
	SenderUin  string
	SenderUID  string
	Text       string
	Time       int64
	PeerUID    string
	Chat       int
	Ptt        pttMeta
}

// rememberMsgRef records one message for future reply lookups and recalls.
func (l *qqLink) rememberMsgRef(runtimeID int32, seq int64, msgID, senderNick, senderUin, senderUID, text string, unix int64, peerUID string, chat int, ptt pttMeta) {
	if seq == 0 || msgID == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.msgRefs == nil {
		l.msgRefs = make(map[int64]msgRef)
	}
	if l.msgRefsByID == nil {
		l.msgRefsByID = make(map[string]int64)
	}
	if l.msgRefsByRuntime == nil {
		l.msgRefsByRuntime = make(map[int32]msgRef)
	}
	if len(l.msgRefs) > msgRefCap {
		l.msgRefs = make(map[int64]msgRef)
		l.msgRefsByID = make(map[string]int64)
		l.msgRefsByRuntime = make(map[int32]msgRef)
	}
	ref := msgRef{Seq: seq, MsgID: msgID, SenderNick: senderNick, SenderUin: senderUin, SenderUID: senderUID, Text: text, Time: unix, PeerUID: peerUID, Chat: chat, Ptt: ptt}
	l.msgRefs[seq] = ref
	l.msgRefsByID[msgID] = seq
	if runtimeID != 0 {
		l.msgRefsByRuntime[runtimeID] = ref
	}
}

// newQQLink wires a hook-pipe source to the capture bridge.
func newQQLink(src session.Endpoint, log *obs.Logger, dataDir string) *qqLink {
	l := &qqLink{src: src, log: log, nickQueue: make(chan int64, 256),
		recent: make(map[string][]qq.Message), sentRefs: make(map[int64]sentRef), earlyEcho: make(map[convKey][]sentRef),
		cache: newMediaCache(dataDir), mediaLog: newMediaLog(), qr: &qrCache{},
		startedUni: time.Now().Unix()}
	l.desc.Store("hook pipe")
	return l
}

// convKey identifies a conversation for early-echo pairing.
type convKey struct {
	group int
	peer  string
}

// sentRef is one message this account sent, as the listener reported it.
type sentRef struct {
	MsgID   string
	PeerUID string
	Chat    int
	Text    string
}

// pendingSend is a send whose server id is not known yet. The listener reports
// the message a moment later, and the text plus conversation is what ties the
// two together.
type pendingSend struct {
	seq     int64
	chat    int
	peerUID string
	text    string
}

// rememberSentRef stores a sent reference, evicting the oldest entry once the
// map outgrows its cap. Callers hold l.mu. Recall and reply targeting only
// need recent sends, so a FIFO bound is enough.
func (l *qqLink) rememberSentRef(seq int64, ref sentRef) {
	if _, exists := l.sentRefs[seq]; !exists {
		l.sentRefOrder = append(l.sentRefOrder, seq)
	}
	l.sentRefs[seq] = ref
	for len(l.sentRefOrder) > sentRefCap {
		oldest := l.sentRefOrder[0]
		delete(l.sentRefs, oldest)
		l.sentRefOrder = l.sentRefOrder[1:]
	}
}

// rememberSent records the server id of a message this account sent, and pairs
// the oldest pending send in the same conversation: sends are serialised
// through the single bridge call path, so order is the pairing key.
func (l *qqLink) rememberSent(seq int64, msgID, peerUID string, chat int, text string) {
	if msgID == "" {
		return
	}
	ref := sentRef{MsgID: msgID, PeerUID: peerUID, Chat: chat, Text: text}
	l.mu.Lock()
	defer l.mu.Unlock()
	if seq != 0 {
		l.rememberSentRef(seq, ref)
	}
	match := -1
	for i, p := range l.pending {
		if p.chat != chat || p.peerUID != peerUID || p.text != text {
			continue
		}
		if match != -1 {
			match = -2
			break
		}
		match = i
	}
	if match >= 0 {
		p := l.pending[match]
		l.rememberSentRef(p.seq, ref)
		l.pending = append(l.pending[:match], l.pending[match+1:]...)
		return
	}
	if match == -2 {
		// Equal-text sends are ambiguous; retain the echo for explicit recovery
		// instead of assigning its server id to the wrong local message.
		key := convKey{group: chat, peer: peerUID}
		l.earlyEcho[key] = append(l.earlyEcho[key], ref)
		return
	}
	// The echo can beat the send reply (observed: ~0.7s earlier on this build).
	// Nothing to pair against yet, so keep the real server id by conversation;
	// claimSent drains this when the send returns. Without it a fast echo leaves
	// the recalled message unresolvable.
	key := convKey{group: chat, peer: peerUID}
	l.earlyEcho[key] = append(l.earlyEcho[key], ref)
	if len(l.earlyEcho[key]) > 8 {
		l.earlyEcho[key] = l.earlyEcho[key][1:]
	}
}

// claimSent pairs a completed send with a listener record that arrived first.
func (l *qqLink) claimSent(p pendingSend) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.pending = append(l.pending, p)
	if len(l.pending) > 32 {
		l.pending = l.pending[1:]
	}
}

// SetIdentitySink registers the self-identity consumer (uin/nick/avatar).
func (l *qqLink) SetIdentitySink(cb func(qqsrc.Identity)) { l.onIdentity = cb }

// SetSelfIdentity binds the account number and display name this bridge reports
// self-sent messages for: a message sent from the phone or the desktop UI exists
// only in the capture, prefixed with that name.
func (l *qqLink) SetSelfIdentity(uin int64, nick string) {
	l.mu.Lock()
	l.cfgUIN = uin
	l.selfUIN = uin
	l.cfgNick = nick
	l.nick = nick
	l.mu.Unlock()
}

// SetSelfUIN binds the account number this bridge reports sends for.
func (l *qqLink) SetSelfUIN(uin int64) {
	l.mu.Lock()
	l.cfgUIN = uin
	l.selfUIN = uin
	l.mu.Unlock()
}

// SetProfileDir pins the account profile so pid-based goq routing works before
// QQ has announced an identity.
func (l *qqLink) SetProfileDir(dir string) {
	l.mu.Lock()
	l.profileDir = dir
	l.mu.Unlock()
}

// SetLoginPolicy stores the post-inject login behavior for this instance.
func (l *qqLink) SetLoginPolicy(mode string, auto *bool) {
	l.mu.Lock()
	l.loginMode = mode
	if auto != nil {
		v := *auto
		l.autoLogin = &v
	} else {
		l.autoLogin = nil
	}
	l.mu.Unlock()
}

// SetConnectedSink is called with true once a hook connection is attached and
// false when it goes away. Online state must follow this, not goroutine start.
func (l *qqLink) SetConnectedSink(fn func(bool)) {
	l.mu.Lock()
	l.onConnected = fn
	l.mu.Unlock()
}

// SetSource supplies the endpoint once the instance has created it.
//
// The link is constructed while building the engine, which happens before the
// instance resolves its transport endpoint; taking the endpoint here keeps a
// single link object usable both as the Host and as the event source.
func (l *qqLink) SetSource(src session.Endpoint) {
	l.mu.Lock()
	l.src = src
	l.mu.Unlock()
}

// Run attaches once, polls the capture stream and emits events until the
// ctx cancels or the pipe fails.
func (l *qqLink) Run(ctx context.Context, emit func(model.Event)) error {
	l.mu.Lock()
	src := l.src
	l.mu.Unlock()
	if src == nil {
		return fmt.Errorf("qq link: no source configured")
	}
	conn, err := src.Accept(ctx)
	if err != nil {
		return fmt.Errorf("qq link: %w", err)
	}
	defer conn.Close()
	defer l.SetAttachedPID(0)

	// Record which client the pipe belongs to: the panel shows it, and a scan
	// uses it to mark a process as already hooked.
	pid := uint32(0)
	if qsrc, ok := src.(interface{ PID() uint32 }); ok {
		pid = qsrc.PID()
	}
	if pid == 0 {
		l.mu.Lock()
		prof := l.profileDir
		l.mu.Unlock()
		if prof != "" {
			pid = qq.MainPIDForProfile(qq.ProcessName(), prof)
		}
	}
	l.mu.Lock()
	l.attachedPID = pid
	sink := l.onConnected
	l.mu.Unlock()
	if sink != nil {
		sink(true)
		defer sink(false)
	}

	pc := pipeConnAdapter{conn}
	r := qqsrc.New(pc, 0)
	// The hello frame is where a transport that cannot be probed for a pid
	// reports the process it landed in; without it the panel cannot mark
	// anything as injected, even though the bridge is clearly working.
	r.OnHello(func(pid uint32, _ int64, _ string) {
		if pid > 0 {
			l.SetAttachedPID(pid)
			l.mu.Lock()
			if l.svc != nil {
				l.svc.SetGoqTargetPID(pid)
			}
			l.mu.Unlock()
		}
	})
	r.PollDelay(time.Second)

	l.mu.Lock()
	l.reader = r
	l.emit = emit
	// The send path shares this reader rather than dialling: the pipe serves one
	// client, so a second connection would be refused outright.
	l.svc = qq.NewService(qq.NewRPCFromRoundTripper(r, 0))
	l.svc.SetLogger(l.log)
	l.svc.SetGoqUIN(l.cfgUIN)
	if pid != 0 {
		l.svc.SetGoqTargetPID(pid)
	}
	svc := l.svc
	loginMode, autoLogin := l.loginMode, l.autoLogin
	loginUIN := l.cfgUIN
	l.mu.Unlock()
	if loginMode != "" || autoLogin != nil {
		go l.controlLogin(ctx, svc, loginMode, autoLogin, loginUIN, pid)
	}

	// Give the reader a uid-to-number lookup so a private event carries a real
	// user_id instead of zero. Failures are remembered: a uid the account cannot
	// map must not be retried on every event.
	uinCache := make(map[string]int64)
	r.OnSelfIdentity(l.cfgUIN, l.cfgNick)
	r.OnRaw(func(line string) {
		if l.log != nil {
			l.log.Debugf("raw record: %s", line)
		}
	})
	r.OnResolveUin(func(uid string) int64 {
		if v, ok := uinCache[uid]; ok {
			return v
		}
		l.mu.Lock()
		svc := l.svc
		l.mu.Unlock()
		if svc == nil {
			return 0
		}
		v, err := svc.ResolveUin(uid)
		if err != nil {
			uinCache[uid] = 0
			return 0
		}
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			uinCache[uid] = 0
			return 0
		}
		uinCache[uid] = n
		return n
	})

	l.healthy.Store(true)
	defer func() {
		l.healthy.Store(false)
		l.mu.Lock()
		l.svc = nil
		l.reader = nil
		// The call manager is bound to this svc; a re-attach hands over a fresh
		// service, so drop the stale manager so callManager rebuilds it.
		l.call = nil
		l.mu.Unlock()
	}()

	// Events come from QQ's own listener dispatches, drained over the goq pipe.
	l.mu.Lock()
	l.evCh = make(chan qq.RawEvent, 512)
	ch := l.evCh
	l.mu.Unlock()
	// goq events land on the projection channel, routed by uin to this link.
	qq.StartGoqServer().SetEventHandler(l.cfgUIN, func(ev qq.RawEvent) {
		select {
		case ch <- ev:
		default:
		}
	})
	// A headless client has no window to screenshot, so the login code is served
	// as a picture on loopback. This is the only way to log in on Linux.
	if l.qrPageWanted() {
		if qs, qErr := startQRServe(l); qErr == nil {
			defer func() { _ = qs.Close() }()
			if l.log != nil {
				l.log.Infof("qr: login picture served on %d", QRPort)
			}
		} else if l.log != nil {
			l.log.Warnf("qr: serve failed: %v", qErr)
		}
	}
	// Files reach a consumer only through a URL, so the cache gets a reader.
	if l.cache != nil {
		if ms, mErr := startMediaServer(l.cache); mErr == nil {
			defer func() { _ = ms.Close() }()
			if l.log != nil {
				l.log.Infof("media: cache served on %d", MediaPort)
			}
		} else if l.log != nil {
			l.log.Warnf("media: cache server failed: %v", mErr)
		}
	}
	l.loadGroupNames()
	go func() {
		// Peer names for self-sent private lines come from the friend list: QQ's
		// own-send echo never carries them. Refresh shortly after the bridge is
		// up and then on a slow beat.
		select {
		case <-ctx.Done():
			return
		case <-time.After(15 * time.Second):
		}
		l.refreshFriendNicks(ctx)
		beat := time.NewTicker(5 * time.Minute)
		defer beat.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-beat.C:
				l.refreshFriendNicks(ctx)
			}
		}
	}()
	go l.watchGroups(ctx, emit)
	go l.runNickFill(ctx)
	go l.probeSelfIdentity(ctx)
	go l.bindPendingGoq(ctx)
	go l.pollConvs(ctx)
	go l.watchEvents(ctx)

	if l.onIdentity != nil {
		r.OnIdentity(func(id qqsrc.Identity) {
			l.mu.Lock()
			if id.UIN > 0 {
				l.selfUIN = id.UIN
			}
			if id.Nickname != "" {
				l.nick = id.Nickname
			}
			l.mu.Unlock()
			l.onIdentity(id)
		})
	}
	return r.Run(emit, ctx.Done())
}

func forwardSendResult(card qq.ForwardCard, groupID, peerID int64) model.SendResult {
	session := peerID
	namespace := model.NSPrivateSent
	if groupID > 0 {
		session = groupID
		namespace = model.NSGroup
	}
	return model.SendResult{
		MessageID: model.MessageID(card.Seq, session, namespace), Seq: card.Seq,
		ServerMsgID: card.ServerMsgID, ForwardResid: card.Resid,
	}
}

func (l *qqLink) forwardExisting(ctx context.Context, chat int, peer string, ids []string) (model.SendResult, error) {
	l.mu.Lock()
	svc := l.svc
	selfUIN := l.selfUIN
	l.mu.Unlock()
	if svc == nil {
		return model.SendResult{}, fmt.Errorf("qq link: pipe not attached")
	}
	names := make([]string, len(ids))
	metas := make([]map[string]any, len(ids))
	for i, id := range ids {
		names[i] = id
		metas[i] = map[string]any{"msgId": id}
	}
	dst := qq.Peer{ChatType: chat, PeerUID: peer}
	card, err := svc.ForwardExisting(ctx, dst, dst, ids, names, metas, selfUIN)
	if err != nil {
		return model.SendResult{}, err
	}
	groupID, peerID := int64(0), int64(0)
	if chat == qq.ChatGroup {
		groupID = parseNumericID(peer)
	} else {
		peerID = parseNumericID(peer)
	}
	return forwardSendResult(card, groupID, peerID), nil
}

// Send delivers a message through QQ's message service.
func reqText(els []model.Element) string {
	var b strings.Builder
	for _, el := range els {
		if el.Type == model.ElemText {
			b.WriteString(el.Text)
		}
	}
	return b.String()
}

func (l *qqLink) FetchForward(ctx context.Context, rec model.MessageRecord) ([]map[string]any, error) {
	var payload map[string]any
	if err := json.Unmarshal(rec.Payload, &payload); err != nil {
		return nil, err
	}
	var resid string
	if segs, ok := payload["message"].([]any); ok {
		for _, v := range segs {
			if m, ok := v.(map[string]any); ok && m["type"] == "forward" {
				if d, ok := m["data"].(map[string]any); ok {
					resid, _ = d["id"].(string)
				}
				break
			}
		}
	}
	if resid == "" {
		return nil, fmt.Errorf("forward resid missing")
	}
	l.mu.Lock()
	svc := l.svc
	self := l.selfUIN
	l.mu.Unlock()
	if svc == nil {
		return nil, fmt.Errorf("qq link: pipe not attached")
	}
	peer := ""
	if rec.GroupID > 0 {
		peer = strconv.FormatInt(rec.GroupID, 10)
	} else {
		peer = strconv.FormatInt(rec.PeerID, 10)
	}
	root := rec.ServerMsgID
	if root == "" {
		return nil, fmt.Errorf("forward server message id missing")
	}
	chatType := qq.ChatPrivate
	if rec.GroupID > 0 {
		chatType = qq.ChatGroup
	}
	if chatType == qq.ChatPrivate {
		uid, err := svc.ResolveUID(peer)
		if err != nil {
			return nil, fmt.Errorf("resolve forward conversation: %w", err)
		}
		peer = uid
	}
	peers := []string{peer}
	if chatType == qq.ChatPrivate && self > 0 {
		if uid := svc.SelfUIDCached(self); uid != "" && uid != peer {
			peers = append(peers, uid)
		}
	}
	var rows []map[string]any
	var err error
	for _, candidate := range peers {
		var raw []byte
		raw, err = svc.FetchMultiMsg(ctx, chatType, candidate, root, root)
		if err != nil {
			continue
		}
		err = json.Unmarshal(raw, &rows)
		if err == nil && len(rows) > 0 {
			break
		}
		if err == nil {
			err = fmt.Errorf("QQ returned no merged-forward nodes")
		}
	}
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(rows))
	for _, m := range rows {
		node := map[string]any{"type": "node", "data": map[string]any{"user_id": m["senderUin"], "nickname": m["sendNickName"], "content": forwardNodeContent(m)}}
		out = append(out, node)
	}
	_ = self
	return out, nil
}

func forwardNodeContent(msg map[string]any) []any {
	content := make([]any, 0)
	elems, _ := msg["elements"].([]any)
	for _, raw := range elems {
		elem, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		encoded, err := json.Marshal(elem)
		if err != nil {
			continue
		}
		var native ntElement
		if err := json.Unmarshal(encoded, &native); err != nil {
			continue
		}
		parsed, ok := elementOf(native)
		if !ok {
			continue
		}
		for _, segment := range msgparse.ToSegments([]model.Element{parsed}) {
			content = append(content, segment)
		}
	}
	return content
}

func (l *qqLink) SendForward(ctx context.Context, req model.ForwardRequest) (model.SendResult, error) {
	if len(req.Nodes) == 0 {
		return model.SendResult{}, fmt.Errorf("qq link: empty forward nodes")
	}
	chat, peer := qq.ChatPrivate, strconv.FormatInt(req.PeerID, 10)
	if req.GroupID > 0 {
		chat, peer = qq.ChatGroup, strconv.FormatInt(req.GroupID, 10)
	}
	customCount := 0
	for _, node := range req.Nodes {
		if node.Custom != nil {
			customCount++
		}
	}
	if customCount > 0 {
		if customCount != len(req.Nodes) {
			return model.SendResult{}, fmt.Errorf("qq link: custom and existing-id nodes cannot be mixed yet")
		}
		stagedNodes := make([]qq.CustomForwardNode, 0, len(req.Nodes))
		for _, node := range req.Nodes {
			content := make([]qq.OutElement, 0, len(node.Custom.Content))
			for _, el := range node.Custom.Content {
				if el.Type != model.ElemText && el.Type != model.ElemFace && el.Type != model.ElemImage && el.Type != model.ElemFile && el.Type != model.ElemRecord && el.Type != model.ElemVideo {
					return model.SendResult{}, fmt.Errorf("qq link: unsupported staged forward element %q", el.Type)
				}
				content = append(content, qq.OutElement{
					Type: string(el.Type), Text: el.Text, FaceID: el.FaceID,
					File: el.FileID, URL: el.URL, Name: el.Name, Summary: el.Summary, Thumb: el.Thumb,
				})
			}
			stagedNodes = append(stagedNodes, qq.CustomForwardNode{
				UserID: node.Custom.UserID, Nickname: node.Custom.Nickname,
				Content: content,
			})
		}
		l.mu.Lock()
		svc := l.svc
		selfUIN := l.selfUIN
		l.mu.Unlock()
		if svc == nil {
			return model.SendResult{}, fmt.Errorf("qq link: pipe not attached")
		}
		card, err := svc.SendCustomForwardPreview(ctx, qq.Peer{ChatType: chat, PeerUID: peer}, stagedNodes, selfUIN, forwardPreviewOf(req.Preview))
		if err != nil {
			return model.SendResult{}, err
		}
		return forwardSendResult(card, req.GroupID, req.PeerID), nil
	}
	ids := make([]string, 0, len(req.Nodes))
	var sourceChat int
	var sourcePeer string
	for i, node := range req.Nodes {
		if node.ID == "" {
			return model.SendResult{}, fmt.Errorf("qq link: forward node %d has no message id", i)
		}
		if node.ServerMsgID == "" {
			return model.SendResult{}, fmt.Errorf("qq link: forward node %d server message id is unavailable", i)
		}
		if node.SourceChatType == 0 || node.SourcePeer == "" {
			return model.SendResult{}, fmt.Errorf("qq link: forward node %d source conversation is unavailable", i)
		}
		if sourceChat == 0 {
			sourceChat, sourcePeer = node.SourceChatType, node.SourcePeer
		} else if sourceChat != node.SourceChatType || sourcePeer != node.SourcePeer {
			return model.SendResult{}, fmt.Errorf("qq link: all forward nodes must come from the same conversation")
		}
		ids = append(ids, node.ServerMsgID)
	}
	l.mu.Lock()
	svc := l.svc
	selfUIN := l.selfUIN
	l.mu.Unlock()
	if svc == nil {
		return model.SendResult{}, fmt.Errorf("qq link: pipe not attached")
	}
	if sourceChat == 0 || sourcePeer == "" {
		return model.SendResult{}, fmt.Errorf("qq link: no source conversation for forward nodes")
	}
	if req.SourceGroupID > 0 && (sourceChat != qq.ChatGroup || strconv.FormatInt(req.SourceGroupID, 10) != sourcePeer) {
		return model.SendResult{}, fmt.Errorf("qq link: source group does not match node messages")
	}
	if req.SourcePeerID > 0 && (sourceChat != qq.ChatPrivate || strconv.FormatInt(req.SourcePeerID, 10) != sourcePeer) {
		return model.SendResult{}, fmt.Errorf("qq link: source user does not match node messages")
	}
	names := make([]string, 0, len(req.Nodes))
	metas := make([]map[string]any, 0, len(req.Nodes))
	for _, node := range req.Nodes {
		name := node.SenderShowName
		if name == "" {
			name = node.ID
		}
		names = append(names, name)
		metas = append(metas, node.SourceMeta)
	}
	card, err := svc.ForwardExistingPreview(ctx, qq.Peer{ChatType: chat, PeerUID: peer}, qq.Peer{ChatType: sourceChat, PeerUID: sourcePeer}, ids, names, metas, selfUIN, forwardPreviewOf(req.Preview))
	if err != nil {
		return model.SendResult{}, err
	}
	return forwardSendResult(card, req.GroupID, req.PeerID), nil
}

// forwardPreviewOf carries the action-layer preview override into the qq host.
func forwardPreviewOf(p model.ForwardPreview) qq.ForwardPreview {
	return qq.ForwardPreview{Source: p.Source, Summary: p.Summary, Prompt: p.Prompt, News: p.News}
}

func (l *qqLink) Send(ctx context.Context, req model.SendRequest) (model.SendResult, error) {
	l.mu.Lock()
	svc := l.svc
	l.mu.Unlock()

	if svc == nil {
		return model.SendResult{}, fmt.Errorf("qq link: pipe not attached")
	}
	if l.log != nil {
		l.log.Debugf("send entry group=%d peer=%d", req.GroupID, req.PeerID)
	}

	var forwardIDs []string
	for _, el := range req.Elements {
		if el.Type == model.ElemForward && el.FileID != "" {
			forwardIDs = append(forwardIDs, el.FileID)
		}
	}
	if len(forwardIDs) > 0 {
		if len(forwardIDs) != len(req.Elements) {
			return model.SendResult{}, fmt.Errorf("qq link: forward cannot be mixed with other segments")
		}
		chat, peer := qq.ChatPrivate, strconv.FormatInt(req.PeerID, 10)
		if req.GroupID > 0 {
			chat, peer = qq.ChatGroup, strconv.FormatInt(req.GroupID, 10)
		}
		return l.forwardExisting(ctx, chat, peer, forwardIDs)
	}

	out := make([]qq.OutElement, 0, len(req.Elements))
	for _, el := range req.Elements {
		switch el.Type {
		case model.ElemText:
			out = append(out, qq.OutElement{Type: "text", Text: el.Text})
		case model.ElemAt:
			out = append(out, qq.OutElement{Type: "at", UIN: el.UIN, Name: el.AtName})
		case model.ElemFace:
			out = append(out, qq.OutElement{Type: "face", FaceID: el.FaceID, Text: el.Text})
		case model.ElemReply:
			out = append(out, qq.OutElement{Type: "reply", ReplySeq: el.ReplySeq})
		case model.ElemImage:
			out = append(out, qq.OutElement{Type: "image",
				File: el.FileID, URL: el.URL, Summary: el.Summary, SubType: el.SubType, MD5: el.MD5})
		case model.ElemMface:
			out = append(out, qq.OutElement{Type: "mface", EmojiID: el.EmojiID, Summary: el.Summary, File: el.FileID})
		case model.ElemRecord:
			out = append(out, qq.OutElement{Type: "record",
				File: el.FileID, URL: el.URL})
		case model.ElemVideo:
			out = append(out, qq.OutElement{Type: "video",
				File: el.FileID, URL: el.URL, Thumb: el.Thumb})
		case model.ElemFile:
			out = append(out, qq.OutElement{Type: "file",
				File: el.FileID, URL: el.URL, Name: el.Name})
		default:
			return model.SendResult{}, fmt.Errorf("qq link: segment %q is not supported yet", el.Type)
		}
	}
	replyOf := func(seq int64) (qq.ReplyRef, bool) {
		l.mu.Lock()
		defer l.mu.Unlock()
		r, ok := l.msgRefs[seq]
		return qq.ReplyRef{MsgID: r.MsgID, SenderUin: r.SenderUin, SenderUID: r.SenderUID,
			Text: r.Text, Time: r.Time}, ok
	}
	// The uid conversion is applied inside the service; the manager only picks the
	// conversation.
	var chat int
	var peer string
	switch {
	case req.GroupID > 0:
		chat = qq.ChatGroup
		peer = strconv.FormatInt(req.GroupID, 10)
	case req.PeerID > 0:
		chat = qq.ChatPrivate
		peer = strconv.FormatInt(req.PeerID, 10)
	default:
		return model.SendResult{}, fmt.Errorf("qq link: no target")
	}
	elems, err := svc.BuildElements(out, replyOf)
	if err != nil {
		return model.SendResult{}, err
	}

	// The event for this message is produced by the capture stream, not here: the
	// message returns through QQ's own notification path prefixed with this
	// account's display name, exactly like one sent from the phone or the desktop
	// UI. One source of truth keeps the three cases consistent.
	// The action context bounds the send: a hung sendMsg must surface as an
	// error before the bot drops the connection.
	sent, err := svc.SendElements(ctx, chat, peer, elems)
	if err != nil {
		return model.SendResult{}, err
	}
	// The event is not synthesised here: the listener does report this account's
	// own sends, and its record carries the server message id, which the runtime
	// needs for recall. Synthesising on top of it produced three events per send.
	//
	// The pairing key must be what the echo carries in peerUid. For a group that
	// is the group number itself (sent.PeerUID is empty there); for a private chat
	// it is the resolved uid. Passing the wrong half made the echo never match the
	// pending send, so a recall of a just-sent group message failed with "no
	// server id known".
	pairUID := sent.PeerUID
	if chat == qq.ChatGroup {
		pairUID = peer
	}
	pending := pendingSend{seq: sent.MessageID, chat: chat, peerUID: pairUID, text: reqText(req.Elements)}
	// If the echo already arrived, adopt its server id now instead of waiting for
	// a second pairing that will never come.
	l.mu.Lock()
	key := convKey{group: chat, peer: pairUID}
	if sent.ServerMsgID != "" {
		l.rememberSentRef(pending.seq, sentRef{MsgID: sent.ServerMsgID, PeerUID: pairUID, Chat: chat, Text: pending.text})
		early := l.earlyEcho[key]
		for i := len(early) - 1; i >= 0; i-- {
			if early[i].MsgID == sent.ServerMsgID {
				early = append(early[:i], early[i+1:]...)
			}
		}
		l.earlyEcho[key] = early
		l.mu.Unlock()
		return model.SendResult{MessageID: model.NextMessageID(), Seq: pending.seq}, nil
	}
	if early := l.earlyEcho[key]; len(early) > 0 {
		match := -1
		for i, ref := range early {
			if ref.Text != pending.text {
				continue
			}
			if match != -1 {
				match = -2
				break
			}
			match = i
		}
		if match >= 0 {
			l.rememberSentRef(pending.seq, early[match])
			l.earlyEcho[key] = append(early[:match], early[match+1:]...)
			l.mu.Unlock()
			return model.SendResult{MessageID: model.NextMessageID(), Seq: pending.seq}, nil
		}
	}
	l.mu.Unlock()
	l.claimSent(pending)
	return model.SendResult{
		MessageID: model.NextMessageID(),
		Seq:       sent.MessageID,
	}, nil
}

// Delete withdraws a message.
//
// The request names the seq this runtime handed out; the service needs the id
// the server assigned and the conversation uid, both learned from the listener
// when the message came back to us.
func (l *qqLink) Delete(ctx context.Context, req model.DeleteRequest) error {
	lookup := func() (sentRef, bool, *qq.Service) {
		l.mu.Lock()
		defer l.mu.Unlock()
		if ref, ok := l.sentRefs[req.Seq]; ok {
			return ref, true, l.svc
		}
		// Not one of ours: fall back to the index built from the event stream,
		// which covers every message this session has seen.
		if mr, ok2 := l.msgRefs[req.Seq]; ok2 && mr.MsgID != "" {
			return sentRef{MsgID: mr.MsgID, PeerUID: mr.PeerUID, Chat: mr.Chat, Text: mr.Text}, true, l.svc
		}
		return sentRef{}, false, l.svc
	}
	ref, ok, svc := lookup()
	if !ok {
		// The onAddSendMsg echo that carries the server id arrives ~0.1-
		// 0.7s after a send reply. A recall issued immediately after send must
		// wait briefly for rememberSent to fill sentRefs instead of failing.
		deadline := time.Now().Add(2 * time.Second)
		if d, has := ctx.Deadline(); has && d.Before(deadline) {
			deadline = d
		}
		for time.Now().Before(deadline) {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(80 * time.Millisecond):
			}
			ref, ok, svc = lookup()
			if ok {
				break
			}
		}
	}
	if svc == nil {
		return fmt.Errorf("qq link: pipe not attached")
	}
	if !ok {
		return fmt.Errorf("qq link: no server id known for seq %d", req.Seq)
	}
	peer := qq.Peer{ChatType: ref.Chat, PeerUID: ref.PeerUID}
	return svc.RecallMsg(peer, ref.MsgID)
}

// CallStart places one outbound voice call through the QQ bridge.
func (l *qqLink) CallStart(ctx context.Context, userID int64, opts model.CallOptions) (model.CallState, error) {
	mgr, err := l.callManager()
	if err != nil {
		return model.CallState{}, err
	}
	return mgr.Start(ctx, userID, opts)
}

// CallHangup ends one call. It is idempotent: a finished call keeps its state.
func (l *qqLink) CallHangup(ctx context.Context, callID string) (model.CallState, error) {
	mgr, err := l.callManager()
	if err != nil {
		return model.CallState{}, err
	}
	return mgr.Hangup(ctx, callID)
}

// CallState reads one call without changing it.
func (l *qqLink) CallState(ctx context.Context, callID string) (model.CallState, error) {
	mgr, err := l.callManager()
	if err != nil {
		return model.CallState{}, err
	}
	return mgr.State(ctx, callID)
}

// setCallEmitter installs the event sink used by every call transition.
func (l *qqLink) setCallEmitter(fn func(model.CallState)) {
	l.mu.Lock()
	l.callEmit = fn
	mgr := l.call
	l.mu.Unlock()
	if mgr != nil {
		mgr.SetEmitter(fn)
	}
}

// callManager returns the call manager bound to the currently attached bridge,
// creating it on first use and rebinding it when a new pipe attaches.
func (l *qqLink) callManager() (*qq.CallManager, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.svc == nil {
		return nil, fmt.Errorf("qq link: pipe not attached")
	}
	if l.call == nil {
		l.call = qq.NewCallManager(l.svc)
	}
	// Re-apply on every access: a manager created before the emitter was
	// installed (or after a pipe re-attach reset it) must still forward every
	// transition. The no-op stays until the sink is wired, so fire() emits.
	if l.callEmit != nil {
		l.call.SetEmitter(l.callEmit)
	}
	return l.call, nil
}

// Poke nudges somebody through QQ's message service.
//
// A group nudge is addressed by the group number and names the member; a private
// one uses the person for both, which is why TargetID defaults are resolved by
// the action layer rather than here.
func (l *qqLink) Poke(ctx context.Context, req model.PokeRequest) error {
	l.mu.Lock()
	svc := l.svc
	l.mu.Unlock()
	if svc == nil {
		return fmt.Errorf("qq link: pipe not attached")
	}
	if req.GroupID > 0 {
		target := req.TargetID
		if target == 0 {
			target = req.PeerID
		}
		return svc.SendPoke(ctx, qq.ChatGroup, strconv.FormatInt(req.GroupID, 10),
			strconv.FormatInt(target, 10))
	}
	if req.PeerID <= 0 {
		return fmt.Errorf("qq link: poke needs a target")
	}
	target := req.TargetID
	if target == 0 {
		target = req.PeerID
	}
	return svc.SendPoke(ctx, qq.ChatPrivate, strconv.FormatInt(req.PeerID, 10),
		strconv.FormatInt(target, 10))
}

// Like thumbs up one profile.
func (l *qqLink) Like(ctx context.Context, req model.LikeRequest) (model.LikeResult, error) {
	l.mu.Lock()
	svc := l.svc
	l.mu.Unlock()
	if svc == nil {
		return model.LikeResult{}, fmt.Errorf("qq link: pipe not attached")
	}
	if req.PeerID <= 0 {
		return model.LikeResult{}, fmt.Errorf("qq link: like needs a target")
	}
	succ, err := svc.SendLike(ctx, strconv.FormatInt(req.PeerID, 10), req.Times)
	if err != nil {
		return model.LikeResult{}, err
	}
	return model.LikeResult{Succ: succ}, nil
}

// ReplyTarget maps a runtime message id onto the seq a reply element needs.
//
// The id the caller holds was derived from the synthesised seq the send path
// returned. The listener echo carries the real seq for the same conversation,
// which is what QQ needs; pending order identifies which send it belongs to.
func (l *qqLink) ReplyTarget(messageID int32) (int64, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for seq := range l.sentRefs {
		if int32(seq>>20) == messageID {
			return seq, true
		}
	}
	return 0, false
}

// ReplyTargetBySeq returns the newest real seq recorded for a conversation,
// used when the caller only knows the synthesised send id.
func (l *qqLink) ReplyTargetBySeq(chat int, peerUID string) (int64, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var best int64
	for seq, ref := range l.sentRefs {
		if ref.Chat == chat && ref.PeerUID == peerUID && seq > best {
			best = seq
		}
	}
	return best, best != 0
}

// Friends returns the friend list.
func (l *qqLink) Friends(ctx context.Context) ([]model.Friend, error) {
	return l.FriendsWithOptions(ctx, false, false)
}

// FriendsWithOptions returns friends with the list flags applied.
func (l *qqLink) FriendsWithOptions(ctx context.Context, withProfile, noCache bool) ([]model.Friend, error) {
	l.mu.Lock()
	svc := l.svc
	l.mu.Unlock()
	if svc == nil {
		return nil, fmt.Errorf("qq link: pipe not attached")
	}
	list, err := svc.FriendsOptions(ctx, withProfile, noCache)
	if err != nil {
		return nil, err
	}
	out := make([]model.Friend, 0, len(list))
	for _, f := range list {
		out = append(out, model.Friend{
			UIN: f.UIN, Nickname: f.Nickname, Remark: f.Remark,
			CategoryID: f.CategoryID, CategoryName: f.CategoryName,
			LongNick: f.LongNick, Sex: f.Sex, Age: f.Age, Level: f.Level,
			BirthdayYear: f.BirthdayYear, BirthdayMonth: f.BirthdayMonth, BirthdayDay: f.BirthdayDay,
			Country: f.Country, Province: f.Province, City: f.City,
			IsQQVip: f.IsQQVip, IsVip: f.IsVip, IsYearsVip: f.IsYearsVip, VipLevel: f.VipLevel,
			PrivilegeIcons: f.PrivilegeIcons, Qid: f.Qid, LoginDays: f.LoginDays,
		})
	}
	return out, nil
}

// refreshFriendNicks pulls the friend list once and caches uin -> nick, so a
// self-sent private line can name its peer even when QQ's echo omits it.
func (l *qqLink) refreshFriendNicks(ctx context.Context) {
	list, err := l.Friends(ctx)
	if err != nil {
		return
	}
	for _, f := range list {
		if f.UIN > 0 && f.Nickname != "" {
			l.learnFriendNick(strconv.FormatInt(f.UIN, 10), f.Nickname)
		}
	}
}

// msgRefBySeq returns the stored author info of a message by its server seq.
func (l *qqLink) msgRefBySeq(seq int64) (msgRef, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	r, ok := l.msgRefs[seq]
	return r, ok
}

func (l *qqLink) msgRefByServerID(id string) (msgRef, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	seq, ok := l.msgRefsByID[id]
	if !ok {
		return msgRef{}, false
	}
	r, ok := l.msgRefs[seq]
	return r, ok
}

// learnFriendNick caches a peer title seen on a private record.
func (l *qqLink) learnFriendNick(uid string, name string) {
	if uid == "" || name == "" {
		return
	}
	if old, ok := l.friendNicks.Load(uid); ok && old.(string) == name {
		return
	}
	l.friendNicks.Store(uid, name)
}

// friendNick returns the cached title, or empty when unknown.
func (l *qqLink) friendNick(uid string) string {
	if v, ok := l.friendNicks.Load(uid); ok {
		return v.(string)
	}
	return ""
}

// chatTypeOf maps an event onto QQ's chat type code for polling.
func chatTypeOf(ev model.Event) int {
	if ev.GroupID > 0 {
		return qq.ChatGroup
	}
	return qq.ChatPrivate
}

// peerUIDOf returns the uid anchor of the conversation: groups use the code as
// their uid slot, private chats need the uid cache.
func peerUIDOf(ev model.Event) string {
	if ev.GroupID > 0 {
		return strconv.FormatInt(ev.GroupID, 10)
	}
	return ""
}

// learnGroupName caches a group title seen on any record and persists it, so a
// restarted runtime still names groups on the very first member or gray event.
func (l *qqLink) learnGroupName(code int64, name string) {
	if code <= 0 || name == "" || name == "?" {
		return
	}
	if old, ok := l.groupNames.Load(code); ok && old.(string) == name {
		return
	}
	l.groupNames.Store(code, name)
	l.saveGroupNames()
}

// loadGroupNames reads the persisted code/title pairs at startup.
func (l *qqLink) loadGroupNames() {
	_ = qq.EnsurePaths()
	if qq.GroupNamesPath == "" {
		return
	}
	b, err := os.ReadFile(qq.GroupNamesPath)
	if err != nil {
		return
	}
	var m map[string]string
	if json.Unmarshal(b, &m) != nil {
		return
	}
	for k, v := range m {
		if code, err := strconv.ParseInt(k, 10, 64); err == nil {
			l.groupNames.Store(code, v)
		}
	}
}

// saveGroupNames writes the cache with a debounce guard.
func (l *qqLink) saveGroupNames() {
	if qq.GroupNamesPath == "" {
		return
	}
	m := map[string]string{}
	l.groupNames.Range(func(k, v any) bool {
		m[strconv.FormatInt(k.(int64), 10)] = v.(string)
		return true
	})
	b, err := json.Marshal(m)
	if err != nil {
		return
	}
	tmp := qq.GroupNamesPath + ".tmp"
	if os.WriteFile(tmp, b, 0o644) == nil {
		_ = os.Rename(tmp, qq.GroupNamesPath)
	}
}

// groupName returns the cached title, or empty when unknown.
func (l *qqLink) groupName(code int64) string {
	if v, ok := l.groupNames.Load(code); ok {
		return v.(string)
	}
	return ""
}

// Groups returns the group list.
func (l *qqLink) Groups(ctx context.Context, force bool) ([]model.Group, error) {
	l.mu.Lock()
	svc := l.svc
	l.mu.Unlock()
	if svc == nil {
		return nil, fmt.Errorf("qq link: pipe not attached")
	}
	list, err := svc.Groups(ctx, force)
	if err != nil {
		return nil, err
	}
	out := make([]model.Group, 0, len(list))
	for _, g := range list {
		out = append(out, model.Group{
			Code:             g.Code,
			Name:             g.Name,
			MemberCount:      g.MemberCount,
			MaxMemberCount:   g.MaxMemberCount,
			Remark:           g.Remark,
			CreateTime:       g.CreateTime,
			GroupLevel:       g.GroupLevel,
			GroupMemo:        g.GroupMemo,
			GroupDescription: g.GroupDescription,
			GroupAllShut:     g.GroupAllShut,
		})
	}
	return out, nil
}

// GroupMembers returns every member of a group.
func (l *qqLink) GroupMembers(ctx context.Context, groupID int64, force bool) ([]model.GroupMember, error) {
	l.mu.Lock()
	svc := l.svc
	l.mu.Unlock()
	if svc == nil {
		return nil, fmt.Errorf("qq link: pipe not attached")
	}
	list, err := svc.GroupMembers(ctx, groupID, force)
	if err != nil {
		return nil, err
	}
	out := make([]model.GroupMember, 0, len(list))
	for _, m := range list {
		out = append(out, l.toMember(svc, m))
	}
	return out, nil
}

// GroupMember returns one member.
func (l *qqLink) GroupMember(ctx context.Context, groupID, userID int64, force bool) (model.GroupMember, error) {
	l.mu.Lock()
	svc := l.svc
	l.mu.Unlock()
	if svc == nil {
		return model.GroupMember{}, fmt.Errorf("qq link: pipe not attached")
	}
	m, err := svc.MemberOf(ctx, groupID, userID, force)
	if err != nil {
		return model.GroupMember{}, err
	}
	return l.toMember(svc, m), nil
}

// toMember projects QQ's member record into the runtime shape.
func (l *qqLink) toMember(svc *qq.Service, m qq.GroupMember) model.GroupMember {
	uin := parseNumericID(m.Uin)
	if uin == 0 && m.UID != "" {
		if v, err := svc.ResolveUin(m.UID); err == nil {
			uin = parseNumericID(v)
		}
	}
	out := model.GroupMember{
		UIN:             uin,
		Nickname:        m.Nick,
		Card:            m.CardName,
		Sex:             sexName(m.Sex),
		Age:             m.Age,
		Area:            joinArea(m.Country, m.Province, m.City),
		JoinTime:        m.JoinTime,
		LastSentTime:    m.LastTime,
		Level:           strconv.FormatInt(int64(m.Level), 10),
		Role:            roleName(m.Role),
		Unfriendly:      m.Unfriendly,
		Title:           m.Title,
		TitleExpire:     m.TitleExp,
		CardChangeable:  m.Role == 3 || m.Role == 4,
		IsRobot:         m.IsRobot,
		ShutUpTimestamp: m.ShutUp,
		QQLevel:         m.QQLevel,
		Qage:            m.Qage,
	}
	return out
}

// sexName maps QQ's numeric sex code onto OneBot's words.
func sexName(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "male", "1":
		return "male"
	case "female", "2":
		return "female"
	}
	return "unknown"
}

// StrangerInfo reads one stranger's profile so get_stranger_info can report a
// real sex instead of a fixed "unknown". A source without the capability never
// reaches this method, and a failed fetch falls back to the empty record.
func (l *qqLink) StrangerInfo(ctx context.Context, uin int64) (model.StrangerInfo, error) {
	svc, err := l.groupSvc()
	if err != nil {
		return model.StrangerInfo{}, err
	}
	p, err := svc.StrangerProfile(ctx, uin)
	if err != nil {
		return model.StrangerInfo{}, err
	}
	uid := p.UID
	return model.StrangerInfo{
		Nickname:     p.Nick,
		Sex:          sexName(strconv.FormatInt(int64(p.Sex), 10)),
		Age:          p.Age,
		UID:          uid,
		Qid:          p.Qid,
		Remark:       p.Remark,
		LongNick:     p.LongNick,
		Level:        p.QQLevel,
		QQLevel:      p.QQLevel,
		RegTime:      p.RegTime,
		BirthdayYear: p.BirthdayYear, BirthdayMonth: p.BirthdayMonth, BirthdayDay: p.BirthdayDay,
		Country: p.Country, Province: p.Province, City: p.City,
		IsQQVip: p.IsQQVip, IsVip: p.IsVip, IsYearsVip: p.IsYearsVip, VipLevel: p.VipLevel,
	}, nil
}

// GroupHonor reads a group's honor leaderboards so get_group_honor_info can
// answer with real entries instead of empty lists.
func (l *qqLink) GroupHonor(ctx context.Context, groupID int64, honorType string) (model.GroupHonorInfo, error) {
	svc, err := l.groupSvc()
	if err != nil {
		return model.GroupHonorInfo{}, err
	}
	return svc.GroupHonor(ctx, groupID, honorType, l.selfUIN)
}

// GroupInfo returns one group's profile including the full native detail.
func (l *qqLink) GroupInfo(ctx context.Context, groupID int64, force bool) (model.GroupInfo, error) {
	svc, err := l.groupSvc()
	if err != nil {
		return model.GroupInfo{}, err
	}
	detail, err := svc.GroupDetail(ctx, groupID)
	if err != nil {
		return model.GroupInfo{}, err
	}
	return groupInfoFrom(detail), nil
}

// GroupAtAllRemain returns one group's @all budget.
func (l *qqLink) GroupAtAllRemain(ctx context.Context, groupID int64) (model.GroupAtAllRemain, error) {
	svc, err := l.groupSvc()
	if err != nil {
		return model.GroupAtAllRemain{}, err
	}
	r, err := svc.GroupAtAllRemain(ctx, groupID)
	if err != nil {
		return model.GroupAtAllRemain{}, err
	}
	return model.GroupAtAllRemain{CanAtAll: r.CanAtAll, RemainGroup: r.RemainGroup, RemainUin: r.RemainUin}, nil
}

// groupInfoFrom projects the native detail map into the runtime shape. Numbers
// arrive as float64 and ids as strings, so each field is read defensively.
func groupInfoFrom(detail map[string]any) model.GroupInfo {
	g := model.GroupInfo{Detail: detail}
	g.GroupID = detailInt(detail, "groupCode")
	g.GroupName = detailStr(detail, "groupName")
	g.GroupRemark = detailStr(detail, "remarkName")
	g.MemberCount = detailInt(detail, "memberNum")
	g.MaxMemberCount = detailInt(detail, "maxMemberNum")
	g.OwnerID = detailInt(detail, "ownerUin")
	g.CreateTime = detailInt(detail, "groupCreateTime")
	g.GroupLevel = detailInt(detail, "groupGrade")
	g.GroupMemo = detailStr(detail, "groupMemo")
	g.GroupDescription = detailStr(detail, "richFingerMemo")
	g.ShutUpAllTimestamp = detailInt(detail, "shutUpAllTimestamp")
	g.ActiveMemberCount = detailInt(detail, "activeMemberNum")
	g.IsFreeze = detailInt(detail, "isGroupFreeze") != 0
	g.IsTop = detailBool(detail, "isTop")
	return g
}

func detailInt(m map[string]any, key string) int64 {
	switch v := m[key].(type) {
	case float64:
		return int64(v)
	case string:
		return parseNumericID(strings.TrimSpace(v))
	}
	return 0
}

func detailStr(m map[string]any, key string) string {
	if s, ok := m[key].(string); ok {
		return s
	}
	return ""
}

func detailBool(m map[string]any, key string) bool {
	if b, ok := m[key].(bool); ok {
		return b
	}
	return detailInt(m, key) != 0
}

// roleName maps QQ's role code: 4 is owner, 3 admin, everything else member.
func roleName(code int32) string {
	switch code {
	case 4:
		return "owner"
	case 3:
		return "admin"
	}
	return "member"
}

// joinArea merges the country/province/city components into OneBot's area field.
func joinArea(parts ...string) string {
	var keep []string
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			keep = append(keep, s)
		}
	}
	return strings.Join(keep, " ")
}

// peerKey names a conversation the way the poller does.
func peerKey(groupID, peerID int64) string {
	if groupID > 0 {
		return "2:" + strconv.FormatInt(groupID, 10)
	}
	return "1:" + strconv.FormatInt(peerID, 10)
}

// SetQRPage decides whether this run serves the loopback login page.
func (l *qqLink) SetQRPage(on bool) { l.qrPage.Store(on) }

// qrPageWanted reports the operator's choice for this run.
func (l *qqLink) qrPageWanted() bool { return l.qrPage.Load() }

// SetAttachedPID records the process this bridge lives in. A platform whose
// transport cannot be probed for a pid learns it from the hello frame instead.
func (l *qqLink) SetAttachedPID(pid uint32) {
	if l.log != nil {
		l.log.Infof("attached pid=%d from hello frame", pid)
	}
	l.mu.Lock()
	l.attachedPID = pid
	l.mu.Unlock()
}

// Healthy reports whether the pipe is attached.
func (l *qqLink) Healthy() bool { return l.healthy.Load() }

// HookedPID reports the process this bridge is attached to, or 0 when detached.
func (l *qqLink) HookedPID() uint32 {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.healthy.Load() {
		return 0
	}
	return l.attachedPID
}

// Describe names the transport.
func (l *qqLink) Describe() string {
	if v, ok := l.desc.Load().(string); ok {
		return v
	}
	return "hook pipe"
}

// pipeConnAdapter widens session.Conn to qqsrc.PipeConn.
type pipeConnAdapter struct {
	session.Conn
}

func (a pipeConnAdapter) ReadFrame() ([]byte, error) { return a.Conn.ReadFrame() }
func (a pipeConnAdapter) WriteFrame(b []byte) error  { return a.Conn.WriteFrame(b) }
func (a pipeConnAdapter) Close() error               { return a.Conn.Close() }

// indexSent is gone: the listener reports this account's own messages, so the
// server id is learned from the event instead of a poll that guessed by text.

func (l *qqLink) HandleFriendRequest(ctx context.Context, flag string, approve bool, remark string) error {
	svc, err := l.groupSvc()
	if err != nil {
		return err
	}
	return svc.HandleFriendRequest(ctx, flag, approve, remark)
}

func (l *qqLink) DeleteFriend(ctx context.Context, userID int64, uid string) error {
	return l.DeleteFriendBlock(ctx, userID, uid, false)
}

// DeleteFriendBlock removes a friend and optionally blocks them.
func (l *qqLink) DeleteFriendBlock(ctx context.Context, userID int64, uid string, block bool) error {
	svc, err := l.groupSvc()
	if err != nil {
		return err
	}
	return svc.DeleteFriendBlock(ctx, userID, uid, block)
}

func (l *qqLink) SetFriendRemark(ctx context.Context, userID int64, remark string) error {
	svc, err := l.groupSvc()
	if err != nil {
		return err
	}
	return svc.SetFriendRemark(ctx, userID, remark)
}

func (l *qqLink) FriendsWithCategory(ctx context.Context) ([]map[string]any, error) {
	return l.FriendsWithCategoryProfile(ctx, false)
}

// FriendsWithCategoryProfile is the profile-aware variant.
func (l *qqLink) FriendsWithCategoryProfile(ctx context.Context, withProfile bool) ([]map[string]any, error) {
	svc, err := l.groupSvc()
	if err != nil {
		return nil, err
	}
	return svc.FriendsWithCategoryProfile(ctx, withProfile)
}

func (l *qqLink) UploadGroupFile(ctx context.Context, groupID int64, file, name, folder string, uploadFile bool) (string, error) {
	svc, err := l.groupSvc()
	if err != nil {
		return "", err
	}
	return svc.UploadGroupFile(ctx, groupID, file, name, folder, uploadFile)
}

func (l *qqLink) UploadPrivateFile(ctx context.Context, userID int64, file, name string, uploadFile bool) (string, error) {
	svc, err := l.groupSvc()
	if err != nil {
		return "", err
	}
	return svc.UploadPrivateFile(ctx, userID, file, name, uploadFile)
}

func (l *qqLink) GroupRootFiles(ctx context.Context, groupID int64) (model.GroupFileListing, error) {
	svc, err := l.groupSvc()
	if err != nil {
		return model.GroupFileListing{}, err
	}
	return svc.GroupRootFiles(ctx, groupID)
}

func (l *qqLink) GroupFilesByFolder(ctx context.Context, groupID int64, folderID string) (model.GroupFileListing, error) {
	svc, err := l.groupSvc()
	if err != nil {
		return model.GroupFileListing{}, err
	}
	return svc.GroupFilesByFolder(ctx, groupID, folderID)
}

func (l *qqLink) GroupFileURL(ctx context.Context, groupID int64, fileID string) (string, error) {
	svc, err := l.groupSvc()
	if err != nil {
		return "", err
	}
	return svc.GroupFileURL(ctx, groupID, fileID)
}

func (l *qqLink) GroupFileURLBus(ctx context.Context, groupID int64, fileID string, busID int32) (string, error) {
	svc, err := l.groupSvc()
	if err != nil {
		return "", err
	}
	return svc.GroupFileURLBus(ctx, groupID, fileID, busID)
}

func (l *qqLink) PrivateFileURL(ctx context.Context, userID int64, fileID, fileHash string) (string, error) {
	svc, err := l.groupSvc()
	if err != nil {
		return "", err
	}
	return svc.PrivateFileURL(ctx, l.selfUIN, userID, fileID, fileHash)
}

func (l *qqLink) CreateGroupFolder(ctx context.Context, groupID int64, name, parentID string) (model.GroupFolderInfo, error) {
	svc, err := l.groupSvc()
	if err != nil {
		return model.GroupFolderInfo{}, err
	}
	return svc.CreateGroupFolder(ctx, groupID, name, parentID)
}

func (l *qqLink) MoveGroupFile(ctx context.Context, groupID int64, fileID, parentDirectory, targetDirectory string) error {
	svc, err := l.groupSvc()
	if err != nil {
		return err
	}
	return svc.MoveGroupFile(ctx, groupID, fileID, parentDirectory, targetDirectory)
}

func (l *qqLink) GroupSystemMsg(ctx context.Context, status string, count int32, groupID int64, onlyPending bool) (map[string]any, error) {
	svc, err := l.groupSvc()
	if err != nil {
		return nil, err
	}
	return svc.GroupSystemMsg(ctx, status, count, groupID, onlyPending)
}

func (l *qqLink) DoubtFriendsAddRequest(ctx context.Context, count int32) ([]map[string]any, error) {
	svc, err := l.groupSvc()
	if err != nil {
		return nil, err
	}
	return svc.DoubtFriendsAddRequest(ctx, count)
}

func (l *qqLink) SetDoubtFriendsAddRequest(ctx context.Context, flag string, approve bool, remark string) error {
	svc, err := l.groupSvc()
	if err != nil {
		return err
	}
	return svc.SetDoubtFriendsAddRequest(ctx, flag, approve, remark)
}

func (l *qqLink) OnlineClients(ctx context.Context) ([]map[string]any, error) {
	svc, err := l.groupSvc()
	if err != nil {
		return nil, err
	}
	return svc.OnlineClients(ctx)
}

// OnlineClientsNoCache forwards the cache-bypass flag to the QQ service.
func (l *qqLink) OnlineClientsNoCache(ctx context.Context, noCache bool) ([]map[string]any, error) {
	svc, err := l.groupSvc()
	if err != nil {
		return nil, err
	}
	return svc.OnlineClientsNoCache(ctx, noCache)
}

func (l *qqLink) SetOnlineStatus(ctx context.Context, status, extStatus, batteryStatus int) error {
	svc, err := l.groupSvc()
	if err != nil {
		return err
	}
	return svc.SetOnlineStatus(ctx, status, extStatus, batteryStatus)
}

func (l *qqLink) SetInputStatus(ctx context.Context, chatType int, toUID int64, eventType int) error {
	svc, err := l.groupSvc()
	if err != nil {
		return err
	}
	return svc.SetInputStatus(ctx, chatType, toUID, eventType)
}

func (l *qqLink) SetSelfLongNick(ctx context.Context, longNick string) error {
	svc, err := l.groupSvc()
	if err != nil {
		return err
	}
	return svc.SetSelfLongNick(ctx, longNick)
}

func (l *qqLink) SetQQProfile(ctx context.Context, nickname, personalNote string, sex int, birthday string) error {
	svc, err := l.groupSvc()
	if err != nil {
		return err
	}
	return svc.SetQQProfile(ctx, nickname, personalNote, sex, birthday)
}

func (l *qqLink) GroupShutList(ctx context.Context, groupID int64) ([]map[string]any, error) {
	svc, err := l.groupSvc()
	if err != nil {
		return nil, err
	}
	return svc.GroupShutList(ctx, groupID)
}

func (l *qqLink) GroupNotice(ctx context.Context, groupID int64, count int32) ([]map[string]any, error) {
	svc, err := l.groupSvc()
	if err != nil {
		return nil, err
	}
	return svc.GroupNotice(ctx, groupID, count)
}

func (l *qqLink) SendGroupNotice(ctx context.Context, groupID int64, opt model.GroupNoticeOptions) (string, error) {
	svc, err := l.groupSvc()
	if err != nil {
		return "", err
	}
	return svc.SendGroupNotice(ctx, groupID, opt)
}

func (l *qqLink) PttText(ctx context.Context, messageID int64) (string, error) {
	svc, err := l.groupSvc()
	if err != nil {
		return "", err
	}
	l.mu.Lock()
	ref, ok := l.msgRefsByRuntime[int32(messageID)]
	l.mu.Unlock()
	if !ok {
		return "", fmt.Errorf("ptt text: message not found: %d", messageID)
	}
	if ref.Ptt.MD5 == "" {
		return "", fmt.Errorf("ptt text: message %d has no voice metadata", messageID)
	}
	peerUin := int64(0)
	if ref.Chat == qq.ChatGroup {
		if u, rerr := svc.ResolveUin(ref.PeerUID); rerr == nil {
			peerUin = parseNumericID(u)
		}
	} else {
		peerUin = l.selfUIN
	}
	in := qq.PttTransInput{
		IsGroup:   ref.Chat == qq.ChatGroup,
		MsgID:     ref.MsgID,
		SenderUin: parseNumericID(ref.SenderUin),
		PeerUin:   peerUin,
		MD5Hex:    ref.Ptt.MD5,
		Duration:  ref.Ptt.Duration,
		Size:      ref.Ptt.Size,
		Format:    ref.Ptt.Format,
		UUID:      ref.Ptt.UUID,
		FileID:    ref.Ptt.FileID,
	}
	return svc.PttTrans(ctx, in)
}

// bindPendingGoq binds a pending goq connection to this already-known instance
// and account, covering hellos that arrived before the instance was injected.
func (l *qqLink) bindPendingGoq(ctx context.Context) {
	tick := time.NewTicker(150 * time.Millisecond)
	defer tick.Stop()
	for {
		pid := l.HookedPID()
		l.mu.Lock()
		uin := l.cfgUIN
		l.mu.Unlock()
		if pid != 0 && uin > 0 {
			hub := qq.StartGoqServer()
			if hub.BoundInstance(uin) != "" {
				return
			}
			if _, err := hub.BindByPID(pid, uin); err == nil {
				return
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
