package manager

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"obrt/internal/host/nativehook"
	"obrt/internal/host/qq"
	"obrt/internal/model"
	"obrt/internal/obs"
	"obrt/internal/protocol/ntpb"
)

// isNativeMSFSource reports whether an instance should use the lower-layer
// native MSF packet bridge instead of the legacy N-API / JS bridge.
func isNativeMSFSource(src SourceConfig) bool {
	kind := strings.ToLower(strings.TrimSpace(src.Kind))
	if kind == "qq-native" {
		return true
	}
	if kind != "qq" {
		return false
	}
	mode := strings.ToLower(strings.TrimSpace(src.InjectMode))
	if mode == "native" {
		return true
	}
	base := strings.ToLower(filepath.Base(strings.TrimSpace(src.DLLPath)))
	return strings.HasPrefix(base, "qqhook-") || strings.HasPrefix(base, "snowluma-")
}

type nativeSentMeta struct {
	groupID   int64
	peerID    int64
	clientSeq uint32
	msgSeq    int64
	random    uint32
	timestamp int64
}

// nativeLink implements onebot.Host over the QHP1 native MSF packet hook.
// No JavaScript evaluation or N-API session hooking occurs inside QQ.
type nativeLink struct {
	cfg SourceConfig
	log *obs.Logger

	mu           sync.RWMutex
	client       *nativehook.Client
	attachedPID  uint32
	loaderToken  uint64
	selfUIN      int64
	selfNick     string
	onIdentity   func(uin int64, nick string)
	emit         func(model.Event)
	uinToUID     map[int64]string
	uidToUIN     map[string]int64
	groups       map[int64]ntpb.GroupDetail
	friends      map[int64]ntpb.FriendEntry
	members      map[int64]map[int64]ntpb.GroupMemberEntry
	groupLastSeq map[int64]int64
	replyTargets map[int32]int64
	sentByID     map[int32]nativeSentMeta
	sentBySeq    map[int64]nativeSentMeta

	clientSeq atomic.Uint32
	healthy   atomic.Bool
	desc      atomic.Value
}

func newNativeLink(cfg SourceConfig, log *obs.Logger) *nativeLink {
	l := &nativeLink{
		cfg:          cfg,
		log:          log.Scope("native-msf"),
		uinToUID:     make(map[int64]string),
		uidToUIN:     make(map[string]int64),
		groups:       make(map[int64]ntpb.GroupDetail),
		friends:      make(map[int64]ntpb.FriendEntry),
		members:      make(map[int64]map[int64]ntpb.GroupMemberEntry),
		groupLastSeq: make(map[int64]int64),
		replyTargets: make(map[int32]int64),
		sentByID:     make(map[int32]nativeSentMeta),
		sentBySeq:    make(map[int64]nativeSentMeta),
	}
	l.clientSeq.Store(uint32(time.Now().Unix() & 0xffff))
	l.desc.Store("native-msf: disconnected")
	return l
}

func (l *nativeLink) SetIdentitySink(fn func(uin int64, nick string)) {
	l.mu.Lock()
	l.onIdentity = fn
	l.mu.Unlock()
}

func (l *nativeLink) SetSelfIdentity(uin int64, nick string) {
	l.mu.Lock()
	if uin > 0 {
		l.selfUIN = uin
	}
	if nick != "" {
		l.selfNick = nick
	}
	l.mu.Unlock()
}

func (l *nativeLink) HookedPID() uint32 {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.attachedPID
}

func (l *nativeLink) Healthy() bool {
	return l.healthy.Load()
}

func (l *nativeLink) Describe() string {
	if v, ok := l.desc.Load().(string); ok {
		return v
	}
	return "native-msf"
}

// attachClient binds a live nativehook.Client (also used directly in unit tests).
func (l *nativeLink) attachClient(cl *nativehook.Client, emit func(model.Event)) {
	l.mu.Lock()
	l.client = cl
	l.attachedPID = cl.PID()
	l.emit = emit
	l.mu.Unlock()

	cl.SetHandlers(
		l.handlePacket,
		l.handleLoginState,
		func(err error) {
			l.healthy.Store(false)
			l.desc.Store("native-msf: disconnected")
			if l.log != nil {
				l.log.Warnf("native hook disconnected: %v", err)
			}
		},
	)
	l.desc.Store(fmt.Sprintf("native-msf pid=%d", cl.PID()))
	st := cl.LoginState()
	if st.LoggedIn && st.UIN > 0 {
		l.handleLoginState(st)
	}
}

