package manager

// uisender: Send/Delete host adapter for qq-kind instances. The wire
// round-trip is unused there (capture-only pipe), so sends go through the
// verified UIA window automation instead.

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"

	"obrt/internal/model"
)

type uiSender struct {
	script string
	mu     sync.Mutex
}

func newUISender(script string) *uiSender {
	return &uiSender{script: script}
}

func (u *uiSender) SendForward(context.Context, model.ForwardRequest) (model.SendResult, error) {
	return model.SendResult{}, fmt.Errorf("forward nodes are unsupported by the UI sender")
}

func (u *uiSender) Send(ctx context.Context, req model.SendRequest) (model.SendResult, error) {
	peer := req.PeerID
	if peer <= 0 && req.GroupID > 0 {
		peer = req.GroupID // group send: search the group number the same way
	}
	if peer <= 0 {
		return model.SendResult{}, fmt.Errorf("send: peer or group id required")
	}
	text := elementsText(req.Elements)
	if strings.TrimSpace(text) == "" {
		return model.SendResult{}, fmt.Errorf("send: empty message text")
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, "pwsh", "-NoProfile", "-File", u.script,
		"-Peer", fmt.Sprintf("%d", peer), "-Text", text)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return model.SendResult{}, fmt.Errorf("uia send: %v: %s", err, string(out))
	}
	return model.SendResult{MessageID: int32(time.Now().UnixNano() >> 20), Seq: time.Now().UnixMilli()}, nil
}

func (u *uiSender) Delete(ctx context.Context, req model.DeleteRequest) error {
	return fmt.Errorf("delete: not supported on ui sender")
}

// Poke and Like need the protocol layer, which the window-automation sender does
// not have; they report that rather than pretend.
func (u *uiSender) Poke(ctx context.Context, req model.PokeRequest) error {
	return fmt.Errorf("poke: not supported on ui sender")
}

func (u *uiSender) Like(ctx context.Context, req model.LikeRequest) (model.LikeResult, error) {
	return model.LikeResult{}, fmt.Errorf("like: not supported on ui sender")
}

func (u *uiSender) ReplyTarget(id int32) (int64, bool) { return 0, false }

func (u *uiSender) Friends(ctx context.Context) ([]model.Friend, error) {
	return nil, fmt.Errorf("friends: not supported on ui sender")
}

func (u *uiSender) Groups(ctx context.Context, force bool) ([]model.Group, error) {
	return nil, fmt.Errorf("groups: not supported on ui sender")
}

func (u *uiSender) GroupMembers(ctx context.Context, groupID int64, force bool) ([]model.GroupMember, error) {
	return nil, fmt.Errorf("group members: not supported on ui sender")
}

func (u *uiSender) GroupMember(ctx context.Context, groupID, userID int64, force bool) (model.GroupMember, error) {
	return model.GroupMember{}, fmt.Errorf("group member: not supported on ui sender")
}

func (u *uiSender) KickMember(ctx context.Context, groupID, userID int64, rejectAdd bool) error {
	return fmt.Errorf("kick: not supported on a ui sender")
}

func (u *uiSender) BanMember(ctx context.Context, groupID, userID int64, durationSec int32) error {
	return fmt.Errorf("ban: not supported on a ui sender")
}

func (u *uiSender) WholeBan(ctx context.Context, groupID int64, enable bool) error {
	return fmt.Errorf("whole ban: not supported on a ui sender")
}

func (u *uiSender) RenameGroup(ctx context.Context, groupID int64, name string) error {
	return fmt.Errorf("rename group: not supported on a ui sender")
}

func (u *uiSender) SetGroupAdmin(ctx context.Context, groupID, userID int64, enable bool) error {
	return fmt.Errorf("set admin: not supported on a ui sender")
}

func (u *uiSender) LeaveGroup(ctx context.Context, groupID int64, dismiss bool) error {
	return fmt.Errorf("leave group: not supported on a ui sender")
}

func (u *uiSender) HandleGroupRequest(ctx context.Context, flag string, approve bool, reason string) error {
	return fmt.Errorf("group request: not supported on a ui sender")
}

func (u *uiSender) SetMemberCard(ctx context.Context, groupID, userID int64, card string) error {
	return fmt.Errorf("set card: not supported on ui sender")
}

func (u *uiSender) History(ctx context.Context, groupID int64, count int) ([]model.Event, error) {
	return nil, fmt.Errorf("history: not supported on ui sender")
}

func (u *uiSender) HistoryPrivate(ctx context.Context, userID int64, count int) ([]model.Event, error) {
	return nil, fmt.Errorf("history: not supported on ui sender")
}

func (u *uiSender) Healthy() bool { return true }

func (u *uiSender) Describe() string { return "uia-send:" + u.script }

func elementsText(elems []model.Element) string {
	var b strings.Builder
	for _, el := range elems {
		if el.Type == model.ElemText {
			b.WriteString(el.Text)
		}
	}
	return b.String()
}

func (u *uiSender) UserNick(ctx context.Context, uin int64) (string, error) { return "", nil } // ui sender
