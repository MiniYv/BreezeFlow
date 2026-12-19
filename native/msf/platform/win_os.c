#include <stdint.h>
#include <stddef.h>
#include <stdbool.h>
#include "bf_msf_platform.h"

#ifdef _WIN32
#define WINAPI __stdcall
#define DLLIMP __declspec(dllimport)
typedef unsigned short WCHAR;
typedef unsigned long DWORD;
typedef unsigned long long ULONGLONG;
typedef int BOOL;
typedef void *HANDLE;
typedef struct { void *Base; void *AllocBase; DWORD AllocProt; DWORD Pad1; size_t RegionSize; DWORD State; DWORD Protect; DWORD Type; DWORD Pad2; } MBI64;
typedef struct { DWORD lo; DWORD hi; } FILETIME;
typedef struct { void *ptr; } SRWLOCK;
typedef struct { DWORD dwSize; DWORD cntUsage; DWORD th32ThreadID; DWORD th32OwnerProcessID; long tpBase; long tpDelta; DWORD dwFlags; } TE32;
typedef DWORD (WINAPI *WinThrProc)(void *);

extern int  bf_fs_read_delete_for_pid(const char *rdir, uint32_t pid, char *buf, size_t cap, size_t *out_len);
extern int  bf_fs_write_session_atomic(const char *path, const void *data, size_t len);
extern int  bf_fs_remove_file(const char *path);
extern void bf_msf_platform_self_unload(void);
extern int  bf_win_ipc_write(void *c, uint64_t conn_id, const uint8_t *data, size_t len);
extern void bf_win_ipc_close(void *c, uint64_t conn_id);
extern int  bf_win_find_wrapper_module(const unsigned short *wname, BfModuleTag tag, BfModuleRange *out);
extern int  bf_pe64_find_msvc_vtable(const BfModuleRange *mod, const char *td_name, uint32_t want_offset, uintptr_t *out_vt);
extern int  bf_pe64_find_func_start(const BfModuleRange *mod, BfModuleTag tag, uintptr_t va, uintptr_t *out_start);

DLLIMP HANDLE WINAPI GetCurrentProcess(void);
DLLIMP HANDLE WINAPI GetProcessHeap(void);
DLLIMP void *WINAPI HeapAlloc(HANDLE, DWORD, size_t);
DLLIMP BOOL WINAPI HeapFree(HANDLE, DWORD, void *);
DLLIMP void *WINAPI VirtualAlloc(void *, size_t, DWORD, DWORD);
DLLIMP BOOL WINAPI VirtualFree(void *, size_t, DWORD);
DLLIMP BOOL WINAPI VirtualProtect(void *, size_t, DWORD, DWORD *);
DLLIMP size_t WINAPI VirtualQuery(const void *, MBI64 *, size_t);
DLLIMP BOOL WINAPI FlushInstructionCache(HANDLE, const void *, size_t);
DLLIMP BOOL WINAPI ReadProcessMemory(HANDLE, const void *, void *, size_t, size_t *);
DLLIMP ULONGLONG WINAPI GetTickCount64(void);
DLLIMP void WINAPI GetSystemTimeAsFileTime(FILETIME *);
DLLIMP BOOL WINAPI GetProcessTimes(HANDLE, FILETIME *, FILETIME *, FILETIME *, FILETIME *);
DLLIMP long WINAPI BCryptGenRandom(void *, uint8_t *, DWORD, DWORD);
DLLIMP void WINAPI InitializeSRWLock(SRWLOCK *);
DLLIMP void WINAPI AcquireSRWLockExclusive(SRWLOCK *);
DLLIMP void WINAPI ReleaseSRWLockExclusive(SRWLOCK *);
DLLIMP HANDLE WINAPI CreateEventW(void *, BOOL, BOOL, const WCHAR *);
DLLIMP BOOL WINAPI SetEvent(HANDLE);
DLLIMP DWORD WINAPI WaitForSingleObject(HANDLE, DWORD);
DLLIMP BOOL WINAPI CloseHandle(HANDLE);
DLLIMP void WINAPI Sleep(DWORD);
DLLIMP DWORD WINAPI GetCurrentProcessId(void);
DLLIMP DWORD WINAPI GetCurrentThreadId(void);
DLLIMP HANDLE WINAPI CreateToolhelp32Snapshot(DWORD, DWORD);
DLLIMP BOOL WINAPI Thread32First(HANDLE, TE32 *);
DLLIMP BOOL WINAPI Thread32Next(HANDLE, TE32 *);
DLLIMP HANDLE WINAPI OpenThread(DWORD, BOOL, DWORD);
DLLIMP DWORD WINAPI SuspendThread(HANDLE);
DLLIMP DWORD WINAPI ResumeThread(HANDLE);
DLLIMP BOOL WINAPI GetThreadContext(HANDLE, void *);
DLLIMP HANDLE WINAPI CreateThread(void *, size_t, WinThrProc, void *, DWORD, DWORD *);

