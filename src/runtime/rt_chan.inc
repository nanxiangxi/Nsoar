/* ============================================================================
 * 通道控制块与环形槽的**布局定义**（D247–D249）
 *
 * 本文件现在只剩「C 是唯一能精确控制内存布局的语言」这一件事：
 *   · NsoarChanCell / NsoarChan 的字段顺序、对齐、缓存行分组；
 *   · 字段偏移表（Nsoar 侧按 offsetof 常量访问，改结构体时两侧永不漂移）。
 *
 * 其余全部已迁 Nsoar（src/runtime/nsr/sched.nsr）：
 *   环形核心（publish/consume/grow/SPSC 身份认领）、send/recv/try_recv、
 *   select 全套、等待链唤醒、通道构造 / clone / drop / close、取消挂起任务、
 *   引用计数、元素释放。
 *
 * 布局为什么必须留 C：缓存行分组（64 字节对齐、生产者行 / 消费者行 / 共享
 * 冷行分离）依赖 C 编译器的对齐规则；Nsoar 侧硬编码偏移会在第一次改结构体
 * 时静默错位，表现为随机堆损坏。
 * ============================================================================ */

/* --- 有界 MPMC 环形（Vyukov 结构）---
 * 每个槽携带序号：seq == 2*pos 表示该位置可写、seq == 2*pos+1 表示已写入可读；
 * 消费者取走后把 seq 置为 2*(pos + cap)（释放给生产者）。
 *
 * **序号域为何乘 2（2026-10-23 修复）**：原始方案 可写=pos、可读=pos+1、
 * 释放=pos+cap，在 cap==1 时「释放值 pos+1」与「可读值 pos+1」重合——生产者
 * 看到该值即认为下一个位置可写，在消费者取走前覆盖同一槽；消费者的判定值随之
 * 跳到 pos+2（dif>0）而 deq 不再前进 → **无限自旋**（实测 `chan.new(1)` 与
 * `chan.new(0)`（归一为 1）在 32 worker 下必挂）。序号域加倍后三类标记两两
 * 不同，cap==1 与 cap>=2 走同一协议。
 * 位置（enq_pos/deq_pos）单调递增，槽下标 = pos % cap。
 * 快路径（无等待者、无 select）完全无锁；仅当满/空需要挂起、关闭、
 * 有 select 等待者时落入通道锁保护的慢路径（挂起/唤醒/取消/关闭协议）。
 * 容量语义与旧实现一致：环形恰好 cap 个槽。 */
typedef struct NsoarChanCell {
    volatile long long seq;
    long long value;
} NsoarChanCell;

/* 控制块按缓存行分组（2026-10-23 修复假共享）：
 *   · 生产者私有行：enq_pos —— 只有生产者写
 *   · 消费者私有行：deq_pos —— 只有消费者写
 *   · 共享/冷行：锁、等待链、等待者计数、容量与槽指针（仅慢路径写）
 * 位置**必须分行**：环形的发布/释放本是「本核纯写自己的位置」，若两位置同线，
 * 每次发布都要把控制行抢到本核——每消息一次跨核行传递。实测（8M 消息折算每
 * 百万）：同线 103.5ms → 分行 92ms（容量 1024）；78ms → 70ms（容量 2M）。
 * 结构体以 64 字节对齐分配（nsoar_mem_alloc_aligned，见 sched.nsr），三组各自
 * 恰好一行。 */
typedef struct NsoarChan {
    /* --- 生产者私有行（64B）--- */
    volatile long long enq_pos;
    volatile long long prod_task; /* SPSC 生产者身份（0 = 未认领） */
    char pad_prod[64 - 2 * (int)sizeof(long long)];

    /* --- 消费者私有行（64B）--- */
    volatile long long deq_pos;
    volatile long long cons_task; /* SPSC 消费者身份（0 = 未认领） */
    char pad_cons[64 - 2 * (int)sizeof(long long)];

    /* --- 共享/冷行及其后（慢路径才写；快路径只读 recv/send_waiting）--- */
    unsigned long long magic;
    long long refcount;
    long long cap;
    NsoarChanCell* cells;
    long long elem_drop;        /* 编译期生成的槽级析构函数指针（0 = 惰性，S2-E3） */
    NsoarMutex lock;
    NsoarCond cv;
    /* 挂起计数：>0 时生产者/消费者改走慢路径（挂起者需要直接交接 + 唤醒）。
     * 生产者在发布后以屏障 + 复查、挂起者在检查前后做 RMW，保证不丢唤醒。 */
    /* 用 long long 而不是 int：Nsoar 的 mem.atomic* 只有 8 字节宽度。
     * 若这里是 4 字节而 Nsoar 侧用 8 字节 CAS 去改，两边会各改一半字节
     * 而互相覆盖——正是 D247 记录过的隐患。统一成 8 字节后，
     * 两侧原子操作才真正同宽。 */
    volatile long long recv_waiting;
    volatile long long send_waiting;
    /* sender_refs：发送端句柄计数（08_并发生命周期模型 §5.2.1）。
     * 归零即自动关闭，等价显式 close()——「忘记 close」不再导致消费者
     * 永久挂起。与 refcount（总句柄数，决定控制块何时释放）是两件事：
     * 接收端句柄可以继续存在，通道仍可排空缓冲。 */
    volatile long long sender_refs;
    int closed;
    volatile int spsc;       /* 1 = chan.new_spsc：单发送者/单接收者契约（违规即 panic） */
    volatile int unbounded;  /* 1 = chan.new_unbounded：满则扩容、发送端永不阻塞；
                              *     此时强制走慢路径（加锁）以便扩容期内存安全 */
    NsoarTask* send_waiters; /* Fiber 挂起的发送者（FIFO：头出队、尾入队） */
    NsoarTask* send_waiters_tail;
    NsoarTask* recv_waiters; /* Fiber 挂起的接收者（FIFO：头出队、尾入队） */
    NsoarTask* recv_waiters_tail;
    struct NsoarSelectReg* select_waiters; /* 等待本通道的 select 注册链 */
    int cv_waiters;          /* 阻塞在 condvar 上的非任务线程数（决定是否广播） */
} NsoarChan;

