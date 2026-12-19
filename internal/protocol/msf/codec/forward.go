package codec

import (
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"obrt/internal/model"
	"obrt/internal/protocol/msf/pb"
)

const (
	ForwardMaxGunzipBytes   = 8 << 20
	ForwardMaxDepth         = 8
	ForwardMaxExpandedNodes = 10000
	ForwardMaxPreviewLen    = 120
	ForwardRootActionCmd    = "MultiMsg"
)

var (
	ErrForwardGunzipLimit = errors.New("forward: gunzip payload exceeds safety limit")
	ErrForwardDepthLimit  = errors.New("forward: nesting depth exceeds safety limit")
	ErrForwardNodeLimit   = errors.New("forward: node budget exceeds safety limit")
	ErrForwardCycle       = errors.New("forward: cyclic reference detected")
)

// ForwardNewsItem is one preview line inside com.tencent.multimsg meta.detail.news.
type ForwardNewsItem struct {
	Text string `json:"text"`
}

// LongMsgAction is one named MultiMsg packet inside a LongMsg payload.
type LongMsgAction struct {
	Command  string
	Messages [][]byte
}

// SendLongMsgRequest represents the wire payload for SsoSendLongMsg.
type SendLongMsgRequest struct {
	ChatType int // 1 = private, 2 = group
	PeerUID  string
	GroupID  int64
	Actions  []LongMsgAction
}

// ForwardNode represents an outbound node in a merged-forward message tree.
type ForwardNode struct {
	UserID   int64
	Nickname string
	Time     int64
	Seq      int64
	Elements []model.Element
	Children []ForwardNode
}

// ForwardBuildOptions configures outbound merged-forward action encoding.
type ForwardBuildOptions struct {
	ChatType           int // 1 = private, 2 = group
	GroupID            int64
	PeerID             int64
	SelfUIN            int64
	SelfNickname       string
	Resolver           UidResolver
	OutboundOpts       OutboundElemOptions
	EncodeExtraSegment func(el model.Element) ([]byte, error)
}

// ExpandedForwardNode represents a decoded node returned by ExpandForwardActions.
type ExpandedForwardNode struct {
	Event    model.Event
	Nickname string
	Children map[int][]ExpandedForwardNode
}

func cleanPreviewInline(raw string) string {
	if raw == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(raw))
	lastSpace := true
	for _, r := range raw {
		if r < 0x20 || r == 0x7f || r == '\r' || r == '\n' || r == '\t' || r == ' ' {
			if !lastSpace {
				b.WriteByte(' ')
				lastSpace = true
			}
			continue
		}
		b.WriteRune(r)
		lastSpace = false
	}
	return strings.TrimSpace(b.String())
}

func containsForbiddenPreviewToken(s string) bool {
	if strings.Contains(s, "[CQ:") {
		return true
	}
	lower := strings.ToLower(s)
	return strings.Contains(lower, "base64:")
}

func isSafePreviewFileName(raw string) bool {
	if raw == "" || utf8.RuneCountInString(raw) > 60 {
		return false
	}
	lower := strings.ToLower(raw)
	for _, prefix := range []string{"base64:", "data:", "http:", "https:", "file:"} {
		if strings.HasPrefix(lower, prefix) {
			return false
		}
	}
	return !containsForbiddenPreviewToken(raw)
}

func truncateRunes(s string, maxRunes int) string {
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	if maxRunes <= 1 {
		return "…"
	}
	var b strings.Builder
	count := 0
	for _, r := range s {
		if count >= maxRunes-1 {
			break
		}
		b.WriteRune(r)
		count++
	}
	b.WriteRune('…')
	return b.String()
}

