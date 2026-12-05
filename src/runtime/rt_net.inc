/* --- 原子原语：rt_net.inc 的 IOCP 操作状态机仍在用 ---
 * clang/GCC 用 __atomic 内建（Windows 上 clang 也支持）；MSVC 回退 Interlocked。
 * 通道自身的热路径原子已改为 Nsoar 的 mem.atomic*（codegen 直接发
 * lock xadd / cmpxchg），不再经过这里。 */
#if defined(_MSC_VER) && !defined(__clang__)
static int nsoar_at_cas(volatile long long* p, long long expect, long long want) {
    return (long long)InterlockedCompareExchange64((volatile LONG64*)p, want, expect) == expect;
}
static int nsoar_at_inc_acqrel(volatile int* p) {
    return (int)InterlockedIncrement((volatile LONG*)p);
}
static int nsoar_at_dec_acqrel(volatile int* p) {
    return (int)InterlockedDecrement((volatile LONG*)p);
}
static int nsoar_at_cas_int(volatile int* p, int expect, int want) {
    return (int)InterlockedCompareExchange((volatile LONG*)p, (LONG)want, (LONG)expect) == expect;
}
/* 64 位版本：NsoarNetOp.state / NsoarAcceptPool.alive 是 long long
 * （Nsoar 的 mem.atomic* 只有 8 字节宽度，见字段注释）。 */
static int nsoar_at_cas_i64(volatile long long* p, long long expect, long long want) {
    return (long long)InterlockedCompareExchange64((volatile LONG64*)p, want, expect) == expect;
}
static long long nsoar_at_inc64(volatile long long* p) {
    return (long long)InterlockedIncrement64((volatile LONG64*)p);
}
static long long nsoar_at_dec64(volatile long long* p) {
    return (long long)InterlockedDecrement64((volatile LONG64*)p);
}
#else
static int nsoar_at_cas(volatile long long* p, long long expect, long long want) {
    return __atomic_compare_exchange_n(p, &expect, want, 0, __ATOMIC_ACQ_REL, __ATOMIC_ACQUIRE);
}
static int nsoar_at_inc_acqrel(volatile int* p) {
    return __atomic_add_fetch(p, 1, __ATOMIC_ACQ_REL);
}
static int nsoar_at_dec_acqrel(volatile int* p) {
    return __atomic_sub_fetch(p, 1, __ATOMIC_ACQ_REL);
}
static int nsoar_at_cas_int(volatile int* p, int expect, int want) {
    return __atomic_compare_exchange_n(p, &expect, want, 0, __ATOMIC_ACQ_REL, __ATOMIC_ACQUIRE);
}
static int nsoar_at_cas_i64(volatile long long* p, long long expect, long long want) {
    return __atomic_compare_exchange_n(p, &expect, want, 0, __ATOMIC_ACQ_REL, __ATOMIC_ACQUIRE);
}
static long long nsoar_at_inc64(volatile long long* p) {
    return __atomic_add_fetch(p, 1, __ATOMIC_ACQ_REL);
}
static long long nsoar_at_dec64(volatile long long* p) {
    return __atomic_sub_fetch(p, 1, __ATOMIC_ACQ_REL);
}
#endif


/* ============================================================================
 * net：TCP 监听/连接（第一版）
 *
 * 设计要点：
 *   · 句柄 = 指针（与 Chan 一致）：magic 校验 + 引用计数 + close 幂等；
 *     std 侧 `Conn`/`Listener` 包装句柄，并用用户析构（impl fn drop）在作用域
 *     结束自动 close；跨任务传递走 std 的 `fn clone(self)`（引用计数 ++）。
 *   · **挂起点**：accept / read / write 都是阻塞系统调用，交给 I/O 线程池
 *     卸载（nsoar_io_offload，block_kind=5），任务挂起 Fiber 而不占 worker；
 *     非任务上下文（main 协调线程）退化为同步执行（语义不变）。
 *   · 取消：进行中的系统调用不可中断（与文件 I/O 一致）；取消只置标志，
 *     调用返回后任务在卸载点检查并 longjmp（由 nsoar_io_offload 统一处理）。
 *   · 读的结果是 Option<string>（ok=false = 对端关闭/出错）：与 chan.recv 一样
 *     返回 [ok][value] 的 8+8 布局，值槽是字符串所有权（交由调用方释放）。
 *   · 非 Windows（POSIX）分支同构实现，但仅 Windows 侧经过实测。
 * ============================================================================ */

#define NSOAR_NET_MAGIC 0x4E534E45544C4CULL /* "NSNETLL" */

#ifdef _WIN32
/* winsock2.h / ws2tcpip.h 由 runtime.c 顶部**先于 windows.h** 引入（顺序敏感）；
 * 链接库由 codegen/platform.go 的 GetLinkerFlags 显式加 -lws2_32。 */
typedef SOCKET NsoarSock;
#define NSOAR_SOCK_INVALID INVALID_SOCKET
#else
#include <sys/types.h>
#include <sys/socket.h>
#include <sys/select.h>
#include <netinet/in.h>
#include <netinet/tcp.h>
#include <arpa/inet.h>
#include <netdb.h>   /* getaddrinfo/freeaddrinfo/struct addrinfo（POSIX；Windows 在 ws2tcpip.h） */
#include <unistd.h>
#include <errno.h>
typedef int NsoarSock;
#define NSOAR_SOCK_INVALID (-1)
#endif

typedef struct NsoarNetHandle {
    unsigned long long magic;
    NsoarSock fd;
    volatile long long closed; /* 0/1；**用原子 CAS 翻转**，保证 fd 只被关一次 */
    int is_listener;     /* 1 = 监听句柄，0 = 连接句柄 */
    /* std 侧 clone/drop 成对使用；归零才真正 closesocket。
     * **必须原子**：句柄可在不同 worker/任务间传递，非原子自增会让并发
     * 引用丢失 → 计数提前归零 → 另一任务正在 recv 的 socket 被关掉
     * （实测 200 并发连接约 0.5% 概率 ECONNRESET「连接被强制关闭」）。 */
    volatile long long refcount; /* Nsoar 侧用 8 字节原子 RMW：必须 long long 且 8 字节对齐 */
    struct NsoarAcceptPool* pool; /* 仅监听句柄：AcceptEx 预投递接收池（Windows） */
    /* I/O 超时（0 = 不超时）。当前在默认无栈后端 + Windows IOCP 路径生效。 */
    long long read_timeout_ms;
    long long write_timeout_ms;
    volatile int last_timed_out; /* 最近一次 Read/Write 是否因超时返回 */
    int is_udp;                  /* 1 = UDP 数据报句柄 */
    unsigned int last_peer_addr; /* UDP 最近对端 IPv4（主机序点分数值，如 0x7F000001） */
    int last_peer_port;          /* UDP 最近对端端口（主机序） */
#ifndef _WIN32
    /* POSIX 监听句柄的「预接收」队列：accept 作业一次把内核后备队列里的
     * 连接全部搬进来，避免 macOS 仅 128 的 backlog 在 200 并发突发时溢出
     * （溢出后内核会复位部分已建连的 socket）。 */
    NsoarMutex ready_mx;
    NsoarCond ready_cv;
    int ready_n;
    NsoarSock ready[1024];
    pthread_t acceptor;
    volatile int acceptor_started;
    volatile int acceptor_stop;
#endif
} NsoarNetHandle;

/* ---- NsoarNetHandle 布局（供 Nsoar 侧实现句柄生命周期，D248） ----
 * 句柄的 magic / refcount / fd / closed / 超时字段全部由 Nsoar 读写；
 * C 侧只保留 IOCP 结构体（NsoarNetOp / NsoarNetSt / NsoarAcceptPool）
 * 的布局——它们与 OVERLAPPED 的内存布局绑定，必须由 C 编译器决定。 */
#define NSOAR_NETH_OFF(name)     long long nsoar_neth_off_##name(void) { return (long long)offsetof(NsoarNetHandle, name); }
NSOAR_NETH_OFF(magic)
NSOAR_NETH_OFF(fd)
NSOAR_NETH_OFF(closed)
NSOAR_NETH_OFF(is_listener)
NSOAR_NETH_OFF(refcount)
NSOAR_NETH_OFF(pool)
NSOAR_NETH_OFF(read_timeout_ms)
NSOAR_NETH_OFF(write_timeout_ms)
NSOAR_NETH_OFF(last_timed_out)
#undef NSOAR_NETH_OFF

long long nsoar_neth_sizeof(void) { return (long long)sizeof(NsoarNetHandle); }
long long nsoar_net_magic_val(void) { return (long long)NSOAR_NET_MAGIC; }

/* 诊断用：socket 调用失败时的错误码（Windows 是 WSA 错误码，POSIX 是 errno） */
static int nsoar_net_errno_is_timeout(long long e) {
#ifdef _WIN32
    return e == WSAETIMEDOUT || e == WSAEWOULDBLOCK;
#else
    return e == EAGAIN || e == EWOULDBLOCK || e == ETIMEDOUT;
#endif
}

static long long nsoar_net_errno(void) {
#ifdef _WIN32
    return (long long)WSAGetLastError();
#else
    return (long long)errno;
#endif
}

static void nsoar_net_ensure(void) {
#ifdef _WIN32
    static volatile long inited = 0;
    if (!inited) {
        WSADATA wsa;
        WSAStartup(MAKEWORD(2, 2), &wsa);
        inited = 1;
    }
#endif
}

