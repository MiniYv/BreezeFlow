package manager

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"obrt/internal/model"
	"obrt/internal/obs"
	"obrt/internal/protocol"
	"obrt/internal/session"
)

type link struct {
	log *obs.Logger

	mu      sync.Mutex
	conn    session.Conn
	pending map[string]chan protocol.AckResult
	nextID  int64

	lastFrame atomic.Int64 // UnixNano
	healthy   atomic.Bool
	desc      atomic.Value // string
}

func newLink(log *obs.Logger) *link {
	l := &link{log: log, pending: make(map[string]chan protocol.AckResult)}
	l.desc.Store("no session")
	return l
}

func (l *link) attach(conn session.Conn) {
	l.mu.Lock()
	l.conn = conn
	l.pending = make(map[string]chan protocol.AckResult)
	l.mu.Unlock()
	l.desc.Store(conn.Remote())
	l.healthy.Store(true)
	l.touch()
}

func (l *link) detach() {
	l.mu.Lock()
	conn := l.conn
	l.conn = nil
	waits := l.pending
	l.pending = make(map[string]chan protocol.AckResult)
	l.mu.Unlock()
	l.healthy.Store(false)
	l.desc.Store("no session")
	if conn != nil {
		_ = conn.Close()
	}
	for id, ch := range waits {
		close(ch)
		delete(waits, id)
	}
}

func (l *link) touch() { l.lastFrame.Store(time.Now().UnixNano()) }

func (l *link) healthyNow() bool {
	if !l.healthy.Load() {
		return false
	}
	last := l.lastFrame.Load()
	if last == 0 {
		return false
	}
	return time.Since(time.Unix(0, last)) < 90*time.Second
}

func (l *link) Healthy() bool { return l.healthyNow() }

func (l *link) Describe() string {
	if v, ok := l.desc.Load().(string); ok {
		return v
	}
	return "unknown"
}

func (l *link) deliver(ack protocol.AckResult) {
	l.mu.Lock()
	ch, ok := l.pending[ack.ID]
	if ok {
		delete(l.pending, ack.ID)
	}
	l.mu.Unlock()
	if !ok {
		if l.log != nil {
			l.log.Warnf("orphan ack id=%s", ack.ID)
		}
		return
	}
	select {
	case ch <- ack:
	default:
	}
}

func (l *link) roundTrip(ctx context.Context, frame []byte, id string) (protocol.AckResult, error) {
	l.mu.Lock()
	conn := l.conn
	if conn == nil {
		l.mu.Unlock()
		return protocol.AckResult{}, fmt.Errorf("%w: no session", model.ErrOffline)
	}
	ch := make(chan protocol.AckResult, 1)
	l.pending[id] = ch
	l.mu.Unlock()

	if err := conn.WriteFrame(frame); err != nil {
		l.mu.Lock()
		delete(l.pending, id)
		l.mu.Unlock()
		return protocol.AckResult{}, fmt.Errorf("write command: %w", err)
	}

	select {
	case <-ctx.Done():
		l.mu.Lock()
		delete(l.pending, id)
		l.mu.Unlock()
		return protocol.AckResult{}, fmt.Errorf("%w: %v", model.ErrHostTimeout, ctx.Err())
	case ack, ok := <-ch:
		if !ok {
			return protocol.AckResult{}, fmt.Errorf("%w: session closed", model.ErrOffline)
		}
		if !ack.OK {
			if ack.Reason == "" {
				ack.Reason = "host rejected command"
			}
			return ack, fmt.Errorf("host rejected: %s", ack.Reason)
		}
		return ack, nil
	}
}

func (l *link) newCommandID() string {
	n := atomic.AddInt64(&l.nextID, 1)
	return fmt.Sprintf("c-%d", n)
}

func (l *link) SendForward(context.Context, model.ForwardRequest) (model.SendResult, error) {
	return model.SendResult{}, fmt.Errorf("forward nodes are unsupported by the wire source")
}

