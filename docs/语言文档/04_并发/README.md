# 并发（ESC）

## 1. 定位

Nsoar 的并发模型是 **ESC（Explicit Structured Concurrency，显式结构化并发）**：

- 并发任务必须放在**结构化作用域**（`scope` / `try_scope`）里，作用域退出时
  所有子任务必然已经结束；
- 所有可能挂起的调用都在源码中**显式标记**（后缀 `!`），编译器做效果检查；
- 数据跨**任务边界**（`spawn`）时，移动类型必须**显式选择**所有权策略
  （`.move()` / `.clone()` / `.share()`）；
- 通道 `send` 的裸移动类型实参按 MAL §9.4 **透明深拷贝**（源仍可用）；
  显式 `.move()` 可走零拷贝移交（源失效），`.clone()` / `.share()` 语义不变。

并发能力由标准库提供（`chan.new`、`sync` 包等），语言只提供上述结构。
`sync` 包（`Atomic` / `Mutex` / `WaitGroup` / `Semaphore` 等）的 API 见
[06_标准库 · sync](../06_标准库/README.md)。

## 2. `scope` 与 `try_scope`

两者都是**块表达式**，且**只支持多行布局**：`{` 后必须换行，`}` 必须独占一行。

```nsr
scope {
    val t := spawn work(1)
    t.wait()!
}

val r := try_scope {
    val t := spawn work(2)
    y> t.wait()!
}
```

| 形态 | 类型 | 语义 |
|---|---|---|
| `scope { ... }` | `void` | 作用域结束时等待全部子任务；子任务错误按当前函数错误类型传播，无错误类型则运行时 panic |
| `try_scope { ... }` | 块值 `T`（经 `y>` 或最后表达式产出） | 额外聚合错误：任一子任务失败 → 取消兄弟任务 → 等待清理 → 错误经 `!E` 传播 |

- `try_scope` 的兄弟取消不受 `wait()!` 消费时序影响：即使错误先被 `wait()!`
  取走，其余子任务仍会被取消（`esc/38`）。
- `main` 不能声明 `!E`：`try_scope` 内未处理的子任务错误在运行时 panic
  「未处理的任务错误」，不会静默丢弃（`esc/70`）。

`scope { }`（单行空块）也是编译错误；`try_scope` 同样只支持多行布局
（`esc/68`）。

函数体本身是**隐式根 `scope`**：在函数体任意位置 `spawn` 都合法，函数返回前
根作用域自动收尾。

## 3. `spawn` 与 `Task<T>`

```nsr
val t := spawn work(1)    // Task<i64>
val v := t.wait()!        // 挂起等待并取回结果（消耗句柄）
```

规则：

- `spawn` 的操作数**必须是调用表达式**，不允许任意表达式或隐式闭包捕获；
  数据通过实参显式传递。
- `spawn` 返回 `Task<T>`；`T` 可为 `i64`、`void`、`string`、数组、Map、结构体，
  以及浮点（`f32`/`f64`）、`bool`、窄整数（`i8`/`i16`/`i32`、
  `u8`/`u16`/`u32`/`u64`）。标量结果由任务入口闭包按位模式
  （浮点）或符号/零扩展（窄整数）打包进 i64 结果槽，`wait()` 对称还原，
  不经过数值转换（`esc/41`–`esc/43`）。
- 错误型函数返回 `Task<{value, error}>`，成功时 `wait()!` 得到 `value`
  （如 `string`，见 `esc/69`；标量值见 `esc/80`）。
- 128 位整数（`i128`/`u128`）由**双字槽**（16 字节）搬运（D378）：任务入口
  闭包把低 64 位作为返回值（写进 `result`）、高 64 位写入 `result_hi`，
  `wait()` 用 `nsoar_task_wait_wide` 取回两半并拼回 `i128`。不装箱、不额外
  分配（`esc/79`）。
- `Task<T>` 是 **move-only** 句柄：不能 `.clone()`，不能复制。
- `wait()!` **消耗句柄**；之后的任何使用（再次 `wait`、`cancel`、跨界传递）
  都是编译错误「任务句柄已被 wait() 消费」（`esc/44`）。
- 错误型任务的 `wait()!` 把错误交给当前函数：函数签名必须声明对应 `!E`，
  否则编译错误「等待错误型任务需要当前函数声明错误类型」（`esc/37`）。
  需要在当前函数内聚合时用 `try_scope`（`esc/26`、`esc/69`）。
- `cancel()` **不消耗**句柄，可以“先取消、再 `wait`”，重复 `cancel` 幂等
  （`esc/45`）。
- 未 `wait` 的句柄在作用域结束时自动等待，结果由运行时释放。

## 4. 挂起标记 `!`

`!` 写在**调用表达式之后**，表示“此处可能挂起”：

```nsr
ch.send(v)!
val x := ch.recv()!
val r := task.wait()!
some_io_call()!
```

- 编译器计算 `maySuspend`：调用可能挂起的函数时漏写 `!` 是编译错误。
- 对确定不会挂起的调用写 `!` 也是编译错误（避免标记失真）。
- `maySuspend` 沿调用链传播：函数 `f` 内调用了可能挂起的 `g`，则 `f` 也是
  可能挂起的，调用 `f` 的地方同样要写 `!`。
- 含 `select` 的函数对调用方视为可能挂起（`select` 本身不写 `!`）。
- **`scope` / `try_scope` 的块体内**的 `!` 调用**同样**计入（D302）：块体是普通
  的语句序列，`scope { t.wait()! }` 会让所在函数变成可能挂起。块体**不会**
  因为「作用域结束时必然收尾」而豁免挂起效果——挂起就发生在块体执行期间。
  只有 `select` 带 `default` 分支这一种情形例外（见上）。

消歧：

