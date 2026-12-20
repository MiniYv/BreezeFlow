package config

import (
	"encoding/json"
	"fmt"
	"os"

	"obrt/internal/model"
)

// EventFilterVersion is the event-filter.json schema version.
const EventFilterVersion = model.EventFilterVersion

// DefaultEventFilter returns the built-in policy: disabled, blacklist mode.
func DefaultEventFilter() *model.EventFilter {
	f := &model.EventFilter{
		Version: EventFilterVersion,
		Enabled: false,
		Mode:    model.EventFilterModeBlacklist,
		Entries: []model.EventFilterEntry{},
	}
	return f
}

// LoadEventFilter reads and validates event-filter.json; a missing file yields
// the built-in defaults without writing.
func LoadEventFilter(path string) (*model.EventFilter, error) {
	raw, err := ReadFileNoSymlink(path)
	if err != nil {
		if os.IsNotExist(err) {
			return DefaultEventFilter(), nil
		}
		return nil, fmt.Errorf("config: read %s: %w", path, err)
	}
	f := &model.EventFilter{}
	if err := json.Unmarshal(raw, f); err != nil {
		return nil, fmt.Errorf("config: parse %s: %w", path, err)
	}
	f.Normalize()
	if err := f.Validate(); err != nil {
		return nil, err
	}
	return f, nil
}

// SaveEventFilter normalizes, validates and atomically writes the policy file.
func SaveEventFilter(path string, f *model.EventFilter) error {
	if f == nil {
		return fmt.Errorf("config: event filter is nil")
	}
	f.Normalize()
	if err := f.Validate(); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return fmt.Errorf("config: marshal event filter: %w", err)
	}
	raw = append(raw, '\n')
	return WriteFileAtomic(path, raw, 0o600)
}