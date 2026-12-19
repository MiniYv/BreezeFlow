package manager

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"obrt/internal/bridge/qqsrc"
	"obrt/internal/host/qq"
	"obrt/internal/model"
	"obrt/internal/msf/driver"
	"obrt/internal/msf/fsm"
	"obrt/internal/obs"
	"obrt/internal/onebot"
)

const msfReplyIndexCap = 8192

type msfSentSeqKey struct {
	isGroup   bool
	sessionID int64
	seq       int64
}

var _ onebot.Host = (*msfLink)(nil)

// msfLink adapts *driver.Driver into BreezeFlow's onebot.Host contract and
// optional capabilities (Credentials, CleanCache, MediaInfo) while managing
// lifecycle hooks for source.kind == "msf" instances.
type msfLink struct {
	dataDir string
	log     *obs.Logger
	cache   *mediaCache

	mu         sync.RWMutex
	src        SourceConfig
	dirty      bool
	drv        *driver.Driver
	onEvent    func(model.Event)
	onState    func(online bool, uin int64, nick string)
	onIdentity func(qqsrc.Identity)
	replyIndex map[int32]int64
	sentBySeq  map[msfSentSeqKey]int32
}

func newMSFLink(src SourceConfig, log *obs.Logger, dataDir string) *msfLink {
	l := &msfLink{
		src:        cloneSourceConfig(src),
		dataDir:    dataDir,
		log:        log,
		cache:      newMediaCache(dataDir),
		replyIndex: make(map[int32]int64),
		sentBySeq:  make(map[msfSentSeqKey]int32),
	}
	l.drv = l.buildDriverLocked()
	return l
}

func cloneSourceConfig(src SourceConfig) SourceConfig {
	out := src
	if src.MSF != nil {
		cp := *src.MSF
		if src.MSF.HotAttach != nil {
			v := *src.MSF.HotAttach
			cp.HotAttach = &v
		}
		if src.MSF.DetachOnStop != nil {
			v := *src.MSF.DetachOnStop
			cp.DetachOnStop = &v
		}
		if src.MSF.Hooks != nil {
			h := *src.MSF.Hooks
			cp.Hooks = &h
		}
		out.MSF = &cp
	}
	return out
}

func buildMSFDriverConfig(src SourceConfig, log *obs.Logger) (driver.Config, *driver.HostHooks) {
	cfg := driver.DefaultConfig()
	cfg.Logger = log

	switch strings.ToLower(strings.TrimSpace(src.InjectMode)) {
	case "attach":
		cfg.Mode = driver.ModeAttach
	case "spawn":
		cfg.Mode = driver.ModeSpawn
	default:
		cfg.Mode = driver.ModeAuto
	}

	if src.QQPath != "" {
		cfg.QQPath = src.QQPath
	}
	if src.PID > 0 {
		cfg.TargetPID = int(src.PID)
		cfg.PID = int(src.PID)
	}
	if src.DLLPath != "" {
		cfg.LibPath = src.DLLPath
	}

	var hooks *driver.HostHooks
	if m := src.MSF; m != nil {
		if m.CompatPath != "" {
			cfg.CompatPath = m.CompatPath
		}
		if m.WrapperPath != "" {
			cfg.WrapperPath = m.WrapperPath
		}
		if m.WrapperSHA256 != "" {
			cfg.WrapperSHA256 = m.WrapperSHA256
		}
		if m.InjectorPath != "" {
			cfg.InjectorPath = m.InjectorPath
		}
		if m.BridgeLibPath != "" {
			cfg.LibPath = m.BridgeLibPath
		}
		if m.RuntimeDir != "" {
			cfg.RuntimeDir = m.RuntimeDir
		}
		if m.PipePrefix != "" {
			cfg.PipePrefix = m.PipePrefix
		}
		if m.QQVersion != "" {
			cfg.QQVersion = m.QQVersion
		}
		cfg.AllowUnverified = m.AllowUnverified
		cfg.AllowExpSend = m.AllowExpSend
		if m.HotAttach != nil {
			cfg.HotAttach = *m.HotAttach
		}
		if m.DetachOnStop != nil {
			cfg.DetachOnStop = *m.DetachOnStop
		}
		if m.ReconnectTimeoutMs > 0 {
			d := time.Duration(m.ReconnectTimeoutMs) * time.Millisecond
			cfg.SessionWaitTimeout = d
			cfg.FSMOptions.MaxBackoff = d
			if cfg.FSMOptions.InitialBackoff > d {
				cfg.FSMOptions.InitialBackoff = d
			}
		}
		if m.HeartbeatMs > 0 {
			cfg.HeartbeatInterval = time.Duration(m.HeartbeatMs) * time.Millisecond
		}
		if m.StableOnlineResetMs > 0 {
			cfg.StableOnlineReset = time.Duration(m.StableOnlineResetMs) * time.Millisecond
		}
		if m.CtrlEndpoint != "" {
			cfg.CtrlEndpoint = m.CtrlEndpoint
		}
		if m.RecvEndpoint != "" {
			cfg.RecvEndpoint = m.RecvEndpoint
		}
		if m.AuthTokenHex != "" {
			cfg.AuthTokenHex = m.AuthTokenHex
		}
		if m.GenHex != "" {
			cfg.GenHex = m.GenHex
		}
		if m.Hooks != nil {
			h := *m.Hooks
			hooks = &h
		}
	}

	if hooks == nil {
		procName := src.ProcessName
		if procName == "" {
			procName = qq.ProcessName()
		}
		hooks = &driver.HostHooks{
			FindRunningQQ: func(_ context.Context, _ driver.Config) (int, bool, error) {
				p, err := qq.MainProcess(procName)
				if err != nil || p.PID == 0 {
					return 0, false, nil
				}
				return int(p.PID), true, nil
			},
		}
	}
	return cfg, hooks
}

