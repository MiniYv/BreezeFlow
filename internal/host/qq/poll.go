package qq

// poll.go reads messages through the message service instead of waiting for
// notifications.

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// parseNumericID reads a decimal id, returning 0 for uid forms.
func parseNumericID(s string) int64 {
	if s == "" {
		return 0
	}
	if v, err := strconv.ParseInt(s, 10, 64); err == nil {
		return v
	}
	return 0
}

// Peer identifies a conversation.
type Peer struct {
	ChatType int    `json:"chatType"`
	PeerUID  string `json:"peerUid"`
	GuildID  string `json:"guildId"`
	// LastMsgID lets a poll round skip a conversation whose newest message has
	// not changed, which is most of them.
	LastMsgID string `json:"lastMsgId"`
}

// Message is one message as the service reports it.
type Message struct {
	MsgID      string `json:"msgId"`
	MsgSeq     int64  `json:"msgSeq"`
	MsgTime    int64  `json:"msgTime"`
	ChatType   int    `json:"chatType"`
	PeerUID    string `json:"peerUid"`
	SenderUID  string `json:"senderUid"`
	SenderNick string `json:"sendNickName"`
	SenderUin  int64  `json:"senderUin"`
	Text       string `json:"text"`
	// GrayTip is a grayTipElement serialised verbatim. Recall and poke arrive
	// here rather than as text elements, and their own field names are the only
	// reliable way to tell them apart.
	GrayTip string `json:"grayTip"`
}

// pollTimeout bounds one polling exchange. It is deliberately shorter than
// DefaultRPCTimeout: polling is background work and must yield the pipe to a
// caller waiting on a send, rather than holding it until the long timeout.
const pollTimeout = 4 * time.Second

// PollCount is how many messages are read per conversation per round.
const PollCount = 5

// MessagesSince reads the newest messages of one conversation.
//
// queryOrder is false so the reply ends with the newest message, which is what
// makes "already seen" comparison cheap: only the tail has to be examined.
func (s *Service) MessagesSince(peer Peer, count int) ([]Message, error) {
	if count <= 0 {
		count = PollCount
	}
	// The bridge returns QQ's raw reply; shaping it is Go's job. Keeping the
	// element walk out of the JS side is what stops that file from growing into a
	// second implementation of the message model.
	var reply struct {
		MsgList []struct {
			MsgID        string `json:"msgId"`
			MsgSeq       string `json:"msgSeq"`
			MsgTime      string `json:"msgTime"`
			ChatType     int    `json:"chatType"`
			PeerUID      string `json:"peerUid"`
			SenderUID    string `json:"senderUid"`
			SenderUin    string `json:"senderUin"`
			SendNickName string `json:"sendNickName"`
			Elements     []struct {
				Text *struct {
					Content string `json:"content"`
				} `json:"textElement"`
				Gray *json.RawMessage `json:"grayTipElement"`
			} `json:"elements"`
		} `json:"msgList"`
	}
	if err := s.Call("recentMsgs", peer.ChatType, peer.PeerUID, count).Do(context.Background(), &reply); err != nil {
		return nil, err
	}
	out := make([]Message, 0, len(reply.MsgList))
	for _, g := range reply.MsgList {
		m := Message{
			MsgID:      g.MsgID,
			MsgSeq:     parseNumericID(g.MsgSeq),
			MsgTime:    parseNumericID(g.MsgTime),
			ChatType:   g.ChatType,
			PeerUID:    g.PeerUID,
			SenderUID:  g.SenderUID,
			SenderUin:  parseNumericID(g.SenderUin),
			SenderNick: g.SendNickName,
		}
		for _, el := range g.Elements {
			if el.Text != nil {
				m.Text += el.Text.Content
			}
			if el.Gray != nil && m.GrayTip == "" {
				m.GrayTip = string(*el.Gray)
			}
		}
		out = append(out, m)
	}
	return out, nil
}

// MessageTime converts QQ's seconds field to a time.
func MessageTime(sec int64) time.Time { return time.Unix(sec, 0) }

// RecentRaw returns QQ's raw reply for the newest messages of a conversation,
// leaving the element walk to the caller. History needs the full element set,
// which MessagesSince reduces to plain text; keeping this separate avoids
// widening that struct for callers that only want the text.
func (s *Service) RecentRaw(ctx context.Context, chatType int, peerUID string, count int) ([]byte, error) {
	if count <= 0 {
		count = 20
	}
	var reply struct {
		MsgList json.RawMessage `json:"msgList"`
	}
	if err := s.Call("recentMsgs", chatType, peerUID, count).Do(ctx, &reply); err != nil {
		return nil, err
	}
	if len(reply.MsgList) == 0 {
		return []byte("[]"), nil
	}
	return reply.MsgList, nil
}

