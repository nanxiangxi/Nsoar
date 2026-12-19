---
title: C 互操作（FFI）
---

Nsoar 可以调用 C 库，而**用户语法里仍然没有 `unsafe`、没有裸指针**。`extern` 声明就是
「这里通向 C」的**声明式契约**：它只声明符号与类型（**没有函数体**），调用点和调用普通
函数一样；地址、pin、对象布局这些细节全部由编译器处理，用户看不到。

```nsr
extern fn strlen(s string) : i64

fn main()
{
    fmt.Println(fmt.ToString(strlen("hello")))   // 5
}
```

## 1. 声明 `extern fn`

```nsr
extern fn puts(s string) : i32
extern fn atoi(s string) : i64
extern fn putchar(c i32) : i32
extern fn abort()
```

- 只能在**顶层**声明；**没有函数体**（写了函数体是编译错误）：有实现就不叫「外部」。
- **声明名就是链接符号名**（不加包前缀、不改写）；因此豁免 Nsoar 命名规则（C 符号常是
  小写带下划线）。
- 不能带 `!T` 错误组、不能是泛型、不能是 `impl` 方法、不能是 `intrinsic`。
- 同一符号可在多个包重复声明：签名**一致**静默接受，**不一致**报错。
- 调用点**没有任何标记**：不写 `unsafe`（用户语法里也不存在），也不做所有权转移。

### 1.1 允许的参数与返回类型（ABI 白名单）

| 允许 | 说明 |
|---|---|
| `i8` / `i16` / `i32` / `i64`、`u8` … `u64` | 对应 C 的 `int8_t` … `uint64_t`（**宽度必须逐一对应**）|
| `isize` / `usize` | 平台字长（`intptr_t` / `size_t`）|
| `f32` / `f64` | `float` / `double` |
| `string` | **可直接传**：编译器自动 pin 成 `char*`（bytes 段本身 NUL 终止），**只读借用** |
| `extern type NAME` | 不透明外部句柄（见 §2）|
| `extern struct NAME` | C 布局结构体（见 §6）|
| `cstr` | C 的 `char*` 回程（见 §3）|
| `[]u8` | 字节缓冲**入参**（见 §4）|
| `fn(...) : T` | C 回调（见 §5）|
| 无返回类型 | C 的 `void` |

**拒绝**（编译错误）：`bool`（Nsoar 的 `bool` 是 `i1`，C 无对应宽度 → 用 `i32`/`u8`）、
`[]T`（除 `[]u8` 入参）、`[N]T`、`map`、普通 `struct`、枚举、接口、`i128`/`u128`、
`ptr`（仅编译器内部）。原因：这些类型的布局/析构由编译器管理，C 直接读写会让所有权与
内存安全无法推理。

> **宽度别写错**：C 的 `int` 是 `i32`，Nsoar 的 `i64` 是 64 位。把 `memcmp` 的返回写成
> `i64` 会让高位读到垃圾（实测 `-1` 读成 `4294967295`）。

### 1.2 `extern val` / `extern mut`：外部全局变量

C 定义的全局符号（`errno`、`environ` …）用 `extern val`（只读）/ `extern mut`（可读写）声明：
**没有初始化器**，声明名即链接符号名，类型必须是 ABI 白名单内的标量或裸指针（不含 `string`）。

```nsr
extern val environ ptr        // 仅标准库可用（ptr 是编译器内部类型）
extern mut errno i64
```

> Windows 的 UCRT 上 `stdout` / `errno` 是**宏**不是变量（`errno` = `_errno()`），链接不到 →
> 这类平台用 `extern fn` 调包裹函数（如 `__acrt_iob_func(i32)`）。

## 2. `extern type`：不透明外部句柄

C 侧的资源（`FILE*`、`sqlite3*`、`HWND` …）用一个**不透明句柄类型**表示：

```nsr
extern type FILE

extern fn fopen(path string, mode string) : FILE
extern fn fgetc(f FILE) : i32            // 默认**借用**：f 之后仍可用
extern fn fclose(take f FILE) : i32      // take：消耗 f 的所有权
```

| 属性 | 规则 |
|---|---|
| 表示 | 一个机器字（C 指针宽度）|
| 可做 | 持有、赋值、`==`/`!=`（按身份）、传回 `extern fn`、存字段/容器、作返回类型、赋 `nil` |
| **不可做** | 解引用、算术、转整数、`len()`、当 Map 键 |

