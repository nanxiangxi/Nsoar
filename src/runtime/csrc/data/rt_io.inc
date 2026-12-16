/* ============================================================================
 * 阻塞 I/O 卸载（P2-7）
 *
 * 语义：任务内的阻塞系统调用（stdin 读取 / 文件读写）交给独立的 I/O
 * 线程池执行，调用任务挂起 Fiber（block_kind=5）而不是占住 worker。
 * 非任务上下文（main 协调线程）直接同步执行，行为与旧版一致。
 *
 * 唤醒竞态（关键）：任务设置 state=2 后、真正 SwitchToFiber 之前，I/O
 * 线程可能已完成。此时任务仍在运行（state=1 或 state=2 但未 parked），
 * 若直接 enqueue 会让另一个 worker 同时切入同一 Fiber。协议：
 *   - I/O 完成：parked && state==2 才入队；否则只置 wake_pending；
 *   - task_run 在 SwitchToFiber 返回后（= Fiber 已保存）置 parked=1，
 *     并处理 wake_pending。窗口因此完全关闭。
 *
 * 取消：I/O 进行中的任务不可中断（OS 调用本就不可取消）；cancel 只置
 * 标志，I/O 完成后任务恢复，在卸载点检查标志并 longjmp（与其它挂起点
 * 一致）。这样任务 Fiber 在 I/O 期间不会被复用，栈上的 job/参数始终有效。
 * ============================================================================ */
typedef struct NsoarIoJob {
    struct NsoarIoJob* next;
    void (*fn)(void*);
    void* arg;
    NsoarTask* task; /* 阻塞在本次 I/O 上的任务（作业仅由任务上下文提交） */
} NsoarIoJob;

static NsoarIoJob* g_io_queue = NULL;
static NsoarMutex g_io_lock;
static NsoarCond g_io_cv;
static int g_io_ready = 0;
static volatile int g_io_shutdown = 0;
static volatile int g_io_threads = 0; /* 当前存活 I/O 线程数 */
static volatile int g_io_busy = 0;    /* 正在执行阻塞作业的线程数 */
static volatile int g_io_qlen = 0;    /* 队列中尚未被取走的作业数 */
static int g_io_max = 512;            /* 按需扩容上限 */

void nsoar_io_worker_loop(void); /* 定义在 sched.nsr（D248） */

/* I/O 线程入口：`WINAPI DWORD` 返回类型是平台 ABI，必须留在 C；
 * 取作业、执行、完成唤醒的循环体在 Nsoar（sched.nsr / ioWorkerLoop）。 */
static NSOAR_THREAD_RET NSOAR_THREAD_CALL nsoar_io_entry(void* arg) {
    (void)arg;
    nsoar_io_worker_loop();
    return 0;
}

/* 起一个 I/O 线程（小栈：作业只做一次阻塞系统调用）。 */
static int nsoar_io_spawn_one(void) {
#ifdef _WIN32
    HANDLE th = CreateThread(NULL, 512 * 1024, nsoar_io_entry, NULL, STACK_SIZE_PARAM_IS_A_RESERVATION, NULL);
    if (th) { CloseHandle(th); return 1; }
#else
    pthread_t th;
    pthread_attr_t at;
    pthread_attr_init(&at);
    pthread_attr_setstacksize(&at, 512 * 1024);
    if (pthread_create(&th, &at, nsoar_io_entry, NULL) == 0) {
        pthread_detach(th);
        pthread_attr_destroy(&at);
        return 1;
    }
    pthread_attr_destroy(&at);
#endif
    return 0;
}

/* 作业都在执行时按需扩容：POSIX 的阻塞 socket 读会占住线程，
 * 固定小池在 200 并发下会被读作业耗尽（accept 排队 → 自锁）。 */