func (l *msfLink) buildDriverLocked() *driver.Driver {
	cfg, hooks := buildMSFDriverConfig(l.src, l.log)
	drv := driver.New(cfg, hooks)
	l.wireDriverSinks(drv)
	return drv
}

func (l *msfLink) wireDriverSinks(drv *driver.Driver) {
	drv.SetEventSink(func(ev model.Event) {
		l.rememberInboundReply(ev)
		ev = l.normalizeEventForOneBot(ev)
		l.mu.RLock()
		cb := l.onEvent
		l.mu.RUnlock()
		if cb != nil {
			cb(ev)
		}
	})
	drv.SetStateSink(func(online bool, uin int64, nick string) {
		l.mu.RLock()
		idCB := l.onIdentity
		stateCB := l.onState
		l.mu.RUnlock()
		if online && uin > 0 && idCB != nil {
			idCB(qqsrc.Identity{UIN: uin, Nickname: nick})
		}
		if stateCB != nil {
			stateCB(online, uin, nick)
		}
	})
}

func (l *msfLink) rememberInboundReply(ev model.Event) {
	if !ev.Kind.IsMessage() {
		return
	}
	seq := ev.CanonicalSeq()
	if seq <= 0 {
		return
	}
	id := ev.MessageID()
	l.mu.Lock()
	if l.replyIndex == nil || len(l.replyIndex) >= msfReplyIndexCap {
		l.replyIndex = make(map[int32]int64)
	}
	l.replyIndex[id] = seq
	l.mu.Unlock()
}

func makeSentSeqKey(groupID, peerID, seq int64) msfSentSeqKey {
	return msfSentSeqKey{
		isGroup:   groupID > 0,
		sessionID: model.SessionKey(groupID, peerID),
		seq:       seq,
	}
}

func (l *msfLink) rememberSentSeq(groupID, peerID, seq int64, msgID int32) {
	if seq <= 0 || msgID == 0 {
		return
	}
	key := makeSentSeqKey(groupID, peerID, seq)
	l.mu.Lock()
	if l.sentBySeq == nil || len(l.sentBySeq) >= msfReplyIndexCap {
		l.sentBySeq = make(map[msfSentSeqKey]int32)
	}
	l.sentBySeq[key] = msgID
	l.mu.Unlock()
}

func (l *msfLink) lookupSentSeq(groupID, peerID, seq int64) (int32, bool) {
	if seq <= 0 {
		return 0, false
	}
	key := makeSentSeqKey(groupID, peerID, seq)
	l.mu.RLock()
	id, ok := l.sentBySeq[key]
	l.mu.RUnlock()
	return id, ok
}