// SummarizeForwardSegments renders a human-readable single-line preview for
// merged-forward cards without leaking raw CQ codes or base64:// payloads.
func SummarizeForwardSegments(elems []model.Element) string {
	parts := make([]string, 0, len(elems))
	hasReply := false

	for _, el := range elems {
		switch el.Type {
		case model.ElemText:
			txt := cleanPreviewInline(el.Text)
			if txt != "" && !containsForbiddenPreviewToken(txt) {
				parts = append(parts, txt)
			} else if txt != "" {
				parts = append(parts, "[消息]")
			}
		case model.ElemImage:
			rawSummary := cleanPreviewInline(el.Summary)
			if rawSummary != "" && utf8.RuneCountInString(rawSummary) <= 24 && !containsForbiddenPreviewToken(rawSummary) {
				parts = append(parts, rawSummary)
			} else {
				parts = append(parts, "[图片]")
			}
		case model.ElemFace, model.ElemMface:
			parts = append(parts, "[表情]")
		case model.ElemAt:
			name := cleanPreviewInline(el.Summary)
			if el.UIN == 0 && strings.TrimSpace(el.UID) == "" {
				parts = append(parts, "@全体成员")
			} else if name != "" && !containsForbiddenPreviewToken(name) {
				parts = append(parts, "@"+name)
			} else if el.UIN > 0 {
				parts = append(parts, fmt.Sprintf("@%d", el.UIN))
			} else {
				parts = append(parts, "@成员")
			}
		case model.ElemRecord:
			parts = append(parts, "[语音]")
		case model.ElemVideo:
			parts = append(parts, "[视频]")
		case model.ElemFile:
			name := cleanPreviewInline(el.Name)
			if isSafePreviewFileName(name) {
				parts = append(parts, "[文件] "+name)
			} else {
				parts = append(parts, "[文件]")
			}
		case model.ElemForward:
			parts = append(parts, "[聊天记录]")
		case model.ElemReply:
			hasReply = true
		case model.ElemJSON, model.ElemXML:
			parts = append(parts, "[卡片消息]")
		case model.ElemMarkdown:
			parts = append(parts, "[Markdown]")
		case model.ElemPoke:
			parts = append(parts, "[戳一戳]")
		default:
			parts = append(parts, "[消息]")
		}
	}

	joined := cleanPreviewInline(strings.Join(parts, " "))
	if joined == "" {
		if hasReply {
			joined = "[回复]"
		} else {
			joined = "[消息]"
		}
	}
	return truncateRunes(joined, ForwardMaxPreviewLen)
}

// EncodeForwardElem encodes a com.tencent.multimsg LightAppElem (#51).
func EncodeForwardElem(resID, summary, prompt, source string, news []ForwardNewsItem) ([]byte, error) {
	cleanResID := strings.TrimSpace(resID)
	if cleanResID == "" {
		return nil, errors.New("encodeForwardElem: resID must not be empty")
	}
	if summary == "" {
		summary = "查看转发消息"
	}
	if prompt == "" {
		prompt = "[聊天记录]"
	}
	if source == "" {
		source = "群聊的聊天记录"
	}
	normalizedNews := make([]ForwardNewsItem, 0, 4)
	for _, item := range news {
		if item.Text == "" {
			continue
		}
		normalizedNews = append(normalizedNews, ForwardNewsItem{
			Text: truncateRunes(item.Text, 200),
		})
		if len(normalizedNews) >= 4 {
			break
		}
	}

	extraBytes, err := json.Marshal(struct {
		Filename string `json:"filename"`
		TS       int64  `json:"ts"`
	}{Filename: cleanResID, TS: time.Now().Unix()})
	if err != nil {
		return nil, err
	}

	ark := map[string]any{
		"app": "com.tencent.multimsg",
		"config": map[string]any{
			"autosize": 1,
			"forward":  1,
			"round":    1,
			"type":     "normal",
			"width":    300,
		},
		"desc":  prompt,
		"extra": string(extraBytes),
		"meta": map[string]any{
			"detail": map[string]any{
				"news":    normalizedNews,
				"resid":   cleanResID,
				"source":  source,
				"summary": summary,
				"uniseq":  cleanResID,
			},
		},
		"prompt": prompt,
		"ver":    "0.0.0.5",
		"view":   "contact",
	}
	rawJSON, err := json.Marshal(ark)
	if err != nil {
		return nil, err
	}
	packed, err := encodeRichServicePayload(string(rawJSON))
	if err != nil {
		return nil, err
	}
	return pb.NewWriter().Message(51, func(la *pb.Writer) {
		la.BytesField(1, packed)
	}).Bytes(), nil
}

