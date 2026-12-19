// Package fsm implements the pure-function 13-state effect-returning finite state
// machine for the native MSF driver lifecycle.
//
// It uses only the Go standard library and performs no I/O or side effects.
package fsm

import (
	"fmt"
	"time"
)

// Phase represents one of the 13 lifecycle phases of an MSF driver session.
type Phase string

const (
	PhaseIdle           Phase = "Idle"
	PhasePreflight      Phase = "Preflight"
	PhaseDiscovering    Phase = "Discovering"
	PhaseLaunching      Phase = "Launching"
	PhaseAttaching      Phase = "Attaching"
	PhaseConnecting     Phase = "Connecting"
	PhaseAuthenticating Phase = "Authenticating"
	PhaseWaitingLogin   Phase = "WaitingLogin"
	PhaseReady          Phase = "Ready"
	PhaseReconnecting   Phase = "Reconnecting"
	PhaseDetaching      Phase = "Detaching"
	PhaseStopped        Phase = "Stopped"
	PhaseFaulted        Phase = "Faulted"
)

var allPhases = []Phase{
	PhaseIdle,
	PhasePreflight,
	PhaseDiscovering,
	PhaseLaunching,
	PhaseAttaching,
	PhaseConnecting,
	PhaseAuthenticating,
	PhaseWaitingLogin,
	PhaseReady,
	PhaseReconnecting,
	PhaseDetaching,
	PhaseStopped,
	PhaseFaulted,
}

// AllPhases returns a fresh slice containing all 13 valid lifecycle phases.
func AllPhases() []Phase {
	out := make([]Phase, len(allPhases))
	copy(out, allPhases)
	return out
}

// Valid reports whether p is one of the 13 defined lifecycle phases.
func (p Phase) Valid() bool {
	switch p {
	case PhaseIdle, PhasePreflight, PhaseDiscovering, PhaseLaunching, PhaseAttaching,
		PhaseConnecting, PhaseAuthenticating, PhaseWaitingLogin, PhaseReady,
		PhaseReconnecting, PhaseDetaching, PhaseStopped, PhaseFaulted:
		return true
	default:
		return false
	}
}

// String returns the canonical phase name.
func (p Phase) String() string {
	return string(p)
}

// MsfKind identifies the discovered native MSF service variant.
type MsfKind string

const (
	MsfKindUnknown MsfKind = "unknown"
	MsfKindLegacy  MsfKind = "legacy"
	MsfKindCore    MsfKind = "core"
)

// Valid reports whether k is one of the defined MSF kind values.
func (k MsfKind) Valid() bool {
	switch k {
	case MsfKindUnknown, MsfKindLegacy, MsfKindCore:
		return true
	default:
		return false
	}
}

func normalizeMsfKind(k MsfKind) MsfKind {
	switch k {
	case MsfKindLegacy, MsfKindCore:
		return k
	default:
		return MsfKindUnknown
	}
}

// Status is an immutable value snapshot of the MSF driver FSM state.
type Status struct {
	Phase            Phase
	PID              int
	Gen              string
	MsfKind          MsfKind
	UIN              int64
	ReconnectAttempt int
	LastError        string
}

// CreateInitialStatus returns the canonical initial Idle status.
func CreateInitialStatus() Status {
	return Status{
		Phase:            PhaseIdle,
		PID:              0,
		Gen:              "",
		MsfKind:          MsfKindUnknown,
		UIN:              0,
		ReconnectAttempt: 0,
		LastError:        "",
	}
}

const (
	// DefaultInitialBackoff is the initial reconnect delay on the first failure.
	DefaultInitialBackoff = 500 * time.Millisecond
	// DefaultMaxBackoff caps exponential reconnect backoff.
	DefaultMaxBackoff = 15000 * time.Millisecond
	// DefaultMaxReconnectAttempts is the circuit-breaker threshold that moves to Faulted.
	DefaultMaxReconnectAttempts = 10
	// DefaultStableOnlineReset is the recommended stable Ready window before resetting backoff.
	DefaultStableOnlineReset = 5 * time.Minute
)

