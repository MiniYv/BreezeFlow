#ifdef _WIN32
#include <stdint.h>
#include "bf_msf_platform.h"

#define WINAPI __stdcall
#define DLLIMP __declspec(dllimport)
typedef unsigned long DWORD;
typedef int BOOL;
typedef void *HANDLE;
typedef DWORD (WINAPI *ThreadFn)(void *);
DLLIMP DWORD WINAPI GetCurrentProcessId(void);
DLLIMP BOOL WINAPI DisableThreadLibraryCalls(HANDLE);
DLLIMP HANDLE WINAPI CreateThread(void *, size_t, ThreadFn, void *, DWORD, DWORD *);
DLLIMP BOOL WINAPI CloseHandle(HANDLE);
DLLIMP void WINAPI FreeLibraryAndExitThread(HANDLE, DWORD);

static HANDLE g_self_module = NULL;
static uint32_t g_init_started = 0u;
static uint32_t g_process_exiting = 0u;
static BfMsfEntryCtx g_entry_ctx;

static DWORD WINAPI init_thread_proc(void *param) {
    bf_msf_lifecycle_start_async((const BfMsfEntryCtx *)param);
    return 0;
}

static DWORD WINAPI unload_thread_proc(void *param) {
    (void)param;
    FreeLibraryAndExitThread(g_self_module, 0);
    return 0;
}

void bf_msf_platform_self_unload(void) {
    if (BF_ATOMIC_LOAD_U32(&g_process_exiting) == 0u && g_self_module) {
        HANDLE t = CreateThread(NULL, 0, unload_thread_proc, NULL, 0, NULL);
        if (t) CloseHandle(t);
    }
}

BOOL WINAPI DllMain(HANDLE module, DWORD reason, void *reserved) {
    if (reason == 1u) { /* DLL_PROCESS_ATTACH */
        DisableThreadLibraryCalls(module);
        g_self_module = module;
        if (BF_ATOMIC_EXCHANGE_U32(&g_init_started, 1u) == 0u) {
            g_entry_ctx.self_module = (uintptr_t)module;
            g_entry_ctx.pid = (uint32_t)GetCurrentProcessId();
            g_entry_ctx.flags = 0u;
            g_entry_ctx.runtime_dir_override = NULL;
            HANDLE t = CreateThread(NULL, 0, init_thread_proc, &g_entry_ctx, 0, NULL);
            if (t) CloseHandle(t);
        }
    } else if (reason == 0u) { /* DLL_PROCESS_DETACH */
        if (reserved != NULL) BF_ATOMIC_STORE_U32(&g_process_exiting, 1u);
    }
    return 1;
}
#endif
