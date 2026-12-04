package qq

// diag.go makes one failed attach explain itself.
//
// A cold start used to surface as a single line ("QQ.exe not found" or "bridge
// not ready"), which hid whether the client path, the injection, the pipe, or
// the JS listener was the broken hop. Every hop now records a step in a Tracer;
// the steps go to the debug log and, on failure, to data/logs/attach-*.log.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"obrt/internal/obs"
)

// Reason codes: stable identifiers so a log line can be matched to a cause
// without reading the source. Keep them short and greppable.
const (
	ReasonNoClient     = "BF-ATTACH-NOQQ"       // client executable not located
	ReasonConflict     = "BF-ATTACH-CONFLICT"   // client already running, mode forbids attaching
	ReasonInjectFail   = "BF-INJECT-FAIL"       // manual map rejected or crashed
	ReasonPipeMissing  = "BF-PIPE-MISSING"      // module mapped but the pipe never answered
	ReasonBridgeNoPort = "BF-BRIDGE-NOLISTEN"   // script queued, 30011 never listened
	ReasonBridgeNoAck  = "BF-BRIDGE-NOACK"      // pipe answered, napi run never acknowledged
	ReasonNoListener   = "BF-BRIDGE-NOLISTENER" // 30011 listening, listener registration failed
)

// Tracer collects the decisions of one attach attempt.
type Tracer struct {
	mu    sync.Mutex
	lines []string
}

// NewTracer returns an empty tracer; a nil tracer tolerates every call so
// callers never need a nil check.
func NewTracer() *Tracer { return &Tracer{} }

// Addf appends one step.
func (t *Tracer) Addf(format string, args ...any) {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.lines = append(t.lines, fmt.Sprintf(format, args...))
	t.mu.Unlock()
}

// Lines returns a copy of the recorded steps.
func (t *Tracer) Lines() []string {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]string, len(t.lines))
	copy(out, t.lines)
	return out
}

// Flush prints the steps at debug level only: the normal log stays readable,
// while -log-level debug answers "why" without a rebuild.
func (t *Tracer) Flush(log *obs.Logger) {
	if t == nil || log == nil {
		return
	}
	for _, line := range t.Lines() {
		log.Debugf("[diag] %s", line)
	}
}

// Dump writes the steps plus the reason to data/logs/attach-<ts>.log and
// returns the path ("" when the directory is unavailable).
func (t *Tracer) Dump(reason string) string {
	return t.DumpPID(reason, 0)
}

// DumpPID writes a PID-qualified trace so concurrent/repeated failures cannot
// overwrite each other's evidence.
func (t *Tracer) DumpPID(reason string, pid uint32) string {
	if t == nil {
		return ""
	}
	root, err := dataRoot()
	if err != nil || root == "" {
		return ""
	}
	dir := filepath.Join(root, "logs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ""
	}
	suffix := ""
	if pid != 0 {
		suffix = fmt.Sprintf("-pid%d", pid)
	}
	name := filepath.Join(dir, "attach-"+time.Now().Format("20060102-150405.000")+suffix+".log")
	var b strings.Builder
	b.WriteString("reason: " + reason + "\n")
	b.WriteString("when:   " + time.Now().Format(time.RFC3339) + "\n")
	b.WriteString("---- steps ----\n")
	for _, line := range t.Lines() {
		b.WriteString(line + "\n")
	}
	if err := os.WriteFile(name, []byte(b.String()), 0o644); err != nil {
		return ""
	}
	return name
}

// dumpAndLog records the trace on failure and tells the operator where it went.
func dumpAndLog(t *Tracer, log *obs.Logger, reason string) {
	dumpAndLogPID(t, log, reason, 0)
}

func dumpAndLogPID(t *Tracer, log *obs.Logger, reason string, pid uint32) {
	if path := t.DumpPID(reason, pid); path != "" && log != nil {
		log.Warnf("diag: %s trace written to %s", reason, path)
	}
}
