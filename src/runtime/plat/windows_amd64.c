/* ============================================================================
 * Nsoar 平台桩 —— Windows / x86-64（Win32 API）
 *
 * 职责与所有平台桩对称：睡眠、CPU 计数、线程 id、内核等待队列。
 *
 * 为什么是 C 而不是汇编（D316）：
 *   Windows 的等待原语是 Win32 API（WaitOnAddress / WakeByAddress），
 *   不是裸系统调用——调用约定由 windows.h 保证，编译器负责栈对齐与
 *   32 字节影子空间。手写汇编反而容易在影子空间上出错。
 *   历史上这里必须用汇编，是因为曾有 CreateThread 桩要精确控制
 *   栈对齐 + 影子空间；那段是死代码（真正的线程创建在 rt_sched.inc
 *   的 C 侧），D308 删除后汇编的理由就不存在了。
 *
 * WaitOnAddress 支持 **8 字节**比较（AddressSize 参数），与 Nsoar 的
 * i64 等待槽一致——这正是我们需要的语义。
 * ============================================================================ */

#include <stdint.h>

/* 不依赖 windows.h（-ffreestanding）：这些声明是稳定的 Win32 ABI。
 * 用 __declspec(dllimport) 让链接器从 kernel32.lib 导入。 */
__declspec(dllimport) void Sleep(unsigned long ms);
__declspec(dllimport) unsigned long GetActiveProcessorCount(unsigned short group);
__declspec(dllimport) unsigned long GetCurrentThreadId(void);
__declspec(dllimport) int WaitOnAddress(volatile void *addr, void *cmp,
                                        unsigned long long size, unsigned long ms);
__declspec(dllimport) void WakeByAddressSingle(void *addr);
__declspec(dllimport) void WakeByAddressAll(void *addr);

/* 高精度可等待定时器（Windows 10 1803+）。CreateWaitableTimerExW 的
 * CREATE_WAITABLE_TIMER_HIGH_RESOLUTION 让单次等待达到 ~1ms，而不需要
 * 进程级 timeBeginPeriod —— 后者会改变全系统计时器粒度，属于可见副作用。 */
__declspec(dllimport) void *CreateWaitableTimerExW(void *attrs,
                                                   const unsigned short *name,
                                                   unsigned long flags,
                                                   unsigned long access);
__declspec(dllimport) int SetWaitableTimer(void *timer, const void *due,
                                           long period, void *routine,
                                           void *arg, int resume);
__declspec(dllimport) unsigned long WaitForSingleObject(void *handle,
                                                        unsigned long ms);
__declspec(dllimport) int CloseHandle(void *handle);

#define NSOAR_INFINITE 0xFFFFFFFFUL
#define ALL_PROCESSOR_GROUPS 0xFFFF
#define NSOAR_CREATE_WAITABLE_TIMER_HIGH_RESOLUTION 0x00000002UL
#define NSOAR_TIMER_ALL_ACCESS 0x001F0003UL

/* i64 nsoar_plat_sleep(i64 ms)：睡眠 ms 毫秒，返回 0。
 *
 * 优先使用高精度可等待定时器（每次调用独立创建/关闭，避免多线程互相
 * 重置同一个定时器）；系统不支持时退回 Sleep，并在该路径上启用
 * timeBeginPeriod(1) 作为兼容兜底。 */
extern void nsoar_ensure_timer_resolution(void);
long long nsoar_plat_sleep(long long ms) {
    if (ms <= 0) {
        return 0;
    }
    void *timer = CreateWaitableTimerExW(
        0, 0, NSOAR_CREATE_WAITABLE_TIMER_HIGH_RESOLUTION, NSOAR_TIMER_ALL_ACCESS);
    if (timer) {
        /* LARGE_INTEGER 是 8 字节；负值表示相对时间，单位 100ns。 */
        long long due = -(ms * 10000LL);
        if (SetWaitableTimer(timer, &due, 0, 0, 0, 0)) {
            WaitForSingleObject(timer, NSOAR_INFINITE);
            CloseHandle(timer);
            return 0;
        }
        CloseHandle(timer);
    }
    nsoar_ensure_timer_resolution();
    Sleep((unsigned long)ms);
    return 0;
}

/* i64 nsoar_plat_cpu_count(void)：GetActiveProcessorCount(ALL_GROUPS) */
long long nsoar_plat_cpu_count(void) {
    unsigned long n = GetActiveProcessorCount((unsigned short)ALL_PROCESSOR_GROUPS);
    return n > 0 ? (long)n : 1;
}

/* i64 nsoar_plat_tid(void)：当前线程 id */
long long nsoar_plat_tid(void) {
    return (long)GetCurrentThreadId();
}

/* i64 nsoar_plat_wait(ptr addr, i64 expect)：8 字节比较等待，无限期 */
long long nsoar_plat_wait(void *addr, long long expect) {
    long long cmp = (long long)expect;
    int ok = WaitOnAddress((volatile void *)addr, &cmp, 8, NSOAR_INFINITE);
    return ok != 0;
}

/* i64 nsoar_plat_wait_timeout(ptr addr, i64 expect, i64 ms) */
long long nsoar_plat_wait_timeout(void *addr, long long expect, long long ms) {
    if (ms <= 0) {
        return nsoar_plat_wait(addr, expect);
    }
    long long cmp = (long long)expect;
    int ok = WaitOnAddress((volatile void *)addr, &cmp, 8, (unsigned long)ms);
    return ok != 0;
}

/* void nsoar_plat_wake(ptr addr, i64 n)：n <= 0 唤醒全部 */
void nsoar_plat_wake(void *addr, long long n) {
    if (n <= 0) {
        WakeByAddressAll(addr);
    } else {
        WakeByAddressSingle(addr);
    }
}

/* i64 nsoar_plat_futex(ptr addr, i64 op, i64 val, i64 timeout_ms)
 *   Windows 没有 futex；用 WaitOnAddress/WakeByAddress 模拟同样的语义。
 *   op == 0 视为「等待」，否则视为「唤醒」。 */
long long nsoar_plat_futex(void *addr, long long op, long long val, long long timeout_ms) {
    if (op == 0) {
        long long cmp = (long long)val;
        unsigned long ms = timeout_ms < 0 ? NSOAR_INFINITE : (unsigned long)timeout_ms;
        int ok = WaitOnAddress((volatile void *)addr, &cmp, 8, ms);
        return ok != 0 ? 0 : -1;
    }
    nsoar_plat_wake(addr, val);
    return 0;
}
