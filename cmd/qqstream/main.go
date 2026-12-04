package main

// qqstream: connects to the live hook pipe, classifies the capture stream,
// and prints normalized frames in object or array format.
import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"

	"obrt/internal/host/qq"
	"obrt/internal/protocol/frames"
	"obrt/internal/protocol/wire"
	// Side effect: switches this console to UTF-8 before any frame is
	// printed. Without it the captured Chinese renders as GBK mojibake.
	_ "obrt/internal/winconsole"
)

func main() {
	format := flag.String("format", "object", "object | array")
	out := flag.String("o", "", "write raw captures to file")
	flag.Parse()
	if flag.NArg() < 1 {
		fmt.Fprintln(os.Stderr, "usage: qqstream [-format object|array] [-o cap.json] <pipe-name>")
		os.Exit(2)
	}
	fm := frames.FormatObject
	if *format == "array" {
		fm = frames.FormatArray
	}

	conn, err := qq.DialPipe(flag.Arg(0), 1<<20)
	if err != nil {
		fmt.Fprintln(os.Stderr, "dial:", err)
		os.Exit(1)
	}
	defer conn.Close()

	raw, err := conn.ReadFrame()
	if err != nil {
		fmt.Fprintln(os.Stderr, "hello:", err)
		os.Exit(1)
	}
	var hello wire.Frame
	_ = json.Unmarshal(raw, &hello)

	var capFile *os.File
	if *out != "" {
		capFile, _ = os.Create(*out)
		defer capFile.Close()
	}

	enc := bufio.NewWriter(os.Stdout)
	defer enc.Flush()

	var seq int64
	for {
		cmd, _ := json.Marshal(map[string]any{
			"v": 1, "t": "command", "id": fmt.Sprintf("s%d", seq),
			"body": map[string]any{"op": "napi"},
		})
		if err := conn.WriteFrame(cmd); err != nil {
			fmt.Fprintln(os.Stderr, "write:", err)
			os.Exit(1)
		}
		raw, err := conn.ReadFrame()
		if err != nil {
			fmt.Fprintln(os.Stderr, "read:", err)
			os.Exit(1)
		}
		var f wire.Frame
		if json.Unmarshal(raw, &f) != nil || f.T != "ack" {
			continue
		}
		if capFile != nil {
			capFile.Write(raw)
			capFile.Write([]byte("\n"))
		}
		var body struct {
			OK  bool `json:"ok"`
			Data struct {
				Messages []string `json:"messages"`
			} `json:"data"`
		}
		_ = json.Unmarshal(f.Body, &body)
		for _, entry := range body.Data.Messages {
			std := frames.Classify(entry)
			if std == nil {
				continue
			}
			seq++
			std.Seq = seq
			std.T = frames.TypeEvent
			line, err := std.Render(fm)
			if err != nil {
				continue
			}
			enc.Write(line)
			enc.WriteByte('\n')
		}
		enc.Flush()
		time.Sleep(1500 * time.Millisecond)
	}
}