void nsoar_io_pool_maybe_grow(void) {
    int b, q;
    if (!g_io_ready) return;
    b = __atomic_load_n(&g_io_busy, __ATOMIC_SEQ_CST);
    q = __atomic_load_n(&g_io_qlen, __ATOMIC_SEQ_CST);
    /* 目标：即使所有在执行的作业都阻塞，队列里的作业也能各自拿到线程。
     * POSIX 的阻塞读会一直占住线程；只按 busy 判断会漏掉「全阻塞 +
     * 队列里还有 accept/write」的情况。 */
    while (__atomic_load_n(&g_io_threads, __ATOMIC_SEQ_CST) < b + q) {
        int grew = 0;
        nsoar_mutex_lock(&g_boot_lock);
        if (g_io_threads < g_io_max && nsoar_io_spawn_one()) {
            g_io_threads++;
            grew = 1;
        }
        nsoar_mutex_unlock(&g_boot_lock);
        if (!grew) break;
    }
}

void nsoar_io_busy_inc(void) { __atomic_add_fetch(&g_io_busy, 1, __ATOMIC_SEQ_CST); }
void nsoar_io_busy_dec(void) { __atomic_sub_fetch(&g_io_busy, 1, __ATOMIC_SEQ_CST); }
void nsoar_io_qlen_inc(void) { __atomic_add_fetch(&g_io_qlen, 1, __ATOMIC_SEQ_CST); }
void nsoar_io_qlen_dec(void) { __atomic_sub_fetch(&g_io_qlen, 1, __ATOMIC_SEQ_CST); }
long long nsoar_io_pool_threads(void) { return g_io_threads; }
long long nsoar_io_pool_busy(void) { return g_io_busy; }
long long nsoar_io_pool_qlen(void) { return g_io_qlen; }


/* ---- I/O 队列的布局与状态（供 Nsoar 侧实现卸载协议，D248） ---- */
#define NSOAR_IOJOB_OFF(name)     long long nsoar_iojob_off_##name(void) { return (long long)offsetof(NsoarIoJob, name); }
NSOAR_IOJOB_OFF(next)
NSOAR_IOJOB_OFF(fn)
NSOAR_IOJOB_OFF(arg)
NSOAR_IOJOB_OFF(task)
#undef NSOAR_IOJOB_OFF
long long nsoar_iojob_sizeof(void) { return (long long)sizeof(NsoarIoJob); }

long long nsoar_io_queue_ptr(void) { return (long long)(intptr_t)&g_io_queue; }
long long nsoar_io_lock_ptr(void) { return (long long)(intptr_t)&g_io_lock; }
long long nsoar_io_cv_ptr(void) { return (long long)(intptr_t)&g_io_cv; }
long long nsoar_io_ready_ptr(void) { return (long long)(intptr_t)&g_io_ready; }
long long nsoar_io_shutdown_ptr(void) { return (long long)(intptr_t)&g_io_shutdown; }

/* I/O 线程池的启动：只做「起 N 个线程」，队列与协议归 Nsoar
 * （sched.nsr / ioPoolEnsure / ioPushJob / ioPopJob / ioBeginAsync …，D248）。
 * 线程入口的返回类型（WINAPI DWORD / void*）是平台 ABI，必须留在这里。 */
/* Nsoar 侧实现（sched.nsr）：池初始化 / 作业投递 / begin / suspend … */
void nsoar_io_pool_ensure(void);
void nsoar_io_push_job(NsoarIoJob* j);
void nsoar_io_begin_async(NsoarTask* self, void* block_obj);
void nsoar_io_cancel_begin(NsoarTask* self);
void nsoar_io_suspend(NsoarTask* self);
void nsoar_io_complete_wake(NsoarTask* t);
long long nsoar_io_offload_st(NsoarTask* self, NsoarIoJob* job, void* arg);

void nsoar_io_pool_start(void) {
    if (g_io_ready) return;
    nsoar_runtime_ensure();
    nsoar_mutex_lock(&g_boot_lock);
    if (!g_io_ready) {
        nsoar_mutex_init(&g_io_lock);
        nsoar_cond_init(&g_io_cv);
        int n = 4;
        const char* env = getenv("NSOAR_IO_THREADS");
        if (env && *env) {
            long long v = atoll(env);
            if (v >= 1 && v <= 1024) n = (int)v;
        }
        const char* envMax = getenv("NSOAR_IO_MAX_THREADS");
        if (envMax && *envMax) {
            long long v = atoll(envMax);
            if (v >= n && v <= 4096) g_io_max = (int)v;
        }
        for (int i = 0; i < n; i++) {
            if (nsoar_io_spawn_one()) g_io_threads++;
        }
        g_io_ready = 1;
    }
    nsoar_mutex_unlock(&g_boot_lock);
}