// Run discovers/injects QQ, connects the QHP1 control+recv channels, and keeps
// the native MSF session alive until ctx is cancelled.
func (l *nativeLink) Run(ctx context.Context, emit func(model.Event)) error {
	l.mu.Lock()
	l.emit = emit
	l.mu.Unlock()

	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		pid, err := l.acquirePID(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if l.log != nil {
				l.log.Warnf("waiting for QQ native hook: %v", err)
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(3 * time.Second):
				continue
			}
		}

		cl := nativehook.NewClient(nativehook.ClientOptions{
			PID:        pid,
			RuntimeDir: l.cfg.RuntimeDir,
			Log:        l.log,
		})
		discCh := make(chan error, 1)
		cl.SetHandlers(
			l.handlePacket,
			l.handleLoginState,
			func(derr error) {
				l.healthy.Store(false)
				l.desc.Store("native-msf: disconnected")
				select {
				case discCh <- derr:
				default:
				}
			},
		)

		connCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		cerr := cl.Connect(connCtx)
		cancel()
		if cerr != nil {
			_ = cl.Close()
			if l.log != nil {
				l.log.Warnf("connect native hook pid=%d failed: %v", pid, cerr)
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(2 * time.Second):
				continue
			}
		}

		l.mu.Lock()
		l.client = cl
		l.attachedPID = pid
		l.mu.Unlock()
		l.desc.Store(fmt.Sprintf("native-msf pid=%d", pid))

		// Reconcile pre-bound UIN if hook hasn't announced login yet.
		st := cl.LoginState()
		if st.LoggedIn && st.UIN > 0 {
			l.handleLoginState(st)
		} else if l.selfUIN > 0 {
			_ = cl.ReconcileLoginIdentity(ctx, l.selfUIN)
		}

		select {
		case <-ctx.Done():
			_ = cl.Close()
			l.detachLinuxLoader()
			l.clearClient()
			return ctx.Err()
		case derr := <-discCh:
			_ = cl.Close()
			l.clearClient()
			if l.log != nil {
				l.log.Warnf("native hook pid=%d dropped (%v); reconnecting", pid, derr)
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(2 * time.Second):
			}
		}
	}
}

func (l *nativeLink) clearClient() {
	l.healthy.Store(false)
	l.desc.Store("native-msf: disconnected")
	l.mu.Lock()
	l.client = nil
	l.attachedPID = 0
	l.mu.Unlock()
}

func (l *nativeLink) detachLinuxLoader() {
	if runtime.GOOS == "windows" {
		return
	}
	l.mu.Lock()
	pid := l.attachedPID
	tok := l.loaderToken
	l.loaderToken = 0
	l.mu.Unlock()
	if pid > 0 && tok != 0 {
		dctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = nativehook.DeactivateLoader(dctx, pid, tok, l.cfg.RuntimeDir)
		cancel()
	}
}

func (l *nativeLink) acquirePID(ctx context.Context) (uint32, error) {
	if l.cfg.PID != 0 {
		if nativehook.ProbePID(l.cfg.PID, l.cfg.RuntimeDir) {
			return l.cfg.PID, nil
		}
		if runtime.GOOS == "windows" {
			return l.injectAndWaitWindows(ctx, l.cfg.PID)
		}
		return l.activateLinuxLoader(ctx, l.cfg.PID)
	}

	// Reuse any already-hooked QQ process first.
	if live, err := nativehook.ListLivePIDs(l.cfg.RuntimeDir); err == nil && len(live) > 0 {
		return live[0], nil
	}

	if runtime.GOOS != "windows" {
		if loaders, err := nativehook.ListLoaderPIDs(l.cfg.RuntimeDir); err == nil && len(loaders) > 0 {
			return l.activateLinuxLoader(ctx, loaders[0])
		}
		return 0, fmt.Errorf("no live mojo.<pid>.control.sock or loader.sock found (launch QQ with LD_PRELOAD=bin/qqhook-linux-x64.so)")
	}

	procName := l.cfg.ProcessName
	if procName == "" {
		procName = "QQ.exe"
	}
	mainProc, err := qq.MainProcess(procName)
	if err != nil {
		return 0, fmt.Errorf("no running %s found: %w", procName, err)
	}
	if nativehook.ProbePID(mainProc.PID, l.cfg.RuntimeDir) {
		return mainProc.PID, nil
	}
	return l.injectAndWaitWindows(ctx, mainProc.PID)
}

