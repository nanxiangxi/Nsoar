/* ============================================================================
 * ESC 并发运行时 C1：Worker 池 + 任务对象 + spawn/wait
 *
 * 设计要点（与 docs/语言设计/并发/架构设计.md 对齐）：
 *   - 任务对象惰性化：仅 {fn, closure, result, state}，首次挂起才分配状态机帧
 *     （C1 尚无挂起，帧结构预留）；
 *   - 每任务独立 Arena（mark 栈跟随任务），Worker 提供块池/根上下文；
 *   - Worker 亲和：spawn 由当前 Worker 入本地队列；空闲 Worker 可窃取
 *     其他 Worker 的就绪任务（不迁移正在运行/挂起的任务）；
 *   - C1 的 wait 是阻塞等待（主线程/测试用）；C2 接入状态机后改为挂起。
 * ============================================================================ */

#ifndef _WIN32
#include <sys/resource.h>
#endif

/* ---------------------------------------------------------------------------
 * 互斥锁与条件变量（D239 S1.5：实现已迁到 Nsoar）
 *
 * 为什么必须换掉平台结构体：CRITICAL_SECTION 40 字节、pthread_mutex_t 40
 * 字节、pthread_cond_t 48 字节，且初始化必须走平台 API。它们嵌在任务对象
 * 里，使得任务对象永远无法由 Nsoar 分配——「调度器迁 Nsoar」被这两块卡死。
 *
 * 改用 **8 字节原子槽 + 平台等待原语**后：
 *   - 任务对象里只剩 8 字节槽，Nsoar 可直接 mem.zeroed 并初始化；
 *   - 平台差异从 15 个 #ifdef 收敛到 nsoar_plat_wait/wake 两个桩符号；
 *   - 锁的实现（三态自旋 + 内核等待）与条件变量（序号槽 + 唤醒）都在
 *     pkg/std/runtime/lock.nsr，可被全量回归覆盖。
 *
 * C 侧只保留同名薄包装（inline），保持 221 处调用点不动。
 * ------------------------------------------------------------------------- */
typedef struct { long long v; } NsoarMutex;
typedef struct { long long seq; } NsoarCond;

/* 线程句柄与线程入口 ABI 仍由平台提供（线程创建本身是平台 ABI，
 * 见文档 §10.21.3：最终会改为 nsoar_plat_thread_spawn 汇编桩）。
 * 这一层与互斥/条件变量无关，S1.5 不动它。 */
#ifdef _WIN32
typedef HANDLE NsoarThread;
#define NSOAR_THREAD_RET DWORD
#define NSOAR_THREAD_CALL WINAPI
#else
typedef pthread_t NsoarThread;
#define NSOAR_THREAD_RET void*
#define NSOAR_THREAD_CALL
#endif

/* 平台桩（src/runtime/plat 下的汇编文件，D238） */
long long nsoar_plat_cpu_count(void);


/* Nsoar 侧实现（pkg/std/runtime/lock.nsr） */
void* nsoar_lock_new(void);
void nsoar_lock_destroy(void* l);
void nsoar_lock_lock(void* l);
void nsoar_lock_unlock(void* l);
long long nsoar_lock_try(void* l);
void* nsoar_cond_new(void);
void nsoar_cond_destroy(void* c);
void nsoar_cond_wait(void* c, void* l);
void nsoar_cond_timedwait(void* c, void* l, long long ms);
void nsoar_cond_signal(void* c);
void nsoar_cond_broadcast(void* c);

/* 初始化 = 置零（Nsoar 锁的 0 就是空闲；条件变量序号 0 是合法初值）。
 * 这样嵌在结构体里的槽无需额外分配，与旧 API 语义一致。 */
static void nsoar_mutex_init(NsoarMutex* m) { m->v = 0; }
static void nsoar_mutex_destroy(NsoarMutex* m) { (void)m; }
/* 加锁快路径内联在 C 侧：一条 CAS 竞争成功就直接进入临界区，不跨 crate
 * 调用 Nsoar 实现。通道环形、调度队列的锁竞争绝大多数都能在这条 CAS 上
 * 直接成功（临界区只有几次指针赋值），因此这是热路径上最有效的省法。
 * 只有 CAS 失败（真争用）才进入 Nsoar 的 lockSlow（自旋 + 内核等待）。 */
static void nsoar_mutex_lock(NsoarMutex* m) {
    if (__atomic_compare_exchange_n(&m->v, &(long long){0}, 1, 0,
                                    __ATOMIC_SEQ_CST, __ATOMIC_SEQ_CST)) return;
    nsoar_lock_lock(&m->v);
}
static void nsoar_mutex_unlock(NsoarMutex* m) {
    /* 无等待者（V==1 → 0）一条原子写即可；有等待者交给 Nsoar（唤醒全部） */
    if (__atomic_compare_exchange_n(&m->v, &(long long){1}, 0, 0,
                                    __ATOMIC_SEQ_CST, __ATOMIC_SEQ_CST)) return;
    nsoar_lock_unlock(&m->v);
}

/* 条件变量的 C 包装必须改名（nsoar_cond_wait 等是 Nsoar 侧的 ABI 符号，
 * 同名会冲突）。调用点仍用 nsoar_cond_* 宏转发到这些内部名。 */
static void nsoar_cond_init_impl(NsoarCond* c) { c->seq = 0; }
static void nsoar_cond_destroy_impl(NsoarCond* c) { (void)c; }
static void nsoar_cond_wait_impl(NsoarCond* c, NsoarMutex* m) {
    nsoar_cond_wait(&c->seq, &m->v);
}
static void nsoar_cond_timedwait_impl(NsoarCond* c, NsoarMutex* m, unsigned long ms) {
    nsoar_cond_timedwait(&c->seq, &m->v, (long long)ms);
}
static void nsoar_cond_signal_impl(NsoarCond* c) { nsoar_cond_signal(&c->seq); }
static void nsoar_cond_broadcast_impl(NsoarCond* c) { nsoar_cond_broadcast(&c->seq); }

#define nsoar_cond_init       nsoar_cond_init_impl
#define nsoar_cond_destroy    nsoar_cond_destroy_impl
#define nsoar_cond_wait       nsoar_cond_wait_impl
#define nsoar_cond_timedwait  nsoar_cond_timedwait_impl
#define nsoar_cond_signal     nsoar_cond_signal_impl
#define nsoar_cond_broadcast  nsoar_cond_broadcast_impl

static int nsoar_cpu_count(void) {
    long long n = nsoar_plat_cpu_count();
    return n > 0 ? (int)n : 4;
}

typedef struct NsoarScope NsoarScope;
struct NsoarIoJob; /* rt_io.inc：无栈 I/O 卸载的堆上作业 */

#ifdef _WIN32
#define NSOAR_HAS_FIBERS 1
typedef LPVOID NsoarFiber;
#else
#define NSOAR_HAS_FIBERS 0
typedef void* NsoarFiber;
#endif

/* ============================================================================
 * arena（运行时自举 D230 / D249）
 *
 * **实现与布局全部在 Nsoar**（src/runtime/nsr/arena.nsr）。Nsoar 侧符号由
 * linkname 提供（nsoar_arena_*），codegen 与 NIR 直接按名字发 call，
 * 不需要 C 侧声明；C 代码只把 `NsoarArena*` 当不透明指针存放，从不解引用。
 * ============================================================================ */

typedef struct NsoarArena NsoarArena;

