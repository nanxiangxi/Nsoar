/* ============================================================================
 * Nsoar 平台桩 —— Linux / x86-64（System V AMD64 ABI）
 *
 * 职责边界（与所有其他平台桩完全对称）：
 *   只做必须接触平台 ABI 的事——睡眠、CPU 计数、线程 id、内核等待队列
 *   （futex）。调度/通道/select/析构等全部算法在 runtime/nsr 下的 .nsr 文件。
 *
 * 为什么是 C 而不是汇编（D316）：
 *   本文件里没有换栈、没有影子空间、没有精确寄存器传参需求——全是普通函数
 *   调用 + 一条内联 syscall。实测与等价汇编**生成的机器码完全相同**
 *   （12 条指令、1 次 syscall），目标文件还略小。
 *   历史上这里必须用汇编，是因为曾有 `clone` 换栈桩（子线程从栈顶开始执行，
 *   C 无法表达）；那段是死代码（真正的线程创建在 rt_sched.inc 的 C 侧），
 *   D308 删除后汇编的理由就不存在了。
 *
 * Linux x86-64 系统调用约定：
 *   rax = 调用号，rdi rsi rdx r10 r8 r9 = 参数，返回值 rax（负数 = -errno）
 *   调用号：futex=202, nanosleep=35, gettid=186, sched_getaffinity=204
 *
 * 不依赖 libc 头（-ffreestanding）：这些桩要在 sysroot 不完整时也能编译。
 * ============================================================================ */

#include <stdint.h>

struct nsoar_timespec {
    long tv_sec;
    long tv_nsec;
};
#define NSOAR_EINTR 4

#define SYS_FUTEX 202
#define SYS_NANOSLEEP 35
#define SYS_GETTID 186
#define SYS_SCHED_GETAFFINITY 204

#define FUTEX_WAIT 0
#define FUTEX_WAKE 1
#define FUTEX_PRIVATE_FLAG 128

static inline long nsoar_syscall6(long n, long a0, long a1, long a2,
                                  long a3, long a4, long a5) {
    register long r10 __asm__("r10") = a3;
    register long r8 __asm__("r8") = a4;
    register long r9 __asm__("r9") = a5;
    long ret;
    __asm__ volatile("syscall"
                     : "=a"(ret)
                     : "a"(n), "D"(a0), "S"(a1), "d"(a2), "r"(r10), "r"(r8),
                       "r"(r9)
                     : "rcx", "r11", "memory");
    return ret;
}

/* i64 nsoar_plat_sleep(i64 ms)：睡眠 ms 毫秒，返回 0 */
long long nsoar_plat_sleep(long long ms) {
    if (ms <= 0) {
        return 0;
    }
    struct nsoar_timespec ts;
    ts.tv_sec = ms / 1000;
    ts.tv_nsec = (ms % 1000) * 1000000L;
    /* 被信号打断（EINTR）时按剩余时间重试 */
    while (nsoar_syscall6(SYS_NANOSLEEP, (long)&ts, 0, 0, 0, 0, 0) == -NSOAR_EINTR) {
    }
    return 0;
}

/* i64 nsoar_plat_cpu_count(void)：可用 CPU 数（sched_getaffinity 数位） */
long long nsoar_plat_cpu_count(void) {
    unsigned char mask[128];
    long n = nsoar_syscall6(SYS_SCHED_GETAFFINITY, 0, (long)sizeof(mask),
                            (long)mask, 0, 0, 0);
    if (n < 0) {
        return 1; /* 拿不到亲和掩码：保守返回 1（NSOAR_WORKERS 可覆盖） */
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
    return nsoar_syscall6(SYS_GETTID, 0, 0, 0, 0, 0, 0);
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
 *   futex 的 val 参数是 u32，只比较低 32 位——与 Windows 的
 *   WaitOnAddress(8 字节) 在「高 32 位恒为 0」时等价。 */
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
