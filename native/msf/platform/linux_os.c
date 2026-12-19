#ifdef __linux__
#define _GNU_SOURCE
#include <errno.h>
#include <fcntl.h>
#include <poll.h>
#include <pthread.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/eventfd.h>
#include <sys/mman.h>
#include <sys/random.h>
#include <sys/uio.h>
#include <time.h>
#include <unistd.h>
#include "bf_msf_platform.h"

extern int  bf_fs_read_delete_for_pid(const char *rdir, uint32_t pid, char *buf, size_t cap, size_t *out_len);
extern int  bf_fs_write_session_atomic(const char *path, const void *data, size_t len);
extern int  bf_fs_remove_file(const char *path);
extern int  bf_linux_ipc_write(void *c, uint64_t conn_id, const uint8_t *data, size_t len);
extern void bf_linux_ipc_close(void *c, uint64_t conn_id);
extern int  bf_linux_find_wrapper_module(const char *basename, BfModuleTag tag, BfModuleRange *out);
extern int  bf_elf64_find_itanium_vtable(const BfModuleRange *mod, const char *ti_name, intptr_t want_offset_to_top, uintptr_t *out_vt);
extern int  bf_elf64_find_func_start(const BfModuleRange *mod, BfModuleTag tag, uintptr_t va, uintptr_t *out_start);

static void *lx_alloc(void *c, size_t sz) { (void)c; return calloc(1u, sz ? sz : 1u); }
static void lx_free(void *c, void *p) { (void)c; free(p); }
static size_t page_sz(void) { long p = sysconf(_SC_PAGESIZE); return p > 0 ? (size_t)p : 4096u; }
static int lx_mprotect(void *addr, size_t len, int prot) {
    size_t ps = page_sz();
    uintptr_t a = (uintptr_t)addr & ~(ps - 1u);
    size_t n = (((uintptr_t)addr + len - a) + ps - 1u) & ~(ps - 1u);
    return mprotect((void *)a, n, prot) == 0 ? 0 : -1;
}
static int lx_protect_rw(void *c, void *addr, size_t len, uint32_t *out_old) { (void)c; if (out_old) *out_old = (uint32_t)(PROT_READ | PROT_EXEC); return lx_mprotect(addr, len, PROT_READ | PROT_WRITE); }
static int lx_protect_rx(void *c, void *addr, size_t len, uint32_t old_prot) { (void)c; (void)old_prot; return lx_mprotect(addr, len, PROT_READ | PROT_EXEC); }
static void lx_flush_icache(void *c, const void *addr, size_t len) { (void)c; __builtin___clear_cache((char *)addr, (char *)addr + len); }
static void lx_free_exec(void *c, void *addr, size_t len) { (void)c; if (addr && len) munmap(addr, len); }

static void *lx_alloc_exec_rw(void *c, uintptr_t hint, size_t max_dist, size_t len) {
    (void)c;
    size_t ps = page_sz();
    size_t n = (len + ps - 1u) & ~(ps - 1u);
    if (hint && max_dist) {
        FILE *f = fopen("/proc/self/maps", "r");
        if (f) {
            uintptr_t prev_end = (hint > max_dist) ? ((hint - max_dist) & ~(ps - 1u)) : ps;
            uintptr_t hi = (UINTPTR_MAX - hint > max_dist) ? (hint + max_dist) : (UINTPTR_MAX - ps);
            unsigned long s = 0, e = 0; char line[256];
            while (fgets(line, sizeof(line), f)) {
                if (sscanf(line, "%lx-%lx", &s, &e) != 2) continue;
                if ((uintptr_t)s > prev_end && (uintptr_t)s - prev_end >= n && prev_end + n <= hi) {
                    void *p = mmap((void *)prev_end, n, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANONYMOUS, -1, 0);
                    if (p != MAP_FAILED && (uintptr_t)p == prev_end) { fclose(f); return p; }
                    if (p != MAP_FAILED) munmap(p, n);
                }
                if ((uintptr_t)e > prev_end) prev_end = (uintptr_t)e;
                if (prev_end >= hi) break;
            }
            fclose(f);
        }
    }
    void *p = mmap(NULL, n, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANONYMOUS, -1, 0);
    return (p == MAP_FAILED) ? NULL : p;
}

