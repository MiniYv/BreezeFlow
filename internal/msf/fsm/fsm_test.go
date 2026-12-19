package fsm

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

// mulberry32 matches the deterministic PRNG used in the reference property tests.
type mulberry32 struct {
	state uint32
}

func newMulberry32(seed uint32) *mulberry32 {
	return &mulberry32{state: seed}
}

func (m *mulberry32) nextFloat64() float64 {
	m.state += 0x6d2b79f5
	t := m.state ^ (m.state >> 15)
	t *= 1 | m.state
	t = (t + ((t ^ (t >> 7)) * (61 | t))) ^ t
	return float64(t^(t>>14)) / 4294967296.0
}

func TestCatalogCountsAndNoLicenseArtifacts(t *testing.T) {
	t.Parallel()

	phases := AllPhases()
	if len(phases) != 13 {
		t.Fatalf("expected 13 phases, got %d", len(phases))
	}
	seenPhase := make(map[Phase]bool, len(phases))
	for _, p := range phases {
		if !p.Valid() {
			t.Fatalf("phase %q reported invalid", p)
		}
		if seenPhase[p] {
			t.Fatalf("duplicate phase %q", p)
		}
		seenPhase[p] = true
	}

	events := AllEventTypes()
	if len(events) != 26 {
		t.Fatalf("expected 26 open-source events, got %d", len(events))
	}
	seenEv := make(map[EventType]bool, len(events))
	for _, ev := range events {
		if seenEv[ev] {
			t.Fatalf("duplicate event %q", ev)
		}
		if strings.Contains(strings.ToUpper(string(ev)), "LICENSE") {
			t.Fatalf("unexpected license event in open-source FSM: %q", ev)
		}
		seenEv[ev] = true
	}

	effects := AllEffectTypes()
	if len(effects) != 13 {
		t.Fatalf("expected 13 effects, got %d", len(effects))
	}
	seenEff := make(map[EffectType]bool, len(effects))
	for _, ef := range effects {
		if seenEff[ef] {
			t.Fatalf("duplicate effect %q", ef)
		}
		seenEff[ef] = true
	}
}

func TestGoldenPathAndZeroDropReconnect(t *testing.T) {
	t.Parallel()

	opts := DefaultOptions()
	s := CreateInitialStatus()
	if s.Phase != PhaseIdle || s.PID != 0 || s.Gen != "" || s.MsfKind != MsfKindUnknown || s.UIN != 0 || s.ReconnectAttempt != 0 || s.LastError != "" {
		t.Fatalf("unexpected initial status: %+v", s)
	}

	steps := []struct {
		ev          Event
		wantPhase   Phase
		wantEffects []Effect
	}{
		{
			ev:          Event{Type: EventStart},
			wantPhase:   PhasePreflight,
			wantEffects: []Effect{{Type: EffectRunPreflight}},
		},
		{
			ev:          Event{Type: EventPreflightOK},
			wantPhase:   PhaseDiscovering,
			wantEffects: []Effect{{Type: EffectRunDiscover}},
		},
		{
			ev:          Event{Type: EventSessionFound, PID: 100, Gen: "0000000000000001"},
			wantPhase:   PhaseConnecting,
			wantEffects: []Effect{{Type: EffectConnectChannels, PID: 100, Gen: "0000000000000001"}},
		},
		{
			ev:          Event{Type: EventBothConnected},
			wantPhase:   PhaseAuthenticating,
			wantEffects: []Effect{{Type: EffectStartAuth}},
		},
		{
			ev:          Event{Type: EventAuthOKNotReady, MsfKind: MsfKindCore, UIN: 0},
			wantPhase:   PhaseWaitingLogin,
			wantEffects: []Effect{{Type: EffectStartHeartbeat}},
		},
		{
			ev:          Event{Type: EventStateReady, MsfKind: MsfKindCore, UIN: 123456},
			wantPhase:   PhaseReady,
			wantEffects: []Effect{{Type: EffectEmitOnline, UIN: 123456}},
		},
		{
			ev:        Event{Type: EventDetachReq},
			wantPhase: PhaseDetaching,
			wantEffects: []Effect{
				{Type: EffectStopHeartbeat},
				{Type: EffectSendDetach},
				{Type: EffectEmitOffline, Reason: "detach"},
			},
		},
		{
			ev:          Event{Type: EventDetachOK},
			wantPhase:   PhaseStopped,
			wantEffects: []Effect{{Type: EffectCloseChannels}},
		},
	}

	for i, step := range steps {
		tr := Reduce(s, step.ev, opts)
		if tr.Next.Phase != step.wantPhase {
			t.Fatalf("step %d (%s): phase=%s, want %s", i, step.ev.Type, tr.Next.Phase, step.wantPhase)
		}
		if !reflect.DeepEqual(tr.Effects, step.wantEffects) {
			t.Fatalf("step %d (%s): effects=%+v, want %+v", i, step.ev.Type, tr.Effects, step.wantEffects)
		}
		s = tr.Next
	}

	// Stopped must ignore RESET and every other event.
	for _, evType := range AllEventTypes() {
		tr := Reduce(s, Event{Type: evType, Reason: "ignored", PID: 99, Gen: "0000000000000002", UIN: 999}, opts)
		if tr.Next != s || len(tr.Effects) != 0 {
			t.Fatalf("Stopped must absorb %s, got next=%+v effects=%+v", evType, tr.Next, tr.Effects)
		}
	}
}

