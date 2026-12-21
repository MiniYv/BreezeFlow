package config

// instancefile.go reads and writes the per-account config/instances/<id>/instance.json
// files and migrates a legacy obrt.json that still carries a top-level instances
// array into those files plus registry rows. The migration backs up obrt.json
// first so a half-finished split can be rolled back by hand.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// instanceWriteMu serializes registry + instance file writes so a panel edit and
// a discovery-driven registration cannot interleave into a torn state.
var instanceWriteMu sync.Mutex

// InstanceIDFor derives the per-account instance id from a uin.
func InstanceIDFor(uin int64) string {
	return fmt.Sprintf("qq-%d", uin)
}

// LoadInstanceFile reads and normalizes one per-account instance.json.
func LoadInstanceFile(path string) (*InstanceConfig, error) {
	raw, err := ReadFileNoSymlink(path)
	if err != nil {
		return nil, fmt.Errorf("config: read %s: %w", path, err)
	}
	inst := &InstanceConfig{}
	if err := json.Unmarshal(raw, inst); err != nil {
		return nil, fmt.Errorf("config: parse %s: %w", path, err)
	}
	// Explicit {enabled:false,max:0} is a valid unlimited setting and must not be
	// rewritten into the built-in default, mirroring the legacy obrt.json loader.
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err == nil {
		if _, ok := probe["instanceConcurrency"]; ok {
			inst.instanceConcurrencySet = true
		}
	}
	normalizeInstance(inst, 0)
	return inst, nil
}

// SaveInstanceFile atomically writes one per-account instance.json.
func SaveInstanceFile(path string, inst *InstanceConfig) error {
	if inst == nil {
		return fmt.Errorf("config: instance is nil")
	}
	raw, err := json.MarshalIndent(inst, "", "  ")
	if err != nil {
		return fmt.Errorf("config: marshal instance %s: %w", path, err)
	}
	raw = append(raw, '\n')
	return WriteFileAtomic(path, raw, 0o600)
}

// StoreMove records a physical db file that must be relocated when an instance
// id changes during migration (qq -> qq-<uin>), so cookies and friend caches are
// not silently orphaned under the old name.
type StoreMove struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// MigrationResult reports what MigrateLegacyInstances changed.
type MigrationResult struct {
	Migrated   bool
	BackupPath string
	Accounts   []Account
	StoreMoves []StoreMove
}

