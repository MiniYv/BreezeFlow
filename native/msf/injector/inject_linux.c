#ifdef __linux__
#define _GNU_SOURCE
#include <elf.h>
#include <errno.h>
#include <fcntl.h>
#include <limits.h>
#include <signal.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/ptrace.h>
#include <sys/stat.h>
#include <sys/syscall.h>
#include <sys/uio.h>
#include <sys/user.h>
#include <sys/wait.h>
#include <time.h>
#include <unistd.h>

extern int bf_fs_ensure_dir(const char *dir_utf8);
extern int bf_fs_write_handoff_excl(const char *path_utf8, const void *data, size_t len);
extern char **environ;

#if defined(__x86_64__)
#define WANT_EMACH EM_X86_64
typedef struct user_regs_struct ArchRegs;
#elif defined(__aarch64__)
#include <asm/ptrace.h>
#define WANT_EMACH EM_AARCH64
typedef struct user_pt_regs ArchRegs;
#else
#error "Unsupported Linux architecture"
#endif

static void vzero(void *p, size_t n) {
    volatile uint8_t *b = (volatile uint8_t *)p;
    while (n--) *b++ = 0;
}

static bool check_elf_arch(const char *path) {
    int fd = open(path, O_RDONLY | O_CLOEXEC);
    if (fd < 0) return false;
    uint8_t hdr[20]; ssize_t n = read(fd, hdr, sizeof(hdr)); close(fd);
    if (n != 20 || memcmp(hdr, "\x7f""ELF", 4) != 0 || hdr[4] != ELFCLASS64 || hdr[5] != ELFDATA2LSB) return false;
    uint16_t em = (uint16_t)(hdr[18] | ((uint16_t)hdr[19] << 8));
    return em == WANT_EMACH;
}

static bool has_cap_sys_ptrace(void) {
    FILE *f = fopen("/proc/self/status", "r"); if (!f) return false;
    char line[256]; unsigned long long cap = 0;
    while (fgets(line, sizeof(line), f)) {
        if (strncmp(line, "CapEff:\t", 8) == 0) { cap = strtoull(line + 8, NULL, 16); break; }
    }
    fclose(f);
    return (cap & (1ULL << 19)) != 0;
}

static int check_ptrace_policy(pid_t pid, const char **err_out) {
    int scope = 0;
    FILE *sf = fopen("/proc/sys/kernel/yama/ptrace_scope", "r");
    if (sf) { if (fscanf(sf, "%d", &scope) != 1) scope = 1; fclose(sf); }
    if (scope >= 3) { *err_out = "yama_ptrace_disabled"; return -1; }
    bool cap = has_cap_sys_ptrace();
    char p[64]; snprintf(p, sizeof(p), "/proc/%d/status", (int)pid);
    FILE *f = fopen(p, "r"); if (!f) { *err_out = "pid_not_found"; return -1; }
    char line[256]; unsigned long ruid = ULONG_MAX, euid = ULONG_MAX; pid_t ppid = -1;
    while (fgets(line, sizeof(line), f)) {
        if (strncmp(line, "Uid:\t", 5) == 0) (void)sscanf(line + 5, "%lu %lu", &ruid, &euid);
        if (strncmp(line, "PPid:\t", 6) == 0) ppid = (pid_t)strtol(line + 6, NULL, 10);
    }
    fclose(f);
    if (scope == 2 && !cap) { *err_out = "yama_scope2_need_cap"; return -1; }
    if (scope == 1 && !cap && ppid != getpid()) { *err_out = "yama_scope1_not_descendant"; return -1; }
    if (euid != (unsigned long)geteuid() && !cap) { *err_out = "uid_mismatch"; return -1; }
    snprintf(p, sizeof(p), "/proc/%d/cmdline", (int)pid);
    int fd = open(p, O_RDONLY | O_CLOEXEC); if (fd < 0) { *err_out = "cmdline_unreadable"; return -1; }
    char cmd[4096]; ssize_t n = read(fd, cmd, sizeof(cmd) - 1); close(fd);
    if (n <= 0) { *err_out = "cmdline_empty"; return -1; }
    cmd[n] = '\0';
    for (ssize_t i = 0; i < n; ) {
        if (strncmp(cmd + i, "--type=", 7) == 0) { *err_out = "target_is_subprocess"; return -1; }
        i += (ssize_t)strlen(cmd + i) + 1;
    }
    return 0;
}

