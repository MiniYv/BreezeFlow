#ifdef __linux__
#define _GNU_SOURCE
#include <pthread.h>
#include <stdint.h>
#include <unistd.h>
#include "bf_msf_platform.h"

static uint32_t g_state = 0u; /* 0=IDLE, 1=RUNNING */
static BfMsfEntryCtx g_entry_ctx;

static int has_type_flag(const char *s) {
    static const char pfx[] = "--type=";
    if (!s) return 0;
    for (int i = 0; i < 7; ++i) if (s[i] != pfx[i]) return 0;
    return 1;
}

static void on_fork_child(void) { BF_ATOMIC_STORE_U32(&g_state, 0u); }

static void *init_thread_proc(void *param) {
    bf_msf_lifecycle_start_async((const BfMsfEntryCtx *)param);
    BF_ATOMIC_STORE_U32(&g_state, 0u);
    return NULL;
}

static int spawn_detached_init(int is_reattach) {
    if (BF_ATOMIC_EXCHANGE_U32(&g_state, 1u) != 0u) return 0;
    g_entry_ctx.self_module = 0u;
    g_entry_ctx.pid = (uint32_t)getpid();
    g_entry_ctx.flags = is_reattach ? BF_ENTRY_FLAG_REATTACH : 0u;
    g_entry_ctx.runtime_dir_override = NULL;
    pthread_attr_t attr;
    if (pthread_attr_init(&attr) != 0) { BF_ATOMIC_STORE_U32(&g_state, 0u); return -1; }
    pthread_attr_setdetachstate(&attr, PTHREAD_CREATE_DETACHED);
    pthread_t tid;
    int rc = pthread_create(&tid, &attr, init_thread_proc, &g_entry_ctx);
    pthread_attr_destroy(&attr);
    if (rc != 0) { BF_ATOMIC_STORE_U32(&g_state, 0u); return -1; }
    return 0;
}

__attribute__((visibility("default")))
int bf_msf_reattach_wake(void) { return spawn_detached_init(1); }

__attribute__((constructor))
static void bf_msf_on_load(int argc, char **argv, char **envp) {
    (void)envp;
#ifdef __GLIBC__
    for (int i = 1; i < argc && argv; ++i) if (has_type_flag(argv[i])) return;
#else
    (void)argc; (void)argv;
#endif
    pthread_atfork(NULL, NULL, on_fork_child);
    (void)spawn_detached_init(0);
}
#endif
