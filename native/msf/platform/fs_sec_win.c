#ifndef _GNU_SOURCE
#define _GNU_SOURCE
#endif
#include <stdint.h>
#include <stddef.h>
#include "bf_msf_platform.h"

#ifdef _WIN32
#define WINAPI __stdcall
#define DLLIMP __declspec(dllimport)
typedef unsigned short WCHAR;
typedef unsigned long DWORD;
typedef unsigned short WORD;
typedef unsigned char BYTE;
typedef int BOOL;
typedef long LONG;
typedef void *HANDLE;
typedef struct { DWORD nLength; void *lpSecurityDescriptor; BOOL bInheritHandle; } SECURITY_ATTRIBUTES;
typedef struct { DWORD dwFileAttributes; DWORD ft[6]; DWORD v; DWORD szH; DWORD szL; DWORD links; DWORD idxH; DWORD idxL; } BY_HANDLE_FILE_INFORMATION;
typedef struct { void *Sid; DWORD Attributes; } SID_AND_ATTRIBUTES;
typedef struct { SID_AND_ATTRIBUTES User; } TOKEN_USER;

DLLIMP HANDLE WINAPI GetCurrentProcess(void);
DLLIMP HANDLE WINAPI GetProcessHeap(void);
DLLIMP void *WINAPI HeapAlloc(HANDLE, DWORD, size_t);
DLLIMP BOOL WINAPI HeapFree(HANDLE, DWORD, void *);
DLLIMP void *WINAPI LocalFree(void *);
DLLIMP BOOL WINAPI CloseHandle(HANDLE);
DLLIMP DWORD WINAPI GetLastError(void);
DLLIMP DWORD WINAPI GetCurrentProcessId(void);
DLLIMP int WINAPI MultiByteToWideChar(DWORD, DWORD, const char *, int, WCHAR *, int);
DLLIMP BOOL WINAPI CreateDirectoryW(const WCHAR *, SECURITY_ATTRIBUTES *);
DLLIMP HANDLE WINAPI CreateFileW(const WCHAR *, DWORD, DWORD, SECURITY_ATTRIBUTES *, DWORD, DWORD, HANDLE);
DLLIMP BOOL WINAPI ReadFile(HANDLE, void *, DWORD, DWORD *, void *);
DLLIMP BOOL WINAPI WriteFile(HANDLE, const void *, DWORD, DWORD *, void *);
DLLIMP BOOL WINAPI FlushFileBuffers(HANDLE);
DLLIMP BOOL WINAPI DeleteFileW(const WCHAR *);
DLLIMP BOOL WINAPI MoveFileExW(const WCHAR *, const WCHAR *, DWORD);
DLLIMP BOOL WINAPI GetFileInformationByHandle(HANDLE, BY_HANDLE_FILE_INFORMATION *);
DLLIMP DWORD WINAPI GetEnvironmentVariableW(const WCHAR *, WCHAR *, DWORD);
DLLIMP BOOL WINAPI OpenProcessToken(HANDLE, DWORD, HANDLE *);
DLLIMP BOOL WINAPI GetTokenInformation(HANDLE, DWORD, void *, DWORD, DWORD *);
DLLIMP DWORD WINAPI GetLengthSid(void *);
DLLIMP BOOL WINAPI InitializeAcl(void *, DWORD, DWORD);
DLLIMP BOOL WINAPI AddAccessAllowedAceEx(void *, DWORD, DWORD, DWORD, void *);
DLLIMP BOOL WINAPI InitializeSecurityDescriptor(void *, DWORD);
DLLIMP BOOL WINAPI SetSecurityDescriptorDacl(void *, BOOL, void *, BOOL);
DLLIMP DWORD WINAPI GetSecurityInfo(HANDLE, DWORD, DWORD, void **, void **, void **, void **, void **);
DLLIMP DWORD WINAPI SetSecurityInfo(HANDLE, DWORD, DWORD, void *, void *, void *, void *);
DLLIMP BOOL WINAPI EqualSid(void *, void *);

