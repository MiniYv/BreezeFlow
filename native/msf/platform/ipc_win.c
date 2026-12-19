#include <stdint.h>
#include <stddef.h>
#include "bf_msf_platform.h"

#ifdef _WIN32
#define WINAPI __stdcall
#define DLLIMP __declspec(dllimport)
typedef unsigned short WCHAR;
typedef unsigned long DWORD;
typedef int BOOL;
typedef void *HANDLE;
typedef struct { DWORD nLength; void *lpSecurityDescriptor; BOOL bInheritHandle; } SECURITY_ATTRIBUTES;
typedef struct { SECURITY_ATTRIBUTES sa; void *tok_buf; void *acl_buf; uint8_t sd[64]; void *user_sid; } BfWinSecBuf;

extern int  bf_win_utf8_to_wide(const char *s, WCHAR *out, int cap);
extern int  bf_win_build_user_sa(BfWinSecBuf *b, int inheritable_ace);
extern void bf_win_free_user_sa(BfWinSecBuf *b);

DLLIMP HANDLE WINAPI GetProcessHeap(void);
DLLIMP void *WINAPI HeapAlloc(HANDLE, DWORD, size_t);
DLLIMP BOOL WINAPI HeapFree(HANDLE, DWORD, void *);
DLLIMP HANDLE WINAPI CreateNamedPipeW(const WCHAR *, DWORD, DWORD, DWORD, DWORD, DWORD, DWORD, SECURITY_ATTRIBUTES *);
DLLIMP BOOL WINAPI ConnectNamedPipe(HANDLE, void *);
DLLIMP BOOL WINAPI DisconnectNamedPipe(HANDLE);
DLLIMP HANDLE WINAPI CreateFileW(const WCHAR *, DWORD, DWORD, void *, DWORD, DWORD, HANDLE);
DLLIMP BOOL WINAPI ReadFile(HANDLE, void *, DWORD, DWORD *, void *);
DLLIMP BOOL WINAPI WriteFile(HANDLE, const void *, DWORD, DWORD *, void *);
DLLIMP BOOL WINAPI FlushFileBuffers(HANDLE);
DLLIMP BOOL WINAPI PeekNamedPipe(HANDLE, void *, DWORD, DWORD *, DWORD *, DWORD *);
DLLIMP BOOL WINAPI CloseHandle(HANDLE);
DLLIMP DWORD WINAPI GetLastError(void);
DLLIMP void WINAPI Sleep(DWORD);

#define BF_INVALID_HANDLE ((HANDLE)(intptr_t)-1)

/*
 * Creates a Named Pipe instance restricted to the current user's SID DACL with
 * PIPE_REJECT_REMOTE_CLIENTS. first_instance=1 enforces FILE_FLAG_FIRST_PIPE_INSTANCE
 * to prevent pipe squatting.
 */
HANDLE bf_win_create_pipe_instance(const char *name_utf8, int first_instance) {
    WCHAR *w = HeapAlloc(GetProcessHeap(), 8u, 512 * sizeof(WCHAR));
    BfWinSecBuf sb; HANDLE h = BF_INVALID_HANDLE;
    if (!w || bf_win_utf8_to_wide(name_utf8, w, 512) != 0 || bf_win_build_user_sa(&sb, 0) != 0) {
        if (w) HeapFree(GetProcessHeap(), 0, w);
        return h;
    }
    DWORD open_mode = 0x00000003u | (first_instance ? 0x00080000u : 0u);
    DWORD pipe_mode = 0x00000000u | 0x00000008u; /* PIPE_TYPE_BYTE | PIPE_REJECT_REMOTE_CLIENTS */
    h = CreateNamedPipeW(w, open_mode, pipe_mode, 5u, 65536u, 65536u, 0u, &sb.sa);
    bf_win_free_user_sa(&sb);
    HeapFree(GetProcessHeap(), 0, w);
    return h;
}

int bf_ipc_listen_open(const char *endpoint, int first_instance, uint64_t *out_listener) {
    HANDLE h = bf_win_create_pipe_instance(endpoint, first_instance);
    if (h == BF_INVALID_HANDLE) return -1;
    *out_listener = (uint64_t)(uintptr_t)h;
    return 0;
}

