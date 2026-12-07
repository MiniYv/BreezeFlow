package main

import (
	_ "obrt/internal/winconsole"
	"context"
	"encoding/json"
	"fmt"
	"time"

	"obrt/internal/host/qq"
)

func main() {
	src := qq.New(qq.Config{
		ProcessName: "QQ.exe",
		DLLPath:     `build\breezeflow_nocrt.dll`,
		PipeName:    "breezeflow24",
		PID:         36472,
		HookGuard:   &qq.HookGuardConfig{AllowPredictablePipe: true, PipeNamePattern: "breezeflow24"},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	fmt.Println("accepting...")
	conn, err := src.Accept(ctx)
	if err != nil {
		fmt.Println("accept err:", err)
		return
	}
	defer conn.Close()
	fmt.Println("accepted, remote:", conn.Remote())
	fmt.Println("reading hello...")
	raw, err := conn.ReadFrame()
	if err != nil {
		fmt.Println("hello err:", err)
		return
	}
	head := string(raw)
	if len(head) > 120 {
		head = head[:120]
	}
	fmt.Println("hello:", head)
	cmd, _ := json.Marshal(map[string]any{
		"v": 1, "t": "command", "id": "t1",
		"body": map[string]any{"op": "napi"},
	})
	fmt.Println("writing napi op...")
	if err := conn.WriteFrame(cmd); err != nil {
		fmt.Println("write err:", err)
		return
	}
	fmt.Println("reading ack...")
	raw, err = conn.ReadFrame()
	if err != nil {
		fmt.Println("ack err:", err)
		return
	}
	var f map[string]any
	_ = json.Unmarshal(raw, &f)
	body, _ := json.Marshal(f["body"])
	s := string(body)
	if len(s) > 300 {
		s = s[:300]
	}
	fmt.Println("ack:", s)
}