#define INVALID_H ((HANDLE)(intptr_t)-1)
#define GENERIC_READ 0x80000000u
#define GENERIC_WRITE 0x40000000u
#define GENERIC_ALL 0x10000000u
#define READ_CONTROL 0x00020000u
#define WRITE_DAC 0x00040000u
#define CREATE_NEW 1u
#define CREATE_ALWAYS 2u
#define OPEN_EXISTING 3u
#define ATTR_REPARSE 0x00000400u
#define ATTR_DIR 0x00000010u
#define FLAG_REPARSE 0x00200000u
#define FLAG_BACKUP 0x02000000u
#define MOVE_REPLACE 1u
#define MOVE_WT 8u
#define ERR_EXISTS 183u

typedef struct BfWinSecBuf {
    SECURITY_ATTRIBUTES sa;
    void *tok_buf;
    void *acl_buf;
    uint8_t sd[64];
    void *user_sid;
} BfWinSecBuf;

int bf_win_utf8_to_wide(const char *s, WCHAR *out, int cap) {
    int n = MultiByteToWideChar(65001u, 0, s, -1, out, cap);
    return (n > 0 && n <= cap) ? 0 : -1;
}

int bf_win_build_user_sa(BfWinSecBuf *b, int inheritable_ace) {
    HANDLE tok = NULL; DWORD need = 0;
    for (size_t i = 0; i < sizeof(*b); ++i) ((uint8_t *)b)[i] = 0;
    if (!OpenProcessToken(GetCurrentProcess(), 0x0008u, &tok)) return -1;
    GetTokenInformation(tok, 1u, NULL, 0, &need);
    b->tok_buf = need ? HeapAlloc(GetProcessHeap(), 8u, need) : NULL;
    if (!b->tok_buf || !GetTokenInformation(tok, 1u, b->tok_buf, need, &need)) {
        CloseHandle(tok); if (b->tok_buf) HeapFree(GetProcessHeap(), 0, b->tok_buf); return -1;
    }
    CloseHandle(tok);
    b->user_sid = ((TOKEN_USER *)b->tok_buf)->User.Sid;
    DWORD acl_sz = (8u + 8u + GetLengthSid(b->user_sid) + 3u) & ~3u;
    b->acl_buf = HeapAlloc(GetProcessHeap(), 8u, acl_sz);
    DWORD ace_flags = inheritable_ace ? 0x03u : 0u; /* OBJECT_INHERIT | CONTAINER_INHERIT */
    if (!b->acl_buf || !InitializeAcl(b->acl_buf, acl_sz, 2u) ||
        !AddAccessAllowedAceEx(b->acl_buf, 2u, ace_flags, GENERIC_ALL, b->user_sid) ||
        !InitializeSecurityDescriptor(b->sd, 1u) ||
        !SetSecurityDescriptorDacl(b->sd, 1, b->acl_buf, 0)) {
        if (b->acl_buf) HeapFree(GetProcessHeap(), 0, b->acl_buf);
        HeapFree(GetProcessHeap(), 0, b->tok_buf); return -1;
    }
    b->sa.nLength = (DWORD)sizeof(SECURITY_ATTRIBUTES);
    b->sa.lpSecurityDescriptor = b->sd;
    b->sa.bInheritHandle = 0;
    return 0;
}

void bf_win_free_user_sa(BfWinSecBuf *b) {
    if (b->acl_buf) HeapFree(GetProcessHeap(), 0, b->acl_buf);
    if (b->tok_buf) HeapFree(GetProcessHeap(), 0, b->tok_buf);
    b->acl_buf = b->tok_buf = b->user_sid = NULL;
}

