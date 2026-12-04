package qqsrc

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"obrt/internal/model"
	"obrt/internal/protocol/frames"
	"obrt/internal/protocol/wire"
)

// Reader polls a hook pipe, classifies the capture stream and emits
// normalized model events. It bridges the DLL capture layer into the
// runtime event pipeline.
type Reader struct {
	conn       PipeConn
	selfUIN    int64
	pollEvery  time.Duration
	onIdentity func(Identity)
	// onHello receives the pid from the hello frame, which is the only process
	// identity a non-pipe transport can offer.
	onHello func(pid uint32, uin int64, nick string)
	// lastSeq is the high-water ring sequence already delivered. The pipe
	// re-serves a rolling window, so sequence - not content - is what
	// distinguishes "already seen" from "sent twice on purpose".
	lastSeq int64
	// mu serialises the request/response pairs. The pipe serves one client and
	// every exchange is write-then-read, so a command issued from another
	// goroutine (a send) must not interleave with the polling loop.
	mu sync.Mutex

	// chatTypes pairs a conversation with its kind from sibling records, and
	// texts rejoins a truncated summary with the full message text.
	chatTypes map[string]int
	texts     *frames.TextIndex
	// emitted deduplicates records that the rolling window re-serves. The ring
	// replays a window on every poll, so without this the same message would be
	// emitted again each time it stays in view.
	emitted map[string]struct{}
	// uinOf converts a conversation uid to an account number. Optional: when it
	// is absent or fails, user_id stays 0 rather than being guessed.
	uinOf func(uid string) int64
	// members derives join/leave/card/admin events from member records.
	members *MemberTracker
	// hints carries context that a notification lacks: the conversation number
	// and chat kind come from adjacent records.
	hints *hintState
	// onRaw receives the source record for every emitted message. It exists to
	// answer "what exactly did QQ write for this message" without guessing.
	onRaw func(string)
	// selfNick is this account's display name. A message this account sends from
	// any client returns through the capture with that name as the sender prefix,
	// which is how it is recognised as self-sent.
	selfNick string
}

// PipeConn is the minimal pipe client contract (satisfied by the hook
// pipe dialer and by tests).
type PipeConn interface {
	ReadFrame() ([]byte, error)
	WriteFrame(b []byte) error
	Close() error
}

// New creates a reader over an established pipe connection.
func New(conn PipeConn, selfUIN int64) *Reader {
	return &Reader{
		conn:      conn,
		selfUIN:   selfUIN,
		pollEvery: 400 * time.Millisecond,
		lastSeq:   -1,
		chatTypes: map[string]int{},
		texts:     frames.NewTextIndex(),
		emitted:   map[string]struct{}{},
		members:   NewMemberTracker(),
		hints:     newHintState(),
	}
}

// OnRaw registers a callback that receives the record behind each event.
func (r *Reader) OnRaw(cb func(string)) { r.onRaw = cb }

// OnHello registers the hello-frame consumer (pid, uin, nick).
func (r *Reader) OnHello(cb func(pid uint32, uin int64, nick string)) { r.onHello = cb }

// OnSelfIdentity records this account's own uin and display name.
//
// A message sent from the phone or from the desktop UI is not reported by any
// local send path -- it exists only in the capture, prefixed with this name.
func (r *Reader) OnSelfIdentity(uin int64, nick string) {
	if uin > 0 {
		r.selfUIN = uin
	}
	if nick != "" {
		r.selfNick = nick
	}
}