typedef struct NsoarTask {
    struct NsoarTask* next;
    struct NsoarTask* scope_next; /* 所属结构化作用域链表 */
    struct NsoarTask* scope_prev; /* 同上，反向指针：收尾摘链 O(1) */
    long long unique_id; /* 单调递增的任务身份（对象回池后不重复）。
                          * SPSC 收发者判定必须用它，不能用对象地址——
                          * 地址会被池复用，两个不同任务别名成同一个。 */
    NsoarScope* scope;
    long long (*fn)(void*);
    void* closure;
    long long drop_closure_fn; /* 编译期合成的闭包/捕获释放函数（0=无） */
    long long result;
    /* 128 位任务结果的高 64 位（D378）。
     * 结果槽是「双字槽」16 字节：普通结果只用 result，128 位结果
     * （i128/u128）低半在 result、高半在 result_hi。闭包 ABI 仍是
     * long long，128 位结果由任务入口直接写入这两个字段（不装箱、
     * 不额外堆分配）。等待侧按 16 字节读回。 */
    long long result_hi;
    int done;
    int cancel_requested;
    int detached;       /* 1 = 自由任务：不进入 scope 任务链表，完成即回收对象
                         * （编译器判定「spawn 结果丢弃 + 无错误 + 标量/void 返回」） */
    int discard_handle; /* 1 = 句柄已被编译器丢弃：scope 收尾时额外释放初始引用
                         * （任务内 spawn 无法 detached，句柄无人 wait → 否则泄漏） */
    int has_error;      /* 结果是 {value, i16 error} 元组指针（编译期已知） */
    long long result_drop;  /* 编译期生成的槽级析构函数指针（0 = 无需释放） */
    long long result_clone; /* 编译期生成的槽级克隆函数指针（0 = 不克隆） */
    int error_code;     /* 任务结束时读出的错误标签（0=成功） */
    int result_arena;   /* 结果本体由继承函数分配在任务 arena（结束前提升为堆） */
    int error_consumed; /* 已被 wait_ex/wait_or_panic 消费 */
    int aborted;        /* 任务体被取消 longjmp 中止 */
    long long error_seq;/* 错误发生序号（普通 scope 选「首个」错误用） */
    long long last_yield_ms; /* 本轮连续执行的起点（safepoint 抢占计时） */
    unsigned int safepoints; /* safepoint 命中计数（摊销时间读取） */
    long long trace_id;      /* NSOAR_TRACE_TASKS 事件 id（0=未赋值） */
    long long refs;     /* 引用计数：scope 收尾快照 + 等待者共享所有权（Nsoar 侧 8 字节原子访问） */
    void* block_obj;    /* 当前阻塞的对象：chan / 目标任务 / NULL（sleep/io） */
    int block_kind;     /* 0=无 1=chan send 2=chan recv 3=task wait 4=sleep 5=io */
    int parked;         /* Fiber 已实际切出（SwitchToFiber 返回后置 1） */
    int cv_waiters;     /* 阻塞在 t->cv 上的非任务线程数（0 时完成路径免广播） */
    int wake_pending;   /* I/O 在切出前完成：由 task_run 在 parked 后入队 */
    int select_cursor;  /* select 就绪扫描起点（公平轮询：已关闭通道不会永久霸占） */
    NsoarMutex lock;
    NsoarCond cv;
    NsoarArena* arena;
    /* 有栈 Fiber 挂起后端 */
    NsoarFiber fiber;
    jmp_buf* jmp;                   /* 任务 Fiber 栈上的取消跳转点（每任务持有，
                                     * 可跨 worker 恢复：不能放 TLS） */
    int state;                      /* 0=Ready 1=Running 2=Waiting 3=Finished */
    struct NsoarWorker* owner;
    struct NsoarTask* wait_next;    /* 等待链表 */
    struct NsoarTask* fiber_waiters;/* 等待本任务完成的其他任务 */
    /* --- ESC 无栈状态机后端（backend=states） --- */
    int stateless;                  /* 1 = 由编译器生成的状态机 resume 驱动 */
    int started;                    /* 状态机已至少运行过一次 */
    void* frame;                    /* 状态机帧（calloc 分配，任务结束时释放） */
    long long frame_size;
    int (*resume)(void*, int);      /* i32 resume(i8* frame, i32 status) */
    volatile int suspend_flag;      /* 运行时挂起请求（由 suspend_take 消费） */
    int suspend_op;                 /* 挂起操作种类（sleep 重入判定用） */
    /* 任务局部的作用域栈顶：t_scope 是 worker TLS，任务切换/跨 worker 恢复
     * 时必须换入换出，否则同一 worker 上不同任务的 scope 栈会互相污染。 */
    struct NsoarScope* tls_scope;
    /* nsoar_scope_end_to* 的跨挂起游标（无栈后端） */
    struct NsoarScope* end_to_cur;
    long long end_to_first;
    /* 无栈 I/O 卸载：跨挂起保存堆上作业与参数（恢复后由包装函数释放） */
    struct NsoarIoJob* io_job;
    void* io_arg;
    /* 无栈 select：本任务是否已在各通道注册（恢复时先摘除再重扫）。
     * 不能复用 block_kind——task_run 在恢复前会清空它。 */
    int select_pending;
    /* 无栈 net 读写：跨挂起保存堆上的 NsoarNetOp/缓冲（rt_net.inc 解释） */
    void* net_st;
    long long net_wtotal; /* net 写超时路径：跨 chunk 累计已写字节 */

    /* 状态机子帧复用池（按帧头 +16 记录的尺寸精确匹配；单线程归属任务） */
    void* frame_pool;
    int frame_pool_count;
} NsoarTask;

struct NsoarScope {
    NsoarMutex lock;
    NsoarTask* head;
    NsoarScope* parent;
    long long trace_id;  /* NSOAR_TRACE_TASKS 事件 id */
    int is_try;          /* try_scope：聚合错误并取消兄弟任务 */
    int failed;
    long long first_error;
    long long first_error_seq; /* 首个错误的全局发生序号（普通 scope 收尾时取最小） */
    /* 无栈状态机：scope 收尾的跨挂起快照（快照持有任务引用，等待期间不释放） */
    NsoarTask** snap;
    int snap_n;
    int snap_cursor;
    int snap_active;
    int orphaned; /* 父任务被取消：对象留给仍在收尾的子任务引用（有界泄漏） */
    /* 自由任务（detached）计数：不在 head 链表里，收尾只需等待 pending 归零。
     * cancelled 供未来取消路径通过共享标志通知自由任务（当前仅非 try 作用域
     * 允许 detached，而 try 才会取消兄弟任务，故此处未被写入）。 */
    /* long long 而非 int：Nsoar 的 mem.atomic* 只有 8 字节宽度，
     * 自由任务的「完成即计数」必须由 Nsoar 侧原子完成（D247）。 */
    volatile long long pending;
    volatile int cancelled;
    int has_detached;   /* 曾有自由任务：收尾须「封口 + 等 pending 归零」 */
    volatile int sealed; /* 收尾侧已封口：此后再无新 spawn，pending 归零即真正完成 */
    NsoarCond dv_cv;
    int dv_cv_ready;
};

/* 作用域栈顶的**存储**已迁到 Nsoar（D247）：
 *   src/runtime/nsr/rt.nsr: thread_local_as("nsoar_t_scope") mut gScope ptr
 * C 侧用宏映射到那个固定 ABI 符号，31 处引用零改动。
 * 这是「调度器状态归 Nsoar 所有」的第一步：C 暂时还是读者，
 * 随着 scope 逻辑整体搬走，这些读者也会消失。 */
extern NSOAR_THREAD_LOCAL void* nsoar_t_scope;
#define t_scope ((NsoarScope*)nsoar_t_scope)
#define SET_T_SCOPE(v) (nsoar_t_scope = (void*)(v))

/* select 上下文（v2）：跨多个通道等待的注册对象。
 * 不能复用任务的 wait_next——同一任务同时挂在多个通道上，
 * 每次注册在每个通道上分配一个 NsoarSelectReg 节点，按 sel 反查摘除。 */
struct NsoarChan;

typedef struct NsoarSelect {
    struct NsoarChan** chans;
    int* kinds;                 /* 0 = recv 分支；1 = send 分支（可写就绪） */
    int n;
    int cap;
    void* result;               /* 已取出的 Option<T>（nsoar_select_take 转移） */
    NsoarTask* task;            /* 等待中的任务（非任务上下文为 NULL） */
} NsoarSelect;

typedef struct NsoarSelectReg {
    struct NsoarSelectReg* next;
    NsoarSelect* sel;
} NsoarSelectReg;

typedef struct NsoarWorker {
    int id;
    NsoarMutex lock;
    NsoarCond cv;
    NsoarTask* head;
    NsoarTask* tail;
    NsoarThread thread;
    NsoarArena* root_arena;
    NsoarFiber sched_fiber;    /* 该 worker 的调度器 Fiber */
    NsoarFiber spare_fiber;    /* 已完成任务归还的 Fiber（复用以免每任务创建/销毁） */
    NsoarTask* current_task;   /* 复用的任务 Fiber 从该字段取下一个任务 */
    volatile long long parked; /* 已进入条件变量等待：入队只需给 parked 的 worker 发信号（Nsoar 侧按 8 字节原子访问） */
    volatile int pending;      /* 队列内任务数的无锁提示（push/pop 在锁内增减；自旋读取） */
    NsoarTask* runnext;        /* 「下一个就跑」单槽（Go runqput 同款）：本地唤醒免队列锁 */
} NsoarWorker;