- 签名中的 `!E` 是错误类型（前缀），不是挂起标记；
- `!>` 是错误处理操作符；
- `!=` 是比较运算符；
- 其余位置的后缀 `!` 才是挂起标记。

### 4.1 与错误处理组合：`f()! !>`（D295）

一个函数**既可能挂起、又返回错误**时，调用处要**同时**写两个标记，挂起标记
在前、错误处理在后：

```nsr
fn compute(ch Chan<i64>) : i64 !ValueError
{
    val m := ch.recv()!          // 挂起
    if m.value < 0
    {
        r> ValueError::Negative  // 失败
    }
    r> m.value * 2
}

// 本地处理形态
val a := compute(ch)! !>
{
    r> -1
}

// 传播形态（当前函数签名必须声明 !ValueError）
r> compute(ch)! !>
```

为什么两个都要写，而不是二选一：

- `!` 表示「我知道这里会让出执行流」，少了它，一个慢调用会静默拖住整个 worker；
- `!>` 表示「我知道这里可能失败，并且决定了错误去哪」。

两者回答的是不同问题，合并任一都会让标记失真。所以两个标记各自保持原有的
强制检查，不会因为写了另一个就被豁免：

| 写法 | 结果 |
|---|---|
| `f()! !>` | ✅ 可挂起 + 可失败 |
| `f()!` | ❌ 错误未处理 |
| `f()!>` | ❌ 「调用可能挂起，请添加挂起标记 `!`」 |
| 对不会挂起的函数写 `!` | ❌ 「调用不会挂起，不能使用挂起标记 `!`」 |

用例：`esc/103`（本地处理）、`esc/104`（逐层传播）。

## 5. 通道 `Chan<T>`

```nsr
val ch Chan<string> = chan.new(4)   // 有界通道，容量必须 > 0
ch.send("x")!
val m := ch.recv()!
if m.ok {
    fmt.Println(m.value)
}
ch.close()
```

- **有界**通道 `chan.new(cap)`：容量必须 > 0，满时 `send` 挂起等待空位；`chan.new(0)`
  编译错误「通道容量必须大于 0（有界通道）」。
- **无界（可扩容）通道** `chan.new_unbounded(cap)`：`cap` 为初容量（> 0），队列满时
  自动倍增扩容，**发送端永不因满而阻塞**；接收端语义与有界一致（空时挂起等待，`close`
  后先排空再返回 `ok=false`）。适合「扇入无后压」场景（多生产者、消费者不希望反压
  生产者）；`select` 的 send/recv 分支均可用。实现上为扩容期内存安全，无界通道内部
  走加锁路径（仍是无拷贝的环形，只是每次收发持锁），故极高并发下吞吐略低于有界
  通道的免锁快路径——可在「不阻塞」与「极限吞吐」之间按需选择（`esc/85`）。
- 消息按 **FIFO** 顺序交付（`esc/46`）；支持任意多发送者/接收者
  （`esc/52`）。
- `recv()!` 返回 `Option<T>`：`{ ok bool, value T }`。通道关闭后 `recv` 返回
  `ok=false`，不会挂死；关闭前已入缓冲的消息仍会按顺序交付，耗尽后才返回
  `ok=false`（`esc/47`）。
- `Option<T>` 是**内建泛型结构体，可以显式书写**（D298）：变量类型标注、
  函数参数、返回值、零值声明都可用——
  `val o Option<i64> = ch.recv()!`、`fn f(o Option<i64>)`、
  `fn g(ch Chan<i64>) : Option<i64>`、`val e Option<i64>`（`ok=false`）。
  用例 `esc/105`。
  - **构造器 `Option.Some(v)` / `Option.None`（D303）**：`Option` 是内建
    命名空间（与 `chan.new(...)` → `Chan<T>` 同一套写法），两个成员产出
    `Option<T>`：

    ```nsr
    fn find(xs []i64, v i64) : Option<i64>
    {
        for x in xs
        {
            if x == v { r> Option.Some(x) }
        }
        r> Option.None
    }

    val a := Option.Some(7)          // Option<i64>，T 由实参推断
    val b Option<i64> = Option.None  // T 由标注提供
    ```

    `Option.None` 的元素类型来自**上下文**：`val` 的类型标注、函数的返回
    类型、形参类型。拿不到就报「无法推断 Option.None 的元素类型」
    （`val x := Option.None`，`esc/110`）。
    - `Option.Some` 必须被调用（`val f := Option.Some` 是编译错误，`esc/112`）。
    - 内建类型**不能**写结构体字面量（`Option<i64> { ok: true, value: 7 }`
      是编译错误，`esc/111`）：本体由运行时 Option 池分配，字面量走的是
      StructNew + desc 释放，两者不配套。统一从构造器进。
    - `Option<T>` 可以作为**类型实参**（D304 放开嵌套泛型）：
      `Chan<Option<i64>>`、`Task<Option<i64>>`、`[]Option<i64>`、
      `map[string]Option<i64>`、结构体字段都可用（`esc/106`、`generics/65`、`generics/66`）。
      但 `T` **不能是 128 位整数**（`Option<i128>`/`Option<u128>` 编译期拒绝）：
      Option 块固定 16 字节，装不下 16 字节的 128 位 value（`esc/118` 同源）。
  - **存进容器是安全的（D299）**：`Holder { o: ch.recv()! }`、
    `list.push(ch.recv()!)` 都可以。实现要点：`recv` 的 Option 本体写在
    **调用方帧缓冲**里（D266，无分配），所以装进结构体字段/数组元素时会
    **深拷贝成一个独立对象**由容器持有并释放；否则既会在区域地址上释放，
    又会在下一次 `recv` 复用帧缓冲时被悄悄改写。用例 `esc/106`。
