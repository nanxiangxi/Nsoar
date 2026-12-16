/* ============================================================================
 * 错误处理
 * ============================================================================ */

/* iOS/tvOS 沙箱禁止子进程：Apple SDK 把 system/fork/exec/popen 标记为
 * unavailable（调用即编译错误）。运行时保留同一套 API 形状，但调用直接
 * 失败——与 Go 在不支持 os/exec 的平台上的行为一致。这里用宏屏蔽调用点，
 * 避免在头文件声明之外再引入不可用符号。 */
#ifdef __APPLE__
#include <TargetConditionals.h>
#if defined(TARGET_OS_IPHONE) && TARGET_OS_IPHONE
#define NSOAR_NO_SUBPROC 1
#define system(cmd) (-1)
#define fork() ((pid_t)-1)
#define execvp(file, argv) (-1)
#define execl(...) (-1)
#define popen(cmd, mode) ((FILE*)0)
#define pclose(f) (-1)
#define waitpid(pid, status, options) ((pid_t)-1)
#define kill(pid, sig) (-1)
#endif
#endif

/* 错误处理（log_error / unhandled_error / panic）已迁到 Nsoar
 * （src/runtime/nsr/mem.nsr，D248）。三者语义分明：
 *   panic            运行时崩溃，退出码 1
 *   unhandled_error  语言级错误边界（带错误类型的函数把错误交给 main），退出码 1
 *   log_error        只记录不终止
 * 这正是「错误处理自举」的一部分：错误边界由语言自己定义，不该由 C 决定。 */
void nsoar_log_error(const char* msg);
void nsoar_unhandled_error(const char* tag);
void nsoar_panic(const char* msg);

/* ============================================================================
 * 命令行参数（由生成的 main 入口写入 argc/argv）
 * ============================================================================ */

int nsoar_saved_argc = 0;
char** nsoar_saved_argv = NULL;

/* io_print / io_println 的实现已迁到 Nsoar（mem.nsr，D248）。
 * 下面两个是**平台转换垫片**：Windows 下 argv 是系统代码页（中文为 GBK），
 * 必须经 WideCharToMultiByte 转成 UTF-8，Nsoar 侧只负责取用。 */
long long nsoar_os_argc_c(void);
char* nsoar_os_arg_c(long long i);

/* 参数个数（含程序名） */
long long nsoar_os_argc_c(void) {
#ifdef _WIN32
    nsoar_init_wargs();
    if (nsoar_wide_argv) return (long long)nsoar_wide_argc;
#endif
    return (long long)nsoar_saved_argc;
}

/* 第 i 个参数（i=0 为程序名；越界返回空字符串；Windows 下为 UTF-8） */
char* nsoar_os_arg_c(long long i) {
#ifdef _WIN32
    nsoar_init_wargs();
    if (nsoar_wide_argv) {
        if (i < 0 || i >= (long long)nsoar_wide_argc || !nsoar_wide_argv[i]) {
            return nsoar_string_new("", 0);
        }
        const char* a = nsoar_wide_argv[i];
        return nsoar_string_new(a, (long long)strlen(a));
    }
#endif
    if (!nsoar_saved_argv || i < 0 || i >= (long long)nsoar_saved_argc) {
        return nsoar_string_new("", 0);
    }
    const char* a = nsoar_saved_argv[i];
    if (!a) return nsoar_string_new("", 0);
    return nsoar_string_new(a, (long long)strlen(a));
}

/* 当前可执行文件的绝对路径（os.Executable）。
 *
 * 为什么不直接用 argv[0]：argv[0] 可能只是裸名（`nsoar`），也可能是相对
 * 路径（`./nsoar.exe`）。工具链定位（toolchain.bundledDirs）要以 exe 的
 * **真实目录**为起点往上找 `../llvm`，必须拿到绝对路径。
 *
 * Windows：GetModuleFileNameW + WideCharToMultiByte（UTF-8）。
 * POSIX：   /proc/self/exe 的 readlink；不可用时回退 argv[0]。 */
char* nsoar_os_executable_c(void);
char* nsoar_os_executable_c(void) {
#ifdef _WIN32
    wchar_t buf[MAX_PATH * 4];
    DWORD n = GetModuleFileNameW(NULL, buf, (DWORD)(sizeof(buf) / sizeof(buf[0])));
    if (n == 0) {
        return nsoar_string_new("", 0);
    }
    int need = WideCharToMultiByte(CP_UTF8, 0, buf, (int)n, NULL, 0, NULL, NULL);
    if (need <= 0) {
        return nsoar_string_new("", 0);
    }
    char* out = (char*)malloc((size_t)need + 1);
    if (!out) {
        return nsoar_string_new("", 0);
    }
    WideCharToMultiByte(CP_UTF8, 0, buf, (int)n, out, need, NULL, NULL);
    out[need] = '\0';
    char* s = nsoar_string_new(out, (long long)need);
    free(out);
    return s;
#else
    char buf[4096];
    ssize_t n = readlink("/proc/self/exe", buf, sizeof(buf) - 1);
    if (n > 0) {
        buf[n] = '\0';
        return nsoar_string_new(buf, (long long)n);
    }
    /* 回退：argv[0]（可能是相对路径，调用方自行解析） */
    if (nsoar_saved_argc > 0 && nsoar_saved_argv && nsoar_saved_argv[0]) {
        const char* a = nsoar_saved_argv[0];
        return nsoar_string_new(a, (long long)strlen(a));
    }
    return nsoar_string_new("", 0);
#endif
}

/* 整数除法/取模/移位检查已改为**编译器直接发射 IR 指令**（D221，见
 * codegen.emitGuardedDivMod / emitGuardedShift）。它们是编译器语义底座：
 *   - 除零/对零取模 → 分支到 nsoar_panic（消息不变）
 *   - 有符号除数 -1 → Go 语义（商回绕 / 余数 0），避免 sdiv 的 UB
 *   - 移位位数为负或 >= 位宽 → panic
 * 用 IR 发射而非 C 函数，既消除自引用（Nsoar 的 `/` 不再依赖 C），
 * 也让 LLVM 能做常量传播与强度削减。原 C 实现已删除。 */

/* ============================================================================
 * IO 函数
 * ============================================================================ */

/* ---- 阻塞 I/O 函数经卸载点执行（见「阻塞 I/O 卸载」） ---- */

/* stdin 读取：read_line / read_int 已迁到 Nsoar（mem.nsr，D248）——
 * 与读文件同一套「堆上参数 + task->io_job 跨挂起」协议。
 *
 * read_float 仍留 C：Nsoar 当前的 `ptr.cast<float64>().load()` 代码生成有缺陷
 * （cast 后仍按 i8* 读），而 double 的位模式搬运依赖它。等修好 codegen 再迁。 */
char* nsoar_io_read_line(void);
long long nsoar_io_read_int(void);

typedef struct { double out; } NsoarReadFloatArgs;

