---
title: 快速开始
---

这一篇带你从零写一个能用的命令行工具 `wcount`：统计文本里每个单词出现的次数。每一段代码都可以直接运行；语言规则的细节见 [语法](../02_语法/01-values.html)。

## 安装

首次使用先完成安装，见 [下载与安装](../../download.html)。装好后确认：

```bash
nsoar version
```

## 第一个程序

新建 `main.nsr`：

```nsr
package main

impt "fmt"

fn main()
{
    fmt.Println("Hello, Nsoar!")
}
```

运行：

```bash
nsoar run main.nsr
```

输出：

```text
Hello, Nsoar!
```

- 每个 `.nsr` 文件第一行写所属包，入口包固定叫 `main`；`fn main()` 是程序入口。
- `impt "fmt"` 导入标准库的 `fmt` 包。
- 语句用换行分隔（没有分号）；多行块的开括号右侧必须换行、闭括号独占一行。
- 单个文件直接用 `nsoar run <文件>`；同一目录下的多个 `.nsr` 同属一个 `package main`。需要模块名或外部依赖时，才在该目录放一个 `nsoar.mod`（见 [包与模块](../02_语法/16-packages.html)）。

常用命令：

| 命令 | 作用 |
|---|---|
| `nsoar run <文件>` | 编译并运行 |
| `nsoar build <文件>` | 编译成可执行文件 |
| `nsoar test .` | 运行当前目录下的回归测试 |
| `nsoar fmt .` | 格式化源码 |
| `nsoar build --platforms` | 列出可交叉编译的目标平台 |

首次 `nsoar run` 会先编译一次运行时并缓存到用户缓存目录（约一分钟，取决于机器性能）；之后同一个编译器版本的构建都是秒级。

## 读取并切分文本

新建 `wcount.nsr`：从命令行拿一个文件路径，读出内容并按空白切成单词。

```nsr
package main
impt "fmt"
impt "os"
impt "strlib"

fn main()
{
    if os.ArgCount() < 2
    {
        fmt.Println("用法: wcount <文件>")
        r>
    }
    val path := os.Arg(1)
    if !os.IsFile(path)
    {
        fmt.Println("找不到文件: " + path)
        r>
    }
    val text := os.ReadFile(path)
    val words := strlib.Fields(text)
    fmt.Println("文件: " + path)
    fmt.Println("总词数: " + fmt.ToString(words.len()))
    val mut i := 0
    for i < 5
    {
        if i >= 0
        {
            if i < words.len()
            {
                fmt.Println("  " + words[i])
            }
        }
        i = i + 1
    }
}
```

准备一个 `sample.txt`：

```text
the quick brown fox
jumps over the lazy dog
the end
```

运行（`--` 之后是传给被运行程序的参数）：

```bash
nsoar run wcount.nsr -- sample.txt
```

```text
文件: sample.txt
总词数: 11
  the
  quick
  brown
  fox
  jumps
```

- `os.ArgCount()` / `os.Arg(i)`：命令行参数。`os.Arg(0)` 是程序名，第一个用户参数是 `os.Arg(1)`。
- `if ... { ... r> }`：提前结束函数；`main` 没有返回值，直接写 `r>`。
- `strlib.Fields(text)`：按任意空白切分，返回 `[]string`。
- Nsoar 没有 `while`，条件循环也写 `for`；`fmt.ToString(n)` 把整数转成字符串再拼接。
- `words[i]` 外面两层 `if` 是**边界证明**：下标访问要求编译器能静态证明 `0 <= i < words.len()`，证不出来就编译报错（S5），越界不会留到运行时——所以要么把循环条件写成 `i < words.len()`，要么写守卫。见 [内存管理](../03_进阶/01-memory.html)。

## 用 Map 计数

Map 是内置类型 `map[K]V`。键不存在时 `get` 返回零值，所以计数只要一行。整个文件变成：

```nsr
package main
impt "fmt"
impt "os"
impt "sort"
impt "strlib"

fn main()
{
    if os.ArgCount() < 2
    {
        fmt.Println("用法: wcount <文件>")
        r>
    }
    val path := os.Arg(1)
    if !os.IsFile(path)
    {
        fmt.Println("找不到文件: " + path)
        r>
    }
    val text := os.ReadFile(path)
    val words := strlib.Fields(text)
    val mut counts map[string]i64 = {}
    for w in words
    {
        val cur := counts.get(w)
        counts.set(w, cur + 1)
    }
    fmt.Println("总词数: " + fmt.ToString(words.len()))
    fmt.Println("不同单词: " + fmt.ToString(counts.len()))
    val keys := sort.Strings(counts.keys())
    for k in keys
    {
        fmt.Println(k + "  " + fmt.ToString(counts.get(k)))
    }
}
```