func (l *nativeLink) activateLinuxLoader(ctx context.Context, pid uint32) (uint32, error) {
	soPath := resolveNativeHookSO(l.cfg.DLLPath)
	if soPath == "" {
		return 0, fmt.Errorf("native hook shared library not found (expected qqhook-linux-x64.so beside resident-next.so)")
	}
	if l.log != nil {
		l.log.Infof("activating Linux native MSF loader pid=%d so=%s", pid, soPath)
	}
	tok, err := nativehook.ActivateLoader(ctx, pid, soPath, l.cfg.RuntimeDir)
	if err != nil {
		return 0, err
	}
	l.mu.Lock()
	l.loaderToken = tok
	l.mu.Unlock()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if nativehook.ProbePID(pid, l.cfg.RuntimeDir) {
			return pid, nil
		}
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	return 0, fmt.Errorf("native hook control socket did not appear for pid %d within 15s", pid)
}

func resolveNativeHookSO(configured string) string {
	candidates := []string{}
	if configured != "" {
		candidates = append(candidates, configured)
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(dir, "qqhook-linux-x64.so"),
			filepath.Join(dir, "bin", "qqhook-linux-x64.so"),
		)
	}
	candidates = append(candidates,
		filepath.Join("bin", "qqhook-linux-x64.so"),
		filepath.Join("native", "prebuilt", "linux-amd64", "qqhook-linux-x64.so"),
	)
	for _, c := range candidates {
		if c == "" {
			continue
		}
		if fi, err := os.Stat(c); err == nil && !fi.IsDir() {
			if _, rerr := os.Stat(filepath.Join(filepath.Dir(c), "resident-next.so")); rerr == nil {
				return c
			}
		}
	}
	return ""
}

func (l *nativeLink) injectAndWaitWindows(ctx context.Context, pid uint32) (uint32, error) {
	dllPath := resolveNativeHookDLL(l.cfg.DLLPath)
	if dllPath == "" {
		return 0, fmt.Errorf("native hook DLL not found (expected qqhook-win32-x64.dll beside resident-next.dll)")
	}
	if l.log != nil {
		l.log.Infof("injecting native MSF hook %s into pid=%d", dllPath, pid)
	}
	if err := nativehook.InjectDLL(pid, dllPath); err != nil {
		return 0, err
	}
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if nativehook.ProbePID(pid, l.cfg.RuntimeDir) {
			return pid, nil
		}
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
	return 0, fmt.Errorf("native hook pipe did not appear for pid %d within 20s", pid)
}

func resolveNativeHookDLL(configured string) string {
	candidates := []string{}
	if configured != "" {
		candidates = append(candidates, configured)
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(dir, "qqhook-win32-x64.dll"),
			filepath.Join(dir, "bin", "qqhook-win32-x64.dll"),
		)
	}
	candidates = append(candidates,
		filepath.Join("bin", "qqhook-win32-x64.dll"),
		filepath.Join("native", "prebuilt", "windows-amd64", "qqhook-win32-x64.dll"),
	)
	for _, c := range candidates {
		if c == "" {
			continue
		}
		if fi, err := os.Stat(c); err == nil && !fi.IsDir() {
			if _, rerr := os.Stat(filepath.Join(filepath.Dir(c), "resident-next.dll")); rerr == nil {
				return c
			}
		}
	}
	return ""
}

