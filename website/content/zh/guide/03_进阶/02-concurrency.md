---
title: 并发（ESC）
---

Nsoar 的并发模型是 **显式结构化并发（ESC，Explicit Structured Concurrency）**，由三部分组成：

1. 并发任务必须放在**结构化作用域**（`scope` / `try_scope`）里；作用域退出时所有子任务必然已经结束。
2. 可能挂起的调用在源码中**显式标注**（后缀 `!`），编译器做效果检查并沿调用链传播。
3. 移动类型跨越**任务边界**时必须显式选择所有权策略（`.move()` / `.clone()` / `.share()`）。

## 1. 概念定义

| 术语 | 定义 |
|---|---|
| 结构化作用域 | `scope` / `try_scope` 块；作用域内派生的任务在退出前必然结束 |
| 子任务 | `spawn` 派生的并发执行体，由 `Task<T>` 句柄引用 |
| 挂起 | 当前任务让出执行流、在条件满足后恢复；调用点必须标注 `!` |
| 挂起标记 `!` | 写在可能挂起的调用表达式之后 |
| 通道 | `Chan<T>`：多发送者 / 多接收者的消息队列 |
| `select` | 同时等待多个通道操作（接收 / 发送） |
| `Shared<T>` | 引用计数的只读共享值 |

## 2. `scope` 与 `try_scope`

```nsr
fn work(x i64) : i64
{
    r> x + 1
}

fn main()
{
    scope {
        val t := spawn work(1)
        val v := t.wait()!
    }

    val r := try_scope {
        val t := spawn work(2)
        y> t.wait()!
    }
}
```

| 形态 | 类型 | 语义 |
|---|---|---|
| `scope { ... }` | `void` | 结束时等待全部子任务；子任务错误按当前函数错误类型传播，无错误类型则运行时 panic |
| `try_scope { ... }` | 块值 `T`（由 `y>` 或最后表达式产出） | 额外聚合错误：任一子任务失败 → 取消兄弟任务 → 等待清理 → 错误经 `!E` 传播 |

- 两者**只支持多行布局**：`{` 后必须换行、`}` 独占一行；单行 `scope { }` 是编译错误。
- 函数体本身是隐式的根 `scope`：函数体内任意位置 `spawn` 都合法，函数返回前自动收尾。
- `try_scope` 的兄弟取消不受 `wait()!` 消费顺序影响：即使错误先被 `wait()!` 取走，其余子任务仍会被取消。
- `main` 不能声明 `!E`：`try_scope` 内未处理的子任务错误在运行时 panic（「未处理的任务错误」），不会静默丢弃。

## 3. `spawn` 与 `Task<T>`

```nsr
scope {
    val t := spawn work(1)    // Task<i64>
    val v := t.wait()!        // 挂起等待并取回结果（消耗句柄）
}
```

规则：

- `spawn` 的操作数必须是**调用表达式**，不接受任意表达式或隐式捕获；数据通过实参显式传入。
- `spawn` 返回 `Task<T>`；`T` 可以是标量、`string`、数组、Map、结构体、枚举、`i128`（双字槽搬运）等。
- 错误型函数返回 `Task<{value, error}>`：成功时 `wait()!` 得到 `value`；错误型任务的 `wait()!` 要求当前函数声明对应的 `!E`。
- 多返回值函数可以 `spawn`：多个返回值打包成隐藏结果结构体，`val a, b := t.wait()!` 按字段解包。
- `Task<T>` 是 **move-only 句柄**：不能 `.clone()`，不能复制。
- `wait()!` **消耗句柄**；之后的任何使用（再次 `wait`、`cancel`、跨界传递）都是编译错误。
- `cancel()` **不消耗**句柄，可重复调用（幂等）；「先 `cancel` 再 `wait`」合法。
- 未 `wait` 的句柄在作用域结束时自动等待，结果由运行时回收。

## 4. 挂起标记 `!`

`!` 写在调用表达式之后，表示该调用可能挂起：