- 对已关闭通道 `send` 是运行时 panic「向已关闭的通道发送」（`esc/48`）。
- `close()` 对所有 `clone` 出的句柄生效（`esc/49`）。
- **通道在最后一个发送端句柄被释放时自动关闭**（见 §5.2）。`close()` 是
  提前结束的手段，**不是必须**——这是让「忘记 close」不再导致挂死的语言保证。
- `ch.clone()` 复制的是**共享句柄**（同一通道），不是消息副本
  （`esc/33`）。
- `send` 实参类型必须与 `Chan<T>` 一致；未注解通道先由首个 `send` 推断，
  后续 `send` 类型不一致是编译错误「通道元素类型不匹配」
  （`esc/50`、`esc/51`）。
- **通道元素不能是 128 位整数**（`Chan<i128>`/`Chan<u128>`）：消息槽固定
  8 字节（SPSC 快路径与通用路径的 cell 值都是机器字），无法无损搬运 16 字节，
  编译期拒绝（`esc/118`）。需要传 128 位值时用 `Task<i128>`（双字槽支持）
  或改传其它类型。

### 5.2 自动关闭与发送端引用计数

通道维护**发送端句柄计数**。每个持有该通道、且可能发送的句柄（变量、实参、
结构体字段、容器元素）在生命周期结束时减一；计数归零即进入「已关闭」状态。

规则：

- 计数归零后，通道行为与显式 `close()` 完全一致：已入缓冲的消息按 FIFO
  交付，耗尽后 `recv()` 返回 `ok=false`；
- 已关闭后再 `send` 仍是 panic（不因自动关闭而改变）；
- 显式 `close()` 立即把计数置零并标记关闭，后续句柄释放不再重复触发；
- **`scope` 退出时，作用域内创建的通道的所有发送端句柄随作用域释放**，
  因此子任务结束时消费者自然收到 `ok=false`（见 §5.3）。

```nsr
fn main()
{
    val jobs Chan<i64> = chan.new(4)
    scope {
        val w := spawn worker(jobs.clone())   // worker 侧句柄
        val mut i := 0
        for i < 100
        {
            jobs.send(i)!
            i = i + 1
        }
        // 不需要 close()：main 的作用域结束时 jobs 的最后一个发送端
        // 句柄释放 → 通道自动关闭 → worker 的 recv 自然返回 ok=false
        w.wait()!
    }
}
```

> **为什么需要它**：此前「忘记 `close()`」会让消费者永远等在 `recv` 上——
> 这是用户反馈中最常见的挂死形态。自动关闭把这条规则从「用户纪律」变成
> 「语言保证」，与 Nsoar「能在编译期/运行时自动推导的就不交给用户」一致。

### 5.3 `scope` 退出时的通道清理

- `scope` / `try_scope` 退出时，所有子任务**必然已经结束**（结构化并发）；
- 作用域内创建的通道，其发送端句柄随作用域释放（§5.2），消费者不会看到
  「生产者已死但通道未关」的状态；
- `scope` 因错误取消时，通道上的 `select` 等待与 `recv` 挂起会被唤醒并
  返回关闭状态，不会留下永久挂起的任务。

### 5.1 元素类型

通道元素类型由三者之一确定：

1. 声明处注解：`val ch Chan<string> = chan.new(4)`；
2. 使用处推断：未注解时，以第一次 `send` 的值类型为准；
3. **跨实参推断**：未注解的通道变量作为实参传给形参 `Chan<T>` 时，
   按形参确定元素类型（调用后通道仍可正常使用）。

```nsr
val ch := chan.new(4)     // 类型待定
ch.send("hello")!         // 推断为 Chan<string>
```

```nsr
fn fill(ch Chan<[]i64>)
{
    val v []i64 = [8, 9]
    ch.send(v.move())!
}

val ch := chan.new(1)
fill(ch)!                 // 按形参推断为 Chan<[]i64>
val m := ch.recv()!       // 合法
```

先 `recv`（或 `clone`）且没有注解、也没有跨实参用法时无法推断，编译错误：

```nsr
val ch := chan.new(4)
val m := ch.recv()!        // 编译错误：无法推断通道元素类型
```

元素类型支持标量、`string`、结构体、Map 与数组（`esc/13`、`esc/53`、
`esc/73`–`esc/78`）。数组消息写作 `Chan<[]T>`（动态数组）或 `Chan<[N]T>`
（定长数组），与其他容器一样按所有权规则传递：

```nsr
val ch Chan<[]string> = chan.new(1)
val msg []string = ["x", "y"]
ch.send(msg)!              // 裸 send：透明深拷贝，msg 仍可用
// 或 ch.send(msg.move())! // 零拷贝移交：msg 之后不能再用
val m := ch.recv()!
if m.ok
{
    fmt.Println(m.value[0]) // Option.value 即数组消息
}
```

- 数组消息是移动类型：裸 `send(msg)` 自动深拷贝（源仍可用）；需要零拷贝
  移交时写 `.move()`（源失效），需要显式副本时写 `.clone()`。定长数组
  `[N]T` 是值类型，同样遵循上述规则。
- `Option<T>.value` 读取数组按值语义处理：赋给变量得到独立副本。
- 自定义泛型仍然受 V1 限制（`Box<[]i64>` 被拒绝）；数组类型实参仅对
  内建 `Chan<T>` 放行。

`chan.new_spsc(cap)` 是**单发送者/单接收者**声明：运行时强制校验，出现第二个
发送者或接收者立即 panic（`esc/31`、`esc/72`），换取免原子 RMW 的位置推进；单发送者/
单接收者的正常用法不受影响（`esc/71`）。不确定时用 `chan.new`。

