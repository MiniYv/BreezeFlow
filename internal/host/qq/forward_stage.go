package qq

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// CustomForwardNode is staged through QQ's normal message path.
type CustomForwardNode struct {
	UserID   int64
	Nickname string
	Content  []OutElement
}

// ForwardCard identifies a native-built card accepted by QQ.
type ForwardCard struct {
	ServerMsgID string
	Seq         int64
	Time        int64
	Resid       string
	Summary     string
}

// forwardRecentCount bounds the "before" baseline and the poll window for the
// forward card. The new card lands at the top of the recent list, so a small
// count is enough to tell it apart from pre-forward history; it keeps each
// recentMsgs serialization (the slow part) short.
const forwardRecentCount = 20

// SendCustomForward stages authored nodes through QQ's normal message path.
func (s *Service) SendCustomForward(ctx context.Context, peer Peer, nodes []CustomForwardNode, selfUIN int64) (ForwardCard, error) {
	return s.StageCustomForward(ctx, peer, nodes, selfUIN)
}

// SendCustomForwardPreview is SendCustomForward with optional card preview text.
func (s *Service) SendCustomForwardPreview(ctx context.Context, peer Peer, nodes []CustomForwardNode, selfUIN int64, preview ForwardPreview) (ForwardCard, error) {
	return s.StageCustomForwardPreview(ctx, peer, nodes, selfUIN, preview)
}

type stagedText struct {
	Content string `json:"content"`
	AtType  int    `json:"atType"`
	AtUID   string `json:"atUid"`
	AtNTUID string `json:"atNtUid"`
}

type stagedElement struct {
	Text *stagedText `json:"textElement"`
	Face *struct {
		Index int64 `json:"faceIndex"`
	} `json:"faceElement"`
	Pic *struct {
		MD5      string `json:"md5HexStr"`
		FileName string `json:"fileName"`
	} `json:"picElement"`
	Ptt *struct {
		MD5      string `json:"md5HexStr"`
		FileName string `json:"fileName"`
	} `json:"pttElement"`
	Video *struct {
		MD5      string `json:"videoMd5"`
		MD5Hex   string `json:"md5HexStr"`
		FileName string `json:"fileName"`
	} `json:"videoElement"`
	File *struct {
		MD5      string `json:"fileMd5"`
		MD5Hex   string `json:"md5HexStr"`
		FileName string `json:"fileName"`
	} `json:"fileElement"`
	Ark *struct {
		BytesData string `json:"bytesData"`
	} `json:"arkElement"`
	// Reply identity is the target server id; QQ rewrites the quoted text.
	Reply *struct {
		SourceMsgID string `json:"sourceMsgIdInRecords"`
	} `json:"replyElement"`
	MarketFace *struct {
		EmojiID string `json:"emojiId"`
	} `json:"marketFaceElement"`
	CustomFace *struct {
		MD5      faceMD5 `json:"md5"`
		FilePath string  `json:"filePath"`
	} `json:"customFaceElement"`
}

// faceMD5 normalizes QQ's md5 field, which is hex, base64 (Go []byte JSON),
// or a raw byte array, to lowercase hex.
type faceMD5 string

func normalizeFaceMD5(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if len(s) == 32 {
		if _, err := hex.DecodeString(s); err == nil {
			return strings.ToLower(s)
		}
	}
	if b, err := base64.StdEncoding.DecodeString(s); err == nil && len(b) == 16 {
		return hex.EncodeToString(b)
	}
	if b, err := base64.RawStdEncoding.DecodeString(s); err == nil && len(b) == 16 {
		return hex.EncodeToString(b)
	}
	return strings.ToLower(s)
}

func (m *faceMD5) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err == nil {
		*m = faceMD5(normalizeFaceMD5(s))
		return nil
	}
	var b []byte
	if err := json.Unmarshal(data, &b); err == nil {
		*m = faceMD5(hex.EncodeToString(b))
		return nil
	}
	*m = ""
	return nil
}

