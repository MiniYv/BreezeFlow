package manager

// like_test.go builds a 528/39 system message byte by byte and checks the
// decoder: the wire format is the contract, so it is tested without QQ.

import (
	"testing"
	"time"
)

func pvarint(v uint64) []byte {
	var out []byte
	for v >= 0x80 {
		out = append(out, byte(v)|0x80)
		v >>= 7
	}
	return append(out, byte(v))
}

func pfield(num int, payload []byte) []byte {
	out := pvarint(uint64(num)<<3 | 2)
	out = append(out, pvarint(uint64(len(payload)))...)
	return append(out, payload...)
}

func pvarintField(num int, v uint64) []byte {
	return append(pvarint(uint64(num)<<3|0), pvarint(v)...)
}

// buildSysLike assembles the wrapper QQ uses: msgSpec(1=528, 2=39) plus a body
// whose field 2 carries the like tip.
//
// Real shape, from the reference definitions:
//
//	body     = {2: likeTip}
//	likeTip  = {203: {14: likeMsg}}
//	likeMsg  = {1: times, 2: time, 3: {3: uin, 5: nickname}}
func buildSysLike(times, unix, uin uint64, nick string) []byte {
	detail := append(pvarintField(3, uin), pfield(5, []byte(nick))...)
	likeMsg := append(pvarintField(1, times), pvarintField(2, unix)...)
	likeMsg = append(likeMsg, pfield(3, detail)...)
	sub := pfield(14, likeMsg)
	tip := pfield(203, sub)

	spec := append(pvarintField(1, 528), pvarintField(2, 39)...)
	out := pfield(2, spec)
	return append(out, pfield(3, pfield(2, tip))...)
}

func TestLikeEventDecode(t *testing.T) {
	raw := buildSysLike(7, uint64(time.Now().Unix()), 10002, "zhang")
	l := &qqLink{}
	ev, ok := l.likeEventRaw(raw, 10001)
	if !ok {
		t.Fatal("like not decoded")
	}
	if ev.Times != 7 {
		t.Fatalf("times: %d", ev.Times)
	}
	if ev.OperatorID != 10002 {
		t.Fatalf("operator: %d", ev.OperatorID)
	}
	if ev.Nick != "zhang" {
		t.Fatalf("nick: %q", ev.Nick)
	}
	if time.Since(ev.Time) > time.Minute {
		t.Fatalf("time not fresh: %d", ev.Time.Unix())
	}
}

func TestLikeIgnoresOtherSysMessages(t *testing.T) {
	spec := append(pvarintField(1, 16), pvarintField(2, 1)...)
	raw := append(pfield(2, spec), pfield(3, pfield(2, nil))...)
	l := &qqLink{}
	if _, ok := l.likeEventRaw(raw, 10001); ok {
		t.Fatal("unrelated sys message must not decode as a like")
	}
}