/* 自旋提示：短任务风暴下让 worker 先自旋再 park，避免每任务一次内核唤醒交互 */
/* ARM 目标（Windows ARM64 也定义 _MSC_VER）没有 _mm_pause：先按架构排除，
 * 否则 Windows ARM64 上会因 '_mm_pause' 未声明而编译失败。 */
#if defined(__aarch64__) || defined(__arm__)
#define NSOAR_PAUSE() ((void)0)
#elif defined(_MSC_VER)
#define NSOAR_PAUSE() _mm_pause()
#elif defined(__x86_64__) || defined(__i386__)
#define NSOAR_PAUSE() __builtin_ia32_pause()
#else
#define NSOAR_PAUSE() ((void)0)
#endif

#ifdef NSOAR_DEBUG_SCHED
#define SCHED_LOG(...) fprintf(stderr, __VA_ARGS__)
#else
#define SCHED_LOG(...) ((void)0)
#endif

/* used：这些偏移函数只被**另一侧的 Nsoar 编译单元**调用，本单元看不到
 * 调用者；没有 used 时 clang 会把「无使用者 + 纯常量」的 static 定义整个
 * 删掉（实测符号变成未定义，链接时才暴露）。 */
#if defined(_MSC_VER) && !defined(__clang__)
#define NSOAR_OFF_ATTR __declspec(noalias)
#else
#define NSOAR_OFF_ATTR __attribute__((const, used))
#endif

/* ---- 任务生命周期追踪（NSOAR_TRACE_TASKS=1，输出到 stderr） ----
 * 无栈模型最终要能回答「谁在等谁」；有栈 Fiber 后端先用事件流提供等价信息：
 * spawn/run/yield/block/wake/done/abort/wait/scope 的先后关系与 id。
 * 追踪关闭时每条事件只多一次静态标志判断（热路径无锁、无格式化）。 */
static volatile int g_trace_on = -1;
static long long g_trace_seq = 0;

static int nsoar_trace_enabled(void) {
    int v = g_trace_on;
    if (v < 0) {
        const char* e = getenv("NSOAR_TRACE_TASKS");
        v = (e && *e && !(e[0] == '0' && e[1] == 0)) ? 1 : 0;
        g_trace_on = v;
    }
    return v;
}

/* 整行一次写出：前缀与正文分两次 fprintf 时，多个 worker 的事件会
 * 交错成「[nsr] [nsr] run ...」。格式化到栈缓冲后单次 fwrite，
 * 由 stdio 的流锁保证整行原子。 */
static void nsoar_trace_printf(const char* fmt, ...) {
    char buf[512];
    int n = snprintf(buf, sizeof(buf), "[nsr] ");
    if (n < 0) return;
    va_list ap;
    va_start(ap, fmt);
    int m = vsnprintf(buf + n, sizeof(buf) - (size_t)n, fmt, ap);
    va_end(ap);
    if (m < 0) return;
    size_t len = (size_t)n + (size_t)m;
    if (len >= sizeof(buf)) len = sizeof(buf) - 1; /* 截断：保留换行以外内容 */
    fwrite(buf, 1, len, stderr);
}

#define TRACE_TASK(...) do { if (nsoar_trace_enabled()) nsoar_trace_printf(__VA_ARGS__); } while (0)

/* 追踪 id 分配：不依赖 g_sched_lock（scope 可能在运行时启动前创建，
 * 此时 CRITICAL_SECTION 尚未初始化）。原子自增在任意线程安全。 */
#ifdef _WIN32
static long long nsoar_trace_next_id(void) {
    return (long long)InterlockedIncrement64((volatile LONG64*)&g_trace_seq);
}
#else
static long long nsoar_trace_next_id(void) {
    return __sync_add_and_fetch(&g_trace_seq, 1);
}
#endif

static NsoarWorker* g_workers = NULL;
static int g_worker_count = 0;      /* 预分配容量（全部 Worker 结构/锁均已初始化） */
static volatile int g_live_workers = 0; /* 已启动的线程数（可按需扩容） */
static int g_max_workers = 0;       /* 扩容上限 */
static int g_blocked_workers = 0;   /* 正在阻塞等待（wait/chan/scope）的 worker 数 */
static volatile int g_shutdown = 0;
static NsoarMutex g_boot_lock;
static int g_boot_lock_ready = 0;
static NsoarMutex g_sched_lock;   /* 全局唤醒/计数 */
static NsoarCond g_sched_cv;
static int g_idle_workers = 0;
static unsigned int g_rr = 0;     /* spawn 轮转 */
/* 轮转取号：原子自增，免去每 spawn 一次 g_sched_lock（spawn 风暴下每任务
 * 一次全局锁）。 */
static unsigned int nsoar_rr_next(void) {
#if defined(_MSC_VER) && !defined(__clang__)
    return (unsigned int)InterlockedIncrement((volatile LONG*)&g_rr);
#else
    return (unsigned int)__sync_add_and_fetch(&g_rr, 1u);
#endif
}
long long g_error_seq = 0; /* 任务错误发生次序（原子自增，无需加锁） */
/* 任务身份序号：每次 nsoar_task_alloc 取一个新号。任务对象来自池，
 * 地址会复用，因此 SPSC 收发者判定必须用这个号而不是指针
 * （否则两个不同任务被别名成同一个，违约检测时有时无）。 */
static long long g_task_seq = 0;

/* 序号批量预留（D370）。
 *
 * 原先每个任务都要一次全局原子自增。100 万次 spawn = 100 万次跨核
 * 原子操作，实测 `many` 基准里每任务固定成本 360ns（Go 的 goroutine
 * 创建约 200ns），其中原子自增占显著比例。
 *
 * 改为**线程本地批量预留**：一次原子操作预留 256 个号，之后 255 次
 * 都只是本地递增。原子操作次数降到 1/256。
 *
 * 正确性：序号只需「唯一」且「单调趋势」，不要求全局严格连续。
 * SPSC 收发者判定用它区分不同任务对象（见上方注释），跳号不影响。 */
#define NSOAR_TASK_SEQ_BATCH 256
static NSOAR_THREAD_LOCAL long long t_task_seq_next = 0;
static NSOAR_THREAD_LOCAL long long t_task_seq_end = 0;

long long nsoar_task_next_seq(void) {
    if (t_task_seq_next >= t_task_seq_end) {
        long long base;
#if defined(_MSC_VER) && !defined(__clang__)
        base = InterlockedExchangeAdd64((volatile LONG64*)&g_task_seq,
                                        NSOAR_TASK_SEQ_BATCH);
#else
        base = __sync_fetch_and_add(&g_task_seq, (long long)NSOAR_TASK_SEQ_BATCH);
#endif
        t_task_seq_next = base + 1;
        t_task_seq_end = base + NSOAR_TASK_SEQ_BATCH;
    }
    long long v = t_task_seq_next;
    t_task_seq_next = v + 1;
    return v;
}
/* Nsoar 侧（sched.nsr / taskFinish）取下一个错误序号。
 * 用原子自增而不是 g_sched_lock：运行时启动前 scope 也可能创建，
 * 而那把锁此时尚未初始化。 */
long long nsoar_rt_next_error_seq(void) {
    return __atomic_add_fetch(&g_error_seq, 1, __ATOMIC_RELAXED);
}
/* 任务对象池：空任务风暴（many）下每任务 calloc/calloc(arena)/
 * InitializeCriticalSection / Delete / free 是主要成本（1M×400B 全新页约
 * 110ns/任务，主要是缺页）。回收完成的任务对象（连同其已初始化的 lock/cv
 * 与 arena）复用。自由任务（detached）在完成当下即回收到全局池；spawn 线程
 * 从池中取用，因此风暴期间对象数量稳态有界、几乎不再新分配。
 * 每线程本地缓存 + 全局池：本地缓存减少全局锁次数（每 NSOAR_POOL_BATCH 次
 * 一次），跨线程的「worker 释放 → 主线程分配」经由全局池中转。 */
/* 任务池的**全部状态**（线程本地自由链 + 全局池）已归 Nsoar 所有
 * （sched.nsr 的 tTaskFree / gPoolHead / gPoolLock，D239 S2）。
 * 这里不再保留同名 C 变量——两套池变量会让「谁在持有对象」无法判断。 */