/* I/O 卸载的协议（begin/投递/suspend/完成唤醒 + 无栈堆作业）已迁到 Nsoar
 * （sched.nsr，D248）。这里只保留一个供阻塞 I/O 包装函数使用的一步式入口。 */
void nsoar_io_offload(void (*fn)(void*), void* arg);

/* 派生任务的实现已迁到 Nsoar（sched.nsr / taskSpawnEx / taskSpawnSt，D247）。 */
long long nsoar_task_spawn_ex(void* closure, long long dropClosureFn, long long hasError,
                              long long resultDropFn, long long resultCloneFn,
                              long long resultArena, long long discardHandle);
long long nsoar_task_spawn_st(void* closure, long long dropClosureFn, long long hasError,
                              long long resultDropFn, long long resultCloneFn,
                              long long resumeFn, long long frameSize,
                              long long resultArena, long long detached,
                              long long discardHandle);
long long nsoar_task_spawn(void* closure);

/* 派生任务（无栈状态机后端）：
 *   resumeFn  = 任务入口函数地址。frameSize > 0 时它是
 *               i32 entry__resume(i8* frame, i32 status)，运行时分配帧并把
 *               闭包对象写入参数槽 0（偏移 24）；
 *   frameSize == 0 时入口不挂起，直接以普通 ABI 调用 resumeFn(closure)。
 * 其余语义与 nsoar_task_spawn_ex 相同（闭包释放、错误标记、result desc）。 */

/* 兼容旧 ABI（C 运行时测试）：不释放闭包 */

/* 等待/取消任务的实现已迁到 Nsoar（sched.nsr / taskWaitRaw / taskWait /
 * taskWaitEx / taskWaitOrPanic / taskCancel，D247）。 */
long long nsoar_task_wait(long long handle);
long long nsoar_task_wait_ex(long long handle, short* out_err);
long long nsoar_task_wait_or_panic(long long handle);
void nsoar_task_cancel(long long handle);


/* 等待「带错误类型」的任务：结果是指向元组 {value@0, error@8} 的指针。
 * 返回 value，并把错误标签写入 out_err（i16）。 */

/* 等待「带错误类型」的任务，但当前函数不声明错误类型：出错即 panic。 */

/* 取消任务：设置取消标志，并唤醒（摘链后重新入队）当前阻塞在通道 /
 * 等待 / sleep 上的任务，使其在挂起点检查标志并 longjmp 丢弃任务体。
 * 尚未开始的任务在 worker 取出时直接跳过任务体。 */

/* 关闭 worker 池（测试/进程退出用；结构化收尾在 C3 完善） */
void nsoar_runtime_shutdown(void) {
    if (g_worker_count == 0) return;
    nsoar_mutex_lock(&g_sched_lock);
    g_shutdown = 1;
    nsoar_mutex_unlock(&g_sched_lock);
    /* 每个 worker 睡在自己的 w->cv 上，逐个广播唤醒 */
    for (int i = 0; i < g_live_workers; i++) {
        nsoar_cond_broadcast(&g_workers[i].cv);
    }
    if (g_timer_started) {
        nsoar_cond_broadcast(&g_timer_cv);
    }
#ifdef _WIN32
    if (g_timer_started) {
        WaitForSingleObject(g_timer_thread, INFINITE);
        CloseHandle(g_timer_thread);
        g_timer_started = 0;
    }
#else
    if (g_timer_started) {
        pthread_join(g_timer_thread, NULL);
        g_timer_started = 0;
    }
#endif
#ifdef _WIN32
    for (int i = 0; i < g_live_workers; i++) {
        if (g_workers[i].thread) {
            WaitForSingleObject(g_workers[i].thread, INFINITE);
            CloseHandle(g_workers[i].thread);
        }
    }
#else
    for (int i = 0; i < g_live_workers; i++) {
        pthread_join(g_workers[i].thread, NULL);
    }
#endif
    free(g_workers);
    g_workers = NULL;
    g_worker_count = 0;
    g_live_workers = 0;
    g_max_workers = 0;
    g_blocked_workers = 0;
    g_shutdown = 0;
}
