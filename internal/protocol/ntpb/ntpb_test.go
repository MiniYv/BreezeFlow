package ntpb

import (
	"testing"

	"obrt/internal/model"
)

func TestWireRoundTrip(t *testing.T) {
	var b Builder
	b.Varint(1, 0xfe5)
	b.VarintAlways(2, 0)
	b.String(3, "hello-breezeflow")
	b.SubMessage(4, func(sub *Builder) {
		sub.Varint(1, 123456)
		sub.String(2, "nested")
	})

	fields, err := ParseFields(b.Bytes())
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if v, ok := FirstVarint(fields, 1); !ok || v != 0xfe5 {
		t.Fatalf("field 1 = %d (%v), want 0xfe5", v, ok)
	}
	if v, ok := FirstVarint(fields, 2); !ok || v != 0 {
		t.Fatalf("field 2 = %d (%v), want 0 present", v, ok)
	}
	if s := FirstString(fields, 3); s != "hello-breezeflow" {
		t.Fatalf("field 3 = %q", s)
	}
	subBytes, ok := FirstBytes(fields, 4)
	if !ok {
		t.Fatal("missing nested field 4")
	}
	sf, err := ParseFields(subBytes)
	if err != nil {
		t.Fatalf("parse nested: %v", err)
	}
	if s := FirstString(sf, 2); s != "nested" {
		t.Fatalf("nested field 2 = %q", s)
	}
}

func TestOIDBEnvelopeRoundTrip(t *testing.T) {
	raw := EncodeOIDB(0xfe5, 2, []byte{0x12, 0x01, 0x00}, true)
	env, err := DecodeOIDB(raw)
	if err != nil {
		t.Fatalf("decode oidb: %v", err)
	}
	if env.Command != 0xfe5 || env.SubCommand != 2 || env.ErrorCode != 0 || len(env.Body) != 3 {
		t.Fatalf("unexpected envelope: %+v", env)
	}
}

func TestDecodeGroupMsgPush(t *testing.T) {
	var push Builder
	push.SubMessage(1, func(body *Builder) {
		body.SubMessage(1, func(rh *Builder) {
			rh.Varint(1, 20002)
			rh.String(2, "u_sender")
			rh.SubMessage(8, func(grp *Builder) {
				grp.Varint(1, 888001)
				grp.RawBytes(4, []byte("AliceCard"))
				grp.String(7, "TestGroup")
			})
		})
		body.SubMessage(2, func(ch *Builder) {
			ch.Varint(1, PkgGroupMessage)
			ch.Varint(5, 777)
			ch.Varint(6, 1730000000)
		})
		body.SubMessage(3, func(mb *Builder) {
			mb.SubMessage(1, func(rt *Builder) {
				rt.SubMessage(2, func(el *Builder) {
					el.SubMessage(1, func(txt *Builder) { txt.String(1, "hello native msf") })
				})
				rt.SubMessage(2, func(el *Builder) {
					el.SubMessage(2, func(face *Builder) { face.VarintAlways(1, 66) })
				})
			})
		})
	})

	evs, err := DecodeMsgPush(push.Bytes(), 10001, nil)
	if err != nil {
		t.Fatalf("decode push: %v", err)
	}
	if len(evs) != 1 {
		t.Fatalf("got %d events, want 1", len(evs))
	}
	ev := evs[0]
	if ev.Kind != model.KindGroupMessage || ev.GroupID != 888001 || ev.UserID != 20002 || ev.Seq != 777 {
		t.Fatalf("unexpected event metadata: %+v", ev)
	}
	if ev.GroupName != "TestGroup" || ev.Text != "hello native msf" {
		t.Fatalf("unexpected group/text: %q / %q", ev.GroupName, ev.Text)
	}
	if len(ev.Elements) != 2 || ev.Elements[1].Type != model.ElemFace || ev.Elements[1].FaceID != 66 {
		t.Fatalf("unexpected elements: %+v", ev.Elements)
	}
}

func TestBuildSendMsgRequest(t *testing.T) {
	raw := BuildSendMsgRequest(SendMsgParams{
		GroupID:   888001,
		ClientSeq: 12,
		Random:    99,
		Elements: []model.Element{
			{Type: model.ElemText, Text: "hi"},
			{Type: model.ElemAt, UIN: 20002, UID: "u_20002", Summary: "@Alice"},
			{Type: model.ElemFace, FaceID: 14},
		},
	})
	fields, err := ParseFields(raw)
	if err != nil {
		t.Fatalf("parse send req: %v", err)
	}
	if v, ok := FirstVarint(fields, 4); !ok || v != 12 {
		t.Fatalf("clientSeq = %d", v)
	}
	if v, ok := FirstVarint(fields, 5); !ok || v != 99 {
		t.Fatalf("random = %d", v)
	}
}