- **类型身份按名字**：`FILE` 与 `sqlite3` 是不同类型。
- **移动类型**：`val g := f` 之后 `f` 不可再用（与数组/结构体一致）。
- **`take` 形参**= 消耗（调用后原变量不可用）；**不带 `take` 的形参默认是借用**（同一
  句柄可连续传多个 extern fn）。
- **泄漏检查**：离开作用域时仍持有、且未曾交出（未 `take` / 未返回 / 未存入字段容器）
  → **编译错误**。容器（`[]FILE`）与字段（`struct S { f FILE }`）里的句柄同样要消耗。
- 句柄可以赋 `nil`（清空空句柄，幂等 Close 的惯用法），之后「必须被消耗」的义务解除：

```nsr
val mut f := fopen("a", "r")
fclose(f)
f = nil           // 或者 `if f == nil { }`
```

## 3. `cstr`：C 的 `char*` 回程

C 返回字符串（`getenv` / `strerror` …）用 `cstr` 返回类型：

```nsr
extern fn getenv(name string) : cstr

val v := getenv("PATH")
if v == nil { ... }             // 与 nil 比较
val s := v.toString()           // 复制成 Nsoar string（strlen + 复制一次）
```

- 可做：`== nil`、`.isNull()`、`.toString()`、传回 extern fn。
- 不可做：解引用、算术、当容器元素。
- **生命周期是借用**：只在当次表达式有效；要留住必须 `.toString()`（复制）。
- `extern fn f() : string` 是**编译错误**（C 的 `char*` 不归 Nsoar ARC 管理）。

## 4. `[]u8`：字节缓冲区入参

C 常见的「传缓冲区让 C 写」（`recv` / `memset` …）：Nsoar 的 `[]u8` 是**密集 1 字节**
元素的数组，与 C 的 `uint8_t*` 同构：

```nsr
extern fn memset(dst []u8, c i32, n i64) : i64

val mut b []u8 = [0, 0, 0, 0]
memset(b, 65, 4)          // b[0] == 65（C 写入 Nsoar 可见）
```

- 只允许**入参**；**不能作返回类型**（C 的 `uint8_t*` 不带 Nsoar 数组头）。
- 其它元素类型的数组（`[]i64` …）仍拒绝。
- C 不知道长度 → **调用方另传**（常把 `b.len()` 也传过去）。
- **实参必须是 `val mut` 变量**：C 会通过数据指针写它；传不可变的 `val` 会被写穿 →
  编译错误。

## 5. C 回调

把 Nsoar 函数的**代码地址**作为 C 函数指针传给 C（`qsort` 的比较函数、
`sqlite3_exec` 的回调…）：

```nsr
extern fn qsort(base i64, n i64, sz i64, cmp fn(i64, i64) : i64) : i64

fn mycmp(a i64, b i64) : i64 { r> a - b }

qsort(0, 0, 0, mycmp)     // 传 mycmp 的代码地址
```

- **形参类型**写函数类型 `fn(...) : T`；回调签名只允许**纯标量**（整数/浮点/`extern type`）
  ——不含 `string`/`cstr`/`[]u8`，也不许错误组/多返回。
- **实参必须是具名顶层函数**（或包限定 `pkg.Func`）。闭包（对象地址，不是代码地址）
  → 编译错误。要带上下文，把上下文作为独立参数传（C 的 `void* userdata` 惯例）。
- 可能挂起的函数不能作回调。
- **C 返回函数指针**（`dlsym` / `signal`）不能写 `fn(...)` 返回类型（Nsoar 的函数值是
  闭包对象）→ 编译错误；改用 `i64` 接裸指针（用户不能自己调，见 §10 的代价说明）。

## 6. `extern struct`：C 布局结构体

```nsr
extern struct Timeval
{
    tv_sec i64
    tv_usec i64
}

extern fn gettimeofday(tv Timeval) : i32
```

- **字段只允许 8 字节槽类型**：`i64` / `u64` / `f64` / `isize` / `usize`、`extern type`、
  `cstr`、嵌套 `extern struct`。窄标量（`i32` 等）与 `string`/容器/普通结构体拒绝——
  Nsoar 的字段槽恒 8 字节，C 的 4/2/1 字节会错位。
- 跨 extern 边界时按**指针**传（C 的 `struct X*`）：作形参、作 `out` 目标、字段 `s.f`
  读写都按 C 偏移。
- **不能作返回类型**（按值返回 C 结构体的 ABI 各平台不同）→ 用 `out` 让 C 写入。
- 可**自引用**（链表节点 / `addrinfo.next`）。
- 赋值/传参是**值语义**（`val b := a` 复制）。
- 与 `[]u8` 一样：给 C 的实参必须是 `val mut`。