type stagedMessage struct {
	MsgID      string          `json:"msgId"`
	SenderUID  string          `json:"senderUid"`
	SendType   int             `json:"sendType"`
	SendStatus int             `json:"sendStatus"`
	MsgType    int             `json:"msgType"`
	MsgSeq     string          `json:"msgSeq"`
	MsgTime    string          `json:"msgTime"`
	SenderUin  string          `json:"senderUin"`
	ChatType   int             `json:"chatType"`
	PeerUID    string          `json:"peerUid"`
	Elements   []stagedElement `json:"elements"`
}

func mediaKey(hash, fileName string) string {
	key := strings.TrimSpace(hash)
	if key == "" {
		key = strings.TrimSpace(fileName)
	}
	if key == "" {
		return ""
	}
	return strings.ToLower(filepath.Base(strings.ReplaceAll(key, "\\", "/")))
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func stagedMessageKey(msg stagedMessage) string {
	var b strings.Builder
	for _, elem := range msg.Elements {
		key := stagedElementRecordKey(elem)
		if key == "" {
			return ""
		}
		b.WriteString(key)
		b.WriteByte('\x00')
	}
	return b.String()
}

func nativeElementKey(elems []map[string]any) string {
	var b strings.Builder
	for _, raw := range elems {
		encoded, err := json.Marshal(raw)
		if err != nil {
			return ""
		}
		var elem stagedElement
		if json.Unmarshal(encoded, &elem) != nil {
			return ""
		}
		key := stagedElementRecordKey(elem)
		if key == "" || key == "I:" || key == "R:" || key == "V:" || key == "L::" {
			return ""
		}
		b.WriteString(key)
		b.WriteByte('\x00')
	}
	return b.String()
}

func stagedElementRecordKey(elem stagedElement) string {
	switch {
	case elem.Text != nil:
		if elem.Text.AtType != 0 {
			// @all has no stable target: QQ writes atUid "0" while we send "all".
			if elem.Text.AtType == atTypeAll {
				return "A:[1]"
			}
			// QQ rewrites at content to the display name on echo; target fields identify it.
			identity, _ := json.Marshal([]any{elem.Text.AtType, elem.Text.AtUID, elem.Text.AtNTUID})
			return "A:" + string(identity)
		}
		return "T:" + elem.Text.Content
	case elem.Face != nil:
		return "F:" + strconv.FormatInt(elem.Face.Index, 10)
	case elem.Pic != nil:
		return "I:" + mediaKey(elem.Pic.MD5, elem.Pic.FileName)
	case elem.Ptt != nil:
		return "R:" + mediaKey(elem.Ptt.MD5, elem.Ptt.FileName)
	case elem.Video != nil:
		return "V:" + mediaKey(firstNonEmpty(elem.Video.MD5, elem.Video.MD5Hex), elem.Video.FileName)
	case elem.File != nil:
		return "L:" + mediaKey(firstNonEmpty(elem.File.MD5, elem.File.MD5Hex), elem.File.FileName) + ":" + elem.File.FileName
	case elem.Ark != nil:
		var card struct {
			App  string `json:"app"`
			Meta struct {
				Detail struct {
					Resid string `json:"resid"`
				} `json:"detail"`
			} `json:"meta"`
		}
		if json.Unmarshal([]byte(elem.Ark.BytesData), &card) == nil && card.App == "com.tencent.multimsg" && card.Meta.Detail.Resid != "" {
			return "M:" + card.Meta.Detail.Resid
		}
		return ""
	case elem.Reply != nil:
		if elem.Reply.SourceMsgID == "" {
			return ""
		}
		return "P:" + elem.Reply.SourceMsgID
	case elem.MarketFace != nil:
		id := strings.ToLower(strings.TrimSpace(elem.MarketFace.EmojiID))
		if id == "" {
			return ""
		}
		return "MF:" + id
	case elem.CustomFace != nil:
		md5 := string(elem.CustomFace.MD5)
		if md5 == "" {
			return ""
		}
		return "CF:" + md5
	default:
		return ""
	}
}

func (s *Service) recentDestinationRows(ctx context.Context, dst Peer, count int) ([]stagedMessage, error) {
	raw, err := s.RecentRaw(ctx, dst.ChatType, dst.PeerUID, count)
	if err != nil {
		return nil, err
	}
	var rows []stagedMessage
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, err
	}
	return rows, nil
}