// DecodeForwardElem decodes a LightAppElem (#51) and returns its com.tencent.multimsg resid and JSON.
func DecodeForwardElem(elemBytes []byte) (resID, arkJSON string, ok bool, err error) {
	m, err := pb.Decode(elemBytes)
	if err != nil {
		return "", "", false, err
	}
	la, err := m.Message(51)
	if err != nil || la == nil {
		return "", "", false, err
	}
	raw, has := la.Bytes(1)
	if !has {
		return "", "", false, nil
	}
	arkJSON, err = DecodeRichServicePayload(raw)
	if err != nil {
		return "", "", false, err
	}
	resID = extractMultimsgResID(arkJSON)
	return resID, arkJSON, resID != "", nil
}

// EncodeSendLongMsgRequest encodes a gzip-compressed LongMsg payload for SsoSendLongMsg.
func EncodeSendLongMsgRequest(req SendLongMsgRequest) ([]byte, error) {
	pw := pb.NewWriter()
	for _, act := range req.Actions {
		pw.Message(2, func(a *pb.Writer) {
			a.String(1, act.Command).Message(2, func(content *pb.Writer) {
				for _, m := range act.Messages {
					content.BytesField(1, m)
				}
			})
		})
	}
	var gzBuf bytes.Buffer
	gz := gzip.NewWriter(&gzBuf)
	if _, err := gz.Write(pw.Bytes()); err != nil {
		_ = gz.Close()
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}

	var chatMode uint64 = 1
	if req.ChatType == 2 {
		chatMode = 3
	}
	return pb.NewWriter().
		Message(2, func(info *pb.Writer) {
			info.Varint(1, chatMode).Message(2, func(u *pb.Writer) {
				if req.PeerUID != "" {
					u.String(2, req.PeerUID)
				}
			})
			if req.ChatType == 2 && req.GroupID > 0 {
				info.Varint(3, uint64(req.GroupID))
			}
			info.BytesField(4, gzBuf.Bytes())
		}).
		Message(15, func(settings *pb.Writer) {
			settings.Varint(1, 4).Varint(2, 1).Varint(3, 7).Varint(4, 0)
		}).Bytes(), nil
}

// DecodeSendLongMsgResponse decodes SsoSendLongMsg response and returns the uploaded resID.
func DecodeSendLongMsgResponse(data []byte) (string, error) {
	m, err := pb.Decode(data)
	if err != nil {
		return "", err
	}
	if topRet, _ := m.Int32(1); topRet != 0 {
		msg, _ := m.String(3)
		return "", &SSOBusinessError{Cmd: CmdSendLongMsg, Result: topRet, ErrMsg: msg}
	}
	result, err := m.Message(2)
	if err != nil {
		return "", err
	}
	if result != nil {
		if subRet, _ := result.Int32(1); subRet != 0 {
			msg, _ := result.String(2)
			return "", &SSOBusinessError{Cmd: CmdSendLongMsg, Result: subRet, ErrMsg: msg}
		}
		if resID, _ := result.String(3); resID != "" {
			return resID, nil
		}
	}
	return "", &SSOBusinessError{Cmd: CmdSendLongMsg, Result: -1, ErrMsg: "empty resId"}
}

// EncodeRecvLongMsgRequest encodes the wire payload for SsoRecvLongMsg.
func EncodeRecvLongMsgRequest(peerUID, resID string) []byte {
	return pb.NewWriter().
		Message(1, func(info *pb.Writer) {
			info.Message(1, func(u *pb.Writer) {
				if peerUID != "" {
					u.String(2, peerUID)
				}
			}).String(2, resID).Varint(3, 1)
		}).
		Message(15, func(settings *pb.Writer) {
			settings.Varint(1, 2).Varint(2, 0).Varint(3, 0).Varint(4, 0)
		}).Bytes()
}

