#ifndef _GNU_SOURCE
#define _GNU_SOURCE
#endif
#include <stdint.h>
#include <stddef.h>
#include "bf_msf_platform.h"

static size_t c_strlen(const char *s) { size_t n = 0; while (s && s[n]) ++n; return n; }
static size_t fmt_u32(uint32_t v, char *buf) {
    char t[16]; size_t k = 0;
    do { t[k++] = (char)('0' + (v % 10u)); v /= 10u; } while (v);
    for (size_t i = 0; i < k; ++i) buf[i] = t[k - 1 - i];
    return k;
}

static int fits_sun_path(size_t dir_len, uint32_t pid) {
    char pbuf[16]; size_t plen = fmt_u32(pid, pbuf);
    /* "/bf-msf." (8) + pid + "." (1) + 16 hex + ".ctrl.sock" (10) = 35 + plen */
    return (dir_len > 0 && dir_len + 35u + plen <= 107u);
}

static int copy_str(char *dst, size_t cap, const char *a, const char *b) {
    size_t la = c_strlen(a), lb = c_strlen(b);
    if (la + lb + 1 > cap) return -1;
    for (size_t i = 0; i < la; ++i) dst[i] = a[i];
    for (size_t i = 0; i < lb; ++i) dst[la + i] = b[i];
    dst[la + lb] = '\0';
    return 0;
}

int bf_fs_pick_linux_runtime_dir(
    const char *override_dir, const char *xdg_dir, const char *home_dir,
    uint32_t uid, uint32_t pid, char *out, size_t out_cap) {
    if (override_dir && override_dir[0]) {
        if (!fits_sun_path(c_strlen(override_dir), pid)) return -1;
        return copy_str(out, out_cap, override_dir, "");
    }
    if (xdg_dir && xdg_dir[0] == '/') {
        if (copy_str(out, out_cap, xdg_dir, "/breezeflow/msf") == 0 && fits_sun_path(c_strlen(out), pid)) return 0;
    }
    if (home_dir && home_dir[0] == '/') {
        if (copy_str(out, out_cap, home_dir, "/.local/state/breezeflow/msf") == 0 && fits_sun_path(c_strlen(out), pid)) return 0;
    }
    char ubuf[16]; size_t ulen = fmt_u32(uid, ubuf); ubuf[ulen] = '\0';
    char tmp[64];
    if (copy_str(tmp, sizeof(tmp), "/tmp/breezeflow-", ubuf) == 0 &&
        copy_str(out, out_cap, tmp, "/msf") == 0 && fits_sun_path(c_strlen(out), pid)) return 0;
    return -1;
}

#ifndef _WIN32
#include <dirent.h>
#include <errno.h>
#include <fcntl.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/file.h>
#include <sys/stat.h>
#include <unistd.h>

static int open_parent_checked(const char *path, int *out_dfd, char *base, size_t bcap) {
    const char *sl = strrchr(path, '/');
    if (!sl || sl[1] == '\0' || strlen(sl + 1) >= bcap) return -1;
    char dir[256]; size_t dlen = (size_t)(sl - path);
    if (dlen >= sizeof(dir)) return -1;
    if (dlen == 0) { dir[0] = '/'; dir[1] = '\0'; } else { memcpy(dir, path, dlen); dir[dlen] = '\0'; }
    int dfd = open(dir, O_RDONLY | O_DIRECTORY | O_NOFOLLOW | O_CLOEXEC);
    if (dfd < 0) return -1;
    struct stat st;
    if (fstat(dfd, &st) != 0 || !S_ISDIR(st.st_mode) || st.st_uid != geteuid()) { close(dfd); return -1; }
    strcpy(base, sl + 1);
    *out_dfd = dfd;
    return 0;
}

int bf_fs_ensure_dir(const char *dir_utf8) {
    char buf[256];
    size_t n = strlen(dir_utf8);
    if (n == 0 || n >= sizeof(buf)) return -1;
    memcpy(buf, dir_utf8, n + 1);
    for (size_t i = 1; i < n; ++i) {
        if (buf[i] == '/') {
            buf[i] = '\0';
            if (mkdir(buf, 0700) != 0 && errno != EEXIST) return -1;
            buf[i] = '/';
        }
    }
    if (mkdir(buf, 0700) != 0 && errno != EEXIST) return -1;
    int dfd = open(buf, O_RDONLY | O_DIRECTORY | O_NOFOLLOW | O_CLOEXEC);
    if (dfd < 0) return -1;
    struct stat st;
    int rc = (fstat(dfd, &st) == 0 && S_ISDIR(st.st_mode) && st.st_uid == geteuid() && fchmod(dfd, 0700) == 0) ? 0 : -1;
    close(dfd);
    return rc;
}

int bf_fs_lock_pid(const char *dir_utf8, uint32_t pid) {
    char p[256];
    snprintf(p, sizeof(p), "%s/lock-%u.pid", dir_utf8, pid);
    int fd = open(p, O_RDWR | O_CREAT | O_NOFOLLOW | O_CLOEXEC, 0600);
    if (fd < 0) return -1;
    struct stat st;
    if (fstat(fd, &st) != 0 || !S_ISREG(st.st_mode) || st.st_uid != geteuid() || flock(fd, LOCK_EX | LOCK_NB) != 0) {
        close(fd); return -1;
    }
    return fd;
}