/* 全局聚合队列（injector）：free 任务（detached）只有主线程一个生产者，
 * 若逐个 round-robin 到 N 条 worker 队列，主线程每任务要触碰 N 条不同缓存行
 * （32 worker 下每个任务 N 次跨核缓存行失效），是 1M 空任务风暴的主要成本。
 * 改为：主线程统一投递到这一条热队列（缓存常驻），worker 空闲时按批（32）
 * 取回本地队列执行，把跨核加锁次数降到 ~1/BATCH。任务在派生当下即发布，
 * 不做任何延迟，因此「派生后阻塞等待」不会死锁。 */
#define NSOAR_INJECT_DRAIN 32
static NsoarTask* g_inject_head = NULL;
/* long long 而非 int：Nsoar 的 mem.atomic* 只有 8 字节宽度。
 * 4 字节字段被 8 字节原子改会连相邻的 g_inject_wake_level 一起改
 * （D247/D249 记过的同类隐患）。无锁注入队列（D258）依赖这一点。
 * 队列已是 CAS 栈：只有头指针与计数，没有 tail/lock（旧字段已删除）。 */
static volatile long long g_inject_n = 0;
static int g_inject_wake_level = 0; /* 积压每增长该阈值就唤醒一个 park 的 worker */
/* 「聚合队列已有一个未完成的唤醒」去重标志：低积压（逐条 spawn→wait）时
 * 每次 push 都唤醒一个 idle worker，消除 5ms park 轮询延迟；风暴时由该
 * 标志把唤醒合并成「每次 drain 一个」，不产生信号风暴。 */
static volatile long long g_inject_wake_pending = 0;
long long nsoar_inject_wake_pending_ptr(void) {
    return (long long)(intptr_t)&g_inject_wake_pending;
}
/* 当前 worker 指针的存储已迁到 Nsoar（D247）。 */
extern NSOAR_THREAD_LOCAL void* nsoar_t_worker;
#define t_worker ((NsoarWorker*)nsoar_t_worker)
#define SET_T_WORKER(v) (nsoar_t_worker = (void*)(v))
/* 当前任务指针的存储已迁到 Nsoar（D247）：rt.nsr 的
 * thread_local_as("nsoar_t_cur_task") mut gCurTask ptr。 */
extern NSOAR_THREAD_LOCAL void* nsoar_t_cur_task;
#define t_cur_task ((NsoarTask*)nsoar_t_cur_task)
#define SET_T_CUR_TASK(v) (nsoar_t_cur_task = (void*)(v))

static int nsoar_trace_worker_id(void) {
    return t_worker ? t_worker->id : -1;
}

/* 当前任务/作用域的短 id（追踪输出用；未分配时为 0） */
static long long nsoar_trace_cur_task_id(void) {
    return t_cur_task ? t_cur_task->trace_id : 0;
}

/* 协作式取消的跳转点存放在任务对象里（t->jmp），不放 TLS：
 * 阻塞任务可能被调度到另一个 worker 恢复，跳转点必须跟着任务走。 */

/* sync 同步原语（NsoarParker）的取消摘链已迁 Nsoar（sched.nsr）。 */

/* ---- 定时器（time.Sleep 的 Fiber 感知实现） ---- */
typedef struct NsoarTimer {
    struct NsoarTimer* next;
    long long deadline;
    NsoarTask* task;   /* kind 0：到期唤醒的任务 */
    int kind;          /* 0 = 任务唤醒；1 = net 操作超时 */
    void* obj;         /* kind 1：NsoarNetOp* */
} NsoarTimer;

static NsoarMutex g_timer_lock;
static NsoarCond g_timer_cv;
static int g_timer_ready = 0;
static volatile int g_timer_started = 0;
static NsoarTimer* g_timers = NULL;
static NsoarThread g_timer_thread;
/* net 超时裁决由 Nsoar 的定时器循环调用（sched.nsr / timerLoop），
 * 实现见 rt_net.inc。不能再声明成 static，否则定义变内部链接、
 * 无 C 调用者时会被整段丢弃。 */
void nsoar_net_op_timeout(void* op);
void nsoar_timer_ensure(void);

/* scope 收尾在无栈后端挂起时的内部哨兵（错误标签是 i16，不会与之冲突） */
#define NSOAR_SCOPE_SUSPENDED ((long long)INT64_MIN)

void nsoar_worker_block_begin(void);
void nsoar_worker_block_end(void);
static void nsoar_task_wake(NsoarTask* t); /* 定义在 sched.nsr（D247） */
void nsoar_task_free(NsoarTask* t); /* 定义在下方；scope 收尾（Nsoar 侧）也要调 */
void nsoar_task_cancel_wake(NsoarTask* t); /* sched.nsr（D249） */
void* nsoar_frame_alloc(long long size);
void nsoar_frame_free(void* p);
void nsoar_task_frame_pool_flush(void* t); /* 定义在 sched.nsr（D239） */
void nsoar_task_pool_put(void* t);          /* 定义在 sched.nsr（D239 S2） */

/* 任务被取消后的资源兜底回收已迁 Nsoar（sched.nsr / taskCancelCleanup，
 * D249）：释放 I/O 作业缓冲、net 状态、沿作用域链传播取消并释放快照引用。
 * 三者都只是「按偏移读写任务/作用域对象 + 调用既有 Nsoar 函数」。 */

/* 定义在 rt_drop.inc（unity build，位于本文件之后） */
char* nsoar_clone_desc(const char* ptr, const char* desc, const char* table);

/* 任务结果的 arena 提升已迁到 Nsoar（sched.nsr / promoteArenaResult，D249）——
 * 它只是「按描述串决定要不要深克隆」的纯算法，不需要 C。 */
void nsoar_promote_arena_result(NsoarTask* t);


/* 就绪队列的入队/出队/窃取实现已迁到 Nsoar（sched.nsr，D241）。 */
void nsoar_task_push_locked(NsoarWorker* w, NsoarTask* t);
NsoarTask* nsoar_task_pop_locked(NsoarWorker* w);
NsoarTask* nsoar_task_pop(NsoarWorker* w);
NsoarTask* nsoar_task_steal(NsoarWorker* self);

/* ============================================================================
 * 任务入队与自由任务聚合队列已整体迁到 Nsoar（sched.nsr，D247）：
 *   nsoar_task_enqueue / nsoar_inject_push / nsoar_inject_wake_all
 *   injectDrain（本地辅助）
 * 这里的 C 调用点改用声明。
 * ============================================================================ */
void nsoar_task_enqueue(NsoarWorker* w, NsoarTask* t);
void nsoar_inject_push(NsoarTask* t);
void nsoar_inject_wake_all(void);
long long nsoar_inject_drain(NsoarWorker* self, long long max);

/* ---- 结构化作用域（C2 切片）：跟踪 spawn 的任务，scope 结束等待全部完成 ---- */

/* 任务对象池（ensure/refill/flush）的实现已整体迁到 Nsoar
 * （sched.nsr / poolEnsure / poolRefill / poolFlush，D239 S2）；
 * 这里原有三个 C 版本自 S2 起就没有调用者（任务分配全程走 Nsoar），
 * 故删除，避免留下两套池逻辑互相漂移。 */

/* 分配/复用任务对象（D239 S2：实现已迁到 sched.nsr / nsoar_task_alloc）。
 * 复用路径保留 arena 指针、其余整块清零；lock/cv 槽清零即「空闲/序号 0」，
 * 因为 S1.5 后它们就是 8 字节原子槽（不再是平台结构体）。 */
NsoarTask* nsoar_task_alloc(void); /* 定义在 sched.nsr（D239 S2） */

void nsoar_task_free(NsoarTask* t); /* 实现已迁到 sched.nsr / taskFree（D249） */

/* 作用域对象的分配、链表增删已迁到 Nsoar（src/runtime/nsr/sched.nsr，D247）。
 * 这里只留声明：布局由本文件的 offsetof 表（nsoar_scope_off_*）描述，
 * 两侧共用同一份结构体定义，不会各自维护一份。 */
void nsoar_scope_add(NsoarTask* t, NsoarScope* s);
void nsoar_scope_remove(NsoarTask* t);
long long nsoar_scope_begin(void);
long long nsoar_scope_begin_try(void);

/* scope 收尾实现已迁到 Nsoar（sched.nsr）；这里只声明 C 侧仍要调用的符号。 */
void nsoar_scope_note_error(NsoarTask* t);
void nsoar_scope_cancel_siblings(NsoarScope* s, NsoarTask* exclude,
                                 int record_error, int err);