// Options configures reconnect backoff and circuit-breaker behavior for Reduce.
type Options struct {
	InitialBackoff       time.Duration
	MaxBackoff           time.Duration
	MaxReconnectAttempts int
}

// DefaultOptions returns the standard backoff and circuit-breaker defaults.
func DefaultOptions() Options {
	return Options{
		InitialBackoff:       DefaultInitialBackoff,
		MaxBackoff:           DefaultMaxBackoff,
		MaxReconnectAttempts: DefaultMaxReconnectAttempts,
	}
}

func normalizeOptions(opts Options) Options {
	if opts.InitialBackoff <= 0 {
		opts.InitialBackoff = DefaultInitialBackoff
	}
	if opts.MaxBackoff <= 0 {
		opts.MaxBackoff = DefaultMaxBackoff
	}
	if opts.MaxReconnectAttempts <= 0 {
		opts.MaxReconnectAttempts = DefaultMaxReconnectAttempts
	}
	return opts
}

// EventType identifies one of the 26 open-source FSM input events.
type EventType string

const (
	EventStart              EventType = "START"
	EventPreflightOK        EventType = "PREFLIGHT_OK"
	EventPreflightFail      EventType = "PREFLIGHT_FAIL"
	EventSessionFound       EventType = "SESSION_FOUND"
	EventProcessFound       EventType = "PROCESS_FOUND"
	EventNeedSpawn          EventType = "NEED_SPAWN"
	EventDiscoverFail       EventType = "DISCOVER_FAIL"
	EventSpawnedPID         EventType = "SPAWNED_PID"
	EventSpawnFail          EventType = "SPAWN_FAIL"
	EventHandoffOK          EventType = "HANDOFF_OK"
	EventAttachFail         EventType = "ATTACH_FAIL"
	EventBothConnected      EventType = "BOTH_CONNECTED"
	EventConnErrorOrTimeout EventType = "CONN_ERROR_OR_TIMEOUT"
	EventAuthOKNotReady     EventType = "AUTH_OK_NOT_READY"
	EventAuthOKReady        EventType = "AUTH_OK_READY"
	EventAuthFailOrTimeout  EventType = "AUTH_FAIL_OR_TIMEOUT"
	EventStateReady         EventType = "STATE_READY"
	EventStateNotReady      EventType = "STATE_NOT_READY"
	EventChannelClosed      EventType = "CHANNEL_CLOSED"
	EventBackoffFired       EventType = "BACKOFF_FIRED"
	EventHostExitedMaxRetry EventType = "HOST_EXITED_MAX_RETRY"
	EventDetachReq          EventType = "DETACH_REQ"
	EventDetachOK           EventType = "DETACH_OK"
	EventDetachBusyTimeout  EventType = "DETACH_BUSY_TIMEOUT"
	EventStableOnlineReset  EventType = "STABLE_ONLINE_RESET"
	EventReset              EventType = "RESET"
)

var allEventTypes = []EventType{
	EventStart,
	EventPreflightOK,
	EventPreflightFail,
	EventSessionFound,
	EventProcessFound,
	EventNeedSpawn,
	EventDiscoverFail,
	EventSpawnedPID,
	EventSpawnFail,
	EventHandoffOK,
	EventAttachFail,
	EventBothConnected,
	EventConnErrorOrTimeout,
	EventAuthOKNotReady,
	EventAuthOKReady,
	EventAuthFailOrTimeout,
	EventStateReady,
	EventStateNotReady,
	EventChannelClosed,
	EventBackoffFired,
	EventHostExitedMaxRetry,
	EventDetachReq,
	EventDetachOK,
	EventDetachBusyTimeout,
	EventStableOnlineReset,
	EventReset,
}

