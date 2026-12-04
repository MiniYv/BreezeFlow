package manager

// media_e2e_test.go covers the full projection chain for media elements:
// ntElement JSON -> elementOf -> convert.Projector -> OneBot segments.
// It pins the rule that the raw local path must survive into data["file"]
// and that durations stay in seconds end to end.

import (
	"os"
	"encoding/json"
	"testing"

	"obrt/internal/onebot/convert"
	"obrt/internal/model"
)

const selfUIN = 10001

// mediaCases pairs a raw ntElement JSON with the expected segment type and
// expected file field value.
var mediaCases = []struct {
	name     string
	raw      string
	segType  string
	wantFile string
}{
	{
		name:     "pic",
		raw:      `{"elementType":2,"picElement":{"fileName":"a.jpg","fileSize":"4096","picWidth":100,"picHeight":80,"sourcePath":"media_e2e_real.jpg"}}`,
		segType:  "image",
		wantFile: "media_e2e_real.jpg",
	},
	{
		name:     "ptt",
		raw:      `{"elementType":4,"pttElement":{"duration":3,"filePath":"media_e2e_real.amr"}}`,
		segType:  "record",
		wantFile: "media_e2e_real.amr",
	},
	{
		name:     "video",
		raw:      `{"elementType":5,"videoElement":{"fileName":"a.mp4","fileSize":"8192","fileTime":7,"filePath":"media_e2e_real.mp4"}}`,
		segType:  "video",
		wantFile: "media_e2e_real.mp4",
	},
	{
		name:     "file",
		raw:      `{"elementType":6,"fileElement":{"fileName":"doc.pdf","fileSize":"2048","fileUuid":"uuid-1","filePath":"media_e2e_real.pdf"}}`,
		segType:  "file",
		wantFile: "media_e2e_real.pdf",
	},
}

func projectMediaElements(t *testing.T) ([]model.Element, []map[string]any) {
	t.Helper()
	var elems []model.Element
	for _, c := range mediaCases {
		var el ntElement
		if err := json.Unmarshal([]byte(c.raw), &el); err != nil {
			t.Fatalf("%s unmarshal: %v", c.name, err)
		}
		e, ok := elementOf(el)
		if !ok {
			t.Fatalf("%s elementOf returned false", c.name)
		}
		elems = append(elems, e)
	}
	ev := model.Event{
		Kind:    model.KindFriendMessage,
		SelfUIN: selfUIN,
		UserID:  selfUIN,
		PeerID:  10002,
		Seq:     1,
		Elements: elems,
	}
	p := convert.New(selfUIN, "array", true)
	out, err := p.Event(ev)
	if err != nil {
		t.Fatalf("Event: %v", err)
	}
	return elems, out["message"].([]map[string]any)
}

func TestMediaProjectionEndToEnd(t *testing.T) {
	for _, f := range []string{"media_e2e_real.jpg", "media_e2e_real.amr", "media_e2e_real.mp4", "media_e2e_real.txt", "media_e2e_real.pdf"} {
		if err := os.WriteFile(f, []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
		defer os.Remove(f)
	}
	_, segs := projectMediaElements(t)
	if len(segs) != len(mediaCases) {
		t.Fatalf("got %d segments, want %d: %+v", len(segs), len(mediaCases), segs)
	}
	for i, c := range mediaCases {
		seg := segs[i]
		if seg["type"] != c.segType {
			t.Errorf("%s: type=%v want %s", c.name, seg["type"], c.segType)
		}
		data := seg["data"].(map[string]any)
		if data["file"] != c.wantFile {
			t.Errorf("%s: file=%v want %s", c.name, data["file"], c.wantFile)
		}
	}
}

func TestVideoDurationStaysSeconds(t *testing.T) {
	elems, _ := projectMediaElements(t)
	v := elems[2] // video case
	if v.Duration != 7 {
		t.Errorf("video duration=%d want 7 (seconds, unconverted)", v.Duration)
	}
	if elems[1].Duration != 3 {
		t.Errorf("ptt duration=%d want 3", elems[1].Duration)
	}
}

func TestSelfMessageUsesPostTypeMessage(t *testing.T) {
	_, segs := projectMediaElements(t)
	if len(segs) == 0 {
		t.Fatal("no segments")
	}
	p := convert.New(selfUIN, "array", true)
	out, err := p.Event(model.Event{
		Kind:     model.KindFriendMessage,
		SelfUIN:  selfUIN,
		UserID:   selfUIN,
		PeerID:   10002,
		Seq:      2,
		Elements: []model.Element{{Type: model.ElemText, Text: "hi"}},
	})
	if err != nil {
		t.Fatalf("Event: %v", err)
	}
	// A private self message must not look like input, or the consumer answers
	// itself in a loop; the standard form for this direction is message_sent.
	if out["post_type"] != "message_sent" {
		t.Errorf("post_type=%v want message_sent for a private self message", out["post_type"])
	}
	if out["self_id"] != int64(selfUIN) {
		t.Errorf("self_id=%v want %d", out["self_id"], selfUIN)
	}
	sender := out["sender"].(map[string]any)
	if sender["user_id"] != int64(selfUIN) {
		t.Errorf("sender.user_id=%v want %d", sender["user_id"], selfUIN)
	}
	if _, hasMsgID := out["message_id"]; !hasMsgID {
		t.Error("message_id missing")
	}
}