/* ---- 追踪钩子：事件正文已迁 Nsoar（sched.nsr / traceXxx，D256） ----
 * 只有「判定是否启用」与「分配事件 id」仍在这里（读环境变量、原子自增），
 * 其余（拼行、写 stderr）都在 Nsoar —— 那些只是把整数和字面量写出去，
 * 不需要变参调用也能做。 */
long long nsoar_rt_trace_on(void) { return nsoar_trace_enabled(); }
long long nsoar_rt_trace_new_id(void) { return nsoar_trace_next_id(); }
long long nsoar_rt_worker_id(void) { return (long long)nsoar_trace_worker_id(); }
long long nsoar_rt_cur_task_id(void) { return nsoar_trace_cur_task_id(); }

/* 抢占阈值：环境变量只解析一次（热路径每 64 次回边读一次）。 */
/* 读环境变量为整数（Nsoar 侧调；getenv/atoi 属平台层，留 C）。
 * 未设置或为空时返回 def。 */
/* ---- 定时器：结构布局与全局状态（供 Nsoar 侧实现定时器算法，D248） ----
 * 只导出**地址**与**偏移**：链表的插入/摘除/到期判定全部在 Nsoar。 */
#define NSOAR_TIMER_OFF(name)     NSOAR_OFF_ATTR long long nsoar_timer_off_##name(void) { return (long long)offsetof(NsoarTimer, name); }
NSOAR_TIMER_OFF(next)
NSOAR_TIMER_OFF(deadline)
NSOAR_TIMER_OFF(task)
NSOAR_TIMER_OFF(kind)
NSOAR_TIMER_OFF(obj)
#undef NSOAR_TIMER_OFF
NSOAR_OFF_ATTR long long nsoar_timer_sizeof(void) { return (long long)sizeof(NsoarTimer); }

long long nsoar_timer_list_ptr(void) { return (long long)(intptr_t)&g_timers; }
long long nsoar_timer_lock_ptr(void) { return (long long)(intptr_t)&g_timer_lock; }
long long nsoar_timer_cv_ptr(void) { return (long long)(intptr_t)&g_timer_cv; }
long long nsoar_runtime_booted(void) { return (long long)g_boot_lock_ready; }

/* ---- worker 主循环仍需要的两个全局（自旋计数/待取任务数） ----
 * 自旋参数（NSOAR_SPIN 等）与「正在自旋的 worker 数」已归 Nsoar 自己持有
 * （sched.nsr 的包级变量），不再需要 C 侧访问器。 */
long long nsoar_shutdown_ptr(void) { return (long long)(intptr_t)&g_shutdown; }
long long nsoar_inject_n_value(void) { return (long long)g_inject_n; }
long long nsoar_inject_drain_batch(void) { return 32; }


/* nsoar_getenv_int 已迁 Nsoar（sched.nsr / getenvInt，D251）：getenv + atoll
 * 都是普通 libc 调用，Nsoar 用 extern fn 直接调。 */

/* nsoar_rt_preempt_ms 已迁 Nsoar（sched.nsr / preemptMs，D257）：
 * 只是 getenv + atoll + 合法性钳制，与 getenvInt 同一类。 */

/* ============================================================================
 * scope 收尾已整体迁到 Nsoar（src/runtime/nsr/sched.nsr，D247）：
 *   nsoar_scope_end_try / end / end_err / panic_if_err / end_to / end_to_err
 *   nsoar_scope_cancel_siblings / nsoar_scope_note_error
 * 收尾的等待、聚合、封口逻辑全部是「按偏移读写任务对象 + 登记等待者」，
 * 不含任何平台指令。这里只保留两个 C 侧入口：
 *   1) nsoar_rt_scope_finish_fib：有栈 Fiber 后端的切栈等待（平台 ABI）；
 *   2) trace 正文格式化（Nsoar 没有变参调用）。
 * ============================================================================ */

/* scope 收尾的实现已迁 Nsoar（sched.nsr / scopeFinishFib，D257）：
 * 快照子任务、等 done、聚合首个未消费错误、摘链、释放快照引用、
 * 封口等待自由任务——每一步用的原语都在 Nsoar。平台相关的只有
 * nsoar_rt_fiber_switch_out，本来就是 extern。 */

/* 从队列取一个任务；调用方必须已持有 w->lock */


/* 从其他 Worker 队尾窃取一个就绪任务（不迁移运行中/挂起任务） */
/* 窃取：只取「尚未启动」的任务（fiber == NULL）：
 *  - 已启动/挂起的任务绑定了创建它的 Fiber 与 worker TLS（t_worker/
 *    t_cur_task），跨线程恢复会读到错误的 TLS 上下文；
 *  - 未启动任务没有 Fiber，任何 worker 都可以第一次运行它。
 * 从队尾方向（链表中最后一个未启动者）取，降低与属主 worker 头部取任务的争用。
 * 注：曾实现「prev 回退 + trylock + 批量」以消除 O(队列长度) 的锁内扫描，
 * A/B 实测 `many` 32 worker 反而慢 10%（批量取回本地队列的加解锁开销超过
 * 省下的锁获取），故保留原实现（见 docs/语言设计/并发/并发性能诊断.md 第八节）。 */


#ifdef _WIN32
#define NSOAR_TID() ((long long)GetCurrentThreadId())
#else
#define NSOAR_TID() ((long long)(intptr_t)pthread_self())
#endif

/* 当前线程 id（非任务上下文用线程 id 作为 SPSC 身份；Nsoar 侧调用）。
 * 线程 id 的取法属平台层（WIN32 GetCurrentThreadId / pthread_self）。 */
/* nsoar_tid 已改由平台汇编桩 nsoar_plat_tid 提供（D251），
 * Nsoar 侧直接 extern 调用——不再经过 C 的 #ifdef 宏。 */

/* 唤醒等待本任务结束的其他任务已迁 Nsoar（sched.nsr / taskWakeFiberWaiters，
 * D249）：它走的是 taskWake 的 parked 协议，与调度器同侧。 */

/* 协作式取消：在挂起点恢复后调用。任务体被取消时从当前 Fiber 栈
 * longjmp 回入口，不再执行后续语句。任务内的确定性 drop 不会运行；
 * 该任务 arena 在任务对象释放时整体回收（无泄漏，语义文档化）。 */
void nsoar_task_abort(NsoarTask* t) {
    if (!t) return;
    if (t->has_error) {
        long long* tuple = (long long*)calloc(2, sizeof(long long));
        if (tuple) *(short*)((char*)tuple + 8) = 1; /* 取消错误标签 */
        t->result = (long long)(intptr_t)tuple;
    } else {
        t->result = 0;
    }
    t->aborted = 1;
    TRACE_TASK("abort id=%lld worker=%d fiber=%d\n", t->trace_id,
               nsoar_trace_worker_id(), t->fiber ? 1 : 0);
    if (t->jmp) {
        jmp_buf* jb = t->jmp;
        t->jmp = NULL;
        longjmp(*jb, 1);
    }
}

/* ============================================================================
 * task_run 的平台钩子（D247）
 *
 * 任务执行骨架（切 arena、换作用域栈、置 TLS、推进状态机、收尾后按挂起
 * 协议补入队）全部在 Nsoar（sched.nsr / nsoar_rt_task_run）。这里只剩
 * 三件必须接触平台 ABI 的事：创建/复用 Fiber、SwitchToFiber、归还/销毁 Fiber。
 * ============================================================================ */

/* Fiber 入口（Fiber 起始例程是 void (*)(void*)，不是线程入口的 DWORD WINAPI） */
static void nsoar_task_fiber_entry(void* arg);
/* 取消清理（Nsoar 实现，sched_net.nsr / taskCancelCleanup）：传播取消到
 * 嵌套 scope 子任务、释放 I/O/net 状态。 */
void nsoar_task_cancel_cleanup(NsoarTask* t);

/* 确保任务有可运行的 Fiber（优先复用本 worker 归还的那个），
 * 设为 current_task 后切入；返回即表示任务让出或结束。 */
