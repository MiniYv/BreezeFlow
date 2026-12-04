package protocol

import (
	"encoding/json"
	"fmt"
	"time"

	"obrt/internal/model"
	"obrt/internal/protocol/wire"
)

const (
	OpSendMessage   = "send_message"
	OpDeleteMessage = "delete_message"
	OpPing          = "ping"
)

type commandBody struct {
	Op         string          `json:"op"`
	Session    commandSession  `json:"session"`
	Segments   []commandElem   `json:"segments,omitempty"`
	AutoEscape bool            `json:"autoEscape,omitempty"`
	Seq        int64           `json:"seq,omitempty"`
	Extra      json.RawMessage `json:"extra,omitempty"`
}

type commandSession struct {
	GroupID     int64 `json:"groupId,omitempty"`
	PeerID      int64 `json:"peerId,omitempty"`
	TempGroupID int64 `json:"tempGroupId,omitempty"`
}

type commandElem struct {
	Type string `json:"type"`
	Text     string `json:"text,omitempty"`
	UIN      int64  `json:"uin,omitempty"`
	FaceID   int64  `json:"id,omitempty"`
	Seq      int64  `json:"seq,omitempty"`
	MessageID int32 `json:"messageId,omitempty"`
	URL      string `json:"url,omitempty"`
	FileID   string `json:"fileId,omitempty"`
	Name     string `json:"fileName,omitempty"`
	Size     int64  `json:"size,omitempty"`
	Summary  string `json:"summary,omitempty"`
	EmojiID  string `json:"emojiId,omitempty"`
	Prompt   string `json:"prompt,omitempty"`
}

func EncodeCommand(id, op string, body commandBody) ([]byte, error) {
	body.Op = op
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("protocol: encode command body: %w", err)
	}
	f := wire.Frame{V: wire.Version, T: wire.TCommand, ID: id, TS: time.Now().UnixMilli(), Body: raw}
	return wire.MarshalFrame(f)
}

func EncodeSend(id string, req model.SendRequest) ([]byte, error) {
	body := commandBody{
		Session: commandSession{GroupID: req.GroupID, PeerID: req.PeerID, TempGroupID: req.TempGroupID},
		AutoEscape: req.AutoEscape,
	}
	for _, el := range req.Elements {
		body.Segments = append(body.Segments, commandElem{
			Type: string(el.Type), Text: el.Text, UIN: el.UIN, FaceID: el.FaceID,
			Seq: el.ReplySeq, MessageID: el.ReplyMsgID, URL: el.URL, FileID: el.FileID,
			Name: el.Name, Size: el.Size, Summary: el.Summary, EmojiID: el.EmojiID,
			Prompt: el.Text,
		})
	}
	return EncodeCommand(id, OpSendMessage, body)
}

func EncodeDelete(id string, req model.DeleteRequest) ([]byte, error) {
	body := commandBody{
		Session: commandSession{GroupID: req.GroupID, PeerID: req.PeerID},
		Seq:     req.Seq,
	}
	return EncodeCommand(id, OpDeleteMessage, body)
}

type AckResult struct {
	ID     string
	OK     bool
	Code   int
	Reason string
	Data   json.RawMessage
}

type sendAckData struct {
	MessageID int32 `json:"messageId"`
	Seq       int64 `json:"seq"`
}

func ParseAck(raw []byte) (AckResult, error) {
	f, err := wire.Parse(raw)
	if err != nil {
		return AckResult{}, fmt.Errorf("protocol: ack frame: %w", err)
	}
	if f.T != wire.TAck {
		return AckResult{}, fmt.Errorf("protocol: expected ack, got %q", f.T)
	}
	var body wire.Ack
	if e := json.Unmarshal(f.Body, &body); e != nil {
		return AckResult{}, fmt.Errorf("protocol: ack body: %w", e)
	}
	return AckResult{ID: f.ID, OK: body.OK, Code: body.Code, Reason: body.Reason, Data: body.Data}, nil
}

func DecodeSendAck(data json.RawMessage) (model.SendResult, error) {
	var d sendAckData
	if err := json.Unmarshal(data, &d); err != nil {
		return model.SendResult{}, fmt.Errorf("protocol: send ack data: %w", err)
	}
	return model.SendResult{MessageID: d.MessageID, Seq: d.Seq}, nil
}