// Run polls until the pipe fails or stop fires. Events are emitted as
// model.Event values matching the runtime's kinds.
func (r *Reader) Run(emitter func(model.Event), stop <-chan struct{}) error {

	// drain hello, but keep its pid: the host side has no other way to learn which
	// process the module landed in, and the panel needs it to mark one process as
	// injected rather than reporting none.
	if raw, err := r.conn.ReadFrame(); err != nil {
		return fmt.Errorf("hello: %w", err)
	} else {
		var f wire.Frame
		if json.Unmarshal(raw, &f) == nil && f.T == wire.THello {
			var h wire.Hello
			if json.Unmarshal(f.Body, &h) == nil {
				if h.UIN > 0 {
					r.OnSelfIdentity(h.UIN, h.Nickname)
				}
				if r.onHello != nil {
					r.onHello(h.PID, h.UIN, h.Nickname)
				}
			}
		}
	}
	seq := int64(0)
	/* pinned notifications are content-deduped; the ring itself is
	 * sequence-deduped in JoinContinuations */
	seen := make(map[string]struct{})
	for {
		select {
		case <-stop:
			return nil
		default:
		}
		cmd, _ := json.Marshal(map[string]any{
			"v": 1, "t": "command", "id": fmt.Sprintf("r%d", seq),
			"body": map[string]any{"op": "napi"},
		})
		raw, err := r.RoundTrip(cmd)
		if err != nil {
			return err
		}
		var f wire.Frame
		if json.Unmarshal(raw, &f) != nil || f.T != "ack" {
			continue
		}
		var body struct {
			OK   bool `json:"ok"`
			Data struct {
				Messages []string `json:"messages"`
				Seqs     []int64  `json:"seqs"`
			} `json:"data"`
		}
		if json.Unmarshal(f.Body, &body) != nil || !body.OK {
			continue
		}
		/* pinned self-sent notifications ride along each round */
		r.drainPins(emitter, seen)
		batch := make([]string, 0, len(body.Data.Messages))
		for _, ce := range JoinContinuations(body.Data.Messages, body.Data.Seqs, &r.lastSeq) {
			batch = append(batch, ce.Text)
		}
		/* Chat kinds are paired across the batch before any record is parsed: a
		 * private record carries no chatType of its own, so the type comes from a
		 * sibling line. Without this a group message is filed as a private one,
		 * which is a wrong verdict rather than a missing field. */
		frames.ScanChatTypes(batch, r.chatTypes)
		r.texts.Feed(batch)

		for _, entry := range batch {
			// Member records describe a whole member rather than a delta, so they
			// are compared against the previous state and only a real change is
			// reported. This is the group_increase/decrease/card/admin family.
			for _, ev := range r.members.Consume(entry, r.selfUIN) {
				emitter(ev)
			}
			if id, ok := ExtractIdentity(entry); ok {
				if id.UIN > 0 && r.selfUIN == 0 {
					r.selfUIN = id.UIN
				}
				if r.onIdentity != nil {
					r.onIdentity(id)
				}
			}
			// Message events are not produced here.
			//
			r.hints.observe(entry)
			if r.onRaw != nil {
				if std := frames.Classify(entry); std != nil && std.Kind == "message" {
					r.onRaw(entry)
				}
			}
		}
		select {
		case <-stop:
			return nil
		case <-time.After(r.pollEvery):
		}
	}
}

// CaptureEntry is one ring record after continuation chunks are rejoined.
type CaptureEntry struct {
	Seq  int64
	Text string
}

// continuationBody reports whether a ring record is the tail of a chunked
// message and returns the remainder.
func continuationBody(m string) (string, bool) {
	for _, p := range []string{"STR8+ ", "STR16+ "} {
		if strings.HasPrefix(m, p) {
			return m[len(p):], true
		}
	}
	return "", false
}

// joinContinuations rebuilds messages the hook split across ring slots and
// drops records already delivered. Dedup is by sequence, not content: two
func JoinContinuations(msgs []string, seqs []int64, last *int64) []CaptureEntry {
	out := make([]CaptureEntry, 0, len(msgs))
	for i, m := range msgs {
		var sq int64 = -1
		if i < len(seqs) {
			sq = seqs[i]
		}
		if rest, ok := continuationBody(m); ok {
			if len(out) > 0 {
				out[len(out)-1].Text += " " + rest
			}
			continue
		}
		if sq >= 0 && sq <= *last {
			continue
		}
		out = append(out, CaptureEntry{Seq: sq, Text: m})
	}
	if len(out) > 0 {
		if s := out[len(out)-1].Seq; s > *last {
			*last = s
		}
	}
	return out
}