// normalizeEventForOneBot aligns reply target IDs on events handed to onebot.Engine:
// - If the quoted message was sent via msfLink.Send (stored in Engine's store under res.MessageID),
//   keep that sent message ID.
// - Otherwise clear driver.MessageStore's sequential ID (ReplyMsgID = 0) so onebot/convert
//   resolves ReplySeq against Engine's hash-keyed ev.MessageID() store.
func (l *msfLink) normalizeEventForOneBot(ev model.Event) model.Event {
	if len(ev.Elements) == 0 {
		return ev
	}
	cloned := false
	for i, el := range ev.Elements {
		if el.Type != model.ElemReply || el.ReplySeq <= 0 {
			continue
		}
		var wantID int32
		if sentID, ok := l.lookupSentSeq(ev.GroupID, ev.PeerID, el.ReplySeq); ok {
			wantID = sentID
		}
		if el.ReplyMsgID != wantID {
			if !cloned {
				ev.Elements = append([]model.Element(nil), ev.Elements...)
				cloned = true
			}
			ev.Elements[i].ReplyMsgID = wantID
		}
	}
	return ev
}

// SetSource updates the source configuration used on the next driver startup.
func (l *msfLink) SetSource(src SourceConfig) {
	l.mu.Lock()
	l.src = cloneSourceConfig(src)
	l.dirty = true
	l.mu.Unlock()
}

// SetEventSink registers the inbound OneBot model.Event consumer.
func (l *msfLink) SetEventSink(cb func(model.Event)) {
	l.mu.Lock()
	l.onEvent = cb
	l.mu.Unlock()
}

// SetStateSink registers the online/offline and identity state consumer.
func (l *msfLink) SetStateSink(cb func(online bool, uin int64, nick string)) {
	l.mu.Lock()
	l.onState = cb
	l.mu.Unlock()
}

// SetIdentitySink registers the self-identity persistence callback.
func (l *msfLink) SetIdentitySink(cb func(qqsrc.Identity)) {
	l.mu.Lock()
	l.onIdentity = cb
	l.mu.Unlock()
}

// Driver returns the active underlying MSF driver instance.
func (l *msfLink) Driver() *driver.Driver {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.drv
}

// Start launches the underlying MSF driver FSM. If the previous driver reached
// a terminal phase (Stopped/Faulted) or source config changed while idle, a
// fresh driver is constructed transparently.
func (l *msfLink) Start(ctx context.Context) error {
	l.mu.Lock()
	rebuild := l.drv == nil
	if !rebuild {
		phase := l.drv.Status().Phase
		if phase == fsm.PhaseStopped || phase == fsm.PhaseFaulted || (l.dirty && phase == fsm.PhaseIdle) {
			rebuild = true
		}
	}
	if rebuild {
		l.drv = l.buildDriverLocked()
		l.dirty = false
	}
	drv := l.drv
	l.mu.Unlock()

	if err := drv.Start(ctx); err != nil && !errors.Is(err, driver.ErrAlreadyStarted) {
		return err
	}
	return nil
}

// Stop gracefully detaches/closes the underlying MSF driver and clears transient state.
func (l *msfLink) Stop(ctx context.Context) error {
	drv := l.Driver()
	if drv == nil {
		return nil
	}
	err := drv.Stop(ctx)
	l.mu.Lock()
	l.replyIndex = make(map[int32]int64)
	l.sentBySeq = make(map[msfSentSeqKey]int32)
	l.mu.Unlock()
	return err
}

// Status returns the immutable FSM status snapshot of the underlying MSF driver.
func (l *msfLink) Status() fsm.Status {
	drv := l.Driver()
	if drv == nil {
		return fsm.CreateInitialStatus()
	}
	return drv.Status()
}

// HookedPID reports the active hooked/discovered QQNT host PID, or 0 when detached.
func (l *msfLink) HookedPID() uint32 {
	st := l.Status()
	if st.PID <= 0 {
		return 0
	}
	switch st.Phase {
	case fsm.PhaseIdle, fsm.PhasePreflight, fsm.PhaseDiscovering, fsm.PhaseStopped, fsm.PhaseFaulted:
		return 0
	default:
		return uint32(st.PID)
	}
}

func (l *msfLink) requireDriver() (*driver.Driver, error) {
	drv := l.Driver()
	if drv == nil {
		return nil, fmt.Errorf("%w: msf driver not initialized", model.ErrOffline)
	}
	return drv, nil
}

// ============================================================================
// onebot.Host implementation (all 22 methods)
// ============================================================================

func (l *msfLink) Send(ctx context.Context, req model.SendRequest) (model.SendResult, error) {
	drv, err := l.requireDriver()
	if err != nil {
		return model.SendResult{}, err
	}
	res, err := drv.Send(ctx, driver.PeerFromSendRequest(req), req.Elements)
	if err == nil {
		l.rememberSentSeq(req.GroupID, req.PeerID, res.Seq, res.MessageID)
	}
	return res, err
}

