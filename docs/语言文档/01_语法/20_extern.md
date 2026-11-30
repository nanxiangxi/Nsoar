# 外部函数 `extern fn`

`extern fn` 声明一个**由外部（C）提供实现**的函数，让 Nsoar 程序可以调用
操作系统与 C 库。它是 [`19_unsafe.md`](19_unsafe.md) 里 FFI 边界的配套能力：
句柄负责传递引用，`extern fn` 负责跨语言调用。

## 1. 定位

编译器自身的内存安全边界不因 `extern` 而改变，但**调用点不需要任何标记**
（用户语法中也不存在 `unsafe`）：`extern` 声明本身就是「这里通向 C」的
**声明式契约**。用户调用 `extern fn` 与调用普通函数语法一致，编译器自动
完成 pin / 调用 / unpin（`__region_pin` + `__ffi_call` + `__region_unpin`）；
信任假设由声明者（标准库或提供 FFI 绑定的包）一次性编码，使用者零感知。

标准库的 `intrinsic fn` 必须锁死在标准库内（见本文件 §6）。`extern fn` 是
面向用户的正规出口：它只声明符号、不实现符号，且参数/返回类型被限制在
**ABI 明确、布局无歧义**的窄集合内（§2）。

## 2. 声明

```nsr
extern fn strlen(s ptr) : i64
extern fn atoi(s ptr) : i64
extern fn putchar(c i32) : i32
extern fn abort()
```

规则：

- `extern fn` 只能在**顶层**声明，不能写在 `unsafe` 块（MAL 落地后此限制消失）
  或函数体内。
- **没有函数体**，且不能有函数体（`extern fn f() { ... }` 是编译错误）。
  函数体与 `extern` 互斥——有实现就不该说它是外部的。
- 不能带错误类型（`!E`）、不能是泛型、不能有接收者（不能是 `impl` 方法）、
  不能是 `intrinsic`。外部函数没有 Nsoar 的失败/传播语义。
- **声明名就是链接符号名**：`extern fn strlen(...)` 链接 `strlen`。编译器不做
  任何名字改写（不加包前缀、不加下划线）。
- **不受 Nsoar 命名规则约束**：C 符号通常是全小写、可含下划线，这与
  `05_naming.md` 对导出名的要求冲突，因此 `extern` 声明豁免命名检查
  （它是外部世界的名字，不是 Nsoar 的包级声明）。
- **同一符号可在多个包重复声明**（链接符号本来就是全局的，等价 C 的重复
  声明）：签名**一致**时静默接受，签名**不一致**时报错（否则调用点的 ABI
  取决于声明顺序，属未定义行为）。

### 2.1 允许的参数与返回类型

| 允许 | 说明 |
|---|---|
| `i8` / `i16` / `i32` / `i64` | 对应 C 的 `int8_t`…`int64_t` |
| `u8` / `u16` / `u32` / `u64` | 对应 `uint8_t`…`uint64_t` |
| `i64` / `uint` | 与 Nsoar 内部一致，均为 **64 位**（等价 `i64` / `u64`） |
| `isize` / `usize` | 平台字长（D313）：与 C 的 `intptr_t` / `size_t` 等宽，用于接收指针宽度参数 |

**宽度必须与 C 声明逐一对应**：C 的 `i64` 是 32 位，Nsoar 的 `i64` 是 64 位。
把 `i64 memcmp(...)` 写成 `extern fn memcmp(...) : i64` 会让高位读到垃圾——
实测 `memcmp` 返回 -1 时 Nsoar 拿到 `4294967295`，字符串比较结果全错。正确
写法是 `: i32`，需要 64 位语义时再 `i64(...)` 显式扩展。
| `f32` / `f64` | 对应 `float` / `double` |
| `string` | **可直接传**：编译器在调用点自动 pin 成 C 可见的 `char*`（Nsoar 字符串的 bytes 段本身 NUL 终止）；返回 `char*` 需手工转换 |
| `ptr` / `ptr<T>` | **仅编译器内部**（运行时内核 / 标准库）：对应 `void*` / `char*`。用户代码不可写 `ptr` |
| 无返回类型 | 对应 C 的 `void` |

