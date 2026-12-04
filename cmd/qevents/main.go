// Command qevents prints the listener events QQ has dispatched.
//
// It exists to verify the capture ring without the full runtime: one call drains
// up to -max events, and -follow keeps draining so a live send can be watched.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"

	"obrt/internal/host/qq"
	_ "obrt/internal/winconsole"
)

func main() {
	pid := flag.Int("pid", 0, "QQ main pid (0 = auto)")
	max := flag.Int("max", 16, "events per drain")
	follow := flag.Duration("follow", 0, "keep draining for this long")
	raw := flag.Bool("raw", false, "print the raw payload instead of a summary")
	flag.Parse()

	target := uint32(*pid)
	if target == 0 {
		main, _ := qq.MainProcess("QQ.exe")
		target = main.PID
		if target == 0 {
			fmt.Fprintln(os.Stderr, "qevents: QQ.exe not running")
			os.Exit(1)
		}
	}

	conn, err := qq.DialPipe(fmt.Sprintf("breezeflow24.%d", target), 8<<20)
	if err != nil {
		fmt.Fprintln(os.Stderr, "qevents:", err)
		os.Exit(1)
	}
	defer conn.Close()
	if _, err := conn.ReadFrame(); err != nil {
		fmt.Fprintln(os.Stderr, "qevents: hello:", err)
		os.Exit(1)
	}
	rt := qq.ConnRoundTripper(conn)

	drain := func() int {
		evs, dropped, err := qq.DrainEvents(rt, *max)
		if err != nil {
			fmt.Fprintln(os.Stderr, "qevents:", err)
			return 0
		}
		if dropped > 0 {
			fmt.Fprintf(os.Stderr, "qevents: %d dropped (payload too large)\n", dropped)
		}
		for _, e := range evs {
			if *raw {
				fmt.Printf("%s %s\n", e.Name, string(e.Payload))
				continue
			}
			fmt.Printf("%-24s %d bytes  %s\n", e.Name, len(e.Payload), summarize(e.Payload))
		}
		return len(evs)
	}

	total := drain()
	if *follow <= 0 {
		fmt.Printf("-- %d events --\n", total)
		return
	}
	deadline := time.Now().Add(*follow)
	for time.Now().Before(deadline) {
		time.Sleep(300 * time.Millisecond)
		total += drain()
	}
	fmt.Printf("-- %d events --\n", total)
}

// summarize shows who said what, which is all a human needs to judge an event.
func summarize(payload []byte) string {
	var outer []json.RawMessage
	if err := json.Unmarshal(payload, &outer); err != nil || len(outer) == 0 {
		return "(unparsed)"
	}
	// The first element is either the message list or, for callbacks that pass
	// the payload as `this`, the receiver object.
	var list []struct {
		MsgID       string `json:"msgId"`
		ChatType    int    `json:"chatType"`
		PeerUID     string `json:"peerUid"`
		SenderUID   string `json:"senderUid"`
		SenderUin   string `json:"senderUin"`
		PeerName    string `json:"peerName"`
		SendNick    string `json:"sendNickName"`
		SendMember  string `json:"sendMemberName"`
		MsgTime     string `json:"msgTime"`
		MsgSeq      string `json:"msgSeq"`
		Elements    []struct {
			ElementType int `json:"elementType"`
			TextElement struct {
				Content string `json:"content"`
			} `json:"textElement"`
			GrayTip struct {
				Revoke struct {
					OperatorNick string `json:"operatorNick"`
					OrigSender   string `json:"origMsgSenderUid"`
				} `json:"revokeElement"`
			} `json:"grayTipElement"`
		} `json:"elements"`
	}
	if err := json.Unmarshal(outer[0], &list); err != nil {
		return "(not a message list) " + string(outer[0])[:min(80, len(outer[0]))]
	}
	if len(list) == 0 {
		return "(empty list)"
	}
	m := list[0]
	text := ""
	for _, el := range m.Elements {
		if el.TextElement.Content != "" {
			text = el.TextElement.Content
			break
		}
		if el.GrayTip.Revoke.OperatorNick != "" || el.GrayTip.Revoke.OrigSender != "" {
			text = "[recall by " + el.GrayTip.Revoke.OperatorNick + "]"
			break
		}
	}
	who := m.SendNick
	if who == "" {
		who = m.SendMember
	}
	return fmt.Sprintf("n=%d peer=%s(%d) from=%s/%s %q", len(list), m.PeerName, m.ChatType, who, m.SenderUin, text)
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