> **性能说明（非语义约定）**：`chan.new` 的语义始终是通用 MPMC，多发送者/多接收者
> 合法。编译器会在**能静态证明**「唯一发送者 + 唯一接收者」时自动改用与
> `chan.new_spsc` 相同的无 CAS 实现（例如一个生产者任务 + 一个消费者任务，
> 各自只拿到一次 `clone()`，且不存入字段/不跨函数外传/不在循环内派生）。
> 这纯属编译期优化，程序行为不变；无法证明时保持通用 MPMC。实现见
> `docs/语言文档/09_编译器/05_运行时与并发架构.md`「编译期零成本 SPSC 降级」。

## 6. `select` 多路等待

```nsr
select {
case m := a.recv(): {
    if m.ok { use(m.value) } else { /* a 已关闭 */ }
}
case m := b: {          // 省略 .recv()，等价
    use(m.value)
}
case c.send(7): {       // send 分支
    fmt.Println("sent")
}
default: {              // 可选：无就绪通道时立即执行
    fmt.Println("none")
}
}
```

规则：

- 分支体必须用 `{}`（与 `switch` 一致）。
- 接收分支可写 `case m := ch` 或显式 `case m := ch.recv()`，两者等价
  （`esc/54`）。
- 接收分支绑定 `Option<T>`；任一通道有数据或已关闭（→ `ok=false`）即就绪。
- 多个就绪时**公平轮询**：从上一次取用分支的下一个开始扫描，避免已关闭通道
  永久霸占 `select`（`esc/56`，关闭通道 + 就绪数据两轮各命中一次）。
- 有 `default` 时不会挂起；无 `default` 时挂起到任一通道就绪（`esc/55`）。
  send 分支在通道满时同样挂起，直到接收方腾出空间（`esc/57`）。
- `select` 是隐式挂起点，但语句本身不写 `!`；`close` 会唤醒等待该通道的
  `select`（`esc/32`）。含 `select` 的函数对调用方视为可能挂起：调用点必须
  写 `!`（`esc/58`、`esc/59`）。

## 7. 跨界修饰符 `.move()` / `.clone()` / `.share()`

移动类型（`string`、数组、Map、结构体、闭包）跨**任务边界**（`spawn`）时，
**必须**三者之一；通道 `send` 的裸实参则自动深拷贝（MAL §9.4：源仍可用），
显式修饰符用于改变这一默认策略。标量隐式按值复制。

```nsr
ch.send(msg)              // 透明拷贝：msg 仍是调用方的独立副本
ch.send(msg.move())       // 零拷贝移交：msg 之后不能再用
spawn worker(ch, config.move())    // 转移：当前作用域不可再用 config
spawn worker(ch, config.clone())   // 深拷贝：config 仍可用
spawn worker(ch, config.share())   // Shared<Config>：只读共享
```

| 修饰符 | 语义 | 源变量之后 |
|---|---|---|
| `.move()` | 所有权转移 | 已 moved，不能再用（`esc/62`） |
| `.clone()` | 按 DropDesc 深拷贝 | 仍可用（`esc/60`），副本独立（`esc/61`） |
| `.share()` | 原子引用计数的只读共享 | 已 moved，不能再用（`esc/65`）；接收方类型为 `Shared<T>` |

- 通道 `send` 的裸实参与 `select` send 分支的裸值：若是移动类型，编译器自动
  深拷贝后发送（源保持可用）——MAL §9.4 的透明拷贝回退。该默认**不适用于
  `spawn`**：任务跨度过长、无法证明别名安全，仍必须显式选择。
- `string` 在普通赋值/传参时是 ARC 引用，不转移所有权；作为**跨界修饰符**
  的源值时，`.move()` / `.share()` 仍会消费源变量。字符串 `.share()` 会
  move 进 `Shared<T>`，任务结束时按引用计数释放，源变量不再持有所有权
  （`esc/64`）。
- 修饰符只能出现在**跨界实参位置**（spawn 实参、通道 `send` 实参、`select`
  send 分支的值）或**显式赋值转移点**（`val b := a.move()`，`esc/63`）；
  其他位置报错「跨界修饰符 .move() 只能用于 spawn 实参、通道发送实参或
  显式赋值转移点」。
- 字面量、函数调用结果等本身就是新值，不需要修饰。
- `Shared<T>` 只读：不能赋值、不能作为可变借用；修改报错
  「共享只读值不能被修改」。
- `Shared<T>` 的读取方式：
  - `T` 为结构体：字段可直接读取（`c.name`），自动解引用。
  - `T` 为标量（整数/浮点/`bool`/`string`）：用 `.get()` 读取，例如
    `s.get()`；字符串返回 ARC 引用（可拼接/比较），`Shared<string>` 还可写
    `s.len()`（`esc/81`）。
  - 容器等非标量类型不提供 `.get()`（`Shared<Config>.get()` 是编译错误，
    结构体请直接访问字段，`esc/82`）。
- 借用引用、区域值不得跨越任务/通道边界。

### 7.1 修饰符背后的归属变换

三种修饰符不是「语法仪式」，它们各自把值的**归属**改成可跨边界的形式：

| 修饰符 | 值的归属变化 | 跨边界后谁释放 |
|---|---|---|
| `.move()` | `Owned`（或 `Region`）→ 接收方持有 | 接收方 |
| `.clone()` | 新建一份 `Owned` 副本 | 接收方（原值仍归发送方） |
| `.share()` | `Owned` → `Shared`（引用计数） | 最后一个引用 |

编译器内部用三层状态描述一个值（详见
[09_编译器 · 并发生命周期模型](../09_编译器/08_并发生命周期模型.md) §3）：

- **归属层** `Ownership`：`Inline` / `Region`（作用域区域）/ `Owned` /
  `Shared` / `Borrowed`（借用视图）；
- **边界层** `Boundary`：`Local` / `Task` / `Channel` / `Shared`；
- **生命周期层** `Lifetime`：`Scoped` / `OutlivesScope` / `Suspended`。

