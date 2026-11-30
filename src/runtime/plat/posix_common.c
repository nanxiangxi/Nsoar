/* ============================================================================
 * Nsoar 平台桩 —— POSIX / 通用（BSD、illumos、AIX 等）
 *
 * 这些平台与 Linux 的差异在**系统调用号**与部分 ABI 细节，但等待原语都
 * 遵循 POSIX 语义。这里用 pthread 条件变量作为可移植实现（所有 Unix 都有）
 * ——保证「能编译、语义正确」。
 * 性能优化（换成各自的内核等待原语，如 FreeBSD 的 _umtx_op）是后续独立一步。
 *
 * 为什么用固定槽表而不是每槽一个 condvar：Nsoar 的等待点是裸 8 字节槽，
 * 没有配套对象可以挂 condvar。按地址哈希到 256 个槽，用序号区分唤醒。
 * ============================================================================ */

#include <stdint.h>
#include <time.h>
#include <pthread.h>
#include <unistd.h>
#include <errno.h>

#define NSLOT 256

static pthread_mutex_t g_mtx = PTHREAD_MUTEX_INITIALIZER;
static pthread_cond_t g_cond[NSLOT];
static int g_init = 0;
static long g_seq[NSLOT];

static int slot_of(void *addr) {
    return (int)(((uintptr_t)addr >> 3) & (NSLOT - 1));
}

static void ensure_init(void) {
    if (g_init) {
        return;
    }
    pthread_mutex_lock(&g_mtx);
    if (!g_init) {
        for (int i = 0; i < NSLOT; i++) {
            pthread_cond_init(&g_cond[i], 0);
        }
        g_init = 1;
    }
    pthread_mutex_unlock(&g_mtx);
}

long long nsoar_plat_sleep(long long ms) {
    if (ms <= 0) {
        return 0;
    }
    struct timespec ts;
    ts.tv_sec = ms / 1000;
    ts.tv_nsec = (ms % 1000) * 1000000L;
    while (nanosleep(&ts, &ts) == -1 && errno == EINTR) {
    }
    return 0;
}

long long nsoar_plat_cpu_count(void) {
    long c = sysconf(_SC_NPROCESSORS_ONLN);
    return c > 0 ? c : 1;
}

long long nsoar_plat_tid(void) {
    return (long)(uintptr_t)pthread_self();
}

/* ---- 等待原语 -------------------------------------------------------------
 *
 * 契约与 Linux futex 桩一致（runtime/nsr/lock.nsr、sched.nsr 只依赖这些）：
 *   wait(addr, expect)   —— 当 *(long*)addr == expect 时阻塞，直到被 wake 或
 *                           该值被改写；返回 1。
 *   wait_timeout(...)    —— 同上，最多等 ms 毫秒；返回 1 = 被唤醒/值已变，
 *                           0 = 超时。
 *   wake(addr, n)        —— 唤醒该地址上最多 n 个等待者（n <= 0 为全部）。
 *
 * 实现：地址哈希到固定槽，每槽一把共享 mutex + 一个 condvar + 一个序号。
 * 之所以还要序号：唤醒方可能在没有改值的情况下广播（例如锁状态的过渡），
 * 只比较 addr 的值会漏掉这类唤醒。序号只增不减，wait 进入时快照，
 * 变化即视为「该醒了」。
 *
 * 注意 pthread_cond_wait 释放/重取的是**槽 mutex**，不是调用方的锁；这与
 * futex 完全一致——调用方自己对数据结构的保护不经过这里。
 * ------------------------------------------------------------------------- */

long long nsoar_plat_wait(void *addr, long long expect) {
    ensure_init();
    int s = slot_of(addr);
    pthread_mutex_lock(&g_mtx);
    long seen = g_seq[s];
    while (*(volatile long *)addr == expect && g_seq[s] == seen) {
        pthread_cond_wait(&g_cond[s], &g_mtx);
    }
    pthread_mutex_unlock(&g_mtx);
    return 1;
}

long long nsoar_plat_wait_timeout(void *addr, long long expect, long long ms) {
    if (ms <= 0) {
        return nsoar_plat_wait(addr, expect);
    }
    ensure_init();
    int s = slot_of(addr);
    struct timespec ts;
    clock_gettime(CLOCK_REALTIME, &ts);
    ts.tv_sec += ms / 1000;
    ts.tv_nsec += (ms % 1000) * 1000000L;
    if (ts.tv_nsec >= 1000000000L) {
        ts.tv_sec += 1;
        ts.tv_nsec -= 1000000000L;
    }
    pthread_mutex_lock(&g_mtx);
    long seen = g_seq[s];
    while (*(volatile long *)addr == expect && g_seq[s] == seen) {
        if (pthread_cond_timedwait(&g_cond[s], &g_mtx, &ts) == ETIMEDOUT) {
            break;
        }
    }
    int woken = (*(volatile long *)addr != expect) || (g_seq[s] != seen);
    pthread_mutex_unlock(&g_mtx);
    return woken;
}

void nsoar_plat_wake(void *addr, long long n) {
    ensure_init();
    int s = slot_of(addr);
    pthread_mutex_lock(&g_mtx);
    g_seq[s] += 1;
    if (n <= 0) {
        pthread_cond_broadcast(&g_cond[s]);
    } else {
        for (long i = 0; i < n; i++) {
            pthread_cond_signal(&g_cond[s]);
        }
    }
    pthread_mutex_unlock(&g_mtx);
}

/* futex 兼容入口（供将来直接调用；返回 0 = 成功，-1 = 失败）。 */
long long nsoar_plat_futex(void *addr, long long op, long long val, long long timeout_ms) {
    if (op == 0) {
        if (timeout_ms < 0) {
            nsoar_plat_wait(addr, val);
            return 0;
        }
        return nsoar_plat_wait_timeout(addr, val, timeout_ms) ? 0 : -1;
    }
    nsoar_plat_wake(addr, val);
    return 0;
}