func nativeForwardCard(row stagedMessage) (ForwardCard, bool) {
	if row.MsgID == "" || row.MsgType != 11 {
		return ForwardCard{}, false
	}
	for _, elem := range row.Elements {
		if elem.Ark == nil || elem.Ark.BytesData == "" {
			continue
		}
		var card struct {
			App  string `json:"app"`
			Meta struct {
				Detail struct {
					Resid   string `json:"resid"`
					Summary string `json:"summary"`
				} `json:"detail"`
			} `json:"meta"`
		}
		if json.Unmarshal([]byte(elem.Ark.BytesData), &card) != nil || card.App != "com.tencent.multimsg" || card.Meta.Detail.Resid == "" {
			continue
		}
		seq, _ := strconv.ParseInt(row.MsgSeq, 10, 64)
		unix, _ := strconv.ParseInt(row.MsgTime, 10, 64)
		return ForwardCard{ServerMsgID: row.MsgID, Seq: seq, Time: unix, Resid: card.Meta.Detail.Resid, Summary: card.Meta.Detail.Summary}, true
	}
	return ForwardCard{}, false
}

// ForwardExisting sends existing server messages and waits for the real card.
func (s *Service) ForwardExisting(ctx context.Context, dst Peer, src Peer, msgIDs []string, names []string, metas []map[string]any, selfUIN int64) (ForwardCard, error) {
	return s.ForwardExistingPreview(ctx, dst, src, msgIDs, names, metas, selfUIN, ForwardPreview{})
}

// ForwardExistingPreview forwards existing messages and honors preview overrides
// by uploading the nodes itself and sending a custom ARK card.
func (s *Service) ForwardExistingPreview(ctx context.Context, dst Peer, src Peer, msgIDs []string, names []string, metas []map[string]any, selfUIN int64, preview ForwardPreview) (ForwardCard, error) {
	s.forwardMu.Lock()
	defer s.forwardMu.Unlock()
	selfUID, err := s.ResolveUID(strconv.FormatInt(selfUIN, 10))
	if err != nil {
		return ForwardCard{}, fmt.Errorf("resolve forward sender: %w", err)
	}
	if len(msgIDs) == 0 || len(msgIDs) != len(names) || len(metas) != len(msgIDs) {
		return ForwardCard{}, fmt.Errorf("invalid existing forward info")
	}
	if dst.ChatType == ChatPrivate && isDigits(dst.PeerUID) {
		dst.PeerUID, err = s.ResolveUID(dst.PeerUID)
		if err != nil {
			return ForwardCard{}, fmt.Errorf("resolve forward destination: %w", err)
		}
	}
	if src.ChatType == ChatPrivate && isDigits(src.PeerUID) {
		src.PeerUID, err = s.ResolveUID(src.PeerUID)
		if err != nil {
			return ForwardCard{}, fmt.Errorf("resolve forward source: %w", err)
		}
	}
	expected := make([]string, len(msgIDs))
	rawRows := make([]map[string]any, len(msgIDs))
	for i, id := range msgIDs {
		var reply struct {
			Result  *int              `json:"result"`
			ErrMsg  string            `json:"errMsg"`
			MsgList []json.RawMessage `json:"msgList"`
		}
		if err := s.Call("messageById", src.ChatType, src.PeerUID, id).Do(ctx, &reply); err != nil {
			return ForwardCard{}, fmt.Errorf("read source message %s: %w", id, err)
		}
		if reply.Result == nil || *reply.Result != 0 {
			return ForwardCard{}, fmt.Errorf("read source message %s failed: %s", id, reply.ErrMsg)
		}
		for _, rawRow := range reply.MsgList {
			var row stagedMessage
			if json.Unmarshal(rawRow, &row) != nil || row.MsgID != id {
				continue
			}
			expected[i] = stagedMessageKey(row)
			var generic map[string]any
			if json.Unmarshal(rawRow, &generic) == nil {
				rawRows[i] = generic
			}
			break
		}
		if expected[i] == "" {
			return ForwardCard{}, fmt.Errorf("cannot verify source message %s before forward: missing or unsupported content", id)
		}
	}
	baselineRows, err := s.recentDestinationRows(ctx, dst, forwardRecentCount)
	if err != nil {
		return ForwardCard{}, fmt.Errorf("read destination before forward: %w", err)
	}
	baseline := make(map[string]struct{}, len(baselineRows))
	for _, row := range baselineRows {
		baseline[row.MsgID] = struct{}{}
	}
	if !preview.Empty() {
		nodes := make([]longMsgNode, len(msgIDs))
		for i, id := range msgIDs {
			uid := int64(0)
			name := names[i]
			if rawRows[i] != nil {
				uid = rawInt(rawRows[i], "senderUin")
				if name == "" {
					name = rawStr(rawRows[i], "sendMemberName")
				}
				if name == "" {
					name = rawStr(rawRows[i], "sendNickName")
				}
			}
			if name == "" {
				name = id
			}
			if rawRows[i] == nil {
				return ForwardCard{}, fmt.Errorf("source message %s content is unavailable for preview", id)
			}
			nodes[i] = previewNode(uid, name, rawRows[i])
		}
		return s.sendPreviewOverride(ctx, dst, src, msgIDs, names, metas, baseline, selfUID, selfUIN, expected, nodes, preview)
	}
	return s.sendForwardConfirmed(ctx, dst, src, msgIDs, names, metas, baseline, selfUID, expected)
}

