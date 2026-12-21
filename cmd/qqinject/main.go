//go:build windows

// Command qqinject attaches the BreezeFlow hook module to QQ, either by early
// injection into a suspended process (recommended: observes startup-time napi
// registration) or by attaching to a running client.
package main

import (
	_ "obrt/internal/winconsole"
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"

	"golang.org/x/sys/windows"

	"obrt/internal/host/qq"
)

type flags struct {
	dll      string
	pipe     string
	qqPath   string
	pid      int
	timeout  time.Duration
	wait     time.Duration
	spawn    bool
	replace  bool
	list     bool
	probe    bool
	napi     bool
	bytes    bool
	iat      bool
	attachOnly bool
	skipPing bool
}

func main() {
	var f flags
	flag.StringVar(&f.dll, "dll", `build\breezeflow_qq_v6.dll`, "hook module path")
	flag.StringVar(&f.pipe, "pipe", "breezeflow5", "pipe name prefix")
	flag.StringVar(&f.qqPath, "qq", "", "QQ.exe path (probed when empty)")
	flag.IntVar(&f.pid, "pid", 0, "pin a process id")
	flag.DurationVar(&f.timeout, "timeout", 60*time.Second, "attach/spawn timeout")
	flag.DurationVar(&f.wait, "wait", 0, "extra wait before querying")
	flag.BoolVar(&f.spawn, "spawn", false, "start QQ suspended, inject, then resume")
	flag.BoolVar(&f.replace, "replace", false, "stop the running QQ first (with -spawn)")
	flag.BoolVar(&f.list, "list", false, "list QQ processes and exit")
	flag.BoolVar(&f.probe, "probe", false, "query the module inventory")
	flag.BoolVar(&f.napi, "napi", false, "query captured napi class names")
	flag.BoolVar(&f.bytes, "bytes", false, "dump napi_define_class prologue bytes")
	flag.BoolVar(&f.iat, "iat", false, "dump wrapper.node import descriptors")
	flag.BoolVar(&f.attachOnly, "attach-only", false, "skip injection and only connect the pipe")
	flag.BoolVar(&f.skipPing, "no-ping", false, "skip the ping command")
	flag.Parse()

	if f.list {
		runList()
		return
	}
	if _, err := os.Stat(f.dll); err != nil {
		fmt.Fprintf(os.Stderr, "qqinject: hook module not found: %v\n", err)
		os.Exit(2)
	}

	conn, pid := attach(&f)
	defer conn.Close()
	fmt.Printf("attached pid=%d pipe=%s.%d\n", pid, f.pipe, pid)

	if f.wait > 0 {
		time.Sleep(f.wait)
	}
	if f.iat {
		raw := call(conn, "iat", "iat-1")
		fmt.Printf("iat: %s\n", string(raw))
		return
	}
	if f.bytes {
		raw := call(conn, "bytes", "bytes-1")
		fmt.Printf("bytes: %s\n", string(raw))
		return
	}
	if f.napi {
		runNapi(conn)
		return
	}
	if f.probe {
		runProbe(conn)
		return
	}
	if !f.skipPing {
		runPing(conn)
	}
}

type frameConn interface {
	ReadFrame() ([]byte, error)
	WriteFrame([]byte) error
	Close() error
}

func attach(f *flags) (frameConn, uint32) {
	if f.spawn {
		if f.replace {
			killQQ()
		}
		path := f.qqPath
		if path == "" {
			resolved, err := qq.ResolveQQPath()
			if err != nil {
				fail("resolve QQ path", err)
			}
			path = resolved
		}
		pid, err := qq.SpawnAndInject(path, f.dll, "")
		if err != nil {
			fail("spawn", err)
		}
		fmt.Printf("spawned pid=%d (suspended injection)\n", pid)
		return dial(f, pid)
	}

	proc, err := qq.EnsureRunning(f.qqPath, f.timeout)
	if err != nil {
		fail("find QQ", err)
	}
	pid := proc.PID
	if f.pid > 0 {
		pid = uint32(f.pid)
	}
	fmt.Printf("qq pid=%d exe=%s\n", pid, proc.Exe)
	if !f.attachOnly {
		if err := qq.Inject(pid, f.dll); err != nil {
			fail("inject", err)
		}
		fmt.Println("module injected")
	}
	return dial(f, pid)
}