用户只需记住一条规则：**`Region` 与 `Borrowed` 的值不能跨越任何边界**。
修饰符的作用就是先把归属改成 `Owned` 或 `Shared`。

### 7.2 发送 `Shared<T>`

发送/传递 `Shared<T>` **不转移所有权**，只增加引用计数：

```nsr
val cfg := config.share()          // Shared<Config>
spawn worker(cfg.clone())          // 发送方仍持有 cfg
spawn worker2(cfg)                 // 移交最后一个引用
```

- 接收方拿到的是**另一个 `Shared<T>` 引用**，与原引用指向同一份数据；
- 最后一个引用释放时数据才回收；
- 这与发送 `Owned` 值（所有权转移）语义不同，不可混用。

### 7.3 内存序保证

并发库开发者需要知道以下保证（实现层细节见
[09_编译器 · 运行时与并发架构](../09_编译器/05_运行时与并发架构.md)）：

| 操作 | 内存序 |
|---|---|
| 通道 `send` → 对应 `recv` | **happens-before**（发送前的写入对接收方可见） |
| `Shared<T>` 引用计数增减 | `acq_rel`（归零释放使用 `release`） |
| `sync.Atomic` 默认操作 | `seq_cst`；提供 `acquire` / `release` / `acq_rel` / `relaxed` 变体 |
| `sync.Mutex` 加锁/解锁 | `acquire` / `release` |
| `sync.WaitGroup` 的 `Done` → `Wait` 返回 | **happens-before** |

`send`/`recv` 的 happens-before 是**语言级保证**：通过通道传递的值不需要
额外同步即可安全读取。

### 7.4 `close()` 的边界语义

- **幂等**：对已关闭通道再次 `close()` 是 no-op（不 panic）；
- **多调用者**：多个任务同时 `close()` 安全，只有一个生效；
- **与 `send` 并发**：`close()` 与 `send` 并发时，`send` 要么成功、要么
  panic（取决于是否先看到关闭标志），不会静默丢弃；
- **与 `recv` 并发**：`close()` 立即唤醒所有阻塞的 `recv`，它们排空缓冲后
  返回 `ok=false`。

## 8. 取消与错误传播

- `task.cancel()` 请求取消；取消在挂起点/safepoint 生效。纯 CPU 循环的回边
  有 safepoint（默认 4ms 时间片），最迟约 4ms 内响应。
- 取消会传播到被取消任务嵌套 `scope` 的子任务：父任务与子任务都不会再自然
  完成（`esc/39`）。
- `try_scope` 内任一子任务失败：取消其余子任务，等待清理，把第一个错误作为
  整个 `try_scope` 的错误，经当前函数的 `!E` 传播。错误先被 `wait()!` 消费
  也照样取消兄弟（`esc/38`）。
- `wait()!` 错误型任务要求当前函数声明对应 `!E`（`esc/37`）。
- 普通 `scope` 中未被 `wait()!` 消费的错误：错误型函数自动向上传播
  （`esc/36`）；非错误型函数运行时 panic（不允许静默丢弃，`esc/27`）。
- `cancel()` 可重复调用（`esc/45`）；`wait()` 后句柄不可用，`cancel` 也是
  编译错误（`esc/44`）。
- 作用域退出时所有子任务已结束，其帧、区域、结果全部释放（确定性释放）。

## 9. 语法与标准库的职责边界

Nsoar 把「并发」拆成两层：**语言提供不可动摇的安全骨架，标准库提供可替换的
生长点**。这样既保证默认写法简单安全，又允许用户封装自己的并发模型（Actor
邮箱、限流器、优先级通道、自定义等待策略）。

| 层级 | 归属 | 职责 | 可扩展 |
|---|---|---|---|
| 任务生命周期 | **语法**（`spawn`/`scope`/`try_scope`） | 协程不泄漏、结构化取消、错误传播 | 否（安全底线） |
| 挂起效果标注 | **语法**（后缀 `!`） | 阻塞点在调用点可见、可静态传播 | 否 |
| 跨界所有权 | **语法**（`.move()/.clone()/.share()`、借用禁止跨界） | 无悬垂、无隐式共享 | 否 |
| 任务句柄消耗 | **语法**（`Task.wait()` 消耗句柄） | 杜绝二次使用 | 否 |
| 通信通道 | 内建 `Chan<T>` + `select`（可被标准库替代） | 默认高性能 MPMC/SPSC | 可替换 |
| 数据同步原语 | **标准库** `sync.Atomic/Mutex/Semaphore` | 原子操作、锁、内部可变性 | 是 |
| 调度控制原语 | **标准库** `sync.Parker`（+ `WaitGroup/Once`） | 挂起/唤醒、与事件循环衔接 | 是 |

编译器通过五道闸门保证底层控制权不破坏安全：① 用户不能直接调用 `__` 前缀
intrinsic；② 挂起效果由编译器登记，标准库封装必须写 `!`，效果沿调用图传播；
③ 所有权/生命周期/描述串规则对标准库一视同仁；④ 共享可变状态只暴露 i64 句柄
（无裸指针/别名）；⑤ 任务只能经 `spawn`/`scope` 创建，不能脱离作用域泄漏。
实现细节见 [09_编译器 · 运行时与并发架构](../09_编译器/05_运行时与并发架构.md)。

> 第 ④ 条针对**标准库对外的 API**。用户语法中不存在 `unsafe`
> （`01_语法/19_unsafe.md`），底层能力是编译器内部 IR 原语，用户拿不到裸地址
> （见 [05_内存管理 §9](../05_内存管理/README.md)），因此共享可变状态的保证
> 对**所有程序**成立：不存在「把同一块内存交给两个任务」的表达。
> 编译器证不了的句柄生命周期（跨任务保存的句柄等）由标准库在特权模式内
> 人工证明，并经 safety verification pass 后置验证——不泄漏给用户。