int bf_fs_write_handoff_excl(const char *path_utf8, const void *data, size_t len) {
    int dfd = -1; char base[128];
    if (open_parent_checked(path_utf8, &dfd, base, sizeof(base)) != 0) return -1;
    int fd = openat(dfd, base, O_WRONLY | O_CREAT | O_EXCL | O_NOFOLLOW | O_CLOEXEC, 0600);
    int rc = -1;
    if (fd >= 0) {
        ssize_t w = write(fd, data, len);
        if (w == (ssize_t)len && fchmod(fd, 0600) == 0 && fsync(fd) == 0) rc = 0;
        close(fd);
        if (rc != 0) unlinkat(dfd, base, 0);
    }
    close(dfd);
    return rc;
}

int bf_fs_read_and_delete_handoff(const char *path_utf8, void *out, size_t cap, size_t *out_len) {
    int dfd = -1; char base[128];
    if (out_len) *out_len = 0;
    if (open_parent_checked(path_utf8, &dfd, base, sizeof(base)) != 0) return -1;
    int fd = openat(dfd, base, O_RDONLY | O_NOFOLLOW | O_CLOEXEC);
    int rc = -1;
    if (fd >= 0) {
        struct stat st;
        if (fstat(fd, &st) == 0 && S_ISREG(st.st_mode) && st.st_uid == geteuid() &&
            (st.st_mode & 0077) == 0 && st.st_size >= 0 && (size_t)st.st_size <= cap) {
            ssize_t r = read(fd, out, (size_t)st.st_size);
            if (r == st.st_size) { if (out_len) *out_len = (size_t)r; rc = 0; }
        }
        close(fd);
        unlinkat(dfd, base, 0);
    }
    close(dfd);
    return rc;
}

int bf_fs_write_session_atomic(const char *path_utf8, const void *data, size_t len) {
    int dfd = -1; char base[128], tmp[144];
    if (open_parent_checked(path_utf8, &dfd, base, sizeof(base)) != 0) return -1;
    snprintf(tmp, sizeof(tmp), ".%s.tmp.%d", base, (int)getpid());
    int fd = openat(dfd, tmp, O_WRONLY | O_CREAT | O_EXCL | O_NOFOLLOW | O_CLOEXEC, 0600);
    int rc = -1;
    if (fd >= 0) {
        if (write(fd, data, len) == (ssize_t)len && fchmod(fd, 0600) == 0 && fsync(fd) == 0) rc = 0;
        close(fd);
        if (rc == 0 && renameat(dfd, tmp, dfd, base) != 0) rc = -1;
        if (rc != 0) unlinkat(dfd, tmp, 0);
    }
    close(dfd);
    return rc;
}

static int find_handoff_in_dir(const char *override_dir, uint32_t want_pid, char *out, size_t cap) {
    char rdir[256];
    const char *ov = (override_dir && override_dir[0]) ? override_dir : getenv("BF_MSF_RUNTIME_DIR");
    uint32_t pid = want_pid ? want_pid : (uint32_t)getpid();
    if (bf_fs_pick_linux_runtime_dir(ov, getenv("XDG_RUNTIME_DIR"), getenv("HOME"),
                                     (uint32_t)geteuid(), pid, rdir, sizeof(rdir)) != 0) return -1;
    int dfd = open(rdir, O_RDONLY | O_DIRECTORY | O_NOFOLLOW | O_CLOEXEC);
    if (dfd < 0) return -1;
    DIR *dp = fdopendir(dfd);
    if (!dp) { close(dfd); return -1; }
    char pfx[64]; snprintf(pfx, sizeof(pfx), "handoff-%u-", (unsigned)pid);
    size_t plen = strlen(pfx); int rc = -1; struct dirent *de;
    while ((de = readdir(dp)) != NULL) {
        size_t nl = strlen(de->d_name);
        if (nl > plen + 5 && strncmp(de->d_name, pfx, plen) == 0 && strcmp(de->d_name + nl - 5, ".json") == 0) {
            if ((size_t)snprintf(out, cap, "%s/%s", rdir, de->d_name) < cap) rc = 0;
            break;
        }
    }
    closedir(dp);
    return rc;
}

int bf_linux_find_handoff_for_self(char *out, size_t cap) {
    return find_handoff_in_dir(NULL, 0u, out, cap);
}

int bf_fs_remove_file(const char *path_utf8) {
    int dfd = -1; char base[128];
    if (open_parent_checked(path_utf8, &dfd, base, sizeof(base)) != 0) return -1;
    int rc = unlinkat(dfd, base, 0) == 0 ? 0 : -1;
    close(dfd);
    return rc;
}

int bf_fs_read_delete_for_pid(const char *runtime_dir, uint32_t pid, char *buf, size_t cap, size_t *out_len) {
    char hp[512];
    if (find_handoff_in_dir(runtime_dir, pid, hp, sizeof(hp)) != 0) return -1;
    return bf_fs_read_and_delete_handoff(hp, buf, cap, out_len);
}
#endif