func (l *nativeLink) handleLoginState(st nativehook.LoginState) {
	l.healthy.Store(st.LoggedIn)
	if !st.LoggedIn || st.UIN <= 0 {
		if l.log != nil {
			l.log.Infof("login state changed: loggedIn=%v uin=%d", st.LoggedIn, st.UIN)
		}
		return
	}
	l.mu.Lock()
	l.selfUIN = st.UIN
	nick := l.selfNick
	cb := l.onIdentity
	l.mu.Unlock()

	if l.log != nil {
		l.log.Infof("native MSF logged in uin=%d", st.UIN)
	}
	if cb != nil {
		cb(st.UIN, nick)
	}

	// Warm up identity/roster caches asynchronously so UID lookups and display
	// names are populated immediately.
	go func(uin int64) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if prof, err := l.fetchUserProfile(ctx, uin); err == nil && prof.Nickname != "" {
			l.mu.Lock()
			l.selfNick = prof.Nickname
			cb2 := l.onIdentity
			l.mu.Unlock()
			if cb2 != nil {
				cb2(uin, prof.Nickname)
			}
		}
		_, _ = l.Friends(ctx)
		_, _ = l.Groups(ctx, true)
	}(st.UIN)
}

func (l *nativeLink) handlePacket(pkt nativehook.Packet) {
	if pkt.Cmd != ntpb.CmdMsgPush {
		return
	}
	l.mu.RLock()
	selfUIN := l.selfUIN
	emit := l.emit
	l.mu.RUnlock()
	if selfUIN == 0 && pkt.UIN > 0 {
		selfUIN = pkt.UIN
	}

	evs, err := ntpb.DecodeMsgPush(pkt.Body, selfUIN, l)
	if err != nil {
		if l.log != nil {
			l.log.Debugf("decode MsgPush failed: %v", err)
		}
		return
	}
	for _, ev := range evs {
		if ev.GroupID > 0 && ev.Seq > 0 {
			l.mu.Lock()
			if ev.Seq > l.groupLastSeq[ev.GroupID] {
				l.groupLastSeq[ev.GroupID] = ev.Seq
			}
			l.mu.Unlock()
		}
		if ev.Kind.IsMessage() && ev.Seq > 0 {
			msgID := ev.MessageID()
			l.mu.Lock()
			l.replyTargets[msgID] = ev.Seq
			if len(l.replyTargets) > 8192 {
				l.replyTargets = make(map[int32]int64)
			}
			l.mu.Unlock()
		}
		if emit != nil {
			emit(ev)
		}
	}
}

// SendSSO implements ntpb.PacketSender.
func (l *nativeLink) SendSSO(ctx context.Context, cmd string, body []byte) ([]byte, error) {
	l.mu.RLock()
	cl := l.client
	l.mu.RUnlock()
	if cl == nil || !cl.Connected() {
		return nil, fmt.Errorf("%w: native MSF hook not connected", model.ErrOffline)
	}
	reply, err := cl.SendPacket(ctx, cmd, body)
	if err != nil {
		return nil, err
	}
	if reply.Error != 0 {
		msg := strings.TrimSpace(reply.Message)
		if msg == "" {
			return nil, fmt.Errorf("sso %s failed: error=%d", cmd, reply.Error)
		}
		return nil, fmt.Errorf("sso %s failed (%d): %s", cmd, reply.Error, msg)
	}
	return reply.Body, nil
}

// --- ntpb.UIDResolver implementation ---

func (l *nativeLink) ResolveUIN(uid string, groupID int64) int64 {
	if uid == "" {
		return 0
	}
	l.mu.RLock()
	uin := l.uidToUIN[uid]
	l.mu.RUnlock()
	return uin
}

func (l *nativeLink) RememberIdentity(uin int64, uid string) {
	if uin <= 0 || uid == "" {
		return
	}
	l.mu.Lock()
	l.uinToUID[uin] = uid
	l.uidToUIN[uid] = uin
	l.mu.Unlock()
}

func (l *nativeLink) LookupGroupName(groupID int64) string {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.groups[groupID].Name
}

func (l *nativeLink) LookupFriendNick(uin int64) string {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.friends[uin].Nickname
}

func (l *nativeLink) LookupMember(groupID, uin int64) (nick, card, role string, ok bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if gm := l.members[groupID]; gm != nil {
		if m, found := gm[uin]; found {
			return m.Nickname, m.Card, m.Role, true
		}
	}
	return "", "", "", false
}

