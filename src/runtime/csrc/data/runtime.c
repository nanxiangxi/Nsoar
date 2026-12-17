/*
 * Nsoar 运行时库 — 核心函数 + 暂时保留的字符串操作
 *
 * 设计原则：
 *   核心函数：__print, __malloc, __free, __memcpy, __strlen
 *   字符串操作：暂时保留，后续用 Nsoar 语言重写
 *
 * 未来目标：
 *   所有数据结构操作都用 Nsoar 语言实现
 *   运行时库只保留最核心的内置函数
 */

#include <stdlib.h>
#include <string.h>
#include <stdio.h>
#include <math.h>
#include <time.h>
#include <stdint.h>
#include <stdarg.h>
#include <stddef.h>   /* offsetof：任务对象字段偏移表（D239） */
#include <setjmp.h>

#ifdef _WIN32
/* winsock2.h 必须先于 windows.h：否则 windows.h 会先引入旧版 winsock.h，
 * 与 winsock2.h 的 sockaddr 等定义冲突（clang 报 redefinition）。 */
#include <winsock2.h>
#include <ws2tcpip.h>
#include <mswsock.h> /* AcceptEx / SO_UPDATE_ACCEPT_CONTEXT（net 预投递接收池） */
#include <windows.h>
#include <shellapi.h>
#pragma comment(lib, "shell32.lib")
#include <direct.h>
#include <sys/stat.h>
#else
#include <pthread.h>
#include <unistd.h>
#include <fcntl.h>
#include <stdint.h>
#include <dirent.h>
#include <sys/stat.h>
#include <sys/types.h>
#include <sys/wait.h>
#include <signal.h>
#endif

/* ============================================================================
 * WS2_32 延迟加载
 *
 * 只要导入表里出现 ws2_32.dll 的一个符号，加载器就会在**进程启动**时把
 * 整个 DLL 映射进来。实测（空程序，同机同轮）：不导入 4.30ms，仅导入
 * 5.00ms —— **0.7ms 的纯启动开销**。而绝大多数程序（含全部计算/内存基准）
 * 完全不用网络。
 *
 * 这里把用到的 22 个符号改成首次调用时 GetProcAddress 解析，DLL 只在使用
 * 网络时才加载。调用点代码一个字都不用改（宏只替换名字）。
 * ========================================================================== */
#ifdef _WIN32
static int nsoar_ws2_state = 0; /* 0 = 未初始化，1 = 就绪，2 = 失败 */

#define NS_WS2_DECL(fn) static __typeof__(&fn) nsoar_p_##fn
NS_WS2_DECL(WSAGetLastError);
NS_WS2_DECL(WSAIoctl);
NS_WS2_DECL(WSARecv);
NS_WS2_DECL(WSASend);
NS_WS2_DECL(WSASocketW);
NS_WS2_DECL(WSAStartup);
NS_WS2_DECL(accept);
NS_WS2_DECL(bind);
NS_WS2_DECL(closesocket);
NS_WS2_DECL(connect);
NS_WS2_DECL(freeaddrinfo);
NS_WS2_DECL(getaddrinfo);
NS_WS2_DECL(getsockname);
NS_WS2_DECL(htonl);
NS_WS2_DECL(htons);
NS_WS2_DECL(listen);
NS_WS2_DECL(ntohs);
NS_WS2_DECL(recv);
NS_WS2_DECL(send);
NS_WS2_DECL(setsockopt);
NS_WS2_DECL(shutdown);
NS_WS2_DECL(socket);
#undef NS_WS2_DECL

static void nsoar_ws2_init(void) {
    if (nsoar_ws2_state) return;
    HMODULE h = LoadLibraryW(L"ws2_32.dll");
    if (!h) { nsoar_ws2_state = 2; abort(); }
#define NS_WS2_LOAD(fn) nsoar_p_##fn = (__typeof__(&fn))GetProcAddress(h, #fn)
    NS_WS2_LOAD(WSAGetLastError);
    NS_WS2_LOAD(WSAIoctl);
    NS_WS2_LOAD(WSARecv);
    NS_WS2_LOAD(WSASend);
    NS_WS2_LOAD(WSASocketW);
    NS_WS2_LOAD(WSAStartup);
    NS_WS2_LOAD(accept);
    NS_WS2_LOAD(bind);
    NS_WS2_LOAD(closesocket);
    NS_WS2_LOAD(connect);
    NS_WS2_LOAD(freeaddrinfo);
    NS_WS2_LOAD(getaddrinfo);
    NS_WS2_LOAD(getsockname);
    NS_WS2_LOAD(htonl);
    NS_WS2_LOAD(htons);
    NS_WS2_LOAD(listen);
    NS_WS2_LOAD(ntohs);
    NS_WS2_LOAD(recv);
    NS_WS2_LOAD(send);
    NS_WS2_LOAD(setsockopt);
    NS_WS2_LOAD(shutdown);
    NS_WS2_LOAD(socket);
#undef NS_WS2_LOAD
    nsoar_ws2_state = 1;
}