**拒绝**（编译错误）：`bool`（Nsoar 的 `bool` 是 `i1`，C 侧没有对应宽度的
类型，用 `i32` / `u8` 表达布尔）、`[]T`、`[N]T`、`map[...]`、结构体、枚举、
接口、`i128` / `u128`、泛型类型参数。理由：这些类型的运行时布局或 ABI 宽窄
由编译器管理（长度头、析构描述串、ARC 等），让 C 直接读写会让所有权与内存
安全无法推理。

> `string` 是**唯一**直接放开的编译器管理类型：它的字节段与 C 字符串同构，
> pin 之后语义完全明确（只读借用、调用后照常使用、C 侧不得释放）。

## 3. 调用

调用点与普通函数**完全一致**——没有 `unsafe`，没有指针转换：

```nsr
extern fn atoi(s string) : i64
extern fn puts(s string) : i32

fn main()
{
    // 字符串直接交给 C：bytes 段以 \0 结尾，就是 char*
    val text := "123"
    fmt.Println(fmt.ToString(atoi(text)))   // 123

    // 调用后字符串照常可用（借用语义）
    puts(text)
}
```

- **调用点无需任何标记**（用户语法中也不存在 `unsafe`）：`extern` 声明就是
  声明式契约，编译器自动插入 pin / 调用 / unpin。
- extern 函数**不会挂起**：不参与 `!` 效果传播，不能 `spawn`。
- 参数按值传递（标量按 ABI 直传，`string` 传字节段地址），**不做任何所有权
  转移或深拷贝**；返回值是裸值，不产生 drop 责任。
- extern 函数可以作为一等值（`val f := abs`），调用点同样无需标记。
- **容器元素不是 C 布局**：`[]u8` 的元素是 8 字节槽（`nsoar_array_get`
  按 8 字节步长跳），数组头还有 len/cap，都不能直接交给 C 当 `char*` 用。
  需要连续字节缓冲时用 `[]u8` 并在 Nsoar 侧逐字节处理，或由标准库提供
  封装好的转换 API。
- **`string` 的借用语义**：编译器 pin 的是字符串的 bytes 段（
  `[rc][len][bytes...]\0`，NUL 终止，正是 C 的 `char*`）。这是**借用**——
  不 retain、不 move，调用后字符串照常可用、照常按作用域释放；
  C 侧**不得**释放它，也**不得**写入。

  ```nsr
  extern fn puts(s string) : i32

  fn main()
  {
      puts("hello")
      val name := "world"
      puts(name)              // name 之后仍可用
  }
  ```

  详细约束（只读、生命周期）见 [`19_unsafe.md`](19_unsafe.md) §8。

## 4. 链接

外部符号需要对应的库：

```text
nsoar build --link-lib m main.nsr        # → clang -lm
nsoar build --link-lib m --link-lib z .  # 项目模式，可重复
```

- `--link-lib <name>` 可重复，按给出顺序追加 `-l<name>`。
- `--extra-obj <path>` 可重复：把目标文件（`.o`）或 C 源（`.c`，就地编译）追加到链接命令，为 extern 提供自定义符号（函数/全局变量）。
- 不需要额外参数的 libc 符号（`strlen` / `atoi` / `putchar` / `malloc` …）
  默认已可用，无需 `--link-lib`。
- 符号缺失时链接器报未定义符号（`undefined reference to 'foo'`）——这是
  链接期诊断，不是语义检查。

## 5. 安全边界

`extern fn` 让程序能跳出编译器的一切保证，因此边界必须写清楚：

- **ABI 假设**：C 调用约定、标量按值、`string` 传字节段地址（一个机器字）。
  返回值不做符号扩展以外的处理。
- **外部函数可以任意破坏内存**：越界写、释放 Nsoar 的对象、返回悬垂指针、
  长跳转——编译器都不阻止也不检测。这类错误的审计入口是 **`extern` 声明
  本身**（信任假设在那里一次性声明，见 `19_unsafe.md` §8）。
- **不要跨 `extern` 传递布局由编译器管理的复合类型**：数组/Map/结构体都不行
  （§2.1 白名单之外）；`string` 是唯一的例外（编译器自动 pin）。
- **`--deny-unsafe` 已废弃**：用户代码天然零 unsafe，`extern` 的安全性由
  声明式契约 + safety verification pass 保证，不需要构建开关。

## 6. 与 `intrinsic fn` 的区别