void nsoar_rt_fiber_begin(NsoarTask* t) {
#if NSOAR_HAS_FIBERS
    if (!t_worker) nsoar_panic("任务在非 worker 线程上运行");
    if (!t->fiber) {
        if (t_worker->spare_fiber) {
            t->fiber = t_worker->spare_fiber;
            t_worker->spare_fiber = NULL;
        } else {
            long long stackSize = 64 * 1024;
            const char* env = getenv("NSOAR_FIBER_STACK");
            if (env && *env) {
                long long v = atoll(env);
                if (v >= 16 * 1024 && v <= 8 * 1024 * 1024) stackSize = v;
            }
            t->fiber = CreateFiber((SIZE_T)stackSize, nsoar_task_fiber_entry, t_worker);
            if (!t->fiber) nsoar_panic("任务 Fiber 创建失败");
        }
    }
    t_worker->current_task = t;
    SwitchToFiber(t->fiber);
#else
    (void)t;
#endif
}

/* 任务结束、已回到调度器上下文：Fiber 归还复用池（每 worker 保留一个），
 * 多余才销毁。必须在置 done 之前做——等待方收到 done 会立即 free 任务对象。 */
void nsoar_rt_fiber_end(NsoarTask* t) {
#if NSOAR_HAS_FIBERS
    if (!t || !t->fiber || !t_worker) return;
    if (!t_worker->spare_fiber) {
        t_worker->spare_fiber = t->fiber;
    } else {
        DeleteFiber(t->fiber);
    }
    t->fiber = NULL;
#else
    (void)t;
#endif
}

/* 有栈后端：从任务 Fiber 切回调度器 Fiber（通道/select/park 的挂起路径用）。
 * 切换本身是平台 ABI，Nsoar 侧只调用它。 */
void nsoar_rt_fiber_switch_out(void) {
#if NSOAR_HAS_FIBERS
    if (t_worker && t_worker->sched_fiber) SwitchToFiber(t_worker->sched_fiber);
#endif
}

/* 有栈后端：任务被唤醒恢复执行后，标记自己重新处于 Running。 */
/* 自旋提示：让 worker 空转时先 PAUSE 而不是持续抢缓存行。
 * 指令本身是平台层（_mm_pause / yield）。 */
void nsoar_plat_pause(void) { NSOAR_PAUSE(); }

/* worker 线程的调度器 Fiber：有栈后端下把当前线程转成一个 Fiber（平台 ABI）。 */
void nsoar_rt_fiber_init_sched(void) {
#if NSOAR_HAS_FIBERS
    NsoarWorker* w = t_worker;
    if (!w) return;
    w->sched_fiber = ConvertThreadToFiber(NULL);
    if (!w->sched_fiber) nsoar_panic("调度器 Fiber 初始化失败");
#endif
}

/* worker 线程退出：把 Fiber 还原成普通线程，并回收复用的 spare Fiber。 */
void nsoar_rt_fiber_fini_sched(void) {
#if NSOAR_HAS_FIBERS
    NsoarWorker* w = t_worker;
    if (!w) return;
    if (w->spare_fiber) {
        DeleteFiber(w->spare_fiber);
        w->spare_fiber = NULL;
    }
    ConvertFiberToThread();
#endif
}

void nsoar_rt_fiber_switch_in(void) {
#if NSOAR_HAS_FIBERS
    if (t_cur_task) t_cur_task->state = 1;
#endif
}

/* 任务执行入口（实现在 sched.nsr）。 */
void nsoar_rt_task_run(NsoarTask* t);

/* safepoint 的判定与无栈让出已迁到 Nsoar（sched.nsr / nsoar_safepoint，
 * D247）。只剩「有栈 Fiber 任务让出」这一条平台路径在这里：重新入队后
 * SwitchToFiber 切回调度器 Fiber。 */
void nsoar_rt_safepoint_yield_fib(NsoarTask* t) {
#if NSOAR_HAS_FIBERS
    if (!t || !t_worker) return;
    t->state = 0; /* Ready */
    nsoar_task_enqueue(t_worker, t);
    SwitchToFiber(t_worker->sched_fiber);
#else
    (void)t;
#endif
}

static void nsoar_task_fiber_entry(void* arg)
{
#if NSOAR_HAS_FIBERS
    /* 任务 Fiber 常驻循环：执行完一个任务后回到调度器，Fiber 留在
     * worker 的复用池里。下一个任务只需设置 current_task 再切回来，
     * 不必每任务 CreateFiber/DeleteFiber（派生成本的主要部分）。 */
    (void)arg;
    for (;;) {
        /* 必须用「当前线程」的 worker：任务被取消/唤醒后可能由另一个
         * worker 恢复执行，arg 是创建 Fiber 时的旧 worker。切回旧
         * worker 的调度器 Fiber 会跨线程切换正在运行的 Fiber（崩溃）。 */
        NsoarWorker* w = t_worker;
        if (!w) return;
        NsoarTask* t = w->current_task;
        if (!t) return;
        jmp_buf jb;
        t->jmp = &jb;
        if (setjmp(jb) == 0) {
            t->result = t->fn(t->closure);
            nsoar_promote_arena_result(t);
        } else {
            /* 取消 longjmp：任务体中止后仍必须传播取消到嵌套 scope 的
             * 子任务并释放 I/O/net 状态（此前只有 states 后端在
             * runStateless 里调用，fibers 后端的子任务不会被取消）。 */
            nsoar_task_cancel_cleanup(t);
        }
        /* setjmp 返回 1：任务体在挂起点被取消，result 已由 abort 设置 */
        t->jmp = NULL;
        t->state = 3; /* Finished */
        SwitchToFiber(w->sched_fiber);
    }
#else
    NsoarTask* t = (NsoarTask*)arg;
    long long result = t->fn(t->closure);
    t->result = result;
    t->state = 3; /* Finished */
#endif
}

/* 任务收尾（释放闭包捕获 / 读错误标签 / 置 done + 唤醒等待者 /
 * 自由任务计数与回收）已整体迁到 Nsoar（sched.nsr / nsoar_task_finish，D247）。 */
void nsoar_task_finish(NsoarTask* t);

void nsoar_rt_scope_pending_inc(NsoarScope* s); /* sched.nsr */

/* 到期循环的实现在 sched.nsr（linkname nsoar_timer_loop）。 */
void nsoar_timer_loop(void);

/* ---- 定时器线程：只有线程入口壳在这里（平台 ABI 决定返回类型与调用约定）。
 * 到期循环（取表头 / 比 deadline / 摘链 / 唤醒）已迁 Nsoar
 * （sched.nsr / timerLoop，D249）。 ---- */
#ifdef _WIN32
static DWORD WINAPI nsoar_timer_entry(LPVOID arg)
#else
static void* nsoar_timer_entry(void* arg)
#endif
{
    (void)arg;
    nsoar_timer_loop();
#ifdef _WIN32
    return 0;
#else
    return NULL;
#endif
}

void nsoar_timer_ensure(void) {
    if (g_timer_started) return;
    /* g_timer_lock 已在 nsoar_runtime_ensure 中初始化 */
    nsoar_mutex_lock(&g_timer_lock);
    if (!g_timer_started) {
#ifdef _WIN32
        g_timer_thread = CreateThread(NULL, 0, nsoar_timer_entry, NULL, 0, NULL);
#else
        pthread_create(&g_timer_thread, NULL, nsoar_timer_entry, NULL);
#endif
        g_timer_started = 1;
    }
    nsoar_mutex_unlock(&g_timer_lock);
}

/* 定时器节点的插入/摘除已迁 Nsoar（sched.nsr / timerArm / timerCancel，
 * D248）：有序插入、按指针摘链、到期判定都是纯链表算法，锁也在 Nsoar 侧
 * （g_timer_lock 的地址由 nsoar_timer_lock_ptr 导出）。
 * 这里只留 extern 声明供 rt_net.inc 的超时路径调用。 */
NsoarTimer* nsoar_timer_arm(long long ms, NsoarTask* task, int kind, void* obj);
long long nsoar_timer_cancel(NsoarTimer* tm);

/* 挂起 ms 毫秒的实现已迁到 Nsoar（sched.nsr / sleepMs，D248）：
 * 定时器链表的插入与三分支挂起都是算法，只有「OS 睡眠」是平台原语。 */
long long nsoar_sleep_ms(long long ms);

/* ---- 无栈状态机后端的分配原语（D239 已迁 Nsoar） ----
 *
 * nsoar_frame_alloc / nsoar_frame_free / nsoar_suspend_take 的**实现**
 * 已迁到 pkg/std/runtime/sched.nsr（linkname 挂同一批 ABI 符号）。
 * 这里只保留声明供 C 侧其余模块调用，以及帧池常量与布局元信息
 * （Nsoar 侧必须拿到**编译期真实偏移**，不能硬编码）。
 */
