package model

import "testing"

func TestMessageIDStable(t *testing.T) {
	a := MessageID(42, 1000, NSGroup)
	b := MessageID(42, 1000, NSGroup)
	if a != b {
		t.Fatalf("unstable id: %d vs %d", a, b)
	}
	if a == 0 {
		t.Fatal("id must not be zero")
	}
}

func TestMessageIDNamespacesDiffer(t *testing.T) {
	g := MessageID(7, 1000, NSGroup)
	p := MessageID(7, 1000, NSPrivate)
	if g == p {
		t.Fatalf("namespaces collide: %d", g)
	}
}

func TestMessageIDNegativeAllowed(t *testing.T) {
	found := false
	for seq := int64(1); seq < 200 && !found; seq++ {
		if MessageID(seq, 1, NSGroup) < 0 {
			found = true
		}
	}
	if !found {
		t.Fatal("expected at least one negative id in 200 samples")
	}
}

func TestPrivateNamespaceSelection(t *testing.T) {
	cases := []struct {
		self bool
		nt   bool
		want string
	}{
		{false, false, NSPrivate},
		{true, false, NSPrivateSent},
		{false, true, NSPrivateNT},
		{true, true, NSPrivateNT},
	}
	for _, c := range cases {
		if got := PrivateNamespace(c.self, c.nt); got != c.want {
			t.Fatalf("PrivateNamespace(%v,%v)=%q want %q", c.self, c.nt, got, c.want)
		}
	}
}

func TestEventMessageIDUsesCanonicalSeq(t *testing.T) {
	ev := Event{Kind: KindFriendMessage, SelfUIN: 1, PeerID: 9, Seq: 5, NTSeq: 6, SeqAuthoritative: true}
	if ev.CanonicalSeq() != 6 {
		t.Fatalf("canonical seq = %d", ev.CanonicalSeq())
	}
	ev.SeqAuthoritative = false
	if ev.CanonicalSeq() != 5 {
		t.Fatalf("fallback seq = %d", ev.CanonicalSeq())
	}
}

func TestActionResultEnvelope(t *testing.T) {
	ok := OK(nil)
	if ok.Status != "ok" || ok.Retcode != 0 || ok.Data == nil {
		t.Fatalf("bad ok envelope: %+v", ok)
	}
	bad := Fail(1400, "group_id: %s", "required")
	if bad.Status != "failed" || bad.Retcode != 1400 || bad.Wording != "group_id: required" {
		t.Fatalf("bad fail envelope: %+v", bad)
	}
	if !bad.Failed() || ok.Failed() {
		t.Fatal("Failed() mismatch")
	}
}
