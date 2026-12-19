package codec

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"obrt/internal/model"
	"obrt/internal/protocol/msf/pb"
)

func gzipBytes(t *testing.T, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write(raw); err != nil {
		t.Fatalf("gzip write: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return buf.Bytes()
}

func makeRecvLongMsgRespBytes(t *testing.T, actions []LongMsgAction) []byte {
	t.Helper()
	pw := pb.NewWriter()
	for _, act := range actions {
		pw.Message(2, func(a *pb.Writer) {
			a.String(1, act.Command).Message(2, func(c *pb.Writer) {
				for _, m := range act.Messages {
					c.BytesField(1, m)
				}
			})
		})
	}
	return pb.NewWriter().Message(1, func(r *pb.Writer) {
		r.String(3, "RES_TEST").BytesField(4, gzipBytes(t, pw.Bytes()))
	}).Bytes()
}

func makeRawNodeMsg(uin int64, nick string, elems [][]byte) []byte {
	return pb.NewWriter().
		Message(1, func(rh *pb.Writer) {
			rh.Varint(1, uint64(uin)).Message(8, func(g *pb.Writer) {
				g.Varint(1, 500001).String(4, nick)
			})
		}).
		Message(2, func(ch *pb.Writer) {
			ch.Varint(1, 82).Varint(5, 1).Varint(6, 1700002000)
		}).
		Message(3, func(mb *pb.Writer) {
			mb.Message(1, func(rt *pb.Writer) {
				for _, el := range elems {
					rt.BytesField(2, el)
				}
			})
		}).Bytes()
}

func TestForwardLightAppAndLongMsgRoundTrip(t *testing.T) {
	// LightAppElem #51 encode/decode + DecodeRichTextBody round-trip
	card, err := EncodeForwardElem("RES_42", "查看2条转发消息", "[聊天记录]", "群聊的聊天记录", []ForwardNewsItem{
		{Text: "Alice: 你好"},
		{Text: "Bob: [图片]"},
	})
	if err != nil {
		t.Fatalf("EncodeForwardElem failed: %v", err)
	}
	resID, arkJSON, ok, err := DecodeForwardElem(card)
	if err != nil || !ok || resID != "RES_42" {
		t.Fatalf("DecodeForwardElem got (%q,%v,%v)", resID, ok, err)
	}
	var parsedArk map[string]any
	if err := json.Unmarshal([]byte(arkJSON), &parsedArk); err != nil || parsedArk["app"] != "com.tencent.multimsg" {
		t.Fatalf("invalid ark JSON: %s", arkJSON)
	}
	bodyPb, err := pb.Decode(pb.NewWriter().Message(1, func(rt *pb.Writer) { rt.BytesField(2, card) }).Bytes())
	if err != nil {
		t.Fatalf("decode card body: %v", err)
	}
	decodedElems, _, err := DecodeRichTextBody(bodyPb, InboundElemOptions{})
	if err != nil || len(decodedElems) != 1 || decodedElems[0].Type != model.ElemForward || decodedElems[0].FileID != "RES_42" {
		t.Fatalf("unexpected decoded forward elem: %+v err=%v", decodedElems, err)
	}

	// BuildForwardActions -> EncodeSendLongMsgRequest -> Recv -> ExpandForwardActions (with nested child)
	actions, news, err := BuildForwardActions([]ForwardNode{
		{
			UserID:   10001,
			Nickname: "Alice",
			Elements: []model.Element{{Type: model.ElemText, Text: "root msg"}},
		},
		{
			UserID:   10002,
			Nickname: "Bob",
			Children: []ForwardNode{
				{
					UserID:   10003,
					Nickname: "Carol",
					Elements: []model.Element{{Type: model.ElemText, Text: "nested leaf"}},
				},
			},
		},
	}, ForwardBuildOptions{ChatType: 2, GroupID: 500001, PeerID: 500001, SelfUIN: 20002, SelfNickname: "Bot"})
	if err != nil {
		t.Fatalf("BuildForwardActions failed: %v", err)
	}
	if len(actions) != 2 || actions[0].Command != ForwardRootActionCmd {
		t.Fatalf("expected 2 ordered actions with MultiMsg first, got %+v", actions)
	}
	if len(news) != 2 || news[0].Text != "Alice: root msg" || news[1].Text != "Bob: [聊天记录]" {
		t.Fatalf("unexpected news: %+v", news)
	}

	sendWire, err := EncodeSendLongMsgRequest(SendLongMsgRequest{
		ChatType: 2,
		PeerUID:  "500001",
		GroupID:  500001,
		Actions:  actions,
	})
	if err != nil {
		t.Fatalf("EncodeSendLongMsgRequest failed: %v", err)
	}
	if _, err := pb.Decode(sendWire); err != nil {
		t.Fatalf("invalid send long msg wire: %v", err)
	}

	sendRspOK := pb.NewWriter().Message(2, func(r *pb.Writer) { r.String(3, "RES_OK_9") }).Bytes()
	if gotID, err := DecodeSendLongMsgResponse(sendRspOK); err != nil || gotID != "RES_OK_9" {
		t.Fatalf("DecodeSendLongMsgResponse got (%q,%v)", gotID, err)
	}
	sendRspErr := pb.NewWriter().Message(2, func(r *pb.Writer) { r.Int32(1, 500).String(2, "denied") }).Bytes()
	var ssoErr *SSOBusinessError
	if _, err := DecodeSendLongMsgResponse(sendRspErr); !errors.As(err, &ssoErr) || ssoErr.Result != 500 {
		t.Fatalf("expected *SSOBusinessError(500), got %v", err)
	}

	recvWire := makeRecvLongMsgRespBytes(t, actions)
	decodedActions, err := DecodeRecvLongMsgResponse(recvWire, 0)
	if err != nil {
		t.Fatalf("DecodeRecvLongMsgResponse failed: %v", err)
	}
	expanded, err := ExpandForwardActions(decodedActions, "", 20002, nil)
	if err != nil {
		t.Fatalf("ExpandForwardActions failed: %v", err)
	}
	if len(expanded) != 2 || expanded[0].Nickname != "Alice" || len(expanded[1].Children) != 1 {
		t.Fatalf("unexpected expanded tree: %+v", expanded)
	}
	childNodes := expanded[1].Children[0]
	if len(childNodes) != 1 || childNodes[0].Nickname != "Carol" || childNodes[0].Event.Elements[0].Text != "nested leaf" {
		t.Fatalf("unexpected nested child: %+v", childNodes)
	}
}

func TestForwardGunzipBombProtection(t *testing.T) {
	// 1. 真实 9 MiB 全零 gzip 炸弹在默认 8 MiB 上限下严格拒绝
	bomb9M := gzipBytes(t, make([]byte, 9<<20))
	resp9M := pb.NewWriter().Message(1, func(r *pb.Writer) { r.String(3, "BOMB").BytesField(4, bomb9M) }).Bytes()
	if _, err := DecodeRecvLongMsgResponse(resp9M, 0); !errors.Is(err, ErrForwardGunzipLimit) {
		t.Fatalf("expected ErrForwardGunzipLimit for 9 MiB bomb, got %v", err)
	}

	// 2. 精确边界：limit 字节放行，limit+1 字节拒绝
	exact1024 := pb.NewWriter().BytesField(1, make([]byte, 1000)).Bytes()
	exactResp := pb.NewWriter().Message(1, func(r *pb.Writer) { r.BytesField(4, gzipBytes(t, exact1024)) }).Bytes()
	if _, err := DecodeRecvLongMsgResponse(exactResp, len(exact1024)); err != nil {
		t.Fatalf("exact boundary payload should pass, got %v", err)
	}
	if _, err := DecodeRecvLongMsgResponse(exactResp, len(exact1024)-1); !errors.Is(err, ErrForwardGunzipLimit) {
		t.Fatalf("limit+1 payload must fail with ErrForwardGunzipLimit, got %v", err)
	}
}

func TestForwardDepthCycleAndNodeBudgetProtection(t *testing.T) {
	txtElem := pb.NewWriter().Message(1, func(w *pb.Writer) { w.String(1, "leaf") }).Bytes()

	// 1. 循环引用检测（自环与互环）
	selfCycleCard, _ := EncodeForwardElem(ForwardRootActionCmd, "", "", "", nil)
	selfCycleWire := makeRecvLongMsgRespBytes(t, []LongMsgAction{
		{Command: ForwardRootActionCmd, Messages: [][]byte{makeRawNodeMsg(10001, "A", [][]byte{selfCycleCard})}},
	})
	selfActions, err := DecodeRecvLongMsgResponse(selfCycleWire, 0)
	if err != nil {
		t.Fatalf("decode self-cycle wire failed: %v", err)
	}
	if _, err := ExpandForwardActions(selfActions, "", 20002, nil); !errors.Is(err, ErrForwardCycle) {
		t.Fatalf("expected ErrForwardCycle for self-cycle, got %v", err)
	}

	cardB, _ := EncodeForwardElem("B", "", "", "", nil)
	cardRoot, _ := EncodeForwardElem(ForwardRootActionCmd, "", "", "", nil)
	mutualWire := makeRecvLongMsgRespBytes(t, []LongMsgAction{
		{Command: ForwardRootActionCmd, Messages: [][]byte{makeRawNodeMsg(10001, "A", [][]byte{cardB})}},
		{Command: "B", Messages: [][]byte{makeRawNodeMsg(10002, "B", [][]byte{cardRoot})}},
	})
	mutualActions, _ := DecodeRecvLongMsgResponse(mutualWire, 0)
	if _, err := ExpandForwardActions(mutualActions, "", 20002, nil); !errors.Is(err, ErrForwardCycle) {
		t.Fatalf("expected ErrForwardCycle for mutual cycle, got %v", err)
	}

	// 2. 递归深度上限（解码：深度 8 成功，深度 9 拒绝）
	buildChain := func(levels int) map[string][]*pb.Map {
		var acts []LongMsgAction
		for i := 1; i <= levels; i++ {
			name := ForwardRootActionCmd
			if i > 1 {
				name = fmt.Sprintf("L%d", i)
			}
			var elems [][]byte
			if i < levels {
				c, _ := EncodeForwardElem(fmt.Sprintf("L%d", i+1), "", "", "", nil)
				elems = [][]byte{c}
			} else {
				elems = [][]byte{txtElem}
			}
			acts = append(acts, LongMsgAction{Command: name, Messages: [][]byte{makeRawNodeMsg(10001, "A", elems)}})
		}
		m, derr := DecodeRecvLongMsgResponse(makeRecvLongMsgRespBytes(t, acts), 0)
		if derr != nil {
			t.Fatalf("decode chain: %v", derr)
		}
		return m
	}
	if _, err := ExpandForwardActions(buildChain(ForwardMaxDepth), "", 20002, nil); err != nil {
		t.Fatalf("depth %d should succeed, got %v", ForwardMaxDepth, err)
	}
	if _, err := ExpandForwardActions(buildChain(ForwardMaxDepth+1), "", 20002, nil); !errors.Is(err, ErrForwardDepthLimit) {
		t.Fatalf("depth %d must fail with ErrForwardDepthLimit, got %v", ForwardMaxDepth+1, err)
	}

	// 3. 编码端深度上限（深度 9 拒绝）
	deep := []ForwardNode{{UserID: 1, Nickname: "X", Elements: []model.Element{{Type: model.ElemText, Text: "leaf"}}}}
	for i := 0; i < ForwardMaxDepth; i++ {
		deep = []ForwardNode{{UserID: 1, Nickname: "X", Children: deep}}
	}
	if _, _, err := BuildForwardActions(deep, ForwardBuildOptions{ChatType: 2, GroupID: 500001}); !errors.Is(err, ErrForwardDepthLimit) {
		t.Fatalf("encode depth > %d must fail with ErrForwardDepthLimit, got %v", ForwardMaxDepth, err)
	}

	// 4. 编码端总节点预算（10,001 节点拒绝）
	huge := make([]ForwardNode, ForwardMaxExpandedNodes+1)
	for i := range huge {
		huge[i] = ForwardNode{UserID: 1, Nickname: "X", Elements: []model.Element{{Type: model.ElemText, Text: "a"}}}
	}
	if _, _, err := BuildForwardActions(huge, ForwardBuildOptions{ChatType: 2, GroupID: 500001}); !errors.Is(err, ErrForwardNodeLimit) {
		t.Fatalf("10001 outbound nodes must fail with ErrForwardNodeLimit, got %v", err)
	}

	// 5. 解码端指数 DAG 炸弹（深度 6 无环，但展开超过 10,000 节点，必须触发 ErrForwardNodeLimit）
	var dagActs []LongMsgAction
	for lvl := 0; lvl < 5; lvl++ {
		name := ForwardRootActionCmd
		if lvl > 0 {
			name = fmt.Sprintf("D%d", lvl)
		}
		nextName := fmt.Sprintf("D%d", lvl+1)
		c, _ := EncodeForwardElem(nextName, "", "", "", nil)
		// 每层 10 条指向下一层 -> 10^5 = 100,000 展开节点
		msgs := make([][]byte, 10)
		for j := range msgs {
			msgs[j] = makeRawNodeMsg(10001, "A", [][]byte{c})
		}
		dagActs = append(dagActs, LongMsgAction{Command: name, Messages: msgs})
	}
	dagActs = append(dagActs, LongMsgAction{Command: "D5", Messages: [][]byte{makeRawNodeMsg(10001, "A", [][]byte{txtElem})}})
	dagMap, err := DecodeRecvLongMsgResponse(makeRecvLongMsgRespBytes(t, dagActs), 0)
	if err != nil {
		t.Fatalf("decode DAG wire failed: %v", err)
	}
	if _, err := ExpandForwardActions(dagMap, "", 20002, nil); !errors.Is(err, ErrForwardNodeLimit) {
		t.Fatalf("exponential DAG bomb must fail with ErrForwardNodeLimit, got %v", err)
	}
}

func TestSummarizeForwardSegmentsUnitAndProperty(t *testing.T) {
	cases := []struct {
		elems []model.Element
		want  string
	}{
		{[]model.Element{{Type: model.ElemImage, FileID: "base64://iVBORw0KGgoAAAANSUhEUg=="}}, "[图片]"},
		{[]model.Element{{Type: model.ElemImage, FileID: "base64://abc", Summary: "[动画表情]"}}, "[动画表情]"},
		{[]model.Element{{Type: model.ElemImage, FileID: "base64://abc", Summary: "[CQ:image,file=base64://abc]"}}, "[图片]"},
		{[]model.Element{{Type: model.ElemVideo, FileID: "base64://xxx"}}, "[视频]"},
		{[]model.Element{{Type: model.ElemRecord, FileID: "base64://xxx"}}, "[语音]"},
		{[]model.Element{{Type: model.ElemFace, FaceID: 12}}, "[表情]"},
		{[]model.Element{{Type: model.ElemFile, Name: "report.pdf"}}, "[文件] report.pdf"},
		{[]model.Element{{Type: model.ElemFile, Name: "base64://secret"}}, "[文件]"},
		{[]model.Element{{Type: model.ElemAt, UIN: 0}, {Type: model.ElemText, Text: "开会"}}, "@全体成员 开会"},
		{[]model.Element{{Type: model.ElemReply, ReplySeq: 99}, {Type: model.ElemImage, FileID: "a.png"}}, "[图片]"},
		{[]model.Element{{Type: model.ElemReply, ReplySeq: 99}}, "[回复]"},
		{nil, "[消息]"},
	}
	for i, tc := range cases {
		if got := SummarizeForwardSegments(tc.elems); got != tc.want {
			t.Fatalf("case %d: got %q want %q", i, got, tc.want)
		}
	}

	// 100 轮随机组合属性测试：绝不泄漏 [CQ: 或 base64:，单行、非空、<=120 runes
	var seed uint32 = 0x9e3779b9
	randU32 := func() uint32 {
		seed = seed*1664525 + 1013904223
		return seed
	}
	pool := []func() model.Element{
		func() model.Element {
			return model.Element{Type: model.ElemImage, FileID: "base64://iVBORw0KGgoAAAANSUhEUgAAAAEAAAAB"}
		},
		func() model.Element {
			return model.Element{Type: model.ElemImage, URL: "https://example.com/a.jpg", Summary: "[表情包]"}
		},
		func() model.Element {
			return model.Element{Type: model.ElemImage, Summary: "[CQ:image,file=base64://leak]"}
		},
		func() model.Element { return model.Element{Type: model.ElemVideo, FileID: "base64://AAAA"} },
		func() model.Element { return model.Element{Type: model.ElemRecord, FileID: "base64://IyFBTVIK"} },
		func() model.Element { return model.Element{Type: model.ElemFace, FaceID: int64(randU32() % 300)} },
		func() model.Element {
			return model.Element{Type: model.ElemAt, UIN: int64(10000 + randU32()%90000), Summary: "群友"}
		},
		func() model.Element {
			if randU32()%2 == 0 {
				return model.Element{Type: model.ElemFile, Name: "demo.zip"}
			}
			return model.Element{Type: model.ElemFile, Name: "base64://hugepayload"}
		},
		func() model.Element { return model.Element{Type: model.ElemForward, FileID: "RES123"} },
		func() model.Element { return model.Element{Type: model.ElemReply, ReplySeq: 42} },
		func() model.Element { return model.Element{Type: model.ElemJSON, Text: `{"app":"card"}`} },
		func() model.Element { return model.Element{Type: model.ElemText, Text: "解析内容\n第二行"} },
		func() model.Element {
			return model.Element{Type: model.ElemText, Text: "[CQ:image,file=base64://never]"}
		},
	}

	for i := 0; i < 100; i++ {
		count := 1 + int(randU32()%8)
		elems := make([]model.Element, count)
		for j := range elems {
			elems[j] = pool[int(randU32())%len(pool)]()
		}
		preview := SummarizeForwardSegments(elems)
		rc := utf8.RuneCountInString(preview)
		if rc == 0 || rc > ForwardMaxPreviewLen {
			t.Fatalf("round %d preview rune len out of bounds (%d): %q", i, rc, preview)
		}
		if strings.Contains(preview, "[CQ:") {
			t.Fatalf("round %d leaked [CQ: in %q", i, preview)
		}
		if strings.Contains(strings.ToLower(preview), "base64:") {
			t.Fatalf("round %d leaked base64: in %q", i, preview)
		}
		if strings.ContainsAny(preview, "\r\n") {
			t.Fatalf("round %d preview is not single-line: %q", i, preview)
		}
	}
}