func (l *msfLink) Delete(ctx context.Context, req model.DeleteRequest) error {
	drv, err := l.requireDriver()
	if err != nil {
		return err
	}
	return drv.DeleteBySeq(ctx, req)
}

func (l *msfLink) Poke(ctx context.Context, req model.PokeRequest) error {
	drv, err := l.requireDriver()
	if err != nil {
		return err
	}
	var peer driver.Peer
	target := req.TargetID
	if req.GroupID > 0 {
		peer = driver.GroupPeer(req.GroupID)
		if target == 0 {
			target = req.PeerID
		}
	} else {
		peer = driver.PrivatePeer(req.PeerID)
		if target == 0 {
			target = req.PeerID
		}
	}
	return drv.Poke(ctx, peer, target)
}

func (l *msfLink) Like(ctx context.Context, req model.LikeRequest) (model.LikeResult, error) {
	drv, err := l.requireDriver()
	if err != nil {
		return model.LikeResult{}, err
	}
	return drv.Like(ctx, req.PeerID, req.Times)
}

func (l *msfLink) ReplyTarget(messageID int32) (int64, bool) {
	l.mu.RLock()
	seq, ok := l.replyIndex[messageID]
	l.mu.RUnlock()
	if ok && seq > 0 {
		return seq, true
	}
	if drv := l.Driver(); drv != nil {
		if seq, ok := drv.ReplyTarget(context.Background(), messageID); ok {
			return seq, true
		}
	}
	return 0, false
}

func (l *msfLink) History(ctx context.Context, groupID int64, count int) ([]model.Event, error) {
	drv, err := l.requireDriver()
	if err != nil {
		return nil, err
	}
	evs, err := drv.History(ctx, groupID, count, 0)
	if err != nil {
		return nil, err
	}
	for i := range evs {
		l.rememberInboundReply(evs[i])
		evs[i] = l.normalizeEventForOneBot(evs[i])
	}
	return evs, nil
}

func (l *msfLink) HistoryPrivate(ctx context.Context, userID int64, count int) ([]model.Event, error) {
	drv, err := l.requireDriver()
	if err != nil {
		return nil, err
	}
	evs, err := drv.HistoryPrivate(ctx, userID, count, 0)
	if err != nil {
		return nil, err
	}
	for i := range evs {
		l.rememberInboundReply(evs[i])
		evs[i] = l.normalizeEventForOneBot(evs[i])
	}
	return evs, nil
}

func (l *msfLink) UserNick(ctx context.Context, uin int64) (string, error) {
	drv, err := l.requireDriver()
	if err != nil {
		return "", err
	}
	return drv.UserNick(ctx, uin)
}

func (l *msfLink) Friends(ctx context.Context) ([]model.Friend, error) {
	drv, err := l.requireDriver()
	if err != nil {
		return nil, err
	}
	return drv.Friends(ctx)
}

func (l *msfLink) Groups(ctx context.Context, force bool) ([]model.Group, error) {
	drv, err := l.requireDriver()
	if err != nil {
		return nil, err
	}
	return drv.Groups(ctx, force)
}

func (l *msfLink) GroupMembers(ctx context.Context, groupID int64, force bool) ([]model.GroupMember, error) {
	drv, err := l.requireDriver()
	if err != nil {
		return nil, err
	}
	return drv.GroupMembers(ctx, groupID, force)
}

func (l *msfLink) GroupMember(ctx context.Context, groupID, userID int64, force bool) (model.GroupMember, error) {
	drv, err := l.requireDriver()
	if err != nil {
		return model.GroupMember{}, err
	}
	return drv.GroupMember(ctx, groupID, userID, force)
}

func (l *msfLink) KickMember(ctx context.Context, groupID, userID int64, rejectAdd bool) error {
	drv, err := l.requireDriver()
	if err != nil {
		return err
	}
	return drv.KickMember(ctx, groupID, userID, rejectAdd)
}

func (l *msfLink) BanMember(ctx context.Context, groupID, userID int64, durationSec int32) error {
	drv, err := l.requireDriver()
	if err != nil {
		return err
	}
	return drv.BanMember(ctx, groupID, userID, durationSec)
}