/* 关闭 socket 的「恰好一次」选举已迁到 Nsoar（sched_net.nsr 的原子 CAS
 * close 路径）；C 侧不再保留第二份实现。 */

static NsoarNetHandle* nsoar_net_check(long long handle, const char* what) {
    NsoarNetHandle* h = (NsoarNetHandle*)(intptr_t)handle;
    if (!h || h->magic != NSOAR_NET_MAGIC) {
        nsoar_panic(what);
    }
    return h;
}

/* ---- POSIX 侧的等价结构（D316）----
 * Windows 的 NsoarNetOp 首成员必须是 OVERLAPPED（IOCP 完成包要指向它）。
 * POSIX 没有 IOCP，但 Nsoar 侧的 net 代码仍按同样的字段名/偏移读写
 * （超时裁决、引用计数都是纯算法）。所以这里定义一个**字段相同、
 * 首成员换成占位**的结构体，让 offsetof 与 sizeof 自洽即可。
 *
 * 注意：POSIX 的 socket 是阻塞式 + 线程池，没有「在飞 I/O」的概念，
 * 这些字段大部分不会被真正使用；存在只是为了同一份 Nsoar 代码能编译链接。 */
#ifndef _WIN32
typedef struct nsoar_posix_overlapped {
    long long placeholder[4]; /* 占位：保持与 OVERLAPPED 相近的体积 */
} nsoar_posix_overlapped;
#define OVERLAPPED nsoar_posix_overlapped
typedef int SOCKET;
typedef unsigned long DWORD;
#define INVALID_SOCKET (-1)
#endif

#ifdef _WIN32
/* ============================================================================
 * IOCP 完成端口（C4 第一阶段：read/write 不再占用 I/O 线程池）
 *
 * 为什么：线程池卸载每条消息要「投递作业 → 池线程执行 → 任务唤醒」多次线程
 * 跳转；实测 200 并发 × 100 条同步往返下 Nsoar 172k msg/s vs Go 467k（2.71x）。
 * 改为完成端口后，操作由当前 worker 直接投递，内核完成后收包线程只需唤醒任务。
 *
 * 内存安全：每个操作一个 NsoarNetOp，**放在任务的 Fiber 栈上**（OVERLAPPED 是
 * 首成员，完成包里的 OVERLAPPED* 即本结构）。任务挂起期间 Fiber 栈有效，收包
 * 线程写回结果→唤醒→任务读结果返回，全程同一块栈。因此「进行中的 I/O 不可
 * 取消」必须真的成立：cancel 不能提前唤醒任务去 longjmp（那会丢弃 Fiber 栈而
 * 内核还在往里写）——见 nsoar_task_cancel_wake 对 block_kind==5 的让行。
 * ============================================================================ */
#define NSOAR_OP_READ   1
#define NSOAR_OP_WRITE  2
#define NSOAR_OP_ACCEPT 3

typedef struct NsoarNetOp {
    OVERLAPPED ov;        /* 必须是首成员 */
    int kind;             /* NSOAR_OP_* */
    NsoarTask* task;      /* 读/写：挂起的任务；接收池：NULL */
    SOCKET fd;
    char* buf;
    DWORD want;
    DWORD got;
    DWORD err;
    volatile long long done;
    /* --- 超时支持（堆上 op） ---
     * state: 0=在飞 1=已完成 2=已超时（CAS 决定完成/超时谁生效）
     * refs : 存活引用数（任务 / 完成线程 / 定时器各持一份），归零才释放
     * owner: 所属 NsoarNetSt（op 不是其首成员，回调释放用） */
    /* 用 long long 而不是 int：Nsoar 的 mem.atomic* 只有 8 字节宽度。
     * 若这里是 4 字节而 Nsoar 侧用 8 字节 CAS 去改，会连相邻字段一起改
     * （state 与 refs 相邻 → CAS 把 refs 清零、比较也随之失败）。
     * 这正是 D247 记录过、D249 在通道等待计数上修过的同一类隐患。 */
    volatile long long state;
    volatile long long refs;
    int heap;
    int timed_out;
    NsoarTimer* timer;
    void* owner;
} NsoarNetOp;

/* 无栈后端的跨挂起状态（net.Read / net.Write）：
 * op 必须位于堆上且地址稳定（完成包引用 &op.ov）；缓冲同样跨挂起存活。
 * kind: 1=read 2=write。 */
typedef struct NsoarNetSt {
    int kind;
    NsoarNetOp op;
    char* buf;
    long long max;
    long long total;
} NsoarNetSt;

/* ---- NsoarNetOp / NsoarNetSt 字段偏移（供 Nsoar 实现超时裁决与引用计数，
 * D252）。布局仍由 C 决定：NsoarNetOp 首成员是 OVERLAPPED，必须与内核
 * 结构体逐字节对齐，所以只能 C 定义。 ---- */
#define NSOAR_NETOP_OFF(name)  long long nsoar_netop_off_##name(void) { return (long long)offsetof(NsoarNetOp, name); }
NSOAR_NETOP_OFF(kind)
NSOAR_NETOP_OFF(task)
NSOAR_NETOP_OFF(fd)
NSOAR_NETOP_OFF(buf)
NSOAR_NETOP_OFF(want)
NSOAR_NETOP_OFF(got)
NSOAR_NETOP_OFF(err)
NSOAR_NETOP_OFF(done)
NSOAR_NETOP_OFF(state)
NSOAR_NETOP_OFF(refs)
NSOAR_NETOP_OFF(heap)
NSOAR_NETOP_OFF(timed_out)
NSOAR_NETOP_OFF(timer)
NSOAR_NETOP_OFF(owner)
#undef NSOAR_NETOP_OFF

#define NSOAR_NETST_OFF(name)  long long nsoar_netst_off_##name(void) { return (long long)offsetof(NsoarNetSt, name); }
NSOAR_NETST_OFF(kind)
NSOAR_NETST_OFF(op)
NSOAR_NETST_OFF(buf)
NSOAR_NETST_OFF(max)
NSOAR_NETST_OFF(total)
#undef NSOAR_NETST_OFF

long long nsoar_netop_sizeof(void) { return (long long)sizeof(NsoarNetOp); }
long long nsoar_netst_sizeof(void) { return (long long)sizeof(NsoarNetSt); }

#endif /* _WIN32 结构体段结束（D316）：NsoarNetOp/NsoarNetSt 与它们的
        * 偏移函数必须在**所有平台**上存在——Nsoar 侧的 net 代码（超时裁决、
        * 引用计数）按这些偏移读写，与是否用 IOCP 无关。下面的 IOCP 实现
        * 才是 Windows 专用的。 */

#ifndef _WIN32
/* POSIX 侧：没有 IOCP，但 Nsoar 的 net 代码仍按同样的偏移访问 op/st。
 * 这里提供同构的字段表，让链接期有符号可用（实际不被 I/O 路径使用）。 */
typedef struct NsoarNetOp {
    nsoar_posix_overlapped ov;
    int kind;
    NsoarTask* task;
    SOCKET fd;
    char* buf;
    DWORD want;
    DWORD got;
    DWORD err;
    volatile long long done;
    volatile long long state;
    volatile long long refs;
    int heap;
    int timed_out;
    NsoarTimer* timer;
    void* owner;
} NsoarNetOp;

typedef struct NsoarNetSt {
    int kind;
    NsoarNetOp op;
    char* buf;
    long long max;
    long long total;
} NsoarNetSt;

#define NSOAR_NETOP_OFF(name)  long long nsoar_netop_off_##name(void) { return (long long)offsetof(NsoarNetOp, name); }
NSOAR_NETOP_OFF(kind)
NSOAR_NETOP_OFF(task)
NSOAR_NETOP_OFF(fd)
NSOAR_NETOP_OFF(buf)
NSOAR_NETOP_OFF(want)
NSOAR_NETOP_OFF(got)
NSOAR_NETOP_OFF(err)
NSOAR_NETOP_OFF(done)
NSOAR_NETOP_OFF(state)
NSOAR_NETOP_OFF(refs)
NSOAR_NETOP_OFF(heap)
NSOAR_NETOP_OFF(timed_out)
NSOAR_NETOP_OFF(timer)
NSOAR_NETOP_OFF(owner)
#undef NSOAR_NETOP_OFF

#define NSOAR_NETST_OFF(name)  long long nsoar_netst_off_##name(void) { return (long long)offsetof(NsoarNetSt, name); }
NSOAR_NETST_OFF(kind)
NSOAR_NETST_OFF(op)
NSOAR_NETST_OFF(buf)
NSOAR_NETST_OFF(max)
NSOAR_NETST_OFF(total)
#undef NSOAR_NETST_OFF

long long nsoar_netop_sizeof(void) { return (long long)sizeof(NsoarNetOp); }
long long nsoar_netst_sizeof(void) { return (long long)sizeof(NsoarNetSt); }

/* POSIX：没有在飞 I/O 可取消（同步 socket）。nsoar_plat_net_cancel_io
 * 与 nsoar_accept_pool_close 的空实现在文件后面已有（避免重复定义）。 */
#endif

#ifdef _WIN32
/* 平台：撤销一个在飞 I/O。Windows 是 CancelIoEx。 */
void nsoar_plat_net_cancel_io(long long fd, void* ov) {
    if (fd == (long long)INVALID_SOCKET) return;
    CancelIoEx((HANDLE)fd, (OVERLAPPED*)ov);
}

/* ---- 以下全部是 IOCP 实现（Windows 专用）----
 * 结构体与偏移函数已在上面移到所有平台，这里只剩真正的完成端口逻辑。 */