func TestHotAttachAndSpawnPaths(t *testing.T) {
	t.Parallel()

	// Hot attach: Discovering -> PROCESS_FOUND -> Attaching -> HANDOFF_OK -> Connecting -> AUTH_OK_READY -> Ready
	s := Status{Phase: PhaseDiscovering, MsfKind: MsfKindUnknown}
	tr := Reduce(s, Event{Type: EventProcessFound, PID: 4242}, Options{})
	if tr.Next.Phase != PhaseAttaching || tr.Next.PID != 4242 {
		t.Fatalf("hot attach failed: %+v", tr.Next)
	}
	if !reflect.DeepEqual(tr.Effects, []Effect{{Type: EffectRunAttach, PID: 4242}}) {
		t.Fatalf("unexpected hot attach effects: %+v", tr.Effects)
	}

	tr = Reduce(tr.Next, Event{Type: EventHandoffOK, PID: 4242, Gen: "00000000000000ab"}, Options{})
	if tr.Next.Phase != PhaseConnecting || tr.Next.PID != 4242 || tr.Next.Gen != "00000000000000ab" {
		t.Fatalf("handoff transition failed: %+v", tr.Next)
	}
	if !reflect.DeepEqual(tr.Effects, []Effect{{Type: EffectConnectChannels, PID: 4242, Gen: "00000000000000ab"}}) {
		t.Fatalf("unexpected handoff effects: %+v", tr.Effects)
	}

	tr = Reduce(tr.Next, Event{Type: EventBothConnected}, Options{})
	tr = Reduce(tr.Next, Event{Type: EventAuthOKReady, MsfKind: MsfKindLegacy, UIN: 10001}, Options{})
	if tr.Next.Phase != PhaseReady || tr.Next.MsfKind != MsfKindLegacy || tr.Next.UIN != 10001 || tr.Next.LastError != "" {
		t.Fatalf("AUTH_OK_READY failed: %+v", tr.Next)
	}
	wantEffects := []Effect{
		{Type: EffectStartHeartbeat},
		{Type: EffectEmitOnline, UIN: 10001},
	}
	if !reflect.DeepEqual(tr.Effects, wantEffects) {
		t.Fatalf("AUTH_OK_READY effects=%+v, want %+v", tr.Effects, wantEffects)
	}

	// Spawn path: Discovering -> NEED_SPAWN -> Launching -> SPAWNED_PID -> Attaching
	s2 := Status{Phase: PhaseDiscovering, MsfKind: MsfKindUnknown}
	tr = Reduce(s2, Event{Type: EventNeedSpawn}, Options{})
	if tr.Next.Phase != PhaseLaunching || !reflect.DeepEqual(tr.Effects, []Effect{{Type: EffectRunSpawn}}) {
		t.Fatalf("NEED_SPAWN failed: %+v", tr)
	}
	tr = Reduce(tr.Next, Event{Type: EventSpawnedPID, PID: 7777}, Options{})
	if tr.Next.Phase != PhaseAttaching || tr.Next.PID != 7777 || !reflect.DeepEqual(tr.Effects, []Effect{{Type: EffectRunAttach, PID: 7777}}) {
		t.Fatalf("SPAWNED_PID failed: %+v", tr)
	}
}