func (l *nativeLink) resolveUID(ctx context.Context, uin, groupID int64) (string, error) {
	if uin <= 0 {
		return "", fmt.Errorf("invalid uin %d", uin)
	}
	l.mu.RLock()
	uid := l.uinToUID[uin]
	l.mu.RUnlock()
	if uid != "" {
		return uid, nil
	}
	if groupID > 0 {
		_, _ = l.GroupMembers(ctx, groupID, false)
		l.mu.RLock()
		uid = l.uinToUID[uin]
		l.mu.RUnlock()
		if uid != "" {
			return uid, nil
		}
	}
	prof, err := l.fetchUserProfile(ctx, uin)
	if err == nil && prof.UID != "" {
		l.RememberIdentity(uin, prof.UID)
		return prof.UID, nil
	}
	_, _ = l.Friends(ctx)
	l.mu.RLock()
	uid = l.uinToUID[uin]
	l.mu.RUnlock()
	if uid != "" {
		return uid, nil
	}
	return "", fmt.Errorf("could not resolve NT UID for uin %d", uin)
}

func (l *nativeLink) resolveUIDSync(uin int64) string {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.uinToUID[uin]
}

func (l *nativeLink) fetchUserProfile(ctx context.Context, uin int64) (ntpb.UserProfile, error) {
	body, err := ntpb.CallOIDB(ctx, l, 0xfe1, 2, ntpb.BuildFetchUserProfileByUIN(uin), true)
	if err != nil {
		return ntpb.UserProfile{}, err
	}
	prof, err := ntpb.ParseFetchUserProfile(body)
	if err != nil {
		return ntpb.UserProfile{}, err
	}
	if prof.UIN > 0 && prof.UID != "" {
		l.RememberIdentity(prof.UIN, prof.UID)
	}
	return prof, nil
}

// --- onebot.Host implementation ---

func (l *nativeLink) Send(ctx context.Context, req model.SendRequest) (model.SendResult, error) {
	var peerUID string
	if !req.IsGroup() && req.PeerID > 0 {
		uid, err := l.resolveUID(ctx, req.PeerID, req.TempGroupID)
		if err != nil {
			return model.SendResult{}, err
		}
		peerUID = uid
	}
	cseq := l.clientSeq.Add(1)
	var rb [4]byte
	_, _ = rand.Read(rb[:])
	rnd := binary.LittleEndian.Uint32(rb[:])
	if rnd == 0 {
		rnd = 1
	}

	payload := ntpb.BuildSendMsgRequest(ntpb.SendMsgParams{
		GroupID:     req.GroupID,
		PeerUIN:     req.PeerID,
		PeerUID:     peerUID,
		TempGroupID: req.TempGroupID,
		ClientSeq:   cseq,
		Random:      rnd,
		Elements:    req.Elements,
		ResolveUID:  l.resolveUIDSync,
	})
	rawResp, err := l.SendSSO(ctx, ntpb.CmdSendMsg, payload)
	if err != nil {
		return model.SendResult{}, err
	}
	resp, err := ntpb.ParseSendMsgResponse(rawResp)
	if err != nil {
		return model.SendResult{}, err
	}
	if resp.Result != 0 {
		return model.SendResult{}, fmt.Errorf("PbSendMsg rejected (%d): %s", resp.Result, resp.ErrMsg)
	}
	seq := resp.GroupSequence
	if !req.IsGroup() {
		seq = resp.PrivateSequence
	}
	msgID := int32(rnd & 0x7fffffff)
	if msgID == 0 {
		msgID = int32(seq & 0x7fffffff)
	}
	if msgID == 0 {
		msgID = int32(cseq & 0x7fffffff)
	}
	ts := resp.Timestamp
	if ts == 0 {
		ts = time.Now().Unix()
	}
	meta := nativeSentMeta{
		groupID:   req.GroupID,
		peerID:    req.PeerID,
		clientSeq: cseq,
		msgSeq:    seq,
		random:    rnd,
		timestamp: ts,
	}
	l.mu.Lock()
	l.sentByID[msgID] = meta
	if seq > 0 {
		l.sentBySeq[seq] = meta
		l.replyTargets[msgID] = seq
	}
	l.mu.Unlock()
	return model.SendResult{MessageID: msgID, Seq: seq}, nil
}

