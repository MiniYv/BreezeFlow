package manager

// event_test.go — the feed line is a user-facing contract, so the shape is
// pinned here: prefixes, ordering and the truncation rules.

import (
	"strings"
	"testing"
	"time"

	"obrt/internal/model"
)

func sampleEvent() model.Event {
	return model.Event{
		Kind: model.KindGroupMessage, Time: time.Date(2026, 11, 24, 16, 20, 38, 123000000, time.Local),
		GroupID: 234567890, GroupName: "技术交流",
		UserID: 10086, Nick: "李四",
		Text: "吃饭去不去",
	}
}

func TestFeedLineMessage(t *testing.T) {
	line := newQQLink(nil, nil, "").FeedLine(sampleEvent())
	for _, want := range []string{"[INFO]", "MSG", "[群:技术交流(234567890)]", "李四(10086)", "吃饭去不去"} {
		if !strings.Contains(line, want) {
			t.Fatalf("missing %q in %q", want, line)
		}
	}
	if !strings.Contains(line, "[INFO]") || !strings.Contains(line, "] ▶ MSG") {
		t.Fatalf("level and mark must lead: %q", line)
	}
}

func TestFeedLineMultilineCollapses(t *testing.T) {
	ev := sampleEvent()
	ev.Text = "line1\nline2\x00bad"
	line := newQQLink(nil, nil, "").FeedLine(ev)
	if strings.Contains(line, "\n") || strings.Contains(line, "\x00") {
		t.Fatalf("control bytes survived: %q", line)
	}
}

func TestFeedLineLongTextKeptWhole(t *testing.T) {
	ev := sampleEvent()
	ev.Text = strings.Repeat("长", 300)
	line := newQQLink(nil, nil, "").FeedLine(ev)
	if !strings.Contains(line, strings.Repeat("长", 300)) {
		t.Fatal("long text must not be truncated")
	}
}

func TestFeedLineUndefinedKindEmpty(t *testing.T) {
	ev := sampleEvent()
	ev.Kind = model.KindUnknown
	if line := newQQLink(nil, nil, "").FeedLine(ev); line != "" {
		t.Fatalf("undefined kinds must stay out of the info feed: %q", line)
	}
}

func TestFeedLineSelfSent(t *testing.T) {
	ev := sampleEvent()
	ev.SelfUIN = 10086
	ev.UserID = 10086
	ev.GroupID = 0
	ev.PeerID = 10002
	line := newQQLink(nil, nil, "").FeedLine(ev)
	if !strings.Contains(line, "→") || !strings.Contains(line, "[私]") {
		t.Fatalf("self private send shape: %q", line)
	}
}
