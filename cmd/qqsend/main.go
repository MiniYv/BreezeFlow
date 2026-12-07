// Command qqsend sends a text message through QQ's own message service.
//
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strconv"
	"context"
	"time"

	"obrt/internal/host/qq"
	"obrt/internal/protocol/onebot"
	// Side effect: switches this console to UTF-8.
	_ "obrt/internal/winconsole"
)

func main() {
	chat := flag.Int("chat", 0, "1 = private, 2 = group")
	peer := flag.String("peer", "", "group number, or a person's account number")
	text := flag.String("text", "", "message text")
	pid := flag.Int("pid", 0, "QQ pid (0 = auto-detect)")
	self := flag.String("self", "0", "this account number, for self_id")
	timeout := flag.Duration("timeout", 25*time.Second, "how long to wait for QQ")
	trustPipe := flag.Bool("trust-pipe", false, "explicitly allow the predictable breezeflow24 pipe")
	flag.Parse()

	if *chat != qq.ChatPrivate && *chat != qq.ChatGroup {
		fmt.Fprintln(os.Stderr, "qqsend: -chat must be 1 (private) or 2 (group)")
		os.Exit(2)
	}
	if *peer == "" || *text == "" {
		fmt.Fprintln(os.Stderr, `usage: qqsend -trust-pipe -chat 2 -peer 10003 -text "hello"`)
		os.Exit(2)
	}
	if !*trustPipe {
		fmt.Fprintln(os.Stderr, "qqsend: -trust-pipe is required to allow the predictable local hook pipe")
		os.Exit(2)
	}
	qq.ConfigureHookGuard(qq.HookGuardConfig{AllowPredictablePipe: true, PipeNamePattern: "breezeflow24"})

	selfID, _ := strconv.ParseInt(*self, 10, 64)

	target := uint32(*pid)
	if target == 0 {
		var err error
		target, err = pickPID()
		if err != nil {
			fmt.Fprintln(os.Stderr, "qqsend:", err)
			os.Exit(1)
		}
	}

	svc, err := qq.ConnectService(target)
	if err != nil {
		fmt.Fprintln(os.Stderr, "qqsend:", err)
		os.Exit(1)
	}
	defer svc.Close()

	deadline := time.Now().Add(*timeout)
	sctx, scancel := context.WithTimeout(context.Background(), *timeout)
	defer scancel()
	sent, err := svc.SendText(sctx, *chat, *peer, *text)
	if err != nil {
		fmt.Fprintf(os.Stderr, "qqsend: %v\n", err)
		os.Exit(1)
	}
	_ = deadline

	// Report the send as a OneBot "message_sent" post.
	//
	messageType := "group"
	var groupID, userID int64
	if *chat == qq.ChatGroup {
		groupID, _ = strconv.ParseInt(sent.Peer, 10, 64)
	} else {
		messageType = "private"
		userID, _ = strconv.ParseInt(sent.Peer, 10, 64)
	}
	ev := onebot.MessageSent(messageType, groupID, userID, sent.MessageID,
		sent.Text, onebot.FormatArray, selfID, sent.Time)
	if ev != nil {
		if b, err := json.Marshal(ev); err == nil {
			fmt.Println(string(b))
		}
	}
	fmt.Printf("sent: chat=%d peer=%s text=%q mid=%d\n", *chat, *peer, *text, sent.MessageID)
}

// pickPID finds the QQ process that serves the hook pipe, which is the main
// process -- the one that holds the message service.
func pickPID() (uint32, error) {
	main, err := qq.MainProcess("QQ.exe")
	if err == nil && main.PID != 0 {
		return main.PID, nil
	}
	procs, err := qq.FindProcesses("QQ.exe")
	if err != nil || len(procs) == 0 {
		return 0, fmt.Errorf("QQ.exe not running")
	}
	return procs[0].PID, nil
}
