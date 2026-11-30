/* ============================================================================
 * Nsoar 平台桩 —— Windows / ARM64
 *
 * 职责与 windows_amd64.s 一致：睡眠、CPU 计数、线程 id、内核等待队列。
 * 但 Windows 的等待原语是 **Win32 API**（WaitOnAddress / WakeByAddress），
 * 不是系统调用——所以这里用 C 直接调 API 比写汇编更合适（D316）：
 *   · ARM64 的调用约定与 x86-64 不同（没有影子空间，但寄存器分配不同），
 *     手写汇编容易错；
 *   · Win32 API 的签名由 windows.h 保证，编译器负责 ABI。
 *
 * 关键点：WaitOnAddress 支持 **8 字节** 比较（AddressSize 参数），
 * 与 Nsoar 的 i64 等待槽一致——这正是我们需要的。
 * ============================================================================ */

#include <stdint.h>

/* 不依赖 windows.h（D316）：这些声明是稳定的 Win32 ABI。
 * 用 __declspec(dllimport) 让链接器从 kernel32.lib 导入。 */
__declspec(dllimport) void Sleep(unsigned long ms);
__declspec(dllimport) unsigned long GetActiveProcessorCount(unsigned short group);
__declspec(dllimport) unsigned long GetCurrentThreadId(void);
__declspec(dllimport) int WaitOnAddress(volatile void *addr, void *cmp,
                                        unsigned long long size, unsigned long ms);
__declspec(dllimport) void WakeByAddressSingle(void *addr);
__declspec(dllimport) void WakeByAddressAll(void *addr);

/* 高精度可等待定时器（Windows 10 1803+）；避免进程级 timeBeginPeriod。 */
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

extern void nsoar_ensure_timer_resolution(void);
long long nsoar_plat_sleep(long long ms) {
    if (ms <= 0) {
        return 0;
    }
    void *timer = CreateWaitableTimerExW(
        0, 0, NSOAR_CREATE_WAITABLE_TIMER_HIGH_RESOLUTION, NSOAR_TIMER_ALL_ACCESS);
    if (timer) {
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

long long nsoar_plat_cpu_count(void) {
    unsigned long n = GetActiveProcessorCount((unsigned short)ALL_PROCESSOR_GROUPS);
    return n > 0 ? (long)n : 1;
}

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