static bool find_map_entry(pid_t pid, const char *needle, uintptr_t *base, uintptr_t *end, char *path_out, size_t pcap) {
    char mp[64], line[512]; snprintf(mp, sizeof(mp), "/proc/%d/maps", (int)pid);
    FILE *f = fopen(mp, "r"); if (!f) return false;
    bool ok = false;
    while (fgets(line, sizeof(line), f)) {
        unsigned long s = 0, e = 0, off = 0; char perms[8], fp[256] = {0};
        if (sscanf(line, "%lx-%lx %7s %lx %*s %*s %255s", &s, &e, perms, &off, fp) >= 5 && strstr(fp, needle)) {
            if (!ok) { *base = (uintptr_t)(s - off); if (path_out) { strncpy(path_out, fp, pcap - 1); path_out[pcap - 1] = '\0'; } ok = true; }
            if (end) *end = (uintptr_t)e;
        }
    }
    fclose(f);
    return ok;
}

static uintptr_t find_first_exec_trap_or_syscall(pid_t pid, bool want_syscall) {
    char mp[64], line[512]; snprintf(mp, sizeof(mp), "/proc/%d/maps", (int)pid);
    FILE *f = fopen(mp, "r"); if (!f) return 0;
    uintptr_t res = 0;
    while (!res && fgets(line, sizeof(line), f)) {
        unsigned long s = 0, e = 0; char perms[8];
        if (sscanf(line, "%lx-%lx %7s", &s, &e, perms) != 3 || perms[2] != 'x') continue;
        size_t len = (size_t)(e - s); if (len > 2 * 1024 * 1024u) len = 2 * 1024 * 1024u;
        uint8_t *buf = malloc(len); if (!buf) break;
        struct iovec loc = { buf, len }, rem = { (void *)(uintptr_t)s, len };
        if (process_vm_readv(pid, &loc, 1, &rem, 1, 0) == (ssize_t)len) {
            for (size_t i = 0; i + 4 <= len; i += 1) {
#if defined(__x86_64__)
                if (want_syscall ? (buf[i] == 0x0F && buf[i + 1] == 0x05) : (buf[i] == 0xCC)) { res = (uintptr_t)(s + i); break; }
#elif defined(__aarch64__)
                if ((i & 3u) != 0) continue;
                uint32_t ins; memcpy(&ins, buf + i, 4);
                if (ins == (want_syscall ? 0xD4000001u : 0xD4200000u)) { res = (uintptr_t)(s + i); break; }
#endif
            }
        }
        free(buf);
    }
    fclose(f);
    return res;
}

static uintptr_t resolve_elf_dynsym(const char *elf_path, uintptr_t map_base, const char *sym_name) {
    int fd = open(elf_path, O_RDONLY | O_CLOEXEC); if (fd < 0) return 0;
    struct stat st; if (fstat(fd, &st) != 0 || st.st_size < (off_t)sizeof(Elf64_Ehdr)) { close(fd); return 0; }
    uint8_t *img = mmap(NULL, (size_t)st.st_size, PROT_READ, MAP_PRIVATE, fd, 0);
    close(fd);
    if (img == MAP_FAILED) return 0;
    const Elf64_Ehdr *eh = (const Elf64_Ehdr *)img;
    const Elf64_Phdr *ph = (const Elf64_Phdr *)(img + eh->e_phoff);
    Elf64_Addr first_load = 0; bool got_load = false;
    for (int i = 0; i < eh->e_phnum; ++i) if (ph[i].p_type == PT_LOAD) { first_load = ph[i].p_vaddr; got_load = true; break; }
    uintptr_t out = 0;
    if (got_load && eh->e_shoff && eh->e_shentsize == sizeof(Elf64_Shdr)) {
        const Elf64_Shdr *sh = (const Elf64_Shdr *)(img + eh->e_shoff);
        for (int i = 0; i < eh->e_shnum && !out; ++i) {
            if (sh[i].sh_type != SHT_DYNSYM || sh[i].sh_link >= eh->e_shnum) continue;
            const Elf64_Sym *syms = (const Elf64_Sym *)(img + sh[i].sh_offset);
            const char *strs = (const char *)(img + sh[sh[i].sh_link].sh_offset);
            size_t cnt = sh[i].sh_size / sizeof(Elf64_Sym);
            for (size_t k = 0; k < cnt; ++k) {
                if (syms[k].st_value && strcmp(strs + syms[k].st_name, sym_name) == 0) {
                    out = map_base + (uintptr_t)(syms[k].st_value - first_load); break;
                }
            }
        }
    }
    munmap(img, (size_t)st.st_size);
    return out;
}