static int verify_handle_owner_and_type(HANDLE h, void *user_sid, int want_dir) {
    BY_HANDLE_FILE_INFORMATION fi;
    void *owner = NULL, *sd_tmp = NULL;
    if (!GetFileInformationByHandle(h, &fi)) return -1;
    if (fi.dwFileAttributes & ATTR_REPARSE) return -2;
    if (want_dir && !(fi.dwFileAttributes & ATTR_DIR)) return -3;
    if (!want_dir && (fi.dwFileAttributes & ATTR_DIR)) return -4;
    if (GetSecurityInfo(h, 1u, 1u, &owner, NULL, NULL, NULL, &sd_tmp) != 0) return -5;
    int eq = (owner && EqualSid(owner, user_sid)) ? 0 : -6;
    if (sd_tmp) LocalFree(sd_tmp);
    return eq;
}

int bf_fs_ensure_dir(const char *dir_utf8) {
    WCHAR *w = HeapAlloc(GetProcessHeap(), 8u, 1024 * sizeof(WCHAR));
    BfWinSecBuf sb;
    if (!w || bf_win_utf8_to_wide(dir_utf8, w, 1024) != 0) { if (w) HeapFree(GetProcessHeap(), 0, w); return -1; }
    if (bf_win_build_user_sa(&sb, 1) != 0) { HeapFree(GetProcessHeap(), 0, w); return -1; }
    for (int i = 0; w[i]; ++i) {
        if ((w[i] == L'\\' || w[i] == L'/') && i > 2) {
            WCHAR saved = w[i]; w[i] = 0;
            if (!CreateDirectoryW(w, &sb.sa) && GetLastError() != ERR_EXISTS) {
                w[i] = saved; bf_win_free_user_sa(&sb); HeapFree(GetProcessHeap(), 0, w); return -1;
            }
            w[i] = saved;
        }
    }
    int rc = 0;
    if (!CreateDirectoryW(w, &sb.sa) && GetLastError() != ERR_EXISTS) rc = -1;
    if (rc == 0) {
        HANDLE h = CreateFileW(w, READ_CONTROL | WRITE_DAC, 0, NULL, OPEN_EXISTING, FLAG_REPARSE | FLAG_BACKUP, NULL);
        if (h == INVALID_H) rc = -1;
        else {
            rc = verify_handle_owner_and_type(h, sb.user_sid, 1);
            /* 0x80000004 = PROTECTED_DACL_SECURITY_INFORMATION | DACL_SECURITY_INFORMATION */
            if (rc == 0 && SetSecurityInfo(h, 1u, 0x80000004u, NULL, NULL, sb.acl_buf, NULL) != 0) rc = -1;
            CloseHandle(h);
        }
    }
    bf_win_free_user_sa(&sb); HeapFree(GetProcessHeap(), 0, w); return rc;
}

int bf_fs_write_handoff_excl(const char *path_utf8, const void *data, size_t len) {
    WCHAR *w = HeapAlloc(GetProcessHeap(), 8u, 1024 * sizeof(WCHAR));
    BfWinSecBuf sb; DWORD nw = 0; int rc = -1;
    if (!w || bf_win_utf8_to_wide(path_utf8, w, 1024) != 0 || bf_win_build_user_sa(&sb, 0) != 0) {
        if (w) HeapFree(GetProcessHeap(), 0, w); return -1;
    }
    HANDLE h = CreateFileW(w, GENERIC_WRITE | WRITE_DAC, 0, &sb.sa, CREATE_NEW, FLAG_REPARSE, NULL);
    if (h != INVALID_H) {
        if (SetSecurityInfo(h, 1u, 0x80000004u, NULL, NULL, sb.acl_buf, NULL) == 0 &&
            WriteFile(h, data, (DWORD)len, &nw, NULL) && nw == (DWORD)len && FlushFileBuffers(h)) rc = 0;
        CloseHandle(h);
        if (rc != 0) DeleteFileW(w);
    }
    bf_win_free_user_sa(&sb); HeapFree(GetProcessHeap(), 0, w); return rc;
}

