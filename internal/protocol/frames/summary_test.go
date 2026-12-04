package frames

import "testing"

// The three real cases that established the rule. Each summary is the first
// three characters of the message plus its total character count.
func TestSummaryOfRealCases(t *testing.T) {
	cases := []struct {
		summary string
		prefix  string
		chars   int
		isCut   bool
		full    string
	}{
		{"问题应6", "问题应", 6, true, "问题应该不大"},
		{"我自己13", "我自己", 13, true, "我自己用，的话根本用不完啊"},
		{"其实E89", "其实E", 89, true, "其实Embedding"},
		{"告诉你15", "告诉你", 15, true, "告诉你100为什么"},
		// Not cut: short enough to print whole, so the digits are content.
		{"2005", "", 0, false, ""},
		{"吃了吗", "", 0, false, ""},
		// A cut prefix that is only two characters cannot be a summary.
		{"你好12", "", 0, false, ""},
	}
	for _, c := range cases {
		prefix, chars, ok := SummaryOf(c.summary)
		if ok != c.isCut {
			t.Fatalf("SummaryOf(%q) isCut = %v, want %v", c.summary, ok, c.isCut)
		}
		if !ok {
			continue
		}
		if prefix != c.prefix {
			t.Fatalf("SummaryOf(%q) prefix = %q, want %q", c.summary, prefix, c.prefix)
		}
		if chars != c.chars {
			t.Fatalf("SummaryOf(%q) chars = %d, want %d", c.summary, chars, c.chars)
		}
	}
}

// A summary is resolved through a resolver and the event advertises the full
// text, with no truncation flag.
func TestMsgCacheToEventsResolvesSummary(t *testing.T) {
	const line = `[AIO][ChatStore][setMsgCache][Recv] key->10004 ` +
		`newMsgList:->length->2  contents->[\"问题应6 (1 | 7710814560704669430  | kMix | kText)\",` +
		`\"2005 (2 | 7710814560704669431  | kMix | kText)\"] cacheMsgMaxCountPerChat->20`
	mc := ParseMsgCache(line)
	if mc == nil {
		t.Fatal("parse failed")
	}
	resolve := func(prefix string, chars int) (string, bool) {
		if prefix == "问题应" && chars == 6 {
			return "问题应该不大", true
		}
		return "", false
	}
	events := MsgCacheToEvents(mc, nil, resolve)
	if len(events) != 2 {
		t.Fatalf("events = %d, want 2", len(events))
	}
	if events[0].Content != "问题应该不大" {
		t.Fatalf("resolved content = %q", events[0].Content)
	}
	if events[0].Truncated {
		t.Fatal("resolved event must not be marked truncated")
	}
	// A short message passes through untouched.
	if events[1].Content != "2005" {
		t.Fatalf("short content = %q", events[1].Content)
	}
	if events[1].Truncated {
		t.Fatal("short message must not be marked truncated")
	}
}

// Without a matching resolver the summary is reported but flagged, never
// presented as if it were the whole message.
func TestMsgCacheToEventsFlagsUnresolved(t *testing.T) {
	const line = `[AIO][ChatStore][setMsgCache][Recv] key->10004 ` +
		`newMsgList:->length->1  contents->[\"问题应6 (1 | 7710814560704669430  | kMix | kText)\"] ` +
		`cacheMsgMaxCountPerChat->20`
	mc := ParseMsgCache(line)
	events := MsgCacheToEvents(mc, nil, nil)
	if len(events) != 1 {
		t.Fatalf("events = %d", len(events))
	}
	if !events[0].Truncated {
		t.Fatal("unresolved summary must be flagged truncated")
	}
	if events[0].Content != "问题应6" {
		t.Fatalf("content = %q", events[0].Content)
	}
}