#define PAGE_NOACCESS 0x01u
#define PAGE_READWRITE 0x04u
#define PAGE_EXECUTE_READ 0x20u
#define PAGE_GUARD 0x100u
#define MEM_COMMIT_RESERVE 0x3000u
#define MEM_FREE 0x10000u
#define MEM_RELEASE 0x8000u
#define GRANULARITY 0x10000u

static void *win_alloc(void *c, size_t sz) { (void)c; return HeapAlloc(GetProcessHeap(), 8u, sz ? sz : 1u); }
static void win_free(void *c, void *p) { (void)c; if (p) HeapFree(GetProcessHeap(), 0, p); }
static int win_protect_rw(void *c, void *addr, size_t len, uint32_t *out_old) { (void)c; DWORD old = 0; BOOL ok = VirtualProtect(addr, len, PAGE_READWRITE, &old); if (ok && out_old) *out_old = (uint32_t)old; return ok ? 0 : -1; }
static int win_protect_rx(void *c, void *addr, size_t len, uint32_t old_prot) { (void)c; (void)old_prot; DWORD ig = 0; return VirtualProtect(addr, len, PAGE_EXECUTE_READ, &ig) ? 0 : -1; }
static void win_flush_icache(void *c, const void *addr, size_t len) { (void)c; FlushInstructionCache(GetCurrentProcess(), addr, len); }
static void win_free_exec(void *c, void *addr, size_t len) { (void)c; (void)len; if (addr) VirtualFree(addr, 0, MEM_RELEASE); }

static void *win_alloc_exec_rw(void *c, uintptr_t hint, size_t max_dist, size_t len) {
    (void)c;
    if (!hint || !max_dist) return VirtualAlloc(NULL, len, MEM_COMMIT_RESERVE, PAGE_READWRITE);
    uintptr_t lo = (hint > max_dist) ? (hint - max_dist) : GRANULARITY;
    uintptr_t hi = (UINTPTR_MAX - hint > max_dist) ? (hint + max_dist) : (UINTPTR_MAX - GRANULARITY);
    for (uintptr_t cur = lo; cur < hi; ) {
        MBI64 mbi;
        if (VirtualQuery((const void *)cur, &mbi, sizeof(mbi)) == 0) break;
        if (mbi.State == MEM_FREE) {
            uintptr_t aligned = ((uintptr_t)mbi.Base + GRANULARITY - 1u) & ~(uintptr_t)(GRANULARITY - 1u);
            uintptr_t end = (uintptr_t)mbi.Base + mbi.RegionSize;
            if (aligned >= lo && aligned + len <= end && aligned + len <= hi) {
                void *p = VirtualAlloc((void *)aligned, len, MEM_COMMIT_RESERVE, PAGE_READWRITE);
                if (p) return p;
            }
        }
        cur = (uintptr_t)mbi.Base + mbi.RegionSize;
    }
    return VirtualAlloc(NULL, len, MEM_COMMIT_RESERVE, PAGE_READWRITE);
}

static bool win_read_safe(void *c, uintptr_t addr, void *dst, size_t len) {
    (void)c;
    if (!addr || !dst || !len) return false;
    MBI64 mbi;
    if (VirtualQuery((const void *)addr, &mbi, sizeof(mbi)) == 0) return false;
    if (mbi.State != 0x1000u || (mbi.Protect & (PAGE_NOACCESS | PAGE_GUARD)) != 0) return false;
    size_t nr = 0;
    return ReadProcessMemory(GetCurrentProcess(), (const void *)addr, dst, len, &nr) && nr == len;
}