// DecodeRecvLongMsgResponse decodes and safely gunzips an SsoRecvLongMsg response.
// Decompression uses io.LimitReader(gz, limit+1) so gzip bombs exceeding maxGunzipBytes
// (default ForwardMaxGunzipBytes = 8 MiB) are strictly rejected without unbounded allocation.
func DecodeRecvLongMsgResponse(data []byte, maxGunzipBytes int) (map[string][]*pb.Map, error) {
	if maxGunzipBytes <= 0 {
		maxGunzipBytes = ForwardMaxGunzipBytes
	}
	m, err := pb.Decode(data)
	if err != nil {
		return nil, err
	}
	if topRet, _ := m.Int32(2); topRet != 0 {
		msg, _ := m.String(3)
		return nil, &SSOBusinessError{Cmd: CmdRecvLongMsg, Result: topRet, ErrMsg: msg}
	}
	result, err := m.Message(1)
	if err != nil || result == nil {
		return nil, err
	}
	if subRet, _ := result.Int32(1); subRet != 0 {
		msg, _ := result.String(2)
		return nil, &SSOBusinessError{Cmd: CmdRecvLongMsg, Result: subRet, ErrMsg: msg}
	}
	compressed, ok := result.Bytes(4)
	if !ok || len(compressed) == 0 {
		return map[string][]*pb.Map{}, nil
	}

	gz, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrForwardGunzipLimit, err)
	}
	raw, readErr := io.ReadAll(io.LimitReader(gz, int64(maxGunzipBytes)+1))
	closeErr := gz.Close()
	if len(raw) > maxGunzipBytes {
		return nil, fmt.Errorf("%w: exceeds %d bytes", ErrForwardGunzipLimit, maxGunzipBytes)
	}
	if readErr != nil {
		return nil, fmt.Errorf("%w: %v", ErrForwardGunzipLimit, readErr)
	}
	if closeErr != nil {
		return nil, fmt.Errorf("%w: %v", ErrForwardGunzipLimit, closeErr)
	}

	payload, err := pb.Decode(raw)
	if err != nil {
		return nil, err
	}
	actsPb, err := payload.Messages(2)
	if err != nil {
		return nil, err
	}
	actions := make(map[string][]*pb.Map, len(actsPb))
	for _, act := range actsPb {
		cmd, _ := act.String(1)
		if cmd == "" {
			cmd = ForwardRootActionCmd
		}
		content, cerr := act.Message(2)
		if cerr != nil {
			return nil, cerr
		}
		if content != nil {
			msgs, merr := content.Messages(1)
			if merr != nil {
				return nil, merr
			}
			actions[cmd] = append(actions[cmd], msgs...)
		} else if _, exists := actions[cmd]; !exists {
			actions[cmd] = nil
		}
	}
	return actions, nil
}

type forwardBuildCtx struct {
	opts          ForwardBuildOptions
	actions       []LongMsgAction
	nestedCounter int
	nodeCount     int
	previewNews   []ForwardNewsItem
}

func randomPositiveUint32() uint32 {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return 1
	}
	v := binary.BigEndian.Uint32(b[:]) & 0x7fffffff
	if v == 0 {
		return 1
	}
	return v
}

func encodeForwardSegments(elems []model.Element, opts ForwardBuildOptions) ([][]byte, error) {
	out := make([][]byte, 0, len(elems))
	for _, el := range elems {
		if el.Type == model.ElemForward && el.FileID != "" {
			encoded, err := EncodeForwardElem(el.FileID, "", "", "", nil)
			if err != nil {
				return nil, err
			}
			out = append(out, encoded)
			continue
		}
		if opts.EncodeExtraSegment != nil {
			custom, err := opts.EncodeExtraSegment(el)
			if err != nil {
				return nil, err
			}
			if len(custom) > 0 {
				out = append(out, custom)
				continue
			}
		}
		encoded, err := EncodeOutboundElems([]model.Element{el}, opts.OutboundOpts)
		if err != nil {
			return nil, err
		}
		out = append(out, encoded...)
	}
	return out, nil
}

