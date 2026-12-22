package manager

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"obrt/internal/model"
)

func newEventFilterManager(t *testing.T) (*Manager, string) {
	t.Helper()
	m, _ := newManager(t)
	dir := testRoot(t)
	cfgDir := filepath.Join(dir, "config")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	cfgPath := filepath.Join(cfgDir, "obrt.json")
	if err := os.WriteFile(cfgPath, []byte(`{"webui":{"enabled":true},"instances":[]}`), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	m.SetConfigPath(cfgPath)
	return m, cfgPath
}

func TestEventFilterDropsBeforeEngine(t *testing.T) {
	m, _ := newEventFilterManager(t)
	cfg := Config{ID: "i1", Enabled: false, Source: SourceConfig{Kind: "fake"},
		StorePath: filepath.Join(t.TempDir(), "i1.db"), AppVersion: "test"}
	if errs := m.Load(context.Background(), []Config{cfg}); len(errs) > 0 {
		t.Fatalf("load: %v", errs)
	}
	inst, err := m.lookup("i1")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = inst.Stop(context.Background()) })
	policy := model.EventFilter{Version: model.EventFilterVersion, Enabled: true, Mode: model.EventFilterModeBlacklist,
		Entries: []model.EventFilterEntry{{Kind: model.EventFilterPrivate, UIN: 100}, {Kind: model.EventFilterGroup, UIN: 300}}}
	if err := m.SaveEventFilter(policy); err != nil {
		t.Fatalf("save filter: %v", err)
	}

	ch, cancel := inst.eng.Subscribe(8)
	defer cancel()

	dropped := model.Event{Kind: model.KindFriendMessage, UserID: 100, SelfUIN: 7, Text: "hi"}
	inst.deliver(dropped)
	select {
	case ev := <-ch:
		t.Fatalf("blocked message reached the engine: %s", string(ev))
	case <-time.After(120 * time.Millisecond):
	}

	droppedGroup := model.Event{Kind: model.KindGroupMessage, GroupID: 300, UserID: 42, Text: "hi"}
	inst.deliver(droppedGroup)
	select {
	case ev := <-ch:
		t.Fatalf("blocked group message reached the engine: %s", string(ev))
	case <-time.After(120 * time.Millisecond):
	}

	allowed := model.Event{Kind: model.KindFriendMessage, UserID: 101, SelfUIN: 7, Text: "hello"}
	inst.deliver(allowed)
	select {
	case ev := <-ch:
		if !strings.Contains(string(ev), `"user_id":101`) {
			t.Fatalf("unexpected event: %s", string(ev))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("allowed message did not reach the engine")
	}
}

func TestEventFilterHotUpdateAndCrud(t *testing.T) {
	m, cfgPath := newEventFilterManager(t)

	added, skipped, err := m.AddEventFilterEntries(model.EventFilterPrivate, []uint64{100, 200, 100, 0}, 0)
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	if len(added) != 2 || len(skipped) != 2 {
		t.Fatalf("added=%v skipped=%v", added, skipped)
	}
	cur := m.EventFilter()
	if len(cur.Entries) != 2 {
		t.Fatalf("entries=%+v", cur.Entries)
	}
	// Persisted to config/event-filter.json beside obrt.json.
	if _, err := os.Stat(filepath.Join(filepath.Dir(cfgPath), "event-filter.json")); err != nil {
		t.Fatalf("event-filter.json missing: %v", err)
	}

	if err := m.RenameEventFilterEntry(model.EventFilterPrivate, 100, "手改", 0); err != nil {
		t.Fatalf("rename: %v", err)
	}
	entry, ok := m.EventFilter().EventFilterEntry(model.EventFilterPrivate, 100, 0)
	if !ok || entry.Name != "手改" || entry.NameSource != model.EventFilterNameManual {
		t.Fatalf("renamed entry=%+v", entry)
	}

	if err := m.RemoveEventFilterEntry(model.EventFilterPrivate, 200, 0); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if m.EventFilter().Has(model.EventFilterPrivate, 200, 0) {
		t.Fatal("removed entry still present")
	}

	// Toggle enabled and mode through the same policy object.
	pol := m.EventFilter()
	pol.Enabled = true
	pol.Mode = model.EventFilterModeWhitelist
	if err := m.SaveEventFilter(pol); err != nil {
		t.Fatalf("save: %v", err)
	}
	// Hot: the next evaluation sees the new policy without restart.
	if !m.EventFilterDrop(model.Event{Kind: model.KindFriendMessage, UserID: 999}) {
		t.Fatal("whitelist mode must drop unlisted message immediately")
	}
}

func TestEventFilterInvalidInputRejected(t *testing.T) {
	m, _ := newEventFilterManager(t)
	if _, _, err := m.AddEventFilterEntries("weird", []uint64{1}, 0); err == nil {
		t.Fatal("invalid kind accepted")
	}
	if err := m.RenameEventFilterEntry(model.EventFilterPrivate, 555, "x", 0); err == nil {
		t.Fatal("renaming a missing entry accepted")
	}
}

// TestNoDirectEngineEventCall guards the single exit: every event must go
// through deliver() so the filter can never be bypassed by a new call site.
func TestNoDirectEngineEventCall(t *testing.T) {
	dir := filepath.Dir(".")
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if f.IsDir() || !strings.HasSuffix(f.Name(), ".go") || strings.HasSuffix(f.Name(), "_test.go") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, f.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if f.Name() == "instance.go" {
			continue // deliver() itself is the only allowed call site
		}
		if strings.Contains(string(raw), "eng.Event(") {
			t.Fatalf("%s calls eng.Event directly; use instance.deliver", f.Name())
		}
	}
}