static uint64_t win_mono_ms(void *c) { (void)c; return (uint64_t)GetTickCount64(); }
static int64_t win_wall_sec(void *c) {
    (void)c;
    FILETIME ft; GetSystemTimeAsFileTime(&ft);
    uint64_t v = ((uint64_t)ft.hi << 32) | ft.lo;
    return (v >= 116444736000000000ULL) ? (int64_t)((v - 116444736000000000ULL) / 10000000ULL) : 0;
}
static int win_random_bytes(void *c, uint8_t *buf, size_t len) {
    (void)c;
    return (BCryptGenRandom(NULL, buf, (DWORD)len, 0x00000002u) == 0) ? 0 : -1;
}
uint64_t bf_platform_process_start_time(void) {
    FILETIME c, e, k, u;
    if (!GetProcessTimes(GetCurrentProcess(), &c, &e, &k, &u)) return 0;
    return ((uint64_t)c.hi << 32) | c.lo;
}

static int win_rd_hf(void *c, const char *rd, uint32_t pid, char *b, size_t cap, size_t *ol) { (void)c; return bf_fs_read_delete_for_pid(rd, pid, b, cap, ol); }
static int win_wr_sess(void *c, const char *p, const char *j, size_t l) { (void)c; return bf_fs_write_session_atomic(p, j, l); }
static int win_rm_sess(void *c, const char *p) { (void)c; return bf_fs_remove_file(p); }

static void *win_mutex_create(void *c) {
    (void)c; SRWLOCK *m = HeapAlloc(GetProcessHeap(), 8u, sizeof(SRWLOCK));
    if (m) InitializeSRWLock(m);
    return m;
}
static void win_mutex_lock(void *c, void *m) { (void)c; AcquireSRWLockExclusive((SRWLOCK *)m); }
static void win_mutex_unlock(void *c, void *m) { (void)c; ReleaseSRWLockExclusive((SRWLOCK *)m); }
static void win_mutex_destroy(void *c, void *m) { (void)c; if (m) HeapFree(GetProcessHeap(), 0, m); }
static void *win_event_create(void *c) { (void)c; return CreateEventW(NULL, 0, 0, NULL); }
static void win_event_signal(void *c, void *e) { (void)c; SetEvent((HANDLE)e); }
static void win_event_wait(void *c, void *e, uint32_t ms) { (void)c; (void)WaitForSingleObject((HANDLE)e, ms); }
static void win_event_destroy(void *c, void *e) { (void)c; if (e) CloseHandle((HANDLE)e); }
static void win_sleep_ms(void *c, uint32_t ms) { (void)c; Sleep(ms); }

typedef struct {
    _Alignas(16) uint8_t ctx_buf[1280]; /* Embedded to avoid HeapFree while threads are suspended. */
    uint32_t count;
    HANDLE handles[512];
} WinSuspList;

static void win_resume_threads(void *c, void *tok) {
    (void)c; WinSuspList *l = (WinSuspList *)tok; if (!l) return;
    for (uint32_t i = 0; i < l->count; ++i) { ResumeThread(l->handles[i]); CloseHandle(l->handles[i]); }
    HeapFree(GetProcessHeap(), 0, l);
}

static int win_suspend_threads(void *c, uintptr_t guard_lo, uintptr_t guard_hi, void **tok) {
    WinSuspList *l = HeapAlloc(GetProcessHeap(), 8u, sizeof(WinSuspList));
    if (!l) return BF_ERR_NO_MEM;
    HANDLE snap = CreateToolhelp32Snapshot(0x00000004u, 0);
    if (snap == (HANDLE)(intptr_t)-1) { HeapFree(GetProcessHeap(), 0, l); return -1; }
    DWORD self_pid = GetCurrentProcessId(), self_tid = GetCurrentThreadId();
    TE32 te; te.dwSize = (DWORD)sizeof(te); int busy = 0;
    if (Thread32First(snap, &te)) {
        do {
            if (te.th32OwnerProcessID != self_pid || te.th32ThreadID == self_tid || l->count >= 512u) continue;
            HANDLE ht = OpenThread(0x000Au, 0, te.th32ThreadID);
            if (!ht) continue;
            if (SuspendThread(ht) == (DWORD)-1) { CloseHandle(ht); continue; }
            l->handles[l->count++] = ht;
            bf_memzero(l->ctx_buf, sizeof(l->ctx_buf));
#if defined(_M_ARM64) || defined(__aarch64__)
            *(DWORD *)(l->ctx_buf + 0) = 0x00400001u; /* CONTEXT_ARM64 | CONTEXT_CONTROL */
            if (GetThreadContext(ht, l->ctx_buf)) { uintptr_t pc = *(uintptr_t *)(l->ctx_buf + 0x108); if (pc >= guard_lo && pc < guard_hi) busy = 1; }
#else
            *(DWORD *)(l->ctx_buf + 0x30) = 0x00100001u; /* CONTEXT_AMD64 | CONTEXT_CONTROL */
            if (GetThreadContext(ht, l->ctx_buf)) { uintptr_t rip = *(uintptr_t *)(l->ctx_buf + 0xF8); if (rip >= guard_lo && rip < guard_hi) busy = 1; }
#endif
        } while (!busy && Thread32Next(snap, &te));
    }
    CloseHandle(snap);
    if (busy) { win_resume_threads(c, l); return BF_ERR_BUSY; }
    *tok = l; return 0;
}

