/* ============================================================================
 * Nsoar 平台桩 —— macOS / Apple Silicon（aarch64）
 *
 * 职责与 Linux 版一致：睡眠、CPU 计数、线程 id、内核等待队列。
 *
 * macOS 没有 futex。可用的等价物有两档：
 *   ① `__ulock_wait` / `__ulock_wake`（libSystem 私有但 ABI 稳定，
 *      被 libc++ 的 std::atomic::wait 使用）——精确、便宜；
 *   ② `pthread_cond_t`——公开 API，但每把锁要一个 condvar。
 * 这里用 ①：Nsoar 的等待点是裸 8 字节槽，没有配套的 condvar 可用。
 *
 * `__ulock_wait(operation, addr, value, timeout_us)` 的 operation：
 *   UL_COMPARE_AND_WAIT | ULF_NO_ERRNO = 0x01000000 | 0x00000000
 * 返回：0 = 被唤醒，-ETIMEDOUT = 超时，-EINTR = 被信号打断。
 *
 * 线程 id：pthread_mach_thread_np(pthread_self()) 拿 mach thread port，
 * 用作「当前线程的唯一标识」（只用于调度器判断同核，不参与系统调用）。
 * ============================================================================ */

#include <stdint.h>

/* 不依赖系统头（D316）：这些桩要在 sysroot 不完整时也能编译。
 * timespec / errno 值 / mach 函数声明都是稳定的 ABI。 */
struct nsoar_timespec {
    long tv_sec;
    long tv_nsec;
};
#define NSOAR_EINTR 4
#define NSOAR_EALREADY 37

extern int nanosleep(const struct nsoar_timespec *req, struct nsoar_timespec *rem);
extern long sysconf(int name);
extern void *pthread_self(void);
extern unsigned int pthread_mach_thread_np(void *);
extern int *__error(void);
#define errno (*__error())
#define _SC_NPROCESSORS_ONLN 58

/* libSystem 的 ulock 原语（未在公开头文件中声明，但 ABI 自 10.12 起稳定） */
extern int __ulock_wait(uint32_t op, void *addr, uint64_t value, uint32_t timeout_us);
extern int __ulock_wake(uint32_t op, void *addr, uint64_t wake_value);

#define UL_COMPARE_AND_WAIT 1
#define UL_COMPARE_AND_WAIT64 5
#define UL_UNFAIR_LOCK64_SHARED 7
#define ULF_NO_ERRNO 0x01000000
#define ULOCK_WAKE_WAKE_ONE 0x00000100
#define ULOCK_WAKE_WAKE_ALL 0x00000200

/* 64 位比较等待（Nsoar 的等待槽是 8 字节） */
#define OP_WAIT64 (UL_COMPARE_AND_WAIT64 | ULF_NO_ERRNO)
/* 唤醒 op 不能带 ULF_NO_ERRNO（它是 wait 专用标志；带上会被
 * 内核按无效操作拒绝，wake 静默失败 → 所有等待永久挂起）。 */
#define OP_WAKE64 UL_COMPARE_AND_WAIT64

/* 该内核不接受 ULOCK_WAKE_WAKE_ALL（实测返回 -1/-3，等待者永不唤醒）；
 * WAKE_ONE 可用。用 "一次唤醒一个、直到没有等待者" 模拟 wake-all。 */
static void ulock_wake_many(void *addr, long long n) {
    long long limit = n <= 0 ? 4096 : n;
    for (long long i = 0; i < limit; i++) {
        if (__ulock_wake(OP_WAKE64 | ULOCK_WAKE_WAKE_ONE, addr, 0) < 0) {
            break; /* 没有更多等待者 */
        }
    }
}

long long nsoar_plat_sleep(long long ms) {
    if (ms <= 0) {
        return 0;
    }
    struct nsoar_timespec ts;
    ts.tv_sec = ms / 1000;
    ts.tv_nsec = (ms % 1000) * 1000000L;
    /* nanosleep 被信号打断时按剩余时间重试 */
    while (nanosleep(&ts, &ts) == -1 && errno == NSOAR_EINTR) {
    }
    return 0;
}

long long nsoar_plat_cpu_count(void) {
    long c = sysconf(_SC_NPROCESSORS_ONLN);
    return c > 0 ? c : 1;
}

long long nsoar_plat_tid(void) {
    /* 必须用 pthread_mach_thread_np：mach_thread_self() 每次调用都会创建
     * 一份 mach port send right，频繁取 tid 会泄漏 IPC 空间，最终让
     * ulock/pthread 操作失败（macOS 长跑并发用例随机挂起的根因）。 */
    return (long)(uintptr_t)pthread_mach_thread_np(pthread_self());
}

long long nsoar_plat_futex(void *addr, long long op, long long val, long long timeout_ms) {
    if (op == 0 /* FUTEX_WAIT */) {
        uint32_t us = timeout_ms < 0 ? 0 : (uint32_t)(timeout_ms * 1000);
        int r = __ulock_wait(OP_WAIT64, addr, (uint64_t)val, us);
        /* ULF_NO_ERRNO：返回值直接是 -errno（不设置 errno）。 */
        return r < 0 ? (long long)r : 0;
    }
    ulock_wake_many(addr, val);
    return 0;
}

long long nsoar_plat_wait(void *addr, long long expect) {
    int r = __ulock_wait(OP_WAIT64, addr, (uint64_t)expect, 0);
    /* ULF_NO_ERRNO：__ulock_wait 直接返回负 errno，不设置 errno。
       EINTR/EALREADY 都表示等待被取消/值已变化，视为已唤醒。 */
    return (r == 0 || r == -NSOAR_EINTR || r == -NSOAR_EALREADY) ? 1 : 0;
}

long long nsoar_plat_wait_timeout(void *addr, long long expect, long long ms) {
    if (ms <= 0) {
        return nsoar_plat_wait(addr, expect);
    }
    uint32_t us = (uint32_t)(ms * 1000);
    int r = __ulock_wait(OP_WAIT64, addr, (uint64_t)expect, us);
    return r >= 0;
}

void nsoar_plat_wake(void *addr, long long n) {
    ulock_wake_many(addr, n);
}
