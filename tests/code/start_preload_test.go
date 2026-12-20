package code

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// readOptional returns the file contents and true, or ("", false) when the
// file is not part of this checkout (native Linux sources are local-only).
func readOptional(t *testing.T, rel string) (string, bool) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(repoRoot(t), filepath.FromSlash(rel)))
	if os.IsNotExist(err) {
		return "", false
	}
	require.NoError(t, err)
	return string(b), true
}

func mustRead(t *testing.T, rel string) string {
	t.Helper()
	s, ok := readOptional(t, rel)
	require.True(t, ok, "missing required file %s", rel)
	return s
}

// stripCComments removes // and /* */ comments so assertions look at code only.
func stripCComments(src string) string {
	var b strings.Builder
	for i := 0; i < len(src); {
		if i+1 < len(src) && src[i] == '/' && src[i+1] == '/' {
			for i < len(src) && src[i] != '\n' {
				i++
			}
			continue
		}
		if i+1 < len(src) && src[i] == '/' && src[i+1] == '*' {
			i += 2
			for i+1 < len(src) && !(src[i] == '*' && src[i+1] == '/') {
				if src[i] == '\n' {
					b.WriteByte('\n')
				}
				i++
			}
			if i+1 < len(src) {
				i += 2
			}
			continue
		}
		b.WriteByte(src[i])
		i++
	}
	return b.String()
}

// cFuncBody returns the brace-balanced body of the first definition of name.
// A call site ends with ");" so requiring "{" right after the parameter list
// skips calls and matches only the definition.
func cFuncBody(t *testing.T, src, name string) string {
	t.Helper()
	src = stripCComments(src)
	re := regexp.MustCompile(`(?s)(?:^|[^\w])` + regexp.QuoteMeta(name) + `\s*\([^;{}]*\)\s*\{`)
	loc := re.FindStringIndex(src)
	require.NotNil(t, loc, "function %s not found", name)
	start := loc[1] - 1
	depth := 0
	for i := start; i < len(src); i++ {
		switch src[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return src[start : i+1]
			}
		}
	}
	t.Fatalf("unbalanced braces in %s", name)
	return ""
}

func requireOrder(t *testing.T, body string, parts ...string) {
	t.Helper()
	prev := -1
	for _, p := range parts {
		idx := strings.Index(body[prev+1:], p)
		require.GreaterOrEqual(t, idx, 0, "expected %q after offset %d", p, prev)
		prev += 1 + idx
	}
}

