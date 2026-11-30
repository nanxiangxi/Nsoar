/* ============================================================================
 * 用户态同步原语底座（sync 标准库，2026-10-23）
 *
 * 设计边界：语法只保留「任务生命周期」——spawn/scope/try_scope 与 `!` 挂起标记
 * （不可扩展的宪法：协程不泄漏 + 结构化取消）；耦合硬件/调度的原语下沉到标准库，
 * 由这些底座实现，用户可据此自造并发模型（信号量/互斥/条件变量/自定义通道）。
 *
 * NsoarParker = 计数信号量 + FIFO 等待链：
 *   Post（wake）：有等待者 → 许可直接交给队首（唤醒它，不累计）；无 → permit++
 *   Wait       ：有许可 → permit--；无 → 登记等待链并挂起当前任务
 * 「先 Post 后 Wait」「先 Wait 后 Post」都不丢唤醒（permit 承担） 。
 * 句柄 i64 可跨任务共享（传值），按引用计数回收；取消时从等待链摘除后恢复。
 * ============================================================================ */

#define NSOAR_PARK_MAGIC 0x4E535041524B5252ULL /* "NSPARKRR" */

typedef struct NsoarParker {
    unsigned long long magic;
    long long refcount;
    NsoarMutex lock;
    NsoarCond cv;                    /* 非任务上下文（主线程）阻塞兜底 */
    long long permit;
    NsoarTask* waiters_head;         /* FIFO（公平：先等先醒） */
    NsoarTask* waiters_tail;
    int cv_waiters;
} NsoarParker;

/* ---- NsoarParker 字段偏移表（供 Nsoar 侧实现同步原语的生命周期，D247） ---- */
#define NSOAR_PARK_OFF(name)     NSOAR_OFF_ATTR long long nsoar_park_off_##name(void) { return (long long)offsetof(NsoarParker, name); }

NSOAR_PARK_OFF(magic)
NSOAR_PARK_OFF(refcount)
NSOAR_PARK_OFF(lock)
NSOAR_PARK_OFF(cv)
NSOAR_PARK_OFF(permit)
NSOAR_PARK_OFF(waiters_head)
NSOAR_PARK_OFF(waiters_tail)
NSOAR_PARK_OFF(cv_waiters)
#undef NSOAR_PARK_OFF

NSOAR_OFF_ATTR long long nsoar_park_sizeof(void) { return (long long)sizeof(NsoarParker); }
NSOAR_OFF_ATTR long long nsoar_park_magic_val(void) { return (long long)NSOAR_PARK_MAGIC; }

/* 同步原语（NsoarParker）的生命周期与活跃计数已迁到 Nsoar（sched.nsr /
 * parkNew / parkClone / parkDrop / parkLive，D247）。wait/wake 仍在下面。 */
long long nsoar_park_new(void);
long long nsoar_park_clone(long long handle);
void nsoar_park_drop(long long handle);
long long nsoar_park_live(void);
long long nsoar_cell_live(void);

/* 把句柄还原成 Parker 指针（wait/wake 在本文件里用）。 */
NsoarParker* nsoar_park_of(long long handle) {
    NsoarParker* p = (NsoarParker*)(intptr_t)handle;
    if (!p) nsoar_panic("同步原语：空句柄");
    if (p->magic != NSOAR_PARK_MAGIC) nsoar_panic("同步原语：无效句柄");
    return p;
}

/* wait / wake / wake_all 的实现已迁到 Nsoar（sched.nsr，D247）——
 * 三分支（无栈/有栈/非任务）与通道同构，且共享 taskWake 的 parked 协议。 */
void nsoar_park_wait(long long handle);
void nsoar_park_wake(long long handle);
void nsoar_park_wake_all(long long handle);

/* Post：先累计许可，再唤醒队首等待者（若在等）。
 * 不能做成「把许可直接交给队首」：被唤醒者返回后会重新检查许可（这也是
 * 取消/误唤醒安全的必要条件），直接交接会让这次许可凭空消失 → 永久挂死。
 * 先 permit++ 再唤醒，被唤醒者消费该许可，语义与计数信号量一致。 */

/* 广播：唤醒所有等待者（条件变量语义，不累计许可）。
 * 被唤醒者返回后由库侧重新检查条件；此后新等待者仍要等新的 Post。 */

/* 取消时从 FIFO 等待链摘除的实现已迁 Nsoar（sched.nsr / parkCancelDetach，
 * D249）：摘链与 wake 用同一套 wait_next 语义，必须与 parker 的算法同侧。 */

/* ============================================================================
 * 原子槽 Cell（运行时自举 D234）
 *
 * **实现已全部迁移到 Nsoar**（`pkg/std/runtime/sync.nsr`，linkname 挂到
 * nsoar_cell_new / _clone / _load / _store / _cas / _fetch_add / _drop）。
 *
 * 布局（与 Nsoar 版逐字节一致）：[magic:8][refcount:8][value:8]
 * 值为 seq_cst 原子读写，由 mem.atomic* 发硬件原子指令。
 * ============================================================================ */

long long nsoar_cell_new(long long init);
long long nsoar_cell_clone(long long handle);
long long nsoar_cell_load(long long handle);
void nsoar_cell_store(long long handle, long long v);
long long nsoar_cell_cas(long long handle, long long expect, long long want);
long long nsoar_cell_fetch_add(long long handle, long long v);
void nsoar_cell_drop(long long handle);