static int wait_stop_timeout(pid_t pid, int ms, int *status_out) {
    struct timespec s, c; clock_gettime(CLOCK_MONOTONIC, &s);
    for (;;) {
        pid_t r = waitpid(pid, status_out, WNOHANG);
        if (r == pid) return 0;
        if (r < 0 && errno != EINTR) return -1;
        clock_gettime(CLOCK_MONOTONIC, &c);
        long el = (c.tv_sec - s.tv_sec) * 1000L + (c.tv_nsec - s.tv_nsec) / 1000000L;
        if (el >= ms) return -2;
        usleep(2000);
    }
}

static int get_regs(pid_t pid, ArchRegs *r) { struct iovec io = { r, sizeof(*r) }; return ptrace(PTRACE_GETREGSET, pid, (void *)(uintptr_t)NT_PRSTATUS, &io); }
static int set_regs(pid_t pid, const ArchRegs *r) { struct iovec io = { (void *)r, sizeof(*r) }; return ptrace(PTRACE_SETREGSET, pid, (void *)(uintptr_t)NT_PRSTATUS, &io); }

static int remote_write(pid_t pid, uintptr_t dst, const void *src, size_t len) {
    struct iovec loc = { (void *)src, len }, rem = { (void *)dst, len };
    if (process_vm_writev(pid, &loc, 1, &rem, 1, 0) == (ssize_t)len) return 0;
    const uint8_t *p = (const uint8_t *)src;
    for (size_t i = 0; i < len; i += sizeof(long)) {
        long w = 0; size_t cp = (len - i < sizeof(long)) ? (len - i) : sizeof(long);
        memcpy(&w, p + i, cp);
        if (ptrace(PTRACE_POKEDATA, pid, (void *)(dst + i), (void *)w) != 0) return -1;
    }
    return 0;
}

static int remote_call(pid_t pid, const ArchRegs *base_regs, uintptr_t fn, uintptr_t a0, uintptr_t a1, uintptr_t trap_addr, uintptr_t *ret_out) {
    ArchRegs r = *base_regs;
#if defined(__x86_64__)
    r.rsp = (r.rsp - 128u) & ~15ULL; /* Skip 128B SysV red zone, keep 16B alignment. */
    r.rsp -= 8u;
    if (remote_write(pid, (uintptr_t)r.rsp, &trap_addr, 8u) != 0) return -1;
    r.rip = fn; r.rdi = a0; r.rsi = a1; r.rax = 0;
#elif defined(__aarch64__)
    r.sp &= ~15ULL; r.pc = fn; r.regs[30] = trap_addr; r.regs[0] = a0; r.regs[1] = a1;
#endif
    int st = 0;
    if (set_regs(pid, &r) != 0 || ptrace(PTRACE_CONT, pid, 0, 0) != 0 || wait_stop_timeout(pid, 5000, &st) != 0) return -1;
    if (!WIFSTOPPED(st) || WSTOPSIG(st) != SIGTRAP || get_regs(pid, &r) != 0) return -1;
#if defined(__x86_64__)
    *ret_out = (uintptr_t)r.rax;
#elif defined(__aarch64__)
    *ret_out = (uintptr_t)r.regs[0];
#endif
    return 0;
}