static bool lx_read_safe(void *c, uintptr_t addr, void *dst, size_t len) {
    (void)c;
    if (!addr || !dst || !len) return false;
    struct iovec loc = { dst, len }, rem = { (void *)addr, len };
    ssize_t r = process_vm_readv(getpid(), &loc, 1, &rem, 1, 0);
    if (r == (ssize_t)len) return true;
    if (r >= 0 || (errno != EPERM && errno != ENOSYS)) return false;
    int pfd[2];
    if (pipe2(pfd, O_NONBLOCK | O_CLOEXEC) != 0) return false;
    bool ok = true; size_t off = 0; uint8_t *out = (uint8_t *)dst;
    while (off < len) {
        size_t chunk = (len - off > 4096u) ? 4096u : (len - off);
        if (write(pfd[1], (const uint8_t *)addr + off, chunk) != (ssize_t)chunk ||
            read(pfd[0], out + off, chunk) != (ssize_t)chunk) { ok = false; break; }
        off += chunk;
    }
    close(pfd[0]); close(pfd[1]);
    return ok;
}

static uint64_t lx_mono_ms(void *c) { (void)c; struct timespec ts; clock_gettime(CLOCK_MONOTONIC, &ts); return (uint64_t)ts.tv_sec * 1000u + (uint64_t)ts.tv_nsec / 1000000u; }
static int64_t lx_wall_sec(void *c) { (void)c; struct timespec ts; clock_gettime(CLOCK_REALTIME, &ts); return (int64_t)ts.tv_sec; }
static int lx_random_bytes(void *c, uint8_t *buf, size_t len) {
    (void)c;
    size_t off = 0;
    while (off < len) {
        ssize_t r = getrandom(buf + off, len - off, 0);
        if (r < 0) { if (errno == EINTR) continue; return -1; }
        off += (size_t)r;
    }
    return 0;
}

uint64_t bf_platform_process_start_time(void) {
    FILE *f = fopen("/proc/self/stat", "r"); if (!f) return 0;
    char buf[1024]; size_t n = fread(buf, 1, sizeof(buf) - 1, f); fclose(f); buf[n] = '\0';
    char *rp = strrchr(buf, ')'); if (!rp) return 0;
    char *p = rp + 2; unsigned long long st = 0;
    for (int field = 3; field <= 22 && p; ++field) {
        if (field == 22) { st = strtoull(p, NULL, 10); break; }
        p = strchr(p, ' '); if (p) ++p;
    }
    return (uint64_t)st;
}

static int lx_rd_hf(void *c, const char *rd, uint32_t pid, char *b, size_t cap, size_t *ol) { (void)c; return bf_fs_read_delete_for_pid(rd, pid, b, cap, ol); }
static int lx_wr_sess(void *c, const char *p, const char *j, size_t l) { (void)c; return bf_fs_write_session_atomic(p, j, l); }
static int lx_rm_sess(void *c, const char *p) { (void)c; return bf_fs_remove_file(p); }
static void *lx_mutex_create(void *c) { (void)c; pthread_mutex_t *m = calloc(1, sizeof(*m)); if (m) pthread_mutex_init(m, NULL); return m; }
static void lx_mutex_lock(void *c, void *m) { (void)c; pthread_mutex_lock((pthread_mutex_t *)m); }
static void lx_mutex_unlock(void *c, void *m) { (void)c; pthread_mutex_unlock((pthread_mutex_t *)m); }
static void lx_mutex_destroy(void *c, void *m) { (void)c; if (m) { pthread_mutex_destroy((pthread_mutex_t *)m); free(m); } }
static void *lx_event_create(void *c) { (void)c; int fd = eventfd(0, EFD_NONBLOCK | EFD_CLOEXEC); return (fd >= 0) ? (void *)(intptr_t)(fd + 1) : NULL; }
static void lx_event_signal(void *c, void *e) { (void)c; uint64_t one = 1; int fd = (int)(intptr_t)e - 1; (void)!write(fd, &one, sizeof(one)); }
static void lx_event_wait(void *c, void *e, uint32_t ms) {
    (void)c; int fd = (int)(intptr_t)e - 1; struct pollfd p = { fd, POLLIN, 0 };
    if (poll(&p, 1, (int)ms) > 0) { uint64_t v = 0; (void)!read(fd, &v, sizeof(v)); }
}
static void lx_event_destroy(void *c, void *e) { (void)c; if (e) close((int)(intptr_t)e - 1); }
static void lx_sleep_ms(void *c, uint32_t ms) { (void)c; struct timespec ts = { ms / 1000u, (long)(ms % 1000u) * 1000000L }; nanosleep(&ts, NULL); }
static int lx_suspend_noop(void *c, uintptr_t lo, uintptr_t hi, void **tok) { (void)c; (void)lo; (void)hi; *tok = NULL; return 0; }
static void lx_resume_noop(void *c, void *tok) { (void)c; (void)tok; }
static void lx_unload_noop(void *c, uintptr_t sm) { (void)c; (void)sm; } /* Linux stays dormant to avoid dlclose TLS hazards. */