func (l *link) Send(ctx context.Context, req model.SendRequest) (model.SendResult, error) {
	id := l.newCommandID()
	frame, err := protocol.EncodeSend(id, req)
	if err != nil {
		return model.SendResult{}, err
	}
	ack, err := l.roundTrip(ctx, frame, id)
	if err != nil {
		return model.SendResult{}, err
	}
	res, derr := protocol.DecodeSendAck(ack.Data)
	if derr != nil {
		return model.SendResult{}, derr
	}
	return res, nil
}

func (l *link) Delete(ctx context.Context, req model.DeleteRequest) error {
	id := l.newCommandID()
	frame, err := protocol.EncodeDelete(id, req)
	if err != nil {
		return err
	}
	_, err = l.roundTrip(ctx, frame, id)
	return err
}

// Poke and Like have no wire command: the protocol carries messages only, and a
// nudge or a like is a QQ-service call, which is why the qq host implements them
// instead of this one.
func (l *link) Poke(ctx context.Context, req model.PokeRequest) error {
	return fmt.Errorf("poke: not supported on a wire session")
}

func (l *link) Like(ctx context.Context, req model.LikeRequest) (model.LikeResult, error) {
	return model.LikeResult{}, fmt.Errorf("like: not supported on a wire session")
}

// ReplyTarget has no meaning on a wire session: replies need the qq host's
// echo index, which the wire link does not keep.
func (l *link) ReplyTarget(id int32) (int64, bool) { return 0, false }

func (l *link) Friends(ctx context.Context) ([]model.Friend, error) {
	return nil, fmt.Errorf("friends: not supported on a wire session")
}

func (l *link) Groups(ctx context.Context, force bool) ([]model.Group, error) {
	return nil, fmt.Errorf("groups: not supported on a wire session")
}

func (l *link) GroupMembers(ctx context.Context, groupID int64, force bool) ([]model.GroupMember, error) {
	return nil, fmt.Errorf("group members: not supported on a wire session")
}

func (l *link) GroupMember(ctx context.Context, groupID, userID int64, force bool) (model.GroupMember, error) {
	return model.GroupMember{}, fmt.Errorf("group member: not supported on a wire session")
}

func (l *link) KickMember(ctx context.Context, groupID, userID int64, rejectAdd bool) error {
	return fmt.Errorf("kick: not supported on a wire session")
}

func (l *link) BanMember(ctx context.Context, groupID, userID int64, durationSec int32) error {
	return fmt.Errorf("ban: not supported on a wire session")
}

func (l *link) WholeBan(ctx context.Context, groupID int64, enable bool) error {
	return fmt.Errorf("whole ban: not supported on a wire session")
}

func (l *link) RenameGroup(ctx context.Context, groupID int64, name string) error {
	return fmt.Errorf("rename group: not supported on a wire session")
}

func (l *link) SetGroupAdmin(ctx context.Context, groupID, userID int64, enable bool) error {
	return fmt.Errorf("set admin: not supported on a wire session")
}

func (l *link) LeaveGroup(ctx context.Context, groupID int64, dismiss bool) error {
	return fmt.Errorf("leave group: not supported on a wire session")
}

func (l *link) HandleGroupRequest(ctx context.Context, flag string, approve bool, reason string) error {
	return fmt.Errorf("group request: not supported on a wire session")
}

func (l *link) SetMemberCard(ctx context.Context, groupID, userID int64, card string) error {
	return fmt.Errorf("set card: not supported on a wire session")
}

func (l *link) History(ctx context.Context, groupID int64, count int) ([]model.Event, error) {
	return nil, fmt.Errorf("history: not supported on a wire session")
}

func (l *link) HistoryPrivate(ctx context.Context, userID int64, count int) ([]model.Event, error) {
	return nil, fmt.Errorf("history: not supported on a wire session")
}

func (l *link) UserNick(ctx context.Context, uin int64) (string, error) { return "", nil } // a wire session