static void nsoar_io_read_float_job(void* p) {
    NsoarReadFloatArgs* a = (NsoarReadFloatArgs*)p;
    double value = 0.0;
    if (scanf("%lf", &value) != 1) value = 0.0;
    a->out = value;
}

double nsoar_io_read_float(void) {
    NsoarTask* self = t_cur_task;
    if (self && self->stateless) {
        if (self->io_job) {
            NsoarReadFloatArgs* a = (NsoarReadFloatArgs*)self->io_arg;
            double out = a->out;
            free(a);
            free(self->io_job);
            self->io_job = NULL;
            self->io_arg = NULL;
            return out;
        }
        NsoarReadFloatArgs* a = (NsoarReadFloatArgs*)calloc(1, sizeof(*a));
        NsoarIoJob* job = (NsoarIoJob*)calloc(1, sizeof(*job));
        if (!a || !job) nsoar_panic("I/O 参数分配失败");
        job->fn = nsoar_io_read_float_job;
        job->arg = a;
        job->task = self;
        nsoar_io_offload_st(self, job, a);
        return 0.0;
    }
    NsoarReadFloatArgs a;
    a.out = 0.0;
    nsoar_io_offload(nsoar_io_read_float_job, &a);
    return a.out;
}

/* ============================================================================
 * 文件 IO 操作
 * ============================================================================ */

/* 读整个文件（read_file）与其 I/O 作业已迁到 Nsoar（mem.nsr / osReadFile、
 * readFileJob，D248）：作业地址用 mem.addressOf 提供，堆上的参数由
 * task->io_job / io_arg 承载（无栈挂起后 C 栈帧不存在）。 */
char* nsoar_os_read_file(const char* path);

/* ============================================================================
 * 子进程执行（os.Exec / os.ExecCapture）
 *
 * 用于工具链调用外部程序（clang / lld / 链接器）。
 *
 * **为什么必须有这一层**：编译器要在编译流程里调 clang，而 Nsoar 的
 * `extern fn` 只能声明 ABI 明确的符号——Windows 上要 `CreateProcessW`、
 * POSIX 上要 `fork+execvp`，两者的参数结构完全不同。把平台差异收敛在
 * 这一个函数里，Nsoar 侧只见「命令行字符串 → 退出码」。
 *
 * 语义与 libc `system()` 一致（阻塞等待、返回退出码），但：
 *   - POSIX 上用 WEXITSTATUS 解包，返回真实的进程退出码（`system` 返回的
 *     是 wait status，需宏解包，容易用错）；
 *   - Windows 上直接用 `system()`（cmd /c 语义，路径含空格要自己加引号）。
 *
 * 返回值：进程退出码（0 = 成功）；-1 表示无法启动子进程。
 * ============================================================================ */

int nsoar_os_exec_c(const char* cmd);

int nsoar_os_exec_c(const char* cmd) {
    if (cmd == NULL) {
        return -1;
    }
#ifdef _WIN32
    /* system() 在 MSVCRT 下返回的是子进程退出码本身（不是 wait status）。 */
    return system(cmd);
#else
    int st = system(cmd);
    if (st == -1) {
        return -1;
    }
    if (WIFEXITED(st)) {
        return WEXITSTATUS(st);
    }
    /* 被信号终止：返回 -1（调用方按失败处理）。 */
    return -1;
#endif
}

/* os.Exec 不再有运行时中间层（D251）：
 *   std/os 包直接 `extern fn exit(code int32)` 调 libc，
 * 与 Rust 的 `extern "C" { fn exit(i32) -> !; }`、Zig 的 `c.exit(0)` 同构。
 * 之前的链路是 os.Exit → __os_exit intrinsic → nsoar_os_exit(C)
 *                  → exit()，中间两层都只做类型转换，已全部删除。 */

/* ============================================================================
 * 带超时的子进程执行（os.ExecTimeout）
 *
 * 为什么不能只用 system()：system() 阻塞到子进程结束，无法中断。工具链探测
 * （clang -c 空源试编译）可能因环境异常卡死，没有超时就会把编译器本身挂住。
 *
 * 实现：
 *   Windows —— CreateProcessW + WaitForSingleObject(timeout) + TerminateProcess
 *   POSIX   —— fork + execvp + waitpid(WNOHANG) 轮询 + kill(SIGKILL)
 *
 * 返回：
 *   >= 0  子进程退出码
 *   -1    启动失败
 *   -2    超时（已强杀）
 *
 * 注意：Windows 上不用 system() 是因为它无法在超时后杀掉整个进程树；
 * 这里用 CreateProcessW 直接管理子进程句柄（cmd.exe /c 解析命令行）。
 * ============================================================================ */

long long nsoar_os_exec_timeout_c(const char* cmd, long long timeoutMs);

long long nsoar_os_exec_timeout_c(const char* cmd, long long timeoutMs) {
    if (cmd == NULL) {
        return -1;
    }
#ifdef _WIN32
    /* 用 cmd.exe /c 执行，与 system() 的语义一致（支持 shell 语法）。 */
    char line[8192];
    snprintf(line, sizeof(line), "cmd.exe /c %s", cmd);

    STARTUPINFOA si;
    PROCESS_INFORMATION pi;
    ZeroMemory(&si, sizeof(si));
    si.cb = sizeof(si);
    ZeroMemory(&pi, sizeof(pi));
    if (!CreateProcessA(NULL, line, NULL, NULL, FALSE, 0, NULL, NULL, &si, &pi)) {
        return -1;
    }
    DWORD waitMs = (timeoutMs <= 0) ? INFINITE : (DWORD)timeoutMs;
    DWORD wr = WaitForSingleObject(pi.hProcess, waitMs);
    if (wr == WAIT_TIMEOUT) {
        TerminateProcess(pi.hProcess, 1);
        WaitForSingleObject(pi.hProcess, 5000);
        CloseHandle(pi.hProcess);
        CloseHandle(pi.hThread);
        return -2;
    }
    DWORD code = 0;
    GetExitCodeProcess(pi.hProcess, &code);
    CloseHandle(pi.hProcess);
    CloseHandle(pi.hThread);
    return (long long)code;
#else
    pid_t pid = fork();
    if (pid < 0) {
        return -1;
    }
    if (pid == 0) {
        /* 子进程：execvp 走 /bin/sh -c，与 system() 语义一致。 */
        execl("/bin/sh", "sh", "-c", cmd, (char*)NULL);
        _exit(127);
    }
    long long waited = 0;
    const long long step = 10; /* 10ms 轮询 */
    for (;;) {
        int st = 0;
        pid_t r = waitpid(pid, &st, WNOHANG);
        if (r == pid) {
            if (WIFEXITED(st)) {
                return (long long)WEXITSTATUS(st);
            }
            return -1;
        }
        if (r < 0) {
            return -1;
        }
        if (timeoutMs > 0 && waited >= timeoutMs) {
            kill(pid, SIGKILL);
            waitpid(pid, &st, 0);
            return -2;
        }
        struct timespec ts;
        ts.tv_sec = step / 1000;
        ts.tv_nsec = (step % 1000) * 1000000L;
        nanosleep(&ts, NULL);
        waited += step;
    }
#endif
}

