# 编译期文件嵌入 `embed`

`embed` 把一个或多个文件的**内容**在**编译期**变成一个编译期常量，产物直接
进入程序的数据段（`.rodata`）——运行时不需要读磁盘，可执行文件自包含。

这是编译器内核自举（D246）的必备能力：用 Nsoar 写的运行时源码必须随编译器
一起分发，不能依赖安装目录里某个预先构建好的 `.a`。

## 1. 定位

`embed` **不是** I/O 能力：它不打开文件、不产生运行时开销、不引入任何失败
路径。它只回答一个问题——「这个文件的字节，在编译时是什么？」

因此它与 [`extern fn`](20_extern.md) 是两个极端：

| | `extern fn` | `embed` |
|---|---|---|
| 边界方向 | 程序 → 外部世界（运行时） | 文件系统 → 程序（**编译期**） |
| 是否需要 `unsafe` | 是（调用点在 `unsafe` 块内） | 否（纯数据，无内存风险） |
| 失败时机 | 运行时（C 侧行为不可控） | **编译期**（文件不存在/不可读直接报错） |

## 2. 声明

```nsr
// 单个文件 → string
embed("VERSION.txt")
val Version string = ""

// 多个文件（glob）→ []RuntimeFile
embed("runtime/*.nsr")
val RuntimeFiles []RuntimeFile = []

struct RuntimeFile
{
    name string
    source string
}
```

规则：

- `embed("...")` 是**声明修饰**，必须紧贴在包级 `val` 声明之前（中间不能有
  空行或其它声明）。
- 只能用于**包级** `val`（不能是 `val mut`、不能是函数体局部变量）。
- **必须写类型标注**（`val X T = ...`），且类型只能是 `string` / `[]u8` /
  `[]T`。原因：初始化器只是占位，结果形态完全由类型决定；省略类型会让
  编译器无处得知要多文件还是单文件。
- 初始化器必须是**空值占位**：`string` 写 `""`、`[]u8` 与 `[]T` 写 `[]`。
  写非空值（`embed("x") val A string = "abc"`）是编译错误——字面量无意义，
  容易掩盖路径写错。
- 路径相对**当前源文件所在目录**解析（与 `import` 的相对路径规则一致）。
- 路径必须是**字面量字符串**，不能用常量或表达式拼接。

## 3. 结果类型

| 匹配到的文件数 | 要求的目标类型 | 结果 |
|---|---|---|
| 恰好 1 个 | `string` | 文件全文（UTF-8 原样，不转换换行） |
| 恰好 1 个 | `[]u8` | 文件原始字节 |
| ≥ 1 个 | `[]T`（`T` 是有 `name` + `source` 两个 `string` 字段的结构体） | 每项一个文件，按**文件名升序** |
| 0 个 | 任意 | **编译错误**：`embed 模式未匹配到任何文件` |
| 多个 | `string` | **编译错误**：多文件不能赋给 string |

`[]T` 的结构体字段顺序不限，但必须**恰好包含** `name`（文件名，不含目录）
与 `source`（文件全文）两个 `string` 字段。

## 4. 排序与确定性

多文件结果的顺序**按文件名升序**（字节序比较），与文件系统的目录遍历顺序
无关。这样同一份源码在任何平台上编译出的程序字节一致。

## 5. 编译期求值

`embed` 的产物是**编译期常量**（`01_val.md` §4 的「全局常量」），因此：

- 可以被 `if` 的条件、数组长度等编译期位置使用；
- 不能修改（不是 `val mut`）；
- 每个文件内容只出现一次（相同内容的文件共享同一个字符串常量）。

## 6. 与标准库的关系

`embed` 是**语言特性**，不是标准库函数——它必须在语义分析阶段读文件并替换
初始化器，标准库做不到（标准库的函数在运行时才执行）。

这与 Rust 的 `include_str!`（内置宏）、Go 的 `//go:embed`（编译器指令）同属
一类：**都必须在编译期完成**。Nsoar 选择声明修饰的形式，是因为：

- 不用引入宏系统（Nsoar 没有宏，也不想有）；
- 不用在词法层保留注释（`//go:embed` 要求注释参与语法，会污染 lexer）；
- 与现有 `linkname("sym")` / `thread_local_as("sym")` 的「字符串参数 + 声明」
  风格一致。

## 7. 权限

与 `linkname` / `thread_local_as` 不同，`embed` **不限制使用者**：它只是把
文件内容读进程序，没有任何内存安全或 ABI 风险。任何包都可以用。

## 8. 示例

### 8.1 嵌入单个配置文件

```nsr
embed("config/default.json")
val DefaultConfig string = ""

fn main()
{
    fmt.Println(fmt.ToString(DefaultConfig.len()))
}
```

### 8.2 嵌入整个目录（编译器自举的用法）

```nsr
embed("runtime/*.nsr")
val RuntimeFiles []RuntimeFile = []

struct RuntimeFile
{
    name string
    source string
}

fn main()
{
    val mut i := 0
    for i < RuntimeFiles.len()
    {
        fmt.Println(RuntimeFiles[i].name + ": " + fmt.ToString(RuntimeFiles[i].source.len()) + " 字节")
        i = i + 1
    }
}
```

### 8.3 编译期使用

```nsr
embed("VERSION.txt")
val Version string = ""

fn main()
{
    // Version 是编译期常量，``len`` 也在编译期可求
    if Version.len() == 0
    {
        fmt.Println("空版本文件")
    }
}
```

## 9. 错误诊断

| 情况 | 消息 |
|---|---|
| 路径非字面量 | `embed 的路径必须是字符串字面量` |
| 模式未匹配到文件 | `embed 模式未匹配到任何文件: <pattern>` |
| 文件不可读 | `embed 无法读取文件: <path>` |
| 多文件赋给 `string` | `embed 匹配到 <n> 个文件，不能赋给 string（请用结构体数组）` |
| 目标类型不是 `string`/`[]u8`/`[]T` | `embed 的目标类型必须是 string、[]u8 或含 name/source 字段的结构体数组` |
| 声明不是包级 `val` | `embed 只能用于包级 val 声明` |
| 有非空初始化器 | `embed 声明的初始化器必须是空字符串（内容由文件提供）` |
| 修饰与声明间有空行/其它声明 | `embed 必须紧贴在 val 声明之前` |

## 10. 与运行时内嵌（D246）的关系

`src/runtime/nsr/embed.go` 用 Go 的 `//go:embed` 嵌入了 23 个运行时源文件。
自举编译器用 Nsoar 的 `embed("runtime/*.nsr")` 实现同一件事：

```
src-nsoar/runtime/*.nsr  (23 个文件)
        │
        │  embed("runtime/*.nsr")  —— 编译期读文件
        ▼
   val RuntimeFiles []RuntimeFile = []   —— 编译期常量，进 .rodata
        │
        │  正常编译进编译器二进制
        ▼
   自包含的 self.exe
```

**语义完全等价**：都是编译期把文件内容变常量、都进只读数据段、都被打包进
可执行文件、都不依赖运行时的文件系统。