/* ---- NsoarChan 字段偏移表（供 Nsoar 侧实现通道环，D247） ---- */
#define NSOAR_CHAN_OFF(name) \
    NSOAR_OFF_ATTR long long nsoar_chan_off_##name(void) { return (long long)offsetof(NsoarChan, name); }

NSOAR_CHAN_OFF(enq_pos)
NSOAR_CHAN_OFF(prod_task)
NSOAR_CHAN_OFF(deq_pos)
NSOAR_CHAN_OFF(cons_task)
NSOAR_CHAN_OFF(magic)
NSOAR_CHAN_OFF(refcount)
NSOAR_CHAN_OFF(cap)
NSOAR_CHAN_OFF(cells)
NSOAR_CHAN_OFF(elem_drop)
NSOAR_CHAN_OFF(lock)
NSOAR_CHAN_OFF(cv)
NSOAR_CHAN_OFF(recv_waiting)
NSOAR_CHAN_OFF(send_waiting)
NSOAR_CHAN_OFF(sender_refs)
NSOAR_CHAN_OFF(closed)
NSOAR_CHAN_OFF(spsc)
NSOAR_CHAN_OFF(unbounded)
NSOAR_CHAN_OFF(send_waiters)
NSOAR_CHAN_OFF(send_waiters_tail)
NSOAR_CHAN_OFF(recv_waiters)
NSOAR_CHAN_OFF(recv_waiters_tail)
NSOAR_CHAN_OFF(select_waiters)
NSOAR_CHAN_OFF(cv_waiters)
#undef NSOAR_CHAN_OFF

NSOAR_OFF_ATTR long long nsoar_chan_sizeof(void) { return (long long)sizeof(NsoarChan); }

/* NsoarChanCell 只有两个字段，但它是热路径（环形槽），单独导出。 */
NSOAR_OFF_ATTR long long nsoar_chan_cell_seq_off(void) { return (long long)offsetof(NsoarChanCell, seq); }
NSOAR_OFF_ATTR long long nsoar_chan_cell_value_off(void) { return (long long)offsetof(NsoarChanCell, value); }
NSOAR_OFF_ATTR long long nsoar_chan_cell_sizeof(void) { return (long long)sizeof(NsoarChanCell); }

/* ---- NsoarSelect 字段偏移表（供 Nsoar 侧实现 select 生命周期，D247） ---- */
#define NSOAR_SEL_OFF(name)     NSOAR_OFF_ATTR long long nsoar_sel_off_##name(void) { return (long long)offsetof(NsoarSelect, name); }

NSOAR_SEL_OFF(chans)
NSOAR_SEL_OFF(kinds)
NSOAR_SEL_OFF(n)
NSOAR_SEL_OFF(cap)
NSOAR_SEL_OFF(result)
NSOAR_SEL_OFF(task)
#undef NSOAR_SEL_OFF

NSOAR_OFF_ATTR long long nsoar_sel_sizeof(void) { return (long long)sizeof(NsoarSelect); }

/* ---- NsoarSelectReg（select 在通道上的注册节点） ---- */
NSOAR_OFF_ATTR long long nsoar_selreg_off_next(void) { return (long long)offsetof(NsoarSelectReg, next); }
NSOAR_OFF_ATTR long long nsoar_selreg_off_sel(void) { return (long long)offsetof(NsoarSelectReg, sel); }
NSOAR_OFF_ATTR long long nsoar_selreg_sizeof(void) { return (long long)sizeof(NsoarSelectReg); }