// MigrateLegacyInstances splits a legacy obrt.json `instances` array into one
// instance.json per account plus registry rows, then strips the array from
// obrt.json. A missing file or an already-split file is a no-op.
func MigrateLegacyInstances(paths Paths) (MigrationResult, error) {
	var res MigrationResult
	raw, err := ReadFileNoSymlink(paths.Obrt)
	if err != nil {
		if os.IsNotExist(err) {
			return res, nil
		}
		return res, fmt.Errorf("config: read %s: %w", paths.Obrt, err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return res, fmt.Errorf("config: parse %s: %w", paths.Obrt, err)
	}
	instancesRaw, ok := top["instances"]
	if !ok {
		return res, nil
	}
	var legacy []InstanceConfig
	if err := json.Unmarshal(instancesRaw, &legacy); err != nil {
		return res, fmt.Errorf("config: parse instances in %s: %w", paths.Obrt, err)
	}

	// Back up before touching anything so a failed split is recoverable.
	backup := paths.Obrt + ".bak"
	if err := WriteFileAtomic(backup, raw, 0o600); err != nil {
		return res, fmt.Errorf("config: backup %s: %w", paths.Obrt, err)
	}
	res.BackupPath = backup

	dataDir := "data"
	if rawDir, ok := top["dataDir"]; ok {
		var s string
		if json.Unmarshal(rawDir, &s) == nil && strings.TrimSpace(s) != "" {
			dataDir = s
		}
	}

	instanceWriteMu.Lock()
	defer instanceWriteMu.Unlock()

	for i := range legacy {
		inst := legacy[i]
		normalizeInstance(&inst, i)
		newID := inst.ID
		if inst.Identity.UIN > 0 {
			newID = InstanceIDFor(inst.Identity.UIN)
		}
		// Relocate the store path only when the id actually changes; the physical
		// move is recorded for the manager layer to perform on startup. Config
		// files may spell separators either way, so normalize to the host form.
		if newID != inst.ID {
			oldPath := inst.Store.Path
			if oldPath == "" {
				oldPath = filepath.Join(dataDir, inst.ID+".db")
			} else {
				oldPath = filepath.FromSlash(oldPath)
			}
			newPath := filepath.Join(dataDir, newID+".db")
			inst.Store.Path = newPath
			res.StoreMoves = append(res.StoreMoves, StoreMove{From: oldPath, To: newPath})
		}
		inst.ID = newID
		if err := SaveInstanceFile(paths.InstanceFile(newID), &inst); err != nil {
			return res, err
		}
		if inst.Identity.UIN > 0 {
			res.Accounts = append(res.Accounts, Account{
				UIN:        inst.Identity.UIN,
				InstanceID: newID,
				ProfileDir: inst.Source.ProfileDir,
				AutoInject: inst.Source.AutoInject,
				Nickname:   inst.Identity.Nickname,
			})
		}
	}

	// Register rows first, then strip the array last, so a failure leaves the
	// index and instance files consistent with the still-present legacy array.
	if len(res.Accounts) > 0 {
		reg, rerr := LoadRegistry(paths.Registry)
		if rerr != nil {
			return res, rerr
		}
		for _, a := range res.Accounts {
			if !reg.Update(a) {
				if aerr := reg.Add(a); aerr != nil {
					return res, aerr
				}
			}
		}
		if serr := SaveRegistry(paths.Registry, reg); serr != nil {
			return res, serr
		}
	}

	delete(top, "instances")
	rewritten, err := json.MarshalIndent(top, "", "  ")
	if err != nil {
		return res, fmt.Errorf("config: marshal %s: %w", paths.Obrt, err)
	}
	rewritten = append(rewritten, '\n')
	if err := WriteFileAtomic(paths.Obrt, rewritten, 0o600); err != nil {
		return res, err
	}
	res.Migrated = true
	return res, nil
}

// UpsertAccount registers a discovered account: an unknown uin creates a fresh
// registry row plus an instance.json with autoInject disabled, while a known uin
// only refreshes nickname and profileDir. It returns the account and whether it
// was newly created.
// probeInstancePorts reads an instance.json leniently: a file may fail full
// validation while still declaring its OneBot ports, and a declared port is
// taken regardless. Returns ok=false when the file cannot be read or parsed.
func probeInstancePorts(path string) (http, ws int, ok bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, 0, false
	}
	var probe struct {
		OneBot struct {
			HTTP struct{ Port int } `json:"http"`
			WS   struct{ Port int } `json:"ws"`
		} `json:"onebot"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return 0, 0, false
	}
	return probe.OneBot.HTTP.Port, probe.OneBot.WS.Port, true
}

// allocPorts picks an unused OneBot http/ws port pair for a new instance. A
// port counts as taken when a registry row's instance file declares it, or
// when any instance.json exists on disk under paths.InstancesDir: an orphan
// file (no registry row, or a row whose InstanceID no longer matches the file
// on disk) still holds its ports. The first free pair from 3000/3001 upward
// in steps of 2 wins; paths are used verbatim so relative and absolute layouts
// behave identically for both reading and writing. Returns 0, 0 when no pair
// is left, in which case the caller must not fall back to 3000/3001.
func allocPorts(paths Paths, reg *Registry) (int, int) {
	used := map[int]bool{}
	mark := func(http, ws int, ok bool) {
		if !ok {
			return
		}
		if http > 0 {
			used[http] = true
		}
		if ws > 0 {
			used[ws] = true
		}
	}
	for _, acc := range reg.Accounts {
		mark(probeInstancePorts(paths.InstanceFile(acc.InstanceID)))
	}
	if entries, err := os.ReadDir(paths.InstancesDir); err == nil {
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			mark(probeInstancePorts(filepath.Join(paths.InstanceDir(e.Name()), InstanceFileName)))
		}
	}
	for base := 3000; base <= 65530; base += 2 {
		if !used[base] && !used[base+1] {
			return base, base + 1
		}
	}
	return 0, 0
}

func UpsertAccount(paths Paths, uin int64, nickname, profileDir string) (Account, bool, error) {
	if uin <= 0 {
		return Account{}, false, fmt.Errorf("config: register uin must be positive")
	}
	instanceWriteMu.Lock()
	defer instanceWriteMu.Unlock()

	reg, err := LoadRegistry(paths.Registry)
	if err != nil {
		return Account{}, false, err
	}
	if acc, ok := reg.FindByUIN(uin); ok {
		// A known uin is refreshed, never duplicated: only nickname and profileDir
		// change; autoInject and every other binding stay as the operator left them.
		acc.ProfileDir = profileDir
		if nickname != "" {
			acc.Nickname = nickname
		}
		reg.Update(acc)
		if err := SaveRegistry(paths.Registry, reg); err != nil {
			return Account{}, false, err
		}
		if inst, lerr := LoadInstanceFile(paths.InstanceFile(acc.InstanceID)); lerr == nil {
			inst.Source.ProfileDir = profileDir
			if nickname != "" {
				inst.Identity.Nickname = nickname
			}
			if serr := SaveInstanceFile(paths.InstanceFile(acc.InstanceID), inst); serr != nil {
				return Account{}, false, serr
			}
		}
		return acc, false, nil
	}

	id := InstanceIDFor(uin)
	inst := defaultInstance()
	inst.ID = id
	inst.Identity = IdentityConfig{UIN: uin, Nickname: nickname}
	inst.Source.ProfileDir = profileDir
	inst.Source.AutoInject = false
	// A fresh account gets the first free port pair and must never keep the
	// default 3000/3001 when another instance already owns it; no free pair
	// means the config directory is exhausted and we refuse to collide.
	hp, wp := allocPorts(paths, reg)
	if hp <= 0 {
		return Account{}, false, fmt.Errorf("config: no free OneBot port pair for uin %d", uin)
	}
	inst.OneBot.HTTP.Port = hp
	inst.OneBot.WS.Port = wp
	normalizeInstance(&inst, 0)
	if err := SaveInstanceFile(paths.InstanceFile(id), &inst); err != nil {
		return Account{}, false, err
	}
	acc := Account{UIN: uin, InstanceID: id, ProfileDir: profileDir, AutoInject: false, Nickname: nickname}
	if err := reg.Add(acc); err != nil {
		return Account{}, false, err
	}
	if err := SaveRegistry(paths.Registry, reg); err != nil {
		return Account{}, false, err
	}
	return acc, true, nil
}
