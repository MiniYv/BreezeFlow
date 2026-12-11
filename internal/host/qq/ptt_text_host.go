package qq

// ptt_text_host.go — voice-to-text transcription over QQ's pttTrans SSO.

import (
	"context"
	"fmt"
)

// PttTransInput is a resolved voice message, ready for the ptt transcription
// request. The manager layer fills it from the runtime message store; the
// service only drives the SSO call. MD5Hex must be the 32-char lowercase hex
// string QQ expects (the raw 16 bytes are rejected with errCode -1079).
type PttTransInput struct {
	IsGroup   bool
	MsgID     string // server message id, decimal
	SenderUin int64
	PeerUin   int64  // group uin for a group, receiver (self) uin for c2c
	MD5Hex    string // 32-char lowercase hex
	Duration  int64
	Size      int64
	Format    int64
	UUID      string
	FileID    int64 // group ptt numeric file id, 0 when unknown
}

// PttText asks QQ to transcribe one voice message by runtime id. The runtime id
// to server id mapping lives in the manager store, which the service does not
// own, so this method cannot resolve messageID on its own. It reports that
// clearly; the resolved transcription path is PttTrans.
func (s *Service) PttText(ctx context.Context, messageID int64) (string, error) {
	return "", fmt.Errorf("ptt text: runtime message %d is not resolvable at the service layer", messageID)
}

// PttTrans sends the ptt transcription SSO request and returns the recognised
// text. An empty text with result 0 means the server is still transcribing and
// the result will arrive asynchronously; that is reported as an error here
// because the caller expects the text inline.
func (s *Service) PttTrans(ctx context.Context, in PttTransInput) (string, error) {
	if in.MsgID == "" {
		return "", fmt.Errorf("ptt text: msgId is required")
	}
	args := map[string]any{
		"isGroup":   in.IsGroup,
		"msgId":     in.MsgID,
		"senderUin": in.SenderUin,
		"peerUin":   in.PeerUin,
		"md5Hex":    in.MD5Hex,
		"duration":  in.Duration,
		"size":      in.Size,
		"format":    in.Format,
		"uuid":      in.UUID,
		"fileId":    in.FileID,
	}
	var out struct {
		Result int    `json:"result"`
		ErrMsg string `json:"errMsg"`
		Text   string `json:"text"`
	}
	if err := s.Call("pttText", args).Do(ctx, &out); err != nil {
		return "", err
	}
	if out.Result != 0 {
		return "", fmt.Errorf("ptt text: result=%d %s", out.Result, out.ErrMsg)
	}
	if out.Text == "" {
		return "", fmt.Errorf("ptt text: transcription pending, no inline text")
	}
	return out.Text, nil
}
