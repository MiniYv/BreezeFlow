package manager

// eventfilter.go owns the message-event drop policy: friends and groups listed
// here never reach any downstream protocol adapter. The policy is a config file
// beside obrt.json and is hot-swapped by an atomic pointer.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"obrt/internal/model"
)

// eventFilterPath returns config/event-filter.json beside the main config.
func (m *Manager) eventFilterPath() string {
	cfg := strings.TrimSpace(m.configPath)
	if cfg == "" {
		return "event-filter.json"
	}
	dir := filepath.Dir(cfg)
	if dir == "." || dir == "" {
		return "event-filter.json"
	}
	return filepath.Join(dir, "event-filter.json")
}

// loadEventFilter reads the policy once and caches it; a broken file falls back
// to a disabled policy rather than blocking startup.
func (m *Manager) loadEventFilter() *model.EventFilter {
	if p := m.evf.Load(); p != nil {
		return p
	}
	f := &model.EventFilter{Version: model.EventFilterVersion, Enabled: false, Mode: model.EventFilterModeBlacklist}
	path := m.eventFilterPath()
	if raw, err := os.ReadFile(path); err == nil {
		var file model.EventFilter
		if json.Unmarshal(raw, &file) == nil {
			file.Normalize()
			if file.Validate() == nil {
				f = &file
			} else if m.log != nil {
				m.log.Warnf("event filter file rejected, using disabled policy: %v", file.Validate())
			}
		}
	}
	m.evf.Store(f)
	return f
}

// EventFilter returns a copy of the live policy.
func (m *Manager) EventFilter() model.EventFilter {
	f := m.loadEventFilter()
	out := *f
	out.Entries = append([]model.EventFilterEntry(nil), f.Entries...)
	if out.Entries == nil {
		out.Entries = []model.EventFilterEntry{}
	}
	return out
}

