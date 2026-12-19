package codec

import (
	"bytes"
	"compress/zlib"
	"errors"
	"strings"
	"testing"

	"obrt/internal/model"
	"obrt/internal/protocol/msf/pb"
)

func makeOIDBResp(cmd, subType uint32, result int32, errMsg string, body []byte) []byte {
	w := pb.NewWriter().
		Varint(1, uint64(cmd)).
		Varint(2, uint64(subType)).
		Int32(3, result)
	if len(body) > 0 {
		w.BytesField(4, body)
	}
	if errMsg != "" {
		w.String(5, errMsg)
	}
	return w.Bytes()
}

func TestOIDBEnvelopeAndField12Control(t *testing.T) {
	payload := pb.NewWriter().String(1, "hello").Bytes()

	pktUID := EncodeOIDBWithOptions(0xfd4, 1, payload, OIDBOptions{IsUID: true, ClientVersion: "9.9.38"})
	dec, err := DecodeOIDB(pktUID)
	if err != nil {
		t.Fatalf("DecodeOIDB failed: %v", err)
	}
	if dec.Cmd != 0xfd4 || dec.SubType != 1 || dec.Result != 0 || dec.ErrMsg != "" || !bytes.Equal(dec.Body, payload) {
		t.Fatalf("unexpected decoded OIDB: %+v", dec)
	}
	if dec.ClientVersion != "9.9.38" || !dec.HasUIDFlag {
		t.Fatalf("expected clientVersion=9.9.38 and HasUIDFlag=true, got %+v", dec)
	}

	pktNoUID := EncodeOIDB(0x88d, 0, nil, false)
	rawNoUID, err := pb.Decode(pktNoUID)
	if err != nil {
		t.Fatalf("pb.Decode failed: %v", err)
	}
	if rawNoUID.Has(12) {
		t.Fatalf("isUID=false must strictly omit OIDBSSOPkg field 12")
	}

	errResp := makeOIDBResp(0x89a, 0, -100, "denied", nil)
	_, err = DecodeOIDBChecked(0x89a, 0, errResp)
	var oidbErr *OIDBError
	if !errors.As(err, &oidbErr) || oidbErr.Cmd != 0x89a || oidbErr.Result != -100 || oidbErr.ErrMsg != "denied" {
		t.Fatalf("expected *OIDBError(-100, denied), got %v", err)
	}
}

func TestRealDeviceOIDBFamiliesField12Invariants(t *testing.T) {
	mustOmitF12 := map[string][]byte{
		"0xfd4_1":      EncodeGetFriendListRequest(100, nil),
		"0xfe5_2":      EncodeGetGroupListRequest(),
		"0xfe7_3":      EncodeGetGroupMembersRequest(500001, "", ""),
		"0x1253_1":     EncodeSetGroupBanRequest(500001, "u_alice", 60),
		"0x8fc_3":      EncodeSetGroupCardRequest(500001, "u_alice", "Card"),
		"0x1096_1":     EncodeSetGroupAdminRequest(500001, "u_alice", true),
		"0x9083_1":     EncodeFetchEmojiLikeRequest(FetchEmojiLikeRequest{GroupID: 500001, MsgSeq: 10, EmojiID: "128077", EmojiType: 2}),
		"0xfe1_2(uid)": EncodeGetUserInfoRequest(10001, "u_alice", nil),
	}
	for name, pkt := range mustOmitF12 {
		m, err := pb.Decode(pkt)
		if err != nil {
			t.Fatalf("%s decode failed: %v", name, err)
		}
		if m.Has(12) {
			t.Fatalf("%s must omit OIDBSSOPkg field 12", name)
		}
	}

	// 0xfe1_2 without UID must emit field 12 = 1 (uint64 UIN mode)
	uInfoUIN := EncodeGetUserInfoRequest(10001, "", nil)
	mUIN, err := pb.Decode(uInfoUIN)
	if err != nil {
		t.Fatalf("0xfe1_2(uin) decode failed: %v", err)
	}
	if v, ok := mUIN.Uint32(12); !ok || v != 1 {
		t.Fatalf("0xfe1_2(uin) must set field 12=1, got (%d,%v)", v, ok)
	}
}