```nsr
ch.send(v)!
val x := ch.recv()!
val r := task.wait()!
```

- 调用可能挂起的函数时漏写 `!` 是编译错误。
- 对确定不会挂起的调用写 `!` 也是编译错误（避免标记失真）。
- 「可能挂起」沿调用链传播：`f` 调用了可能挂起的 `g`，则 `f` 也可能挂起，调用 `f` 处同样要写 `!`。
- `select` 本身是隐式挂起点，**不写** `!`；含 `select` 的函数对调用方视为可能挂起。
- `scope` / `try_scope` 块体内的 `!` 调用同样计入所在函数的挂起效果——块体不会因为「作用域结束时必然收尾」而豁免。
- 消歧：签名中的 `!E` 是错误类型（前缀），`!>` 是错误处理操作符，`!=` 是比较运算符；其余位置的后缀 `!` 才是挂起标记。

### 4.1 与错误处理组合：`f()! !>`

一个函数既可能挂起、又返回错误时，调用处要同时写两个标记：挂起标记在前，错误处理在后。

```nsr
fn compute(ch Chan<i64>) : i64 !ValueError
{
    val m := ch.recv()!
    if m.value < 0
    {
        r> ValueError::Negative
    }
    r> m.value * 2
}

val a := compute(ch)! !>
{
    r> -1
}

r> compute(ch)! !>
```

| 写法 | 结果 |
|---|---|
| `f()! !>` | ✅ 可挂起 + 可失败 |
| `f()!` | ❌ 错误未处理 |
| `f()!>` | ❌ 「调用可能挂起，请添加挂起标记 `!`」 |
| 对不会挂起的函数写 `!` | ❌ 「调用不会挂起，不能使用挂起标记 `!`」 |

## 5. 通道 `Chan<T>`

### 5.1 创建与元素类型

```nsr
val ch Chan<string> = chan.new(4)          // 有界通道：容量必须 > 0
val un Chan<i64> = chan.new_unbounded(8)   // 无界（可扩容）
```

- `chan.new(cap)`：有界通道，容量必须 > 0；满时 `send` 挂起等待空位。
- `chan.new_unbounded(cap)`：无界（可扩容）；队列满时自动倍增扩容，发送端不因满而阻塞。
- `chan.new_spsc(cap)`：单发送者 / 单接收者声明；运行时校验，出现第二个发送者或接收者则 panic。

元素类型由三者之一确定：

1. 声明处注解：`val ch Chan<string> = chan.new(4)`；
2. 使用处推断：未注解时以第一次 `send` 的实参类型为准；
3. 跨实参推断：未注解的通道作为实参传给形参 `Chan<T>` 时，按形参确定。

先 `recv`（或 `clone`）且没有注解、也没有跨实参用法时无法推断 → 编译错误。

- 元素类型支持标量、`string`、结构体、Map、数组（`Chan<[]T>` / `Chan<[N]T>`）。
- 元素类型**不能是 128 位整数**（`Chan<i128>` / `Chan<u128>` 编译错误）。

### 5.2 收发

```nsr
val ch Chan<i64> = chan.new(4)
ch.send(42)!
val m := ch.recv()!
if m.ok
{
    fmt.Println(fmt.ToString(m.value))
}
```

- `recv()!` 返回 `Option<T>`：`m.ok` 表示有没有消息，`m.value` 是消息。
- 消息按 FIFO 顺序交付；支持任意多发送者 / 多接收者。
- 关闭后 `recv` 返回 `ok=false`；关闭前已入缓冲的消息按顺序先交付完，耗尽后才返回 `ok=false`。
- 对已关闭通道 `send` 是运行时 panic。
- `ch.clone()` 复制的是**共享句柄**（指向同一通道），不是消息副本；`close()` 对所有 clone 出的句柄生效。
- **自动关闭**：通道维护发送端句柄计数；最后一个发送端句柄释放时自动关闭。`close()` 只是提前关闭的手段，不是必须——忘记 `close()` 不会让消费者挂死。

