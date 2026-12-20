package obs

// file.go — daily-rotating log file sink.
//
// Rules the operator asked for: the same lines go to the console, to the panel
// ring and to a file; the file survives restarts; and once the date changes the
// previous day's file is renamed with a YYYY-MM-DD stamp instead of being
// overwritten or appended forever.

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// RetentionDays is how many days a rotated log file is kept before deletion.
// Every channel (system, instance, audit) shares this one value; only the file
// names differ.
const RetentionDays = 30

// fileSink writes one line per entry and rotates when the local date changes.
type fileSink struct {
	mu   sync.Mutex
	dir  string
	base string // base name without date, e.g. "obrtd.log"
	date string // date the current file belongs to, YYYY-MM-DD
	f    *os.File
}

// openFileSink starts the sink at path. The active file is always <base>; the
// stamped copies are the retired ones.
func openFileSink(path string) (*fileSink, error) {
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	s := &fileSink{dir: dir, base: filepath.Base(path), date: today()}
	// Infer the active file's day from its metadata so a restart after midnight
	// retires yesterday's file instead of treating it as today's log.
	if info, statErr := os.Stat(s.activePath()); statErr == nil && info.Size() > 0 {
		s.date = info.ModTime().Format("2006-01-02")
	}
	// A file left by a previous day is retired before the new one is opened.
	s.rotateIfNeededLocked()
	f, err := os.OpenFile(s.activePath(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	s.f = f
	return s, nil
}

func today() string { return time.Now().Format("2006-01-02") }

func (s *fileSink) activePath() string { return filepath.Join(s.dir, s.base) }

// stampedPath is the retired name: base without extension + date + extension.
func (s *fileSink) stampedPath(day string) string {
	ext := filepath.Ext(s.base)
	stem := s.base[:len(s.base)-len(ext)]
	base := filepath.Join(s.dir, fmt.Sprintf("%s-%s%s", stem, day, ext))
	if _, err := os.Stat(base); os.IsNotExist(err) {
		return base
	}
	for n := 1; ; n++ {
		candidate := filepath.Join(s.dir, fmt.Sprintf("%s-%s-%03d%s", stem, day, n, ext))
		if _, err := os.Stat(candidate); os.IsNotExist(err) {
			return candidate
		}
	}
}

// rotateIfNeededLocked retires the active file if it belongs to an earlier day.
// The rename only happens when the active file exists and is not empty, so a
// fresh install does not produce empty dated files. After a rotation the stale
// day files beyond RetentionDays are pruned.
func (s *fileSink) rotateIfNeededLocked() {
	if s.f != nil {
		s.f.Close()
		s.f = nil
	}
	now := today()
	if s.date == now {
		return
	}
	if info, err := os.Stat(s.activePath()); err == nil && info.Size() > 0 {
		_ = os.Rename(s.activePath(), s.stampedPath(s.date))
	}
	s.date = now
	s.pruneLocked()
}

// pruneLocked deletes rotated files older than RetentionDays. It matches only
// this sink's own <stem>-YYYY-MM-DD[.ext] files, never the active one.
func (s *fileSink) pruneLocked() {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return
	}
	ext := filepath.Ext(s.base)
	stem := s.base[:len(s.base)-len(ext)]
	prefix := stem + "-"
	cutoff := time.Now().AddDate(0, 0, -RetentionDays).Format("2006-01-02")
	var stale []string
	for _, e := range entries {
		name := e.Name()
		if name == s.base || !strings.HasPrefix(name, prefix) {
			continue
		}
		rest := strings.TrimSuffix(name[len(prefix):], ext)
		// Names are YYYY-MM-DD (10 chars) or YYYY-MM-DD-NNN; the date is the
		// leading 10 characters.
		if len(rest) > 10 {
			rest = rest[:10]
		}
		if len(rest) != 10 || rest >= cutoff {
			continue
		}
		stale = append(stale, filepath.Join(s.dir, name))
	}
	sort.Strings(stale)
	for _, p := range stale {
		_ = os.Remove(p)
	}
}

// write appends one rendered line, rotating first if the day changed.
func (s *fileSink) write(line string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.date != today() {
		s.rotateIfNeededLocked()
	}
	if s.f == nil {
		f, err := os.OpenFile(s.activePath(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return
		}
		s.f = f
	}
	_, _ = s.f.WriteString(line)
}

func (s *fileSink) close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.f != nil {
		_ = s.f.Close()
		s.f = nil
	}
}
