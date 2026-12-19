#ifdef _WIN32
#include <stdint.h>
#include <stddef.h>

#define WINAPI __stdcall
#define DLLIMP __declspec(dllimport)
typedef unsigned short WCHAR;
typedef unsigned short WORD;
typedef unsigned long DWORD;
typedef int BOOL;
typedef void *HANDLE;
typedef struct { DWORD cb; WCHAR *r1; WCHAR *desk; WCHAR *title; DWORD x, y, xs, ys, xcc, ycc, fa, fl; WORD sw, cb2; uint8_t *r2; HANDLE hi, ho, he; } STARTUPINFOW;
typedef struct { HANDLE hProcess; HANDLE hThread; DWORD dwProcessId; DWORD dwThreadId; } PROCESS_INFORMATION;
typedef struct { DWORD dwSize; DWORD th32ModuleID; DWORD th32ProcessID; DWORD Glbl; DWORD Proc; uint8_t *modBaseAddr; DWORD modBaseSize; HANDLE hModule; WCHAR szModule[256]; WCHAR szExePath[260]; } MODULEENTRY32W;

extern int  bf_fs_ensure_dir(const char *dir_utf8);
extern int  bf_fs_write_handoff_excl(const char *path_utf8, const void *data, size_t len);
extern int  bf_win_utf8_to_wide(const char *s, WCHAR *out, int cap);
extern void bf_memzero(void *p, size_t n);

DLLIMP HANDLE WINAPI GetStdHandle(DWORD);
DLLIMP WCHAR *WINAPI GetCommandLineW(void);
DLLIMP int WINAPI WideCharToMultiByte(DWORD, DWORD, const WCHAR *, int, char *, int, const char *, BOOL *);
DLLIMP DWORD WINAPI GetFullPathNameW(const WCHAR *, DWORD, WCHAR *, WCHAR **);
DLLIMP HANDLE WINAPI OpenProcess(DWORD, BOOL, DWORD);
DLLIMP BOOL WINAPI CreateProcessW(const WCHAR *, WCHAR *, void *, void *, BOOL, DWORD, void *, const WCHAR *, STARTUPINFOW *, PROCESS_INFORMATION *);
DLLIMP DWORD WINAPI ResumeThread(HANDLE);
DLLIMP BOOL WINAPI TerminateProcess(HANDLE, DWORD);
DLLIMP void *WINAPI VirtualAllocEx(HANDLE, void *, size_t, DWORD, DWORD);
DLLIMP BOOL WINAPI VirtualFreeEx(HANDLE, void *, size_t, DWORD);
DLLIMP BOOL WINAPI WriteProcessMemory(HANDLE, void *, const void *, size_t, size_t *);
DLLIMP HANDLE WINAPI GetModuleHandleW(const WCHAR *);
DLLIMP void *WINAPI GetProcAddress(HANDLE, const char *);
DLLIMP HANDLE WINAPI CreateRemoteThread(HANDLE, void *, size_t, void *, void *, DWORD, DWORD *);
DLLIMP DWORD WINAPI WaitForSingleObject(HANDLE, DWORD);
DLLIMP HANDLE WINAPI CreateToolhelp32Snapshot(DWORD, DWORD);
DLLIMP BOOL WINAPI Module32FirstW(HANDLE, MODULEENTRY32W *);
DLLIMP BOOL WINAPI Module32NextW(HANDLE, MODULEENTRY32W *);
DLLIMP BOOL WINAPI IsWow64Process2(HANDLE, WORD *, WORD *);
DLLIMP BOOL WINAPI ReadFile(HANDLE, void *, DWORD, DWORD *, void *);
DLLIMP BOOL WINAPI WriteFile(HANDLE, const void *, DWORD, DWORD *, void *);
DLLIMP BOOL WINAPI DeleteFileW(const WCHAR *);
DLLIMP BOOL WINAPI CloseHandle(HANDLE);
DLLIMP void WINAPI ExitProcess(DWORD);

#if defined(_M_ARM64) || defined(__aarch64__)
#define EXPECTED_MACHINE 0xAA64u
#else
#define EXPECTED_MACHINE 0x8664u
#endif

static uint8_t g_stdin_buf[65536];
static uint8_t g_rewritten_buf[65536];
static char g_cmd_utf8[8192];
static char g_child_cmd_utf8[8192];
static WCHAR g_wlib[512], g_wlib_full[512], g_wexe[512], g_whf[512], g_wchild_cmd[8192];
static MODULEENTRY32W g_me;