static int remote_syscall6(pid_t pid, const ArchRegs *base_regs, uintptr_t sc_addr, long nr, uintptr_t a0, uintptr_t a1, uintptr_t a2, uintptr_t a3, uintptr_t a4, uintptr_t a5, uintptr_t *ret_out) {
    ArchRegs r = *base_regs;
#if defined(__x86_64__)
    r.rip = sc_addr; r.rax = (unsigned long long)nr; r.orig_rax = r.rax;
    r.rdi = a0; r.rsi = a1; r.rdx = a2; r.r10 = a3; r.r8 = a4; r.r9 = a5;
#elif defined(__aarch64__)
    r.pc = sc_addr; r.regs[8] = (unsigned long long)nr;
    r.regs[0] = a0; r.regs[1] = a1; r.regs[2] = a2; r.regs[3] = a3; r.regs[4] = a4; r.regs[5] = a5;
#endif
    int st = 0;
    if (set_regs(pid, &r) != 0 || ptrace(PTRACE_SINGLESTEP, pid, 0, 0) != 0 || wait_stop_timeout(pid, 3000, &st) != 0) return -1;
    if (get_regs(pid, &r) != 0) return -1;
#if defined(__x86_64__)
    *ret_out = (uintptr_t)r.rax;
#elif defined(__aarch64__)
    *ret_out = (uintptr_t)r.regs[0];
#endif
    return 0;
}

static bool is_jws(uint8_t c) { return c == ' ' || c == '\t' || c == '\r' || c == '\n'; }
static bool check_json_ep_sun_path(const uint8_t *buf, size_t len, const char *key) {
    char pat[32]; int pl = snprintf(pat, sizeof(pat), "\"%s\"", key);
    if (pl <= 0 || (size_t)pl >= sizeof(pat)) return false;
    for (size_t i = 0; i + (size_t)pl < len; ++i) {
        if (memcmp(buf + i, pat, (size_t)pl) != 0) continue;
        size_t j = i + (size_t)pl;
        while (j < len && is_jws(buf[j])) ++j;
        if (j >= len || buf[j++] != ':') continue;
        while (j < len && is_jws(buf[j])) ++j;
        if (j >= len || buf[j++] != '"') return false;
        size_t dlen = 0;
        while (j < len) {
            if (buf[j] == '"') return dlen > 0 && dlen <= 107u;
            if (buf[j] == '\\') { if (++j >= len) return false; }
            ++dlen; ++j;
        }
        return false;
    }
    return false;
}

static int rewrite_spawn_handoff(const uint8_t *in, size_t in_len, pid_t real_pid, uint8_t *out, size_t out_cap, size_t *out_len) {
    if (real_pid <= 0) return -1;
    char pid_s[16]; int pid_l = snprintf(pid_s, sizeof(pid_s), "%d", (int)real_pid);
    if (pid_l <= 0) return -1;
    size_t i = 0, w = 0; int pid_hits = 0, ph_hits = 0;
    while (i < in_len) {
        if (i + 5u <= in_len && memcmp(in + i, "\"pid\"", 5u) == 0) {
            size_t j = i + 5u;
            while (j < in_len && is_jws(in[j])) ++j;
            if (j < in_len && in[j] == ':') {
                ++j;
                while (j < in_len && is_jws(in[j])) ++j;
                if (j < in_len && in[j] == '0' &&
                    (j + 1u == in_len || in[j + 1u] == ',' || in[j + 1u] == '}' || is_jws(in[j + 1u]))) {
                    size_t pref = j - i;
                    if (w + pref + (size_t)pid_l > out_cap) return -1;
                    memcpy(out + w, in + i, pref); w += pref;
                    memcpy(out + w, pid_s, (size_t)pid_l); w += (size_t)pid_l;
                    ++pid_hits; i = j + 1u; continue;
                }
            }
        }
        if (i + 7u <= in_len && memcmp(in + i, "__PID__", 7u) == 0) {
            if (w + (size_t)pid_l > out_cap) return -1;
            memcpy(out + w, pid_s, (size_t)pid_l); w += (size_t)pid_l;
            ++ph_hits; i += 7u; continue;
        }
        if (w + 1u > out_cap) return -1;
        out[w++] = in[i++];
    }
    if (pid_hits != 1 || ph_hits < 3) return -1;
    if (!check_json_ep_sun_path(out, w, "ctrl_endpoint") || !check_json_ep_sun_path(out, w, "recv_endpoint")) return -1;
    *out_len = w;
    return 0;
}

