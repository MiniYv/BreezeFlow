package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"obrt/internal/model"
)

func TestEnsureGeneratesAllMissingFiles(t *testing.T) {
	root := t.TempDir()
	paths := For(root)
	res, err := Ensure(paths)
	if err != nil {
		t.Fatalf("ensure: %v", err)
	}
	if !res.CreatedObrt || res.MigratedObrt || !res.CreatedPermissions || !res.CreatedCache {
		t.Fatalf("ensure result = %+v", res)
	}
	for _, file := range []string{paths.Obrt, paths.Permissions, paths.Cache} {
		if _, err := os.Stat(file); err != nil {
			t.Fatalf("missing generated file %s: %v", file, err)
		}
	}
	c, err := Load(paths.Obrt)
	if err != nil {
		t.Fatalf("load generated obrt: %v", err)
	}
	if c.WebUI.MCPPermissionGroupID != model.MCPDefaultGroupID {
		t.Fatalf("generated mcp group = %q", c.WebUI.MCPPermissionGroupID)
	}
	if !c.Instances[0].InstanceConcurrency.Enabled || c.Instances[0].InstanceConcurrency.Max != model.DefaultInstanceConcurrency {
		t.Fatalf("generated instance concurrency = %+v", c.Instances[0].InstanceConcurrency)
	}
	perms, err := LoadPermissions(paths.Permissions)
	if err != nil {
		t.Fatalf("load generated permissions: %v", err)
	}
	if perms.DefaultGroup() == nil || len(perms.DefaultGroup().Actions) != len(KnownActions()) {
		t.Fatalf("generated permissions incomplete: %+v", perms)
	}
	cache, err := LoadCache(paths.Cache)
	if err != nil {
		t.Fatalf("load generated cache: %v", err)
	}
	if cache.DebounceMs != DefaultCacheDebounceMs {
		t.Fatalf("generated cache = %+v", cache)
	}

	if runtime.GOOS != "windows" {
		dirInfo, err := os.Stat(paths.Dir)
		if err != nil {
			t.Fatal(err)
		}
		if dirInfo.Mode().Perm() != 0o700 {
			t.Fatalf("config dir mode = %o", dirInfo.Mode().Perm())
		}
		for _, file := range []string{paths.Obrt, paths.Permissions, paths.Cache} {
			info, err := os.Stat(file)
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode().Perm() != 0o600 {
				t.Fatalf("%s mode = %o", file, info.Mode().Perm())
			}
		}
	}

	again, err := Ensure(paths)
	if err != nil {
		t.Fatalf("second ensure: %v", err)
	}
	if again.CreatedObrt || again.MigratedObrt || again.CreatedPermissions || again.CreatedCache {
		t.Fatalf("second ensure overwrote files: %+v", again)
	}
}

const legacyRuntimeObrt = `{
  "version": "9.9.9",
  "dataDir": "data",
  "webui": {"enabled": true, "host": "127.0.0.1", "port": 9420, "mcpToken": "legacy-token"},
  "log": {"level": "info", "ringSize": 2000},
  "instances": [{
    "id": "qq",
    "enabled": true,
    "source": {"kind": "tcp", "addr": "127.0.0.1:6700", "maxFrameBytes": 1048576},
    "onebot": {"servers": [{"id": "s1", "kind": "http", "enabled": true, "accessToken": "server-token"}]}
  }]
}`

func TestEnsureMigratesLegacyRootConfig(t *testing.T) {
	root := t.TempDir()
	legacy := filepath.Join(root, ObrtFileName)
	if err := os.WriteFile(legacy, []byte(legacyRuntimeObrt), 0o600); err != nil {
		t.Fatal(err)
	}
	paths := For(root)
	res, err := Ensure(paths)
	if err != nil {
		t.Fatalf("ensure: %v", err)
	}
	if !res.MigratedObrt || res.CreatedObrt || !res.CreatedPermissions || !res.CreatedCache {
		t.Fatalf("ensure result = %+v", res)
	}
	if _, err := os.Stat(legacy); err != nil {
		t.Fatalf("legacy config was removed: %v", err)
	}
	raw, err := os.ReadFile(paths.Obrt)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != legacyRuntimeObrt {
		t.Fatal("migrated config content changed")
	}
	c, err := Load(paths.Obrt)
	if err != nil {
		t.Fatalf("load migrated config: %v", err)
	}
	if c.Version != "9.9.9" || c.WebUI.MCPToken != "legacy-token" {
		t.Fatalf("migrated config lost values: %+v", c)
	}
	srv := c.Instances[0].OneBot.Servers[0]
	if srv.Token != "server-token" || srv.PermissionGroupID != model.DefaultGroupID {
		t.Fatalf("migrated server = %+v", srv)
	}

	marker := []byte(`{"version":"custom-after-migration"}`)
	if err := os.WriteFile(paths.Obrt, marker, 0o600); err != nil {
		t.Fatal(err)
	}
	again, err := Ensure(paths)
	if err != nil {
		t.Fatalf("second ensure: %v", err)
	}
	if again.MigratedObrt || again.CreatedObrt {
		t.Fatalf("second ensure migrated again: %+v", again)
	}
	after, err := os.ReadFile(paths.Obrt)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(marker) {
		t.Fatal("ensure overwrote an existing config/obrt.json")
	}
}

func TestEnsurePrefersExistingConfigOverLegacy(t *testing.T) {
	root := t.TempDir()
	paths := For(root)
	if err := EnsureDir(paths.Dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths.Obrt, []byte(`{"version":"new"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ObrtFileName), []byte(`{"version":"old"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := Ensure(paths)
	if err != nil {
		t.Fatalf("ensure: %v", err)
	}
	if res.MigratedObrt || res.CreatedObrt {
		t.Fatalf("ensure result = %+v", res)
	}
	raw, err := os.ReadFile(paths.Obrt)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `{"version":"new"}` {
		t.Fatalf("existing config replaced: %s", raw)
	}
	if !res.CreatedPermissions || !res.CreatedCache {
		t.Fatalf("missing side files not generated: %+v", res)
	}
}

func TestEnsureRejectsInvalidLegacy(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ObrtFileName), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	paths := For(root)
	if _, err := Ensure(paths); err == nil {
		t.Fatal("invalid legacy config accepted")
	}
	if _, err := os.Stat(paths.Obrt); !os.IsNotExist(err) {
		t.Fatal("config/obrt.json must not be written from invalid legacy JSON")
	}
	if _, err := os.Stat(paths.Permissions); !os.IsNotExist(err) {
		t.Fatal("permissions.json must not be generated after a failed migration")
	}
}

func TestPackagingScriptsDoNotGenerateConfigJSON(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	sh, err := os.ReadFile(filepath.Join(root, "scripts", "package.sh"))
	if err != nil {
		t.Fatalf("read package.sh: %v", err)
	}
	ps, err := os.ReadFile(filepath.Join(root, "scripts", "package.ps1"))
	if err != nil {
		t.Fatalf("read package.ps1: %v", err)
	}
	for _, marker := range []string{
		`cat > "$OUT/obrt.json"`,
		`obrt.json template written`,
		`__INJECT_SO__`,
	} {
		if strings.Contains(string(sh), marker) {
			t.Fatalf("package.sh still generates config template marker %q", marker)
		}
	}
	for _, marker := range []string{
		`WriteAllText((Join-Path $out "obrt.json")`,
		`obrt.json template written`,
		`$cfg = @'`,
	} {
		if strings.Contains(string(ps), marker) {
			t.Fatalf("package.ps1 still generates config template marker %q", marker)
		}
	}
}
