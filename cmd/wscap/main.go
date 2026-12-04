package main

// wscap: connects to the OneBot WS endpoint and prints event frames.
import (
	_ "obrt/internal/winconsole"
	"fmt"
	"os"
	"time"

	"github.com/gorilla/websocket"
)

func main() {
	addr := "ws://127.0.0.1:3001/"
	if len(os.Args) > 1 {
		addr = os.Args[1]
	}
	conn, _, err := websocket.DefaultDialer.Dial(addr, nil)
	if err != nil {
		fmt.Fprintln(os.Stderr, "dial:", err)
		os.Exit(1)
	}
	defer conn.Close()
	deadline := time.Now().Add(120 * time.Second)
	conn.SetReadDeadline(time.Now().Add(120 * time.Second))
	n := 0
	for time.Now().Before(deadline) {
		_, raw, err := conn.ReadMessage()
		if err != nil {
			break
		}
		fmt.Println(string(raw))
		n++
	}
	fmt.Fprintln(os.Stderr, "frames:", n)
	os.Exit(0)
}