// AllEventTypes returns a fresh slice containing all 26 defined event types.
func AllEventTypes() []EventType {
	out := make([]EventType, len(allEventTypes))
	copy(out, allEventTypes)
	return out
}

// Event carries a tagged FSM input event and its optional payload fields.
type Event struct {
	Type       EventType
	Reason     string
	PID        int
	Gen        string
	MsfKind    MsfKind
	UIN        int64
	ActiveRefs int
}

// EffectType identifies one of the 13 side-effect descriptors emitted by Reduce.
type EffectType string

const (
	EffectRunPreflight      EffectType = "RUN_PREFLIGHT"
	EffectRunDiscover       EffectType = "RUN_DISCOVER"
	EffectRunSpawn          EffectType = "RUN_SPAWN"
	EffectRunAttach         EffectType = "RUN_ATTACH"
	EffectConnectChannels   EffectType = "CONNECT_CHANNELS"
	EffectStartAuth         EffectType = "START_AUTH"
	EffectStartHeartbeat    EffectType = "START_HEARTBEAT"
	EffectStopHeartbeat     EffectType = "STOP_HEARTBEAT"
	EffectSendDetach        EffectType = "SEND_DETACH"
	EffectCloseChannels     EffectType = "CLOSE_CHANNELS"
	EffectScheduleReconnect EffectType = "SCHEDULE_RECONNECT"
	EffectEmitOnline        EffectType = "EMIT_ONLINE"
	EffectEmitOffline       EffectType = "EMIT_OFFLINE"
)

var allEffectTypes = []EffectType{
	EffectRunPreflight,
	EffectRunDiscover,
	EffectRunSpawn,
	EffectRunAttach,
	EffectConnectChannels,
	EffectStartAuth,
	EffectStartHeartbeat,
	EffectStopHeartbeat,
	EffectSendDetach,
	EffectCloseChannels,
	EffectScheduleReconnect,
	EffectEmitOnline,
	EffectEmitOffline,
}

// AllEffectTypes returns a fresh slice containing all 13 defined effect types.
func AllEffectTypes() []EffectType {
	out := make([]EffectType, len(allEffectTypes))
	copy(out, allEffectTypes)
	return out
}

// Effect describes a side effect that the driver runtime should execute after a transition.
type Effect struct {
	Type   EffectType
	PID    int
	Gen    string
	Delay  time.Duration
	UIN    int64
	Reason string
}

// Transition holds the next immutable Status and ordered Effects returned by Reduce.
type Transition struct {
	Next    Status
	Effects []Effect
}

// computeBackoff computes min(maxBackoff, initial * 2^(attempt-1)) without int64 overflow.
func computeBackoff(initial, maxBackoff time.Duration, attempt int) time.Duration {
	if attempt <= 1 {
		if initial > maxBackoff {
			return maxBackoff
		}
		return initial
	}
	d := initial
	for i := 1; i < attempt; i++ {
		if d >= maxBackoff || d > maxBackoff/2 {
			return maxBackoff
		}
		d *= 2
	}
	if d > maxBackoff {
		return maxBackoff
	}
	return d
}

func enterReconnect(prev Status, reason string, opts Options, wasOnline bool) Transition {
	base := prev.ReconnectAttempt
	if base < 0 {
		base = 0
	}
	attempt := base + 1

	effects := make([]Effect, 0, 4)
	effects = append(effects,
		Effect{Type: EffectStopHeartbeat},
		Effect{Type: EffectCloseChannels},
	)
	if wasOnline {
		effects = append(effects, Effect{Type: EffectEmitOffline, Reason: reason})
	}

	next := prev
	next.ReconnectAttempt = attempt
	next.LastError = reason

	if attempt >= opts.MaxReconnectAttempts {
		next.Phase = PhaseFaulted
		return Transition{Next: next, Effects: effects}
	}

	delay := computeBackoff(opts.InitialBackoff, opts.MaxBackoff, attempt)
	effects = append(effects, Effect{Type: EffectScheduleReconnect, Delay: delay})
	next.Phase = PhaseReconnecting
	return Transition{Next: next, Effects: effects}
}