static size_t slen(const char *s) { size_t n = 0; while (s[n]) ++n; return n; }
static int seq(const char *a, const char *b) { while (*a && *a == *b) { ++a; ++b; } return *a == *b; }
static WCHAR towlo(WCHAR c) { return (c >= L'A' && c <= L'Z') ? (WCHAR)(c + 32) : (c == L'/' ? L'\\' : c); }
static int weqi(const WCHAR *a, const WCHAR *b) { while (*a && towlo(*a) == towlo(*b)) { ++a; ++b; } return *a == *b; }
static void write_out(const char *s) { DWORD w = 0; WriteFile(GetStdHandle((DWORD)-11), s, (DWORD)slen(s), &w, NULL); }

static void fmt_hex64(uint64_t v, char out[17]) {
    static const char hx[] = "0123456789abcdef";
    for (int i = 15; i >= 0; --i) { out[i] = hx[v & 0xFu]; v >>= 4; }
    out[16] = '\0';
}

static int is_jws(uint8_t c) { return c == ' ' || c == '\t' || c == '\r' || c == '\n'; }
static int meq_lit(const uint8_t *p, const char *lit, size_t n) {
    for (size_t i = 0; i < n; ++i) if (p[i] != (uint8_t)lit[i]) return 0;
    return 1;
}

static int rewrite_spawn_handoff(const uint8_t *in, size_t in_len, DWORD real_pid, uint8_t *out, size_t out_cap, size_t *out_len) {
    char t[16], pid_s[16]; int tk = 0, pid_l = 0; DWORD tp = real_pid;
    if (real_pid == 0u) return -1;
    do { t[tk++] = (char)('0' + tp % 10u); tp /= 10u; } while (tp);
    while (tk--) pid_s[pid_l++] = t[tk];
    size_t i = 0, w = 0; int pid_hits = 0, ph_hits = 0;
    while (i < in_len) {
        if (i + 5u <= in_len && meq_lit(in + i, "\"pid\"", 5u)) {
            size_t j = i + 5u;
            while (j < in_len && is_jws(in[j])) ++j;
            if (j < in_len && in[j] == ':') {
                ++j;
                while (j < in_len && is_jws(in[j])) ++j;
                if (j < in_len && in[j] == '0' &&
                    (j + 1u == in_len || in[j + 1u] == ',' || in[j + 1u] == '}' || is_jws(in[j + 1u]))) {
                    size_t pref = j - i;
                    if (w + pref + (size_t)pid_l > out_cap) return -1;
                    for (size_t k = 0; k < pref; ++k) out[w++] = in[i + k];
                    for (int k = 0; k < pid_l; ++k) out[w++] = (uint8_t)pid_s[k];
                    ++pid_hits; i = j + 1u; continue;
                }
            }
        }
        if (i + 7u <= in_len && meq_lit(in + i, "__PID__", 7u)) {
            if (w + (size_t)pid_l > out_cap) return -1;
            for (int k = 0; k < pid_l; ++k) out[w++] = (uint8_t)pid_s[k];
            ++ph_hits; i += 7u; continue;
        }
        if (w + 1u > out_cap) return -1;
        out[w++] = in[i++];
    }
    if (pid_hits != 1 || ph_hits < 3) return -1;
    *out_len = w;
    return 0;
}

static size_t read_all_stdin(void) {
    HANDLE hi = GetStdHandle((DWORD)-10); size_t total = 0; DWORD nr = 0;
    while (total < sizeof(g_stdin_buf) - 1 && ReadFile(hi, g_stdin_buf + total, (DWORD)(sizeof(g_stdin_buf) - 1 - total), &nr, NULL) && nr > 0) {
        total += nr;
    }
    CloseHandle(hi);
    return total;
}

static int find_module_base(DWORD pid, const WCHAR *want_full, uint64_t *out_base) {
    HANDLE snap = CreateToolhelp32Snapshot(0x00000008u, pid);
    if (snap == (HANDLE)(intptr_t)-1) return -1;
    g_me.dwSize = (DWORD)sizeof(g_me);
    WCHAR cur_full[512]; int ok = -1;
    if (Module32FirstW(snap, &g_me)) {
        do {
            DWORD n = GetFullPathNameW(g_me.szExePath, 512, cur_full, NULL);
            if (n > 0 && n < 512 && weqi(cur_full, want_full)) { *out_base = (uint64_t)(uintptr_t)g_me.modBaseAddr; ok = 0; break; }
        } while (Module32NextW(snap, &g_me));
    }
    CloseHandle(snap);
    return ok;
}