## 7. `out` 出参（C 的 `T**`）

C 的经典惯例是「函数往你提供的指针里写结果」（`sqlite3_open(const char*, sqlite3**)`）：

```nsr
extern type DB
extern fn open_db(out db DB) : i32   // C: int open_db(DB** out)

fn main()
{
    val mut db DB                    // 必须是可写左值（val mut）
    val rc := open_db(db)            // 传 db 的槽地址；C 写完 db 就有值了
    ...
}
```

- `out` 是**形参修饰符**（与 `take` 同类，不是关键字）；只在 `extern fn` 声明里有效。
- 与 `mut` 形参同一 ABI：C 侧是 `T**`。
- 实参必须是可写左值（`val mut` 变量 / 字段 / 数组元素 / 全局）。

## 8. 链接：`[link]` 段

外部符号需要链接对应的库。两种方式：

```bash
nsoar build --link-lib m main.nsr        # → clang -lm（可重复给）
```

或者（**推荐，绑定包自带**）在 `nsoar.mod` 里声明：

```ini
[link]
libs = ["sqlite3"]
```

- `libs = ["a", "b"]` → 追加 `-l a`、`-l b`；也接受每行一个库名的简写。
- 与命令行 `--link-lib` 合并（mod 声明的在前）。
- 改 `nsoar.mod` 会让增量缓存失效。
- libc 常用符号（`strlen`/`atoi`/`malloc`…）默认可用，不用 `--link-lib`。
- `--extra-obj <path>` 可追加 `.o` 或 `.c`（就地编译）来提供自定义符号。

## 9. 第三方包写绑定

**任何第三方 / 内部包**都能写 `extern` 绑定并随包分发——不只是标准库：

```nsr
// myproject/mylib/lib.nsr
package mylib

extern type FILE
extern fn fopen(p string, m string) : FILE
extern fn fclose(take f FILE) : i32

fn Open(p string) : FILE { r> fopen(p, "r") }    // 对外只暴露安全签名
fn Close(f FILE) : i32   { r> fclose(f) }
```

```nsr
// main.nsr
package main
impt "myproject/mylib"        // 包路径 = <模块名>/<包>

val f := mylib.Open("notes.txt")
mylib.Close(f)
```

- `extern type` / `extern struct` / `extern fn` / `[link]` 第三方包都能写；
  `intrinsic fn` 与 `linkname` 仍限标准库（TCB）。
- 绑定的 **wrapper 层**是纯安全 Nsoar；`extern` 声明是边界，信任假设由**绑定作者**
  一次性写清；`extern` 之外的代码仍是普通安全 Nsoar 代码。

## 10. 对照 Rust / Go

| | Go（cgo）| Rust | Nsoar |
|---|---|---|---|
| 指针 | `unsafe.Pointer` 随便 | `*const T`/`*mut T` 随便 | 用户**没有**指针 |
| 结构体 | cgo 解析 C 头 | `#[repr(C)]` + bindgen | `extern struct`（字段限 8 字节槽）|
| 回调 | 受限（需 `//export`）| `extern "C" fn` | 具名顶层 `fn(...)` 直接传 |
| 无 unsafe | 无 | 必须写 `unsafe` 块 | **零 unsafe**：`extern` 声明即契约 |
| 资源生命周期 | 你负责 | 你负责（+ unsafe）| **编译期检查**：`take`/借用/泄漏报错 |

代价（故意的边界）：C 返回的函数指针用户不能直接调（`mem.call` 是编译器原语）、
按值传/返 C 结构体不支持（ABI 各平台不同）、没有 C 宏、没有 `#include`（声明手抄）。

## 11. 小结

| 写法 | 含义 |
|---|---|
| `extern fn f(s string) : i64` | 声明 C 函数（声明名即符号名）|
| `extern type FILE` | 不透明外部句柄（`take` 消耗、默认借用、泄漏检查）|
| `extern struct T { a i64 }` | C 布局结构体（按指针跨边界）|
| `cstr` | C `char*` 回程（`.toString()` 复制）|
| `[]u8` | 字节缓冲入参（实参须 `val mut`）|
| `fn(...) : T` 形参 | C 回调（实参须具名顶层函数）|
| `out x T` 形参 | 出参（C 的 `T**`）|
| `nsoar.mod [link] libs = [...]` | 绑定包声明要链接的 C 库 |

下一章：[内存管理](../03_进阶/01-memory.html)。
