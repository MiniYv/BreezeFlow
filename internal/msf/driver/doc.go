// Package driver implements the native MSF direct-connect driver core for BreezeFlow.
//
// It composes the Wave 1 primitives:
//   - internal/msf/fsm for the pure 13-state effect-returning lifecycle state machine;
//   - internal/msf/abi for PE64/ELF64 preflight probing and compatibility matrix gating;
//   - internal/msf/ams for AMS1 48B dual-channel HMAC-SHA256 IPC, handoff, and session reuse;
//   - internal/msf/state for bounded LRU indexes (UidMap, MessageStore, RequestStore,
//     SeenEventDeduper, MediaTokenStore), SingleFlightCache, and HistoryRequestGate;
//   - internal/protocol/msf/{pb,codec,highway} for SSO/OIDB wire codecs, inbound push
//     normalization, merged-forward safety bounds, and NTV2 RichMedia Highway uploads.
//
// All FSM transitions execute serially in a single-owner event loop guarded by a
// monotonic lifecycleGen (and per-connection connGen) to prevent stale async callbacks
// from polluting active sessions.
package driver