func dial(f *flags, pid uint32) (frameConn, uint32) {
	name := fmt.Sprintf("%s.%d", f.pipe, pid)
	deadline := time.Now().Add(f.timeout)
	for {
		conn, err := qq.DialPipe(name, 1<<20)
		if err == nil {
			return conn, pid
		}
		if time.Now().After(deadline) {
			fail("connect "+name, err)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func killQQ() {
	procs, err := qq.FindProcesses("QQ.exe")
	if err != nil {
		return
	}
	for _, p := range procs {
		h, oerr := windows.OpenProcess(0x0001, false, p.PID)
		if oerr == nil {
			_ = windows.TerminateProcess(h, 0)
			windows.CloseHandle(h)
		}
	}
	time.Sleep(2 * time.Second)
}

func runList() {
	procs, err := qq.FindProcesses("QQ.exe")
	if err != nil {
		fail("list", err)
	}
	main, _ := qq.MainProcess("QQ.exe")
	for _, p := range procs {
		mark := ""
		if p.PID == main.PID {
			mark = " <main>"
		}
		fmt.Printf("pid=%d parent=%d exe=%s%s\n", p.PID, p.ParentPID, p.Exe, mark)
	}
}

func runNapi(conn frameConn) {
	raw := call(conn, "napi", "napi-1")
	var ack struct {
		Body struct {
			Data struct {
				Hook       int      `json:"hook"`
				CallHook   int    `json:"callHook"`
				CallCount  int64  `json:"callCount"`
				FnHook     int      `json:"fnHook"`
				Count      int      `json:"count"`
				ClassCalls int64    `json:"classCalls"`
				FnCalls    int64    `json:"fnCalls"`
				FileErrors int64    `json:"fileErrors"`
				Trace      []int64  `json:"trace"`
				Classes    []string `json:"classes"`
			} `json:"data"`
		} `json:"body"`
	}
	if err := json.Unmarshal(raw, &ack); err != nil {
		fmt.Printf("napi: %s\n", string(raw))
		return
	}
	fmt.Printf("hook=%d fnHook=%d classes=%d classCalls=%d fnCalls=%d fileErrors=%d\n",
		ack.Body.Data.Hook, ack.Body.Data.FnHook, ack.Body.Data.Count,
		ack.Body.Data.ClassCalls, ack.Body.Data.FnCalls, ack.Body.Data.FileErrors)
	fmt.Printf("callHook=%d callCount=%d\\n", ack.Body.Data.CallHook, ack.Body.Data.CallCount)
	fmt.Printf("trace=%v\n", ack.Body.Data.Trace)
	limit := len(ack.Body.Data.Classes)
	if limit > 100 {
		limit = 100
	}
	for _, name := range ack.Body.Data.Classes[:limit] {
		fmt.Printf("  %s\n", name)
	}
}

func runProbe(conn frameConn) {
	raw := call(conn, "probe", "probe-1")
	var ack struct {
		Body struct {
			Data struct {
				ProcessID uint32 `json:"processId"`
				Modules   []struct {
					Path string `json:"path"`
					Napi int    `json:"napi"`
				} `json:"modules"`
			} `json:"data"`
		} `json:"body"`
	}
	if err := json.Unmarshal(raw, &ack); err != nil {
		fmt.Printf("probe: %s\n", string(raw))
		return
	}
	fmt.Printf("probe pid=%d modules=%d\n", ack.Body.Data.ProcessID, len(ack.Body.Data.Modules))
	for _, m := range ack.Body.Data.Modules {
		if m.Napi == 1 {
			fmt.Printf("  napi: %s\n", m.Path)
		}
	}
}

func runPing(conn frameConn) {
	raw := call(conn, "ping", "ping-1")
	fmt.Printf("ack: %s\n", string(raw))
}

func call(conn frameConn, op, id string) []byte {
	cmd, _ := json.Marshal(map[string]any{
		"v": 1, "t": "command", "id": id,
		"body": map[string]any{"op": op},
	})
	if err := conn.WriteFrame(cmd); err != nil {
		fail("write "+op, err)
	}
	for i := 0; i < 8; i++ {
		raw, err := conn.ReadFrame()
		if err != nil {
			fail("read "+op, err)
		}
		if bytes.Contains(raw, []byte(`"t":"ack"`)) {
			return raw
		}
	}
	fail("read "+op, fmt.Errorf("no ack frame"))
	return nil
}

func fail(what string, err error) {
	fmt.Fprintf(os.Stderr, "qqinject: %s: %v\n", what, err)
	os.Exit(1)
}