/* ============================================================================
 * 临时文件（os.CreateTemp）
 *
 * 返回新建的临时文件路径（调用方负责创建后写入与删除）。失败返回空串。
 *
 * Windows：GetTempPathW + GetTempFileNameW（原子创建，避免并发同名）
 * POSIX：  mkstemp
 * ============================================================================ */

char* nsoar_os_create_temp_c(const char* pattern);

char* nsoar_os_create_temp_c(const char* pattern) {
    if (pattern == NULL) {
        pattern = "nsoar";
    }
#ifdef _WIN32
    wchar_t tmpDir[MAX_PATH + 1];
    DWORD n = GetTempPathW(MAX_PATH, tmpDir);
    if (n == 0 || n > MAX_PATH) {
        return nsoar_string_new("", 0);
    }
    /* 前缀转宽字符（只取 pattern 的最后一段，去目录） */
    const char* base = pattern;
    for (const char* p = pattern; *p; ++p) {
        if (*p == '/' || *p == '\\') {
            base = p + 1;
        }
    }
    wchar_t wprefix[MAX_PATH + 1];
    int wl = MultiByteToWideChar(CP_UTF8, 0, base, -1, wprefix, MAX_PATH);
    if (wl <= 0) {
        return nsoar_string_new("", 0);
    }
    wchar_t tmpFile[MAX_PATH + 1];
    if (GetTempFileNameW(tmpDir, wprefix, 0, tmpFile) == 0) {
        return nsoar_string_new("", 0);
    }
    int need = WideCharToMultiByte(CP_UTF8, 0, tmpFile, -1, NULL, 0, NULL, NULL);
    if (need <= 0) {
        return nsoar_string_new("", 0);
    }
    char* out = (char*)malloc((size_t)need);
    if (!out) {
        return nsoar_string_new("", 0);
    }
    WideCharToMultiByte(CP_UTF8, 0, tmpFile, -1, out, need, NULL, NULL);
    char* s = nsoar_string_new(out, (long long)strlen(out));
    free(out);
    return s;
#else
    char tmpl[4096];
    const char* tmpDir = getenv("TMPDIR");
    if (!tmpDir || !*tmpDir) {
        tmpDir = "/tmp";
    }
    snprintf(tmpl, sizeof(tmpl), "%s/%sXXXXXX", tmpDir, pattern);
    int fd = mkstemp(tmpl);
    if (fd < 0) {
        return nsoar_string_new("", 0);
    }
    close(fd);
    return nsoar_string_new(tmpl, (long long)strlen(tmpl));
#endif
}

/* ============================================================================
 * panic 位置信息（D254）
 *
 * codegen 在每个函数入口把「文件:行」写到下面两个全局槽，panic 时读出来
 * 就是崩溃点所在的函数。不依赖任何调试格式（DWARF/PDB 都不需要），
 * release 构建同样有效。
 *
 * 之所以只有「函数入口」而不是逐语句：逐语句会让每条语句多一次全局写，
 * 对热循环是实打实的开销。函数 + 错误消息在绝大多数情况下已足够定位。
 * ============================================================================ */

/* 线程局部（D259）：codegen 在每次可能 panic 的数组访问/赋值前写这两个槽。
 * 若它们是普通全局，多个 worker 线程会向同一 cache line 反复写入 →
 * 严重的伪共享/缓存行争用。实测 longlived 读数组 64M 次 = 1.86s，改 TLS
 * 后降到 ~100ms 量级。panic 消息只需读取「本线程」的位置，TLS 语义正确。 */
NSOAR_THREAD_LOCAL const char* nsoar_dbg_cur_file = "";
NSOAR_THREAD_LOCAL long long nsoar_dbg_cur_line = 0;

const char* nsoar_dbg_current_file(void) {
    return nsoar_dbg_cur_file ? nsoar_dbg_cur_file : "";
}

long long nsoar_dbg_current_line(void) {
    return nsoar_dbg_cur_line;
}

/* nsoar_plat_exit_hard：从**任意线程**立即终止整个进程。
 *
 * 为什么不能直接用 libc 的 exit()：panic 可能发生在 worker 线程上（任务里的
 * 契约违约），而 exit() 要跑 atexit 钩子并卸载 DLL，此时其他 worker 仍在
 * 同一份 CRT 里跑 → 互相等待，**进程永不退出**（实测 SPSC 契约用例 panic
 * 消息已打印、进程却挂住不返回）。_exit/_Exit 跳过这些收尾，直接 _ExitProcess
 * / exit_group，语义正是「panic 即终止」。 */
void nsoar_plat_exit_hard(long long code) {
#if defined(_WIN32)
    _exit((int)code);
#else
    _exit((int)code);
#endif
}

/* codegen 在函数入口调它（比直接写两个全局少一条指令，也便于加钩子）。 */
void nsoar_dbg_set_pos(const char* file, long long line) {
    nsoar_dbg_cur_file = file;
    nsoar_dbg_cur_line = line;
}

/* 当前平台是否 Windows（os.IsWindows）。编译期常量，无运行时开销。 */
int nsoar_os_is_windows_c(void);
int nsoar_os_is_windows_c(void) {
#ifdef _WIN32
    return 1;
#else
    return 0;
#endif
}

/* ===== SHA-256（nsoar module 包 nsoar.lock 校验和用）===== */

/* 自包含 SHA-256（FIPS 180-4，公有领域算法）。
 * nsoar_sha256_hex(data, n) 返回 malloc 的 "sha256:" + 64 位小写十六进制串。
 * 调用方（Nsoar 侧 mem 包装）负责释放。 */
typedef struct {
    uint32_t state[8];
    uint64_t bitlen;
    unsigned char data[64];
    uint32_t datalen;
} nsoar_sha256_ctx;

static const uint32_t nsoar_sha256_k[64] = {
    0x428a2f98,0x71374491,0xb5c0fbcf,0xe9b5dba5,0x3956c25b,0x59f111f1,0x923f82a4,0xab1c5ed5,
    0xd807aa98,0x12835b01,0x243185be,0x550c7dc3,0x72be5d74,0x80deb1fe,0x9bdc06a7,0xc19bf174,
    0xe49b69c1,0xefbe4786,0x0fc19dc6,0x240ca1cc,0x2de92c6f,0x4a7484aa,0x5cb0a9dc,0x76f988da,
    0x983e5152,0xa831c66d,0xb00327c8,0xbf597fc7,0xc6e00bf3,0xd5a79147,0x06ca6351,0x14292967,
    0x27b70a85,0x2e1b2138,0x4d2c6dfc,0x53380d13,0x650a7354,0x766a0abb,0x81c2c92e,0x92722c85,
    0xa2bfe8a1,0xa81a664b,0xc24b8b70,0xc76c51a3,0xd192e819,0xd6990624,0xf40e3585,0x106aa070,
    0x19a4c116,0x1e376c08,0x2748774c,0x34b0bcb5,0x391c0cb3,0x4ed8aa4a,0x5b9cca4f,0x682e6ff3,
    0x748f82ee,0x78a5636f,0x84c87814,0x8cc70208,0x90befffa,0xa4506ceb,0xbef9a3f7,0xc67178f2
};

