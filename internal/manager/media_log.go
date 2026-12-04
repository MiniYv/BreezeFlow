package manager

// media_log.go keeps one line per failure kind instead of one line per failure.
//
// A media element that cannot be resolved used to fail silently, which made a
// consumer complaint impossible to trace back here. The log is back, but paced:
// a burst of pictures must not turn into a wall of text, and a repeated reason
// reports how many it swallowed so nothing looks healthier than it is.

import (
	"sync"
	"time"
)

// mediaLogPace is the minimum gap between two lines for the same reason.
const mediaLogPace = 30 * time.Second

type mediaLog struct {
	mu       sync.Mutex
	last     map[string]time.Time
	suppress map[string]int
}

func newMediaLog() *mediaLog {
	return &mediaLog{last: map[string]time.Time{}, suppress: map[string]int{}}
}

// allow reports whether a line may be written now, plus how many were dropped
// since the previous one.
func (m *mediaLog) allow(reason string) (bool, int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	if t, seen := m.last[reason]; seen && now.Sub(t) < mediaLogPace {
		m.suppress[reason]++
		return false, 0
	}
	dropped := m.suppress[reason]
	m.suppress[reason] = 0
	m.last[reason] = now
	return true, dropped
}

// warnMedia records one resolution failure with the facts needed to tell "not
// downloaded yet" from "wrong format".
func (l *qqLink) warnMedia(reason string, el ntElement, key, path string, size int64, extra string) {
	if l == nil || l.log == nil || l.mediaLog == nil {
		return
	}
	ok, dropped := l.mediaLog.allow(reason)
	if !ok {
		return
	}
	kind, status := "?", 0
	if el.Pic != nil {
		kind, status = "pic", el.Pic.TransferStatus
	} else if el.Video != nil {
		kind = "video"
	} else if el.Ptt != nil {
		kind = "ptt"
	} else if el.File != nil {
		kind = "file"
	}
	note := ""
	if dropped > 0 {
		note = " (suppressed " + itoa(dropped) + " more)"
	}
	// One line carries every fact needed to tell a slow download from a format
	// mismatch: kind, transfer state, size, content key and the path we tried.
	// Two of these reasons describe normal operation, not a fault: a payload
	// that is still downloading, and an element kind this build does not
	// project. Logging them at warn turned a day of ordinary traffic into
	// hundreds of alarming lines, so they belong at debug.
	switch reason {
	case "pending", "unknown-element":
		if l.log != nil {
			l.log.Debugf("media state reason=%s kind=%s transfer=%d size=%d md5=%s path=%s%s%s",
				reason, kind, status, size, key, path, extra, note)
		}
	default:
		l.log.Warnf("media unresolvable reason=%s kind=%s transfer=%d size=%d md5=%s path=%s%s%s",
			reason, kind, status, size, key, path, extra, note)
	}
}

// itoa is a tiny integer formatter: the log path must not pull in strconv for
// one call when the value is always a small counter.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [12]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}