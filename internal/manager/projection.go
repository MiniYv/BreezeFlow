package manager

// projection.go exposes the single event-projection entry point so an external
// test package (internal/eventpipeline) can drive every registered listener
// name through the real project() path and prove the listener -> Kind wiring
// without a live QQ. It is production code only in the sense that it wraps an
// already-existing method; nothing in the runtime calls it.

import (
	"io"

	"obrt/internal/host/qq"
	"obrt/internal/model"
	"obrt/internal/obs"
)

// ProjectListenerEvent runs one raw listener dispatch through project().
//
// svc may be nil: identity resolution (uid -> uin, nicknames) is skipped, which
// is exactly what the wiring test needs — the Kind a name produces is decided
// before any resolution. selfUIN is forwarded the same way watchEvents does.
func ProjectListenerEvent(name string, payload []byte, svc *qq.Service, selfUIN int64) []model.Event {
	l := newQQLink(nil, obs.New(obs.Warn, 200, io.Discard), "")
	return l.project(qq.RawEvent{Name: name, Payload: payload}, svc, selfUIN)
}
