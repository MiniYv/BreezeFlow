#ifdef __linux__
#define _GNU_SOURCE
#include <errno.h>
#include <fcntl.h>
#include <poll.h>
#include <pthread.h>
#include <stdint.h>
#include <string.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/un.h>
#include <unistd.h>
#include "bf_msf_platform.h"

static pthread_mutex_t g_umask_mu = PTHREAD_MUTEX_INITIALIZER;

/*
 * Binds an AF_UNIX stream socket with O_NOFOLLOW parent ownership verification,
 * sun_path <= 107B validation, umask(0177) + fchmodat(0600), and SO_PEERCRED on accept.
 */
int bf_linux_bind_uds(const char *path) {
    size_t plen = strlen(path);
    if (plen == 0 || plen > 107u) return -1;
    const char *sl = strrchr(path, '/'); if (!sl || sl[1] == '\0') return -1;
    char dir[128]; size_t dlen = (size_t)(sl - path);
    if (dlen >= sizeof(dir)) return -1;
    memcpy(dir, path, dlen); dir[dlen] = '\0';
    int dfd = open(dir, O_RDONLY | O_DIRECTORY | O_NOFOLLOW | O_CLOEXEC);
    if (dfd < 0) return -1;
    struct stat st;
    if (fstat(dfd, &st) != 0 || !S_ISDIR(st.st_mode) || st.st_uid != geteuid()) { close(dfd); return -1; }
    if (fstatat(dfd, sl + 1, &st, AT_SYMLINK_NOFOLLOW) == 0 && S_ISSOCK(st.st_mode) && st.st_uid == geteuid()) {
        unlinkat(dfd, sl + 1, 0);
    }
    int fd = socket(AF_UNIX, SOCK_STREAM | SOCK_CLOEXEC, 0);
    if (fd < 0) { close(dfd); return -1; }
    struct sockaddr_un addr; memset(&addr, 0, sizeof(addr));
    addr.sun_family = AF_UNIX; memcpy(addr.sun_path, path, plen + 1);
    pthread_mutex_lock(&g_umask_mu);
    mode_t old_um = umask(0177);
    int brc = bind(fd, (struct sockaddr *)&addr, sizeof(addr));
    umask(old_um);
    pthread_mutex_unlock(&g_umask_mu);
    if (brc != 0 || fchmodat(dfd, sl + 1, 0600, 0) != 0 || listen(fd, 8) != 0) {
        close(fd); close(dfd); return -1;
    }
    close(dfd);
    return fd;
}

int bf_linux_accept_uds(int listen_fd) {
    int cfd = accept4(listen_fd, NULL, NULL, SOCK_CLOEXEC);
    if (cfd < 0) return -1;
    struct ucred cred; socklen_t clen = sizeof(cred);
    if (getsockopt(cfd, SOL_SOCKET, SO_PEERCRED, &cred, &clen) != 0 || cred.uid != geteuid()) {
        close(cfd); return -1;
    }
    return cfd;
}

int bf_ipc_listen_open(const char *endpoint, int first_instance, uint64_t *out_listener) {
    (void)first_instance;
    int fd = bf_linux_bind_uds(endpoint);
    if (fd < 0) return -1;
    *out_listener = (uint64_t)(fd + 1);
    return 0;
}

int bf_ipc_accept_conn(const char *endpoint, uint64_t *listener_inout, uint64_t *out_conn) {
    (void)endpoint;
    if (*listener_inout == 0u) return -1;
    int lfd = (int)(*listener_inout - 1u);
    struct pollfd p = { lfd, POLLIN, 0 };
    int r = poll(&p, 1, 50);
    if (r == 0) return 0;
    if (r < 0) return (errno == EINTR) ? 0 : -1;
    int cfd = bf_linux_accept_uds(lfd);
    if (cfd < 0) return 0;
    *out_conn = (uint64_t)(cfd + 1);
    return 1;
}

void bf_ipc_wake_accept(const char *endpoint) { (void)endpoint; }

int bf_ipc_poll_readable(uint64_t conn, uint32_t timeout_ms) {
    if (conn == 0u) return -1;
    int fd = (int)(conn - 1u);
    struct pollfd p = { fd, POLLIN, 0 };
    int r = poll(&p, 1, (int)timeout_ms);
    if (r < 0) return (errno == EINTR) ? 0 : -1;
    if (r == 0) return 0;
    if ((p.revents & (POLLERR | POLLNVAL)) != 0) return -1;
    return 1;
}

int bf_ipc_read_exact(uint64_t conn, uint8_t *buf, size_t len, const uint32_t *stop_flag) {
    if (conn == 0u) return -1;
    int fd = (int)(conn - 1u);
    size_t off = 0u;
    while (off < len) {
        if (stop_flag && BF_ATOMIC_LOAD_U32(stop_flag) != 0u) return -2;
        int pr = bf_ipc_poll_readable(conn, 20u);
        if (pr < 0) return -1;
        if (pr == 0) continue;
        ssize_t r = recv(fd, buf + off, len - off, 0);
        if (r < 0) { if (errno == EINTR) continue; return -1; }
        if (r == 0) return -1;
        off += (size_t)r;
    }
    return 0;
}

int bf_ipc_write_all(uint64_t conn, const uint8_t *buf, size_t len) {
    if (conn == 0u) return -1;
    int fd = (int)(conn - 1u);
    size_t off = 0u;
    while (off < len) {
        ssize_t w = send(fd, buf + off, len - off, MSG_NOSIGNAL);
        if (w <= 0) return -1;
        off += (size_t)w;
    }
    return 0;
}

void bf_ipc_flush(uint64_t conn) { (void)conn; }
void bf_ipc_close_raw(uint64_t conn) { if (conn) close((int)(conn - 1u)); }
void bf_ipc_close_listener(uint64_t listener) { if (listener) close((int)(listener - 1u)); }

int bf_linux_ipc_write(void *c, uint64_t conn_id, const uint8_t *data, size_t len) {
    (void)c;
    return bf_ipc_write_all(conn_id, data, len);
}

void bf_linux_ipc_close(void *c, uint64_t conn_id) {
    (void)c;
    bf_ipc_close_raw(conn_id);
}
#endif