func (l *nativeLink) Delete(ctx context.Context, req model.DeleteRequest) error {
	if req.GroupID > 0 {
		_, err := l.SendSSO(ctx, ntpb.CmdGroupRecallMsg, ntpb.BuildGroupRecallRequest(req.GroupID, req.Seq))
		return err
	}
	l.mu.RLock()
	meta, ok := l.sentBySeq[req.Seq]
	l.mu.RUnlock()
	peerID := req.PeerID
	if peerID == 0 && ok {
		peerID = meta.peerID
	}
	if peerID == 0 {
		return fmt.Errorf("native-msf: recall private message requires peer uin")
	}
	uid, err := l.resolveUID(ctx, peerID, 0)
	if err != nil {
		return err
	}
	cseq := uint64(req.Seq)
	rnd := uint64(0)
	ts := uint64(time.Now().Unix())
	if ok {
		cseq = uint64(meta.clientSeq)
		rnd = uint64(meta.random)
		ts = uint64(meta.timestamp)
	}
	_, err = l.SendSSO(ctx, ntpb.CmdC2CRecallMsg, ntpb.BuildC2CRecallRequest(uid, cseq, uint64(req.Seq), rnd, ts))
	return err
}

func (l *nativeLink) Poke(ctx context.Context, req model.PokeRequest) error {
	_, err := ntpb.CallOIDB(ctx, l, 0xed3, 1, ntpb.BuildPokeBody(req.GroupID, req.PeerID, req.TargetID), false)
	return err
}

func (l *nativeLink) Like(ctx context.Context, req model.LikeRequest) (model.LikeResult, error) {
	uid, err := l.resolveUID(ctx, req.PeerID, 0)
	if err != nil {
		return model.LikeResult{}, err
	}
	times := req.Times
	if times <= 0 {
		times = 1
	}
	if _, err := ntpb.CallOIDB(ctx, l, 0x7e5, 104, ntpb.BuildLikeBody(uid, times), false); err != nil {
		return model.LikeResult{}, err
	}
	return model.LikeResult{Succ: times}, nil
}

func (l *nativeLink) ReplyTarget(messageID int32) (int64, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	seq, ok := l.replyTargets[messageID]
	return seq, ok
}

func (l *nativeLink) UserNick(ctx context.Context, uin int64) (string, error) {
	l.mu.RLock()
	if f, ok := l.friends[uin]; ok && f.Nickname != "" {
		l.mu.RUnlock()
		return f.Nickname, nil
	}
	l.mu.RUnlock()
	prof, err := l.fetchUserProfile(ctx, uin)
	if err != nil {
		return "", err
	}
	return prof.Nickname, nil
}

func (l *nativeLink) Friends(ctx context.Context) ([]model.Friend, error) {
	var all []model.Friend
	var cookie []byte
	for page := 0; page < 50; page++ {
		body, err := ntpb.CallOIDB(ctx, l, 0xfd4, 1, ntpb.BuildFetchFriendsBody(cookie), false)
		if err != nil {
			return nil, err
		}
		res, err := ntpb.ParseFetchFriendsBody(body)
		if err != nil {
			return nil, err
		}
		l.mu.Lock()
		for _, f := range res.Friends {
			l.friends[f.UIN] = f
			if f.UID != "" {
				l.uinToUID[f.UIN] = f.UID
				l.uidToUIN[f.UID] = f.UIN
			}
			all = append(all, f.Friend)
		}
		l.mu.Unlock()
		if len(res.Cookie) == 0 {
			break
		}
		cookie = res.Cookie
	}
	return all, nil
}

func (l *nativeLink) Groups(ctx context.Context, force bool) ([]model.Group, error) {
	if !force {
		l.mu.RLock()
		if len(l.groups) > 0 {
			out := make([]model.Group, 0, len(l.groups))
			for _, g := range l.groups {
				out = append(out, g.Group)
			}
			l.mu.RUnlock()
			return out, nil
		}
		l.mu.RUnlock()
	}
	body, err := ntpb.CallOIDB(ctx, l, 0xfe5, 2, ntpb.BuildFetchGroupsBody(), true)
	if err != nil {
		return nil, err
	}
	details, err := ntpb.ParseFetchGroupsBody(body)
	if err != nil {
		return nil, err
	}
	out := make([]model.Group, 0, len(details))
	l.mu.Lock()
	for _, d := range details {
		l.groups[d.Code] = d
		out = append(out, d.Group)
	}
	l.mu.Unlock()
	return out, nil
}