/* net 状态的引用计数 / 定时器摘除 / 超时裁决已迁 Nsoar
 * （sched.nsr / netStUnref / netDropTimer / netOpTimeout，D252）：
 * 它们只按偏移读写 op/st 字段 + CAS 裁决 + 调既有 Nsoar 函数，
 * 不含任何平台 API。唯一属于平台的是 CancelIoEx，由
 * nsoar_plat_net_cancel_io 提供。 */

/* C 侧（IOCP 收包线程等）仍调用这三个，实现在 sched.nsr。 */
void nsoar_net_st_unref(NsoarNetSt* st);
void nsoar_net_drop_timer(NsoarNetSt* st);
void nsoar_net_op_timeout(void* op);
void nsoar_net_cancel_state_free(void* st);

/* ============================================================================
 * 平台垫片：IOCP 操作的分配 / 投递 / 结果读取（D253）
 *
 * NsoarNetOp 的首成员是 OVERLAPPED，布局必须由 C 决定（要与内核结构体
 * 逐字节一致）。所以「怎么编排一次异步读」搬到 Nsoar，而「怎么分配这块
 * 结构、怎么调 WSARecv」留在这里。
 *
 * 每个垫片都只做一件事、不保存状态：Nsoar 侧决定何时调用。
 * ============================================================================ */

/* 分配一块 NsoarNetSt（内含 op）；失败返回 NULL。 */
void* nsoar_plat_net_st_new(long long bufsize)
{
    NsoarNetSt* st = (NsoarNetSt*)calloc(1, sizeof(*st));
    if (!st) return NULL;
    if (bufsize > 0) {
        st->buf = (char*)malloc((size_t)bufsize);
        if (!st->buf) { free(st); return NULL; }
        st->max = bufsize;
    }
    /* op.buf 指向同一块缓冲：WSARecv/WSASend 从 op.buf 取地址，
     * 结果也从 op.buf 读回。漏了这一行会让投递立刻失败（buf == NULL）。 */
    st->op.buf = st->buf;
    return st;
}

/* 释放一块 NsoarNetSt（连同缓冲）。 */
void nsoar_plat_net_st_free(void* p)
{
    NsoarNetSt* st = (NsoarNetSt*)p;
    if (!st) return;
    free(st->buf);
    free(st);
}

/* 投递一次异步接收。
 *   返回 0 = 已投递（完成包稍后到达）
 *        1 = 立即完成/失败（不会有完成包，调用方读结果即可）
 *       -1 = 致命失败（socket 无效等，调用方放弃） */
long long nsoar_plat_net_recv(void* opv, long long fd, long long want)
{
    NsoarNetOp* op = (NsoarNetOp*)opv;
    if (fd == (long long)INVALID_SOCKET) return -1;
    WSABUF wb;
    wb.buf = op->buf;
    wb.len = (DWORD)want;
    DWORD flags = 0;
    DWORD got = 0;
    op->kind = NSOAR_OP_READ;
    op->fd = (SOCKET)fd;
    op->want = (DWORD)want;
    if (WSARecv((SOCKET)fd, &wb, 1, &got, &flags, &op->ov, NULL) != 0) {
        int e = WSAGetLastError();
        if (e != WSA_IO_PENDING) {
            op->err = (DWORD)e;
            op->got = 0;
            op->done = 1;
            return 1;
        }
    }
    return 0;
}

/* 投递一次异步发送（写完整个 len 字节；npending 语义同 recv）。 */
long long nsoar_plat_net_send(void* opv, long long fd, long long bufoff, long long len)
{
    NsoarNetOp* op = (NsoarNetOp*)opv;
    if (fd == (long long)INVALID_SOCKET) return -1;
    WSABUF wb;
    /* bufoff：已写字节数（分块发送时从缓冲中间继续） */
    wb.buf = op->buf + bufoff;
    wb.len = (DWORD)len;
    DWORD got = 0;
    op->kind = NSOAR_OP_WRITE;
    op->fd = (SOCKET)fd;
    op->want = (DWORD)len;
    if (WSASend((SOCKET)fd, &wb, 1, &got, 0, &op->ov, NULL) != 0) {
        int e = WSAGetLastError();
        if (e != WSA_IO_PENDING) {
            op->err = (DWORD)e;
            op->got = 0;
            op->done = 1;
            return 1;
        }
    }
    return 0;
}

/* ---- AcceptEx 预投递接收池的类型（实现见下方「C4 第二阶段」段） ---- */
#define NSOAR_ACCEPT_POOL 128

typedef struct NsoarAcceptPool {
    SOCKET listen_fd;
    volatile long long closing; /* 1 = 句柄已关闭：不再补投，逐个收尾 */
    volatile long long alive;   /* 未完成的 AcceptEx 数量；closing 后归零即释放 */
    NsoarMutex lock;      /* 保护 ready 队列与 waiter 链 */
    SOCKET* ready;
    int ready_n;
    int ready_cap;
    struct NsoarAcceptSlot* slots;
    /* 等待连接的 accept 调用者（链在任务 wait_next 上）。**不能用普通
     * accept() 兜底**：同一 socket 上已有在飞的 AcceptEx 时，普通 accept()
     * 行为未定义且实测会永久阻塞（二者不能混用）。 */
    NsoarTask* waiters;
} NsoarAcceptPool;

typedef struct NsoarAcceptSlot {
    NsoarNetOp op;              /* OVERLAPPED 首成员（经由 op.ov 进入完成队列） */
    NsoarAcceptPool* pool;
    SOCKET sock;                /* 本次接收要用的新 socket */
    char addr[2 * (sizeof(struct sockaddr_in) + 16)];
} NsoarAcceptSlot;

static void nsoar_accept_pool_complete(NsoarAcceptPool* p, NsoarAcceptSlot* sl, DWORD err);

static HANDLE g_iocp = NULL;
static volatile int g_iocp_started = 0;

static NSOAR_THREAD_RET NSOAR_THREAD_CALL nsoar_iocp_entry(void* arg) {
    (void)arg;
    for (;;) {
        DWORD bytes = 0;
        ULONG_PTR key = 0;
        OVERLAPPED* ov = NULL;
        BOOL ok = GetQueuedCompletionStatus(g_iocp, &bytes, &key, &ov, INFINITE);
        if (!ov) continue;
        NsoarNetOp* op = (NsoarNetOp*)ov;
        op->got = bytes;
        op->err = ok ? 0 : (DWORD)GetLastError();
        op->done = 1;
        if (op->kind == NSOAR_OP_ACCEPT) {
            /* op 是 NsoarAcceptSlot 的首成员 → 直接回投到槽 */
            nsoar_accept_pool_complete(((NsoarAcceptSlot*)op)->pool,
                                       (NsoarAcceptSlot*)op, op->err);
        } else if (op->heap) {
            /* 超时 op：CAS 裁决完成 vs 超时。
             * 完成胜出 → 取消定时器并唤醒任务；
             * 超时胜出（state==2）→ 任务已被唤醒，只释放完成方引用。 */
            if (nsoar_at_cas_i64(&op->state, 0, 1)) {
                NsoarNetSt* st = (NsoarNetSt*)op->owner;
                if (st) nsoar_net_drop_timer(st);
                if (op->task) nsoar_io_complete_wake(op->task);
                if (st) nsoar_net_st_unref(st); /* 完成方引用 */
            } else {
                NsoarNetSt* st = (NsoarNetSt*)op->owner;
                if (st) nsoar_net_st_unref(st); /* 完成方引用（超时者已持裁决） */
            }
        } else {
            nsoar_io_complete_wake(op->task);
        }
    }
    return 0;
}

static void nsoar_iocp_ensure(void) {
    if (g_iocp_started) return;
    nsoar_runtime_ensure();
    nsoar_mutex_lock(&g_boot_lock);
    if (!g_iocp_started) {
        g_iocp = CreateIoCompletionPort(INVALID_HANDLE_VALUE, NULL, 0, 0);
        if (!g_iocp) nsoar_panic("IOCP 创建失败");
        int n = 2;
        const char* env = getenv("NSOAR_IOCP_THREADS");
        if (env && *env) {
            long long v = atoll(env);
            if (v >= 1 && v <= 64) n = (int)v;
        }
        for (int i = 0; i < n; i++) {
            HANDLE th = CreateThread(NULL, 0, nsoar_iocp_entry, NULL, 0, NULL);
            if (th) CloseHandle(th);
        }
        g_iocp_started = 1;
    }
    nsoar_mutex_unlock(&g_boot_lock);
}

/* 把 socket 关联到完成端口（每 socket 一次；重复关联返回已有端口，无害） */
static void nsoar_net_associate(NsoarSock fd) {
    if (fd == NSOAR_SOCK_INVALID) return;
    nsoar_iocp_ensure();
    CreateIoCompletionPort((HANDLE)fd, g_iocp, 0, 0);
}

/* ============================================================================
 * AcceptEx 预投递接收池（C4 第二阶段）
 *
 * 问题：`accept()` 每次只从 OS 后备队列取一条。瞬时大量连接涌入时（实测 400
 * 条同发），OS 的 accept 队列（Windows 上约 200 条量级）来不及被排空 → 多出的
 * SYN 被丢弃/复位 → 客户端 `dial` 失败（**没有数据错误**，只是连接建不起来）。
 *
 * 方案：监听建立时预先投递 K 个 AcceptEx。连接一到达，内核立即完成其中某个
 * op → 收包线程把新 socket 放进 ready 队列**并立刻补投一个**。于是 OS 队列被
 * 持续排空，突发连接先落在我们的 ready 队列里（容量 K），`accept()` 只是从
 * ready 里取走 —— 队列上限从「OS 后备队列」变成「K + 排空速度」。
 *
 * 生命周期与句柄**解耦**：池有自己的控制块，`Listener.Close()` 只置 closing +
 * CancelIoEx；未完成的 AcceptEx 完成包陆续到达，收包线程逐个关掉对应的新 socket，
 * 最后一个到达时自行释放池 —— 这样句柄先被释放也不会 UAF（完成包是内核在途的）。
 * ============================================================================ */