static void win_unload(void *c, uintptr_t sm) { (void)c; (void)sm; bf_msf_platform_self_unload(); }

static const BfMsfPlatform g_bf_win_platform = {
    .ctx = NULL, .alloc = win_alloc, .free = win_free,
    .alloc_exec_rw = win_alloc_exec_rw, .protect_rw = win_protect_rw, .protect_rx = win_protect_rx,
    .free_exec = win_free_exec, .flush_icache = win_flush_icache, .read_safe = win_read_safe,
    .read_delete_handoff = win_rd_hf, .write_session_atomic = win_wr_sess, .remove_session = win_rm_sess,
    .mono_ms = win_mono_ms, .wall_sec = win_wall_sec, .random_bytes = win_random_bytes,
    .ipc_write = bf_win_ipc_write, .ipc_close = bf_win_ipc_close,
    .mutex_create = win_mutex_create, .mutex_lock = win_mutex_lock, .mutex_unlock = win_mutex_unlock, .mutex_destroy = win_mutex_destroy,
    .event_create = win_event_create, .event_signal = win_event_signal, .event_wait = win_event_wait, .event_destroy = win_event_destroy,
    .sleep_ms = win_sleep_ms, .suspend_other_threads = win_suspend_threads, .resume_other_threads = win_resume_threads,
    .unload_self_and_exit = win_unload,
};

const BfMsfPlatform *bf_msf_platform_get(void) { return &g_bf_win_platform; }

typedef struct { void (*fn)(void *); void *arg; } WinThrWrap;
static DWORD WINAPI win_thr_entry(void *p) {
    WinThrWrap *w = (WinThrWrap *)p;
    void (*fn)(void *) = w->fn; void *arg = w->arg;
    HeapFree(GetProcessHeap(), 0, w);
    fn(arg);
    return 0;
}

int bf_plat_thread_spawn(void (*fn)(void *), void *arg, void **out_handle) {
    WinThrWrap *w = HeapAlloc(GetProcessHeap(), 8u, sizeof(WinThrWrap));
    if (!w) return -1;
    w->fn = fn; w->arg = arg;
    HANDLE h = CreateThread(NULL, 0, win_thr_entry, w, 0, NULL);
    if (!h) { HeapFree(GetProcessHeap(), 0, w); return -1; }
    if (out_handle) *out_handle = h; else CloseHandle(h);
    return 0;
}

void bf_plat_thread_join(void *handle) {
    if (!handle) return;
    (void)WaitForSingleObject((HANDLE)handle, 5000u);
    CloseHandle((HANDLE)handle);
}

int bf_plat_find_wrapper_module(BfModuleRange *out) {
    return bf_win_find_wrapper_module(L"wrapper.node", BF_MOD_WRAPPER_NODE, out);
}

int bf_plat_find_rtti_vtable(const BfModuleRange *mod, const char *name, intptr_t off, uintptr_t *out_vt) {
    if (off < 0) return -1;
    return bf_pe64_find_msvc_vtable(mod, name, (uint32_t)off, out_vt);
}

int bf_plat_lookup_func_start(const BfModuleRange *mod, BfModuleTag tag, uintptr_t va, uintptr_t *out_start) {
    return bf_pe64_find_func_start(mod, tag, va, out_start);
}
#endif
