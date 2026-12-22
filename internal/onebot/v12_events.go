package onebot

// v12_events.go -- the event buffer behind OneBot 12's get_latest_events.
//
// V12 HTTP consumers poll for events instead of receiving a push, so the runtime
// has to keep the newest ones. The buffer is protocol neutral: it stores the
// model event plus the id assigned when it was emitted, and projects to V12 on
// read, which keeps the id stable across repeated polls.

import (
	"strconv"
	"time"

	"obrt/internal/model"
	"obrt/internal/onebot/convert"
)

// eventRingSize is how many events a poller can still see. The spec lets an
// implementation pick the buffer size and drop the oldest entries.
const eventRingSize = 256

type eventRecord struct {
	id string
	ev model.Event
	at time.Time
}

// newEventID mints the unique id V12 requires on every event. The process start
// time plus a counter is unique within a run and stays stable for a stored
// record, which matters because the same event is projected again on each poll.
func (e *Engine) newEventID() string {
	return strconv.FormatInt(e.started.UnixNano(), 36) + "-" + strconv.FormatInt(e.eventSeq.Add(1), 36)
}

func (e *Engine) rememberEvent(ev model.Event, id string) {
	e.evMu.Lock()
	e.evRing = append(e.evRing, eventRecord{id: id, ev: ev.Clone(), at: time.Now()})
	if len(e.evRing) > eventRingSize {
		e.evRing = append([]eventRecord(nil), e.evRing[len(e.evRing)-eventRingSize:]...)
	}
	notify := e.evNotify
	e.evNotify = make(chan struct{})
	e.evMu.Unlock()
	if notify != nil {
		close(notify)
	}
}

// RecentV12Events returns the newest buffered events in V12 form. A positive
// timeout makes it a long poll: an empty buffer waits for the first event or the
// deadline, whichever comes first.
func (e *Engine) RecentV12Events(limit int, timeout time.Duration) []any {
	deadline := time.Now().Add(timeout)
	for {
		e.evMu.Lock()
		n := len(e.evRing)
		if n > 0 || timeout <= 0 {
			start := 0
			if limit > 0 && n > limit {
				start = n - limit
			}
			recs := append([]eventRecord(nil), e.evRing[start:]...)
			e.evMu.Unlock()
			return e.projectEventRecords(recs)
		}
		notify := e.evNotify
		e.evMu.Unlock()

		remaining := time.Until(deadline)
		if remaining <= 0 {
			return []any{}
		}
		timer := time.NewTimer(remaining)
		select {
		case <-notify:
			timer.Stop()
		case <-timer.C:
			return []any{}
		}
	}
}

func (e *Engine) projectEventRecords(recs []eventRecord) []any {
	p := convert.NewV12(e.SelfID(), e.cfg.ReportSelfMessage)
	out := make([]any, 0, len(recs))
	for _, rec := range recs {
		m, err := p.Event(rec.ev, rec.id)
		if err != nil || m == nil {
			continue
		}
		out = append(out, m)
	}
	return out
}