| | `extern fn` | `intrinsic fn` |
|---|---|---|
| 谁可以写 | 任何代码 | 仅标准库 |
| 用途 | 调用 C / 系统库 | 声明编译器运行时入口（`__malloc` 等） |
| 符号名 | 就写声明的名字 | `__xxx` → `nsoar_xxx` |
| 调用要求 | 无（声明即契约） | 不限（但仅标准库能声明） |
| 参数类型 | ABI 白名单（§2.1，含 `string`） | 含内部类型（`ptr` 等） |

两者都不允许用户绕过安全边界：`intrinsic` 被限定在标准库，`extern` 的契约
由声明式标注承载。

## 6.1 `linkname`：让 Nsoar 函数产出指定的链接符号

`extern fn` 是「Nsoar 调 C」；`linkname` 是**反方向**——「让 C（或编译器生成的
代码）调到由 Nsoar 实现的函数」。它把 Nsoar 函数的链接符号名固定为指定字符串，
而不是默认的 `<包名>_<函数名>`。

```nsr
package runtime

// 编译器为 `m[k]` 生成的 IR 直接调用 nsoar_map_get，不需要用户 import
// 任何包。这里用 linkname 把 Nsoar 实现挂到那个符号名上。
linkname("nsoar_map_get")
fn mapGet(m Map, key string) : OptionValue
{
    // ... 纯 Nsoar 的哈希表查找
}
```

规则：

| 项 | 说明 |
|---|---|
| 谁可以写 | **仅标准库**（与 `intrinsic fn` 同级约束）。否则用户可劫持运行时/编译器 ABI 符号 |
| 形态 | `linkname("sym")` 必须紧邻且只作用于下一个 `fn` 声明；值必须是字符串字面量 |
| 必须实现 | 与 `extern fn` 相反：`linkname` 函数**必须有函数体**（它就是实现本身） |
| 豁免命名规则 | 符号名是外部 ABI 名（小写 + 下划线），不受 Nsoar 命名规范约束 |
| 重复 | 同一符号在同一程序中只能有一个 `linkname` 实现（否则链接期重定义） |
| 与 `--deny-unsafe` | 与 `intrinsic` 同：只看函数体里的实际危险操作，`linkname` 本身不构成不安全面（MAL 落地后该选项废弃） |

**为什么需要它**：把运行时算法（哈希表、字符串、容器）迁到 Nsoar 时，
编译器生成的 IR 仍然按既有 ABI 名（`nsoar_map_get` 等）发起调用——
因为**用户程序不该被迫 import 标准库**才能用 `m[k]`。`linkname` 让
"实现是 Nsoar、ABI 名不变"两者同时成立，是运行时自举的关键机制。

与三种声明的对比：

| | `extern fn` | `intrinsic fn` | `linkname fn` |
|---|---|---|---|
| 方向 | Nsoar → C | 声明运行时入口 | Nsoar 实现供 C/IR 调用 |
| 函数体 | **禁止** | 禁止 | **必须有** |
| 符号名 | 声明名 | `__xxx` → `nsoar_xxx` | 显式指定 |
| 谁可写 | 任何代码 | 仅标准库 | 仅标准库 |

## 7. 实现状态

| 条目 | 状态 | 对应用例 |
|---|---|---|
| 声明、无函数体、名字即符号 | ✅ | `extern/01_declare_and_call` |
| 调用点无需任何标记（用户语法无 `unsafe`） | ✅ | `extern/02_unsafe_keyword_removed`（拒绝） |
| 参数/返回类型白名单 | ✅ | `extern/03_type_whitelist_reject` |
| `string` 跨 FFI（编译器自动 pin；原 `ptr` 用例改写） | ✅ | `extern/04_string_across_ffi` |
| 有函数体 → 拒绝 | ✅ | `extern/05_body_reject` |
| 错误类型 / 泛型 / 接收者 → 拒绝 | ✅ | `extern/06_shape_reject` |
| 一等值用法 | ✅ | `extern/08_fn_value` |
| `--link-lib` | ✅ | `extern/09_link_lib` |
| 包内声明（不包限定） | ✅ | `extern/10_package_extern` |
| 跨包重复声明（一致放行 / 不一致拒绝） | ✅ | `extern/11_redeclare_ok`、`extern/12_redeclare_conflict_reject` |
| 用户代码写 `ptr<T>` → 拒绝 | ✅ | `extern/17_user_ptr_rejected` |
| `extern val` / `extern mut` 读写（无需标记） | ✅ | `extern/14_extern_var_read`、`extern/15_extern_var_write` |

