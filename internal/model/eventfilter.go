package model

import (
	"fmt"
	"sort"
	"strings"
)

// Event filter constants. The filter drops message events at the protocol exit
// so a blocked friend or group never reaches any downstream bot.
const (
	EventFilterVersion = 1

	EventFilterPrivate = "private"
	EventFilterGroup   = "group"

	EventFilterModeBlacklist = "blacklist"
	EventFilterModeWhitelist = "whitelist"

	EventFilterNameAPI    = "api"
	EventFilterNameManual = "manual"
)

// EventFilterEntry is one listed friend (private) or group (group).
type EventFilterEntry struct {
	Kind string `json:"kind"`
	// Account scopes the entry to one QQ account (its self UIN). Zero applies
	// the entry to every account.
	Account    uint64 `json:"account,omitempty"`
	UIN        uint64 `json:"uin"`
	Name       string `json:"name,omitempty"`
	Avatar     string `json:"avatar,omitempty"`
	NameSource string `json:"nameSource,omitempty"`
}

// EventFilter is the persisted event drop policy. Mode applies to both kinds
// together; Enabled is the single master switch.
type EventFilter struct {
	Version int                `json:"version"`
	Enabled bool               `json:"enabled"`
	Mode    string             `json:"mode"`
	Entries []EventFilterEntry `json:"entries"`
}

// Normalize fills defaults and canonicalizes entries in place.
func (f *EventFilter) Normalize() {
	if f == nil {
		return
	}
	if f.Version == 0 {
		f.Version = EventFilterVersion
	}
	if f.Mode == "" {
		f.Mode = EventFilterModeBlacklist
	}
	f.Mode = strings.ToLower(strings.TrimSpace(f.Mode))
	for i := range f.Entries {
		e := &f.Entries[i]
		e.Kind = strings.ToLower(strings.TrimSpace(e.Kind))
		e.Name = strings.TrimSpace(e.Name)
		if e.NameSource == "" {
			e.NameSource = EventFilterNameAPI
		}
	}
	// Compact duplicates: the first occurrence wins.
	seen := make(map[string]bool, len(f.Entries))
	out := f.Entries[:0]
	for _, e := range f.Entries {
		key := eventFilterEntryKey(e)
		if e.UIN == 0 || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, e)
	}
	f.Entries = out
	sort.SliceStable(f.Entries, func(i, j int) bool {
		if f.Entries[i].Kind != f.Entries[j].Kind {
			return f.Entries[i].Kind < f.Entries[j].Kind
		}
		return f.Entries[i].UIN < f.Entries[j].UIN
	})
}

// EventFilterKey builds the map key of one entry.
func EventFilterKey(kind string, uin uint64) string {
	return fmt.Sprintf("%s:%d", kind, uin)
}

// eventFilterEntryKey includes the account so the same subject can be listed
// separately for different QQ accounts.
func eventFilterEntryKey(e EventFilterEntry) string {
	return fmt.Sprintf("%d:%s:%d", e.Account, e.Kind, e.UIN)
}

// Validate checks the mode, kinds and UIN shapes.
func (f EventFilter) Validate() error {
	if f.Version != EventFilterVersion {
		return fmt.Errorf("eventfilter: unsupported version %d", f.Version)
	}
	if f.Mode != EventFilterModeBlacklist && f.Mode != EventFilterModeWhitelist {
		return fmt.Errorf("eventfilter: invalid mode %q", f.Mode)
	}
	seen := make(map[string]bool, len(f.Entries))
	for _, e := range f.Entries {
		if e.Kind != EventFilterPrivate && e.Kind != EventFilterGroup {
			return fmt.Errorf("eventfilter: invalid kind %q", e.Kind)
		}
		if e.UIN == 0 {
			return fmt.Errorf("eventfilter: uin must be greater than zero")
		}
		if e.UIN > 1<<62 {
			return fmt.Errorf("eventfilter: uin %d is out of range", e.UIN)
		}
		if e.Account > 1<<62 {
			return fmt.Errorf("eventfilter: account %d is out of range", e.Account)
		}
		key := eventFilterEntryKey(e)
		if seen[key] {
			return fmt.Errorf("eventfilter: duplicate entry %s", key)
		}
		seen[key] = true
		if e.NameSource != "" && e.NameSource != EventFilterNameAPI && e.NameSource != EventFilterNameManual {
			return fmt.Errorf("eventfilter: invalid nameSource %q", e.NameSource)
		}
	}
	return nil
}