static const BfMsfPlatform g_bf_linux_platform = {
    .ctx = NULL, .alloc = lx_alloc, .free = lx_free,
    .alloc_exec_rw = lx_alloc_exec_rw, .protect_rw = lx_protect_rw, .protect_rx = lx_protect_rx,
    .free_exec = lx_free_exec, .flush_icache = lx_flush_icache, .read_safe = lx_read_safe,
    .read_delete_handoff = lx_rd_hf, .write_session_atomic = lx_wr_sess, .remove_session = lx_rm_sess,
    .mono_ms = lx_mono_ms, .wall_sec = lx_wall_sec, .random_bytes = lx_random_bytes,
    .ipc_write = bf_linux_ipc_write, .ipc_close = bf_linux_ipc_close,
    .mutex_create = lx_mutex_create, .mutex_lock = lx_mutex_lock, .mutex_unlock = lx_mutex_unlock, .mutex_destroy = lx_mutex_destroy,
    .event_create = lx_event_create, .event_signal = lx_event_signal, .event_wait = lx_event_wait, .event_destroy = lx_event_destroy,
    .sleep_ms = lx_sleep_ms, .suspend_other_threads = lx_suspend_noop, .resume_other_threads = lx_resume_noop,
    .unload_self_and_exit = lx_unload_noop,
};

const BfMsfPlatform *bf_msf_platform_get(void) { return &g_bf_linux_platform; }

typedef struct { void (*fn)(void *); void *arg; } LxThrWrap;
static void *lx_thr_entry(void *p) {
    LxThrWrap *w = (LxThrWrap *)p;
    void (*fn)(void *) = w->fn; void *arg = w->arg;
    free(w);
    fn(arg);
    return NULL;
}

int bf_plat_thread_spawn(void (*fn)(void *), void *arg, void **out_handle) {
    LxThrWrap *w = calloc(1, sizeof(LxThrWrap));
    if (!w) return -1;
    w->fn = fn; w->arg = arg;
    pthread_t *tid = calloc(1, sizeof(pthread_t));
    if (!tid) { free(w); return -1; }
    if (pthread_create(tid, NULL, lx_thr_entry, w) != 0) { free(tid); free(w); return -1; }
    if (out_handle) *out_handle = tid; else { pthread_detach(*tid); free(tid); }
    return 0;
}

void bf_plat_thread_join(void *handle) {
    if (!handle) return;
    pthread_t *tid = (pthread_t *)handle;
    pthread_join(*tid, NULL);
    free(tid);
}

int bf_plat_find_wrapper_module(BfModuleRange *out) {
    return bf_linux_find_wrapper_module("wrapper.node", BF_MOD_WRAPPER_NODE, out);
}

int bf_plat_find_rtti_vtable(const BfModuleRange *mod, const char *name, intptr_t off, uintptr_t *out_vt) {
    return bf_elf64_find_itanium_vtable(mod, name, off, out_vt);
}

int bf_plat_lookup_func_start(const BfModuleRange *mod, BfModuleTag tag, uintptr_t va, uintptr_t *out_start) {
    return bf_elf64_find_func_start(mod, tag, va, out_start);
}
#endif