func TestBackoffSequenceAndCircuitBreaker(t *testing.T) {
	t.Parallel()

	// Reference custom sequence: 500ms -> 1000ms -> 2000ms -> Faulted on attempt 4.
	customOpts := Options{
		InitialBackoff:       500 * time.Millisecond,
		MaxBackoff:           2000 * time.Millisecond,
		MaxReconnectAttempts: 4,
	}
	st := CreateInitialStatus()
	st.Phase = PhaseConnecting
	var customDelays []time.Duration
	for i := 0; i < 4; i++ {
		tr := Reduce(st, Event{Type: EventConnErrorOrTimeout, Reason: "eof"}, customOpts)
		var timer *Effect
		for idx := range tr.Effects {
			if tr.Effects[idx].Type == EffectScheduleReconnect {
				timer = &tr.Effects[idx]
				break
			}
		}
		if i < 3 {
			if tr.Next.Phase != PhaseReconnecting || timer == nil {
				t.Fatalf("attempt %d: expected Reconnecting with timer, got %+v", i+1, tr)
			}
			customDelays = append(customDelays, timer.Delay)
			// Simulate BACKOFF_FIRED -> Discovering -> Connecting for next failure.
			back := Reduce(tr.Next, Event{Type: EventBackoffFired}, customOpts)
			if back.Next.Phase != PhaseDiscovering {
				t.Fatalf("BACKOFF_FIRED should enter Discovering, got %s", back.Next.Phase)
			}
			st = back.Next
			st.Phase = PhaseConnecting
		} else {
			if tr.Next.Phase != PhaseFaulted || timer != nil {
				t.Fatalf("attempt %d: expected Faulted without timer, got %+v", i+1, tr)
			}
			if tr.Next.ReconnectAttempt != 4 || tr.Next.LastError != "eof" {
				t.Fatalf("unexpected faulted state: %+v", tr.Next)
			}
		}
	}
	wantCustom := []time.Duration{500 * time.Millisecond, 1000 * time.Millisecond, 2000 * time.Millisecond}
	if !reflect.DeepEqual(customDelays, wantCustom) {
		t.Fatalf("custom backoff delays=%v, want %v", customDelays, wantCustom)
	}

	// Default sequence: 500ms -> 15000ms cap, maxReconnectAttempts=10.
	st = CreateInitialStatus()
	st.Phase = PhaseReady
	var defaultDelays []time.Duration
	for i := 1; i <= DefaultMaxReconnectAttempts; i++ {
		tr := Reduce(st, Event{Type: EventChannelClosed, Reason: "rst"}, Options{})
		if i < DefaultMaxReconnectAttempts {
			if tr.Next.Phase != PhaseReconnecting || tr.Next.ReconnectAttempt != i {
				t.Fatalf("default attempt %d: unexpected status %+v", i, tr.Next)
			}
			// Ready -> CHANNEL_CLOSED must include STOP_HEARTBEAT, CLOSE_CHANNELS, EMIT_OFFLINE, SCHEDULE_RECONNECT.
			if len(tr.Effects) != 4 ||
				tr.Effects[0].Type != EffectStopHeartbeat ||
				tr.Effects[1].Type != EffectCloseChannels ||
				tr.Effects[2].Type != EffectEmitOffline || tr.Effects[2].Reason != "rst" ||
				tr.Effects[3].Type != EffectScheduleReconnect {
				t.Fatalf("default attempt %d: unexpected effects %+v", i, tr.Effects)
			}
			defaultDelays = append(defaultDelays, tr.Effects[3].Delay)
			st = tr.Next
			st.Phase = PhaseReady
		} else {
			if tr.Next.Phase != PhaseFaulted || tr.Next.ReconnectAttempt != DefaultMaxReconnectAttempts {
				t.Fatalf("default attempt %d: expected Faulted, got %+v", i, tr.Next)
			}
			if len(tr.Effects) != 3 || tr.Effects[2].Type != EffectEmitOffline {
				t.Fatalf("default attempt %d: expected offline without schedule, got %+v", i, tr.Effects)
			}
		}
	}
	wantDefault := []time.Duration{
		500 * time.Millisecond,
		1000 * time.Millisecond,
		2000 * time.Millisecond,
		4000 * time.Millisecond,
		8000 * time.Millisecond,
		15000 * time.Millisecond,
		15000 * time.Millisecond,
		15000 * time.Millisecond,
		15000 * time.Millisecond,
	}
	if !reflect.DeepEqual(defaultDelays, wantDefault) {
		t.Fatalf("default backoff delays=%v, want %v", defaultDelays, wantDefault)
	}

	// Overflow guard for large attempt counts.
	if got := computeBackoff(500*time.Millisecond, 15000*time.Millisecond, 100); got != 15000*time.Millisecond {
		t.Fatalf("large attempt overflowed: got %v", got)
	}
}