func TestSendLikePropertyClampingAndUIDValidation(t *testing.T) {
	// 拒绝空串与纯数字假 UID
	for _, bad := range []string{"", "   ", "10086", "0"} {
		if _, err := EncodeSendLikeRequest(bad, 5); err == nil {
			t.Fatalf("EncodeSendLikeRequest(%q) must fail", bad)
		}
	}

	cases := []struct {
		in   int
		want uint32
	}{
		{-999, 1}, {-1, 1}, {0, 1}, {1, 1}, {10, 10}, {20, 20}, {21, 20}, {999, 20},
	}
	for _, tc := range cases {
		pkt, err := EncodeSendLikeRequest("u_real_10086", tc.in)
		if err != nil {
			t.Fatalf("EncodeSendLikeRequest(%d) failed: %v", tc.in, err)
		}
		outer, err := pb.Decode(pkt)
		if err != nil {
			t.Fatalf("outer decode failed: %v", err)
		}
		if outer.Has(12) {
			t.Fatalf("0x7e5_104 must omit field 12 for times=%d", tc.in)
		}
		dec, err := DecodeOIDB(pkt)
		if err != nil || dec.Cmd != 0x7e5 || dec.SubType != 104 {
			t.Fatalf("unexpected OIDB header: %+v err=%v", dec, err)
		}
		inner, err := pb.Decode(dec.Body)
		if err != nil {
			t.Fatalf("inner decode failed: %v", err)
		}
		if uid, _ := inner.String(11); uid != "u_real_10086" {
			t.Fatalf("f11 got %q", uid)
		}
		if src, _ := inner.Uint32(12); src != 71 {
			t.Fatalf("f12 got %d want 71", src)
		}
		if cnt, _ := inner.Uint32(13); cnt != tc.want {
			t.Fatalf("times=%d f13 got %d want %d", tc.in, cnt, tc.want)
		}
	}
}

func TestOutboundAndInboundElementsRoundTripAndSecurity(t *testing.T) {
	elems := []model.Element{
		{Type: model.ElemText, Text: "hello"},
		{Type: model.ElemFace, FaceID: 14},
		{Type: model.ElemAt, UIN: 0},
		{Type: model.ElemAt, UIN: 10001, Summary: "Alice😊"},
		{Type: model.ElemReply, ReplySeq: 42, ReplySender: 10002},
		{Type: model.ElemJSON, Text: `{"app":"com.example.card"}`},
		{Type: model.ElemXML, Text: "<msg>hi</msg>", SubType: 5},
	}

	rawElems, err := EncodeOutboundElems(elems, OutboundElemOptions{
		ResolveUID: func(uin int64) string {
			if uin == 10001 {
				return "u_alice"
			}
			return ""
		},
		ResolveReply: func(msgID int32, replySeq int64) *ResolvedReplyTarget {
			return &ResolvedReplyTarget{MsgSeq: replySeq, SenderUIN: 10002, SenderUID: "u_bob", Time: 1700000000, MsgRandom: 77}
		},
	})
	if err != nil {
		t.Fatalf("EncodeOutboundElems failed: %v", err)
	}

	// Build MsgBody{1: RichText{2: elems...}} and decode back
	msgBodyBytes := pb.NewWriter().Message(1, func(rt *pb.Writer) {
		for _, el := range rawElems {
			rt.BytesField(2, el)
		}
	}).Bytes()
	msgBody, err := pb.Decode(msgBodyBytes)
	if err != nil {
		t.Fatalf("decode msgBody failed: %v", err)
	}
	decoded, _, err := DecodeRichTextBody(msgBody, InboundElemOptions{
		ResolveReplyID: func(origSeq int64) (int32, bool) {
			if origSeq == 42 {
				return 9001, true
			}
			return 0, false
		},
	})
	if err != nil {
		t.Fatalf("DecodeRichTextBody failed: %v", err)
	}
	if len(decoded) != len(elems) {
		t.Fatalf("decoded len=%d want %d", len(decoded), len(elems))
	}
	if decoded[0].Type != model.ElemText || decoded[0].Text != "hello" {
		t.Fatalf("elem 0 mismatch: %+v", decoded[0])
	}
	if decoded[1].Type != model.ElemFace || decoded[1].FaceID != 14 {
		t.Fatalf("elem 1 mismatch: %+v", decoded[1])
	}
	if decoded[2].Type != model.ElemAt || decoded[2].UIN != 0 {
		t.Fatalf("elem 2 (@all) mismatch: %+v", decoded[2])
	}
	if decoded[3].Type != model.ElemAt || decoded[3].UIN != 10001 || decoded[3].UID != "u_alice" {
		t.Fatalf("elem 3 (@user) mismatch: %+v", decoded[3])
	}
	if decoded[4].Type != model.ElemReply || decoded[4].ReplySeq != 42 || decoded[4].ReplyMsgID != 9001 {
		t.Fatalf("elem 4 (reply) mismatch: %+v", decoded[4])
	}
	if decoded[5].Type != model.ElemJSON || decoded[5].Text != `{"app":"com.example.card"}` {
		t.Fatalf("elem 5 (json) mismatch: %+v", decoded[5])
	}
	if decoded[6].Type != model.ElemXML || decoded[6].Text != "<msg>hi</msg>" || decoded[6].SubType != 5 {
		t.Fatalf("elem 6 (xml) mismatch: %+v", decoded[6])
	}

	// Unsupported segment fails closed unless pre-encoded
	_, err = EncodeOutboundElems([]model.Element{{Type: model.ElemImage, FileID: "a.png"}}, OutboundElemOptions{})
	var unsup *UnsupportedActionError
	if !errors.As(err, &unsup) {
		t.Fatalf("expected *UnsupportedActionError for image, got %v", err)
	}

	// PreencodedElems override works
	pre := pb.NewWriter().Message(1, func(w *pb.Writer) { w.String(1, "pre") }).Bytes()
	resPre, err := EncodeOutboundElems([]model.Element{{Type: model.ElemImage}}, OutboundElemOptions{
		PreencodedElems: map[int][]byte{0: pre},
	})
	if err != nil || len(resPre) != 1 || !bytes.Equal(resPre[0], pre) {
		t.Fatalf("preencoded override failed: %v", err)
	}
}