// EventFilterEntry returns the stored entry for kind/uin that applies to the
// given account (account-specific entry wins over a global one).
func (f EventFilter) EventFilterEntry(kind string, uin uint64, account uint64) (EventFilterEntry, bool) {
	var global EventFilterEntry
	hasGlobal := false
	for _, e := range f.Entries {
		if e.Kind != kind || e.UIN != uin {
			continue
		}
		if account != 0 && e.Account == account {
			return e, true
		}
		if e.Account == 0 {
			global, hasGlobal = e, true
		}
	}
	return global, hasGlobal
}

// Has reports whether kind/uin is listed for the given account.
func (f EventFilter) Has(kind string, uin uint64, account uint64) bool {
	_, ok := f.EventFilterEntry(kind, uin, account)
	return ok
}

// HasAccount reports whether any scoped (non-global) entry exists for account.
func (f EventFilter) HasAccount(account uint64) bool {
	for _, e := range f.Entries {
		if e.Account == account {
			return true
		}
	}
	return false
}

// Subject maps a message event onto the filter subject. group uses the group
// number; a private message uses the other party's UIN, even for self echoes.
// ok is false for non-message events so only messages can be dropped.
func EventFilterSubject(ev Event) (kind string, uin uint64, ok bool) {
	switch ev.Kind {
	case KindGroupMessage:
		if ev.GroupID <= 0 {
			return EventFilterGroup, 0, true
		}
		return EventFilterGroup, uint64(ev.GroupID), true
	case KindFriendMessage, KindTempMessage:
		// Temp chat is still a one-to-one message; group traffic is matched
		// only by the group filter, never by a listed member's private UIN.
		peer := ev.UserID
		if peer <= 0 || peer == ev.SelfUIN {
			peer = ev.PeerID
		}
		if peer <= 0 {
			return EventFilterPrivate, 0, true
		}
		return EventFilterPrivate, uint64(peer), true
	}
	return "", 0, false
}

// Drop reports whether the event must be discarded before reaching downstream.
// Blacklist drops listed subjects; whitelist drops everything not listed.
// An unresolved UIN (0) never matches a list and is dropped in whitelist mode
// so an unidentifiable message cannot bypass a whitelist. Only message events
// can be dropped: requests, notices and recalls always pass. A message sent by
// this account itself is never dropped, because bots already choose whether
// to handle self echoes.
func (f EventFilter) Drop(ev Event) bool {
	if !f.Enabled {
		return false
	}
	if ev.SelfUIN > 0 && ev.UserID == ev.SelfUIN {
		return false
	}
	kind, uin, ok := EventFilterSubject(ev)
	if !ok {
		return false
	}
	// Entries scoped to one QQ account only match events of that account;
	// entries without an account apply to every account.
	hit := false
	if uin != 0 {
		hit = f.Has(kind, uin, uint64(ev.SelfUIN))
	}
	if f.Mode == EventFilterModeWhitelist {
		return !hit
	}
	return hit
}

// ParseEventFilterUINs splits a comma/space separated list and returns valid
// numeric QQ ids in input order, plus the raw tokens that were rejected.
func ParseEventFilterUINs(raw string) (uins []uint64, invalid []string) {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '，' || r == ' ' || r == '\n' || r == '\r' || r == '\t' || r == ';' || r == '、'
	})
	seen := map[uint64]bool{}
	for _, f := range fields {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		var v uint64
		ok := true
		for _, ch := range f {
			if ch < '0' || ch > '9' {
				ok = false
				break
			}
			v = v*10 + uint64(ch-'0')
			if v > 1<<62 {
				ok = false
				break
			}
		}
		if !ok || v == 0 {
			invalid = append(invalid, f)
			continue
		}
		if seen[v] {
			continue
		}
		seen[v] = true
		uins = append(uins, v)
	}
	return uins, invalid
}