符合性用例：`examples/test/conformance/extern/`（20/20）。

## 8. 不支持

| 写法 | 状态 |
|---|---|
| `[]T` / `[N]T` / `map` / 结构体 / 枚举 / 接口跨边界 | 不支持；布局与析构由编译器管理（§2.1） |
| `bool` 跨边界 | 不支持；`bool` 是 `i1`，C 侧没有对应宽度，用 `i32` / `u8` |
| `i128` / `u128` 跨边界 | 不支持；C ABI 各平台不一致 |
| `extern fn` 带函数体 / 泛型 / 接收者 / `!E` | 不支持；声明即符号，没有 Nsoar 语义 |
| 变参（C `...`） | 声明时按**固定元数**写（Nsoar 无变参语法）；调用点按该元数传参即可调到 C 变参函数（多余的变参用固定形参接收） |
| C 返回 `char*` 直接变 `string` | 不支持；C 返回的 `char*` 需在 Nsoar 侧读取后构造字符串（返回类型限于标量/`void`） |
| 用户代码写 `ptr<T>` | 不支持；`ptr` 是编译器内部原语（仅运行时内核/标准库） |
| 自定义链接脚本 | 不支持 |

### 8.1 `extern` 变量：唯一需要它的地方

标准流句柄（`stdout` / `stderr` / `stdin`）是目前**唯一**因为缺少这个能力
而必须留一层 C 函数的场景：

- POSIX 下它们是真实的 `extern FILE*` 全局变量，Nsoar 只能声明函数、读不到变量；
- Windows（UCRT）下 `stdout` 甚至是宏 `(__acrt_iob_func(1))`，连变量都不是。

因此 `rt_console_core.inc` 里有三个一行函数
`void* nsoar_stdout(void) { return (void*)stdout; }`。它们**不是转发层**，
而是这一语言边界的载体。

有了 `extern` 变量声明（§9）后，三个函数可直接删除：
POSIX 引用变量本身，Windows 直接 `extern fn __acrt_iob_func(i32) : ptr`。

## 9. `extern` 变量声明

`extern val` / `extern mut` 声明一个**由外部（C）定义**的全局变量，让 Nsoar
程序可以读写 C 的全局符号（`stdout`、`errno`、平台全局表等）。它是 `extern fn`
的变量版本，与 `extern fn` 共用同一套安全边界（MAL 落地前 `unsafe` 门禁、
名字即符号、`--deny-unsafe` 一并禁止；落地后由声明式契约承载）。

### 9.1 声明

```nsr
extern val stdout ptr            // 对应 C: extern FILE* stdout;  （只读引用内部指针不适用，见 §9.4）
extern mut errno i64             // 对应 C: extern int errno;     （可写；Windows 上是宏，见 §9.4）
extern val environ ptr           // 对应 C: extern char** environ;
```

规则：

- `extern val` / `extern mut` 只能在**顶层**声明（不能在函数体内；MAL 落地前
  也不在 `unsafe` 块内，落地后无 `unsafe` 概念）。
- **没有初始化器**（`extern val x ptr = ...` 是编译错误）：外部变量由 C 定义，
  Nsoar 只声明它的存在。初始化器与「外部定义」互斥。
- `extern val` 是**只读**（Nsoar 侧写入是编译错误）；`extern mut` 是**可读写**。
- **声明名就是链接符号名**（与 `extern fn` 一致）：`extern val stdout ptr` 链接
  符号 `stdout`，编译器不加包前缀、不加下划线、不做任何名字改写。
- **不受 Nsoar 命名规则约束**（C 符号通常全小写、含下划线），豁免命名检查。
- **同一符号可在多个包重复声明**：签名**一致**时静默接受，**不一致**（类型或
  读写性不同）时报错（否则读写宽度取决于声明顺序，属未定义行为）。
- 读写（MAL 落地前）都在 `unsafe` 块内（与 `extern fn` 调用同理）。落地后
  无需 unsafe，编译器自动处理边界。`--deny-unsafe` 下（落地前）禁止声明。