/* AcceptEx 函数指针（SIO_GET_EXTENSION_FUNCTION_POINTER，每个 socket 都一样） */
static LPFN_ACCEPTEX g_acceptex = NULL;
static int nsoar_acceptex_get(SOCKET s) {
    if (g_acceptex) return 1;
    GUID guid = WSAID_ACCEPTEX;
    DWORD bytes = 0;
    if (WSAIoctl(s, SIO_GET_EXTENSION_FUNCTION_POINTER, &guid, sizeof(guid),
                 &g_acceptex, sizeof(g_acceptex), &bytes, NULL, NULL) != 0) {
        g_acceptex = NULL;
        return 0;
    }
    return g_acceptex != NULL;
}

/* 投递一个池接收（用 slot->sock，完成后由收包线程处理） */
static int nsoar_accept_pool_post(NsoarAcceptPool* p, NsoarAcceptSlot* sl) {
    SOCKET s = WSASocketW(AF_INET, SOCK_STREAM, IPPROTO_TCP, NULL, 0, WSA_FLAG_OVERLAPPED);
    if (s == INVALID_SOCKET) return 0;
    sl->sock = s;
    memset(&sl->op.ov, 0, sizeof(sl->op.ov));
    sl->op.kind = NSOAR_OP_ACCEPT;
    sl->op.task = NULL;
    sl->op.fd = s; /* 收包线程据此区分「哪个 socket 的接收」 */
    DWORD bytes = 0;
    BOOL ok = g_acceptex(p->listen_fd, s, sl->addr, 0,
                         sizeof(struct sockaddr_in) + 16, sizeof(struct sockaddr_in) + 16,
                         &bytes, &sl->op.ov);
    if (!ok) {
        int e = WSAGetLastError();
        if (e != ERROR_IO_PENDING) {
            closesocket(s);
            sl->sock = INVALID_SOCKET;
            return 0;
        }
    }
    nsoar_at_inc64(&p->alive);
    return 1;
}

/* 收包线程遇到 ACCEPT 完成：把连接放进 ready（或关闭），然后补投/收尾 */
static void nsoar_accept_pool_complete(NsoarAcceptPool* p, NsoarAcceptSlot* sl, DWORD err) {
    nsoar_at_dec64(&p->alive);
    int closing = p->closing;
    if (err == 0 && !closing && sl->sock != INVALID_SOCKET) {
        setsockopt(sl->sock, SOL_SOCKET, SO_UPDATE_ACCEPT_CONTEXT,
                   (const char*)&p->listen_fd, sizeof(p->listen_fd));
        nsoar_net_associate(sl->sock);
        int one = 1;
        setsockopt(sl->sock, IPPROTO_TCP, TCP_NODELAY, (const char*)&one, sizeof(one));
        int pushed = 0;
        NsoarTask* waiters = NULL;
        nsoar_mutex_lock(&p->lock);
        if (p->ready_n < p->ready_cap) {
            p->ready[p->ready_n++] = sl->sock;
            pushed = 1;
            waiters = p->waiters; /* 有连接了：唤醒等待中的 accept（它们会重查） */
            p->waiters = NULL;
        }
        nsoar_mutex_unlock(&p->lock);
        if (!pushed) closesocket(sl->sock); /* ready 已满：多出来的直接关掉 */
        sl->sock = INVALID_SOCKET;
        while (waiters) {
            NsoarTask* next = waiters->wait_next;
            waiters->wait_next = NULL;
            nsoar_io_complete_wake(waiters); /* 只入队，不持池锁（避免锁序问题） */
            waiters = next;
        }
    } else if (sl->sock != INVALID_SOCKET) {
        closesocket(sl->sock); /* 出错或已关闭：丢弃这次接收 */
        sl->sock = INVALID_SOCKET;
    }
    if (!closing) {
        /* **背压**：只有 ready 还没满时才补投。否则持续补投会让 ready 超过容量，
         * 多出来的连接被关掉 —— 对客户端就是「连上了但立刻被 reset」（实测
         * 400 并发下 ~9% 消息写失败）。不补投时连接留在 OS 后备队列里
         * （SOMAXCONN 兜底），accept 取走/等待时再补齐在飞接收。 */
        nsoar_mutex_lock(&p->lock);
        if (p->ready_n < p->ready_cap && sl->sock == INVALID_SOCKET) {
            nsoar_accept_pool_post(p, sl);
        }
        nsoar_mutex_unlock(&p->lock);
        return;
    }
    /* 已关闭：所有在飞接收都收尾后释放池（与句柄生命周期解耦，见上） */
    if (p->alive <= 0) {
        nsoar_mutex_destroy(&p->lock);
        free(p->ready);
        free(p->slots);
        free(p);
    }
}

/* 建立接收池（Windows 监听句柄用）。失败返回 NULL（退化到线程池 accept）。 */
static NsoarAcceptPool* nsoar_accept_pool_new(SOCKET listen_fd) {
    /* **默认关闭（opt-in）**：接收池确实把突发连接上限从「OS 后备队列 ~200 条」
     * 提到「K + 排空速度」（实测 400 条同发：dial 失败 14 → 0），但同机交错 A/B
     * 测到持续吞吐下降 ~15–23%（200 连接，每连接 100 条与 2000 条都如此，原因
     * 尚未定位）。对以持续消息吞吐为主的服务端不值得默认开启，故用
     * `NSOAR_ACCEPT_POOL=<K>` 显式选择；值为 0 或不设 = 关闭（走线程池 accept）。 */
    const char* env = getenv("NSOAR_ACCEPT_POOL");
    if (!env || !*env) return NULL;
    long long v = atoll(env);
    if (v <= 0 || v > 4096) return NULL;
    int k = (int)v;
    if (!nsoar_acceptex_get(listen_fd)) return NULL;
    NsoarAcceptPool* p = (NsoarAcceptPool*)calloc(1, sizeof(NsoarAcceptPool));
    if (!p) return NULL;
    p->listen_fd = listen_fd;
    nsoar_mutex_init(&p->lock);
    p->ready_cap = k;
    p->ready = (SOCKET*)calloc((size_t)k, sizeof(SOCKET));
    p->slots = (NsoarAcceptSlot*)calloc((size_t)k, sizeof(NsoarAcceptSlot));
    if (!p->ready || !p->slots) {
        free(p->ready);
        free(p->slots);
        nsoar_mutex_destroy(&p->lock);
        free(p);
        return NULL;
    }
    for (int i = 0; i < k; i++) {
        p->slots[i].pool = p;
        p->slots[i].sock = INVALID_SOCKET;
        if (!nsoar_accept_pool_post(p, &p->slots[i])) {
            /* 部分投递失败也继续：剩余在飞的操作照常工作 */
        }
    }
    if (p->alive == 0) {
        /* 一个都没投出去：彻底退化 */
        free(p->ready);
        free(p->slots);
        nsoar_mutex_destroy(&p->lock);
        free(p);
        return NULL;
    }
    return p;
}

/* 句柄关闭：停止补投，取消在飞接收（完成包到达时逐个收尾） */
void nsoar_accept_pool_close(NsoarAcceptPool* p) {
    if (!p) return;
    p->closing = 1;
    for (int i = 0; i < p->ready_cap; i++) {
        NsoarAcceptSlot* sl = &p->slots[i];
        if (sl->sock != INVALID_SOCKET) {
            CancelIoEx((HANDLE)sl->sock, &sl->op.ov);
        }
    }
    /* ready 队列里已建立但没人取走的连接：直接关掉；并唤醒等待者（它们看到
     * closing 后返回 0，accept 循环据此退出） */
    nsoar_mutex_lock(&p->lock);
    for (int i = 0; i < p->ready_n; i++) {
        if (p->ready[i] != INVALID_SOCKET) closesocket(p->ready[i]);
    }
    p->ready_n = 0;
    NsoarTask* waiters = p->waiters;
    p->waiters = NULL;
    nsoar_mutex_unlock(&p->lock);
    while (waiters) {
        NsoarTask* next = waiters->wait_next;
        waiters->wait_next = NULL;
        nsoar_io_complete_wake(waiters);
        waiters = next;
    }
    /* 没有在飞操作（都已完成或从未投出）：直接释放；否则由最后一个完成包释放 */
    if (p->alive <= 0) {
        nsoar_mutex_destroy(&p->lock);
        free(p->ready);
        free(p->slots);
        free(p);
    }
}
#endif /* _WIN32 */

#ifndef _WIN32
/* 后台接收线程：从 listen 起就持续把内核后备队列搬进 ready 队列。
 * macOS 的 backlog 上限只有 128，200 并发突发时如果等任务调度到 Accept
 * 再收，内核会复位放不下的连接（客户端读到 RST）。 */