func TestNormalizeQQMediaURLAndImageDedup(t *testing.T) {
	// 安全检查
	if got := NormalizeQQMediaURL("https://multimedia.nt.qq.com.cn/download?appid=1407&fileid=abc", false, false); got != "" {
		t.Fatalf("unsigned NTV2 download must be blocked publicly, got %q", got)
	}
	if got := NormalizeQQMediaURL("/download?appid=1407&fileid=abc", true, false); got != "https://multimedia.nt.qq.com.cn/download?appid=1407&fileid=abc" {
		t.Fatalf("internal unsigned NTV2 URL mismatch: %q", got)
	}
	if got := NormalizeQQMediaURL("/download?appid=1407&rkey=xyz", false, false); got != "https://multimedia.nt.qq.com.cn/download?appid=1407&rkey=xyz" {
		t.Fatalf("signed NTV2 URL mismatch: %q", got)
	}
	if got := NormalizeQQMediaURL("//evil.example/a.png", false, false); got != "" {
		t.Fatalf("protocol-relative URL must be rejected, got %q", got)
	}
	if got := NormalizeQQMediaURL("/gchatpic_new/1/2/0", false, false); got != "https://gchat.qpic.cn/gchatpic_new/1/2/0" {
		t.Fatalf("gchat relative URL mismatch: %q", got)
	}
	if got := NormalizeQQMediaURL("https://gchat.qpic.cn/a\nb", false, false); got != "" {
		t.Fatalf("control char URL must be rejected, got %q", got)
	}

	// 图像去重：同 MD5 的旧 CustomFace 与 NTV2 CommonElem #48 合并保留 NTV2，并把无 rkey URL 收进 MediaRefs
	md5Bytes := []byte{0x01, 0x23, 0x45, 0x67, 0x89, 0xab, 0xcd, 0xef, 0x01, 0x23, 0x45, 0x67, 0x89, 0xab, 0xcd, 0xef}
	md5Hex := "0123456789abcdef0123456789abcdef"

	customFaceElem := pb.NewWriter().Message(8, func(cf *pb.Writer) {
		cf.String(2, md5Hex+".jpg").BytesField(13, md5Bytes).Varint(25, 1024)
	}).Bytes()

	ntInfo := pb.NewWriter().Message(1, func(b *pb.Writer) {
		b.Message(1, func(idx *pb.Writer) {
			idx.Message(1, func(fi *pb.Writer) {
				fi.Varint(1, 2048).String(2, md5Hex).String(4, md5Hex+".jpg").Message(5, func(ti *pb.Writer) {
					ti.Varint(1, 1)
				})
			}).String(2, "ntv2-uuid-1")
		}).Message(2, func(pu *pb.Writer) {
			pu.String(1, "/download?appid=1407&fileid=ntv2-uuid-1")
		})
	}).Bytes()
	ntv2Elem := pb.NewWriter().Message(53, func(ce *pb.Writer) {
		ce.Varint(1, 48).BytesField(2, ntInfo).Varint(3, 20)
	}).Bytes()

	bodyPb, err := pb.Decode(pb.NewWriter().Message(1, func(rt *pb.Writer) {
		rt.BytesField(2, customFaceElem).BytesField(2, ntv2Elem)
	}).Bytes())
	if err != nil {
		t.Fatalf("decode body failed: %v", err)
	}
	elems, refs, err := DecodeRichTextBody(bodyPb, InboundElemOptions{})
	if err != nil {
		t.Fatalf("DecodeRichTextBody failed: %v", err)
	}
	if len(elems) != 1 || elems[0].FileID != "ntv2-uuid-1" || elems[0].URL != "" {
		t.Fatalf("expected merged NTV2 image with empty public URL, got %+v", elems)
	}
	if len(refs) != 1 || refs[0].ElemIndex != 0 || !strings.Contains(refs[0].UnsignedURL, "multimedia.nt.qq.com.cn/download") {
		t.Fatalf("expected unsigned NTV2 media ref, got %+v", refs)
	}
}