int bf_ipc_accept_conn(const char *endpoint, uint64_t *listener_inout, uint64_t *out_conn) {
    HANDLE h = (HANDLE)(uintptr_t)(*listener_inout);
    if (!h || h == BF_INVALID_HANDLE) {
        h = bf_win_create_pipe_instance(endpoint, 0);
        if (h == BF_INVALID_HANDLE) return -1;
        *listener_inout = (uint64_t)(uintptr_t)h;
    }
    BOOL ok = ConnectNamedPipe(h, NULL);
    if (!ok && GetLastError() != 535u /* ERROR_PIPE_CONNECTED */) return -1;
    HANDLE next = bf_win_create_pipe_instance(endpoint, 0);
    *listener_inout = (next == BF_INVALID_HANDLE) ? 0u : (uint64_t)(uintptr_t)next;
    *out_conn = (uint64_t)(uintptr_t)h;
    return 1;
}

void bf_ipc_wake_accept(const char *endpoint) {
    WCHAR *w = HeapAlloc(GetProcessHeap(), 8u, 512 * sizeof(WCHAR));
    if (!w) return;
    if (bf_win_utf8_to_wide(endpoint, w, 512) == 0) {
        HANDLE c = CreateFileW(w, 0xC0000000u, 0, NULL, 3u, 0, NULL);
        if (c != BF_INVALID_HANDLE) CloseHandle(c);
    }
    HeapFree(GetProcessHeap(), 0, w);
}

int bf_ipc_poll_readable(uint64_t conn, uint32_t timeout_ms) {
    HANDLE h = (HANDLE)(uintptr_t)conn;
    if (!h || h == BF_INVALID_HANDLE) return -1;
    uint32_t waited = 0u;
    for (;;) {
        DWORD avail = 0u;
        if (!PeekNamedPipe(h, NULL, 0, NULL, &avail, NULL)) return -1;
        if (avail > 0u) return 1;
        if (waited >= timeout_ms) return 0;
        DWORD step = (timeout_ms - waited > 10u) ? 10u : (DWORD)(timeout_ms - waited);
        Sleep(step);
        waited += step;
    }
}

int bf_ipc_read_exact(uint64_t conn, uint8_t *buf, size_t len, const uint32_t *stop_flag) {
    HANDLE h = (HANDLE)(uintptr_t)conn;
    size_t off = 0u;
    while (off < len) {
        if (stop_flag && BF_ATOMIC_LOAD_U32(stop_flag) != 0u) return -2;
        int pr = bf_ipc_poll_readable(conn, 20u);
        if (pr < 0) return -1;
        if (pr == 0) continue;
        DWORD nr = 0u;
        DWORD want = (len - off > 65536u) ? 65536u : (DWORD)(len - off);
        if (!ReadFile(h, buf + off, want, &nr, NULL) || nr == 0u) return -1;
        off += (size_t)nr;
    }
    return 0;
}

int bf_ipc_write_all(uint64_t conn, const uint8_t *buf, size_t len) {
    HANDLE h = (HANDLE)(uintptr_t)conn;
    if (!h || h == BF_INVALID_HANDLE) return -1;
    size_t off = 0u;
    while (off < len) {
        DWORD nw = 0u;
        DWORD chunk = (len - off > 65536u) ? 65536u : (DWORD)(len - off);
        if (!WriteFile(h, buf + off, chunk, &nw, NULL) || nw == 0u) return -1;
        off += (size_t)nw;
    }
    return 0;
}

void bf_ipc_flush(uint64_t conn) {
    HANDLE h = (HANDLE)(uintptr_t)conn;
    if (h && h != BF_INVALID_HANDLE) FlushFileBuffers(h);
}

void bf_ipc_close_raw(uint64_t conn) {
    HANDLE h = (HANDLE)(uintptr_t)conn;
    if (h && h != BF_INVALID_HANDLE) { DisconnectNamedPipe(h); CloseHandle(h); }
}

void bf_ipc_close_listener(uint64_t listener) {
    HANDLE h = (HANDLE)(uintptr_t)listener;
    if (h && h != BF_INVALID_HANDLE) CloseHandle(h);
}

int bf_win_ipc_write(void *c, uint64_t conn_id, const uint8_t *data, size_t len) {
    (void)c;
    return bf_ipc_write_all(conn_id, data, len);
}

void bf_win_ipc_close(void *c, uint64_t conn_id) {
    (void)c;
    bf_ipc_close_raw(conn_id);
}
#endif