### 5.3 `Option<T>`

`recv()!` 的返回类型是内建泛型结构体 `Option<T>`：

```nsr
val o Option<i64> = ch.recv()!
if o.ok
{
    fmt.Println(fmt.ToString(o.value))
}
```

- 可显式书写：变量类型标注、函数参数、返回值、零值声明均可用。
- 构造器：`Option.Some(v)` / `Option.None`（`None` 的元素类型来自上下文标注）。
- 不能写结构体字面量 `Option<i64> { ok: true, value: 7 }`（编译错误）；统一从构造器进。
- `Option<T>` 可作类型实参：`Chan<Option<i64>>`、`Task<Option<i64>>`、`[]Option<i64>`、`map[string]Option<i64>`。
- `Option<i128>` / `Option<u128>` 编译期拒绝。
- `Option<T>` 可以放进结构体字段、数组等容器。

### 5.4 通道消息的所有权

```nsr
val msg []string = ["x", "y"]
ch.send(msg)!              // 裸 send：透明深拷贝，msg 仍可用
ch.send(msg.move())!       // 零拷贝移交，msg 之后不能再用
val m := ch.recv()!
if m.ok
{
    fmt.Println(m.value[0])
}
```

- 通道 `send` 的裸实参（移动类型）：自动深拷贝，源仍可用。
- 显式 `.move()`：零拷贝移交，源失效。
- 显式 `.clone()`：显式深拷贝。

## 6. `select`（多路等待）

```nsr
select {
case m := a.recv(): {
    if m.ok { fmt.Println("got message") }
}
case m := b: {              // 省略 .recv()，等价
    fmt.Println("other channel")
}
case c.send(7): {           // send 分支
    fmt.Println("sent")
}
default: {                  // 可选：无就绪通道时立即执行
    fmt.Println("no ready channel")
}
}
```

- 分支体必须用 `{}`；接收分支绑定 `Option<T>`。
- 接收分支可写 `case m := ch.recv()` 或 `case m := ch`，两者等价。
- 任一通道有数据或已关闭（`ok=false`）即就绪；多个就绪时**公平轮询**。
- 有 `default` 时不挂起；无 `default` 时挂起到任一通道就绪。send 分支在通道满时同样挂起。
- `select` 是隐式挂起点，语句本身不写 `!`；`close` 会唤醒等待该通道的 `select`。
- 含 `select` 的函数对调用方视为可能挂起：调用点必须写 `!`。

## 7. 跨边界所有权

### 7.1 修饰符

移动类型跨**任务边界**（`spawn` 实参、通道 `send` 实参、`select` 的 send 分支）时必须显式选择：

| 修饰符 | 语义 | 源变量之后 |
|---|---|---|
| `.move()` | 所有权转移 | 已移走，不能再使用 |
| `.clone()` | 按值深拷贝一份 | 仍可用，副本独立 |
| `.share()` | 只读共享（`Shared<T>`，原子引用计数） | 已移走，不能再使用 |

- 通道 `send` 的裸实参（以及 `select` send 分支的裸值）：移动类型默认透明深拷贝，源仍可用。
- 这个默认**不适用于 `spawn`**：`spawn` 实参必须显式写修饰符。
- 修饰符只能出现在边界实参位置，或显式赋值转移点（`val b := a.move()`）。
- 字面量、函数调用结果等本身是新值，不需要修饰符。
- `Region` / `Borrowed` 的值不能跨越边界；修饰符把归属改成 `Owned` 或 `Shared` 才可跨边界。

### 7.2 `Shared<T>`

- `.share()` 产生 `Shared<T>`：只读共享值，引用计数管理（clone 增加引用，最后一个引用释放时回收）。
- `Shared<T>` 只读：不能赋值，不能作为可变借用。
- 读取方式：`T` 是结构体时直接访问字段（`c.name`）；`T` 是标量时用 `.get()`（`s.get()`；`Shared<string>` 还可用 `.len()`）。
- 发送 `Shared<T>` 不转移所有权，只增加引用计数。