#define NSOAR_FRAME_SIZE_OFF 16
#define NSOAR_FRAME_POOL_MAX 32

/* 声明见文件前部（frame_pool_flush 在 task_free 之前也需要）。 */

/* 自旋一档（吸收短任务风暴）：先自旋轮询本地队列，周期性尝试窃取；
 * 归零仍未取到则返回 0，由调用方 park。自旋窗口有界（~µs 级），
 * 程序真正空闲时不会长时间烧 CPU。 */

/* worker 线程入口：`WINAPI DWORD`/`void*` 返回类型是平台 ABI，留在这里；
 * 主循环（取任务、自旋、窃取、park）已迁到 Nsoar（sched.nsr / workerMain，
 * D248）。 */
void nsoar_worker_main(void* arg);

#ifdef _WIN32
static DWORD WINAPI nsoar_worker_entry(LPVOID arg) {
    nsoar_worker_main(arg);
    return 0;
}
#else
static void* nsoar_worker_entry(void* arg) {
    nsoar_worker_main(arg);
    return NULL;
}
#endif

void nsoar_runtime_ensure(void) {
    if (g_worker_count > 0) return;
#ifndef _WIN32
    /* 对端已复位时 send 必须返回 EPIPE，而不是让 SIGPIPE 杀掉整个进程。
     * 网络运行时统一忽略 SIGPIPE（Windows 用返回码，无此问题）。 */
    signal(SIGPIPE, SIG_IGN);
    /* macOS 默认 RLIMIT_NOFILE=256：200 条并发连接（客户端 + accept 各一个
     * fd）会 EMFILE。启动时把软限制抬到硬限制（封顶 64K）。 */
    {
        struct rlimit rl;
        if (getrlimit(RLIMIT_NOFILE, &rl) == 0 && rl.rlim_cur < rl.rlim_max) {
            rlim_t want = rl.rlim_max;
            if (want > 65536) want = 65536;
            rl.rlim_cur = want;
            setrlimit(RLIMIT_NOFILE, &rl);
        }
    }
#endif
    /* 计时精度不再在启动时做进程级 timeBeginPeriod：Windows 平台桩的
     * nsoar_plat_sleep 优先用高精度可等待定时器；只有系统不支持该定时器
     * 时才在睡眠路径上退回 timeBeginPeriod(1)。 */
    if (!g_boot_lock_ready) {
        /* 单线程启动期；真实竞态由 g_worker_count 检查兜底 */
        nsoar_mutex_init(&g_boot_lock);
        nsoar_mutex_init(&g_sched_lock);
        nsoar_cond_init(&g_sched_cv);
        nsoar_mutex_init(&g_timer_lock);
        nsoar_cond_init(&g_timer_cv);
        g_timer_ready = 1;
        g_boot_lock_ready = 1;
    }
    nsoar_mutex_lock(&g_boot_lock);
    if (g_worker_count == 0) {
        int base = nsoar_cpu_count();
        const char* env = getenv("NSOAR_WORKERS");
        if (env && *env) {
            int v = atoi(env);
            if (v > 0 && v <= 256) base = v;
        }
        if (base > 256) base = 256;
        /* 预分配扩容上限：阻塞补偿（wait/通道/scope）按需增开线程 */
        int cap = base * 8;
        if (cap < 16) cap = 16;
        const char* maxEnv = getenv("NSOAR_MAX_WORKERS");
        if (maxEnv && *maxEnv) {
            int v = atoi(maxEnv);
            if (v >= base && v <= 256) cap = v;
        }
        if (cap > 256) cap = 256;
        g_workers = (NsoarWorker*)calloc((size_t)cap, sizeof(NsoarWorker));
        if (!g_workers) nsoar_panic("并发运行时初始化失败");
        /* 两阶段启动：先初始化全部 Worker 的锁/队列，再创建线程。
         * 否则先启动的 Worker 在窃取时会锁到尚未初始化的 CRITICAL_SECTION。 */
        for (int i = 0; i < cap; i++) {
            NsoarWorker* w = &g_workers[i];
            w->id = i;
            nsoar_mutex_init(&w->lock);
            nsoar_cond_init(&w->cv);
            w->head = NULL;
            w->tail = NULL;
        }
        g_worker_count = cap;
        g_max_workers = cap;
        g_live_workers = base;
        for (int i = 0; i < base; i++) {
            NsoarWorker* w = &g_workers[i];
#ifdef _WIN32
            w->thread = CreateThread(NULL, 0, nsoar_worker_entry, w, 0, NULL);
#else
            pthread_create(&w->thread, NULL, nsoar_worker_entry, w);
#endif
        }
        /* 进程从 main 正常返回时，先 join 所有 worker 再退出：否则后台 worker
         * 可能仍在运行（自旋/取任务/析构），与 CRT 退出期的堆拆除竞争而崩溃
         * （尤其自由任务风暴后 worker 未及时 park）。atexit 在 main 返回后、
         * 进程拆除前于主线程执行，此时 join 安全。 */
        {
            extern void nsoar_runtime_shutdown(void);
            extern int atexit(void (*)(void));
            static int atexit_registered = 0;
            if (!atexit_registered) {
                atexit(nsoar_runtime_shutdown);
                atexit_registered = 1;
            }
        }
    }
    nsoar_mutex_unlock(&g_boot_lock);
}

/* 阻塞补偿：当前线程即将阻塞时，若所有 worker 都可能被阻塞，
 * 按需增开后备 worker（上限 g_max_workers），避免任务队列无人处理而死锁。 */
void nsoar_worker_block_begin(void) {
    if (!g_worker_count) return;
#if NSOAR_HAS_FIBERS
    /* Fiber 后端下只有非任务的执行上下文（main 协调线程）会真正阻塞 worker，
     * 任务挂起走 Fiber，不需要线程补偿。 */
    if (t_cur_task == NULL) return;
#endif
    nsoar_mutex_lock(&g_sched_lock);
    g_blocked_workers++;
    if (g_blocked_workers >= g_live_workers && g_live_workers < g_max_workers) {
        int idx = g_live_workers;
        NsoarWorker* w = &g_workers[idx];
        g_live_workers = idx + 1;
#ifdef _WIN32
        w->thread = CreateThread(NULL, 0, nsoar_worker_entry, w, 0, NULL);
#else
        pthread_create(&w->thread, NULL, nsoar_worker_entry, w);
#endif
    }
    nsoar_mutex_unlock(&g_sched_lock);
}

void nsoar_worker_block_end(void) {
    if (!g_worker_count) return;
    nsoar_mutex_lock(&g_sched_lock);
    if (g_blocked_workers > 0) g_blocked_workers--;
    nsoar_mutex_unlock(&g_sched_lock);
}


/* ============================================================================
 * 任务对象字段偏移表（供 Nsoar 侧运行时读写任务对象，D239）
 *
 * 为什么导出偏移而不是让 Nsoar 重新声明结构体：
 *   结构体布局由 C 编译器决定（对齐、位域、平台差异），Nsoar 侧硬编码偏移
 *   必然漂移。这里用 offsetof 生成**编译期常量数组**，Nsoar 侧按索引读取，
 *   于是「改结构体 → 偏移自动跟随」，两侧永不脱节。
 *
 * 索引常量同时给出（nsoar_task_off_<field>），Nsoar 用
 * `intrinsic fn __task_off_suspend_flag() : int` 之类直接拿编译期值。
 * ============================================================================ */
/* __attribute__((const)) / __declspec(noalias)：告诉优化器「本函数只读全局
 * 常量、无副作用、同一输入永远同一输出」。这些偏移值全是编译期常量，标记后
 * LLVM 可在调用点做常量传播与 CSE——否则每次字段访问都是一次真实函数调用，
 * 热路径（每个任务几十次）实测让 1M 空任务从 146ms 退化到 276ms。 */

#define NSOAR_TASK_OFF(name) \
    NSOAR_OFF_ATTR long long nsoar_task_off_##name(void) { return (long long)offsetof(NsoarTask, name); }

