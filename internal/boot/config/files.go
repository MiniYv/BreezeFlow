package config

import (
	"encoding/json"
	"fmt"
)

// EnsureResult reports which runtime config files Ensure created or migrated.
type EnsureResult struct {
	CreatedObrt        bool
	MigratedObrt       bool
	CreatedPermissions bool
	CreatedCache       bool
	CreatedEventFilter bool
}

// Ensure prepares config/ and generates any missing files. A legacy root
// obrt.json is copied to config/obrt.json without removing the old file.
func Ensure(paths Paths) (EnsureResult, error) {
	var res EnsureResult
	if err := EnsureDir(paths.Dir); err != nil {
		return res, err
	}

	exists, err := fileExists(paths.Obrt)
	if err != nil {
		return res, fmt.Errorf("config: stat %s: %w", paths.Obrt, err)
	}
	if !exists {
		migrated := false
		if legacy := paths.LegacyObrt(); legacy != "" {
			legacyExists, lerr := fileExists(legacy)
			if lerr != nil {
				return res, fmt.Errorf("config: stat legacy %s: %w", legacy, lerr)
			}
			if legacyExists {
				raw, rerr := ReadFileNoSymlink(legacy)
				if rerr != nil {
					return res, fmt.Errorf("config: read legacy %s: %w", legacy, rerr)
				}
				if !json.Valid(raw) {
					return res, fmt.Errorf("config: legacy %s is not valid JSON", legacy)
				}
				if werr := WriteFileAtomic(paths.Obrt, raw, 0o600); werr != nil {
					return res, werr
				}
				res.MigratedObrt = true
				migrated = true
			}
		}
		if !migrated {
			raw, merr := json.MarshalIndent(Default(), "", "  ")
			if merr != nil {
				return res, fmt.Errorf("config: marshal default obrt: %w", merr)
			}
			if werr := WriteFileAtomic(paths.Obrt, append(raw, '\n'), 0o600); werr != nil {
				return res, werr
			}
			res.CreatedObrt = true
		}
	}

	exists, err = fileExists(paths.Permissions)
	if err != nil {
		return res, fmt.Errorf("config: stat %s: %w", paths.Permissions, err)
	}
	if !exists {
		if err := SavePermissions(paths.Permissions, DefaultPermissions()); err != nil {
			return res, err
		}
		res.CreatedPermissions = true
	}

	exists, err = fileExists(paths.Cache)
	if err != nil {
		return res, fmt.Errorf("config: stat %s: %w", paths.Cache, err)
	}
	if !exists {
		if err := SaveCache(paths.Cache, DefaultCache()); err != nil {
			return res, err
		}
		res.CreatedCache = true
	}

	exists, err = fileExists(paths.EventFilter)
	if err != nil {
		return res, fmt.Errorf("config: stat %s: %w", paths.EventFilter, err)
	}
	if !exists {
		if err := SaveEventFilter(paths.EventFilter, DefaultEventFilter()); err != nil {
			return res, err
		}
		res.CreatedEventFilter = true
	}
	return res, nil
}
