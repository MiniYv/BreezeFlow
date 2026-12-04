package model

import "testing"

func TestGroupFlagRoundTrip(t *testing.T) {
	cases := []struct {
		group  int64
		seq    string
		notify string
	}{
		{10003, "147", "1"},
		{1, "0", "2"},
		{9223372036854775807, "9007199254740991", "unknown"},
	}
	for _, c := range cases {
		flag := EncodeGroupFlag(c.group, c.seq, c.notify)
		group, seq, notify, ok := DecodeGroupFlag(flag)
		if !ok {
			t.Fatalf("flag %q must decode", flag)
		}
		if group != c.group || seq != c.seq || notify != c.notify {
			t.Fatalf("round trip mismatch: %q -> %d %q %q", flag, group, seq, notify)
		}
	}
}

func TestGroupFlagFormat(t *testing.T) {
	if got, want := EncodeGroupFlag(10003, "147", "1"), "10003|147|1"; got != want {
		t.Fatalf("encode: got %q want %q", got, want)
	}
}

func TestGroupFlagRejectsInvalid(t *testing.T) {
	cases := map[string]string{
		"empty":           "",
		"group only":      "10003",
		"two segments":    "10003|147",
		"non numeric":     "abc|147|1",
		"empty group":     "|147|1",
		"group with text": "10003abc|147|1",
	}
	for name, flag := range cases {
		if _, _, _, ok := DecodeGroupFlag(flag); ok {
			t.Fatalf("%s: %q must be rejected", name, flag)
		}
	}
}

// A flag the runtime never produced must not parse: the action would otherwise
// answer a request QQ cannot match.
func TestGroupFlagEmptyParts(t *testing.T) {
	group, seq, notify, ok := DecodeGroupFlag(EncodeGroupFlag(10003, "", ""))
	if !ok {
		t.Fatal("an encoded flag must always decode")
	}
	if group != 10003 || seq != "" || notify != "" {
		t.Fatalf("empty parts: %d %q %q", group, seq, notify)
	}
}