// HasTransport reports whether the service is attached to a live bridge. A
// detached service cannot issue calls; callers skip the call and keep any
// local logic that does not need the transport.
func (s *Service) HasTransport() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.http != nil
}

// DownloadMedia asks QQ to fetch the original media of one message element.
// It returns when QQ accepted the request; the completed file lands at the
// sourcePath the message record already carries, so completion is observed by
// checking that path, not by this call's reply.
func (s *Service) DownloadMedia(ctx context.Context, msgID string, chatType int, peerUID, elementID string) error {
	if msgID == "" || peerUID == "" || elementID == "" {
		return fmt.Errorf("qq: downloadMedia needs msgId, peerUid and elementId")
	}
	var reply struct {
		Result int    `json:"result"`
		ErrMsg string `json:"errMsg"`
	}
	if err := s.Call("downloadMedia", msgID, chatType, peerUID, elementID).
		Do(ctx, &reply); err != nil {
		return err
	}
	// result 0 is success on this build; anything else is QQ's own error text.
	if reply.Result != 0 && reply.ErrMsg != "" {
		return fmt.Errorf("qq: downloadMedia: %s", reply.ErrMsg)
	}
	return nil
}
// RecallMsg withdraws one of this account's messages.
//
// The service needs the message id the server assigned, which the poll reply
// carries; the runtime keeps those ids so a recall request from a client --
// which only knows the id it was given -- can be translated back.
func (s *Service) RecallMsg(peer Peer, msgID string) error {
	if msgID == "" {
		return fmt.Errorf("empty message id")
	}
	// QQ's declaration takes msgIds as an array; a bare string is accepted by the
	// call and silently does nothing, so the array form is not optional.
	var res struct {
		Result int    `json:"result"`
		ErrMsg string `json:"errMsg"`
	}
	if err := s.Call("recallMsg", peer.ChatType, peer.PeerUID, []string{msgID}).Do(context.Background(), &res); err != nil {
		return err
	}
	if res.Result != 0 {
		return fmt.Errorf("QQ rejected the recall: result=%d %s", res.Result, res.ErrMsg)
	}
	return nil
}

// SendPoke nudges a conversation member.
//
// sendNudge answers {result, errMsg}; -1 means QQ refused (no reason is given),
// so the code has to be checked -- an unchecked call reports success for a poke
// that never left the client.
func (s *Service) SendPoke(ctx context.Context, chatType int, peer, target string) error {
	peer = strings.TrimSpace(peer)
	target = strings.TrimSpace(target)
	if peer == "" || target == "" {
		return fmt.Errorf("poke needs a peer and a target")
	}
	// The answer carries QQ's own result code; surfacing it is what turns a
	// silent no-op into a diagnosable failure.
	var reply struct {
		OK   bool   `json:"ok"`
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Ret  string `json:"ret"`
	}
	if err := s.Call("sendPoke", chatType, peer, target).Do(ctx, &reply); err != nil {
		return err
	}
	if !reply.OK {
		return fmt.Errorf("qq rejected the poke: code=%d %s", reply.Code, reply.Msg)
	}
	return nil
}

// SendLike thumbs up a profile and reports how many likes QQ applied.
//
// The count is applied by one request, not by looping here: QQ charges the daily
// allowance on its side and answers a non-zero result when the allowance is out,
// so a rejected call must not look like ten successful ones.
func (s *Service) SendLike(ctx context.Context, uinOrUID string, times int) (int, error) {
	target := strings.TrimSpace(uinOrUID)
	if target == "" {
		return 0, fmt.Errorf("like needs a target")
	}
	if times <= 0 {
		times = 1
	}
	if !strings.HasPrefix(target, "u_") && isDigits(target) {
		uid, err := s.ResolveUID(target)
		if err != nil {
			return 0, fmt.Errorf("resolve %s: %w", target, err)
		}
		target = uid
	}
	var reply struct {
		Result     int    `json:"result"`
		ErrMsg     string `json:"errMsg"`
		SuccCounts int    `json:"succCounts"`
	}
	if err := s.Call("buddyLike", target, times).Do(ctx, &reply); err != nil {
		return 0, err
	}
	if reply.Result != 0 {
		return 0, fmt.Errorf("QQ rejected the like: result=%d %s", reply.Result, reply.ErrMsg)
	}
	return reply.SuccCounts, nil
}