func TestRichServicePayloadInflateBombGuard(t *testing.T) {
	var buf bytes.Buffer
	zw := zlib.NewWriter(&buf)
	chunk := make([]byte, 64*1024)
	for i := 0; i < 80; i++ { // 5 MiB > 4 MiB cap
		if _, err := zw.Write(chunk); err != nil {
			t.Fatalf("zlib write: %v", err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zlib close: %v", err)
	}
	payload := append([]byte{0x01}, buf.Bytes()...)
	if _, err := DecodeRichServicePayload(payload); err == nil {
		t.Fatalf("expected error for 5 MiB rich inflate bomb")
	}
}

func TestSSOCodecsRoundTrip(t *testing.T) {
	// PbSendMsg
	sendReq := EncodePbSendMsgRequest(PbSendMsgRequest{
		ChatType:  2,
		GroupID:   500001,
		Elems:     [][]byte{pb.NewWriter().Message(1, func(w *pb.Writer) { w.String(1, "hi") }).Bytes()},
		MsgSeq:    12,
		MsgRandom: 99,
	})
	mSend, err := pb.Decode(sendReq)
	if err != nil {
		t.Fatalf("sendReq decode failed: %v", err)
	}
	if seq, _ := mSend.Uint32(4); seq != 12 {
		t.Fatalf("sendReq seq=%d want 12", seq)
	}

	sendRspBytes := pb.NewWriter().Int32(1, 0).Varint(3, 1700000100).Varint(11, 777).Varint(14, 12).Bytes()
	sendRsp, err := DecodePbSendMsgResponse(sendRspBytes)
	if err != nil || sendRsp.MsgSeq != 777 || sendRsp.ClientSeq != 12 {
		t.Fatalf("DecodePbSendMsgResponse got (%+v, %v)", sendRsp, err)
	}
	_, err = DecodePbSendMsgResponse(pb.NewWriter().Int32(1, 120).String(2, "muted").Bytes())
	var ssoErr *SSOBusinessError
	if !errors.As(err, &ssoErr) || ssoErr.Result != 120 {
		t.Fatalf("expected *SSOBusinessError(120), got %v", err)
	}

	// GetC2CMsg empty sentinel 100000301
	emptyC2C, err := DecodeGetC2CMsgResponse(pb.NewWriter().Int32(1, 100000301).String(2, "empty").Bytes(), InboundElemOptions{})
	if err != nil || len(emptyC2C) != 0 {
		t.Fatalf("100000301 must return empty without error, got (%v,%v)", emptyC2C, err)
	}

	// SetEmojiLike idempotent unset code 65011
	resCode, _, err := DecodeSetEmojiLikeResponse(false, makeOIDBResp(0x9082, 2, 65011, "not set", nil))
	if err != nil || resCode != 65011 {
		t.Fatalf("unset 65011 should succeed idempotently, got (%d,%v)", resCode, err)
	}

	// FetchEmojiLike real-device empty varint response (f3=1, f4=1)
	emptyEmojiBody := pb.NewWriter().Varint(3, 1).Varint(4, 1).Bytes()
	emojiRsp, err := DecodeFetchEmojiLikeResponse(makeOIDBResp(0x9083, 1, 0, "", emptyEmojiBody))
	if err != nil || len(emojiRsp.Likes) != 0 || emojiRsp.Cookie != "" || !emojiRsp.IsEnd {
		t.Fatalf("unexpected empty emoji rsp: %+v err=%v", emojiRsp, err)
	}

	// GetFriendList
	friendBody := pb.NewWriter().Message(101, func(f *pb.Writer) {
		f.String(1, "u_alice").Varint(2, 3).Varint(3, 10001).
			Message(10001, func(add *pb.Writer) {
				add.Message(2, func(l1 *pb.Writer) {
					l1.Message(1, func(p *pb.Writer) { p.Varint(1, 20009).Varint(2, 2) })
					l1.Message(1, func(p *pb.Writer) { p.Varint(1, 20037).Varint(2, 21) })
					l1.Message(2, func(p *pb.Writer) { p.Varint(1, 20002).String(2, "Alice") })
					l1.Message(2, func(p *pb.Writer) { p.Varint(1, 103).String(2, "Ali") })
				})
			})
	}).BytesField(2, []byte("ck1")).Bytes()
	flPage, err := DecodeGetFriendListResponse(makeOIDBResp(0xfd4, 1, 0, "", friendBody))
	if err != nil || len(flPage.Friends) != 1 || flPage.Friends[0].Friend.Nickname != "Alice" || flPage.Friends[0].Friend.Remark != "Ali" || flPage.Friends[0].Sex != "female" {
		t.Fatalf("unexpected friend page: %+v err=%v", flPage, err)
	}

	// GetGroupMembers (CardNameElem f11 + role mapping)
	cardElem := pb.NewWriter().Varint(1, 1).String(2, "MyCard").Bytes()
	levelElem := pb.NewWriter().Varint(2, 42).Bytes()
	membersBody := pb.NewWriter().Varint(1, 500001).
		Message(2, func(m *pb.Writer) {
			m.Message(1, func(id *pb.Writer) { id.String(2, "u_alice").Varint(4, 10001) }).
				String(10, "Alice").
				BytesField(11, cardElem).
				BytesField(12, levelElem).
				String(17, "VIP").
				Varint(100, 1600000000).
				Varint(107, 2) // admin
		}).String(15, "next_tok").Bytes()
	gmPage, err := DecodeGetGroupMembersResponse(makeOIDBResp(0xfe7, 3, 0, "", membersBody), 0)
	if err != nil || len(gmPage.Members) != 1 || gmPage.Token != "next_tok" {
		t.Fatalf("unexpected members page: %+v err=%v", gmPage, err)
	}
	mem := gmPage.Members[0]
	if mem.Member.Card != "MyCard" || mem.Member.Level != "42" || mem.Member.Role != "admin" || mem.Member.Title != "VIP" {
		t.Fatalf("unexpected member entry: %+v", mem)
	}

	// Request flag codecs (MSF + simple + BreezeFlow model.EncodeGroupFlag + tricky UIDs property)
	for _, uid := range []string{"u_alice", "u_alice:1", "a+b c/d%20", "u_中文:测试"} {
		ff := EncodeFriendRequestFlag(10001, uid, 888)
		pf, ok := ParseFriendRequestFlag(ff)
		if !ok || pf.UserID != 10001 || pf.UserUID != uid || pf.Seq != 888 {
			t.Fatalf("friend flag round-trip failed for %q -> %q: %+v ok=%v", uid, ff, pf, ok)
		}
	}
	gf := EncodeGroupRequestFlag("invite", 500001, 999, 22, 10002)
	pg, ok := ParseGroupRequestFlag(gf)
	if !ok || pg.SubType != "invite" || pg.GroupID != 500001 || pg.Seq != 999 || pg.EventType != 22 || pg.UserID != 10002 {
		t.Fatalf("group flag round-trip failed: %+v ok=%v", pg, ok)
	}
	bfFlag := model.EncodeGroupFlag(500001, "12345", "22")
	pg2, ok := ParseGroupRequestFlag(bfFlag)
	if !ok || pg2.GroupID != 500001 || pg2.Seq != 12345 || pg2.SubType != "invite" {
		t.Fatalf("BreezeFlow pipe group flag parse failed: %+v ok=%v", pg2, ok)
	}

	// ComputeBkn
	if got := ComputeBkn("@test12345"); got <= 0 {
		t.Fatalf("unexpected bkn: %d", got)
	}
}
