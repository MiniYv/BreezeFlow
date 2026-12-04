package msf

import "testing"

func TestParsePlainFrame(t *testing.T) {
	cmd := "trpc.msg.olpush.OlPushService.MsgPush"
	// build: len(4) seq(4) ret(4) extraLen(4) cmdLen(4) cmd body
	body := []byte{0x0a, 0x04, 't', 'e', 's', 't'}
	pkt := make([]byte, 0, 20+len(cmd)+len(body))
	total := uint32(20 + len(cmd) + len(body))
	pkt = appendBE(pkt, total)
	pkt = appendBE(pkt, uint32(7))    // seq
	pkt = appendBE(pkt, uint32(0))    // ret
	pkt = appendBE(pkt, uint32(0))    // extra
	pkt = appendBE(pkt, uint32(len(cmd)))
	pkt = append(pkt, cmd...)
	pkt = append(pkt, body...)

	h, err := Parse(Packet{Dir: "R", Raw: pkt})
	if err != nil {
		t.Fatal(err)
	}
	if h.Cmd != cmd {
		t.Errorf("cmd = %q", h.Cmd)
	}
	if h.Seq != 7 {
		t.Errorf("seq = %d", h.Seq)
	}
	if h.BodyStart != 20+len(cmd) {
		t.Errorf("bodyStart = %d", h.BodyStart)
	}
}

func TestIsTunnelled(t *testing.T) {
	if !IsTunnelled([]byte{0x17, 0x03, 0x03, 0x00}) {
		t.Error("TLS should be tunnelled")
	}
	if !IsTunnelled([]byte("GET /check")) {
		t.Error("HTTP should be tunnelled")
	}
	if IsTunnelled([]byte{0x00, 0x00, 0x00, 0x40, 0, 0, 0, 1}) {
		t.Error("MSF frame should not be tunnelled")
	}
}

func TestClassify(t *testing.T) {
	if got := Classify("trpc.msg.olpush.OlPushService.MsgPush"); got != "message" {
		t.Errorf("MsgPush -> %q", got)
	}
	if got := Classify("MessageSvc.PbSendMsg"); got != "message" {
		t.Errorf("PbSendMsg -> %q", got)
	}
	if got := Classify("trpc.QQService.CommonLogic.StatusService.SsoLikeStatus"); got != "like" {
		t.Errorf("SsoLike -> %q", got)
	}
	if got := Classify("trpc.msg.msg_svc.MsgService.SsoC2CRecallMsg"); got != "recall" {
		t.Errorf("Recall -> %q", got)
	}
}

func appendBE(b []byte, v uint32) []byte {
	return append(b, byte(v>>24), byte(v>>16), byte(v>>8), byte(v))
}