#define NSR_SHA256_ROTR(x,n) (((x)>>(n))|((x)<<(32-(n))))
#define NSR_SHA256_SHR(x,n) ((x)>>(n))

static void nsoar_sha256_transform(nsoar_sha256_ctx* c, const unsigned char* data) {
    uint32_t m[64];
    int i, j;
    for (i = 0, j = 0; i < 16; i++, j += 4) {
        m[i] = ((uint32_t)data[j] << 24) | ((uint32_t)data[j+1] << 16) |
               ((uint32_t)data[j+2] << 8) | ((uint32_t)data[j+3]);
    }
    for (; i < 64; i++) {
        uint32_t s0 = NSR_SHA256_ROTR(m[i-15], 7) ^ NSR_SHA256_ROTR(m[i-15], 18) ^ NSR_SHA256_SHR(m[i-15], 3);
        uint32_t s1 = NSR_SHA256_ROTR(m[i-2], 17) ^ NSR_SHA256_ROTR(m[i-2], 19) ^ NSR_SHA256_SHR(m[i-2], 10);
        m[i] = m[i-16] + s0 + m[i-7] + s1;
    }
    uint32_t a = c->state[0], b = c->state[1], cc = c->state[2], d = c->state[3];
    uint32_t e = c->state[4], f = c->state[5], g = c->state[6], h = c->state[7];
    for (i = 0; i < 64; i++) {
        uint32_t S1 = NSR_SHA256_ROTR(e, 6) ^ NSR_SHA256_ROTR(e, 11) ^ NSR_SHA256_ROTR(e, 25);
        uint32_t ch = (e & f) ^ ((~e) & g);
        uint32_t t1 = h + S1 + ch + nsoar_sha256_k[i] + m[i];
        uint32_t S0 = NSR_SHA256_ROTR(a, 2) ^ NSR_SHA256_ROTR(a, 13) ^ NSR_SHA256_ROTR(a, 22);
        uint32_t maj = (a & b) ^ (a & cc) ^ (b & cc);
        uint32_t t2 = S0 + maj;
        h = g; g = f; f = e; e = d + t1;
        d = cc; cc = b; b = a; a = t1 + t2;
    }
    c->state[0] += a; c->state[1] += b; c->state[2] += cc; c->state[3] += d;
    c->state[4] += e; c->state[5] += f; c->state[6] += g; c->state[7] += h;
}

static void nsoar_sha256_init(nsoar_sha256_ctx* c) {
    c->datalen = 0;
    c->bitlen = 0;
    c->state[0] = 0x6a09e667; c->state[1] = 0xbb67ae85; c->state[2] = 0x3c6ef372; c->state[3] = 0xa54ff53a;
    c->state[4] = 0x510e527f; c->state[5] = 0x9b05688c; c->state[6] = 0x1f83d9ab; c->state[7] = 0x5be0cd19;
}

static void nsoar_sha256_update(nsoar_sha256_ctx* c, const unsigned char* data, size_t len) {
    size_t i;
    for (i = 0; i < len; i++) {
        c->data[c->datalen++] = data[i];
        if (c->datalen == 64) {
            nsoar_sha256_transform(c, c->data);
            c->bitlen += 512;
            c->datalen = 0;
        }
    }
}

static void nsoar_sha256_final(nsoar_sha256_ctx* c, unsigned char hash[32]) {
    uint32_t i = c->datalen;
    c->bitlen += (uint64_t)c->datalen * 8;
    if (c->datalen < 56) {
        c->data[i++] = 0x80;
        while (i < 56) c->data[i++] = 0;
    } else {
        c->data[i++] = 0x80;
        while (i < 64) c->data[i++] = 0;
        nsoar_sha256_transform(c, c->data);
        memset(c->data, 0, 56);
    }
    for (i = 0; i < 8; i++) {
        c->data[63 - i] = (unsigned char)(c->bitlen >> (i * 8));
    }
    nsoar_sha256_transform(c, c->data);
    for (i = 0; i < 4; i++) {
        hash[i]      = (unsigned char)((c->state[0] >> (24 - i * 8)) & 0xff);
        hash[i + 4]  = (unsigned char)((c->state[1] >> (24 - i * 8)) & 0xff);
        hash[i + 8]  = (unsigned char)((c->state[2] >> (24 - i * 8)) & 0xff);
        hash[i + 12] = (unsigned char)((c->state[3] >> (24 - i * 8)) & 0xff);
        hash[i + 16] = (unsigned char)((c->state[4] >> (24 - i * 8)) & 0xff);
        hash[i + 20] = (unsigned char)((c->state[5] >> (24 - i * 8)) & 0xff);
        hash[i + 24] = (unsigned char)((c->state[6] >> (24 - i * 8)) & 0xff);
        hash[i + 28] = (unsigned char)((c->state[7] >> (24 - i * 8)) & 0xff);
    }
}

/* Nsoar 字符串长度：布局 [rc:8][len:8][bytes...]，指针指向 bytes。
 * 不能用 strlen——字符串可以包含 NUL（文件/网络二进制数据）。 */
static long long nsoar_cstr_len(const char* s) {
    long long len;
    if (!s) return 0;
    memcpy(&len, s - 8, sizeof(len));
    return len > 0 ? len : 0;
}

/* 返回 malloc 的 "sha256:" + 64 hex 字符；失败返回 NULL。 */
char* nsoar_hash_sha256_hex(const char* data) {
    static const char hexd[] = "0123456789abcdef";
    nsoar_sha256_ctx c;
    unsigned char hash[32];
    char* out = (char*)malloc(7 + 64 + 1);
    int i;
    if (!out) return NULL;
    nsoar_sha256_init(&c);
    nsoar_sha256_update(&c, (const unsigned char*)data, (size_t)nsoar_cstr_len(data));
    nsoar_sha256_final(&c, hash);
    memcpy(out, "sha256:", 7);
    for (i = 0; i < 32; i++) {
        out[7 + i*2]     = hexd[(hash[i] >> 4) & 0xf];
        out[7 + i*2 + 1] = hexd[hash[i] & 0xf];
    }
    out[7 + 64] = '\0';
    {
        char* s = nsoar_string_new(out, (long long)strlen(out));
        free(out);
        return s;
    }
}

/* 32 字节 SHA-256 原始摘要（二进制安全；HMAC 用）。 */
char* nsoar_hash_sha256_raw(const char* data) {
    nsoar_sha256_ctx c;
    unsigned char hash[32];
    nsoar_sha256_init(&c);
    nsoar_sha256_update(&c, (const unsigned char*)data, (size_t)nsoar_cstr_len(data));
    nsoar_sha256_final(&c, hash);
    return nsoar_string_new((const char*)hash, 32);
}