// Reduce applies ev to prev according to the 13-state MSF lifecycle specification
// and returns the next Status along with any Effects to perform.
//
// Reduce is a pure function: prev is passed by value and never mutated, and zero
// fields in opts fall back to DefaultOptions().
func Reduce(prev Status, ev Event, opts Options) Transition {
	opts = normalizeOptions(opts)

	// Stopped is strictly absorbing: every event (including RESET) is ignored.
	if prev.Phase == PhaseStopped {
		return Transition{Next: prev}
	}

	switch prev.Phase {
	case PhaseIdle:
		if ev.Type == EventStart {
			next := prev
			next.Phase = PhasePreflight
			next.LastError = ""
			return Transition{
				Next:    next,
				Effects: []Effect{{Type: EffectRunPreflight}},
			}
		}

	case PhasePreflight:
		switch ev.Type {
		case EventPreflightOK:
			next := prev
			next.Phase = PhaseDiscovering
			return Transition{
				Next:    next,
				Effects: []Effect{{Type: EffectRunDiscover}},
			}
		case EventPreflightFail:
			next := prev
			next.Phase = PhaseFaulted
			next.LastError = ev.Reason
			return Transition{Next: next}
		}

	case PhaseDiscovering:
		switch ev.Type {
		case EventSessionFound:
			// Zero-drop reconnect path: reuse existing native bridge session.
			next := prev
			next.Phase = PhaseConnecting
			next.PID = ev.PID
			next.Gen = ev.Gen
			return Transition{
				Next:    next,
				Effects: []Effect{{Type: EffectConnectChannels, PID: ev.PID, Gen: ev.Gen}},
			}
		case EventProcessFound:
			// Hot-attach path: attach to an existing QQ host process.
			next := prev
			next.Phase = PhaseAttaching
			next.PID = ev.PID
			return Transition{
				Next:    next,
				Effects: []Effect{{Type: EffectRunAttach, PID: ev.PID}},
			}
		case EventNeedSpawn:
			next := prev
			next.Phase = PhaseLaunching
			return Transition{
				Next:    next,
				Effects: []Effect{{Type: EffectRunSpawn}},
			}
		case EventDiscoverFail:
			next := prev
			next.Phase = PhaseFaulted
			next.LastError = ev.Reason
			return Transition{Next: next}
		}

	case PhaseLaunching:
		switch ev.Type {
		case EventSpawnedPID:
			next := prev
			next.Phase = PhaseAttaching
			next.PID = ev.PID
			return Transition{
				Next:    next,
				Effects: []Effect{{Type: EffectRunAttach, PID: ev.PID}},
			}
		case EventSpawnFail:
			next := prev
			next.Phase = PhaseFaulted
			next.LastError = ev.Reason
			return Transition{Next: next}
		}

	case PhaseAttaching:
		switch ev.Type {
		case EventHandoffOK:
			next := prev
			next.Phase = PhaseConnecting
			next.PID = ev.PID
			next.Gen = ev.Gen
			return Transition{
				Next:    next,
				Effects: []Effect{{Type: EffectConnectChannels, PID: ev.PID, Gen: ev.Gen}},
			}
		case EventAttachFail:
			next := prev
			next.Phase = PhaseFaulted
			next.LastError = ev.Reason
			return Transition{Next: next}
		}

	case PhaseConnecting:
		switch ev.Type {
		case EventBothConnected:
			next := prev
			next.Phase = PhaseAuthenticating
			return Transition{
				Next:    next,
				Effects: []Effect{{Type: EffectStartAuth}},
			}
		case EventConnErrorOrTimeout:
			return enterReconnect(prev, ev.Reason, opts, false)
		}

	case PhaseAuthenticating:
		switch ev.Type {
		case EventAuthOKNotReady:
			next := prev
			next.Phase = PhaseWaitingLogin
			next.MsfKind = normalizeMsfKind(ev.MsfKind)
			next.UIN = ev.UIN
			next.LastError = ""
			return Transition{
				Next:    next,
				Effects: []Effect{{Type: EffectStartHeartbeat}},
			}
		case EventAuthOKReady:
			next := prev
			next.Phase = PhaseReady
			next.MsfKind = normalizeMsfKind(ev.MsfKind)
			next.UIN = ev.UIN
			next.LastError = ""
			return Transition{
				Next: next,
				Effects: []Effect{
					{Type: EffectStartHeartbeat},
					{Type: EffectEmitOnline, UIN: ev.UIN},
				},
			}
		case EventAuthFailOrTimeout:
			return enterReconnect(prev, ev.Reason, opts, false)
		}

	case PhaseWaitingLogin:
		switch ev.Type {
		case EventStateReady:
			next := prev
			next.Phase = PhaseReady
			next.MsfKind = normalizeMsfKind(ev.MsfKind)
			next.UIN = ev.UIN
			next.LastError = ""
			return Transition{
				Next:    next,
				Effects: []Effect{{Type: EffectEmitOnline, UIN: ev.UIN}},
			}
		case EventChannelClosed:
			return enterReconnect(prev, ev.Reason, opts, false)
		case EventDetachReq:
			next := prev
			next.Phase = PhaseDetaching
			return Transition{
				Next: next,
				Effects: []Effect{
					{Type: EffectStopHeartbeat},
					{Type: EffectSendDetach},
				},
			}
		}

	case PhaseReady:
		switch ev.Type {
		case EventStableOnlineReset:
			if prev.ReconnectAttempt == 0 {
				return Transition{Next: prev}
			}
			next := prev
			next.ReconnectAttempt = 0
			return Transition{Next: next}
		case EventStateNotReady:
			next := prev
			next.Phase = PhaseWaitingLogin
			next.LastError = ev.Reason
			return Transition{
				Next:    next,
				Effects: []Effect{{Type: EffectEmitOffline, Reason: ev.Reason}},
			}
		case EventChannelClosed:
			return enterReconnect(prev, ev.Reason, opts, true)
		case EventDetachReq:
			next := prev
			next.Phase = PhaseDetaching
			return Transition{
				Next: next,
				Effects: []Effect{
					{Type: EffectStopHeartbeat},
					{Type: EffectSendDetach},
					{Type: EffectEmitOffline, Reason: "detach"},
				},
			}
		}

	case PhaseReconnecting:
		switch ev.Type {
		case EventBackoffFired:
			next := prev
			next.Phase = PhaseDiscovering
			return Transition{
				Next:    next,
				Effects: []Effect{{Type: EffectRunDiscover}},
			}
		case EventHostExitedMaxRetry:
			next := prev
			next.Phase = PhaseFaulted
			next.LastError = ev.Reason
			return Transition{Next: next}
		}

	case PhaseDetaching:
		switch ev.Type {
		case EventDetachOK:
			next := prev
			next.Phase = PhaseStopped
			next.LastError = ""
			return Transition{
				Next:    next,
				Effects: []Effect{{Type: EffectCloseChannels}},
			}
		case EventDetachBusyTimeout:
			next := prev
			next.Phase = PhaseFaulted
			next.LastError = fmt.Sprintf("DETACH_BUSY (active_refs=%d)", ev.ActiveRefs)
			return Transition{
				Next:    next,
				Effects: []Effect{{Type: EffectCloseChannels}},
			}
		}

	case PhaseFaulted:
		if ev.Type == EventReset {
			return Transition{Next: CreateInitialStatus()}
		}
	}

	return Transition{Next: prev}
}