// sendPreviewOverride mints a destination-namespace resid and sends the custom
// ARK. Native forward is the only reliable resid source: the manual long-msg
// upload returns an empty body through the JS bridge. A private target stages
// invisibly into the self chat; a group target stages into the group itself.
func (s *Service) sendPreviewOverride(ctx context.Context, dst Peer, src Peer, ids []string, names []string, metas []map[string]any, baseline map[string]struct{}, selfUID string, selfUIN int64, expected []string, nodes []longMsgNode, preview ForwardPreview) (ForwardCard, error) {
	staging := dst
	if dst.ChatType == ChatPrivate {
		staging = Peer{ChatType: ChatPrivate, PeerUID: selfUID}
	}
	if resid, err := s.stageForwardResid(ctx, staging, src, ids, names, metas, selfUID, expected); err == nil {
		if s.log != nil {
			s.log.Infof("forward preview resid from native forward %q (staging=%d/%s)", resid, staging.ChatType, staging.PeerUID)
		}
		return s.sendPreviewCardWithResid(ctx, dst, baseline, selfUID, expected, resid, nodes, preview)
	} else if s.log != nil {
		s.log.Warnf("native forward resid unavailable: %v", err)
	}
	if resid, err := s.uploadLongMsg(ctx, dst, selfUID, selfUIN, nodes); err == nil {
		if s.log != nil {
			s.log.Infof("forward preview resid from direct upload %q", resid)
		}
		return s.sendPreviewCardWithResid(ctx, dst, baseline, selfUID, expected, resid, nodes, preview)
	} else if s.log != nil {
		s.log.Warnf("direct long-msg upload unavailable: %v", err)
	}
	return ForwardCard{}, fmt.Errorf("forward preview override unavailable")
}

func (s *Service) sendForwardConfirmed(ctx context.Context, dst, src Peer, ids, names []string, metas []map[string]any, baseline map[string]struct{}, selfUID string, expected []string) (ForwardCard, error) {
	callCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		result <- s.MultiForwardMsgWithComment(callCtx, dst, src, ids, names, metas)
	}()
	return s.waitForwardCardWithCall(ctx, dst, baseline, selfUID, expected, result)
}

func forwardExpansionError(rows []stagedMessage, expected []string) error {
	if len(rows) == 0 || len(rows) != len(expected) {
		return fmt.Errorf("expanded forward has %d nodes, want %d", len(rows), len(expected))
	}
	for i, row := range rows {
		if len(row.Elements) == 0 {
			return fmt.Errorf("expanded forward node %d contains no message segments", i)
		}
		if expected[i] != "" && stagedMessageKey(row) != expected[i] {
			return fmt.Errorf("expanded forward node %d changed message segment types or content", i)
		}
	}
	return nil
}