运行：

```bash
nsoar run wcount.nsr -- sample.txt
```

```text
总词数: 11
不同单词: 9
brown  1
dog  1
end  1
fox  1
jumps  1
lazy  1
over  1
quick  1
the  3
```

- 空 Map 要写类型：`val mut counts map[string]i64 = {}`。
- `counts.keys()` 返回键的快照数组；`sort.Strings` 原地排序并返回该数组。
- 还有 `counts.len()` / `counts.has(k)` / `counts.del(k)`，遍历写 `for k, v in counts`。
- 完整方法表见 [数组](../02_语法/09-arrays.html)。

## 函数、结构体与错误处理

把逻辑拆成有名字的概念：计数抽成函数，结果装进结构体，失败用错误处理语法表达。

```nsr
package main
impt "fmt"
impt "os"
impt "sort"
impt "strlib"

enum Order
{
    Alphabetical
    Frequency
}

struct Report
{
    total i64
    unique i64
    counts map[string]i64
}

impl Report
{
    // mostCommon 返回出现次数最多的词（并列时取字典序最小）
    fn self mostCommon() : string
    {
        val keys := sort.Strings(self.counts.keys())
        val mut best := ""
        val mut bestN := i64(0)
        for k in keys
        {
            val n := self.counts.get(k)
            if n > bestN
            {
                best = k
                bestN = n
            }
        }
        r> best
    }
}

fn readText(path string) : string !ReadError
{
    if !os.IsFile(path)
    {
        r> ReadError::NotFound
    }
    r> os.ReadFile(path)
}

fn countWords(words []string) : map[string]i64
{
    val mut counts map[string]i64 = {}
    for w in words
    {
        counts.set(w, counts.get(w) + 1)
    }
    r> counts
}

fn makeReport(words []string) : Report
{
    val counts := countWords(words)
    r> Report { total: words.len(), unique: counts.len(), counts: counts }
}

fn printReport(r Report, order Order)
{
    match order
    {
        Order.Alphabetical => {
            val keys := sort.Strings(r.counts.keys())
            for k in keys
            {
                fmt.Println(k + "  " + fmt.ToString(r.counts.get(k)))
            }
        }
        Order.Frequency => {
            fmt.Println("最多的词: " + r.mostCommon())
        }
    }
}

fn main()
{
    if os.ArgCount() < 2
    {
        fmt.Println("用法: wcount <文件>")
        r>
    }
    val path := os.Arg(1)
    val text := readText(path) !> {
        fmt.Println("读取失败: " + error)
        r> ""
    }
    if text.len() == 0
    {
        r>
    }
    val words := strlib.Fields(text)
    val report := makeReport(words)
    fmt.Println("总词数: " + fmt.ToString(report.total))
    fmt.Println("不同单词: " + fmt.ToString(report.unique))
    fmt.Println("最常用: " + report.mostCommon())
    printReport(report, Order.Alphabetical)
}
```

运行：

```bash
nsoar run wcount.nsr -- sample.txt
nsoar run wcount.nsr -- nope.txt
```

```text
总词数: 11
不同单词: 9
最常用: the
brown  1
...
the  3
读取失败: ReadError.NotFound
```

- `fn 名字(参数 类型) : 返回类型`，`r>` 结束函数并返回值；结构体字段写成 `名 类型`，方法写在 `impl` 里、第一个参数是接收者 `self`。
- `!ReadError` 在签名上**声明**函数可能失败，失败时 `r> ReadError::NotFound` 返回错误值（错误组名和标签都是标识符，不用预先定义）。
- 调用方必须写 `!>` 决定错误去向：`readText(path) !> { 处理块; r> 回退值 }` 就地处理，`readText(path) !>` 向上传播。漏写是编译错误。
- `enum Order` 配合 `match` 分派，`match` 必须覆盖全部变体（或用 `_` 兜底）。见 [错误处理](../02_语法/13-errors.html) 与 [控制流](../02_语法/06-if.html)。

