package nativehook

import (
	"bytes"
	"context"
	"io"
	"net"
	"testing"
	"time"
)

func TestFrameRoundTrip(t *testing.T) {
	in := Frame{
		Op:        OpSendRequest,
		RequestID: 42,
		Status:    -3,
		Flags:     FlagWantReply,
		Value0:    1234567890,
		Cmd:       "OidbSvcTrpcTcp.0xfe5_2",
		Msg:       "ok",
		Body:      []byte{0x08, 0x01, 0x12, 0x03, 'a', 'b', 'c'},
	}
	raw, err := EncodeFrame(in)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	got, err := ReadFrame(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got.Op != in.Op || got.RequestID != in.RequestID || got.Status != in.Status ||
		got.Flags != in.Flags || got.Value0 != in.Value0 || got.Cmd != in.Cmd ||
		got.Msg != in.Msg || !bytes.Equal(got.Body, in.Body) {
		t.Fatalf("mismatch:\ngot:  %+v\nwant: %+v", got, in)
	}
}

func TestFrameRejectsBadMagicAndOversized(t *testing.T) {
	bad := make([]byte, HeaderSize)
	if _, err := ReadFrame(bytes.NewReader(bad)); err == nil {
		t.Fatal("expected error for zero magic")
	}
	if err := ValidateLengths(MaxCmdBytes+1, 0, 0); err == nil {
		t.Fatal("expected error for oversized cmd")
	}
	if err := ValidateLengths(0, MaxMsgBytes+1, 0); err == nil {
		t.Fatal("expected error for oversized msg")
	}
	if err := ValidateLengths(0, 0, MaxBodyBytes+1); err == nil {
		t.Fatal("expected error for oversized body")
	}
}

func TestClientControlAndRecvExchange(t *testing.T) {
	ctrlClient, ctrlServer := net.Pipe()
	recvClient, recvServer := net.Pipe()
	defer ctrlServer.Close()
	defer recvServer.Close()

	// Mock native hook server goroutine.
	go func() {
		helloCtrl, _ := EncodeFrame(Frame{Op: OpHello, Value0: 9999})
		_, _ = ctrlServer.Write(helloCtrl)
		loginFrame, _ := EncodeFrame(Frame{Op: OpLoginState, Flags: FlagLoggedIn, Value0: 10001, Msg: "10001"})
		_, _ = ctrlServer.Write(loginFrame)

		req, err := ReadFrame(ctrlServer)
		if err != nil {
			return
		}
		ack, _ := EncodeFrame(Frame{Op: OpSendAck, RequestID: req.RequestID, Flags: FlagWantReply})
		_, _ = ctrlServer.Write(ack)
		rep, _ := EncodeFrame(Frame{
			Op:        OpSendReply,
			RequestID: req.RequestID,
			Status:    0,
			Cmd:       req.Cmd,
			Body:      []byte("pong-body"),
		})
		_, _ = ctrlServer.Write(rep)
	}()

	go func() {
		helloRecv, _ := EncodeFrame(Frame{Op: OpHello, Value0: 9999})
		_, _ = recvServer.Write(helloRecv)
		push, _ := EncodeFrame(Frame{
			Op:        OpRecvPacket,
			RequestID: 77,
			Cmd:       "trpc.msg.olpush.OlPushService.MsgPush",
			Value0:    10001,
			Body:      []byte{0x0a, 0x00},
		})
		_, _ = recvServer.Write(push)
	}()

	gotPkt := make(chan Packet, 1)
	gotLogin := make(chan LoginState, 1)
	cl := NewClient(ClientOptions{
		PID:          9999,
		AckTimeout:   2 * time.Second,
		ReplyTimeout: 2 * time.Second,
		Dial: func(_ context.Context, _ uint32, channel, _ string) (io.ReadWriteCloser, error) {
			if channel == "control" {
				return ctrlClient, nil
			}
			return recvClient, nil
		},
	})
	cl.SetHandlers(
		func(p Packet) { gotPkt <- p },
		func(s LoginState) { gotLogin <- s },
		nil,
	)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := cl.Connect(ctx); err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer cl.Close()

	select {
	case st := <-gotLogin:
		if !st.LoggedIn || st.UIN != 10001 {
			t.Fatalf("unexpected login state: %+v", st)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for login state")
	}

	reply, err := cl.SendPacket(ctx, "MessageSvc.PbSendMsg", []byte("req"))
	if err != nil {
		t.Fatalf("send packet: %v", err)
	}
	if string(reply.Body) != "pong-body" {
		t.Fatalf("reply body = %q, want pong-body", reply.Body)
	}

	select {
	case pkt := <-gotPkt:
		if pkt.Cmd != "trpc.msg.olpush.OlPushService.MsgPush" || pkt.UIN != 10001 {
			t.Fatalf("unexpected packet: %+v", pkt)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for recv packet")
	}
}
