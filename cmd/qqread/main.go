// Command qqread attaches to the hook pipe and dumps the captured
// string channel to a JSONL file.
package main

import (
	_ "obrt/internal/winconsole"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"

	"obrt/internal/bridge/qqsrc"
	"obrt/internal/host/qq"
	"obrt/internal/protocol/frames"
	"obrt/internal/protocol/wire"
)

func main() {
	pipe := flag.String("pipe", "breezeflow24", "pipe prefix")
	pid := flag.Int("pid", 0, "QQ main pid (0 = auto)")
	out := flag.String("out", `build\capture.jsonl`, "output file")
	dur := flag.Duration("dur", 30*time.Second, "capture duration")
	limit := flag.Int("limit", 2000, "max events")
	interval := flag.Duration("interval", 250*time.Millisecond, "napi poll interval")
	dumpRaw := flag.Bool("raw", false, "also emit entries that are not classifiable events")
	flag.Parse()

	target := uint32(*pid)
	if target == 0 {
		procs, err := qq.FindProcesses("QQ.exe")
		if err != nil {
			fmt.Fprintln(os.Stderr, "qqread:", err)
			os.Exit(1)
		}
		main, _ := qq.MainProcess("QQ.exe")
		target = main.PID
		if target == 0 && len(procs) > 0 {
			target = procs[0].PID
		}
	}

	conn, err := qq.DialPipe(fmt.Sprintf("%s.%d", *pipe, target), 1<<20)
	if err != nil {
		fmt.Fprintln(os.Stderr, "qqread:", err)
		os.Exit(1)
	}
	defer conn.Close()
	fmt.Printf("attached pid=%d\n", target)

	// The server greets with a hello frame; drain it so the first read
	// below lines up with the first ack.
	if _, err := conn.ReadFrame(); err != nil {
		fmt.Fprintln(os.Stderr, "qqread: hello:", err)
		os.Exit(1)
	}

	f, err := os.Create(*out)
	if err != nil {
		fmt.Fprintln(os.Stderr, "qqread:", err)
		os.Exit(1)
	}
	defer f.Close()

	enc := json.NewEncoder(f)
	deadline := time.Now().Add(*dur)
	var lastSeq int64 = -1
	emitted, polled, strCalls, unique := 0, 0, 0, 0

	for time.Now().Before(deadline) && emitted < *limit {
		cmd, _ := json.Marshal(map[string]any{
			"v": 1, "t": "command", "id": fmt.Sprintf("q%d", polled),
			"body": map[string]any{"op": "napi"},
		})
		if err := conn.WriteFrame(cmd); err != nil {
			fmt.Fprintln(os.Stderr, "write:", err)
			break
		}
		raw, err := conn.ReadFrame()
		if err != nil {
			fmt.Fprintln(os.Stderr, "read:", err)
			break
		}
		polled++

		var ack struct {
			T    string `json:"t"`
			Body struct {
				OK   bool `json:"ok"`
				Data struct {
					StrCalls  int      `json:"strCalls"`
					StrLogged int      `json:"strLogged"`
					Messages  []string `json:"messages"`
					Seqs      []int64  `json:"seqs"`
				} `json:"data"`
			} `json:"body"`
		}
		if err := json.Unmarshal(raw, &ack); err != nil || ack.T != wire.TAck {
			continue
		}
		strCalls = ack.Body.Data.StrCalls

		entries := qqsrc.JoinContinuations(ack.Body.Data.Messages, ack.Body.Data.Seqs, &lastSeq)
		unique += len(entries)
		for _, ce := range entries {
			entry := ce.Text
			if std := frames.Classify(entry); std != nil {
				if err := enc.Encode(std); err != nil {
					return
				}
				emitted++
			} else if *dumpRaw {
				if err := enc.Encode(map[string]any{"t": "raw", "seq": ce.Seq, "text": entry}); err != nil {
					return
				}
				emitted++
			}
			if emitted >= *limit {
				break
			}
		}

		time.Sleep(*interval)
	}

	fmt.Printf("polled=%d strCalls=%d unique=%d emitted=%d -> %s\n",
		polled, strCalls, unique, emitted, *out)
}
