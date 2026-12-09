package qq

import (
	"context"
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

// SendCustomForward stages authored nodes through QQ's normal message path.
func (s *Service) SendCustomForward(ctx context.Context, peer Peer, nodes []CustomForwardNode, selfUIN int64) (ForwardCard, error) {
	return s.StageCustomForward(ctx, peer, nodes, selfUIN)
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
			identity, _ := json.Marshal([]any{elem.Text.AtType, elem.Text.AtUID, elem.Text.AtNTUID, elem.Text.Content})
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
	default:
		return ""
	}
}

func (s *Service) recentStageRows(ctx context.Context, peerUID string, count int) ([]stagedMessage, error) {
	raw, err := s.RecentRaw(ctx, ChatPrivate, peerUID, count)
	if err != nil {
		return nil, err
	}
	var rows []stagedMessage
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, err
	}
	return rows, nil
}

func (s *Service) findStagedMessage(ctx context.Context, selfUID, want string, before, used map[string]struct{}) (string, error) {
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		rows, err := s.recentStageRows(ctx, selfUID, 30)
		if err == nil {
			for i := len(rows) - 1; i >= 0; i-- {
				row := rows[i]
				if row.MsgID == "" || row.SenderUID != selfUID || row.SendType != 1 || row.SendStatus != 2 {
					continue
				}
				if _, exists := before[row.MsgID]; exists {
					continue
				}
				if _, exists := used[row.MsgID]; exists || stagedMessageKey(row) != want {
					continue
				}
				return row.MsgID, nil
			}
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
	return "", fmt.Errorf("staged forward message did not appear")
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
	for i, id := range msgIDs {
		var reply struct {
			Result  *int            `json:"result"`
			ErrMsg  string          `json:"errMsg"`
			MsgList []stagedMessage `json:"msgList"`
		}
		if err := s.Call("messageById", src.ChatType, src.PeerUID, id).Do(ctx, &reply); err != nil {
			return ForwardCard{}, fmt.Errorf("read source message %s: %w", id, err)
		}
		if reply.Result == nil || *reply.Result != 0 {
			return ForwardCard{}, fmt.Errorf("read source message %s failed: %s", id, reply.ErrMsg)
		}
		for _, row := range reply.MsgList {
			if row.MsgID == id {
				expected[i] = stagedMessageKey(row)
				break
			}
		}
		if expected[i] == "" {
			return ForwardCard{}, fmt.Errorf("cannot verify source message %s before forward: missing or unsupported content", id)
		}
	}
	baselineRows, err := s.recentDestinationRows(ctx, dst, 50)
	if err != nil {
		return ForwardCard{}, fmt.Errorf("read destination before forward: %w", err)
	}
	baseline := make(map[string]struct{}, len(baselineRows))
	for _, row := range baselineRows {
		baseline[row.MsgID] = struct{}{}
	}
	return s.sendForwardConfirmed(ctx, dst, src, msgIDs, names, metas, baseline, selfUID, expected)
}

func (s *Service) sendForwardConfirmed(ctx context.Context, dst, src Peer, ids, names []string, metas []map[string]any, baseline map[string]struct{}, selfUID string, expected []string) (ForwardCard, error) {
	callCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		result <- s.MultiForwardMsgWithComment(callCtx, dst, src, ids, names, metas)
	}()
	card, err := s.waitForwardCard(ctx, dst, baseline, selfUID, expected)
	if err == nil {
		return card, nil
	}
	select {
	case callErr := <-result:
		if callErr != nil {
			return ForwardCard{}, fmt.Errorf("native forward failed: %v; card reconciliation failed: %w", callErr, err)
		}
	default:
	}
	return ForwardCard{}, err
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
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var expansionErr error
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		rows, err := s.recentDestinationRows(ctx, dst, 50)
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
		select {
		case <-ctx.Done():
			return ForwardCard{}, ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
	if expansionErr != nil {
		return ForwardCard{}, expansionErr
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
	baselineStageRows, err := s.recentStageRows(ctx, selfUID, 50)
	if err != nil {
		return ForwardCard{}, fmt.Errorf("read staging conversation before send: %w", err)
	}
	before := make(map[string]struct{}, len(baselineStageRows))
	for _, row := range baselineStageRows {
		before[row.MsgID] = struct{}{}
	}
	baselineRows, err := s.recentDestinationRows(ctx, dst, 50)
	if err != nil {
		return ForwardCard{}, fmt.Errorf("read destination before staging: %w", err)
	}
	baseline := make(map[string]struct{}, len(baselineRows))
	for _, row := range baselineRows {
		baseline[row.MsgID] = struct{}{}
	}
	// Keep staging messages in the private self-chat; only the final card reaches the destination.
	used := make(map[string]struct{}, len(nodes))
	ids := make([]string, 0, len(nodes))
	names := make([]string, 0, len(nodes))
	for i, node := range nodes {
		elems := builtNodes[i]
		key := nativeElementKey(elems)
		_, sendErr := s.SendElements(ctx, ChatPrivate, selfUID, elems)
		lookupCtx := ctx
		var cancel context.CancelFunc
		if sendErr != nil {
			// QQ can commit a media send while its JS promise is still pending.
			// Reconcile the self-chat before reporting failure or sending again.
			lookupCtx, cancel = context.WithTimeout(context.Background(), 20*time.Second)
		}
		id, err := s.findStagedMessage(lookupCtx, selfUID, key, before, used)
		if cancel != nil {
			cancel()
		}
		if err != nil {
			if sendErr != nil {
				return ForwardCard{}, fmt.Errorf("send staging message: %w", sendErr)
			}
			return ForwardCard{}, err
		}
		used[id] = struct{}{}
		ids = append(ids, id)
		names = append(names, node.Nickname)
	}

	expected := make([]string, len(builtNodes))
	for i := range builtNodes {
		expected[i] = nativeElementKey(builtNodes[i])
	}
	return s.sendForwardConfirmed(ctx, dst, Peer{ChatType: ChatPrivate, PeerUID: selfUID}, ids, names, make([]map[string]any, len(ids)), baseline, selfUID, expected)
}