// SaveEventFilter validates, persists and hot-swaps the whole policy.
func (m *Manager) SaveEventFilter(policy model.EventFilter) error {
	policy.Normalize()
	if err := policy.Validate(); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(policy, "", "  ")
	if err != nil {
		return fmt.Errorf("eventfilter: marshal: %w", err)
	}
	path := m.eventFilterPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("eventfilter: create dir: %w", err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o600); err != nil {
		return fmt.Errorf("eventfilter: write: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("eventfilter: replace: %w", err)
	}
	cp := policy
	cp.Entries = append([]model.EventFilterEntry(nil), policy.Entries...)
	m.evf.Store(&cp)
	if m.log != nil {
		m.log.Infof("event filter updated entries=%d mode=%s enabled=%v", len(cp.Entries), cp.Mode, cp.Enabled)
	}
	return nil
}

// EventFilterDrop reports whether the event must not reach any downstream.
func (m *Manager) EventFilterDrop(ev model.Event) bool {
	if m == nil {
		return false
	}
	return m.loadEventFilter().Drop(ev)
}

// AddEventFilterEntries adds kind/uin pairs for one account (account 0 means
// every account), skipping zero or duplicate ids.
func (m *Manager) AddEventFilterEntries(kind string, uins []uint64, account uint64) (added, skipped []uint64, err error) {
	kind = strings.ToLower(strings.TrimSpace(kind))
	if kind != model.EventFilterPrivate && kind != model.EventFilterGroup {
		return nil, nil, fmt.Errorf("eventfilter: invalid kind %q", kind)
	}
	cur := m.EventFilter()
	seen := map[uint64]bool{}
	for _, e := range cur.Entries {
		if e.Kind == kind && e.Account == account {
			seen[e.UIN] = true
		}
	}
	for _, u := range uins {
		if u == 0 || u > 1<<62 || seen[u] {
			skipped = append(skipped, u)
			continue
		}
		seen[u] = true
		cur.Entries = append(cur.Entries, model.EventFilterEntry{Kind: kind, Account: account, UIN: u, NameSource: model.EventFilterNameAPI})
		added = append(added, u)
	}
	if len(added) == 0 {
		return nil, skipped, nil
	}
	// Best-effort name lookup from the cached friend/group lists.
	names := m.eventFilterNames(kind)
	for i := range cur.Entries {
		e := &cur.Entries[i]
		if e.Kind != kind || e.NameSource == model.EventFilterNameManual || e.Name != "" {
			continue
		}
		if n, ok := names[e.UIN]; ok {
			e.Name = n
		}
	}
	return added, skipped, m.SaveEventFilter(cur)
}

// RemoveEventFilterEntry removes one listed id for the given account.
func (m *Manager) RemoveEventFilterEntry(kind string, uin uint64, account uint64) error {
	cur := m.EventFilter()
	out := cur.Entries[:0]
	for _, e := range cur.Entries {
		if e.Kind == kind && e.UIN == uin && e.Account == account {
			continue
		}
		out = append(out, e)
	}
	if len(out) == len(cur.Entries) {
		return nil
	}
	cur.Entries = out
	return m.SaveEventFilter(cur)
}

// RenameEventFilterEntry sets a manual display name that refreshes never overwrite.
func (m *Manager) RenameEventFilterEntry(kind string, uin uint64, name string, account uint64) error {
	cur := m.EventFilter()
	found := false
	for i := range cur.Entries {
		if cur.Entries[i].Kind == kind && cur.Entries[i].UIN == uin && cur.Entries[i].Account == account {
			cur.Entries[i].Name = strings.TrimSpace(name)
			cur.Entries[i].NameSource = model.EventFilterNameManual
			found = true
		}
	}
	if !found {
		return fmt.Errorf("eventfilter: entry %s:%d not found", kind, uin)
	}
	return m.SaveEventFilter(cur)
}

// RefreshEventFilter re-reads names from QQ for all entries (or one entry) and
// leaves manually renamed entries untouched. It returns how many changed.
func (m *Manager) RefreshEventFilter(kind string, uin uint64) (refreshed, failed int, err error) {
	cur := m.EventFilter()
	want := map[string]bool{}
	for _, e := range cur.Entries {
		if kind != "" && e.Kind != kind {
			continue
		}
		if uin != 0 && e.UIN != uin {
			continue
		}
		want[e.Kind] = true
	}
	if len(want) == 0 {
		return 0, 0, nil
	}
	changed := false
	for k := range want {
		names, nerr := m.eventFilterNamesErr(k)
		if nerr != nil {
			failed++
			continue
		}
		for i := range cur.Entries {
			e := &cur.Entries[i]
			if e.Kind != k || e.NameSource == model.EventFilterNameManual {
				continue
			}
			if kind != "" && e.Kind != kind {
				continue
			}
			if uin != 0 && e.UIN != uin {
				continue
			}
			if n, ok := names[e.UIN]; ok && n != "" && n != e.Name {
				e.Name = n
				changed = true
				refreshed++
			}
		}
	}
	if !changed {
		return refreshed, failed, nil
	}
	return refreshed, failed, m.SaveEventFilter(cur)
}

// eventFilterNames reads cached names; failures yield an empty map.
func (m *Manager) eventFilterNames(kind string) map[uint64]string {
	names, err := m.eventFilterNamesErr(kind)
	if err != nil {
		return map[uint64]string{}
	}
	return names
}

// eventFilterNamesErr reads friend nicknames or group names from the first
// instance. The lists are cached by the host, so this is cheap and only touches
// QQ when the cache is cold.
func (m *Manager) eventFilterNamesErr(kind string) (map[uint64]string, error) {
	out := map[uint64]string{}
	m.mu.RLock()
	var lnk *qqLink
	for _, id := range m.order {
		if inst, ok := m.insts[id]; ok && inst.qqlnk != nil {
			lnk = inst.qqlnk
			break
		}
	}
	m.mu.RUnlock()
	if lnk == nil {
		return out, fmt.Errorf("eventfilter: no instance available")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if kind == model.EventFilterGroup {
		groups, err := lnk.Groups(ctx, false)
		if err != nil {
			return out, err
		}
		for _, g := range groups {
			if g.Code > 0 {
				out[uint64(g.Code)] = g.Name
			}
		}
		return out, nil
	}
	friends, err := lnk.Friends(ctx)
	if err != nil {
		return out, err
	}
	for _, f := range friends {
		if f.UIN > 0 {
			name := strings.TrimSpace(f.Remark)
			if name == "" {
				name = strings.TrimSpace(f.Nickname)
			}
			out[uint64(f.UIN)] = name
		}
	}
	return out, nil
}

// eventFilterAtomic is the pointer type stored on Manager.
type eventFilterAtomic = atomic.Pointer[model.EventFilter]

// wireInstance points one instance at the live filter, so an updated policy takes
// effect without restarting the instance.
func (m *Manager) wireInstance(inst *instance) {
	if inst == nil {
		return
	}
	inst.filterDrop = m.EventFilterDrop
}
