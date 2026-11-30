/* ============================================================================
 * Nsoar 平台桩 —— HarmonyOS / AArch64（Linux 内核）
 *
 * 与 Linux 版共用同一套系统调用（futex / nanosleep / gettid）：
 * Android 的 bionic 与 HarmonyOS 的 libc 都直接暴露 Linux 内核系统调用，
 * 编号在对应架构上完全一致。差异只在链接期（各自 sysroot 的 libc），
 * 桩本身无需改动——这正是「平台桩只碰内核 ABI」的好处。
 * ============================================================================ */

#include <stdint.h>

/* 不依赖 libc 头（D316）：这些桩要在 sysroot 不完整时也能编译。
 * timespec 与 EINTR 的定义是内核 ABI 的一部分，各平台恒定。 */
struct nsoar_timespec {
    long tv_sec;
    long tv_nsec;
};
#define NSOAR_EINTR 4

#define SYS_FUTEX 98
#define SYS_NANOSLEEP 101

/* futex 操作码（与 linux/futex.h 一致；不用头文件是为了不依赖内核头） */
#define FUTEX_WAIT 0
#define FUTEX_WAKE 1
#define FUTEX_PRIVATE_FLAG 128

/* 内联 syscall：aarch64 用 svc #0，参数走 x0..x5，调用号走 x8 */
static inline long nsoar_syscall6(long n, long a0, long a1, long a2,
                                  long a3, long a4, long a5) {
    register long x8 __asm__("x8") = n;
    register long x0 __asm__("x0") = a0;
    register long x1 __asm__("x1") = a1;
    register long x2 __asm__("x2") = a2;
    register long x3 __asm__("x3") = a3;
    register long x4 __asm__("x4") = a4;
    register long x5 __asm__("x5") = a5;
    __asm__ volatile("svc #0"
                     : "+r"(x0)
                     : "r"(x8), "r"(x1), "r"(x2), "r"(x3), "r"(x4), "r"(x5)
                     : "memory", "cc");
    return x0;
}

/* i64 nsoar_plat_sleep(i64 ms)：睡眠 ms 毫秒，返回 0 */
long long nsoar_plat_sleep(long long ms) {
    if (ms <= 0) {
        return 0;
    }
    struct nsoar_timespec ts;
    ts.tv_sec = ms / 1000;
    ts.tv_nsec = (ms % 1000) * 1000000L;
    /* nanosleep(&ts, NULL)。被信号打断（EINTR）时按剩余时间重试——
     * 否则 Sleep(100) 在有任何信号时都会提前返回。 */
    while (nsoar_syscall6(SYS_NANOSLEEP, (long)&ts, 0, 0, 0, 0, 0) == -NSOAR_EINTR) {
    }
    return 0;
}

/* i64 nsoar_plat_cpu_count(void)：可用 CPU 数（sched_getaffinity 数位） */
long long nsoar_plat_cpu_count(void) {
    unsigned char mask[128];
    long n = nsoar_syscall6(123 /* sched_getaffinity */, 0, (long)sizeof(mask),
                            (long)mask, 0, 0, 0);
    if (n < 0) {
        return 1; // 拿不到亲和掩码：保守返回 1（NSOAR_WORKERS 可覆盖）
    }
    long count = 0;
    for (long i = 0; i < (long)sizeof(mask); i++) {
        unsigned char b = mask[i];
        while (b) {
            count += (b & 1);
            b >>= 1;
        }
    }
    return count > 0 ? count : 1;
}

/* i64 nsoar_plat_tid(void)：当前线程的内核 id */
long long nsoar_plat_tid(void) {
    return nsoar_syscall6(178 /* gettid */, 0, 0, 0, 0, 0, 0);
}

/* i64 nsoar_plat_futex(ptr addr, i64 op, i64 val, i64 timeout_ms)
 *   通用 futex 入口。op 为 FUTEX_WAIT(0) / FUTEX_WAKE(1)，PRIVATE 位自动置。
 *   timeout_ms < 0 表示无限等待。返回 0 或 -errno。 */
long long nsoar_plat_futex(void *addr, long long op, long long val, long long timeout_ms) {
    struct nsoar_timespec ts;
    struct nsoar_timespec *tsp = 0;
    if (op == FUTEX_WAIT && timeout_ms >= 0) {
        ts.tv_sec = timeout_ms / 1000;
        ts.tv_nsec = (timeout_ms % 1000) * 1000000L;
        tsp = &ts;
    }
    return nsoar_syscall6(SYS_FUTEX, (long)addr, op | FUTEX_PRIVATE_FLAG, val,
                          (long)tsp, 0, 0);
}

/* i64 nsoar_plat_wait(ptr addr, i64 expect)
 *   当 *(i64*)addr == expect 时阻塞（futex 语义）。返回 1 = 被唤醒。
 *   futex 的 val 参数是 u32，只比较低 32 位（与 amd64 版一致）。 */
long long nsoar_plat_wait(void *addr, long long expect) {
    long r = nsoar_syscall6(SYS_FUTEX, (long)addr, FUTEX_WAIT | FUTEX_PRIVATE_FLAG,
                            (long)(uint32_t)expect, 0, 0, 0);
    /* 0 = 被唤醒；-EAGAIN = 值已改变（同样是成功返回给调用方） */
    return r == 0;
}

/* i64 nsoar_plat_wait_timeout(ptr addr, i64 expect, i64 ms)
 *   同上但带超时。返回 1 = 被唤醒，0 = 超时/失败。 */
long long nsoar_plat_wait_timeout(void *addr, long long expect, long long ms) {
    if (ms <= 0) {
        return nsoar_plat_wait(addr, expect);
    }
    struct nsoar_timespec ts;
    ts.tv_sec = ms / 1000;
    ts.tv_nsec = (ms % 1000) * 1000000L;
    long r = nsoar_syscall6(SYS_FUTEX, (long)addr, FUTEX_WAIT | FUTEX_PRIVATE_FLAG,
                            (long)(uint32_t)expect, (long)&ts, 0, 0);
    return r == 0;
}

/* void nsoar_plat_wake(ptr addr, i64 n)
 *   唤醒 addr 上最多 n 个等待者（n <= 0 表示全部）。 */
void nsoar_plat_wake(void *addr, long long n) {
    int count = n <= 0 ? 0x7FFFFFFF : (int)n;
    nsoar_syscall6(SYS_FUTEX, (long)addr, FUTEX_WAKE | FUTEX_PRIVATE_FLAG,
                   (long)count, 0, 0, 0);
}
