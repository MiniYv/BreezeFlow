package obs

import (
	"fmt"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// Logger renders leveled entries to a shared console and ring, with an optional
// per-logger file sink and console prefix. Scope/With return copies that still
// share the same core (ring, out, subscribers); WithFileSink and the prefix
// fields make one logger diverge only in where its lines are written.
type Logger struct {
	core   *core
	scope  string
	fields map[string]string
	// owner is the account this logger belongs to; empty means system logs.
	owner string
	// file overrides the shared core file for this logger; nil means core.file.
	file *fileSink
	// prefix is the console prefix derived from owner (e.g. "[qq-1]"); empty for
	// system loggers. Only the pre-formatted Raw feed path still uses it.
	prefix string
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
	thr     *throttler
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

// WithFileSink returns a logger writing its own daily file, stamping entries
// with owner; empty owner means a system logger with no console prefix.
func (l *Logger) WithFileSink(path, owner string) *Logger {
	if l == nil {
		return nil
	}
	cp := *l
	cp.owner = owner
	cp.prefix = ownerPrefix(owner)
	if path != "" {
		if fs, err := openFileSink(path); err == nil {
			cp.file = fs
		} else if l.core != nil {
			_, _ = io.WriteString(l.core.out, "log file unavailable: "+err.Error()+"\n")
		}
	}
	return &cp
}

// WithOwner returns a copy of the logger that stamps entries with owner. It also
// regenerates the console prefix so callers do not have to keep the two in sync.
func (l *Logger) WithOwner(owner string) *Logger {
	if l == nil {
		return nil
	}
	cp := *l
	cp.owner = owner
	cp.prefix = ownerPrefix(owner)
	return &cp
}

// ownerPrefix derives the console prefix from an owner name; empty means none.
func ownerPrefix(owner string) string {
	if owner == "" {
		return ""
	}
	return "[" + owner + "]"
}

// CloseFile stops the file sink (the per-logger one if set, else the shared
// one); the ring and console are unaffected.
func (l *Logger) CloseFile() {
	if l == nil || l.core == nil {
		return
	}
	if l.file != nil {
		l.file.close()
		l.file = nil
		return
	}
	l.core.mu.Lock()
	fs := l.core.file
	l.core.file = nil
	l.core.mu.Unlock()
	if fs != nil {
		fs.close()
	}
}

func New(level Level, ringSize int, out io.Writer) *Logger {
	if out == nil {
		out = os.Stdout
	}
	return &Logger{core: &core{level: int32(level), ring: newRing(ringSize), out: out,
		subs: make(map[int64]chan Entry), thr: newThrottler()}}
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
	e := Entry{Time: time.Now().UnixMilli(), Level: Info, Owner: l.owner, Fields: l.fields, Msg: line}
	// The file sink writes Line, so render it with the same template as the
	// console instead of dumping the bare feed body.
	e.Line = StripANSI(line)
	// The ring add takes the write lock internally, so the write lock must not be
	// held here: add to the ring first, unlock, then write.
	l.core.mu.Lock()
	saved := l.core.ring.add(e)
	l.core.mu.Unlock()
	consoleEntry := saved
	if PlainConsole() {
		consoleEntry.Msg = StripConsoleMarks(StripANSI(consoleEntry.Msg))
	}
	// Feed lines keep their own header (level/time/glyph); writePlain only adds
	// the logger prefix, exactly like the original feed path.
	l.writePlain(consoleEntry)
	l.writeFile(saved)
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
	e := Entry{Time: time.Now().UnixMilli(), Level: level, Owner: l.owner, Scope: l.scope, Msg: msg}
	if len(l.fields) > 0 {
		e.Fields = make(map[string]string, len(l.fields))
		for k, v := range l.fields {
			e.Fields[k] = v
		}
	}
	l.emit(e, l.Level())
}

// Throttled logs at most one line per (owner, key) storm window: the first
// repeat waits 15s, later repeats 60s. Suppressed occurrences surface as " (xN)".
func (l *Logger) Throttled(key string, level Level, format string, args ...any) {
	if l == nil || level < l.Level() || l.core == nil || l.core.thr == nil {
		return
	}
	ok, dropped := l.core.thr.allow(l.owner, key)
	if !ok {
		return
	}
	msg := format
	if len(args) > 0 {
		msg = fmt.Sprintf(format, args...)
	}
	if dropped > 0 {
		msg += fmt.Sprintf(" (x%d)", dropped)
	}
	e := Entry{Time: time.Now().UnixMilli(), Level: level, Owner: l.owner, Scope: l.scope, Msg: msg}
	if len(l.fields) > 0 {
		e.Fields = make(map[string]string, len(l.fields))
		for k, v := range l.fields {
			e.Fields[k] = v
		}
	}
	l.emit(e, l.Level())
}

func (l *Logger) emit(e Entry, threshold Level) {
	c := l.core
	c.cnt.inc(e.Level)
	// The plain line is what the WebUI shows; console colouring is separate.
	if e.Line == "" {
		e.Line = panelText(e)
	}
	saved := c.ring.add(e)
	l.writeConsole(saved)
	l.writeFile(saved)
	c.fanout(saved, threshold)
}

// fileSink returns the sink this logger's lines land in: its own if set, else
// the shared core file.
func (l *Logger) fileSink() *fileSink {
	if l.file != nil {
		return l.file
	}
	l.core.mu.RLock()
	fs := l.core.file
	l.core.mu.RUnlock()
	return fs
}

// writeFile appends one entry to the daily file.
//
// Two rules: no escape sequences ever reach the file (the console keeps its
// colours, the file stays greppable), and every line carries the full date in
// front of the time, so a file spanning midnight is still unambiguous -- the
// in-memory rendering only has hh:mm:ss.
func (l *Logger) writeFile(e Entry) {
	fs := l.fileSink()
	if fs == nil {
		return
	}
	line := e.Line
	if line == "" {
		line = panelText(e)
	}
	line = StripANSI(line)
	day := time.UnixMilli(e.Time).Format("2006-01-02")
	fs.write(day + " " + line + "\n")
}

// writePlain writes a pre-formatted feed line with no extra prefix beyond the
// logger's own console prefix: the line already carries its timestamp/level.
func (l *Logger) writePlain(e Entry) {
	out := l.consoleOut()
	if l.prefix != "" {
		_, _ = io.WriteString(out, l.prefix)
		_, _ = io.WriteString(out, " ")
	}
	_, _ = io.WriteString(out, e.Msg)
	_, _ = io.WriteString(out, "\n")
}

// writeConsole renders a leveled entry through the one shared template. The
// owner is embedded in that template, so no extra prefix is prepended.
func (l *Logger) writeConsole(e Entry) {
	_, _ = io.WriteString(l.consoleOut(), formatSystem(e))
	_, _ = io.WriteString(l.consoleOut(), "\n")
}

// consoleOut returns the writer under lock.
func (l *Logger) consoleOut() io.Writer {
	l.core.mu.RLock()
	defer l.core.mu.RUnlock()
	return l.core.out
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