/* ===== 子进程执行并捕获输出（nsoar test / nsoar build 用）===== */
/*
 * 分两次调用取结果：__os_exec_capture_run 执行并缓存，然后分别取退出码与文本。
 * 进程级静态缓冲——编译器的子进程调用是串行单线程的（测试框架也是），
 * 因此不需要锁；这与 Go 侧每次新建 bytes.Buffer 的语义等价。
 */
static char* nsoar_cap_buf = NULL;
static long long nsoar_cap_code = -1;

/* nsoar_os_exec_capture_code 执行命令并缓存输出，返回退出码。 */
long long nsoar_os_exec_capture_code(const char* cmd);
long long nsoar_os_exec_capture_code(const char* cmd) {
    if (nsoar_cap_buf != NULL) { free(nsoar_cap_buf); nsoar_cap_buf = NULL; }
    nsoar_cap_code = -1;
    if (cmd == NULL) return -1;
#ifdef _WIN32
    FILE* p = _popen(cmd, "r");
#else
    FILE* p = popen(cmd, "r");
#endif
    if (p == NULL) return -1;
    size_t cap = 4096;
    size_t n = 0;
    char* buf = (char*)malloc(cap);
    if (buf == NULL) {
#ifdef _WIN32
        _pclose(p);
#else
        pclose(p);
#endif
        return -1;
    }
    for (;;) {
        if (n + 2048 + 1 > cap) {
            cap *= 2;
            char* nb = (char*)realloc(buf, cap);
            if (nb == NULL) { free(buf);
#ifdef _WIN32
                _pclose(p);
#else
                pclose(p);
#endif
                return -1; }
            buf = nb;
        }
        size_t got = fread(buf + n, 1, 2048, p);
        n += got;
        if (got < 2048) break;
    }
    buf[n] = 0;
#ifdef _WIN32
    int rc = _pclose(p);
#else
    int st = pclose(p);
    int rc = -1;
    if (st != -1 && WIFEXITED(st)) rc = WEXITSTATUS(st);
#endif
    nsoar_cap_buf = buf;
    nsoar_cap_code = (long long)rc;
    return nsoar_cap_code;
}

/* nsoar_os_exec_capture_text 取上次执行的输出（Nsoar 字符串，ARC 管理）。 */
char* nsoar_os_exec_capture_text(void);
char* nsoar_os_exec_capture_text(void) {
    if (nsoar_cap_buf == NULL) {
        return nsoar_string_new("", 0);
    }
    return nsoar_string_new(nsoar_cap_buf, (long long)strlen(nsoar_cap_buf));
}

/* ===== 用户缓存目录 / 进程号（os.UserCacheDir / os.Getpid）===== */

/* nsoar_os_user_cache_dir 返回用户缓存根目录（Nsoar 字符串，ARC 管理）。
 * Windows: %LOCALAPPDATA%；POSIX: $XDG_CACHE_HOME 或 $HOME/.cache。 */
char* nsoar_os_user_cache_dir(void);
char* nsoar_os_user_cache_dir(void) {
    char buf[4096];
#ifdef _WIN32
    DWORD n = GetEnvironmentVariableA("LOCALAPPDATA", buf, (DWORD)sizeof(buf));
    if (n > 0 && n < sizeof(buf)) {
        return nsoar_string_new(buf, (long long)n);
    }
    n = GetEnvironmentVariableA("USERPROFILE", buf, (DWORD)sizeof(buf));
    if (n > 0 && n < sizeof(buf)) {
        /* <profile>\AppData\Local */
        size_t len = (size_t)n;
        const char* suffix = "\\AppData\\Local";
        if (len + strlen(suffix) + 1 < sizeof(buf)) {
            memcpy(buf + len, suffix, strlen(suffix) + 1);
            return nsoar_string_new(buf, (long long)(len + strlen(suffix)));
        }
    }
    return nsoar_string_new("", 0);
#else
    const char* xdg = getenv("XDG_CACHE_HOME");
    if (xdg != NULL && xdg[0] != '\0') {
        return nsoar_string_new(xdg, (long long)strlen(xdg));
    }
    const char* home = getenv("HOME");
    if (home != NULL && home[0] != '\0') {
        snprintf(buf, sizeof(buf), "%s/.cache", home);
        return nsoar_string_new(buf, (long long)strlen(buf));
    }
    return nsoar_string_new("/tmp", 4);
#endif
}

/* nsoar_os_getpid 当前进程号。 */
long long nsoar_os_getpid(void);
long long nsoar_os_getpid(void) {
#ifdef _WIN32
    return (long long)GetCurrentProcessId();
#else
    return (long long)getpid();
#endif
}

/* nsoar_os_temp_dir 系统临时目录（Nsoar 字符串）。 */
char* nsoar_os_temp_dir(void);
char* nsoar_os_temp_dir(void) {
#ifdef _WIN32
    char buf[4096];
    DWORD n = GetTempPathA((DWORD)sizeof(buf), buf);
    if (n > 0) {
        /* 去掉末尾分隔符（反斜杠或正斜杠） */
        while (n > 1 && (buf[n-1] == 92 || buf[n-1] == '/')) n--;
        return nsoar_string_new(buf, (long long)n);
    }
    return nsoar_string_new(".", 1);
#else
    const char* t = getenv("TMPDIR");
    if (t == NULL || t[0] == '\0') t = "/tmp";
    return nsoar_string_new(t, (long long)strlen(t));
#endif
}


/* 指定有效数字位数的浮点格式化（JSON 最短往返用；std fmt.ToStringPrec）。
 * prec 限制在 [1,17]；%.*g 与 Nsoar 的 %g 语义一致。 */
char* nsoar_float_to_string_prec(double v, long long prec) {
    char buf[64];
    int p = (int)prec;
    if (p < 1) p = 1;
    if (p > 17) p = 17;
    snprintf(buf, sizeof(buf), "%.*g", p, v);
    return nsoar_string_new(buf, (long long)strlen(buf));
}

/* ============================================================================
 * 子进程管道（os.StartProcess）
 *
 * 原型：创建 stdin/stdout/stderr 三条管道，用 shell 语义启动子进程。
 * Windows：CreatePipe + CreateProcessA(cmd.exe /c)
 * POSIX：pipe + fork + dup2 + execl(/bin/sh -c)
 *
 * 读/写是**阻塞**调用；调用方必须先读再等，否则子进程可能写满管道死锁。
 * 句柄由 Nsoar 侧 Process 包装管理（Close/Free 释放）。
 * ============================================================================ */

#define NSOAR_PROC_MAGIC 0x4E5350524F43ULL /* "NSPROC" */

typedef struct NsoarProc {
    unsigned long long magic;
    int stdin_open;
#ifdef _WIN32
    PROCESS_INFORMATION pi;
    HANDLE in_w;   /* 父 → 子 stdin */
    HANDLE out_r;  /* 子 stdout → 父 */
    HANDLE err_r;  /* 子 stderr → 父 */
#else
    pid_t pid;
    int in_w;
    int out_r;
    int err_r;
    int waited;
    long long exit_code;
#endif
} NsoarProc;