func buildForwardAction(command string, nodes []ForwardNode, ctx *forwardBuildCtx, depth int) error {
	if depth > ForwardMaxDepth {
		return fmt.Errorf("%w (%d)", ErrForwardDepthLimit, ForwardMaxDepth)
	}
	encodedMsgs := make([][]byte, 0, len(nodes))
	for i, node := range nodes {
		ctx.nodeCount++
		if ctx.nodeCount > ForwardMaxExpandedNodes {
			return fmt.Errorf("%w (%d)", ErrForwardNodeLimit, ForwardMaxExpandedNodes)
		}

		senderUIN := node.UserID
		if senderUIN <= 0 {
			senderUIN = ctx.opts.SelfUIN
		}
		senderNick := node.Nickname
		if senderNick == "" {
			if senderUIN == ctx.opts.SelfUIN && ctx.opts.SelfNickname != "" {
				senderNick = ctx.opts.SelfNickname
			} else {
				senderNick = fmt.Sprintf("%d", senderUIN)
			}
		}
		msgTime := node.Time
		if msgTime <= 0 {
			msgTime = time.Now().Unix()
		}
		msgSeq := node.Seq
		if msgSeq <= 0 {
			msgSeq = int64(i + 1)
		}

		var elems [][]byte
		var preview string
		if len(node.Children) > 0 {
			ctx.nestedCounter++
			childCmd := fmt.Sprintf("%s_%d", ForwardRootActionCmd, ctx.nestedCounter)
			if err := buildForwardAction(childCmd, node.Children, ctx, depth+1); err != nil {
				return err
			}
			card, err := EncodeForwardElem(childCmd, fmt.Sprintf("查看%d条转发消息", len(node.Children)), "", "", nil)
			if err != nil {
				return err
			}
			elems = [][]byte{card}
			preview = "[聊天记录]"
		} else {
			var err error
			elems, err = encodeForwardSegments(node.Elements, ctx.opts)
			if err != nil {
				return err
			}
			if len(elems) == 0 {
				continue
			}
			preview = SummarizeForwardSegments(node.Elements)
		}

		if depth == 1 && len(ctx.previewNews) < 4 {
			ctx.previewNews = append(ctx.previewNews, ForwardNewsItem{
				Text: fmt.Sprintf("%s: %s", senderNick, preview),
			})
		}

		senderUID := ""
		if ctx.opts.Resolver != nil && senderUIN > 0 {
			senderUID, _ = ctx.opts.Resolver.GetUID(senderUIN)
		}
		msgType := uint64(166)
		if ctx.opts.ChatType == 2 {
			msgType = 82
		}
		msgBuf := pb.NewWriter().
			Message(1, func(rh *pb.Writer) {
				rh.Varint(1, uint64(senderUIN))
				if senderUID != "" {
					rh.String(2, senderUID)
				}
				if ctx.opts.ChatType == 2 {
					rh.Message(8, func(g *pb.Writer) {
						g.Varint(1, uint64(ctx.opts.GroupID)).String(4, senderNick)
					})
				} else {
					rh.Varint(5, uint64(ctx.opts.PeerID)).Message(7, func(c *pb.Writer) {
						c.String(1, senderNick)
					})
				}
			}).
			Message(2, func(ch *pb.Writer) {
				ch.Varint(1, msgType).
					Varint(4, uint64(randomPositiveUint32())).
					Varint(5, uint64(msgSeq)).
					Varint(6, uint64(msgTime)).
					Varint(7, 1)
			}).
			Message(3, func(mb *pb.Writer) {
				mb.Message(1, func(rt *pb.Writer) {
					for _, el := range elems {
						rt.BytesField(2, el)
					}
				})
			}).Bytes()
		encodedMsgs = append(encodedMsgs, msgBuf)
	}
	ctx.actions = append(ctx.actions, LongMsgAction{Command: command, Messages: encodedMsgs})
	return nil
}