func (l *msfLink) WholeBan(ctx context.Context, groupID int64, enable bool) error {
	drv, err := l.requireDriver()
	if err != nil {
		return err
	}
	return drv.WholeBan(ctx, groupID, enable)
}

func (l *msfLink) RenameGroup(ctx context.Context, groupID int64, name string) error {
	drv, err := l.requireDriver()
	if err != nil {
		return err
	}
	return drv.RenameGroup(ctx, groupID, name)
}

func (l *msfLink) SetMemberCard(ctx context.Context, groupID, userID int64, card string) error {
	drv, err := l.requireDriver()
	if err != nil {
		return err
	}
	return drv.SetMemberCard(ctx, groupID, userID, card)
}

func (l *msfLink) SetGroupAdmin(ctx context.Context, groupID, userID int64, enable bool) error {
	drv, err := l.requireDriver()
	if err != nil {
		return err
	}
	return drv.SetGroupAdmin(ctx, groupID, userID, enable)
}

func (l *msfLink) LeaveGroup(ctx context.Context, groupID int64, dismiss bool) error {
	drv, err := l.requireDriver()
	if err != nil {
		return err
	}
	return drv.LeaveGroup(ctx, groupID, dismiss)
}

func (l *msfLink) HandleGroupRequest(ctx context.Context, flag string, approve bool, reason string) error {
	drv, err := l.requireDriver()
	if err != nil {
		return err
	}
	return drv.HandleGroupRequest(ctx, flag, approve, reason)
}

func (l *msfLink) Healthy() bool {
	drv := l.Driver()
	return drv != nil && drv.Healthy()
}

func (l *msfLink) Describe() string {
	drv := l.Driver()
	if drv == nil {
		return "msf(uninitialized)"
	}
	return drv.Describe()
}

// ============================================================================
// Optional onebot.Engine capabilities (Credentials, CleanCache, MediaInfo)
// ============================================================================

// Credentials fetches domain-scoped cookies via MSF OIDB 0x102a_0.
func (l *msfLink) Credentials(ctx context.Context, domain string) (onebot.CookieData, error) {
	drv, err := l.requireDriver()
	if err != nil {
		return onebot.CookieData{}, err
	}
	targetDomain := strings.TrimSpace(domain)
	if targetDomain == "" {
		targetDomain = "qzone.qq.com"
	}
	cookies, _, err := drv.Credentials(ctx, targetDomain)
	if err != nil {
		return onebot.CookieData{}, err
	}
	if cookies == nil || (strings.TrimSpace(cookies.SKey) == "" && strings.TrimSpace(cookies.PSKey) == "") {
		return onebot.CookieData{}, fmt.Errorf("msf credentials unavailable")
	}
	var extra map[string]string
	if pt4 := strings.TrimSpace(cookies.PT4Token); pt4 != "" {
		extra = map[string]string{"pt4_token": pt4}
	}
	return onebot.CookieData{
		UIN:     drv.SelfUIN(),
		SKey:    strings.TrimSpace(cookies.SKey),
		PSKey:   strings.TrimSpace(cookies.PSKey),
		Cookies: extra,
	}, nil
}

// CleanCache clears MSF driver caches (SingleFlightCache, Highway session,
// forward peer table) and reclaims expired media cache and temp files.
func (l *msfLink) CleanCache(_ context.Context) (onebot.CleanCacheResult, error) {
	if drv := l.Driver(); drv != nil {
		drv.CleanCache()
	}
	return cleanMediaAndTemp(l.cache, qq.TempDir, time.Now(), mediaCacheMaxAge, mediaCacheMaxSize, tempFileMaxAge)
}

// MediaInfo resolves cached local media metadata first, falling back to MSF's
// bounded MediaTokenStore (signing trusted NTV2 URLs with rkey when needed).
func (l *msfLink) MediaInfo(ctx context.Context, ref string) (onebot.MediaInfo, bool, error) {
	if info, ok, err := resolveCachedMedia(l.cache, ref); ok || err != nil {
		return info, ok, err
	}
	drv := l.Driver()
	if drv == nil {
		return onebot.MediaInfo{}, false, nil
	}
	resolvedURL, entry, ok, err := drv.ResolveMediaURL(ctx, ref)
	if err != nil || !ok {
		return onebot.MediaInfo{}, false, err
	}
	return onebot.MediaInfo{
		File:     entry.FileID,
		URL:      resolvedURL,
		FileName: entry.FileName,
		FileSize: entry.FileSize,
	}, true, nil
}