func forwardExpansionMatches(rows []stagedMessage, expected []string) bool {
	return forwardExpansionError(rows, expected) == nil
}

func (s *Service) waitForwardCard(ctx context.Context, dst Peer, before map[string]struct{}, selfUID string, expected []string) (ForwardCard, error) {
	return s.waitForwardCardWithCall(ctx, dst, before, selfUID, expected, nil)
}

// waitForwardCardWithCall also watches the native send result so a rejected or
// timed-out forward fails promptly instead of polling the whole window. A card
// seen in the conversation is still validated before being accepted.
func (s *Service) waitForwardCardWithCall(ctx context.Context, dst Peer, before map[string]struct{}, selfUID string, expected []string, callDone <-chan error) (ForwardCard, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var expansionErr error
	var callErr error
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		rows, err := s.recentDestinationRows(ctx, dst, forwardRecentCount)
		if err == nil {
			for i := len(rows) - 1; i >= 0; i-- {
				if _, exists := before[rows[i].MsgID]; exists {
					continue
				}
				if rows[i].SenderUID != selfUID || rows[i].SendStatus != 2 {
					continue
				}
				if card, ok := nativeForwardCard(rows[i]); ok {
					raw, fetchErr := s.FetchMultiMsg(ctx, dst.ChatType, dst.PeerUID, card.ServerMsgID, card.ServerMsgID)
					var nodes []stagedMessage
					if fetchErr == nil {
						if decodeErr := json.Unmarshal(raw, &nodes); decodeErr != nil {
							expansionErr = fmt.Errorf("forward card %s expansion is invalid: %w", card.ServerMsgID, decodeErr)
						} else if contentErr := forwardExpansionError(nodes, expected); contentErr != nil {
							expansionErr = fmt.Errorf("forward card %s is incomplete: %w", card.ServerMsgID, contentErr)
						} else {
							return card, nil
						}
					} else {
						expansionErr = fmt.Errorf("forward card %s could not be expanded: %w", card.ServerMsgID, fetchErr)
					}
				}
			}
		}
		if callErr != nil {
			if expansionErr != nil {
				return ForwardCard{}, fmt.Errorf("native forward failed: %v; card reconciliation failed: %w", callErr, expansionErr)
			}
			return ForwardCard{}, fmt.Errorf("native forward failed: %v", callErr)
		}
		timer := time.NewTimer(300 * time.Millisecond)
		if callDone == nil {
			select {
			case <-ctx.Done():
				timer.Stop()
				return ForwardCard{}, ctx.Err()
			case <-timer.C:
			}
			continue
		}
		select {
		case <-ctx.Done():
			timer.Stop()
			return ForwardCard{}, ctx.Err()
		case err := <-callDone:
			timer.Stop()
			callDone = nil
			callErr = err
		case <-timer.C:
		}
	}
	if expansionErr != nil {
		return ForwardCard{}, expansionErr
	}
	if callErr != nil {
		return ForwardCard{}, fmt.Errorf("native forward failed: %v", callErr)
	}
	return ForwardCard{}, fmt.Errorf("QQ native forward returned success but no card with resid appeared")
}

func validateCustomForwardNodes(nodes []CustomForwardNode, selfUIN int64) error {
	if len(nodes) == 0 {
		return fmt.Errorf("empty custom forward nodes")
	}
	for i, node := range nodes {
		if node.UserID != selfUIN {
			return fmt.Errorf("custom forward node %d author %d is not the logged-in account %d", i, node.UserID, selfUIN)
		}
		if len(node.Content) == 0 {
			return fmt.Errorf("custom forward node %d is empty", i)
		}
		for _, elem := range node.Content {
			switch elem.Type {
			case "text", "at", "face", "image":
			case "file", "video", "record":
				if len(node.Content) != 1 {
					return fmt.Errorf("custom forward node %d: %s must be a separate node in the same forward card; QQ may hide other segments in this combination", i, elem.Type)
				}
			default:
				return fmt.Errorf("custom forward node %d: unsupported segment %q", i, elem.Type)
			}
		}
	}
	return nil
}

