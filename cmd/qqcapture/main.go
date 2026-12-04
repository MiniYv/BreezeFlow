// Command qqcapture turns the hook pipe into a stream of OneBot-shaped
// message events.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"sort"
	"strconv"
	"time"

	"obrt/internal/host/qq"
	"obrt/internal/session"
	"obrt/internal/protocol/frames"
	"obrt/internal/protocol/onebot"
	// Side effect: switches this console to UTF-8.
	_ "obrt/internal/winconsole"
)

func main() {
	pipe := flag.String("pipe", "breezeflow24", "pipe prefix")
	pid := flag.Int("pid", 0, "QQ pid (0 = the process with a pipe)")
	interval := flag.Duration("interval", 400*time.Millisecond, "poll interval")
	dur := flag.Duration("dur", 0, "stop after this long (0 = run until interrupted)")
	out := flag.String("out", "", "append events to this file as JSONL")
	// -onebot renders message posts in the OneBot v11 shape instead of the
	// internal frame, so the same capture feeds a standard consumer directly.
	onebotOut := flag.Bool("onebot", false, "emit OneBot v11 message events")
	msgFormat := flag.String("msg", "array", "OneBot message form: array|string (with -onebot)")
	selfID := flag.Int64("self", 0, "self QQ account for OneBot self_id")
	verbose := flag.Bool("v", false, "log poll statistics to stderr")
	flag.Parse()

	target := uint32(*pid)
	if target == 0 {
		var err error
		target, err = pickPID(*pipe)
		if err != nil {
			fmt.Fprintln(os.Stderr, "qqcapture:", err)
			os.Exit(1)
		}
	}

	conn, err := qq.DialPipe(fmt.Sprintf("%s.%d", *pipe, target), 4<<20)
	if err != nil {
		fmt.Fprintln(os.Stderr, "qqcapture:", err)
		os.Exit(1)
	}
	defer conn.Close()
	if _, err := conn.ReadFrame(); err != nil {
		fmt.Fprintln(os.Stderr, "qqcapture: hello:", err)
		os.Exit(1)
	}
	fmt.Fprintf(os.Stderr, "qqcapture: attached pid=%d\n", target)

	var sink *os.File
	if *out != "" {
		sink, err = os.OpenFile(*out, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			fmt.Fprintln(os.Stderr, "qqcapture:", err)
			os.Exit(1)
		}
		defer sink.Close()
	}

	seen := map[string]bool{}
	chatTypes := map[string]int{}
	texts := frames.NewTextIndex()
	deadline := time.Time{}
	if *dur > 0 {
		deadline = time.Now().Add(*dur)
	}
	eo := emitOpts{onebot: *onebotOut, format: onebot.FormatArray, selfID: *selfID}
	if f, ok := onebot.ParseMessageFormat(*msgFormat); ok {
		eo.format = f
	}

	// Resolve conversation uids to account numbers over the same pipe.
	//
	uinCache := map[string]int64{}
	if rpcOK := qq.NewRPCFromConn(conn, target); rpcOK != nil {
		svc := qq.NewService(rpcOK)
		eo.uinOf = func(uid string) int64 {
			if v, ok := uinCache[uid]; ok {
				return v
			}
			v, err := svc.ResolveUin(uid)
			if err != nil {
				uinCache[uid] = 0
				return 0
			}
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				uinCache[uid] = 0
				return 0
			}
			uinCache[uid] = n
			return n
		}
	}
	polls, entries, emitted := 0, 0, 0

	for {
		if !deadline.IsZero() && time.Now().After(deadline) {
			break
		}
		batch, err := poll(conn, polls)
		if err != nil {
			fmt.Fprintln(os.Stderr, "qqcapture: poll:", err)
			break
		}
		polls++
		entries += len(batch)

		// Chat types are paired within the batch before the records are
		// parsed, so a private chat is classified even when its own line
		// carries no chatType field.
		frames.ScanChatTypes(batch, chatTypes)
		texts.Feed(batch)

		for _, line := range batch {
			// Two sources, in order of usefulness:
			//   notification -> full text plus the conversation name, real-time
			if std := frames.Classify(line); std != nil && std.Kind == "message" && std.Content != "" {
				emit(std, seen, &emitted, sink, eo)
			}
			mc := frames.ParseMsgCache(line)
			if mc == nil {
				continue
			}
			for _, ev := range frames.MsgCacheToEvents(mc, chatTypes, texts.Resolve) {
				emit(ev, seen, &emitted, sink, eo)
			}
		}
		time.Sleep(*interval)
	}

	if *verbose {
		fmt.Fprintf(os.Stderr, "qqcapture: polls=%d entries=%d events=%d peers=%d\n",
			polls, entries, emitted, len(chatTypes))
	}
}

