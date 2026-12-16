/* ============================================================================
 * Nsoar 平台桩 —— Linux / ARM 32 位（armv7，EABI）
 *
 * 职责与 linux_amd64.s / linux_arm64.c 一致：睡眠、CPU 计数、线程 id、
 * futex。全部算法在 runtime/nsr 下的 .nsr 文件。
 *
 * ARM 32 位 Linux 系统调用约定（EABI）：
 *   r7 = 调用号，r0..r5 = 参数，返回值 r0（负数 = -errno）
 *   调用号：futex=240, nanosleep=162, gettid=224, sched_getaffinity=242
 *
 * 注意：32 位平台上指针是 4 字节，而 Nsoar 的 `int` 恒 64 位——
 * 本文件里的指针参数按 void* 处理，与 ABI 一致。
 * ============================================================================ */

#include <stdint.h>

/* 不依赖 libc 头（D316）：timespec 与 EINTR 的定义是内核 ABI 的一部分。 */
struct nsoar_timespec {
    long tv_sec;
    long tv_nsec;
};
#define NSOAR_EINTR 4

#define SYS_FUTEX 240
#define SYS_NANOSLEEP 162
#define SYS_GETTID 224
#define SYS_SCHED_GETAFFINITY 242

#define FUTEX_WAIT 0
#define FUTEX_WAKE 1
#define FUTEX_PRIVATE_FLAG 128

static inline long nsoar_syscall6(long n, long a0, long a1, long a2,
                                  long a3, long a4, long a5) {
    register long r7 __asm__("r7") = n;
    register long r0 __asm__("r0") = a0;
    register long r1 __asm__("r1") = a1;
    register long r2 __asm__("r2") = a2;
    register long r3 __asm__("r3") = a3;
    register long r4 __asm__("r4") = a4;
    register long r5 __asm__("r5") = a5;
    __asm__ volatile("svc #0"
                     : "+r"(r0)
                     : "r"(r7), "r"(r1), "r"(r2), "r"(r3), "r"(r4), "r"(r5)
                     : "memory", "cc");
    return r0;
}

long long nsoar_plat_sleep(long long ms) {
    if (ms <= 0) {
        return 0;
    }
    struct nsoar_timespec ts;
    ts.tv_sec = ms / 1000;
    ts.tv_nsec = (ms % 1000) * 1000000L;
    while (nsoar_syscall6(SYS_NANOSLEEP, (long)&ts, 0, 0, 0, 0, 0) == -NSOAR_EINTR) {
    }
    return 0;
}

long long nsoar_plat_cpu_count(void) {
    unsigned char mask[128];
    long n = nsoar_syscall6(SYS_SCHED_GETAFFINITY, 0, (long)sizeof(mask),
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

long long nsoar_plat_tid(void) {
    return nsoar_syscall6(SYS_GETTID, 0, 0, 0, 0, 0, 0);
}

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

long long nsoar_plat_wait(void *addr, long long expect) {
    long r = nsoar_syscall6(SYS_FUTEX, (long)addr, FUTEX_WAIT | FUTEX_PRIVATE_FLAG,
                            (long)(uint32_t)expect, 0, 0, 0);
    return r == 0;
}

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

void nsoar_plat_wake(void *addr, long long n) {
    int count = n <= 0 ? 0x7FFFFFFF : (int)n;
    nsoar_syscall6(SYS_FUTEX, (long)addr, FUTEX_WAKE | FUTEX_PRIVATE_FLAG,
                   (long)count, 0, 0, 0);
}