### 7.3 内存序保证

| 操作 | 内存序 |
|---|---|
| 通道 `send` → 对应 `recv` | happens-before（发送前的写入对接收方可见） |
| `Shared<T>` 引用计数增减 | `acq_rel`（归零释放使用 `release`） |
| `sync.Atomic` 默认操作 | `seq_cst`（另有 `acquire` / `release` / `acq_rel` / `relaxed` 变体） |
| `sync.Mutex` 加锁 / 解锁 | `acquire` / `release` |
| `sync.WaitGroup` 的 `Done` → `Wait` 返回 | happens-before |

## 8. 取消与错误传播

- `task.cancel()` 请求取消；取消在挂起点 / safepoint 生效；纯 CPU 循环的回边有 safepoint（约 4ms 时间片）。
- 取消传播到被取消任务嵌套 `scope` 的子任务。
- `try_scope` 内任一子任务失败：取消其余子任务 → 等待清理 → 第一个错误经 `!E` 传播（即使错误先被 `wait()!` 消费，兄弟任务仍会被取消）。
- 普通 `scope` 中未被 `wait()!` 消费的子任务错误：错误型函数自动向上传播；非错误型函数运行时 panic。
- `wait()!` 之后再 `cancel` 是编译错误；`cancel` 可重复调用（幂等）。
- 取消路径会执行 `defer`。
- 作用域退出时所有子任务已结束，其栈帧、区域、结果全部释放。

## 9. 标准库同步原语

`sync` 包提供 `Atomic`、`Mutex`、`WaitGroup`、`Semaphore`、`Parker` 等，见 [标准库 · sync](../../stdlib/sync.html)。

| 层级 | 归属 | 职责 |
|---|---|---|
| 任务生命周期 | 语法（`spawn` / `scope` / `try_scope`） | 结构化取消、等待、错误传播 |
| 挂起效果标注 | 语法（`!`） | 阻塞点静态可见、沿调用链传播 |
| 跨界所有权 | 语法（`.move()` / `.clone()` / `.share()`） | 无悬垂、无隐式共享 |
| 通信通道 | 内建 `Chan<T>` + `select` | 默认 MPMC / SPSC |
| 数据同步 | 标准库 `sync.*` | 原子、锁、信号量 |

## 10. 完整示例

```nsr
package main
impt "fmt"

fn produce(ch Chan<string>)
{
    val mut i := 0
    for i < 3
    {
        ch.send(fmt.ToString(i))!
        i = i + 1
    }
    ch.close()
}

fn consume(ch Chan<string>) : i64
{
    val mut n := 0
    val mut running := true
    for running
    {
        val msg := ch.recv()!
        if !msg.ok
        {
            running = false
        }
        else
        {
            n = n + msg.value.len()
        }
    }
    r> n
}

fn main()
{
    val ch Chan<string> = chan.new(8)
    val mut total := 0
    scope {
        val p := spawn produce(ch.clone())
        val c := spawn consume(ch.clone())
        p.wait()!
        total = c.wait()!
    }
    fmt.Println(fmt.ToString(total))
}
```

## 11. 限制

| 特性 | 状态 |
|---|---|
| `spawn` 任意表达式 / 隐式捕获 | 不支持（只能调用表达式，数据显式传参） |
| `Chan<i128>` / `Chan<u128>` | 编译拒绝 |
| `Option<i128>` / `Option<u128>` | 编译拒绝 |
| `Task<T>` 复制 / `clone` | 不支持（move-only 句柄） |
| 把可能挂起的函数赋给函数值（`fn()` 类型） | 编译拒绝（挂起效果无法穿过函数指针边界） |
| 无界通道 | 支持：`chan.new_unbounded(cap)` |
| 多返回值 `spawn` | 支持 |

另见：[错误处理](../02_语法/13-errors.html)、[内存管理](01-memory.html)、[标准库 · sync](../../stdlib/sync.html)。