func (l *nativeLink) GroupMembers(ctx context.Context, groupID int64, force bool) ([]model.GroupMember, error) {
	if !force {
		l.mu.RLock()
		if gm := l.members[groupID]; len(gm) > 0 {
			out := make([]model.GroupMember, 0, len(gm))
			for _, m := range gm {
				out = append(out, m.GroupMember)
			}
			l.mu.RUnlock()
			return out, nil
		}
		l.mu.RUnlock()
	}
	var all []model.GroupMember
	var token string
	fresh := make(map[int64]ntpb.GroupMemberEntry)
	for page := 0; page < 100; page++ {
		body, err := ntpb.CallOIDB(ctx, l, 0xfe7, 3, ntpb.BuildFetchGroupMembersBody(groupID, token), false)
		if err != nil {
			return nil, err
		}
		res, err := ntpb.ParseFetchGroupMembersBody(body)
		if err != nil {
			return nil, err
		}
		for _, m := range res.Members {
			fresh[m.UIN] = m
			all = append(all, m.GroupMember)
		}
		if res.Token == "" {
			break
		}
		token = res.Token
	}
	l.mu.Lock()
	l.members[groupID] = fresh
	for _, m := range fresh {
		if m.UID != "" {
			l.uinToUID[m.UIN] = m.UID
			l.uidToUIN[m.UID] = m.UIN
		}
	}
	l.mu.Unlock()
	return all, nil
}

func (l *nativeLink) GroupMember(ctx context.Context, groupID, userID int64, force bool) (model.GroupMember, error) {
	members, err := l.GroupMembers(ctx, groupID, force)
	if err != nil {
		return model.GroupMember{}, err
	}
	for _, m := range members {
		if m.UIN == userID {
			return m, nil
		}
	}
	return model.GroupMember{}, fmt.Errorf("member %d not found in group %d", userID, groupID)
}

func (l *nativeLink) KickMember(ctx context.Context, groupID, userID int64, rejectAdd bool) error {
	uid, err := l.resolveUID(ctx, userID, groupID)
	if err != nil {
		return err
	}
	_, err = ntpb.CallOIDB(ctx, l, 0x8a0, 1, ntpb.BuildKickMemberBody(groupID, uid, rejectAdd), false)
	return err
}

func (l *nativeLink) BanMember(ctx context.Context, groupID, userID int64, durationSec int32) error {
	uid, err := l.resolveUID(ctx, userID, groupID)
	if err != nil {
		return err
	}
	_, err = ntpb.CallOIDB(ctx, l, 0x1253, 1, ntpb.BuildMuteMemberBody(groupID, uid, durationSec), false)
	return err
}

func (l *nativeLink) WholeBan(ctx context.Context, groupID int64, enable bool) error {
	_, err := ntpb.CallOIDB(ctx, l, 0x89a, 0, ntpb.BuildMuteAllBody(groupID, enable), false)
	return err
}

func (l *nativeLink) RenameGroup(ctx context.Context, groupID int64, name string) error {
	_, err := ntpb.CallOIDB(ctx, l, 0x89a, 15, ntpb.BuildRenameGroupBody(groupID, name), false)
	return err
}

func (l *nativeLink) SetMemberCard(ctx context.Context, groupID, userID int64, card string) error {
	uid, err := l.resolveUID(ctx, userID, groupID)
	if err != nil {
		return err
	}
	_, err = ntpb.CallOIDB(ctx, l, 0x8fc, 3, ntpb.BuildSetMemberCardBody(groupID, uid, card), false)
	return err
}

func (l *nativeLink) SetGroupAdmin(ctx context.Context, groupID, userID int64, enable bool) error {
	uid, err := l.resolveUID(ctx, userID, groupID)
	if err != nil {
		return err
	}
	_, err = ntpb.CallOIDB(ctx, l, 0x1096, 1, ntpb.BuildSetGroupAdminBody(groupID, uid, enable), false)
	return err
}

func (l *nativeLink) LeaveGroup(ctx context.Context, groupID int64, _ bool) error {
	_, err := ntpb.CallOIDB(ctx, l, 0x1097, 1, ntpb.BuildLeaveGroupBody(groupID), false)
	return err
}