### 9.2 允许的类型

`extern` 变量的类型必须是 **ABI 明确、布局无歧义的标量或裸指针**——即
`extern fn` 参数白名单的同一集合（§2.1）：

| 允许 | 说明 |
|---|---|
| `i8` / `i16` / `i32` / `i64` | 对应 C 的 `int8_t`…`int64_t` |
| `u8` / `u16` / `u32` / `u64` | 对应 `uint8_t`…`uint64_t` |
| `isize` / `usize` | 平台字长（`intptr_t` / `size_t`） |
| `f32` / `f64` | 对应 `float` / `double` |
| `ptr` / `ptr<T>` | 对应 `void*` / `T*`（元素类型只影响 Nsoar 侧读写宽度） |

**拒绝**（编译错误）：`bool`、`string`、`[]T`、`[N]T`、`map`、结构体、枚举、
接口、`i128`/`u128`、泛型类型参数。理由与 `extern fn` 相同：这些类型的布局/析构
由编译器管理，让 C 直接读写会让所有权与内存安全无法推理。

### 9.3 读取与写入

```nsr
extern val stdout ptr
extern mut errno i64

fn writeErr(msg ptr)
{
    unsafe
    {
        // 读取外部全局：按声明类型读
        val f := stdout
        // 写入外部可变全局：按声明类型写
        errno = 0
    }
}
```

- 读取 `extern val` / `extern mut` 得到声明类型的值（`ptr` 读成一个裸指针）。
- 写入只允许 `extern mut`；写 `extern val` 是编译错误（只读外部符号）。
- 读写（MAL 落地前）**必须在 `unsafe { }` 块内**（与 `extern fn` 调用同级）；
  落地后此要求取消。
- **不做任何所有权转移、深拷贝或 ARC**：外部变量是裸符号，值就是 ABI 位模式。
- **不参与 `!` 挂起效果**：读写外部全局永不挂起。

### 9.4 平台差异（Windows 宏）

C 的 `stdout` / `errno` 在 UCRT 上是**宏**而非变量（`stdout` =
`__acrt_iob_func(1)`、`errno` = `_errno()`），链接 `stdout` 会失败。这类平台
用宏包装的函数，而不是变量——此时应声明 `extern fn __acrt_iob_func(i32) : ptr`
调用，或继续保留一行 C 包装函数。`extern val/mut` 覆盖的是**真正以全局变量
存在的符号**（POSIX 的 `stdout`/`environ`、各平台的全局表等）。

> 即：`extern val/mut` 让 Nsoar 能直接读写「真·C 全局变量」；对「宏包装的函数」
> 仍用 `extern fn` 或一行 C 桥。二者互补，覆盖外部全局符号的全部形态。

### 9.5 与 `thread_local` / `linkname` 的关系

| | `extern val/mut` | `thread_local` / `thread_local_as` | `linkname` |
|---|---|---|---|
| 方向 | Nsoar → C 全局变量 | Nsoar 拥有 TLS 变量 | Nsoar 实现供 C 调用 |
| 谁定义 | **C** | Nsoar | Nsoar |
| 符号名 | 声明名 | 默认 Nsoar 名 / 显式 ABI 名 | 显式指定 |
| 初始化器 | **禁止** | 可有 | 不适用 |

`extern` 变量是**纯声明**（定义在 C）；`thread_local` 是**定义**（Nsoar 拥有）；
两者都可在需要时固定链接符号名，但方向相反。

## 10. 实现状态（`extern` 变量）

| 条目 | 状态 |
|---|---|
| `extern val` / `extern mut` 声明、无初始化、名字即符号 | ✅ |
| 读写必须在 `unsafe` 内 | ✅ |
| 类型白名单 | ✅ |
| `extern val` 只读（写拒绝） | ✅ |
| 跨包重复声明（一致放行 / 不一致拒绝） | ✅ |
| `--deny-unsafe` 下禁止 | ✅ |

符合性用例：`extern/14_extern_var_read`、`15_extern_var_write`、
`16_extern_val_write_reject`、`17_extern_var_outside_unsafe_reject`、
`18_extern_var_init_reject`、`19_extern_var_type_reject`、
`20_extern_var_redeclare_ok`（共 7 个）。