func TestStableOnlineResetAndStateTransitions(t *testing.T) {
	t.Parallel()

	// Ready with ReconnectAttempt > 0 resets cleanly to 0 with no effects.
	s := Status{Phase: PhaseReady, MsfKind: MsfKindCore, UIN: 10001, ReconnectAttempt: 5}
	tr := Reduce(s, Event{Type: EventStableOnlineReset}, DefaultOptions())
	if tr.Next.Phase != PhaseReady || tr.Next.ReconnectAttempt != 0 || len(tr.Effects) != 0 {
		t.Fatalf("STABLE_ONLINE_RESET failed: %+v", tr)
	}

	// Ready with ReconnectAttempt == 0 is an identity no-op.
	tr2 := Reduce(tr.Next, Event{Type: EventStableOnlineReset}, DefaultOptions())
	if tr2.Next != tr.Next || len(tr2.Effects) != 0 {
		t.Fatalf("idempotent STABLE_ONLINE_RESET failed: %+v", tr2)
	}

	// Ready -> STATE_NOT_READY -> WaitingLogin [EMIT_OFFLINE]
	tr = Reduce(s, Event{Type: EventStateNotReady, Reason: "kicked"}, DefaultOptions())
	if tr.Next.Phase != PhaseWaitingLogin || tr.Next.LastError != "kicked" {
		t.Fatalf("STATE_NOT_READY failed: %+v", tr.Next)
	}
	if !reflect.DeepEqual(tr.Effects, []Effect{{Type: EffectEmitOffline, Reason: "kicked"}}) {
		t.Fatalf("STATE_NOT_READY effects=%+v", tr.Effects)
	}

	// WaitingLogin -> CHANNEL_CLOSED does NOT emit EMIT_OFFLINE (wasOnline=false).
	tr = Reduce(tr.Next, Event{Type: EventChannelClosed, Reason: "eof"}, DefaultOptions())
	for _, ef := range tr.Effects {
		if ef.Type == EffectEmitOffline {
			t.Fatalf("WaitingLogin CHANNEL_CLOSED must not emit EMIT_OFFLINE: %+v", tr.Effects)
		}
	}

	// WaitingLogin -> DETACH_REQ does NOT emit EMIT_OFFLINE.
	wl := Status{Phase: PhaseWaitingLogin, MsfKind: MsfKindCore}
	tr = Reduce(wl, Event{Type: EventDetachReq}, DefaultOptions())
	wantDetachWL := []Effect{{Type: EffectStopHeartbeat}, {Type: EffectSendDetach}}
	if tr.Next.Phase != PhaseDetaching || !reflect.DeepEqual(tr.Effects, wantDetachWL) {
		t.Fatalf("WaitingLogin DETACH_REQ failed: %+v", tr)
	}

	// Detaching -> DETACH_BUSY_TIMEOUT leaves Detaching into Faulted and closes channels.
	tr = Reduce(tr.Next, Event{Type: EventDetachBusyTimeout, ActiveRefs: 3}, DefaultOptions())
	if tr.Next.Phase != PhaseFaulted || tr.Next.LastError != "DETACH_BUSY (active_refs=3)" {
		t.Fatalf("DETACH_BUSY_TIMEOUT failed: %+v", tr.Next)
	}
	if !reflect.DeepEqual(tr.Effects, []Effect{{Type: EffectCloseChannels}}) {
		t.Fatalf("DETACH_BUSY_TIMEOUT effects=%+v", tr.Effects)
	}

	// Faulted ignores all events except RESET.
	faulted := tr.Next
	for _, evType := range AllEventTypes() {
		if evType == EventReset {
			continue
		}
		ignored := Reduce(faulted, Event{Type: evType, Reason: "x"}, DefaultOptions())
		if ignored.Next != faulted || len(ignored.Effects) != 0 {
			t.Fatalf("Faulted must ignore %s, got %+v", evType, ignored)
		}
	}
	reset := Reduce(faulted, Event{Type: EventReset}, DefaultOptions())
	if reset.Next != CreateInitialStatus() || len(reset.Effects) != 0 {
		t.Fatalf("Faulted RESET must return initial status, got %+v", reset)
	}
}