static void nsoar_net_accept_enqueue(NsoarNetHandle* h, NsoarSock fd) {
    int full = 0;
    nsoar_mutex_lock(&h->ready_mx);
    if (h->ready_n < (int)(sizeof(h->ready) / sizeof(h->ready[0]))) {
        h->ready[h->ready_n++] = fd;
        nsoar_cond_signal(&h->ready_cv);
    } else {
        full = 1;
    }
    nsoar_mutex_unlock(&h->ready_mx);
    if (full) close(fd);
}

static void* nsoar_net_acceptor_entry(void* p) {
    NsoarNetHandle* h = (NsoarNetHandle*)p;
    while (!h->acceptor_stop) {
        fd_set rd;
        struct timeval tv;
        NsoarSock fd;
        FD_ZERO(&rd);
        FD_SET(h->fd, &rd);
        tv.tv_sec = 0;
        tv.tv_usec = 100000;
        if (select(h->fd + 1, &rd, NULL, NULL, &tv) <= 0) continue;
        fd = accept(h->fd, NULL, NULL);
        if (fd == NSOAR_SOCK_INVALID) {
            if (h->acceptor_stop) break;
            continue;
        }
        nsoar_net_accept_enqueue(h, fd);
    }
    return NULL;
}
#endif

/* 监听：port 为 0 时由内核分配（便于测试）。失败 panic（端口占用/权限不足等）。 */
long long nsoar_net_listen(long long port) {
    nsoar_net_ensure();
    NsoarSock fd = socket(AF_INET, SOCK_STREAM, 0);
    if (fd == NSOAR_SOCK_INVALID) nsoar_panic("net.Listen: socket 创建失败");
    int one = 1;
    setsockopt(fd, SOL_SOCKET, SO_REUSEADDR, (const char*)&one, sizeof(one));

    struct sockaddr_in addr;
    memset(&addr, 0, sizeof(addr));
    addr.sin_family = AF_INET;
    addr.sin_addr.s_addr = htonl(INADDR_ANY);
    addr.sin_port = htons((unsigned short)port);
    if (bind(fd, (struct sockaddr*)&addr, sizeof(addr)) != 0) {
#ifdef _WIN32
        closesocket(fd);
#else
        close(fd);
#endif
        nsoar_panic("net.Listen: 绑定端口失败（被占用或权限不足）");
    }
    /* 后备（backlog）队列必须足够大：固定 128 时，200/400 条并发连接一次性
     * 涌入会有一大批 SYN 进不了队列被内核丢弃/复位。实测特征极具辨识度：
     * 无论 200 还是 400 并发，**都只有约 142 条连接被服务**（128 + 少量余量），
     * 其余客户端读到 RST，而服务端自己毫无错误记录（那些连接根本没到达它）。
     * Go 的 net.Listen 用 SOMAXCONN，所以同样压测 0 失败。 */
#ifdef _WIN32
    if (listen(fd, SOMAXCONN) != 0) {
#else
    /* macOS 的 SOMAXCONN 只有 128：200 并发建连会溢出后备队列并复位。
     * 显式请求大 backlog（内核按 kern.ipc.somaxconn 截断）。 */
    if (listen(fd, 4096) != 0) {
#endif
#ifdef _WIN32
        closesocket(fd);
#else
        close(fd);
#endif
        nsoar_panic("net.Listen: listen 失败");
    }
    NsoarNetHandle* h = (NsoarNetHandle*)calloc(1, sizeof(NsoarNetHandle));
    if (!h) nsoar_panic("net.Listen: 句柄分配失败");
    h->magic = NSOAR_NET_MAGIC;
    h->fd = fd;
    h->is_listener = 1;
    h->refcount = 1;
#ifndef _WIN32
    nsoar_mutex_init(&h->ready_mx);
    nsoar_cond_init(&h->ready_cv);
    h->ready_n = 0;
    h->acceptor_stop = 0;
    h->acceptor_started = 0;
    if (pthread_create(&h->acceptor, NULL, nsoar_net_acceptor_entry, h) == 0) {
        h->acceptor_started = 1;
    }
#endif
#ifdef _WIN32
    /* 监听 socket 本身必须关联完成端口：AcceptEx 的完成包投递到「监听的
     * socket 所属的端口」。漏了这一步的表现是：AcceptEx 投递成功、连接也
     * 建立了，但完成包永远收不到 → accept 永久挂起（实测踩到）。 */
    nsoar_net_associate(fd);
    /* 预投递接收池：把突发连接从 OS 后备队列搬进我们的 ready 队列。
     * 失败（AcceptEx 不可用/资源不足）就退化为线程池 accept，语义不变。 */
    h->pool = nsoar_accept_pool_new(fd);
#endif
    return (long long)(intptr_t)h;
}

typedef struct {
    NsoarSock fd;
    NsoarSock out_fd;
    int out_closed;
    long long handle; /* 监听句柄（POSIX 预接收队列） */
} NsoarNetAcceptArgs;

#ifndef _WIN32
static NsoarSock nsoar_net_accept_pop(NsoarNetHandle* h) {
    NsoarSock fd = NSOAR_SOCK_INVALID;
    nsoar_mutex_lock(&h->ready_mx);
    if (h->ready_n > 0) fd = h->ready[--h->ready_n];
    nsoar_mutex_unlock(&h->ready_mx);
    return fd;
}

/* 一次 accept 之后，把内核后备队列里已建连的连接全部搬到 ready 队列。 */
static void nsoar_net_accept_drain(NsoarNetHandle* h) {
    int saved = fcntl(h->fd, F_GETFL, 0);
    int n = 0;
    if (saved < 0) return;
    fcntl(h->fd, F_SETFL, saved | O_NONBLOCK);
    for (;;) {
        NsoarSock fd = accept(h->fd, NULL, NULL);
        int full = 0;
        if (fd == NSOAR_SOCK_INVALID) break;
        nsoar_mutex_lock(&h->ready_mx);
        if (h->ready_n < (int)(sizeof(h->ready) / sizeof(h->ready[0]))) {
            h->ready[h->ready_n++] = fd;
        } else {
            full = 1;
        }
        nsoar_mutex_unlock(&h->ready_mx);
        if (full) close(fd);
        if (++n >= (int)(sizeof(h->ready) / sizeof(h->ready[0]))) break;
    }
    fcntl(h->fd, F_SETFL, saved);
}

/* 关闭监听时丢弃预接收队列里的 fd。 */
void nsoar_net_ready_cleanup(long long handle) {
    NsoarNetHandle* h = (NsoarNetHandle*)(intptr_t)handle;
    int i;
    if (!h) return;
    if (h->acceptor_started) {
        h->acceptor_stop = 1;
        pthread_join(h->acceptor, NULL);
        h->acceptor_started = 0;
    }
    nsoar_mutex_lock(&h->ready_mx);
    for (i = 0; i < h->ready_n; i++) close(h->ready[i]);
    h->ready_n = 0;
    nsoar_mutex_unlock(&h->ready_mx);
}
#else
void nsoar_net_ready_cleanup(long long handle) { (void)handle; }
#endif

static void nsoar_net_accept_job(void* p) {
    NsoarNetAcceptArgs* a = (NsoarNetAcceptArgs*)p;
    a->out_fd = NSOAR_SOCK_INVALID;
    a->out_closed = 0;
    a->out_fd = accept(a->fd, NULL, NULL);
    if (a->out_fd == NSOAR_SOCK_INVALID) {
        a->out_closed = 1;
        if (getenv("NSOAR_NET_DEBUG")) {
            fprintf(stderr, "[net] accept 失败 errno=%lld\n", nsoar_net_errno());
        }
    } else {
#ifndef _WIN32
        if (a->handle) nsoar_net_accept_drain((NsoarNetHandle*)(intptr_t)a->handle);
#endif
    }
}

#ifndef _WIN32
/* 有后台接收线程时：不直接 accept（会和接收线程抢），而是在 ready 队列上等待。 */
static void nsoar_net_accept_wait_job(void* p) {
    NsoarNetAcceptArgs* a = (NsoarNetAcceptArgs*)p;
    NsoarNetHandle* h = (NsoarNetHandle*)(intptr_t)a->handle;
    a->out_fd = NSOAR_SOCK_INVALID;
    a->out_closed = 0;
    if (!h) { a->out_closed = 1; return; }
    nsoar_mutex_lock(&h->ready_mx);
    while (h->ready_n == 0 && !h->closed && !h->acceptor_stop) {
        nsoar_cond_timedwait(&h->ready_cv, &h->ready_mx, 50);
    }
    if (h->ready_n > 0) a->out_fd = h->ready[--h->ready_n];
    else a->out_closed = 1;
    nsoar_mutex_unlock(&h->ready_mx);
}
#endif

/* ---- socket 系统调用垫片（D248）----
 * 只封装**需要平台结构体布局**的调用（sockaddr_in / setsockopt 的选项值），
 * 流程与句柄管理已归 Nsoar（sched.nsr）。 */

/* 取监听 socket 实际绑定的端口（port 传 0 时用它取回内核分配的端口）。 */
long long nsoar_plat_sock_local_port(long long fd) {
    struct sockaddr_in addr;
    memset(&addr, 0, sizeof(addr));
#ifdef _WIN32
    int len = sizeof(addr);
#else
    socklen_t len = sizeof(addr);
#endif
    if (getsockname((NsoarSock)fd, (struct sockaddr*)&addr, &len) != 0) return 0;
    return (long long)ntohs(addr.sin_port);
}

/* 给已建立的连接 socket 关 Nagle 并关联完成端口（Windows）。 */
void nsoar_plat_sock_prepare_conn(long long fd) {
    int one = 1;
    setsockopt((NsoarSock)fd, IPPROTO_TCP, TCP_NODELAY, (const char*)&one, sizeof(one));
#ifdef _WIN32
    nsoar_net_associate((NsoarSock)fd);
#endif
}


/* listen_port / wrap_conn 已迁到 Nsoar（sched.nsr，D248）。 */
long long nsoar_net_listen_port(long long handle);
long long nsoar_net_wrap_conn(long long fd);

/* 接受一个连接：返回新的连接句柄；监听已关闭/出错 → 0（std 侧映射为 None）
 * 挂起点：交给 I/O 线程池。 */
long long nsoar_net_accept(long long handle) {
    NsoarNetHandle* h = nsoar_net_check(handle, "net.Accept: 无效监听句柄");
    if (h->closed) return 0;
#ifndef _WIN32
    /* 预接收队列优先：accept 作业已经把内核后备队列搬进来了。 */
    {
        NsoarSock rfd = nsoar_net_accept_pop(h);
        if (rfd != NSOAR_SOCK_INVALID) return nsoar_net_wrap_conn(rfd);
    }
#endif
#ifdef _WIN32
    /* 接收池路径：从 ready 取；空则登记等待（完成方唤醒）。
     * **同一 listener 上不能再调用普通 accept()** —— 与在飞的 AcceptEx 混用会永久阻塞。 */
    if (h->pool) {
        NsoarAcceptPool* p = h->pool;
        NsoarTask* self = t_cur_task;
        for (;;) {
            SOCKET s = INVALID_SOCKET;
            nsoar_mutex_lock(&p->lock);
            if (p->ready_n > 0) {
                s = p->ready[--p->ready_n];
                nsoar_mutex_unlock(&p->lock);
            } else if (p->closing || h->closed) {
                nsoar_mutex_unlock(&p->lock);
                return 0; /* 监听已关闭 */
            } else if (!self || !t_worker) {
                /* 非任务上下文（main 协调线程）：没有 Fiber 可挂起 → 轮询等待。
                 * 语义与旧的线程池 accept 一致（阻塞调用方），只是用 1ms 轮询实现。 */
                nsoar_mutex_unlock(&p->lock);
                nsoar_sleep_ms(1);
                continue;
            } else {
                /* 1) 登记（state=2 必须早于链入，完成方才能看到）
                 * 2) **补齐在飞接收**：否则池子可能因背压已停止补投，这里一挂
                 *    就再也没人唤醒（实测死锁）
                 * 3) 持锁复检 ready（补齐期间可能已有连接完成）
                 * 4) 仍无 → 链入并挂起 */
                nsoar_io_begin_async(self, p);
                if (p->ready_n < p->ready_cap) {
                    for (int i = 0; i < p->ready_cap; i++) {
                        NsoarAcceptSlot* sl = &p->slots[i];
                        if (sl->sock == INVALID_SOCKET) nsoar_accept_pool_post(p, sl);
                    }
                }
                if (p->ready_n > 0) {
                    s = p->ready[--p->ready_n];
                    nsoar_mutex_unlock(&p->lock);
                    nsoar_io_cancel_begin(self); /* 有连接了：撤销登记，不切出 */
                } else {
                    self->wait_next = p->waiters;
                    p->waiters = self;
                    nsoar_mutex_unlock(&p->lock);
                    if (self->stateless) {
                        self->suspend_flag = 1;
                        return 0; /* 挂起；恢复后重新进入并重查 ready */
                    }
                    nsoar_io_suspend(self);
                    continue; /* 被唤醒：重查 ready（可能是误唤醒或已被别人取走） */
                }
            }
            NsoarNetHandle* c = (NsoarNetHandle*)calloc(1, sizeof(NsoarNetHandle));
            if (!c) nsoar_panic("net.Accept: 句柄分配失败");
            c->magic = NSOAR_NET_MAGIC;
            c->fd = s;
            c->refcount = 1;
            return (long long)(intptr_t)c;
        }
    }
#endif
    /* 无栈任务：线程池作业的参数与作业本身必须放堆上（挂起后 C 栈帧不存在） */
    NsoarTask* self = t_cur_task;
    if (self && self->stateless) {
        if (self->io_job) {
            NsoarNetAcceptArgs* ap = (NsoarNetAcceptArgs*)self->io_arg;
            NsoarSock fd = ap->out_fd;
            int closed = ap->out_closed;
            free(ap);
            free(self->io_job);
            self->io_job = NULL;
            self->io_arg = NULL;
            if (h->closed || closed || fd == NSOAR_SOCK_INVALID) return 0;
            return nsoar_net_wrap_conn(fd);
        }
        NsoarNetAcceptArgs* ap = (NsoarNetAcceptArgs*)calloc(1, sizeof(*ap));
        NsoarIoJob* job = (NsoarIoJob*)calloc(1, sizeof(*job));
        if (!ap || !job) nsoar_panic("net.Accept: 参数分配失败");
        ap->fd = h->fd;
        ap->out_fd = NSOAR_SOCK_INVALID;
        ap->out_closed = 0;
        ap->handle = (long long)(intptr_t)h;
        job->fn = nsoar_net_accept_job;
#ifndef _WIN32
        if (h->acceptor_started) job->fn = nsoar_net_accept_wait_job;
#endif
        job->arg = ap;
        job->task = self;
        nsoar_io_offload_st(self, job, ap);
        return 0; /* 挂起；恢复后重进入取结果 */
    }
    NsoarNetAcceptArgs a;
    a.fd = h->fd;
    a.out_fd = NSOAR_SOCK_INVALID;
    a.out_closed = 0;
    a.handle = (long long)(intptr_t)h;
    {
        void (*jfn)(void*) = nsoar_net_accept_job;
#ifndef _WIN32
        if (h->acceptor_started) jfn = nsoar_net_accept_wait_job;
#endif
        nsoar_io_offload(jfn, &a);
    }
    /* 关闭监听时 socket 被 close → accept 返回错误 → 视为「监听结束」 */
    if (h->closed || a.out_closed || a.out_fd == NSOAR_SOCK_INVALID) return 0;
    return nsoar_net_wrap_conn(a.out_fd);
}

typedef struct {
    NsoarSock fd;
    long long max;
    char* out;      /* 读到的字符串（nsoar_string_new 分配；NULL = 失败/关闭） */
    long long timeout_ms; /* 作业内先 select（无栈任务不能占住 worker） */
    int timed_out;
    long long handle;     /* NsoarNetHandle*，恢复时写 last_timed_out */
} NsoarNetReadArgs;

static int nsoar_net_wait_readable(NsoarSock fd, long long ms);

static void nsoar_net_read_job(void* p) {
    NsoarNetReadArgs* a = (NsoarNetReadArgs*)p;
    a->out = NULL;
    a->timed_out = 0;
    long long max = a->max;
    if (max <= 0) max = 65536;
    if (max > 1 << 20) max = 1 << 20;
    if (a->timeout_ms > 0) {
        int wr = nsoar_net_wait_readable(a->fd, a->timeout_ms);
        if (wr <= 0) {
            a->timed_out = 1;
            return;
        }
    }
    char* buf = (char*)malloc((size_t)max);
    if (!buf) return;
    int n = recv(a->fd, buf, (int)max, 0);
    if (n > 0) {
        a->out = nsoar_string_new(buf, (long long)n);
    } else {
        a->out = NULL; /* 0 = 对端关闭；<0 = 出错 */
        if (n < 0 && getenv("NSOAR_NET_DEBUG")) {
            fprintf(stderr, "[net] read fd=%lld 失败 n=%d errno=%lld\n",
                    (long long)a->fd, n, nsoar_net_errno());
        }
    }
    free(buf);
}

/* 读取最多 max 字节，返回字符串；**空字符串表示对端已关闭/出错**（EOF）。
 * 为什么不用 Option<string>：Option<T> 是编译器内建（只有 chan.recv / select
 * 分支等内建路径能构造它），std 源码里既不能命名也不能构造 —— 见 std/io 的
 * 处理方式。TCP 的 recv 只可能返回 >0 或 0（EOF），故 "" ⟺ EOF 无歧义。
 * 挂起点。 */
#ifdef _WIN32
/* 异步读：投递 WSARecv 并挂起；恢复后结果已在 op 里 */
/* 异步读的编排已迁 Nsoar（sched.nsr / netReadIocp，D253）：
 * 何时建 op、何时挂起、恢复后读什么，都是编排；真正碰 Win32 的
 * 只有 nsoar_plat_net_st_new / nsoar_plat_net_recv 两个垫片。 */
char* nsoar_net_read_iocp(NsoarNetHandle* h, long long max);

#endif /* _WIN32 */

#ifndef _WIN32
/* POSIX：没有在飞异步操作，撤销是空操作。
 * （超时裁决本身已在 Nsoar，平台无关，不需要这里再定义。） */
void nsoar_plat_net_cancel_io(long long fd, void* ov) { (void)fd; (void)ov; }

/* POSIX 的 accept 池：Windows 用 AcceptEx 预投递，POSIX 用线程池 accept，
 * 没有池对象 → 空实现（Nsoar 侧的关闭流程仍会调用，必须存在）。 */
void nsoar_accept_pool_close(void* p) { (void)p; }

/* 以下三个是 IOCP 垫片的 POSIX 等价物。POSIX 的 socket 是阻塞式 +
 * 线程池卸载（nsoar_io_offload），没有「投递 → 完成包」的两阶段模型，
 * 所以：
 *   - st_new/st_free：给 op 结构体分配/释放缓冲（Nsoar 侧仍会调用）；
 *   - recv/send：返回「立即完成」，由调用方走同步路径。
 * 这样同一份 Nsoar net 代码在两种平台都能链接、都能跑。 */
void* nsoar_plat_net_st_new(long long bufsize) {
    NsoarNetSt* st = (NsoarNetSt*)calloc(1, sizeof(NsoarNetSt));
    if (!st) return NULL;
    if (bufsize <= 0) bufsize = 4096;
    st->buf = (char*)malloc((size_t)bufsize);
    if (!st->buf) { free(st); return NULL; }
    st->max = bufsize;
    return st;
}

void nsoar_plat_net_st_free(void* p) {
    NsoarNetSt* st = (NsoarNetSt*)p;
    if (!st) return;
    free(st->buf);
    free(st);
}

/* 返回 1 = 立即完成/失败（没有完成包，调用方读结果即可） */
long long nsoar_plat_net_recv(void* opv, long long fd, long long want) {
    (void)opv; (void)fd; (void)want;
    return 1;
}

long long nsoar_plat_net_send(void* opv, long long fd, long long bufoff, long long len) {
    (void)opv; (void)fd; (void)bufoff; (void)len;
    return 1;
}
#endif

static int nsoar_net_wait_readable(NsoarSock fd, long long ms);

char* nsoar_net_read(long long handle, long long max) {
    NsoarNetHandle* h = nsoar_net_check(handle, "net.Read: 无效连接句柄");
    if (h->closed) return nsoar_string_new("", 0);
    h->last_timed_out = 0;
#ifdef _WIN32
    /* 任务上下文走 IOCP；非任务上下文（main 协调线程）同步阻塞，语义不变 */
    if (t_cur_task && t_worker) return nsoar_net_read_iocp(h, max);
#endif
    NsoarTask* self = t_cur_task;
    if (self && self->stateless) {
        if (self->io_job) {
            NsoarNetReadArgs* ap = (NsoarNetReadArgs*)self->io_arg;
            char* out = ap->out;
            int timed_out = ap->timed_out;
            free(ap);
            free(self->io_job);
            self->io_job = NULL;
            self->io_arg = NULL;
            if (timed_out) h->last_timed_out = 1;
            if (h->closed || !out) return nsoar_string_new("", 0);
            return out;
        }
        NsoarNetReadArgs* ap = (NsoarNetReadArgs*)calloc(1, sizeof(*ap));
        NsoarIoJob* job = (NsoarIoJob*)calloc(1, sizeof(*job));
        if (!ap || !job) nsoar_panic("net.Read: 参数分配失败");
        ap->fd = h->fd;
        ap->max = max;
        ap->out = NULL;
        ap->timeout_ms = h->read_timeout_ms;
        ap->handle = handle;
        job->fn = nsoar_net_read_job;
        job->arg = ap;
        job->task = self;
        nsoar_io_offload_st(self, job, ap);
        return nsoar_string_new("", 0); /* 挂起；恢复后重进入取结果 */
    }
    NsoarNetReadArgs a;
    a.fd = h->fd;
    a.max = max;
    a.out = NULL;
    a.timeout_ms = h->read_timeout_ms;
    a.timed_out = 0;
    a.handle = handle;
    nsoar_io_offload(nsoar_net_read_job, &a);
    if (a.timed_out) h->last_timed_out = 1;
    if (h->closed || !a.out) return nsoar_string_new("", 0); /* EOF/出错：空串 */
    return a.out;
}

typedef struct {
    NsoarSock fd;
    const char* data;
    long long len;
    long long out; /* 已写字节数；<0 = 出错 */
} NsoarNetWriteArgs;

static void nsoar_net_write_job(void* p) {
    NsoarNetWriteArgs* a = (NsoarNetWriteArgs*)p;
    long long total = 0;
    while (total < a->len) {
        int n = send(a->fd, a->data + total, (int)(a->len - total), 0);
        if (n <= 0) {
            if (getenv("NSOAR_NET_DEBUG")) {
                fprintf(stderr, "[net] write fd=%lld 失败 n=%d errno=%lld\n",
                        (long long)a->fd, n, nsoar_net_errno());
            }
            break;
        }
        total += n;
    }
    a->out = total;
}



/* 等待 socket 可读：1 = 可读，0 = 超时，-1 = 出错。 */
static int nsoar_net_wait_readable(NsoarSock fd, long long ms) {
    if (ms <= 0) return 1;
    for (;;) {
        fd_set rs;
        FD_ZERO(&rs);
        FD_SET(fd, &rs);
        struct timeval tv;
        tv.tv_sec = (long)(ms / 1000);
        tv.tv_usec = (long)((ms % 1000) * 1000);
#ifdef _WIN32
        int rc = select(0, &rs, NULL, NULL, &tv);
#else
        int rc = select(fd + 1, &rs, NULL, NULL, &tv);
#endif
        if (rc > 0) return 1;
        if (rc == 0) return 0;
#ifdef EINTR
        if (nsoar_net_errno() == EINTR) continue;
#else
        if (nsoar_net_errno() == 4) continue;
#endif
        return -1;
    }
}

/* 写出整个字符串，返回已写字节数（<len 表示中途出错/对端关闭）。挂起点。 */
#ifdef _WIN32
/* 异步写：循环投递 WSASend 直到写完或出错（同步往返场景通常一次投递即可） */
/* 异步写的编排已迁 Nsoar（sched.nsr / netWriteIocp，D253）。 */
long long nsoar_net_write_iocp(NsoarNetHandle* h, const char* data, long long len);
#endif /* _WIN32 */

long long nsoar_net_write(long long handle, const char* data) {
    NsoarNetHandle* h = nsoar_net_check(handle, "net.Write: 无效连接句柄");
    if (h->closed || !data) return 0;
    long long len = (long long)strlen(data);
    if (len == 0) return 0;
#ifdef _WIN32
    if (t_cur_task && t_worker) return nsoar_net_write_iocp(h, data, len);
#endif
    NsoarTask* self = t_cur_task;
    if (self && self->stateless) {
        if (self->io_job) {
            NsoarNetWriteArgs* ap = (NsoarNetWriteArgs*)self->io_arg;
            long long out = ap->out;
            free(ap);
            free(self->io_job);
            self->io_job = NULL;
            self->io_arg = NULL;
            if (out < 0) return 0;
            return out;
        }
        NsoarNetWriteArgs* ap = (NsoarNetWriteArgs*)calloc(1, sizeof(*ap));
        NsoarIoJob* job = (NsoarIoJob*)calloc(1, sizeof(*job));
        if (!ap || !job) nsoar_panic("net.Write: 参数分配失败");
        ap->fd = h->fd;
        ap->data = data;
        ap->len = len;
        ap->out = 0;
        job->fn = nsoar_net_write_job;
        job->arg = ap;
        job->task = self;
        nsoar_io_offload_st(self, job, ap);
        return 0; /* 挂起；恢复后重进入取结果 */
    }
    NsoarNetWriteArgs a;
    a.fd = h->fd;
    a.data = data;
    a.len = len;
    a.out = 0;
    nsoar_io_offload(nsoar_net_write_job, &a);
    if (a.out < 0) return 0;
    return a.out;
}

/* ============================================================================
 * 客户端：连接远端（v1 支持 IPv4 字面量与主机名，走 getaddrinfo）
 * ============================================================================ */
typedef struct {
    const char* host;
    long long port;
    NsoarSock fd;
    long long ok;
} NsoarNetConnectArgs;

static void nsoar_net_connect_job(void* p) {
    NsoarNetConnectArgs* a = (NsoarNetConnectArgs*)p;
    a->fd = NSOAR_SOCK_INVALID;
    a->ok = 0;
    char portstr[16];
    snprintf(portstr, sizeof(portstr), "%lld", a->port);
    struct addrinfo hints;
    memset(&hints, 0, sizeof(hints));
    hints.ai_family = AF_INET;
    hints.ai_socktype = SOCK_STREAM;
    struct addrinfo* res = NULL;
    if (getaddrinfo(a->host, portstr, &hints, &res) != 0 || !res) return;
    for (struct addrinfo* it = res; it; it = it->ai_next) {
        NsoarSock fd = socket(it->ai_family, it->ai_socktype, it->ai_protocol);
        if (fd == NSOAR_SOCK_INVALID) continue;
        if (connect(fd, it->ai_addr, (int)it->ai_addrlen) == 0) {
            a->fd = fd;
            a->ok = 1;
            break;
        }
#ifdef _WIN32
        closesocket(fd);
#else
        close(fd);
#endif
    }
    freeaddrinfo(res);
}

/* 连接 host:port，成功返回连接句柄，失败返回 0。挂起点。 */
long long nsoar_net_connect(const char* host, long long port) {
    nsoar_net_ensure();
    if (!host || port <= 0 || port > 65535) return 0;
    NsoarTask* self = t_cur_task;
    if (self && self->stateless) {
        if (self->io_job) {
            NsoarNetConnectArgs* ap = (NsoarNetConnectArgs*)self->io_arg;
            NsoarSock fd = ap->fd;
            long long ok = ap->ok;
            free(ap);
            free(self->io_job);
            self->io_job = NULL;
            self->io_arg = NULL;
            if (!ok || fd == NSOAR_SOCK_INVALID) return 0;
            return nsoar_net_wrap_conn(fd);
        }
        NsoarNetConnectArgs* ap = (NsoarNetConnectArgs*)calloc(1, sizeof(*ap));
        NsoarIoJob* job = (NsoarIoJob*)calloc(1, sizeof(*job));
        if (!ap || !job) nsoar_panic("net.Connect: 参数分配失败");
        ap->host = host;
        ap->port = port;
        ap->fd = NSOAR_SOCK_INVALID;
        ap->ok = 0;
        job->fn = nsoar_net_connect_job;
        job->arg = ap;
        job->task = self;
        nsoar_io_offload_st(self, job, ap);
        return 0; /* 挂起；恢复后重进入取结果 */
    }
    NsoarNetConnectArgs a;
    a.host = host;
    a.port = port;
    a.fd = NSOAR_SOCK_INVALID;
    a.ok = 0;
    nsoar_io_offload(nsoar_net_connect_job, &a);
    if (!a.ok || a.fd == NSOAR_SOCK_INVALID) return 0;
    return nsoar_net_wrap_conn(a.fd);
}

/* ============================================================================
 * UDP 数据报（原型）
 *
 * 与 TCP 句柄共用 NsoarNetHandle 的生命周期（magic/refcount/close/timeout），
 * is_udp=1 区分。sendto/recvfrom 的 sockaddr 布局留在 C；对端地址以
 * 「主机序点分数值 + 主机序端口」保存，供 Nsoar 侧格式化为字符串。
 *
 * recv 通过 I/O 线程池执行（阻塞 worker 线程，原型阶段可接受）；带超时时
 * 先 select 等待可读，避免永久阻塞。
 * ============================================================================ */

long long nsoar_net_udp_bind_on(const char* host, long long port) {
    nsoar_net_ensure();
    NsoarSock fd = socket(AF_INET, SOCK_DGRAM, 0);
    if (fd == NSOAR_SOCK_INVALID) nsoar_panic("net.ListenUDP: socket 创建失败");
    int one = 1;
    setsockopt(fd, SOL_SOCKET, SO_REUSEADDR, (const char*)&one, sizeof(one));
    struct sockaddr_in addr;
    memset(&addr, 0, sizeof(addr));
    addr.sin_family = AF_INET;
    addr.sin_addr.s_addr = htonl(INADDR_ANY);
    if (host && *host && strcmp(host, "0.0.0.0") != 0) {
        if (inet_pton(AF_INET, host, &addr.sin_addr) != 1) {
#ifdef _WIN32
            closesocket(fd);
#else
            close(fd);
#endif
            return 0;
        }
    }
    addr.sin_port = htons((unsigned short)port);
    if (bind(fd, (struct sockaddr*)&addr, sizeof(addr)) != 0) {
#ifdef _WIN32
        closesocket(fd);
#else
        close(fd);
#endif
        nsoar_panic("net.ListenUDP: 绑定端口失败（被占用或权限不足）");
    }
    NsoarNetHandle* h = (NsoarNetHandle*)calloc(1, sizeof(NsoarNetHandle));
    if (!h) nsoar_panic("net.ListenUDP: 句柄分配失败");
    h->magic = NSOAR_NET_MAGIC;
    h->fd = fd;
    h->is_listener = 0;
    h->is_udp = 1;
    h->refcount = 1;
    return (long long)(intptr_t)h;
}

long long nsoar_net_udp_bind(long long port) {
    return nsoar_net_udp_bind_on(NULL, port);
}

/* UDP 广播开关（setsockopt SO_BROADCAST）；返回 1 成功。 */
long long nsoar_net_udp_set_broadcast(long long handle, long long on) {
    NsoarNetHandle* h = nsoar_net_check(handle, "net.Udp.SetBroadcast: 无效句柄");
    int v = on ? 1 : 0;
    return setsockopt(h->fd, SOL_SOCKET, SO_BROADCAST, (const char*)&v, sizeof(v)) == 0 ? 1 : 0;
}

/* 已绑定端口（0 表示失败）。 */
long long nsoar_net_udp_port(long long handle) {
    NsoarNetHandle* h = nsoar_net_check(handle, "net.Udp.Port: 无效句柄");
    struct sockaddr_in addr;
    socklen_t len = sizeof(addr);
    if (getsockname(h->fd, (struct sockaddr*)&addr, &len) != 0) return 0;
    return (long long)ntohs(addr.sin_port);
}

typedef struct {
    NsoarSock fd;
    const char* data;
    long long len;
    const char* host;
    long long port;
    long long sent; /* >=0 已写；<0 出错 */
} NsoarUdpSendArgs;

static void nsoar_net_udp_send_job(void* p) {
    NsoarUdpSendArgs* a = (NsoarUdpSendArgs*)p;
    a->sent = -1;
    char portstr[16];
    snprintf(portstr, sizeof(portstr), "%lld", a->port);
    struct addrinfo hints;
    memset(&hints, 0, sizeof(hints));
    hints.ai_family = AF_INET;
    hints.ai_socktype = SOCK_DGRAM;
    struct addrinfo* res = NULL;
    if (getaddrinfo(a->host, portstr, &hints, &res) != 0 || !res) return;
    for (struct addrinfo* it = res; it; it = it->ai_next) {
        int n = sendto(a->fd, a->data, (int)a->len, 0, it->ai_addr, (int)it->ai_addrlen);
        if (n >= 0) {
            a->sent = n;
            break;
        }
    }
    freeaddrinfo(res);
}

/* 发送一个数据报，返回写入字节数；<0 = 出错。 */
long long nsoar_net_udp_sendto(long long handle, const char* host, long long port, const char* data, long long len) {
    NsoarNetHandle* h = nsoar_net_check(handle, "net.Udp.SendTo: 无效句柄");
    if (h->closed || !host || !data || len < 0) return -1;
    if (port <= 0 || port > 65535) return -1;
    NsoarUdpSendArgs a;
    a.fd = h->fd;
    a.data = data;
    a.len = len;
    a.host = host;
    a.port = port;
    a.sent = -1;
    nsoar_io_offload(nsoar_net_udp_send_job, &a);
    return a.sent;
}

typedef struct {
    NsoarSock fd;
    long long max;
    long long timeout_ms;
    char* out; /* nsoar_string_new 分配；NULL = 超时/出错 */
    int timed_out;
    unsigned int peer_addr;
    int peer_port;
} NsoarUdpRecvArgs;

static int nsoar_net_udp_wait_readable(NsoarSock fd, long long ms) {
    if (ms <= 0) return 1;
    for (;;) {
        fd_set rs;
        FD_ZERO(&rs);
        FD_SET(fd, &rs);
        struct timeval tv;
        tv.tv_sec = (long)(ms / 1000);
        tv.tv_usec = (long)((ms % 1000) * 1000);
#ifdef _WIN32
        int rc = select(0, &rs, NULL, NULL, &tv);
#else
        int rc = select(fd + 1, &rs, NULL, NULL, &tv);
#endif
        if (rc > 0) return 1;
        if (rc == 0) return 0;
#ifdef EINTR
        if (nsoar_net_errno() == EINTR) continue;
#endif
        return -1;
    }
}

static void nsoar_net_udp_recv_job(void* p) {
    NsoarUdpRecvArgs* a = (NsoarUdpRecvArgs*)p;
    a->out = NULL;
    a->timed_out = 0;
    long long max = a->max;
    if (max <= 0) max = 65536;
    if (max > 1 << 20) max = 1 << 20;
    if (a->timeout_ms > 0) {
        int wr = nsoar_net_udp_wait_readable(a->fd, a->timeout_ms);
        if (wr == 0) {
            a->timed_out = 1;
            return;
        }
        if (wr < 0) return;
    }
    char* buf = (char*)malloc((size_t)max);
    if (!buf) return;
    struct sockaddr_in from;
    socklen_t fromlen = sizeof(from);
    int n = recvfrom(a->fd, buf, (int)max, 0, (struct sockaddr*)&from, &fromlen);
    if (n > 0) {
        a->out = nsoar_string_new(buf, (long long)n);
        a->peer_addr = ntohl(from.sin_addr.s_addr);
        a->peer_port = (int)ntohs(from.sin_port);
    } else if (n < 0 && nsoar_net_errno_is_timeout(nsoar_net_errno())) {
        a->timed_out = 1;
    }
    free(buf);
}

/* 接收一个数据报；空串 = 超时/出错（用 TimedOut 区分超时）。 */
char* nsoar_net_udp_recv(long long handle, long long max) {
    NsoarNetHandle* h = nsoar_net_check(handle, "net.Udp.ReadFrom: 无效句柄");
    if (h->closed) return nsoar_string_new("", 0);
    h->last_timed_out = 0;
    NsoarUdpRecvArgs a;
    a.fd = h->fd;
    a.max = max;
    a.timeout_ms = h->read_timeout_ms;
    a.out = NULL;
    a.timed_out = 0;
    a.peer_addr = 0;
    a.peer_port = 0;
    nsoar_io_offload(nsoar_net_udp_recv_job, &a);
    if (a.timed_out) h->last_timed_out = 1;
    h->last_peer_addr = a.peer_addr;
    h->last_peer_port = a.peer_port;
    if (!a.out) return nsoar_string_new("", 0);
    return a.out;
}

/* 最近一次 ReadFrom 的对端 IPv4（主机序点分数值）；无则 0。 */
long long nsoar_net_udp_peer_addr(long long handle) {
    NsoarNetHandle* h = nsoar_net_check(handle, "net.Udp.PeerAddr: 无效句柄");
    return (long long)h->last_peer_addr;
}

long long nsoar_net_udp_peer_port(long long handle) {
    NsoarNetHandle* h = nsoar_net_check(handle, "net.Udp.PeerPort: 无效句柄");
    return (long long)h->last_peer_port;
}
