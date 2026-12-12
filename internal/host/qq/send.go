package qq

// send.go — the business layer that used to live in the C hook.
//

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"obrt/internal/obs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Chat kinds as QQ numbers them. A private conversation and a group are
// addressed differently, which is why they are separate entry points rather than
// one function with a flag.
const (
	ChatPrivate = 1
	ChatGroup   = 2
)

// DefaultRPCTimeout bounds one round trip. A snippet only runs on QQ's next napi
// call, so a fully idle client needs a moment; anything longer than this means
// the hook is not serving.
const DefaultRPCTimeout = 12 * time.Second

// resolveBudget bounds the whole uid resolution: four routes at three seconds
// each would exceed the 10s OneBot command timeout and stall the bot caller.
const resolveBudget = 8 * time.Second

// resolveRouteTimeout bounds one resolution route.
const resolveRouteTimeout = 3 * time.Second

// sendTimeout bounds one sendMsg round trip so a hung QQ upload returns an
// error instead of holding the bot connection open.
const sendTimeout = 90 * time.Second

// Service exposes QQ operations over the hook's RPC channel.
type Service struct {
	rpc *RPC
	// http talks to the bridge inside QQ. One client, reused: a new connection
	// per call would defeat the point of moving off the file queue.
	http *http.Client
	// goq drives the goq IPC channel when enabled; nil means HTTP-only.
	goq      *goqClient
	bridgeOK bool
	mu       sync.Mutex
	uidCache map[string]string
	// log carries quality diagnostics; nil is valid.
	log *obs.Logger
	// cacheDirty guards the debounced write of uidCache.
	cacheDirty bool
	videoMu    sync.Mutex
	forwardMu  sync.Mutex
}

// uidCachePath holds the uin/uid pairs learned so far; paths.go resolves it.

func (s *Service) loadUIDCache() {
	if UIDCachePath == "" {
		return
	}
	b, err := os.ReadFile(UIDCachePath)
	if err != nil {
		return
	}
	var m map[string]string
	if json.Unmarshal(b, &m) != nil {
		return
	}
	s.mu.Lock()
	for k, v := range m {
		s.uidCache[k] = v
	}
	s.mu.Unlock()
}

// saveUIDCache writes the map atomically: a half-written file would poison the
// next start with unparseable JSON.
func (s *Service) saveUIDCache() {
	if UIDCachePath == "" {
		return
	}
	s.mu.Lock()
	m := make(map[string]string, len(s.uidCache))
	for k, v := range s.uidCache {
		m[k] = v
	}
	s.mu.Unlock()
	b, err := json.Marshal(m)
	if err != nil {
		return
	}
	tmp := UIDCachePath + ".tmp"
	if os.MkdirAll(filepath.Dir(UIDCachePath), 0o755) != nil {
		return
	}
	if os.WriteFile(tmp, b, 0o644) != nil {
		return
	}
	_ = os.Rename(tmp, UIDCachePath)
}

// NewService wraps an RPC channel.
func NewService(rpc *RPC) *Service {
	_ = EnsurePaths()
	s := &Service{
		rpc: rpc,
		// A media send uploads the payload inside QQ before the call returns, so
		// a video can take far longer than a status query. A 20s ceiling made
		// back-to-back sends fail with "context deadline exceeded" while the
		// upload was still running.
		http:     &http.Client{Timeout: 120 * time.Second},
		goq:      newServiceGoq(),
		uidCache: make(map[string]string),
	}
	s.loadUIDCache()
	return s
}

// SetLogger attaches the shared logger used for quality diagnostics.
func (s *Service) SetLogger(l *obs.Logger) {
	s.log = l
	if s.goq != nil {
		s.goq.SetLogger(l)
		if l != nil {
			l.Infof("goq ipc: enabled (pipe %s)", PipePrefix+goqPipeBase)
		}
	} else if l != nil {
		l.Infof("goq ipc: disabled (useGoqIPC=%v supported=%v)", useGoqIPC, goqSupported)
	}
}

// SetQQAvatar changes the current account avatar using QQ's profile service.
func (s *Service) SetQQAvatar(ctx context.Context, path string) error {
	var out map[string]any
	if err := s.Call("setQQAvatar", path).Do(ctx, &out); err != nil {
		return err
	}
	return nil
}

// QzoneCookies returns the filtered Electron cookie store for Qzone auth.
func (s *Service) QzoneCookies(ctx context.Context) (map[string]string, error) {
	var out map[string]string
	if err := s.Call("qzoneCookies").Do(ctx, &out); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("qq: empty qzone cookie store")
	}
	return out, nil
}

// QzoneClientKey returns the short-lived client key from QQ's login service.
func (s *Service) QzoneClientKey(ctx context.Context) (string, error) {
	var out string
	if err := s.Call("qzoneClientKey").Do(ctx, &out); err != nil {
		return "", err
	}
	if out == "" {
		return "", fmt.Errorf("qq: empty qzone client key")
	}
	return out, nil
}