int bf_fs_read_and_delete_handoff(const char *path_utf8, void *out, size_t cap, size_t *out_len) {
    WCHAR *w = HeapAlloc(GetProcessHeap(), 8u, 1024 * sizeof(WCHAR));
    BfWinSecBuf sb; DWORD nr = 0; int rc = -1;
    if (out_len) *out_len = 0;
    if (!w || bf_win_utf8_to_wide(path_utf8, w, 1024) != 0 || bf_win_build_user_sa(&sb, 0) != 0) {
        if (w) HeapFree(GetProcessHeap(), 0, w); return -1;
    }
    HANDLE h = CreateFileW(w, GENERIC_READ | READ_CONTROL, 0, NULL, OPEN_EXISTING, FLAG_REPARSE, NULL);
    if (h != INVALID_H) {
        BY_HANDLE_FILE_INFORMATION fi;
        if (verify_handle_owner_and_type(h, sb.user_sid, 0) == 0 &&
            GetFileInformationByHandle(h, &fi) && fi.szH == 0 && fi.szL <= cap &&
            ReadFile(h, out, fi.szL, &nr, NULL) && nr == fi.szL) {
            if (out_len) *out_len = (size_t)nr;
            rc = 0;
        }
        CloseHandle(h);
        DeleteFileW(w);
    }
    bf_win_free_user_sa(&sb); HeapFree(GetProcessHeap(), 0, w); return rc;
}

int bf_fs_write_session_atomic(const char *path_utf8, const void *data, size_t len) {
    char *tmp = HeapAlloc(GetProcessHeap(), 8u, 1024);
    WCHAR *wt = HeapAlloc(GetProcessHeap(), 8u, 1024 * sizeof(WCHAR));
    WCHAR *wp = HeapAlloc(GetProcessHeap(), 8u, 1024 * sizeof(WCHAR));
    BfWinSecBuf sb; DWORD nw = 0; int rc = -1;
    if (!tmp || !wt || !wp) goto done;
    size_t plen = 0; while (path_utf8[plen]) ++plen;
    if (plen + 16 >= 1024) goto done;
    for (size_t i = 0; i < plen; ++i) tmp[i] = path_utf8[i];
    const char *suf = ".tmp";
    for (size_t i = 0; i <= 4; ++i) tmp[plen + i] = suf[i];
    if (bf_win_utf8_to_wide(tmp, wt, 1024) != 0 || bf_win_utf8_to_wide(path_utf8, wp, 1024) != 0) goto done;
    if (bf_win_build_user_sa(&sb, 0) != 0) goto done;
    HANDLE h = CreateFileW(wt, GENERIC_WRITE | WRITE_DAC, 0, &sb.sa, CREATE_ALWAYS, FLAG_REPARSE, NULL);
    if (h != INVALID_H) {
        if (verify_handle_owner_and_type(h, sb.user_sid, 0) == 0 &&
            SetSecurityInfo(h, 1u, 0x80000004u, NULL, NULL, sb.acl_buf, NULL) == 0 &&
            WriteFile(h, data, (DWORD)len, &nw, NULL) && nw == (DWORD)len && FlushFileBuffers(h)) rc = 0;
        CloseHandle(h);
        if (rc == 0 && !MoveFileExW(wt, wp, MOVE_REPLACE | MOVE_WT)) rc = -1;
        if (rc != 0) DeleteFileW(wt);
    }
    bf_win_free_user_sa(&sb);
done:
    if (tmp) HeapFree(GetProcessHeap(), 0, tmp);
    if (wt) HeapFree(GetProcessHeap(), 0, wt);
    if (wp) HeapFree(GetProcessHeap(), 0, wp);
    return rc;
}

typedef struct { DWORD attr; DWORD t[6]; DWORD sh, sl, r0, r1; WCHAR name[260]; WCHAR alt[14]; } FIND_DATAW;
DLLIMP HANDLE WINAPI FindFirstFileW(const WCHAR *, FIND_DATAW *);
DLLIMP BOOL WINAPI FindClose(HANDLE);
DLLIMP int WINAPI WideCharToMultiByte(DWORD, DWORD, const WCHAR *, int, char *, int, const char *, BOOL *);