## 并发统计多个文件

`wcount a.txt b.txt` 可以同时统计多个文件：每个文件派一个子任务，结果经通道送回主任务。

```nsr
package main
impt "fmt"
impt "os"
impt "strlib"

fn countWords(words []string) : map[string]i64
{
    val mut counts map[string]i64 = {}
    for w in words
    {
        counts.set(w, counts.get(w) + 1)
    }
    r> counts
}

// countFile 在子任务里统计一个文件，结果经通道送回主任务。
fn countFile(path string, out Chan<map[string]i64>)
{
    val text := os.ReadFile(path)
    val words := strlib.Fields(text)
    out.send(countWords(words))!
}

fn main()
{
    if os.ArgCount() < 2
    {
        fmt.Println("用法: wcount <文件...>")
        r>
    }
    val mut files := []string{}
    val mut ai := 1
    for ai < os.ArgCount()
    {
        val f := os.Arg(ai)
        if os.IsFile(f)
        {
            files.push(f)
        }
        ai = ai + 1
    }
    val results Chan<map[string]i64> = chan.new(8)
    val mut merged map[string]i64 = {}
    scope {
        for f in files
        {
            spawn countFile(f.clone(), results.clone())
        }
        val mut got := i64(0)
        for got < files.len()
        {
            val m := results.recv()!
            if m.ok
            {
                for k, v in m.value
                {
                    merged.set(k, merged.get(k) + v)
                }
                got = got + 1
            }
        }
    }
    fmt.Println("文件数: " + fmt.ToString(files.len()))
    fmt.Println("不同单词: " + fmt.ToString(merged.len()))
}
```

准备 `sample2.txt`：

```text
the quick brown fox
the fox jumps
```

运行：

```bash
nsoar run wcount.nsr -- sample.txt sample2.txt
```

```text
文件数: 2
不同单词: 9
```

- `scope { ... }` 是结构化作用域：退出前等待全部子任务结束，任务不会活过它的作用域。
- `spawn countFile(...)` 派生子任务；跨任务边界的值必须显式选择所有权策略 `.clone()` / `.move()` / `.share()`，漏写会编译报错。
- 通道 `Chan<T>`：`chan.new(8)` 是有界通道，`send` / `recv` 之后写挂起标记 `!`；`recv()!` 返回 `Option<T>`（`m.ok` / `m.value`）。
- `results.clone()` 是同一通道的共享句柄；通道 `send` 的裸实参自动深拷贝，源仍可用。
- `try_scope` 聚合子任务错误，`select` 可同时等待多个通道，见 [并发（ESC）](../03_进阶/02-concurrency.html)。

## 测试与构建

`nsoar test <目录>` 编译并运行目录里的 `.nsr`，把输出与同名 `.expected` 逐行比对。准备一个测试：

`main.nsr`：

```nsr
package main
impt "fmt"
impt "strlib"

fn countWords(words []string) : map[string]i64
{
    val mut counts map[string]i64 = {}
    for w in words
    {
        counts.set(w, counts.get(w) + 1)
    }
    r> counts
}

fn main()
{
    val counts := countWords(strlib.Fields("a b a"))
    fmt.Println(fmt.ToString(counts.get("a")))
}
```

`main.expected`：

```text
2
```

运行：

```bash
nsoar test .
```

```text
=== Nsoar 回归测试 (.) ===
PASS main                   (1.70s)
---
1/1 通过, 0 失败 (1.7s)
```

`.stdin` 提供标准输入，`.expect_error` 表示该程序应当编译失败。单元测试用 `nsoar test --unit`：发现 `*_test.nsr` 里的 `TestXxx() : bool`，断言用 `testing` 包（跨文件只能调用大写开头的导出函数）。

```bash
nsoar build wcount.nsr                       # 生成可执行文件
nsoar build --asan wcount.nsr                # 地址消毒器：悬垂/越界/双重释放直接报错
nsoar build --target linux-musl-amd64 wcount.nsr   # 交叉编译到其它平台
```

完整的构建选项、交叉编译与模块管理见 [工具链](../04_工具链/01-tooling.html)。

## 接下来

- [语法](../02_语法/01-values.html) — 语言规则逐章说明
- [标准库](../../stdlib/00-overview.html) — 28 个标准库包