#define NS_WS2_CALL(fn) (nsoar_ws2_init(), nsoar_p_##fn)
#define WSAGetLastError(...) NS_WS2_CALL(WSAGetLastError)(__VA_ARGS__)
#define WSAIoctl(...) NS_WS2_CALL(WSAIoctl)(__VA_ARGS__)
#define WSARecv(...) NS_WS2_CALL(WSARecv)(__VA_ARGS__)
#define WSASend(...) NS_WS2_CALL(WSASend)(__VA_ARGS__)
#define WSASocketW(...) NS_WS2_CALL(WSASocketW)(__VA_ARGS__)
#define WSAStartup(...) NS_WS2_CALL(WSAStartup)(__VA_ARGS__)
#define accept(...) NS_WS2_CALL(accept)(__VA_ARGS__)
#define bind(...) NS_WS2_CALL(bind)(__VA_ARGS__)
#define closesocket(...) NS_WS2_CALL(closesocket)(__VA_ARGS__)
#define connect(...) NS_WS2_CALL(connect)(__VA_ARGS__)
#define freeaddrinfo(...) NS_WS2_CALL(freeaddrinfo)(__VA_ARGS__)
#define getaddrinfo(...) NS_WS2_CALL(getaddrinfo)(__VA_ARGS__)
#define getsockname(...) NS_WS2_CALL(getsockname)(__VA_ARGS__)
#define htonl(...) NS_WS2_CALL(htonl)(__VA_ARGS__)
#define htons(...) NS_WS2_CALL(htons)(__VA_ARGS__)
#define listen(...) NS_WS2_CALL(listen)(__VA_ARGS__)
#define ntohs(...) NS_WS2_CALL(ntohs)(__VA_ARGS__)
#define recv(...) NS_WS2_CALL(recv)(__VA_ARGS__)
#define send(...) NS_WS2_CALL(send)(__VA_ARGS__)
#define setsockopt(...) NS_WS2_CALL(setsockopt)(__VA_ARGS__)
#define shutdown(...) NS_WS2_CALL(shutdown)(__VA_ARGS__)
#define socket(...) NS_WS2_CALL(socket)(__VA_ARGS__)
#endif /* _WIN32 */

/* 线程局部存储修饰符（MSVC 用 __declspec(thread)；clang（含 windows-gnu 目标）
 * 用 C11 _Thread_local——clang 在 Windows 目标上会忽略 __declspec(thread)，
 * 静默退化为普通全局变量（多线程下数据竞争），必须走 _Thread_local。
 * 调度器/通道/作用域等运行时状态都用它。注意：Nsoar 侧同语义的能力是
 * `thread_local`（文档 01_语法/19_unsafe.md §5.5）。 */
#if defined(_MSC_VER) && !defined(__clang__)
#define NSOAR_THREAD_LOCAL __declspec(thread)
#elif defined(__clang__) || (defined(__STDC_VERSION__) && __STDC_VERSION__ >= 201112L)
#define NSOAR_THREAD_LOCAL _Thread_local
#else
#define NSOAR_THREAD_LOCAL __thread
#endif

/* 毫秒计时（进程无关的墙钟；基准测试/计时用） */
long long nsoar_time_ms(void) {
#ifdef _WIN32
    return (long long)GetTickCount64();
#else
    struct timespec ts;
#ifdef __ANDROID__
    /* bionic 的 timespec_get 直到 API 29 才声明；triple 的最低 API 可能是
     * 24（NDK r28 拒绝无版本 triple）。clock_gettime 在 API 21+ 可用。 */
    clock_gettime(CLOCK_REALTIME, &ts);
#else
    timespec_get(&ts, TIME_UTC);
#endif
    return (long long)ts.tv_sec * 1000 + ts.tv_nsec / 1000000;
#endif
}

/* gmtime 的线程安全包装（Windows 的 gmtime_s 参数顺序与 POSIX 相反）。 */
static int gmtime_r_safe(time_t t, struct tm *out) {
#ifdef _WIN32
    return gmtime_s(out, &t) == 0;
#else
    return gmtime_r(&t, out) != NULL;
#endif
}

/* 本地时区相对 UTC 的偏移（分钟，东为正）。用于 time.LocalOffsetMinutes。
 * 用 gmtime + mktime 的差值计算，Windows/POSIX 通用，无需 tm_gmtoff。 */