static int check_arch(HANDLE hp) {
    WORD pm = 0, nm = 0;
    if (!IsWow64Process2(hp, &pm, &nm)) return -1;
    WORD eff = (pm == 0) ? nm : pm;
    return (eff == EXPECTED_MACHINE) ? 0 : -1;
}

static int append_quoted_arg(char *out, size_t cap, size_t *io, const char *arg, int need_space) {
    if (need_space) {
        if (*io + 1u >= cap) return -1;
        out[(*io)++] = ' ';
    }
    if (*io + 1u >= cap) return -1;
    out[(*io)++] = '"';
    for (const char *p = arg; *p; ++p) {
        size_t bs = 0;
        while (*p == '\\') { ++bs; ++p; }
        if (*p == '\0') {
            for (size_t k = 0; k < bs * 2u; ++k) { if (*io + 1u >= cap) return -1; out[(*io)++] = '\\'; }
            break;
        } else if (*p == '"') {
            for (size_t k = 0; k < bs * 2u + 1u; ++k) { if (*io + 1u >= cap) return -1; out[(*io)++] = '\\'; }
            if (*io + 1u >= cap) return -1;
            out[(*io)++] = '"';
        } else {
            for (size_t k = 0; k < bs; ++k) { if (*io + 1u >= cap) return -1; out[(*io)++] = '\\'; }
            if (*io + 1u >= cap) return -1;
            out[(*io)++] = *p;
        }
    }
    if (*io + 2u >= cap) return -1;
    out[(*io)++] = '"';
    out[*io] = '\0';
    return 0;
}

static int parse_cli(char **mode, DWORD *pid, char **exe, char **lib, char **rdir, char **nonce,
                     int *hidden, char **child_argv, int max_child, int *out_cargc) {
    const WCHAR *wc = GetCommandLineW();
    int n = WideCharToMultiByte(65001u, 0, wc, -1, g_cmd_utf8, (int)sizeof(g_cmd_utf8), NULL, NULL);
    if (n <= 0) return -1;
    char *argv[64]; int argc = 0; char *r = g_cmd_utf8; char *w = g_cmd_utf8;
    *hidden = 0; *out_cargc = 0;
    while (*r && argc < 64) {
        while (*r == ' ' || *r == '\t') ++r;
        if (!*r) break;
        argv[argc++] = w;
        int in_q = 0;
        while (*r) {
            if (*r == '\\') {
                size_t bs = 0;
                while (*r == '\\') { ++bs; ++r; }
                if (*r == '"') {
                    for (size_t k = 0; k < bs / 2u; ++k) *w++ = '\\';
                    if (bs & 1u) { *w++ = '"'; ++r; }
                    else { in_q = !in_q; ++r; }
                } else {
                    for (size_t k = 0; k < bs; ++k) *w++ = '\\';
                }
            } else if (*r == '"') {
                if (in_q && r[1] == '"') { *w++ = '"'; r += 2; }
                else { in_q = !in_q; ++r; }
            } else if (!in_q && (*r == ' ' || *r == '\t')) {
                ++r;
                break;
            } else {
                *w++ = *r++;
            }
        }
        *w++ = '\0';
    }
    for (int i = 1; i < argc; ++i) {
        if (seq(argv[i], "--")) {
            for (int j = i + 1; j < argc && *out_cargc < max_child; ++j) child_argv[(*out_cargc)++] = argv[j];
            break;
        }
        if (seq(argv[i], "--stdin-handoff")) continue;
        if (seq(argv[i], "--hidden")) { *hidden = 1; continue; }
        if (i + 1 >= argc) break;
        if (seq(argv[i], "--mode")) *mode = argv[++i];
        else if (seq(argv[i], "--exe")) *exe = argv[++i];
        else if (seq(argv[i], "--lib")) *lib = argv[++i];
        else if (seq(argv[i], "--runtime-dir")) *rdir = argv[++i];
        else if (seq(argv[i], "--nonce")) *nonce = argv[++i];
        else if (seq(argv[i], "--pid")) { DWORD v = 0; for (char *q = argv[++i]; *q >= '0' && *q <= '9'; ++q) v = v * 10u + (DWORD)(*q - '0'); *pid = v; }
    }
    return (*mode && *lib && *rdir && *nonce) ? 0 : -1;
}