// emit prints one event, deduplicated.
//
type emitOpts struct {
	onebot bool
	format onebot.MessageFormat
	selfID int64
	// uinOf turns a conversation uid into an account number. QQ's notification
	// carries the conversation uid but not the sender's number, and OneBot's
	// user_id is a number, so this fills the gap. Nil when the channel cannot
	// answer, in which case user_id stays 0 rather than being guessed.
	uinOf func(uid string) int64
}

func emit(ev *frames.StandardEventFrame, seen map[string]bool, emitted *int, sink *os.File, o emitOpts) {
	// Fill a numeric user_id from the conversation uid when it can be resolved.
	// A private conversation's uid IS the other party, so this is exact there;
	// group notifications carry no sender uid at all, so it stays 0.
	if ev.Peer != 0 && ev.PeerUID != "" && o.uinOf != nil {
		if v := o.uinOf(ev.PeerUID); v != 0 {
			ev.Peer = v
		}
	}

	key := ev.MsgID
	if key == "" {
		key = ev.PeerUID + "|" + ev.Sender + "|" + ev.Content
	}
	if seen[key] {
		return
	}
	seen[key] = true
	*emitted++

	var body any = ev
	if o.onebot {
		if ob := onebot.FromFrame(ev, o.format, o.selfID); ob != nil {
			body = ob
		}
		// Non-message frames have no OneBot message post; skip them rather than
		// emitting a half-filled event a standard consumer would reject.
		if body == ev {
			return
		}
	}
	line, err := json.Marshal(body)
	if err != nil {
		return
	}
	fmt.Println(string(line))
	if sink != nil {
		sink.Write(line)
		sink.Write([]byte("\n"))
	}
}

// poll asks the server for the newest ring window.
func poll(conn session.Conn, seq int) ([]string, error) {
	cmd, err := json.Marshal(map[string]any{
		"v": 1, "t": "command", "id": fmt.Sprintf("c%d", seq),
		"body": map[string]any{"op": "napi"},
	})
	if err != nil {
		return nil, err
	}
	if err := conn.WriteFrame(cmd); err != nil {
		return nil, err
	}
	raw, err := conn.ReadFrame()
	if err != nil {
		return nil, err
	}
	var ack struct {
		Body struct {
			Data struct {
				Messages []string `json:"messages"`
			} `json:"data"`
		} `json:"body"`
	}
	if err := json.Unmarshal(raw, &ack); err != nil {
		return nil, nil
	}
	return ack.Body.Data.Messages, nil
}

// pickPID finds the QQ process that actually serves a hook pipe.
//
// Several processes load the proxy, but only those that loaded wrapper.node
// accept commands. Asking each one and keeping the first that answers is more
// reliable than guessing from memory usage.
func pickPID(prefix string) (uint32, error) {
	procs, err := qq.FindProcesses("QQ.exe")
	if err != nil || len(procs) == 0 {
		return 0, fmt.Errorf("QQ.exe not running")
	}
	ids := make([]int, 0, len(procs))
	for _, p := range procs {
		ids = append(ids, int(p.PID))
	}
	sort.Ints(ids)
	for _, id := range ids {
		conn, err := qq.DialPipe(fmt.Sprintf("%s.%d", prefix, id), 1<<20)
		if err != nil {
			continue
		}
		_, err = conn.ReadFrame()
		conn.Close()
		if err == nil {
			return uint32(id), nil
		}
	}
	return 0, fmt.Errorf("no process answered on %s.<pid>", prefix)
}