func toModelEvent(f *frames.StandardEventFrame, selfUIN int64, uinOf func(string) int64) (model.Event, bool) {
	return toModelEventSelf(f, selfUIN, "", uinOf)
}

// toModelEventSelf is toModelEvent plus this account's own display name.
//
// The name matters because a message this account sends from the phone or from
// the desktop UI reaches us only through the capture, with that name as the
// sender prefix; without it the message would be filed as an incoming one.
func toModelEventSelf(f *frames.StandardEventFrame, selfUIN int64, selfNick string,
	uinOf func(string) int64) (model.Event, bool) {
	if f.Kind != "message" || f.Content == "" {
		return model.Event{}, false
	}
	ev := model.Event{
		Time:    time.Unix(f.Time, 0),
		SelfUIN: selfUIN,
		UserID:  f.Uin,
		Seq:     time.Now().UnixMilli(), // hook stream has no canonical seq per entry
		Elements: []model.Element{
			{Type: model.ElemText, Text: f.Content},
		},
	}
	/* A recent-contact notification carries the conversation name and the full
	 * summary, but no chatType. Two signals replace it: the sender prefix (only a
	 * group prefixes the sender, and Classify has already split it out of Content)
	 * and the chat kind collected from the sibling tray record. */
	if f.Name == "recentContactNotification" {
		ev.Nick = f.Sender
		group := f.Chat == "group" || (f.Chat == "" && f.Sender != "")
		if group {
			ev.Kind = model.KindGroupMessage
			ev.GroupID = f.Peer
			if ev.GroupID == 0 {
				ev.GroupID = parseNumeric(f.PeerUID)
			}
		} else {
			ev.Kind = model.KindFriendMessage
			ev.PeerID = selfUIN
		}
		// This account's own message, sent from any client.
		if selfUIN > 0 && selfNick != "" && f.Sender == selfNick {
			ev.UserID = selfUIN
		}
		return ev, true
	}
	switch f.ChatType() {
	case 1:
		ev.Kind = model.KindFriendMessage
		ev.PeerID = f.Uin
		ev.Nick = f.Sender
		// The peer of a private chat is the conversation uid; converting it is
		// what gives the event a real user_id.
		if ev.PeerID == 0 && uinOf != nil && f.PeerUID != "" {
			ev.PeerID = uinOf(f.PeerUID)
			ev.UserID = ev.PeerID
		}
	case 2:
		ev.Kind = model.KindGroupMessage
		ev.GroupID = f.Peer
		ev.Nick = f.Sender
	default:
		return model.Event{}, false
	}
	return ev, true
}

// parseNumeric reads a plain decimal id, returning 0 for anything else.
func parseNumeric(s string) int64 {
	if s == "" {
		return 0
	}
	var v int64
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0
		}
		v = v*10 + int64(s[i]-'0')
	}
	return v
}

// dedupKey identifies a message uniquely across polls: same sender,
// same peer, same text, same QQ timestamp means one message.
func dedupKey(ev *model.Event) string {
	return fmt.Sprintf("%d|%d|%d|%s", ev.UserID, ev.GroupID, ev.Time.Unix(), rawText(ev))
}

func rawText(ev *model.Event) string {
	if len(ev.Elements) == 0 {
		return ""
	}
	return ev.Elements[0].Text
}

// ExtractText strips log prefixes from a notification payload if present.
func ExtractText(content string) string {
	if i := strings.Index(content, "："); i > 0 && i < 32 {
		return content[i+len("："):]
	}
	if i := strings.Index(content, ": "); i > 0 && i < 32 {
		return content[i+2:]
	}
	return content
}