// StageCustomForward uploads nodes privately and accepts only a fully expanded card.
func (s *Service) StageCustomForward(ctx context.Context, dst Peer, nodes []CustomForwardNode, selfUIN int64) (ForwardCard, error) {
	return s.StageCustomForwardPreview(ctx, dst, nodes, selfUIN, ForwardPreview{})
}

// StageCustomForwardPreview is StageCustomForward with optional preview text.
func (s *Service) StageCustomForwardPreview(ctx context.Context, dst Peer, nodes []CustomForwardNode, selfUIN int64, preview ForwardPreview) (ForwardCard, error) {
	s.forwardMu.Lock()
	defer s.forwardMu.Unlock()
	if err := validateCustomForwardNodes(nodes, selfUIN); err != nil {
		return ForwardCard{}, err
	}
	builtNodes := make([][]map[string]any, len(nodes))
	for i, node := range nodes {
		elems, err := s.BuildElements(node.Content, nil)
		if err != nil {
			return ForwardCard{}, fmt.Errorf("build custom forward node %d: %w", i, err)
		}
		if nativeElementKey(elems) == "" {
			return ForwardCard{}, fmt.Errorf("custom forward node %d contains an unidentifiable element", i)
		}
		builtNodes[i] = elems
	}
	selfUID := s.SelfUIDCached(selfUIN)
	if selfUID == "" {
		var err error
		selfUID, err = s.ResolveUID(strconv.FormatInt(selfUIN, 10))
		if err != nil {
			return ForwardCard{}, fmt.Errorf("resolve staging account: %w", err)
		}
	}
	if dst.ChatType == ChatPrivate && isDigits(dst.PeerUID) {
		var err error
		dst.PeerUID, err = s.ResolveUID(dst.PeerUID)
		if err != nil {
			return ForwardCard{}, fmt.Errorf("resolve destination account: %w", err)
		}
	}
	baselineRows, err := s.recentDestinationRows(ctx, dst, forwardRecentCount)
	if err != nil {
		return ForwardCard{}, fmt.Errorf("read destination before staging: %w", err)
	}
	baseline := make(map[string]struct{}, len(baselineRows))
	for _, row := range baselineRows {
		baseline[row.MsgID] = struct{}{}
	}
	// Keep staging messages in the private self-chat; only the final card reaches
	// the destination. SendElements now returns the server id straight from the
	// onAddSendMsg echo, so there is no findStagedMessage recentMsgs poll per node.
	ids := make([]string, 0, len(nodes))
	names := make([]string, 0, len(nodes))
	for i, node := range nodes {
		sent, sendErr := s.SendElements(ctx, ChatPrivate, selfUID, builtNodes[i])
		if sendErr != nil {
			return ForwardCard{}, fmt.Errorf("send staging message: %w", sendErr)
		}
		if sent.ServerMsgID == "" {
			return ForwardCard{}, fmt.Errorf("staged forward message did not return a server id")
		}
		ids = append(ids, sent.ServerMsgID)
		names = append(names, node.Nickname)
	}

	expected := make([]string, len(builtNodes))
	for i := range builtNodes {
		expected[i] = nativeElementKey(builtNodes[i])
	}
	if !preview.Empty() {
		uploadNodes := make([]longMsgNode, len(ids))
		for i, id := range ids {
			raw, err := s.rawMessageByID(ctx, Peer{ChatType: ChatPrivate, PeerUID: selfUID}, id)
			if err != nil {
				return ForwardCard{}, fmt.Errorf("read staged node %d: %w", i, err)
			}
			uploadNodes[i] = previewNode(nodes[i].UserID, nodes[i].Nickname, raw)
		}
		src := Peer{ChatType: ChatPrivate, PeerUID: selfUID}
		return s.sendPreviewOverride(ctx, dst, src, ids, names, make([]map[string]any, len(ids)), baseline, selfUID, selfUIN, expected, uploadNodes, preview)
	}
	return s.sendForwardConfirmed(ctx, dst, Peer{ChatType: ChatPrivate, PeerUID: selfUID}, ids, names, make([]map[string]any, len(ids)), baseline, selfUID, expected)
}