// QzoneSKey obtains the jump cookie inside QQ's Node network stack.
func (s *Service) QzoneSKey(ctx context.Context, clientKey, uin string) (string, error) {
	var out string
	if err := s.Call("qzoneSKey", clientKey, uin).Do(ctx, &out); err != nil {
		return "", err
	}
	if out == "" {
		return "", fmt.Errorf("qq: empty qzone skey")
	}
	return out, nil
}

// QzonePSKey returns the domain-scoped pskey from QQ's tip-off service.
func (s *Service) QzonePSKey(ctx context.Context, domain string) (string, error) {
	if domain == "" {
		domain = "qzone.qq.com"
	}
	var out string
	if err := s.Call("qzonePSkey", domain).Do(ctx, &out); err != nil {
		return "", err
	}
	if out == "" {
		return "", fmt.Errorf("qq: empty qzone pskey")
	}
	return out, nil
}

// ConnectService attaches to a running QQ and returns the service.
func ConnectService(pid uint32) (*Service, error) {
	rpc, err := ConnectRPC(pid)
	if err != nil {
		return nil, err
	}
	return NewService(rpc), nil
}

// Close detaches.
func (s *Service) Close() error { return s.rpc.Close() }

// cachedUID returns a previously resolved uid.
func (s *Service) cachedUID(uin string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	uid, ok := s.uidCache[uin]
	return uid, ok
}

func (s *Service) storeUID(uin, uid string) {
	s.mu.Lock()
	if _, exists := s.uidCache[uin]; exists {
		s.mu.Unlock()
		return
	}
	s.uidCache[uin] = uid
	s.mu.Unlock()
	// Learn pairs often (every event carries one), so the flush is debounced
	// rather than written per entry.
	s.flushUIDCache()
}

// flushUIDCache persists the map at most once every few seconds.
func (s *Service) flushUIDCache() {
	s.mu.Lock()
	if s.cacheDirty {
		s.mu.Unlock()
		return
	}
	s.cacheDirty = true
	s.mu.Unlock()
	go func() {
		time.Sleep(3 * time.Second)
		s.mu.Lock()
		s.cacheDirty = false
		s.mu.Unlock()
		s.saveUIDCache()
	}()
}

// RememberPair records a uin/uid pair learned from an event.
//
// Message records carry both, so a conversation that has been seen once needs no
// conversion call later -- and that call is the slow part of sending.
func (s *Service) RememberPair(uin, uid string) {
	uin = strings.TrimSpace(uin)
	uid = strings.TrimSpace(uid)
	if uin == "" || uid == "" {
		return
	}
	if _, ok := s.cachedUID(uin); ok {
		return
	}
	s.storeUID(uin, uid)
}

// SelfUIDCached returns this account's uid without a round trip, or "" when it
// has not been resolved yet.
//
// Every incoming record is classified by comparing its sender uid with this one,
// and that comparison runs on the event path, so it must not call into QQ.
func (s *Service) SelfUIDCached(uin int64) string {
	if uin == 0 {
		return ""
	}
	uid, _ := s.cachedUID(strconv.FormatInt(uin, 10))
	return uid
}

// ResolveUin is the inverse of ResolveUID: it turns a conversation uid back into
// the account number people know.
func (s *Service) ResolveUin(uid string) (string, error) {
	uid = strings.TrimSpace(uid)
	if uid == "" {
		return "", fmt.Errorf("empty uid")
	}
	s.mu.Lock()
	for uin, cached := range s.uidCache {
		if cached == uid {
			s.mu.Unlock()
			return uin, nil
		}
	}
	s.mu.Unlock()

	var uin string
	if err := s.Call("uinFromUid", uid).Do(context.Background(), &uin); err != nil {
		return "", err
	}
	if uin == "" {
		return "", fmt.Errorf("no account number for uid %s", uid)
	}
	s.storeUID(uin, uid)
	return uin, nil
}

// ResolveUID converts an account number to the uid the protocol addresses.
func (s *Service) ResolveUID(uin string) (string, error) {
	uin = strings.TrimSpace(uin)
	if uin == "" {
		return "", fmt.Errorf("empty uin")
	}
	if uid, ok := s.cachedUID(uin); ok {
		return uid, nil
	}

	// The order is the decision, and it is made here rather than inside a snippet
	// so it can be read, tested and changed without touching QQ's context. The
	// converter only knows cached accounts and answers with a '*' placeholder for
	// anyone else, which is why one service is not enough.
	// One shared budget covers all routes: per-route timeouts alone let four
	// hanging routes sum past the bot's command timeout and drop the link.
	bctx, bcancel := context.WithTimeout(context.Background(), resolveBudget)
	defer bcancel()
	for _, route := range []string{
		"uidFromConverter", "uidFromFriends", "uidFromGroups", "uidFromDetail",
	} {
		var uid string
		// A hanging route must not stall an inbound bot API call: AstrBot
		// drops the whole connection when a reverse sendMsg waits too long.
		rctx, rcancel := context.WithTimeout(bctx, resolveRouteTimeout)
		err := s.Call(route, uin).Do(rctx, &uid)
		rcancel()
		if err != nil {
			continue // this route cannot answer; the next one may
		}
		if uid == "" || strings.HasPrefix(uid, "*") || !strings.HasPrefix(uid, "u_") {
			continue
		}
		s.storeUID(uin, uid)
		return uid, nil
	}
	return "", fmt.Errorf("no uid for account %s (not a friend, not in any group)", uin)
}