static NsoarProc* nsoar_proc_of(long long h) {
    NsoarProc* p = (NsoarProc*)(intptr_t)h;
    if (!p || p->magic != NSOAR_PROC_MAGIC) return NULL;
    return p;
}

/* 启动子进程；失败返回 0。 */
long long nsoar_os_proc_start(const char* cmd) {
    if (!cmd || !*cmd) return 0;
    NsoarProc* p = (NsoarProc*)calloc(1, sizeof(NsoarProc));
    if (!p) return 0;
    p->magic = NSOAR_PROC_MAGIC;
    p->stdin_open = 1;
#ifdef _WIN32
    SECURITY_ATTRIBUTES sa;
    memset(&sa, 0, sizeof(sa));
    sa.nLength = sizeof(sa);
    sa.bInheritHandle = TRUE;
    HANDLE in_r = NULL, out_w = NULL, err_w = NULL;
    if (!CreatePipe(&in_r, &p->in_w, &sa, 0) ||
        !CreatePipe(&p->out_r, &out_w, &sa, 0) ||
        !CreatePipe(&p->err_r, &err_w, &sa, 0)) {
        if (in_r) CloseHandle(in_r);
        if (out_w) CloseHandle(out_w);
        if (err_w) CloseHandle(err_w);
        free(p);
        return 0;
    }
    /* 父进程持有的端点不继承，否则子进程退出后读端永远等不到 EOF。 */
    SetHandleInformation(p->in_w, HANDLE_FLAG_INHERIT, 0);
    SetHandleInformation(p->out_r, HANDLE_FLAG_INHERIT, 0);
    SetHandleInformation(p->err_r, HANDLE_FLAG_INHERIT, 0);

    char line[8192];
    snprintf(line, sizeof(line), "cmd.exe /c %s", cmd);

    STARTUPINFOA si;
    memset(&si, 0, sizeof(si));
    si.cb = sizeof(si);
    si.dwFlags = STARTF_USESTDHANDLES;
    si.hStdInput = in_r;
    si.hStdOutput = out_w;
    si.hStdError = err_w;
    ZeroMemory(&p->pi, sizeof(p->pi));
    BOOL ok = CreateProcessA(NULL, line, NULL, NULL, TRUE, 0, NULL, NULL, &si, &p->pi);
    CloseHandle(in_r);
    CloseHandle(out_w);
    CloseHandle(err_w);
    if (!ok) {
        CloseHandle(p->in_w);
        CloseHandle(p->out_r);
        CloseHandle(p->err_r);
        free(p);
        return 0;
    }
#else
    int in[2], out[2], err[2];
    if (pipe(in) != 0 || pipe(out) != 0 || pipe(err) != 0) {
        return 0;
    }
    pid_t pid = fork();
    if (pid < 0) {
        close(in[0]); close(in[1]);
        close(out[0]); close(out[1]);
        close(err[0]); close(err[1]);
        free(p);
        return 0;
    }
    if (pid == 0) {
        dup2(in[0], 0);
        dup2(out[1], 1);
        dup2(err[1], 2);
        close(in[0]); close(in[1]);
        close(out[0]); close(out[1]);
        close(err[0]); close(err[1]);
        execl("/bin/sh", "sh", "-c", cmd, (char*)NULL);
        _exit(127);
    }
    p->pid = pid;
    p->in_w = in[1];
    p->out_r = out[0];
    p->err_r = err[0];
    p->waited = 0;
    p->exit_code = -1;
    close(in[0]);
    close(out[1]);
    close(err[1]);
#endif
    return (long long)(intptr_t)p;
}

/* 子进程管道 I/O：任务上下文交给 I/O 线程池；无栈后端在堆上保存
 * job/args 并挂起，恢复后重入取结果（与 net.Read / os.ReadFile 同型）。
 * 直接在当前 worker 上 read/write 会占住线程，多个子进程并发时拖住调度器。 */

#ifdef _WIN32
typedef HANDLE NsoarProcPipe;
static long long nsoar_proc_pipe_read(NsoarProcPipe fd, char* buf, long long cap) {
    DWORD got = 0;
    if (fd == NULL || !ReadFile(fd, buf, (DWORD)cap, &got, NULL)) return -1;
    return (long long)got;
}
static long long nsoar_proc_pipe_write(NsoarProcPipe fd, const char* data, long long len) {
    DWORD written = 0;
    if (fd == NULL || !WriteFile(fd, data, (DWORD)len, &written, NULL)) return -1;
    return (long long)written;
}
#else
typedef int NsoarProcPipe;
static long long nsoar_proc_pipe_read(NsoarProcPipe fd, char* buf, long long cap) {
    if (fd < 0) return -1;
    ssize_t n = read(fd, buf, (size_t)cap);
    return (long long)n;
}
static long long nsoar_proc_pipe_write(NsoarProcPipe fd, const char* data, long long len) {
    if (fd < 0) return -1;
    ssize_t n = write(fd, data, (size_t)len);
    return (long long)n;
}
#endif

typedef struct {
    NsoarProcPipe pipe;
    long long cap;
    char* out; /* nsoar_string_new 结果；NULL = EOF/错误 */
} NsoarProcReadArgs;

static void nsoar_os_proc_read_job(void* p) {
    NsoarProcReadArgs* a = (NsoarProcReadArgs*)p;
    long long cap = a->cap;
    if (cap <= 0) cap = 65536;
    if (cap > (1 << 20)) cap = 1 << 20;
    char* buf = (char*)malloc((size_t)cap);
    if (!buf) return;
    long long n = nsoar_proc_pipe_read(a->pipe, buf, cap);
    if (n > 0) a->out = nsoar_string_new(buf, n);
    free(buf);
}

static char* nsoar_os_proc_read_pipe(NsoarProcPipe pipe, long long max) {
    long long cap = max;
    if (cap <= 0) cap = 65536;
    if (cap > (1 << 20)) cap = 1 << 20;
    NsoarTask* self = t_cur_task;
    if (self && self->stateless) {
        if (self->io_job) {
            NsoarProcReadArgs* a = (NsoarProcReadArgs*)self->io_arg;
            char* out = a->out;
            free(a);
            free(self->io_job);
            self->io_job = NULL;
            self->io_arg = NULL;
            if (!out) return nsoar_string_new("", 0);
            return out;
        }
        NsoarProcReadArgs* a = (NsoarProcReadArgs*)calloc(1, sizeof(*a));
        NsoarIoJob* job = (NsoarIoJob*)calloc(1, sizeof(*job));
        if (!a || !job) nsoar_panic("os.Process: 读取参数分配失败");
        a->pipe = pipe;
        a->cap = cap;
        job->fn = nsoar_os_proc_read_job;
        job->arg = a;
        job->task = self;
        nsoar_io_offload_st(self, job, a);
        return nsoar_string_new("", 0); /* 挂起；恢复后重入取结果 */
    }
    NsoarProcReadArgs a;
    a.pipe = pipe;
    a.cap = cap;
    a.out = NULL;
    nsoar_io_offload(nsoar_os_proc_read_job, &a);
    if (!a.out) return nsoar_string_new("", 0);
    return a.out;
}