static int find_handoff_in_dir(const char *override_dir, uint32_t want_pid, char *out, size_t cap) {
    WCHAR *base = HeapAlloc(GetProcessHeap(), 8u, 512 * sizeof(WCHAR));
    WCHAR *pat = HeapAlloc(GetProcessHeap(), 8u, 512 * sizeof(WCHAR));
    FIND_DATAW *fd = HeapAlloc(GetProcessHeap(), 8u, sizeof(FIND_DATAW));
    int rc = -1;
    if (!base || !pat || !fd) goto done;
    DWORD n = 0;
    if (override_dir && override_dir[0]) {
        if (bf_win_utf8_to_wide(override_dir, base, 384) != 0) goto done;
        while (base[n]) ++n;
    } else {
        n = GetEnvironmentVariableW(L"BF_MSF_RUNTIME_DIR", base, 384);
        if (n == 0 || n >= 384) {
            n = GetEnvironmentVariableW(L"LOCALAPPDATA", base, 360);
            if (n == 0 || n >= 360) goto done;
            const WCHAR *sub = L"\\BreezeFlow\\msf";
            for (DWORD i = 0; sub[i]; ++i) base[n++] = sub[i];
            base[n] = 0;
        }
    }
    DWORD pid = want_pid ? (DWORD)want_pid : GetCurrentProcessId(); WCHAR pbuf[16]; int pk = 0;
    do { pbuf[pk++] = (WCHAR)(L'0' + pid % 10u); pid /= 10u; } while (pid);
    DWORD k = 0; for (DWORD i = 0; i < n; ++i) pat[k++] = base[i];
    const WCHAR *hf = L"\\handoff-"; for (int i = 0; hf[i]; ++i) pat[k++] = hf[i];
    while (pk--) pat[k++] = pbuf[pk];
    const WCHAR *wc = L"-*.json"; for (int i = 0; wc[i]; ++i) pat[k++] = wc[i];
    pat[k] = 0;
    HANDLE h = FindFirstFileW(pat, fd);
    if (h != INVALID_H) {
        FindClose(h);
        k = 0; for (DWORD i = 0; i < n; ++i) pat[k++] = base[i];
        pat[k++] = L'\\'; for (int i = 0; fd->name[i] && k < 511; ++i) pat[k++] = fd->name[i];
        pat[k] = 0;
        int u = WideCharToMultiByte(65001u, 0, pat, -1, out, (int)cap, NULL, NULL);
        if (u > 0 && (size_t)u <= cap) rc = 0;
    }
done:
    if (base) HeapFree(GetProcessHeap(), 0, base);
    if (pat) HeapFree(GetProcessHeap(), 0, pat);
    if (fd) HeapFree(GetProcessHeap(), 0, fd);
    return rc;
}

int bf_win_find_handoff_for_self(char *out, size_t cap) {
    return find_handoff_in_dir(NULL, 0u, out, cap);
}

int bf_fs_remove_file(const char *path_utf8) {
    WCHAR *w = HeapAlloc(GetProcessHeap(), 8u, 1024 * sizeof(WCHAR));
    int rc = -1;
    if (w && bf_win_utf8_to_wide(path_utf8, w, 1024) == 0 && DeleteFileW(w)) rc = 0;
    if (w) HeapFree(GetProcessHeap(), 0, w);
    return rc;
}

int bf_fs_read_delete_for_pid(const char *runtime_dir, uint32_t pid, char *buf, size_t cap, size_t *out_len) {
    char *hp = HeapAlloc(GetProcessHeap(), 8u, 512);
    if (!hp) return -1;
    int rc = (find_handoff_in_dir(runtime_dir, pid, hp, 512) == 0)
        ? bf_fs_read_and_delete_handoff(hp, buf, cap, out_len) : -1;
    HeapFree(GetProcessHeap(), 0, hp);
    return rc;
}
#endif