NSOAR_TASK_OFF(next)
NSOAR_TASK_OFF(scope_next)
NSOAR_TASK_OFF(scope_prev)
NSOAR_TASK_OFF(unique_id)
NSOAR_TASK_OFF(scope)
NSOAR_TASK_OFF(fn)
NSOAR_TASK_OFF(closure)
NSOAR_TASK_OFF(drop_closure_fn)
NSOAR_TASK_OFF(result)
NSOAR_TASK_OFF(result_hi)
NSOAR_TASK_OFF(done)
NSOAR_TASK_OFF(cancel_requested)
NSOAR_TASK_OFF(detached)
NSOAR_TASK_OFF(discard_handle)
NSOAR_TASK_OFF(has_error)
NSOAR_TASK_OFF(result_drop)
NSOAR_TASK_OFF(result_clone)
NSOAR_TASK_OFF(result_arena)
NSOAR_TASK_OFF(aborted)
NSOAR_TASK_OFF(refs)
NSOAR_TASK_OFF(block_obj)
NSOAR_TASK_OFF(block_kind)
NSOAR_TASK_OFF(parked)
NSOAR_TASK_OFF(wake_pending)
NSOAR_TASK_OFF(select_cursor)
NSOAR_TASK_OFF(arena)
NSOAR_TASK_OFF(state)
NSOAR_TASK_OFF(owner)
NSOAR_TASK_OFF(wait_next)
NSOAR_TASK_OFF(fiber_waiters)
NSOAR_TASK_OFF(stateless)
NSOAR_TASK_OFF(started)
NSOAR_TASK_OFF(frame)
NSOAR_TASK_OFF(frame_size)
NSOAR_TASK_OFF(resume)
NSOAR_TASK_OFF(suspend_flag)
NSOAR_TASK_OFF(suspend_op)
NSOAR_TASK_OFF(tls_scope)
NSOAR_TASK_OFF(end_to_cur)
NSOAR_TASK_OFF(end_to_first)
NSOAR_TASK_OFF(io_job)
NSOAR_TASK_OFF(io_arg)
NSOAR_TASK_OFF(select_pending)
NSOAR_TASK_OFF(net_st)
NSOAR_TASK_OFF(net_wtotal)
NSOAR_TASK_OFF(frame_pool)
NSOAR_TASK_OFF(frame_pool_count)
NSOAR_TASK_OFF(fiber)
/* scope 收尾（已迁 Nsoar，D247）需要的字段（其余上文已有） */
NSOAR_TASK_OFF(error_code)
NSOAR_TASK_OFF(error_consumed)
NSOAR_TASK_OFF(error_seq)
NSOAR_TASK_OFF(trace_id)
NSOAR_TASK_OFF(lock)
NSOAR_TASK_OFF(cv)
NSOAR_TASK_OFF(cv_waiters)
NSOAR_TASK_OFF(safepoints)
NSOAR_TASK_OFF(last_yield_ms)
NSOAR_TASK_OFF(jmp)
#undef NSOAR_TASK_OFF

/* 任务对象总大小（Nsoar 侧分配时用） */
NSOAR_OFF_ATTR long long nsoar_task_sizeof(void) { return (long long)sizeof(NsoarTask); }

/* 取消纪元（D284）：任何一次 cancel 都会让它 +1。
 *
 * 循环回边上的 safepoint 快路径用它做「有没有任何任务被取消过」的粗筛：
 * 读一个全局（只读、缓存行可共享），与线程本地缓存的纪元比较；相等就说明
 * 自上次精确检查以来没有任何 cancel 发生，可以直接跳过。
 *
 * 为什么必须单独有这个：精确检查要读**当前任务**的 cancel_requested，那需要
 * 拿到任务指针再按偏移寻址——放进内联快路径代价太大。而 epoch 是「全局单调
 * 递增」，快路径一次 load + 一次比较就够了，且 **epoch 不变 ⟹ 没有任何 cancel
 * ⟹ 当前任务必然没被取消**，判定是精确的（不是保守近似）。
 *
 * 导出成全局变量的原因同偏移常量：codegen 要把它内联进热循环。 */
volatile long long nsoar_cancel_epoch = 0;

/* suspend_flag 的字节偏移（D284）：codegen 内联 suspend_take 快路径时
 * 直接读这个字段判断「有没有挂起请求」，避免每轮一次跨单元调用。 */
const long long nsoar_task_suspend_off = (long long)offsetof(NsoarTask, suspend_flag);
/* 地址访问器：Nsoar 侧（sched.nsr）用它原子读写这个纪元。 */
void* nsoar_cancel_epoch_addr(void) { return (void*)&nsoar_cancel_epoch; }

/* ---- NsoarScope 字段偏移表（供 Nsoar 侧实现 scope 逻辑，D247） ---- */
#define NSOAR_SCOPE_OFF(name) \
    NSOAR_OFF_ATTR long long nsoar_scope_off_##name(void) { return (long long)offsetof(NsoarScope, name); }

NSOAR_SCOPE_OFF(lock)
NSOAR_SCOPE_OFF(head)
NSOAR_SCOPE_OFF(parent)
NSOAR_SCOPE_OFF(trace_id)
NSOAR_SCOPE_OFF(is_try)
NSOAR_SCOPE_OFF(failed)
NSOAR_SCOPE_OFF(first_error)
NSOAR_SCOPE_OFF(first_error_seq)
NSOAR_SCOPE_OFF(snap)
NSOAR_SCOPE_OFF(snap_n)
NSOAR_SCOPE_OFF(snap_cursor)
NSOAR_SCOPE_OFF(snap_active)
NSOAR_SCOPE_OFF(orphaned)
NSOAR_SCOPE_OFF(pending)
NSOAR_SCOPE_OFF(cancelled)
NSOAR_SCOPE_OFF(has_detached)
NSOAR_SCOPE_OFF(sealed)
NSOAR_SCOPE_OFF(dv_cv)
NSOAR_SCOPE_OFF(dv_cv_ready)
#undef NSOAR_SCOPE_OFF

NSOAR_OFF_ATTR long long nsoar_scope_sizeof(void) { return (long long)sizeof(NsoarScope); }

/* 当前任务的裸指针（Nsoar 侧读写任务字段的入口）。
 * 只暴露指针、不暴露任何语义：所有字段访问都在 Nsoar 侧用偏移完成。 */
void* nsoar_cur_task(void) { return (void*)t_cur_task; }
/* 当前 worker 的裸指针（NULL = 非 worker 线程，如 main）。 */
void* nsoar_cur_worker(void) { return (void*)t_worker; }

/* 帧池常量（Nsoar 侧实现 nsoar_frame_alloc/free 需要） */
NSOAR_OFF_ATTR long long nsoar_frame_size_off(void) { return (long long)NSOAR_FRAME_SIZE_OFF; }
NSOAR_OFF_ATTR long long nsoar_frame_pool_max(void) { return (long long)NSOAR_FRAME_POOL_MAX; }

/* ============================================================================
 * Worker / 注入队列字段偏移表（供 Nsoar 侧实现就绪队列，D241）
 *
 * 与任务对象偏移表同理：布局由 C 编译器决定，Nsoar 侧按名字取偏移，
 * 改结构体时自动跟随。
 * ============================================================================ */
#define NSOAR_WORKER_OFF(name) \
    NSOAR_OFF_ATTR long long nsoar_worker_off_##name(void) { return (long long)offsetof(NsoarWorker, name); }

NSOAR_WORKER_OFF(id)
NSOAR_WORKER_OFF(lock)
NSOAR_WORKER_OFF(cv)
NSOAR_WORKER_OFF(head)
NSOAR_WORKER_OFF(tail)
NSOAR_WORKER_OFF(root_arena)
NSOAR_WORKER_OFF(sched_fiber)
NSOAR_WORKER_OFF(current_task)
NSOAR_WORKER_OFF(parked)
NSOAR_WORKER_OFF(pending)
NSOAR_WORKER_OFF(runnext)
#undef NSOAR_WORKER_OFF

NSOAR_OFF_ATTR long long nsoar_worker_sizeof(void) { return (long long)sizeof(NsoarWorker); }



/* 全局队列与 worker 数组的裸指针访问器（Nsoar 侧读写用）。 */
void* nsoar_workers_base(void) { return (void*)g_workers; }
long long nsoar_workers_live(void) { return (long long)g_live_workers; }

/* 注入队列（自由任务聚合队列）的字段偏移与访问器 */
long long nsoar_inject_head_ptr(void) { return (long long)(intptr_t)&g_inject_head; }
long long nsoar_inject_n_ptr(void) { return (long long)(intptr_t)&g_inject_n; }
long long nsoar_inject_wake_level_ptr(void) { return (long long)(intptr_t)&g_inject_wake_level; }
long long nsoar_idle_workers_ptr(void) { return (long long)(intptr_t)&g_idle_workers; }
unsigned int nsoar_rr_next_atomic(void) { return nsoar_rr_next(); }