// BuildForwardActions encodes a tree of ForwardNodes into ordered LongMsgActions
// (root MultiMsg first) and up to 4 preview news items, enforcing depth (8) and
// total node budget (10000) safety limits.
func BuildForwardActions(nodes []ForwardNode, opts ForwardBuildOptions) ([]LongMsgAction, []ForwardNewsItem, error) {
	if len(nodes) == 0 {
		return nil, nil, errors.New("forward: node list must not be empty")
	}
	ctx := &forwardBuildCtx{opts: opts}
	if err := buildForwardAction(ForwardRootActionCmd, nodes, ctx, 1); err != nil {
		return nil, nil, err
	}
	rootIdx := -1
	for i := range ctx.actions {
		if ctx.actions[i].Command == ForwardRootActionCmd {
			rootIdx = i
			break
		}
	}
	if rootIdx < 0 || len(ctx.actions[rootIdx].Messages) == 0 {
		return nil, nil, errors.New("forward: no valid messages to send")
	}
	ordered := make([]LongMsgAction, 0, len(ctx.actions))
	ordered = append(ordered, ctx.actions[rootIdx])
	for i := range ctx.actions {
		if i != rootIdx {
			ordered = append(ordered, ctx.actions[i])
		}
	}
	return ordered, ctx.previewNews, nil
}

// ExpandForwardActions expands decoded LongMsg actions starting from rootCmd (defaults
// to "MultiMsg") while enforcing recursion depth <= 8, total node budget <= 10000,
// and active-stack cycle detection.
func ExpandForwardActions(
	actions map[string][]*pb.Map,
	rootCmd string,
	selfUIN int64,
	resolver UidResolver,
) ([]ExpandedForwardNode, error) {
	if len(actions) == 0 {
		return nil, nil
	}
	if rootCmd == "" {
		if _, ok := actions[ForwardRootActionCmd]; ok {
			rootCmd = ForwardRootActionCmd
		} else {
			for k := range actions {
				rootCmd = k
				break
			}
		}
	}
	var resolveUIN func(string) (int64, bool)
	if resolver != nil {
		resolveUIN = resolver.GetUIN
	}
	budget := 0
	activeStack := make(map[string]bool)
	return expandForwardAction(actions, rootCmd, selfUIN, resolveUIN, 1, activeStack, &budget)
}

func expandForwardAction(
	actions map[string][]*pb.Map,
	command string,
	selfUIN int64,
	resolveUIN func(string) (int64, bool),
	depth int,
	activeStack map[string]bool,
	budget *int,
) ([]ExpandedForwardNode, error) {
	if depth > ForwardMaxDepth {
		return nil, fmt.Errorf("%w (%d)", ErrForwardDepthLimit, ForwardMaxDepth)
	}
	if activeStack[command] {
		return nil, fmt.Errorf("%w (%s)", ErrForwardCycle, command)
	}
	activeStack[command] = true
	defer delete(activeStack, command)

	rawList := actions[command]
	out := make([]ExpandedForwardNode, 0, len(rawList))
	for _, rawMsg := range rawList {
		*budget++
		if *budget > ForwardMaxExpandedNodes {
			return nil, fmt.Errorf("%w (%d)", ErrForwardNodeLimit, ForwardMaxExpandedNodes)
		}
		parsed, err := ParseCommonMessage(rawMsg, InboundElemOptions{ResolveUIN: resolveUIN})
		if err != nil {
			return nil, err
		}
		ev := BuildMessageEvent(parsed, selfUIN, 0)
		var children map[int][]ExpandedForwardNode
		for idx, el := range ev.Elements {
			if el.Type == model.ElemForward && el.FileID != "" {
				if _, exists := actions[el.FileID]; exists {
					nested, nerr := expandForwardAction(actions, el.FileID, selfUIN, resolveUIN, depth+1, activeStack, budget)
					if nerr != nil {
						return nil, nerr
					}
					if children == nil {
						children = make(map[int][]ExpandedForwardNode)
					}
					children[idx] = nested
				}
			}
		}
		out = append(out, ExpandedForwardNode{
			Event:    ev,
			Nickname: parsed.SenderNickname,
			Children: children,
		})
	}
	return out, nil
}