## 10. 完整示例

```nsr
package main
import "fmt"

fn produce(ch Chan<string>)
{
    val mut i := 0
    for i < 3 {
        ch.send(fmt.ToString(i))!
        i = i + 1
    }
    ch.close()
}

fn consume(ch Chan<string>) : i64
{
    val mut n := 0
    val mut running := true
    for running {
        val msg := ch.recv()!
        if !msg.ok {
            running = false
        } else {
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

## 11. 当前不支持

| 特性 | 状态 | 说明 |
|---|---|---|
| `try_scope` 结果按 `result.ok` / `result.value` 访问 | 不设计 | 规范统一为「块值 `T` + 错误经 `!E` 传播」：`val r := try_scope { ... y> v }` 直接得到 `T`，失败时沿当前函数 `!E` 传播（设计记录 §2.6 的 `result.ok` 示例已标注为过期写法）。 |
| 无界通道 | 不支持 | 只有有界通道 |
| `try_scope` 内的挂起是否要求调用点 `!` | ✅ **已定（D302）：要求** | `scope` / `try_scope` 的块体**计入**函数的挂起效果，函数内 `try_scope { spawn …; t.wait()! }` 即视为可能挂起，调用点必须写 `!`；既可能挂起又返回错误时写 `f()! !>`（§4.1）。**这条歧义原先的阻塞理由是「没有 `!` + `!>` 组合写法」，D295 已经补上**，因此按「与直接写 `wait()!` 一致」统一。`esc/26`、`esc/38`、`esc/69`、`esc/80` 已改为 `! !>`，新增 `esc/107`（正例）、`esc/108`（漏写 `!` 拒绝） |
| `Task<T>` 携带 128 位整数结果 | ✅ **已支持（D378）** | 结果槽是 16 字节双字槽：闭包返回低 64 位（`result`）、高 64 位写 `result_hi`，`wait()` 拼回 `i128`。不装箱、零额外分配（`esc/79`） |
| 「可能挂起」与「函数值形参」共存 | ✅ **已支持（D378）** | 语言层 `fn()` 类型本身无挂起效果，间接调用**永不挂起**，因此可作为普通指令留在状态机块里。`sync.Once.Do` 这类「先调 `body()`、再 `__park_wait`」的方法现在可放进 `spawn` 任务（`esc/116`）。含挂起点的**闭包**作为函数值、或可能挂起的**具名函数**赋给 `fn()` 值（含作为实参传入），均在**编译期拒绝**（挂起效果无法穿过函数指针边界），这是 `fn()` 不带 `!` 的自然结果（`esc/117`） |
| 多返回值函数的 `spawn` | ✅ **已支持** | N 个返回值打包成隐藏结果结构体作为 Task 结果槽，`val a, b := t.wait()!` 按字段解包；错误型任务的 `!>` 同样可用（`multi_return/54`–`56`） |
| 任意表达式 `spawn` / 隐式捕获 | 不支持 | 只能 `spawn` 调用表达式，数据显式传参 |

## 12. 符合性用例

`examples/test/conformance/esc/`（110 个用例）：

| 用例 | 判定点 |
|---|---|
| `01_scope_wait_value` | `scope` + `spawn` + `wait()!` 取回结果 |
| `02_scope_auto_join` | 未 `wait` 的句柄在 scope 结束自动等待 |
| `03_spawn_non_call_reject` | `spawn` 非调用表达式拒绝 |
| `04_missing_bang_reject` | 漏写挂起标记拒绝 |
| `05_extra_bang_reject` | 不会挂起的调用写 `!` 拒绝 |
| `06_suspend_propagation_reject` | `maySuspend` 沿调用链传播 |
| `07_task_clone_reject` | `Task` move-only，禁止 `clone` |
| `08_task_wait_twice_reject` | `wait()` 后再次使用拒绝 |
| `09_chan_cap_zero_reject` | 通道容量必须 > 0 |
| `10_chan_annotated_string` | `Chan<string>` 注解收发 |
| `11_chan_infer_from_send` | 未注解通道从 send 推断元素类型 |
| `12_chan_recv_first_reject` | 无法推断元素类型拒绝 |
| `13_chan_struct_message` | 结构体消息收发 |
| `14_chan_close_option` | `close` 后 `recv` 得到 `ok=false` |
| `15_select_default` | 无就绪通道走 `default` |
| `16_select_send_arm` | `select` send 分支 |
| `17_select_body_brace_reject` | 分支体缺少 `{}` 拒绝 |
| `18_cross_spawn_missing_modifier_reject` | 数组裸传 `spawn` 拒绝 |
| `19_cross_spawn_move` | `.move()` 跨任务边界 |
| `20_cross_send_missing_modifier_reject` | 字符串裸发通道拒绝 |
| `21_cross_send_move` | `.move()` 跨通道边界 |
| `22_modifier_position_reject` | 修饰符位置限制 |
| `23_scope_multiline_reject` | `scope` 单行块拒绝 |
| `24_try_scope_yield_value` | `try_scope` 经 `y>` 产值 |
| `25_try_scope_tail_value` | `try_scope` 经最后表达式产值 |
| `26_try_scope_error_propagation` | 子任务错误经 `!E` 传播 |
| `27_scope_unhandled_error_panic` | 未消费错误 panic |
| `28_task_cancel_wait` | `cancel` 后 `wait` 收尾 |
| `29_shared_struct_read` | `Shared<T>` 结构体只读访问 |
| `30_shared_write_reject` | `Shared<T>` 写入拒绝 |
| `31_spsc_contract_panic` | `new_spsc` 单发送者契约违约 panic |
| `32_select_wake_on_close` | `close` 唤醒 `select` |
| `33_chan_clone_handle` | `clone` 句柄共享同一通道 |
| `34_scope_implicit_root` | 函数体隐式根 scope，无需显式 `scope` |
| `35_nested_scope_join` | 嵌套 scope 各自收尾，输出顺序确定 |
| `36_scope_error_auto_propagate` | 普通 scope 未消费错误沿 `!E` 自动传播 |
| `37_task_wait_error_requires_decl_reject` | 错误型任务 `wait()!` 要求函数声明 `!E` |
| `38_try_scope_cancels_siblings` | `try_scope` 失败取消兄弟（含错误先被 wait 消费） |
| `39_cancel_nested_scope_children` | 取消传播到嵌套 scope 子任务 |
| `40_task_result_containers` | Task 结果 string / 数组 / Map / 结构体 |
| `41_task_result_float` | `f64`/`f32` 任务结果，wait 位模式还原 |
| `42_task_result_bool` | `bool` 任务结果 |
| `43_task_result_narrow` | `i8`/`u8` 任务结果（符号/零扩展打包） |
| `44_task_wait_then_cancel_reject` | `wait()` 后 `cancel()` 编译错误 |
| `45_cancel_twice_ok` | `cancel` 重复调用幂等 |
| `46_chan_fifo` | 通道 FIFO 顺序 |
| `47_chan_close_drains_buffer` | close 后先排空缓冲再返回 `None` |
| `48_chan_send_after_close_panic` | 已关闭通道 send 运行时 panic |
| `49_chan_close_via_clone` | clone 句柄 close 对原句柄生效 |
| `50_chan_annot_elem_mismatch_reject` | `Chan<T>` 注解元素类型不匹配拒绝 |
| `51_chan_infer_elem_mismatch_reject` | 推断元素类型后不一致发送拒绝 |
| `52_chan_multiple_producers` | 多发送者共享通道 |
| `53_chan_map_message` | Map 作为通道消息 move |
| `54_select_explicit_recv` | `case m := ch.recv()` 显式接收分支 |
| `55_select_wait_until_data` | 无 default 的 select 挂起直到数据到达 |
| `56_select_fair_closed_no_starvation` | 关闭通道不饿死其他就绪分支（公平轮询） |
| `57_select_send_waits_for_space` | send 分支满容量时挂起，腾空后完成 |
| `58_select_suspend_propagation_reject` | 含 select 的函数漏写调用点 `!` 拒绝 |
| `59_select_suspend_propagation_ok` | 含 select 的函数调用点带 `!` |
| `60_modifier_clone_keeps_source` | `.clone()` 后源变量仍可用 |
| `61_modifier_clone_deep_copy` | `.clone()` 深拷贝，源修改不影响副本 |
| `62_modifier_move_source_reuse_reject` | `.move()` 后源变量不可再用 |
| `63_modifier_explicit_move_assignment` | 显式赋值转移点 `.move()` |
| `64_share_string_cross` | 字符串 `.share()` 跨任务，源所有权转移且不双释放 |
| `65_share_source_use_reject` | `.share()` 后源变量不可再用 |
| `66_spawn_suspending_function` | spawn 可挂起函数，spawn 点无需 `!` |
| `67_scope_value_reject` | 普通 scope 无值，不能用于 `val` |
| `68_try_scope_inline_reject` | try_scope 单行块拒绝 |
| `69_task_error_string_value` | 错误型任务成功时返回 string 值 |
| `70_try_scope_error_in_main_panic` | main 中未处理 try_scope 错误 panic |
| `71_spsc_single_producer` | spsc 单发送者/单接收者正常路径 |
| `72_spsc_second_receiver_panic` | spsc 第二个接收者违约 panic |
| `73_chan_dynamic_array_message` | `Chan<[]i64>` 动态数组消息（move 发送、Option.value、关闭后 None） |
| `74_chan_fixed_array_message` | `Chan<[2]string>` 定长数组消息（clone 保留源、value 复制独立） |
| `75_chan_cross_arg_infer` | 未注解通道按调用形参 `Chan<T>` 推断元素类型，调用后仍可用 |
| `76_chan_array_select` | select 的 recv 分支读取数组消息 |
| `77_chan_array_spawn` | 数组消息通道跨 spawn 传递 |
| `78_chan_cross_arg_conflict_reject` | 已推断元素类型的通道传给不同 `Chan<T>` 形参拒绝 |
| `79_task_result_i128` | `i128` 任务结果经双字槽（16 字节）无损搬运 |
| `80_task_error_scalar_value` | 错误型任务成功值槽的标量（f64/i8）打包与还原 |
| `81_shared_scalar_get` | `Shared<string>.get()` / `.len()` 只读读取 |
| `82_shared_get_non_scalar_reject` | `Shared<struct>.get()` 拒绝（结构体直接访问字段） |
| `83_spawn_suspend_handle_arg` | 带析构句柄实参的任务内部挂起后仍有效（D178） |
| `84_loop_spawn_handle_arg` | 循环内多次 spawn 且均挂起，共享句柄在各任务中有效（D178） |
| `85_unbounded_channel` | 无界通道倍增扩容，1000 条全部送达 |
| `86_atomic_counter_tasks` | 4 任务 × 2 万次原子加，总数精确 |
| `90_cancel_in_cpu_loop` | CPU 密集循环中途被取消，任务及时退出 |
| `91_chan_auto_spsc_two_producers` | 两个发送者 → 不降级为 SPSC |
| `92_chan_auto_spsc_loop_spawn` | 循环内 spawn，源码 clone 恰 2 次才降级 |
| `93_chan_auto_spsc_callee_clone` | 形参 clone 给被调方后发送者计数正确 |
| `94_chan_auto_spsc_basic` | 单发单收自动降级基本路径 |
| `95_chan_cap1_stress` | cap 1、10 万条一条不丢 |
| `96_chan_cap2_multiproducer` | cap 2、4 发送者 MPMC 路径 |
| `97_chan_cap1_close_drain` | cap 1 close 后先排空再 `None` |
| `98_chan_cap4_select` | cap 4 select-send 命中与 `default` |
| `99_chan_cap8_spawn_join` | cap 8、1000 任务发送 + 主线程收 |
| `100_chan_park_wake_stress` | 16 发 16 收 × 2000，丢唤醒直接卡死 |
| `101_chan_pingpong_strict` | 5000 往返严格交替，漏 flush 即死锁 |
| `102_chan_send_then_compute` | 发一条 → 长计算 → 再等回复 |
| `103_suspend_and_error_handler` | `f()! !>` 本地处理（D295） |
| `104_suspend_and_error_propagate` | `f()! !>` 向上传播（D295） |
| `105_option_explicit_type` | `Option<T>` 标注 / 参数 / 返回值 / 零值（D298） |
| `106_option_into_container` | `Option<T>` 存进字段与切片（D299） |
| `107_scope_suspend_effect` | 只在 `scope` 块体内挂起的函数，调用点必须写 `!`（D302） |
| `108_scope_suspend_missing_bang_reject` | 同上漏写 `!` 拒绝（D302） |
| `109_option_some_none` | `Option.Some(v)` / `Option.None` 在返回位/标注位/实参位 + 进容器（D303） |
| `110_option_none_infer_reject` | `val x := Option.None` 无法推断元素类型拒绝（D303） |
| `111_option_struct_literal_reject` | `Option<i64> { … }` 结构体字面量拒绝（D303） |
| `112_option_some_requires_call_reject` | 裸写 `Option.Some` 不调用拒绝（D303） |
| `defer_on_cancel` | 被取消的任务执行了 `defer` |
| `113_chan_auto_close_no_close` | 不写 `close()`，发送端释放后通道自动关闭（§5.2） |
| `116_fnparam_suspend` | 函数值形参 + 挂起共存：`sync.Once.Do` 进 spawn 任务，body 只执行一次（D378） |
| `117_suspendfn_as_value_reject` | 可能挂起的具名函数赋给 `fn()` 值，编译期拒绝（D378） |

实现规范见 [09_编译器](../09_编译器/README.md)；并发性能实测见
`examples/bench/性能报告.md`。

## 13. 附录：与并发生命周期模型的关系

本节说明**用户可见语义**如何对应编译器内部的三层状态
（[09_编译器 · 并发生命周期模型](../09_编译器/08_并发生命周期模型.md) §3），
供标准库与并发库开发者判断「哪些保证是语言给的、哪些要自己实现」。

### 13.1 三层状态的用户可见对应

| 内部状态 | 用户可见语义 | 语言是否保证 |
|---|---|---|
| `Ownership = Inline` | 局部标量/值类型结构体，不跨边界 | ✅ 自动 |
| `Ownership = Region` | 字面量、区域继承函数返回值 | ✅ 自动；**跨边界前必须 `.clone()`/`.move()`** |
| `Ownership = Owned` | 独立对象所有权，作用域结束释放 | ✅ 自动 |
| `Ownership = Shared` | `Shared<T>`，引用计数 | ✅ 自动 |
| `Ownership = Borrowed` | `arr[i]` / `obj.field` / 切片，不持有 | ✅ 自动；跨边界前必须 `.clone()` |
| `Boundary = Task` | 经 `spawn` 实参 | ✅ 修饰符强制 |
| `Boundary = Channel` | 经 `send` 实参 | ✅ 修饰符强制 |
| `Boundary = Shared` | 经 `Shared<T>` 构造 | ✅ 只读保证 |
| `Lifetime = Scoped` | 不跨越作用域 | ✅ 自动 |
| `Lifetime = OutlivesScope` | 经边界流出 | ✅ 由边界层推导 |
| `Lifetime = Suspended` | 跨越挂起点（`!` 调用） | ✅ 编译器自动保存/恢复 |

### 13.2 语言保证 vs 需要自己实现

**语言保证**（标准库与用户代码都依赖它）：

1. 作用域结束自动释放（含提前 `r>`、错误返回、取消路径）；
2. 移动类型跨边界必须显式修饰符，否则编译错误；
3. 通道最后一个发送端句柄释放时自动关闭；
4. `scope` 退出时子任务必然结束，通道发送端随之释放；
5. `send` → `recv` 的 happens-before；
6. 跨挂起点的值由编译器保存/恢复，用户无感知。

**需要自己实现**（标准库特权模式 + `sync` 原语）：

1. 自定义并发原语的内部同步（锁、信号量、条件变量）；
2. 无锁数据结构的内存序选择；
3. 句柄跨任务传递时的区域生命周期（编译器不再保证，需自行 `scope` 兜住）；
4. 自定义通道/邮箱的背压与关闭协议。

### 13.3 静态检查清单

以下检查属于**模型强制要求**（违反即编译错误）：

| 检查 | 触发条件 |
|---|---|
| `Region`/`Borrowed` 值跨边界 | 未写 `.move()` / `.clone()` / `.share()` |
| `Shared<T>` 被修改 | 对共享值赋值或可变借用 |
| 闭包捕获后转移/重赋值 | 违反函数期借用 |
| 循环内转移循环外变量 | 第二轮读到已释放内存 |
| 挂起点活跃值缺少清理条目 | 取消路径丢 drop（编译器内部校验） |

以下属于**诊断增强**（不阻止编译，但会警告）：

| 检查 | 触发条件 |
|---|---|
| 通道端点角色误用 | 仅发送的句柄调用 `recv` |
| 可能的死锁形态 | 单任务内对同一通道先 `send` 后 `recv` 且容量不足 |