func TestFailureTransitionsCoverage(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		phase     Phase
		ev        Event
		wantPhase Phase
		wantErr   string
		wantEff   []EffectType
	}{
		{"preflight_fail", PhasePreflight, Event{Type: EventPreflightFail, Reason: "rid"}, PhaseFaulted, "rid", nil},
		{"discover_fail", PhaseDiscovering, Event{Type: EventDiscoverFail, Reason: "none"}, PhaseFaulted, "none", nil},
		{"spawn_fail", PhaseLaunching, Event{Type: EventSpawnFail, Reason: "enoent"}, PhaseFaulted, "enoent", nil},
		{"attach_fail", PhaseAttaching, Event{Type: EventAttachFail, Reason: "ptrace"}, PhaseFaulted, "ptrace", nil},
		{"auth_fail", PhaseAuthenticating, Event{Type: EventAuthFailOrTimeout, Reason: "mac"}, PhaseReconnecting, "mac", []EffectType{EffectStopHeartbeat, EffectCloseChannels, EffectScheduleReconnect}},
		{"host_exited_max_retry", PhaseReconnecting, Event{Type: EventHostExitedMaxRetry, Reason: "exit"}, PhaseFaulted, "exit", nil},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			st := CreateInitialStatus()
			st.Phase = tc.phase
			tr := Reduce(st, tc.ev, DefaultOptions())
			if tr.Next.Phase != tc.wantPhase || tr.Next.LastError != tc.wantErr {
				t.Fatalf("got phase=%s err=%q, want phase=%s err=%q", tr.Next.Phase, tr.Next.LastError, tc.wantPhase, tc.wantErr)
			}
			var gotTypes []EffectType
			for _, ef := range tr.Effects {
				gotTypes = append(gotTypes, ef.Type)
			}
			if !reflect.DeepEqual(gotTypes, tc.wantEff) {
				t.Fatalf("effects=%v, want %v", gotTypes, tc.wantEff)
			}
		})
	}
}