int main(int argc, char **argv) {
    const char *mode = NULL, *exe = NULL, *lib = NULL, *rdir = NULL, *nonce = NULL; pid_t pid = 0;
    char *child_args[32]; int cargc = 0;
    for (int i = 1; i < argc; ++i) {
        if (strcmp(argv[i], "--") == 0) {
            for (int j = i + 1; j < argc; ++j) {
                if (cargc >= 32) { puts("{\"ok\":false,\"err\":\"too_many_args\"}"); return 1; }
                child_args[cargc++] = argv[j];
            }
            break;
        }
        if (strcmp(argv[i], "--stdin-handoff") == 0) continue;
        if (i + 1 >= argc) break;
        if (strcmp(argv[i], "--mode") == 0) mode = argv[++i];
        else if (strcmp(argv[i], "--exe") == 0) exe = argv[++i];
        else if (strcmp(argv[i], "--lib") == 0) lib = argv[++i];
        else if (strcmp(argv[i], "--runtime-dir") == 0) rdir = argv[++i];
        else if (strcmp(argv[i], "--nonce") == 0) nonce = argv[++i];
        else if (strcmp(argv[i], "--pid") == 0) pid = (pid_t)strtol(argv[++i], NULL, 10);
    }
    uint8_t hbuf[65536]; size_t hlen = 0; ssize_t nr;
    while (hlen < sizeof(hbuf) - 1 && (nr = read(STDIN_FILENO, hbuf + hlen, sizeof(hbuf) - 1 - hlen)) > 0) hlen += (size_t)nr;
    close(STDIN_FILENO);
    int rc = 1; char lib_real[PATH_MAX];
    if (!mode || !lib || !rdir || !nonce || hlen == 0 || !realpath(lib, lib_real) || bf_fs_ensure_dir(rdir) != 0) {
        puts("{\"ok\":false,\"err\":\"bad_args\"}"); vzero(hbuf, sizeof(hbuf)); return 1;
    }
    if (strcmp(mode, "spawn") == 0) {
        if (!exe || !check_elf_arch(exe)) { puts("{\"ok\":false,\"err\":\"arch_mismatch\"}"); vzero(hbuf, sizeof(hbuf)); return 1; }
        int errfd[2];
        if (pipe2(errfd, O_CLOEXEC) != 0) { puts("{\"ok\":false,\"err\":\"pipe_failed\"}"); vzero(hbuf, sizeof(hbuf)); return 1; }
        pid_t cp = fork();
        if (cp < 0) { close(errfd[0]); close(errfd[1]); puts("{\"ok\":false,\"err\":\"fork_failed\"}"); vzero(hbuf, sizeof(hbuf)); return 1; }
        if (cp == 0) {
            close(errfd[0]);
            uint8_t rw_buf[65536]; size_t rw_len = 0; uint8_t ecode = 0;
            if (rewrite_spawn_handoff(hbuf, hlen, getpid(), rw_buf, sizeof(rw_buf) - 1u, &rw_len) != 0) {
                vzero(hbuf, sizeof(hbuf)); vzero(rw_buf, sizeof(rw_buf));
                ecode = 1; (void)!write(errfd[1], &ecode, 1); _exit(125);
            }
            vzero(hbuf, sizeof(hbuf));
            char hf[PATH_MAX]; snprintf(hf, sizeof(hf), "%s/handoff-%d-%s.json", rdir, (int)getpid(), nonce);
            int wrc = bf_fs_write_handoff_excl(hf, rw_buf, rw_len);
            vzero(rw_buf, sizeof(rw_buf));
            if (wrc != 0) { ecode = 2; (void)!write(errfd[1], &ecode, 1); _exit(126); }
            const char *prev_ld = getenv("LD_PRELOAD");
            if (prev_ld && prev_ld[0]) {
                char merged[PATH_MAX * 2];
                if ((size_t)snprintf(merged, sizeof(merged), "%s:%s", lib_real, prev_ld) < sizeof(merged)) setenv("LD_PRELOAD", merged, 1);
                else setenv("LD_PRELOAD", lib_real, 1);
            } else {
                setenv("LD_PRELOAD", lib_real, 1);
            }
            setenv("BF_MSF_RUNTIME_DIR", rdir, 1);
            if (errfd[1] <= STDERR_FILENO) {
                int nf = fcntl(errfd[1], F_DUPFD_CLOEXEC, 3);
                if (nf >= 3) { close(errfd[1]); errfd[1] = nf; }
            }
            int devnull = open("/dev/null", O_RDWR);
            if (devnull >= 0) {
                if (devnull != STDIN_FILENO) (void)dup2(devnull, STDIN_FILENO);
                if (devnull != STDOUT_FILENO) (void)dup2(devnull, STDOUT_FILENO);
                if (devnull != STDERR_FILENO) (void)dup2(devnull, STDERR_FILENO);
                if (devnull > STDERR_FILENO) close(devnull);
            }
            char *cargv[34];
            cargv[0] = (char *)exe;
            for (int k = 0; k < cargc; ++k) cargv[k + 1] = child_args[k];
            cargv[cargc + 1] = NULL;
            execve(exe, cargv, environ);
            unlink(hf);
            ecode = 3; (void)!write(errfd[1], &ecode, 1); _exit(127);
        }
        close(errfd[1]);
        vzero(hbuf, sizeof(hbuf));
        uint8_t ecode = 0; ssize_t er = read(errfd[0], &ecode, 1); close(errfd[0]);
        if (er > 0) {
            waitpid(cp, NULL, 0);
            const char *msg = (ecode == 1) ? "handoff_rewrite" : (ecode == 2 ? "handoff_write" : "exec_failed");
            printf("{\"ok\":false,\"err\":\"%s\"}\n", msg);
            return 1;
        }
        printf("{\"ok\":true,\"pid\":%d}\n", (int)cp);
        return 0;
    }
    char exep[64]; snprintf(exep, sizeof(exep), "/proc/%d/exe", (int)pid);
    const char *perr = "policy_denied";
    if (!check_elf_arch(exep)) { puts("{\"ok\":false,\"err\":\"arch_mismatch\"}"); vzero(hbuf, sizeof(hbuf)); return 1; }
    if (check_ptrace_policy(pid, &perr) != 0) { printf("{\"ok\":false,\"err\":\"%s\"}\n", perr); vzero(hbuf, sizeof(hbuf)); return 1; }
    char hf[PATH_MAX]; snprintf(hf, sizeof(hf), "%s/handoff-%d-%s.json", rdir, (int)pid, nonce);
    if (bf_fs_write_handoff_excl(hf, hbuf, hlen) != 0) { puts("{\"ok\":false,\"err\":\"handoff_write\"}"); vzero(hbuf, sizeof(hbuf)); return 1; }
    vzero(hbuf, sizeof(hbuf));
    uintptr_t so_base = 0, so_end = 0; char so_path[256] = {0};
    bool already = find_map_entry(pid, strrchr(lib_real, '/') ? strrchr(lib_real, '/') + 1 : lib_real, &so_base, &so_end, so_path, sizeof(so_path));
    bool seized = (ptrace(PTRACE_SEIZE, pid, 0, 0) == 0);
    if (seized) { if (ptrace(PTRACE_INTERRUPT, pid, 0, 0) != 0) { ptrace(PTRACE_DETACH, pid, 0, 0); unlink(hf); puts("{\"ok\":false,\"err\":\"interrupt_failed\"}"); return 1; } }
    else if (ptrace(PTRACE_ATTACH, pid, 0, 0) != 0) { unlink(hf); puts("{\"ok\":false,\"err\":\"ptrace_attach_failed\"}"); return 1; }
    int st = 0; ArchRegs saved;
    if (wait_stop_timeout(pid, 3000, &st) != 0 || get_regs(pid, &saved) != 0) {
        ptrace(PTRACE_DETACH, pid, 0, 0); unlink(hf); puts("{\"ok\":false,\"err\":\"getregs_failed\"}"); return 1;
    }
    uintptr_t ld_b = 0, ld_e = 0;
    if (find_map_entry(pid, "ld-linux", &ld_b, &ld_e, NULL, 0)) {
#if defined(__x86_64__)
        uintptr_t pc = (uintptr_t)saved.rip;
#elif defined(__aarch64__)
        uintptr_t pc = (uintptr_t)saved.pc;
#endif
        if (pc >= ld_b && pc < ld_e) {
            ptrace(PTRACE_DETACH, pid, 0, 0); unlink(hf);
            puts("{\"ok\":false,\"err\":\"ERR_TARGET_LOADER_BUSY\"}");
            return 42;
        }
    }
    uintptr_t trap = find_first_exec_trap_or_syscall(pid, false);
    if (!trap) { set_regs(pid, &saved); ptrace(PTRACE_DETACH, pid, 0, 0); unlink(hf); puts("{\"ok\":false,\"err\":\"no_trap_gadget\"}"); return 1; }
    uintptr_t call_ret = 0;
    if (already) {
        uintptr_t wake = resolve_elf_dynsym(lib_real, so_base, "bf_msf_reattach_wake");
        if (wake && remote_call(pid, &saved, wake, 0, 0, trap, &call_ret) == 0 && call_ret == 0) rc = 0;
    } else {
        uintptr_t lc_b = 0, dlopen_va = 0, dlerr_va = 0; char lc_path[256] = {0};
        if (find_map_entry(pid, "libc.so.6", &lc_b, NULL, lc_path, sizeof(lc_path))) {
            dlopen_va = resolve_elf_dynsym(lc_path, lc_b, "dlopen");
            dlerr_va = resolve_elf_dynsym(lc_path, lc_b, "dlerror");
        }
        if (!dlopen_va && find_map_entry(pid, "libdl.so.2", &lc_b, NULL, lc_path, sizeof(lc_path))) {
            dlopen_va = resolve_elf_dynsym(lc_path, lc_b, "dlopen");
            dlerr_va = resolve_elf_dynsym(lc_path, lc_b, "dlerror");
        }
        uintptr_t sc = find_first_exec_trap_or_syscall(pid, true), scratch = 0, unm = 0;
        if (dlopen_va && sc &&
            remote_syscall6(pid, &saved, sc, SYS_mmap, 0, 4096, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANONYMOUS, (uintptr_t)-1, 0, &scratch) == 0 &&
            scratch != 0 && scratch < (uintptr_t)-4096L) {
            if (remote_write(pid, scratch, lib_real, strlen(lib_real) + 1) == 0 &&
                remote_call(pid, &saved, dlopen_va, scratch, 0x00002u /* RTLD_NOW | RTLD_LOCAL */, trap, &call_ret) == 0) {
                if (call_ret != 0) rc = 0;
                else if (dlerr_va) { uintptr_t ep = 0; (void)remote_call(pid, &saved, dlerr_va, 0, 0, trap, &ep); }
            }
            (void)remote_syscall6(pid, &saved, sc, SYS_munmap, scratch, 4096, 0, 0, 0, 0, &unm);
        }
    }
    set_regs(pid, &saved);
    ptrace(PTRACE_DETACH, pid, 0, 0);
    if (rc != 0) { unlink(hf); puts("{\"ok\":false,\"err\":\"attach_failed\"}"); return 1; }
    if (!find_map_entry(pid, strrchr(lib_real, '/') ? strrchr(lib_real, '/') + 1 : lib_real, &so_base, NULL, NULL, 0)) {
        puts("{\"ok\":false,\"err\":\"module_not_mapped\"}"); return 1;
    }
    printf("{\"ok\":true,\"pid\":%d,\"base_hex\":\"%016lx\"}\n", (int)pid, (unsigned long)so_base);
    return 0;
}
#endif
