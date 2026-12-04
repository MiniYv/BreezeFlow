package main

// qqprobelive: connects to the hook pipe inside a live QQ and queries state
// (napi report / ping) to verify the hook is capturing.
import (
	_ "obrt/internal/winconsole"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"obrt/internal/host/qq"
	"obrt/internal/protocol/wire"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: qqprobelive <pipe-name> [outfile]")
		os.Exit(2)
	}
	var outFile string
	if len(os.Args) > 2 {
		outFile = os.Args[2]
	}
	conn, err := qq.DialPipe(os.Args[1], 1<<20)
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
	fmt.Println("hello:", string(hello.Body))

	cmd, _ := json.Marshal(map[string]any{
		"v": 1, "t": "command", "id": "q1",
		"body": map[string]any{"op": "napi"},
	})
	if err := conn.WriteFrame(cmd); err != nil {
		fmt.Fprintln(os.Stderr, "write:", err)
		os.Exit(1)
	}
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		raw, err := conn.ReadFrame()
		if err != nil {
			fmt.Fprintln(os.Stderr, "read:", err)
			os.Exit(1)
		}
		var f wire.Frame
		if json.Unmarshal(raw, &f) != nil || f.T != "ack" {
			continue
		}
		fmt.Println("napi:", string(f.Body))
		if outFile != "" {
			os.WriteFile(outFile, raw, 0644)
		}
		return
	}
	fmt.Println("no napi ack in 30s")
	os.Exit(1)
}
