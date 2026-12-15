package manager

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

	"obrt/internal/host/nativehook"
	"obrt/internal/model"
	"obrt/internal/obs"
	"obrt/internal/protocol/ntpb"
)

func TestNativeLinkSendAndReceiveEndToEnd(t *testing.T) {
	ctrlClient, ctrlServer := net.Pipe()
	recvClient, recvServer := net.Pipe()
	defer ctrlServer.Close()
	defer recvServer.Close()

	// Simulated native MSF hook answering PbSendMsg + 0xfe5_2 and pushing a group message.
	go func() {
		hello, _ := nativehook.EncodeFrame(nativehook.Frame{Op: nativehook.OpHello, Value0: 4242})
		_, _ = ctrlServer.Write(hello)
		login, _ := nativehook.EncodeFrame(nativehook.Frame{
			Op:     nativehook.OpLoginState,
			Flags:  nativehook.FlagLoggedIn,
			Value0: 10001,
			Msg:    "10001",
		})
		_, _ = ctrlServer.Write(login)

		for {
			req, err := nativehook.ReadFrame(ctrlServer)
			if err != nil {
				return
			}
			ack, _ := nativehook.EncodeFrame(nativehook.Frame{
				Op:        nativehook.OpSendAck,
				RequestID: req.RequestID,
				Flags:     nativehook.FlagWantReply,
			})
			_, _ = ctrlServer.Write(ack)

			var body []byte
			switch req.Cmd {
			case ntpb.CmdSendMsg:
				var rb ntpb.Builder
				rb.VarintAlways(1, 0)
				rb.Varint(3, 1730000100)
				rb.Varint(11, 555)
				body = rb.Bytes()
			case "OidbSvcTrpcTcp.0xfe5_2":
				var gb ntpb.Builder
				gb.SubMessage(2, func(g *ntpb.Builder) {
					g.Varint(3, 888001)
					g.SubMessage(4, func(inf *ntpb.Builder) {
						inf.String(5, "BreezeGroup")
					})
				})
				body = ntpb.EncodeOIDB(0xfe5, 2, gb.Bytes(), true)
			default:
				body = ntpb.EncodeOIDB(0, 0, nil, false)
			}
			rep, _ := nativehook.EncodeFrame(nativehook.Frame{
				Op:        nativehook.OpSendReply,
				RequestID: req.RequestID,
				Cmd:       req.Cmd,
				Body:      body,
			})
			_, _ = ctrlServer.Write(rep)
		}
	}()

	go func() {
		hello, _ := nativehook.EncodeFrame(nativehook.Frame{Op: nativehook.OpHello, Value0: 4242})
		_, _ = recvServer.Write(hello)

		var push ntpb.Builder
		push.SubMessage(1, func(pb *ntpb.Builder) {
			pb.SubMessage(1, func(rh *ntpb.Builder) {
				rh.Varint(1, 20002)
				rh.SubMessage(8, func(g *ntpb.Builder) {
					g.Varint(1, 888001)
					g.String(7, "BreezeGroup")
				})
			})
			pb.SubMessage(2, func(ch *ntpb.Builder) {
				ch.Varint(1, ntpb.PkgGroupMessage)
				ch.Varint(5, 556)
				ch.Varint(6, 1730000200)
			})
			pb.SubMessage(3, func(mb *ntpb.Builder) {
				mb.SubMessage(1, func(rt *ntpb.Builder) {
					rt.SubMessage(2, func(el *ntpb.Builder) {
						el.SubMessage(1, func(txt *ntpb.Builder) { txt.String(1, "hello from msf") })
					})
				})
			})
		})
		frame, _ := nativehook.EncodeFrame(nativehook.Frame{
			Op:     nativehook.OpRecvPacket,
			Cmd:    ntpb.CmdMsgPush,
			Value0: 10001,
			Body:   push.Bytes(),
		})
		_, _ = recvServer.Write(frame)
	}()

	log := obs.New(obs.Debug, 64, io.Discard)
	lnk := newNativeLink(SourceConfig{Kind: "qq-native"}, log)
	cl := nativehook.NewClient(nativehook.ClientOptions{
		PID:          4242,
		AckTimeout:   2 * time.Second,
		ReplyTimeout: 2 * time.Second,
		Dial: func(_ context.Context, _ uint32, channel, _ string) (io.ReadWriteCloser, error) {
			if channel == "control" {
				return ctrlClient, nil
			}
			return recvClient, nil
		},
	})

	evCh := make(chan model.Event, 4)
	lnk.attachClient(cl, func(ev model.Event) { evCh <- ev })

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := cl.Connect(ctx); err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer cl.Close()

	// Wait briefly for login state to propagate.
	deadline := time.Now().Add(2 * time.Second)
	for !lnk.Healthy() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if !lnk.Healthy() {
		t.Fatal("expected nativeLink to report healthy after login")
	}

	groups, err := lnk.Groups(ctx, true)
	if err != nil || len(groups) != 1 || groups[0].Code != 888001 || groups[0].Name != "BreezeGroup" {
		t.Fatalf("groups = %+v, err=%v", groups, err)
	}

	res, err := lnk.Send(ctx, model.SendRequest{
		GroupID:  888001,
		Elements: []model.Element{{Type: model.ElemText, Text: "ping"}},
	})
	if err != nil || res.Seq != 555 {
		t.Fatalf("send = %+v, err=%v", res, err)
	}

	select {
	case ev := <-evCh:
		if ev.Kind != model.KindGroupMessage || ev.GroupID != 888001 || ev.Text != "hello from msf" {
			t.Fatalf("unexpected pushed event: %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for pushed MsgPush event")
	}
}