// sendReply is what NodeIKernelMsgService::sendMsg resolves to.
//
// result 0 means accepted. A non-zero code is a rejection with its own meaning
// (5 was observed for a duplicate msgId), so the caller must check it rather
// than treat "the call returned" as success.
type sendReply struct {
	Result int    `json:"result"`
	ErrMsg string `json:"errMsg"`
}

// Sent describes a message that QQ accepted.
type Sent struct {
	Chat        int
	Peer        string // what the caller passed: a group number or an account
	PeerUID     string // resolved uid for a private chat, empty for a group
	Text        string
	Time        int64
	MessageID   int64
	ServerMsgID string
}

// SendText sends a message to a conversation identified by the value the caller
// knows best: a group number for a group, an account number for a person.
//
// The uid conversion is applied here rather than demanded of the caller -- a
// caller should not need to understand QQ's internal addressing.
func (s *Service) SendText(ctx context.Context, chatType int, peer, text string) (*Sent, error) {
	if strings.TrimSpace(text) == "" {
		return nil, fmt.Errorf("empty message")
	}
	peer = strings.TrimSpace(peer)
	if peer == "" {
		return nil, fmt.Errorf("empty peer")
	}

	sent := &Sent{Chat: chatType, Peer: peer, Text: text, Time: time.Now().Unix()}

	switch chatType {
	case ChatPrivate:
		// Only convert what looks like an account number; a uid passed through
		// directly (u_...) is already in protocol form.
		if !strings.HasPrefix(peer, "u_") && isDigits(peer) {
			uid, err := s.ResolveUID(peer)
			if err != nil {
				return nil, fmt.Errorf("resolve %s: %w", peer, err)
			}
			peer = uid
		}
	case ChatGroup:
		// A group is addressed by its number; no conversion exists.
	default:
		return nil, fmt.Errorf("unknown chat type %d", chatType)
	}
	// The conversation as the protocol names it: a uid for a person, the group
	// number for a group. The caller needs it to match the message back.
	sent.PeerUID = peer

	// msgId is left empty so QQ assigns one. A timestamp was tried and rejected
	// with result 5, which is why this is not derived from the clock.
	el := s.textElement(text, 0, "", "")
	return s.SendElements(ctx, chatType, peer, []map[string]any{el})
}

// SendElements sends already-built NT elements to a conversation.
//
// The uid conversion is applied here rather than demanded of the caller; the
// element shapes themselves are produced by BuildElements.
func (s *Service) SendElements(ctx context.Context, chatType int, peer string, elems []map[string]any) (*Sent, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	// Bound the whole send: the bridge HTTP client alone allows 20s and the
	// JS-side sendMsg may hang on media upload, so the caller's own deadline
	// (or this fallback) must end the wait with a clear error.
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, sendTimeout)
		defer cancel()
	}
	if len(elems) == 0 {
		return nil, fmt.Errorf("empty message")
	}
	peer = strings.TrimSpace(peer)
	if peer == "" {
		return nil, fmt.Errorf("empty peer")
	}

	sent := &Sent{Chat: chatType, Peer: peer, Text: "", Time: time.Now().Unix()}

	switch chatType {
	case ChatPrivate:
		if !strings.HasPrefix(peer, "u_") && isDigits(peer) {
			uid, err := s.ResolveUID(peer)
			if err != nil {
				return nil, fmt.Errorf("resolve %s: %w", peer, err)
			}
			peer = uid
		}
	case ChatGroup:
		// A group is addressed by its number; no conversion exists.
	default:
		return nil, fmt.Errorf("unknown chat type %d", chatType)
	}
	sent.PeerUID = peer

	if containsMedia(elems) {
		id, err := s.sendMediaConfirmed(ctx, chatType, peer, elems)
		if err != nil {
			return nil, err
		}
		sent.ServerMsgID = id
		sent.MessageID = time.Now().UnixNano() / 1000
		return sent, nil
	}
	var reply sendReply
	if err := s.Call("sendMsg", chatType, peer, elems).Do(ctx, &reply); err != nil {
		return nil, err
	}
	if reply.Result != 0 {
		return nil, fmt.Errorf("QQ rejected the message: result=%d %s", reply.Result, reply.ErrMsg)
	}
	sent.MessageID = time.Now().UnixNano() / 1000
	return sent, nil
}

// SendPrivate sends a text message to a person.
func (s *Service) SendPrivate(ctx context.Context, uinOrUID, text string) (*Sent, error) {
	return s.SendText(ctx, ChatPrivate, uinOrUID, text)
}

// SendGroup sends a text message to a group.
func (s *Service) SendGroup(ctx context.Context, groupNo, text string) (*Sent, error) {
	return s.SendText(ctx, ChatGroup, groupNo, text)
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// UIDCached returns the uid for an account number without a network call.
func (s *Service) UIDCached(uin int64) string {
	if uin <= 0 {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.uidCache[strconv.FormatInt(uin, 10)]
}