func TestStartShDefaultsToPreload(t *testing.T) {
	t.Parallel()
	s := mustRead(t, "start.sh")

	require.NotContains(t, s, "LD_AUDIT", "start.sh must not use LD_AUDIT")
	require.NotContains(t, s, "breeze-audit", "start.sh must not reference audit modules")
	require.Contains(t, s, `export LD_PRELOAD="$PROXY_SO"`)
	require.Contains(t, s, "unset LD_PRELOAD")
	require.Contains(t, s, "breeze-linux-$ARCH.so")
	require.Contains(t, s, "breeze_goq.so")
	require.Contains(t, s, "BF_GOQ_SO")

	// Chromium/QQ launch flags stay unchanged.
	require.Contains(t, s,
		`"$QQ_BIN" --no-sandbox --disable-gpu --in-process-gpu \`+"\n"+
			`    --disable-gpu-compositing --disable-dev-shm-usage \`+"\n"+
			`    --user-data-dir="$PROFILE/.config/QQ"`)

	// Existing login ticket is reused in place: same HOME, profile and DISPLAY.
	require.Contains(t, s, `PROFILE="${BF_PROFILE:-$ROOT/.runtime}"`)
	require.Contains(t, s, `export HOME="$PROFILE"`)
	require.Contains(t, s, `export DISPLAY=:99`)
	require.Contains(t, s, "Xvfb :99")

	if runtime.GOOS != "windows" {
		if bash, err := exec.LookPath("bash"); err == nil {
			out, err := exec.Command(bash, "-n", filepath.Join(repoRoot(t), "start.sh")).CombinedOutput()
			require.NoError(t, err, "bash -n start.sh: %s", out)
		}
	}
}

func TestStartShAttachIsHonestAndBounded(t *testing.T) {
	t.Parallel()
	s := mustRead(t, "start.sh")

	body := func(name string) string {
		start := strings.Index(s, name+"() {")
		require.GreaterOrEqual(t, start, 0, "shell function %s not found", name)
		end := strings.Index(s[start:], "\n}")
		require.GreaterOrEqual(t, end, 0, "unterminated shell function %s", name)
		return s[start : start+end]
	}

	inject := body("inject_bridge")
	require.Contains(t, inject, "timeout 90 gdb", "gdb attach must be time-bounded")
	require.Contains(t, inject, `breeze_attach`, "gdb must call the injection SO attach entry")
	require.Contains(t, inject, `"goq ready (booted=1)"`,
		"attach success must be proven by the worker ready marker")
	require.Contains(t, inject, "wait_log_after", "attach must wait for real evidence")
	require.Contains(t, inject, "kill -0", "attach must confirm the client survived")
	require.Contains(t, inject, "did not take effect",
		"a failed attach must be reported, never reported as success")
	requireOrder(t, inject, "timeout 90 gdb", "breeze_attach", "wait_log_after")

	// wait_* helpers and the report loop are bounded (no indefinite blocking).
	waitLog := body("wait_log_after")
	require.Contains(t, waitLog, `seq 1 "$secs"`)
	require.Contains(t, waitLog, "sleep 1")
	require.Contains(t, body("wait_render"), "seq 1 30")
	require.NotContains(t, s, "while true")
	require.Contains(t, s, "seq 1 40")

	// Without gdb the only path is preload; a running client is not injected.
	require.Contains(t, s, "command -v gdb")
	require.Contains(t, s, "a running client is never injected")
	require.Contains(t, s, "launch_preload || exit 1")
}

func TestStartShSupportsInjectMode(t *testing.T) {
	t.Parallel()
	s := mustRead(t, "start.sh")
	require.Contains(t, s, "read_inject_mode")
	// The mode is read from whichever config exists (config/obrt.json or the
	// legacy root obrt.json), so the resolved variable is READ_CONFIG.
	require.Contains(t, s, "INJECT_MODE=$(read_inject_mode \"$READ_CONFIG\")")
	for _, mode := range []string{"auto|external|preload|gdb", "injectMode=preload", "injectMode=gdb"} {
		require.Contains(t, s, mode)
	}
	require.Contains(t, s, "injectMode=gdb failed; not falling back to preload")
	require.Contains(t, s, "requires QQ already running and logged in")
	require.Contains(t, s, "unsupported injectMode on Linux")
}

func TestInjectionConstructorDoesNotDisturbLoader(t *testing.T) {
	t.Parallel()
	src := mustRead(t, "native/linux/breeze_linux.c")
	initBody := cFuncBody(t, src, "bf_init")
	for _, forbidden := range []string{
		"pthread_create", "dlsym(", "dlopen(", "signal(", "alarm(",
		"pthread_join", "pthread_mutex_lock", "sleep(", "usleep(",
		"dl_iterate_phdr",
	} {
		require.NotContains(t, initBody, forbidden,
			"constructor must not call %s during QQ's login-sensitive phase", forbidden)
	}
	require.Contains(t, initBody, "open_log()")
	require.Contains(t, initBody, "g_main = 1")
	require.Contains(t, initBody, `getenv("BF_SCAN_DELAY")`)
}

func TestInjectionSupportsPreloadAndGdbAttach(t *testing.T) {
	t.Parallel()
	src := mustRead(t, "native/linux/breeze_linux.c")
	code := stripCComments(src)

	// The same pure-C SO exposes the dlopen interpose and the gdb attach entry.
	require.Regexp(t, `(?s)__attribute__\(\(visibility\("default"\)\)\)\s*void\s*\*\s*dlopen\s*\(const char \*filename, int flags\)\s*\{`, code)
	require.Regexp(t, `(?s)__attribute__\(\(visibility\("default"\)\)\)\s*void\s+breeze_attach\s*\(void\)\s*\{`, code)

	dl := cFuncBody(t, src, "dlopen")
	require.Contains(t, dl, `dlsym(RTLD_NEXT, "dlopen")`)
	require.Contains(t, dl, `strstr(filename, "wrapper.node")`)
	require.Contains(t, dl, "pthread_create(&th, NULL, bf_worker, NULL)")
	requireOrder(t, dl, "real_dlopen(filename, flags)", "pthread_create(&th, NULL, bf_worker, NULL)")

	attach := cFuncBody(t, src, "breeze_attach")
	require.Contains(t, attach, "g_attach_mode = 1")
	require.Contains(t, attach, "pthread_create(&th, NULL, bf_worker, NULL)")

	// Worker ordering: patch -> resolve napi -> load goq SO -> boot -> bridge -> ready.
	w := cFuncBody(t, src, "bf_worker")
	requireOrder(t, w,
		"patch_object(lm, h)",
		"resolve_napi()",
		"resolve_goq()",
		"goq_boot_fn()",
		"goq_recv_bridge_fn(b)",
		"BF_STORE(&g_goq_booted, 1)")
	require.Contains(t, w, "dlinfo(h, RTLD_DI_LINKMAP, &lm)")

	// The goq core is a separate post-login dlopen, not statically embedded.
	resolve := cFuncBody(t, src, "resolve_goq")
	require.Contains(t, resolve, `getenv("BF_GOQ_SO")`)
	require.Contains(t, resolve, "breeze_goq.so")
	require.Contains(t, resolve, "dlopen(so, RTLD_NOW | RTLD_GLOBAL)")
	require.Contains(t, resolve, `dlsym(h, "goq_boot")`)
	require.Contains(t, resolve, `dlsym(h, "goq_recv_napi")`)
	require.Contains(t, resolve, `dlsym(h, "goq_recv_bridge")`)
	require.NotContains(t, code, "_rt0_amd64_linux_lib",
		"pure-C injection SO must not manually boot Go runtime")

	// Originals are looked up through the module handle, never a lazy slot.
	patch := cFuncBody(t, src, "patch_object")
	requireOrder(t, patch, "dlsym(handle, name)", "set_orig(name, orig)", "write_ptr_set(slot, detour_for(name))")

	// wrapper.node does not reference every detoured napi symbol through its
	// PLT, so resolve_napi must fall back to the global real symbol instead of
	// leaving create_function/define_class NULL (listener setup fails otherwise).
	napi := cFuncBody(t, src, "resolve_napi")
	require.Contains(t, napi, `dlsym(RTLD_DEFAULT, "napi_create_function")`)
	require.Contains(t, napi, `dlsym(RTLD_DEFAULT, "napi_define_class")`)

	// Detours must stay non-blocking on the JS thread.
	for _, d := range []string{
		"det_call_function", "det_create_function", "det_define_class",
		"det_create_string_utf8", "det_get_value_string_utf8", "det_set_named_property",
	} {
		b := cFuncBody(t, src, d)
		for _, blocked := range []string{
			"usleep(", "sleep(", "pthread_join", "pthread_mutex_lock", "waitpid(",
		} {
			require.NotContains(t, b, blocked, "%s must not block the JS thread", d)
		}
	}
}

func TestGoqCoreIsSharedLibrary(t *testing.T) {
	t.Parallel()
	if ps, ok := readOptional(t, "scripts/build-linux-goq.ps1"); ok {
		require.Contains(t, ps, "buildmode=c-shared")
		require.Contains(t, ps, "breeze_goq.so")
		require.NotContains(t, ps, "preprocess_goq.py")
	}
	if sh, ok := readOptional(t, "scripts/build-linux-goq.sh"); ok {
		require.Contains(t, sh, "buildmode=c-shared")
		require.Contains(t, sh, "breeze_goq.so")
		require.NotContains(t, sh, "objcopy")
	}
}

func TestAuditModuleRetired(t *testing.T) {
	t.Parallel()
	_, exists := readOptional(t, "native/linux/breeze_audit.c")
	require.False(t, exists, "breeze_audit.c must be removed with the LD_AUDIT path")

	if ps, ok := readOptional(t, "scripts/build-linux-goq.ps1"); ok {
		require.NotContains(t, ps, "breeze_audit")
		require.NotContains(t, ps, "breeze-audit")
	}
	if sh, ok := readOptional(t, "scripts/build-linux-goq.sh"); ok {
		require.NotContains(t, sh, "breeze_audit")
		require.NotContains(t, sh, "breeze-audit")
	}
}