long long nsoar_time_local_offset(void) {
    time_t now = time(NULL);
    struct tm utc;
    if (!now || !gmtime_r_safe(now, &utc)) return 0;
    utc.tm_isdst = -1; /* 让 mktime 按当前日期自动判定夏令时 */
    time_t as_local = mktime(&utc);
    if (as_local == (time_t)-1) return 0;
    /* mktime 把 UTC 字段当作**本地**时间解释：东区（UTC+8）得到的
     * epoch 比真实时间**早** 8 小时，diff 为负。因此结果取反才是
     * 「东为正」的偏移（与 Go time.Local 的约定一致）。 */
    long long diff = (long long)now - (long long)as_local;
    return diff / 60;
}

/* 把本进程的 Windows 计时器精度提到 1ms（动态加载 winmm，不增加链接依赖）。
 * 默认 Windows 计时器粒度约 15.6ms，Sleep(1)/WaitOnAddress 超时会被放大。
 *
 * 现在只是**兼容兜底**：Windows 平台桩的 nsoar_plat_sleep 优先使用
 * CREATE_WAITABLE_TIMER_HIGH_RESOLUTION 的单次定时器，不需要改动全系统
 * 计时器粒度；只有系统不支持该定时器时才回退到这里。幂等；
 * NSOAR_HIGH_RES_TIMER=0 可关闭。 */
void nsoar_ensure_timer_resolution(void) {
#ifdef _WIN32
    static int done = 0;
    if (done) return;
    done = 1;
    const char* off = getenv("NSOAR_HIGH_RES_TIMER");
    if (off && off[0] == '0') return;
    HMODULE winmm = LoadLibraryA("winmm.dll");
    if (!winmm) return;
    typedef UINT (WINAPI *begin_period_fn)(UINT);
    begin_period_fn fn = (begin_period_fn)(void*)GetProcAddress(winmm, "timeBeginPeriod");
    if (fn) (void)fn(1);
#endif
}

/* 墙钟（Unix epoch 毫秒）：time.UnixMs。与 nsoar_time_ms（系统运行时长）
 * 不同，这里返回自 1970-01-01 起的毫秒数，可用于格式化为日历时间。 */
long long nsoar_time_unix_ms(void) {
#ifdef _WIN32
    FILETIME ft;
    ULARGE_INTEGER u;
    GetSystemTimeAsFileTime(&ft);
    u.LowPart = ft.dwLowDateTime;
    u.HighPart = ft.dwHighDateTime;
    /* 100ns 单位；1601-01-01 到 1970-01-01 相差 11644473600 秒。 */
    return (long long)(u.QuadPart / 10000ULL) - 11644473600000LL;
#else
    struct timespec ts;
    clock_gettime(CLOCK_REALTIME, &ts);
    return (long long)ts.tv_sec * 1000LL + ts.tv_nsec / 1000000;
#endif
}

/* 微秒级单调时钟（基准/计时用）：GetTickCount64 只有 15.6ms 桶，
 * 百万级消息的通道基准只有 6-9 个桶，量不出我们要做的优化。 */
long long nsoar_time_us(void) {
#ifdef _WIN32
    static LARGE_INTEGER freq;
    static int inited = 0;
    LARGE_INTEGER now;
    if (!inited) {
        QueryPerformanceFrequency(&freq);
        inited = 1;
    }
    QueryPerformanceCounter(&now);
    return (long long)((now.QuadPart * 1000000LL) / freq.QuadPart);
#else
    struct timespec ts;
    clock_gettime(CLOCK_MONOTONIC, &ts);
    return (long long)ts.tv_sec * 1000000LL + ts.tv_nsec / 1000;
#endif
}

/* 周期计数器（诊断专用，NSOAR_CHAN_STATS=1 时才被调用）。
 * 用于把一次交接拆成 park / wake / 任务切换三段；不在生产路径上。 */
long long nsoar_tsc(void) {
#if defined(__x86_64__) || defined(__i386__) || defined(_M_X64) || defined(_M_IX86)
    return (long long)__builtin_ia32_rdtsc();
#else
    return (long long)clock();
#endif
}

/* 前向声明：panic（越界/除零等运行时错误，先于所有定义使用） */
void nsoar_panic(const char* msg);

/* ===== runtime sections (unity build) ===== */
#include "rt_console_core.inc"
#include "rt_string.inc"
#include "rt_sched.inc"
#include "rt_io.inc"
#include "rt_chan.inc"
#include "rt_net.inc"
#include "rt_tls.inc"
#include "rt_sync.inc"
#include "rt_misc.inc"
#include "rt_crypto.inc"
#include "rt_rsa.inc"
#include "rt_ecdsa.inc"
#include "rt_unsafe.inc"
#include "rt_os_path.inc"
#include "rt_soar.inc"
