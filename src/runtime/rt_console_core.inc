/* ============================================================================
 * 控制台与命令行（Windows 国际化）
 * ANSI argv 是系统代码页（中文 Windows 为 GBK）→ 统一转 UTF-8；
 * 控制台输出前切到 UTF-8 代码页，中文不再乱码
 * ============================================================================ */

void nsoar_ensure_timer_resolution(void);

void nsoar_init_console(void) {
    /* 不在这里改计时器分辨率：Windows 睡眠走高精度可等待定时器，
     * 只有系统不支持时才在 nsoar_plat_sleep 的兜底路径调用。 */
#ifdef _WIN32
    SetConsoleOutputCP(CP_UTF8);
    SetConsoleCP(CP_UTF8);
#endif
}

#ifdef _WIN32
char** nsoar_wide_argv = NULL; /* UTF-8 编码的参数数组 */
int nsoar_wide_argc = 0;

/* 宽字符 argv 的惰性转换（只有参数含非 ASCII 字节时才会真正执行）。
 *
 * 两条性能约束（实测，2026-11-19）：
 *
 *  1. **不静态导入 SHELL32**。`CommandLineToArgvW` 是唯一用到它的符号，
 *     而加载 SHELL32.dll 本身约 **3ms**（空程序 4.30ms → 7.27ms）——
 *     它挂在每个 Nsoar 程序的启动路径上，抵消了短基准的一大截优势。
 *     改为 LoadLibrary + GetProcAddress 按需解析，导入表里不再有它。
 *
 *  2. **ASCII 快路径**。CRT 已经解析出 argv（`nsoar_saved_argv`）；
 *     全 ASCII 时它与 UTF-8 逐字节相同，直接沿用即可，连 LoadLibrary
 *     都不必发生。回归到 `nsoar_os_arg_c` 的既有回退分支。
 *
 * 非 ASCII（中文 Windows 的 GBK 参数）仍走原路：宽字符命令行 →
 * WideCharToMultiByte(CP_UTF8)。
 */
typedef LPWSTR* (WINAPI* nsoar_cmdline_to_argvw_fn)(LPCWSTR, int*);

/* CRT 解析出的 argv（定义在 rt_misc.inc，本文件先用到） */
extern int nsoar_saved_argc;
extern char** nsoar_saved_argv;

void nsoar_init_wargs(void) {
    if (nsoar_wide_argv) return;

    /* 快路径：全部参数都是 ASCII → UTF-8 与系统代码页逐字节相同 */
    int needWide = 0;
    for (int i = 0; i < nsoar_saved_argc; i++) {
        const unsigned char* p =
            (const unsigned char*)(nsoar_saved_argv ? nsoar_saved_argv[i] : NULL);
        if (!p) continue;
        for (; *p; p++) {
            if (*p >= 0x80) { needWide = 1; break; }
        }
        if (needWide) break;
    }
    if (!needWide) return;

    HMODULE h = GetModuleHandleW(L"shell32.dll");
    if (!h) h = LoadLibraryW(L"shell32.dll");
    if (!h) return;
    nsoar_cmdline_to_argvw_fn cmdToArgv =
        (nsoar_cmdline_to_argvw_fn)(void*)GetProcAddress(h, "CommandLineToArgvW");
    if (!cmdToArgv) return;

    int wargc = 0;
    LPWSTR* wargv = cmdToArgv(GetCommandLineW(), &wargc);
    if (!wargv || wargc <= 0) return;
    nsoar_wide_argv = (char**)calloc(wargc, sizeof(char*));
    if (!nsoar_wide_argv) { LocalFree(wargv); return; }
    nsoar_wide_argc = wargc;
    for (int i = 0; i < wargc; i++) {
        int len = WideCharToMultiByte(CP_UTF8, 0, wargv[i], -1, NULL, 0, NULL, NULL);
        char* buf = (char*)malloc(len);
        if (buf) {
            WideCharToMultiByte(CP_UTF8, 0, wargv[i], -1, buf, len, NULL, NULL);
        }
        nsoar_wide_argv[i] = buf;
    }
    LocalFree(wargv);
}
#endif

/* 前向声明：数组构造（字符串处理函数在其定义前使用） */
char* nsoar_array_new(long long elem_size, long long count);

/* ============================================================================
 * 核心内置函数（intrinsic 函数的底层实现）
 * ============================================================================ */

/* 核心内置（print / malloc / free / memcpy / strlen）已迁到 Nsoar
 * （src/runtime/nsr/mem.nsr，D248）——它们都只是 libc 的转发。
 *
 * 本文件只剩 nsoar_init_console 与 Windows 宽字符 argv 转换：那两处是
 * **平台 API 的调用序列**（SetConsoleOutputCP / CommandLineToArgvW /
 * WideCharToMultiByte），不是算法。 */

/* 标准流句柄：**这是少数几个不是「无谓中间层」的 C 函数**。
 *
 * 为什么不能像 exit/malloc 那样让 Nsoar 直接 extern：
 *   · POSIX：stdout/stderr/stdin 是真实的 `extern FILE*` 全局变量——
 *     Nsoar 有 `extern fn`（函数）但**没有 extern 变量声明**，
 *     所以读不到这些变量；
 *   · Windows（UCRT）：`stdout` 是宏 `(__acrt_iob_func(1))`，连变量都不是。
 *
 * 于是只能由 C 读一次全局、包成函数返回。这不是转发层——它承载的是
 * 「Nsoar 没有 extern 变量」这一语言边界。等语言补上 extern 变量声明，
 * 这三个函数即可删除（POSIX 直接引用变量，Windows 直接调 __acrt_iob_func）。 */
#include <stdio.h>
void* nsoar_stdout(void) { return (void*)stdout; }
void* nsoar_stderr(void) { return (void*)stderr; }
void* nsoar_stdin(void) { return (void*)stdin; }
