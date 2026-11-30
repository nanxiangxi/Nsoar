# 语法

本目录组织语言构造的语法与语义规则。

## 已完成

| 章节 | 内容 |
|---|---|
| [01_val.md](01_val.md) | 值声明、`mut`、块声明、多值解包 |
| [02_function.md](02_function.md) | 函数声明、`r>`、多返回值、可见性 |
| [03_if.md](03_if.md) | `if` / `else if` / `y>` / `r>`、块格式 |
| [04_for.md](04_for.md) | 四种循环、`for-in`、`break` / `continue` |
| [05_naming.md](05_naming.md) | 命名与可见性（唯一权威）；符合性用例 `naming/` 38/38 |
| [06_switch.md](06_switch.md) | 值/条件匹配、多值 case、`switch` 表达式、`break` |
| [07_struct.md](07_struct.md) | 结构体定义、值流字面量、零值、`impl` 方法与移动语义 |
| [08_array.md](08_array.md) | `[]T` 字面量、索引、`len`/`cap`、`push`/`pop`/`remove`、切片、移动语义 |
| [09_map.md](09_map.md) | `map[string]V` 字面量、`has`/`get`/`set`/`del`、快照、视图、移动语义 |
| [10_string.md](10_string.md) | 字面量与转义、`+` 拼接、比较、字节长度、`strlib`、`fmt` 格式化 |
| [11_operators.md](11_operators.md) | 算术/比较/逻辑（短路）/位运算、优先级、除零、数值提升 |
| [12_block_syntax.md](12_block_syntax.md) | 函数体/`if`/`for`/`struct`/`impl` 与表达式块的单行、多行布局 |
| [13_comments.md](13_comments.md) | 单行/多行注释、不支持嵌套、注释与表达式/多行块；符合性用例 `comments/` 16/16 |
| [14_multi_return.md](14_multi_return.md) | 多返回值声明/`r>` 多值返回/`val` 解包/`_` 忽略；符合性用例 `multi_return/` 48/48 |
| [15_generics.md](15_generics.md) | 泛型函数/结构体/impl、推断与显式类型实参、单态化；符合性用例 `generics/` 58/58 |
| [16_enum.md](16_enum.md) | 枚举定义（多行/单行）、`Enum.Variant`、类型隔离、`match` 穷尽与通配、`match` 表达式（分支 `y>` 与 `模式 => 表达式` 无块简写）；符合性用例 `enum/` 50/50 |
| [17_interface.md](17_interface.md) | 接口声明、`impl 类型 : 接口`、泛型约束、`fmt.Display`、跨包接口；符合性用例 `interface/` 5/5 |
| [18_defer.md](18_defer.md) | 块作用域 `defer`：离开块时 LIFO 执行、循环内每轮执行、早求值、提前返回/break/continue；符合性用例 `defer/` 10/10 |
| [19_unsafe.md](19_unsafe.md) | unsafe 已从用户语法移除：底层能力下沉为编译器 IR 原语 + 标准库特权模式 `#[__compiler_internal]`；FFI 契约声明式处理；safety verification pass 自校验（MAL 落地前暂为旧 `unsafe`/`ptr<T>` 语义） |
| [20_extern.md](20_extern.md) | 外部函数 `extern fn`：C FFI 声明、ABI 类型白名单、`--link-lib`；MAL 落地后调用点无需 unsafe（编译器自动 pin + 声明式契约）；符合性用例 `extern/` |
| [21_embed.md](21_embed.md) | 编译期文件嵌入 `embed("glob")`：包级 `val` 声明修饰、`string` / `[]u8` / `[]T` 结果类型、路径相对源文件、编译期常量；运行时内核内嵌（D246）的实现基础 |

每章完成后需配套 `examples/test/conformance/<章节>/` 用例，并在
`docs/开发流程/语法符合性测试清单.md` 更新进度。