func (l *nativeLink) HandleGroupRequest(ctx context.Context, flag string, approve bool, reason string) error {
	parts := strings.Split(strings.TrimSpace(flag), ":")
	if len(parts) < 2 {
		return fmt.Errorf("invalid group request flag %q (expected groupId:seq[:eventType])", flag)
	}
	groupID, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || groupID <= 0 {
		return fmt.Errorf("invalid group id in flag %q", flag)
	}
	seq, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || seq <= 0 {
		return fmt.Errorf("invalid seq in flag %q", flag)
	}
	evType := uint32(1)
	if len(parts) >= 3 {
		if parsed, perr := strconv.ParseUint(parts[2], 10, 32); perr == nil && parsed > 0 {
			evType = uint32(parsed)
		}
	}
	subCmd := uint32(1)
	if evType == ntpb.PkgGroupInviteNotice || evType == ntpb.PkgGroupRequestInvitation {
		subCmd = 2
	}
	_, err = ntpb.CallOIDB(ctx, l, 0x10c8, subCmd, ntpb.BuildHandleGroupRequestBody(groupID, seq, evType, approve, reason), false)
	return err
}

func (l *nativeLink) History(ctx context.Context, groupID int64, count int) ([]model.Event, error) {
	if count <= 0 {
		count = 20
	}
	l.mu.RLock()
	endSeq := l.groupLastSeq[groupID]
	selfUIN := l.selfUIN
	l.mu.RUnlock()
	if endSeq <= 0 {
		return nil, nil
	}
	startSeq := endSeq - int64(count) + 1
	if startSeq < 1 {
		startSeq = 1
	}
	raw, err := l.SendSSO(ctx, ntpb.CmdGetGroupHistory, ntpb.BuildGetGroupHistoryRequest(groupID, startSeq, endSeq))
	if err != nil {
		return nil, err
	}
	return ntpb.ParseGetGroupHistoryResponse(raw, selfUIN, l)
}

func (l *nativeLink) HistoryPrivate(ctx context.Context, userID int64, count int) ([]model.Event, error) {
	uid, err := l.resolveUID(ctx, userID, 0)
	if err != nil {
		return nil, err
	}
	raw, err := l.SendSSO(ctx, ntpb.CmdGetRoamHistory, ntpb.BuildGetRoamHistoryRequest(uid, 0, count))
	if err != nil {
		return nil, err
	}
	l.mu.RLock()
	selfUIN := l.selfUIN
	l.mu.RUnlock()
	return ntpb.ParseGetRoamHistoryResponse(raw, selfUIN, l)
}

// PSKey fetches a domain p_skey via OIDB 0x102A_0 (used by QZone and Milky cookies).
func (l *nativeLink) PSKey(ctx context.Context, domain string) (string, error) {
	body, err := ntpb.CallOIDB(ctx, l, 0x102a, 0, ntpb.BuildGetPSKeyBody([]string{domain}), false)
	if err != nil {
		return "", err
	}
	m, err := ntpb.ParseGetPSKeyBody(body)
	if err != nil {
		return "", err
	}
	v := m[domain]
	if v == "" {
		return "", fmt.Errorf("empty p_skey returned for %s", domain)
	}
	return v, nil
}

// qzoneNativeSource adapts nativeLink to qzone.CredentialSource.
type qzoneNativeSource struct {
	link *nativeLink
	uin  int64
}

func (s *qzoneNativeSource) UIN() string {
	s.link.mu.RLock()
	u := s.link.selfUIN
	s.link.mu.RUnlock()
	if u <= 0 {
		u = s.uin
	}
	return strconv.FormatInt(u, 10)
}

func (s *qzoneNativeSource) Cookies(ctx context.Context) (map[string]string, error) {
	pskey, err := s.link.PSKey(ctx, "qzone.qq.com")
	if err != nil {
		return nil, err
	}
	uin := s.UIN()
	return map[string]string{
		"uin":   "o" + uin,
		"p_uin": "o" + uin,
		"p_skey": pskey,
	}, nil
}

func (s *qzoneNativeSource) ClientKey(context.Context) (string, error) {
	return "", fmt.Errorf("clientkey not required on native MSF p_skey path")
}

func (s *qzoneNativeSource) SKey(context.Context, string, string) (string, error) {
	return "", fmt.Errorf("skey not required on native MSF p_skey path")
}

func (s *qzoneNativeSource) PSKey(ctx context.Context, domain string) (string, error) {
	return s.link.PSKey(ctx, domain)
}