func TestProperty1000StepsPRNGInvariants(t *testing.T) {
	t.Parallel()

	rng := newMulberry32(9901)
	events := []Event{
		{Type: EventStart},
		{Type: EventPreflightOK},
		{Type: EventPreflightFail, Reason: "rid"},
		{Type: EventSessionFound, PID: 1, Gen: "0000000000000001"},
		{Type: EventProcessFound, PID: 2},
		{Type: EventNeedSpawn},
		{Type: EventDiscoverFail, Reason: "none"},
		{Type: EventSpawnedPID, PID: 3},
		{Type: EventSpawnFail, Reason: "enoent"},
		{Type: EventHandoffOK, PID: 3, Gen: "0000000000000002"},
		{Type: EventAttachFail, Reason: "ptrace"},
		{Type: EventBothConnected},
		{Type: EventConnErrorOrTimeout, Reason: "timeout"},
		{Type: EventAuthOKNotReady, MsfKind: MsfKindLegacy, UIN: 0},
		{Type: EventAuthOKReady, MsfKind: MsfKindCore, UIN: 7},
		{Type: EventAuthFailOrTimeout, Reason: "mac"},
		{Type: EventStateReady, MsfKind: MsfKindCore, UIN: 7},
		{Type: EventStateNotReady, Reason: "wait"},
		{Type: EventChannelClosed, Reason: "rst"},
		{Type: EventBackoffFired},
		{Type: EventHostExitedMaxRetry, Reason: "exit"},
		{Type: EventDetachReq},
		{Type: EventDetachOK},
		{Type: EventDetachBusyTimeout, ActiveRefs: 1},
		{Type: EventStableOnlineReset},
		{Type: EventReset},
	}
	if len(events) != 26 {
		t.Fatalf("event pool must cover all 26 events, got %d", len(events))
	}

	s := CreateInitialStatus()
	opts := DefaultOptions()

	verifyStep := func(label string, step int, cur Status, ev Event) Status {
		snap := cur
		tr := Reduce(cur, ev, opts)

		// Invariant 1: prev status is immutable (value copy unchanged).
		if cur != snap {
			t.Fatalf("%s step %d: prev mutated from %+v to %+v", label, step, snap, cur)
		}
		// Invariant 2: Next phase and MsfKind are always valid.
		if !tr.Next.Phase.Valid() {
			t.Fatalf("%s step %d: invalid next phase %q", label, step, tr.Next.Phase)
		}
		if !tr.Next.MsfKind.Valid() {
			t.Fatalf("%s step %d: invalid MsfKind %q", label, step, tr.Next.MsfKind)
		}
		// Invariant 3: ReconnectAttempt is always >= 0.
		if tr.Next.ReconnectAttempt < 0 {
			t.Fatalf("%s step %d: negative ReconnectAttempt %d", label, step, tr.Next.ReconnectAttempt)
		}
		// Invariant 4: Stopped is strictly absorbing.
		if cur.Phase == PhaseStopped {
			if tr.Next != cur || len(tr.Effects) != 0 {
				t.Fatalf("%s step %d: Stopped escaped on %s -> %+v", label, step, ev.Type, tr)
			}
		}
		// Invariant 5: Faulted only transitions on RESET.
		if cur.Phase == PhaseFaulted && ev.Type != EventReset {
			if tr.Next != cur || len(tr.Effects) != 0 {
				t.Fatalf("%s step %d: Faulted mutated on %s -> %+v", label, step, ev.Type, tr)
			}
		}
		// Invariant 6: SCHEDULE_RECONNECT delay always within (0, MaxBackoff].
		for _, ef := range tr.Effects {
			if ef.Type == EffectScheduleReconnect {
				if ef.Delay <= 0 || ef.Delay > opts.MaxBackoff {
					t.Fatalf("%s step %d: invalid reconnect delay %v", label, step, ef.Delay)
				}
			}
		}
		return tr.Next
	}

	// 1) Canonical 1000-step PRNG walk from CreateInitialStatus().
	for i := 0; i < 1000; i++ {
		ev := events[int(rng.nextFloat64()*float64(len(events)))]
		s = verifyStep("uniform", i, s, ev)
		if s.Phase == PhaseStopped && i%50 == 0 {
			s = CreateInitialStatus()
		}
	}

	// 2) Full 13x26 state-event matrix check + seeded random walks from every phase
	//    so deep states (Connecting/Authenticating/WaitingLogin/Ready/Detaching/Stopped)
	//    are deterministically exercised.
	reached := make(map[Phase]bool, 13)
	for _, startPhase := range AllPhases() {
		seedStatus := CreateInitialStatus()
		seedStatus.Phase = startPhase
		seedStatus.ReconnectAttempt = 2
		for idx, ev := range events {
			next := verifyStep("matrix-"+string(startPhase), idx, seedStatus, ev)
			reached[next.Phase] = true
		}
		cur := seedStatus
		for i := 0; i < 100; i++ {
			ev := events[int(rng.nextFloat64()*float64(len(events)))]
			cur = verifyStep("seeded-"+string(startPhase), i, cur, ev)
			reached[cur.Phase] = true
		}
	}
	if len(reached) != 13 {
		t.Fatalf("expected all 13 phases reached, got %d: %v", len(reached), reached)
	}
}