char* nsoar_os_proc_read(long long h, long long max) {
    NsoarProc* p = nsoar_proc_of(h);
    if (!p) return nsoar_string_new("", 0);
    return nsoar_os_proc_read_pipe(p->out_r, max);
}

char* nsoar_os_proc_read_err(long long h, long long max) {
    NsoarProc* p = nsoar_proc_of(h);
    if (!p) return nsoar_string_new("", 0);
    return nsoar_os_proc_read_pipe(p->err_r, max);
}

typedef struct {
    NsoarProcPipe pipe;
    char* data;    /* 无栈模式：堆副本；同步模式：指向调用者数据 */
    long long len;
    long long out; /* 已写字节数；<0 失败 */
} NsoarProcWriteArgs;

static void nsoar_os_proc_write_job(void* p) {
    NsoarProcWriteArgs* a = (NsoarProcWriteArgs*)p;
    long long total = 0;
    while (total < a->len) {
        long long n = nsoar_proc_pipe_write(a->pipe, a->data + total, a->len - total);
        if (n <= 0) break;
        total += n;
    }
    a->out = (a->len == 0) ? 0 : (total > 0 ? total : -1);
}

long long nsoar_os_proc_write(long long h, const char* data, long long len) {
    NsoarProc* p = nsoar_proc_of(h);
    if (!p || !p->stdin_open || !data || len < 0) return -1;
    if (len == 0) return 0;
    NsoarTask* self = t_cur_task;
    if (self && self->stateless) {
        if (self->io_job) {
            NsoarProcWriteArgs* a = (NsoarProcWriteArgs*)self->io_arg;
            long long out = a->out;
            free(a->data);
            free(a);
            free(self->io_job);
            self->io_job = NULL;
            self->io_arg = NULL;
            return out;
        }
        NsoarProcWriteArgs* a = (NsoarProcWriteArgs*)calloc(1, sizeof(*a));
        NsoarIoJob* job = (NsoarIoJob*)calloc(1, sizeof(*job));
        char* copy = (char*)malloc((size_t)len);
        if (!a || !job || !copy) nsoar_panic("os.Process: 写入参数分配失败");
        memcpy(copy, data, (size_t)len);
        a->pipe = p->in_w;
        a->data = copy;
        a->len = len;
        a->out = -1;
        job->fn = nsoar_os_proc_write_job;
        job->arg = a;
        job->task = self;
        nsoar_io_offload_st(self, job, a);
        return 0; /* 挂起；恢复后重入取结果 */
    }
    NsoarProcWriteArgs a;
    a.pipe = p->in_w;
    a.data = (char*)data;
    a.len = len;
    a.out = -1;
    nsoar_io_offload(nsoar_os_proc_write_job, &a);
    return a.out;
}
/* 关闭 stdin（子进程看到 EOF）。重复调用安全。 */
void nsoar_os_proc_close_stdin(long long h) {
    NsoarProc* p = nsoar_proc_of(h);
    if (!p || !p->stdin_open) return;
    p->stdin_open = 0;
#ifdef _WIN32
    CloseHandle(p->in_w);
    p->in_w = NULL;
#else
    close(p->in_w);
    p->in_w = -1;
#endif
}

/* 等待子进程结束，返回退出码；失败/已关闭返回 -1。 */
long long nsoar_os_proc_wait(long long h) {
    NsoarProc* p = nsoar_proc_of(h);
    if (!p) return -1;
#ifdef _WIN32
    if (p->pi.hProcess) {
        WaitForSingleObject(p->pi.hProcess, INFINITE);
        DWORD code = 0;
        GetExitCodeProcess(p->pi.hProcess, &code);
        return (long long)code;
    }
    return -1;
#else
    if (p->waited) return p->exit_code;
    int st = 0;
    if (waitpid(p->pid, &st, 0) != p->pid) return -1;
    p->waited = 1;
    if (WIFEXITED(st)) p->exit_code = (long long)WEXITSTATUS(st);
    else p->exit_code = -1;
    return p->exit_code;
#endif
}

/* 强杀子进程（不等退出码）。 */
void nsoar_os_proc_kill(long long h) {
    NsoarProc* p = nsoar_proc_of(h);
    if (!p) return;
#ifdef _WIN32
    if (p->pi.hProcess) TerminateProcess(p->pi.hProcess, 1);
#else
    kill(p->pid, SIGKILL);
#endif
}

/* 释放进程句柄（关闭管道与进程句柄；不等待）。 */
void nsoar_os_proc_close(long long h) {
    NsoarProc* p = nsoar_proc_of(h);
    if (!p) return;
    nsoar_os_proc_close_stdin(h);
#ifdef _WIN32
    if (p->out_r) CloseHandle(p->out_r);
    if (p->err_r) CloseHandle(p->err_r);
    if (p->pi.hProcess) CloseHandle(p->pi.hProcess);
    if (p->pi.hThread) CloseHandle(p->pi.hThread);
#else
    if (p->out_r >= 0) close(p->out_r);
    if (p->err_r >= 0) close(p->err_r);
#endif
    p->magic = 0;
    free(p);
}

/* ============================================================================
 * argv 数组启动（os.StartProcessArgv）
 *
 * 不经 shell：exe + 参数数组直接交给 CreateProcess/execv，避免引号与空格
 * 转义问题。args 不含 argv[0]（程序名由 exe 提供）。
 * ============================================================================ */

#ifdef _WIN32
/* 按 Windows 命令行规则追加一个带引号参数（简化版：引号前反斜杠成对加倍）。 */
static void nsoar_proc_append_arg(char* out, size_t cap, size_t* pos, const char* arg) {
    const char BS = (char)92;
    if (*pos + 2 >= cap) return;
    out[(*pos)++] = '"';
    size_t backslashes = 0;
    for (const char* p = arg; *p; ++p) {
        char c = *p;
        if (c == BS) {
            backslashes++;
            continue;
        }
        if (c == '"') {
            for (size_t i = 0; i < backslashes * 2 + 1; ++i) {
                if (*pos + 1 < cap) out[(*pos)++] = BS;
            }
            backslashes = 0;
            if (*pos + 1 < cap) out[(*pos)++] = '"';
            continue;
        }
        for (size_t i = 0; i < backslashes; ++i) {
            if (*pos + 1 < cap) out[(*pos)++] = BS;
        }
        backslashes = 0;
        if (*pos + 1 < cap) out[(*pos)++] = c;
    }
    for (size_t i = 0; i < backslashes * 2; ++i) {
        if (*pos + 1 < cap) out[(*pos)++] = BS;
    }
    if (*pos + 1 < cap) out[(*pos)++] = '"';
}
#endif