void WINAPI bf_inject_entry(void) {
    char *mode = NULL, *exe = NULL, *lib = NULL, *rdir = NULL, *nonce = NULL; DWORD pid = 0; int rc = 1;
    int hidden = 0, cargc = 0; char *cargv[24];
    size_t hlen = read_all_stdin();
    if (parse_cli(&mode, &pid, &exe, &lib, &rdir, &nonce, &hidden, cargv, 24, &cargc) != 0 || hlen == 0 ||
        bf_win_utf8_to_wide(lib, g_wlib, 512) != 0 || GetFullPathNameW(g_wlib, 512, g_wlib_full, NULL) == 0 ||
        bf_fs_ensure_dir(rdir) != 0) {
        write_out("{\"ok\":false,\"err\":\"bad_args\"}\n"); goto cleanup;
    }
    HANDLE hp = NULL, ht_main = NULL; int is_spawn = seq(mode, "spawn");
    if (is_spawn) {
        if (!exe || bf_win_utf8_to_wide(exe, g_wexe, 512) != 0) { write_out("{\"ok\":false,\"err\":\"missing_exe\"}\n"); goto cleanup; }
        WCHAR *child_cmd = NULL;
        if (cargc > 0) {
            size_t io = 0; g_child_cmd_utf8[0] = '\0';
            if (append_quoted_arg(g_child_cmd_utf8, sizeof(g_child_cmd_utf8), &io, exe, 0) != 0) {
                write_out("{\"ok\":false,\"err\":\"cmdline_too_long\"}\n"); goto cleanup;
            }
            for (int i = 0; i < cargc; ++i) {
                if (append_quoted_arg(g_child_cmd_utf8, sizeof(g_child_cmd_utf8), &io, cargv[i], 1) != 0) {
                    write_out("{\"ok\":false,\"err\":\"cmdline_too_long\"}\n"); goto cleanup;
                }
            }
            if (bf_win_utf8_to_wide(g_child_cmd_utf8, g_wchild_cmd, 8192) != 0) {
                write_out("{\"ok\":false,\"err\":\"cmdline_encode\"}\n"); goto cleanup;
            }
            child_cmd = g_wchild_cmd;
        }
        STARTUPINFOW si; PROCESS_INFORMATION pi;
        bf_memzero(&si, sizeof(si)); bf_memzero(&pi, sizeof(pi)); si.cb = (DWORD)sizeof(si);
        if (hidden) { si.fl = 1u; si.sw = 0u; }
        if (!CreateProcessW(g_wexe, child_cmd, NULL, NULL, 0, 0x00000004u, NULL, NULL, &si, &pi)) { write_out("{\"ok\":false,\"err\":\"spawn_failed\"}\n"); goto cleanup; }
        hp = pi.hProcess; ht_main = pi.hThread; pid = pi.dwProcessId;
    } else {
        HANDLE hq = OpenProcess(0x1000u, 0, pid);
        if (!hq || check_arch(hq) != 0) { if (hq) CloseHandle(hq); write_out("{\"ok\":false,\"err\":\"arch_or_access\"}\n"); goto cleanup; }
        CloseHandle(hq);
        hp = OpenProcess(0x043Au, 0, pid);
        if (!hp) { write_out("{\"ok\":false,\"err\":\"open_process_failed\"}\n"); goto cleanup; }
    }
    if (is_spawn && check_arch(hp) != 0) { TerminateProcess(hp, 1); CloseHandle(ht_main); CloseHandle(hp); write_out("{\"ok\":false,\"err\":\"arch_mismatch\"}\n"); goto cleanup; }
    char hf_path[512]; size_t rl = slen(rdir), nl = slen(nonce);
    if (rl + nl + 32 >= sizeof(hf_path)) { if (is_spawn) TerminateProcess(hp, 1); write_out("{\"ok\":false,\"err\":\"handoff_path_too_long\"}\n"); goto cleanup_h; }
    for (size_t i = 0; i < rl; ++i) hf_path[i] = rdir[i];
    const char *mid = "\\handoff-"; size_t pos = rl; for (size_t i = 0; i < 9; ++i) hf_path[pos++] = mid[i];
    char pbuf[16]; int pk = 0; DWORD tp = pid; do { pbuf[pk++] = (char)('0' + tp % 10u); tp /= 10u; } while (tp);
    while (pk--) hf_path[pos++] = pbuf[pk];
    hf_path[pos++] = '-'; for (size_t i = 0; i < nl; ++i) hf_path[pos++] = nonce[i];
    const char *ext = ".json"; for (size_t i = 0; i <= 5; ++i) hf_path[pos++] = ext[i];
    const uint8_t *wbuf = g_stdin_buf; size_t wlen = hlen;
    if (is_spawn) {
        size_t rw_len = 0;
        if (rewrite_spawn_handoff(g_stdin_buf, hlen, pid, g_rewritten_buf, sizeof(g_rewritten_buf) - 1u, &rw_len) != 0) {
            TerminateProcess(hp, 1); write_out("{\"ok\":false,\"err\":\"handoff_rewrite\"}\n"); goto cleanup_h;
        }
        wbuf = g_rewritten_buf; wlen = rw_len;
    }
    if (bf_fs_write_handoff_excl(hf_path, wbuf, wlen) != 0) { if (is_spawn) TerminateProcess(hp, 1); write_out("{\"ok\":false,\"err\":\"handoff_write\"}\n"); goto cleanup_h; }
    size_t wbytes = 0; while (g_wlib_full[wbytes]) ++wbytes; wbytes = (wbytes + 1) * sizeof(WCHAR);
    void *rem = VirtualAllocEx(hp, NULL, wbytes, 0x3000u, 0x04u);
    void *fn = GetProcAddress(GetModuleHandleW(L"kernel32.dll"), "LoadLibraryW");
    size_t nw = 0;
    if (!rem || !fn || !WriteProcessMemory(hp, rem, g_wlib_full, wbytes, &nw) || nw != wbytes) {
        if (rem) VirtualFreeEx(hp, rem, 0, 0x8000u);
        if (bf_win_utf8_to_wide(hf_path, g_whf, 512) == 0) DeleteFileW(g_whf);
        if (is_spawn) TerminateProcess(hp, 1);
        write_out("{\"ok\":false,\"err\":\"remote_write\"}\n"); goto cleanup_h;
    }
    HANDLE rt = CreateRemoteThread(hp, NULL, 0, fn, rem, 0, NULL);
    if (!rt) { VirtualFreeEx(hp, rem, 0, 0x8000u); if (bf_win_utf8_to_wide(hf_path, g_whf, 512) == 0) DeleteFileW(g_whf); if (is_spawn) TerminateProcess(hp, 1); write_out("{\"ok\":false,\"err\":\"remote_thread\"}\n"); goto cleanup_h; }
    DWORD wr = WaitForSingleObject(rt, 15000u);
    CloseHandle(rt);
    /* Only release remote path page on WAIT_OBJECT_0; avoid UAF on WAIT_TIMEOUT. */
    if (wr == 0u) VirtualFreeEx(hp, rem, 0, 0x8000u);
    else {
        if (is_spawn) TerminateProcess(hp, 1);
        if (bf_win_utf8_to_wide(hf_path, g_whf, 512) == 0) DeleteFileW(g_whf);
        write_out("{\"ok\":false,\"err\":\"inject_timeout\"}\n");
        goto cleanup_h;
    }
    uint64_t mod_base = 0;
    if (find_module_base(pid, g_wlib_full, &mod_base) != 0) {
        if (bf_win_utf8_to_wide(hf_path, g_whf, 512) == 0) DeleteFileW(g_whf);
        if (is_spawn) TerminateProcess(hp, 1);
        write_out("{\"ok\":false,\"err\":\"module_not_mapped\"}\n"); goto cleanup_h;
    }
    if (is_spawn) ResumeThread(ht_main);
    char hx[17], pids[16]; fmt_hex64(mod_base, hx);
    int pi2 = 0; DWORD tp2 = pid; do { pbuf[pi2++] = (char)('0' + tp2 % 10u); tp2 /= 10u; } while (tp2);
    int pj = 0; while (pi2--) pids[pj++] = pbuf[pi2]; pids[pj] = '\0';
    write_out("{\"ok\":true,\"pid\":"); write_out(pids); write_out(",\"base_hex\":\""); write_out(hx); write_out("\"}\n");
    rc = 0;
cleanup_h:
    if (ht_main) CloseHandle(ht_main);
    if (hp) CloseHandle(hp);
cleanup:
    bf_memzero(g_stdin_buf, sizeof(g_stdin_buf));
    bf_memzero(g_rewritten_buf, sizeof(g_rewritten_buf));
    ExitProcess((DWORD)rc);
}
#endif
