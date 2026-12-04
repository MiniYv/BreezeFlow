package obs

import (
	"fmt"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

type Logger struct {
	core   *core
	scope  string
	fields map[string]string
}

type core struct {
	mu      sync.RWMutex
	level   int32
	ring    *ring
	out     io.Writer
	subs    map[int64]chan Entry
	subNext int64
	cnt     counter
	file    *fileSink
}

// NewWithFile builds a logger that also appends every rendered line to path,
// retiring the previous day's file under a YYYY-MM-DD name. A failure to open the
// file must not stop the runtime: console and panel keep working either way.
func NewWithFile(level Level, ringSize int, out io.Writer, path string) *Logger {
	l := New(level, ringSize, out)
	if path != "" {
		if fs, err := openFileSink(path); err == nil {
			l.core.file = fs
		} else if out != nil {
			_, _ = io.WriteString(out, "log file unavailable: "+err.Error()+"\n")
		}
	}
	return l
}

// CloseFile stops the file sink; the ring and console are unaffected.
func (l *Logger) CloseFile() {
	if l == nil || l.core == nil {
		return
	}
	l.core.mu.Lock()
	fs := l.core.file
	l.core.file = nil
	l.core.mu.Unlock()
	fs.close()
}

func New(level Level, ringSize int, out io.Writer) *Logger {
	if out == nil {
		out = os.Stdout
	}
	return &Logger{core: &core{level: int32(level), ring: newRing(ringSize), out: out,
		subs: make(map[int64]chan Entry)}}
}

func (l *Logger) Scope(name string) *Logger {
	if l == nil {
		return nil
	}
	cp := *l
	if l.scope != "" {
		cp.scope = l.scope + "." + name
	} else {
		cp.scope = name
	}
	return &cp
}

func (l *Logger) With(kv ...string) *Logger {
	if l == nil {
		return nil
	}
	cp := *l
	merged := make(map[string]string, len(l.fields)+len(kv)/2)
	for k, v := range l.fields {
		merged[k] = v
	}
	for i := 0; i+1 < len(kv); i += 2 {
		merged[kv[i]] = kv[i+1]
	}
	cp.fields = merged
	return &cp
}

func (l *Logger) SetLevel(level Level) {
	if l == nil {
		return
	}
	atomic.StoreInt32(&l.core.level, int32(level))
}

func (l *Logger) Level() Level {
	if l == nil {
		return Info
	}
	return Level(atomic.LoadInt32(&l.core.level))
}

func (l *Logger) Debugf(format string, args ...any) { l.logf(Debug, format, args...) }
func (l *Logger) Infof(format string, args ...any)  { l.logf(Info, format, args...) }
func (l *Logger) Warnf(format string, args ...any)  { l.logf(Warn, format, args...) }
func (l *Logger) Errorf(format string, args ...any) { l.logf(Error, format, args...) }

// Raw writes a pre-formatted line (the event feed) straight to the console and
// the ring: it carries its own timestamp and level tag, so the generic prefix
// would duplicate them. Level filtering still applies via the threshold check.
func (l *Logger) Raw(line string) {
	if l == nil {
		return
	}
	if int32(Info) < atomic.LoadInt32(&l.core.level) {
		return
	}
	e := Entry{Time: time.Now().UnixMilli(), Level: Info, Scope: "feed", Fields: l.fields, Msg: line,
		Line: StripANSI(line)}
	// writePlain takes the read lock internally, so the write lock must not be
	// held here: add to the ring first, unlock, then write.
	l.core.mu.Lock()
	saved := l.core.ring.add(e)
	l.core.mu.Unlock()
	consoleEntry := saved
	if PlainConsole() {
		consoleEntry.Msg = StripConsoleMarks(StripANSI(consoleEntry.Msg))
	}
	l.core.writePlain(consoleEntry)
	l.core.writeFile(saved)
	l.core.fanout(saved, Info)
}

func (l *Logger) logf(level Level, format string, args ...any) {
	if l == nil || level < l.Level() {
		return
	}
	msg := format
	if len(args) > 0 {
		msg = fmt.Sprintf(format, args...)
	}
	e := Entry{Time: time.Now().UnixMilli(), Level: level, Scope: l.scope, Msg: msg}
	if len(l.fields) > 0 {
		e.Fields = make(map[string]string, len(l.fields))
		for k, v := range l.fields {
			e.Fields[k] = v
		}
	}
	l.core.emit(e, l.Level())
}

func (c *core) emit(e Entry, threshold Level) {
	c.cnt.inc(e.Level)
	// The plain line is what the WebUI shows; console colouring is separate.
	if e.Line == "" {
		e.Line = systemText(e)
	}
	saved := c.ring.add(e)
	c.writeConsole(saved)
	c.writeFile(saved)
	c.fanout(saved, threshold)
}

// writeFile appends one entry to the daily file.
//
// Two rules: no escape sequences ever reach the file (the console keeps its
// colours, the file stays greppable), and every line carries the full date in
// front of the time, so a file spanning midnight is still unambiguous -- the
// in-memory rendering only has hh:mm:ss.
func (c *core) writeFile(e Entry) {
	c.mu.RLock()
	fs := c.file
	c.mu.RUnlock()
	if fs == nil {
		return
	}
	line := e.Line
	if line == "" {
		line = systemText(e)
	}
	line = StripANSI(line)
	day := time.UnixMilli(e.Time).Format("2006-01-02")
	fs.write(day + " " + line + "\n")
}

// writePlain writes a pre-formatted feed line with no extra prefix: the line
// already carries its own timestamp and level tag.
func (c *core) writePlain(e Entry) {
	c.mu.RLock()
	out := c.out
	c.mu.RUnlock()
	_, _ = io.WriteString(out, e.Msg)
	_, _ = io.WriteString(out, "\n")
}

// writeConsole routes system lines through the shared feed renderer.
func (c *core) writeConsole(e Entry) {
	line := formatSystem(e)
	if PlainConsole() {
		line = StripConsoleMarks(StripANSI(line))
	}
	_, _ = io.WriteString(c.consoleOut(), line)
	_, _ = io.WriteString(c.consoleOut(), "\n")
}

// consoleOut returns the writer under lock.
func (c *core) consoleOut() io.Writer {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.out
}

func (c *core) fanout(e Entry, threshold Level) {
	if e.Level < threshold {
		return
	}
	c.mu.RLock()
	targets := make([]chan Entry, 0, len(c.subs))
	for _, ch := range c.subs {
		targets = append(targets, ch)
	}
	c.mu.RUnlock()
	for _, ch := range targets {
		select {
		case ch <- e:
		default: // 慢订阅者丢帧，避免阻塞业务日志路径
		}
	}
}

func (l *Logger) Subscribe(buf int) (<-chan Entry, func()) {
	if buf <= 0 {
		buf = 64
	}
	ch := make(chan Entry, buf)
	c := l.core
	c.mu.Lock()
	id := c.subNext
	c.subNext++
	c.subs[id] = ch
	c.mu.Unlock()
	return ch, func() {
		c.mu.Lock()
		delete(c.subs, id)
		c.mu.Unlock()
	}
}

func (l *Logger) Recent(after int64, min Level, limit int) []Entry {
	return l.core.ring.list(after, min, limit)
}

func (l *Logger) LastID() int64 { return l.core.ring.lastID() }

func (l *Logger) Counts() map[string]int64 { return l.core.cnt.snapshot() }