long long nsoar_os_proc_start_argv(const char* exe, const char* const* argv, long long argc) {
    if (!exe || !*exe || argc < 0) return 0;
    NsoarProc* p = (NsoarProc*)calloc(1, sizeof(NsoarProc));
    if (!p) return 0;
    p->magic = NSOAR_PROC_MAGIC;
    p->stdin_open = 1;
#ifdef _WIN32
    SECURITY_ATTRIBUTES sa;
    memset(&sa, 0, sizeof(sa));
    sa.nLength = sizeof(sa);
    sa.bInheritHandle = TRUE;
    HANDLE in_r = NULL, out_w = NULL, err_w = NULL;
    if (!CreatePipe(&in_r, &p->in_w, &sa, 0) ||
        !CreatePipe(&p->out_r, &out_w, &sa, 0) ||
        !CreatePipe(&p->err_r, &err_w, &sa, 0)) {
        if (in_r) CloseHandle(in_r);
        if (out_w) CloseHandle(out_w);
        if (err_w) CloseHandle(err_w);
        free(p);
        return 0;
    }
    SetHandleInformation(p->in_w, HANDLE_FLAG_INHERIT, 0);
    SetHandleInformation(p->out_r, HANDLE_FLAG_INHERIT, 0);
    SetHandleInformation(p->err_r, HANDLE_FLAG_INHERIT, 0);

    char line[32768];
    size_t pos = 0;
    nsoar_proc_append_arg(line, sizeof(line), &pos, exe);
    for (long long i = 0; i < argc; ++i) {
        if (pos + 1 < sizeof(line)) line[pos++] = ' ';
        nsoar_proc_append_arg(line, sizeof(line), &pos, argv[i] ? argv[i] : "");
    }
    line[pos < sizeof(line) ? pos : sizeof(line) - 1] = '\0';

    STARTUPINFOA si;
    memset(&si, 0, sizeof(si));
    si.cb = sizeof(si);
    si.dwFlags = STARTF_USESTDHANDLES;
    si.hStdInput = in_r;
    si.hStdOutput = out_w;
    si.hStdError = err_w;
    ZeroMemory(&p->pi, sizeof(p->pi));
    BOOL ok = CreateProcessA(NULL, line, NULL, NULL, TRUE, 0, NULL, NULL, &si, &p->pi);
    CloseHandle(in_r);
    CloseHandle(out_w);
    CloseHandle(err_w);
    if (!ok) {
        CloseHandle(p->in_w);
        CloseHandle(p->out_r);
        CloseHandle(p->err_r);
        free(p);
        return 0;
    }
#else
    int in[2], out[2], err[2];
    if (pipe(in) != 0 || pipe(out) != 0 || pipe(err) != 0) {
        return 0;
    }
    char** cargv = (char**)calloc((size_t)argc + 2, sizeof(char*));
    if (!cargv) {
        close(in[0]); close(in[1]);
        close(out[0]); close(out[1]);
        close(err[0]); close(err[1]);
        free(p);
        return 0;
    }
    cargv[0] = (char*)exe;
    for (long long i = 0; i < argc; ++i) cargv[i + 1] = (char*)argv[i];
    cargv[argc + 1] = NULL;
    pid_t pid = fork();
    if (pid < 0) {
        free(cargv);
        close(in[0]); close(in[1]);
        close(out[0]); close(out[1]);
        close(err[0]); close(err[1]);
        free(p);
        return 0;
    }
    if (pid == 0) {
        dup2(in[0], 0);
        dup2(out[1], 1);
        dup2(err[1], 2);
        close(in[0]); close(in[1]);
        close(out[0]); close(out[1]);
        close(err[0]); close(err[1]);
        execvp(exe, cargv);
        _exit(127);
    }
    free(cargv);
    p->pid = pid;
    p->in_w = in[1];
    p->out_r = out[0];
    p->err_r = err[0];
    p->waited = 0;
    p->exit_code = -1;
    close(in[0]);
    close(out[1]);
    close(err[1]);
#endif
    return (long long)(intptr_t)p;
}

/* argv 数组以 NUL 分隔的 blob 传入（Nsoar 侧构建），这里解析成 char** 后
 * 复用 nsoar_os_proc_start_argv。避免把 Nsoar 数组布局暴露给 C。 */
long long nsoar_os_proc_start_argv_blob(const char* exe, const char* blob, long long blob_len, long long argc) {
    if (!exe || !*exe || !blob || argc < 0) return 0;
    char** argv = (char**)calloc((size_t)argc + 1, sizeof(char*));
    if (!argv) return 0;
    long long pos = 0;
    for (long long i = 0; i < argc; ++i) {
        if (pos >= blob_len) {
            free(argv);
            return 0;
        }
        argv[i] = (char*)(blob + pos);
        long long start = pos;
        while (pos < blob_len && blob[pos] != 0) pos++;
        if (pos >= blob_len) {
            free(argv);
            return 0;
        }
        pos++;
        (void)start;
    }
    long long r = nsoar_os_proc_start_argv(exe, argv, argc);
    free(argv);
    return r;
}

/* ===== OS 安全随机（crypto.RandomBytes）=====
 * Windows：advapi32 的 RtlGenRandom（SystemFunction036，动态解析，不新增导入库）；
 * POSIX：/dev/urandom。失败返回空串，由 crypto.Available() 报告。 */
char* nsoar_crypto_random(long long n);
char* nsoar_crypto_random(long long n) {
    if (n <= 0) return nsoar_string_new("", 0);
    char* buf = (char*)malloc((size_t)n);
    if (!buf) return nsoar_string_new("", 0);
#ifdef _WIN32
    typedef int (WINAPI* nsoar_rtl_gen_fn)(void*, unsigned long);
    static nsoar_rtl_gen_fn fn = NULL;
    static int tried = 0;
    if (!tried) {
        tried = 1;
        HMODULE h = LoadLibraryA("advapi32.dll");
        if (h) fn = (nsoar_rtl_gen_fn)(void*)GetProcAddress(h, "SystemFunction036");
    }
    if (!fn || !fn(buf, (unsigned long)n)) {
        free(buf);
        return nsoar_string_new("", 0);
    }
#else
    int fd = open("/dev/urandom", O_RDONLY);
    if (fd < 0) {
        free(buf);
        return nsoar_string_new("", 0);
    }
    long long got = 0;
    while (got < n) {
        ssize_t r = read(fd, buf + got, (size_t)(n - got));
        if (r <= 0) break;
        got += r;
    }
    close(fd);
    if (got != n) {
        free(buf);
        return nsoar_string_new("", 0);
    }
#endif
    {
        char* s = nsoar_string_new(buf, n);
        free(buf);
        return s;
    }
}

long long nsoar_crypto_available(void);
long long nsoar_crypto_available(void) {
#ifdef _WIN32
    HMODULE h = LoadLibraryA("advapi32.dll");
    if (!h) return 0;
    return GetProcAddress(h, "SystemFunction036") != NULL;
#else
    int fd = open("/dev/urandom", O_RDONLY);
    if (fd < 0) return 0;
    close(fd);
    return 1;
#endif
}
