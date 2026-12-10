# 标准库

标准库位于安装目录 `pkg/std/<包>/<版本>/`，导入时不写版本：

```nsr
impt "fmt"
impt "os"
impt "strlib"
```

| 包 | 内容 |
|---|---|
| [`fmt`](#fmt) | 格式化输出、`Display` 接口、进制转换 |
| [`io`](#io) | 标准输入输出 + 引用计数文件流 `io.File`、ReadFull/Copy/WriteAll |
| [`os`](#os) | 文件、目录、环境变量、路径、命令行参数 |
| [`url`](#url) | Query/Path 百分号编解码（RFC 3986） |
| [`mime`](#mime) | 扩展名 ↔ MIME 类型（含 charset） |
| [`strlib`](#strlib) | 字符串查找/切分/转换、`Builder` |
| [`math`](#math) | 整数/浮点数学函数 |
| [`sort`](#sort) | 排序（含泛型比较器） |
| [`slices`](#slices) | 切片工具（含泛型版本） |
| [`collections`](#collections) | 高阶函数：Map/Filter/Reduce（含泛型版本） |
| [`time`](#time) | 计时、UnixMs 墙钟、休眠、UTC 日期/时间格式化、固定偏移时区 |
| [`log`](#log) | 分级日志（stderr，本地时间戳） |
| [`rand`](#rand) | 伪随机数（xorshift64*，实例与包级默认） |
| [`flag`](#flag) | 命令行参数解析（`--k=v` / `-k v` / 布尔开关） |
| [`log`](#log) | 分级日志（stderr，本地时间戳） |
| [`rand`](#rand) | 伪随机数（xorshift64*，实例与包级默认） |
| [`flag`](#flag) | 命令行参数解析（--k=v / -k v / 布尔开关） |
| [`sync`](#sync) | Mutex / Semaphore / Atomic / WaitGroup / Once |
| [`testing`](#testing) | 用户项目单元测试（`nsoar test --unit`） |
| [`net`](#net) | TCP 监听与连接 |
| [`http`](#http) | HTTP/1.1 客户端（纯 Nsoar，基于 `net`） |
| [`json`](#json) | JSON 解析与序列化（递归 `Value` 枚举） |
| [`regexp`](#regexp) | 正则表达式（编译为 NFA 指令数组） |
| [`hash`](#hash) / [`hex`](#hex) | SHA-256（原始 32 字节 + hex）/ 十六进制编解码 |
| [`crypto`](#crypto) | HMAC-SHA256、常量时间比较、OS 安全随机 |
| [`compress`](#compress) | gzip 压缩/解压（输出上限、CRC32/ISIZE 校验） |
| [`base64`](#base64) | RFC 4648 base64（标准 / URL 安全，带/不带填充） |

> `crypto` 已提供 HMAC/CSPRNG/常量时间比较（AES 仍须平台后端）；
> `compress` 已提供 gzip（解压带输出上限）。zip 尚未实现，新增前必须遵守 `docs/开发流程/加密与压缩安全边界.md`（平台后端、测试向量、
> 解压上限与 zip 路径安全等约束）。
| [`big`](#big) | 任意精度十进制整数 |
| [`builtins`](#builtins) | 字符串/整数底层内置函数 |
| [`tls`](#tls) | TLS 桥接（openssl s_client，外部依赖） |

> 约定：**变更型函数（排序、原地修改）按所有权转移调用**——把变量传入后
> 该变量不可再使用，使用返回值即可。只读函数（`len`、查找、Map 等）借用参数，
> 调用后变量仍可用。

---

## fmt

```nsr
interface Display {
    fn toString(self) : string
}
```

| 函数 | 说明 |
|---|---|
| `fmt.Println(x)` | 输出并换行（要求 `x` 实现 `Display`） |
| `fmt.Print(x)` | 输出不换行 |
| `fmt.ToString(x)` | 转为字符串 |
| `fmt.ToStringPrec(x, prec) : string` | 浮点按 `prec` 位有效数字格式化（1–17，`%g` 语义） |
| `fmt.Sprintf(format, a)` | 把 `format` 中首个 `{}` 替换为 `a` |
| `fmt.Sprintf2(format, a, b)` | 替换前两个 `{}` |
| `fmt.Sprintf3(format, a, b, c)` | 替换前三个 `{}` |
| `fmt.ToHex(n)` / `ToHexUpper(n)` | 十六进制（小写/大写，无前缀） |
| `fmt.ToHexPad(n, width)` | 十六进制左补零到 `width` 位 |
| `fmt.ToBin(n)` / `ToBinPad(n, width)` | 二进制（可选补零） |
| `fmt.ToOct(n)` | 八进制 |
| `fmt.ToDecPad(n, width)` | 十进制左补零（`0004`） |

- 内置类型（整数、浮点、`bool`、`string`）自动实现 `Display`。
- 用户结构体需要 `impl 类型 : fmt.Display` 才能打印（见
  [../01_语法/17_interface.md](../01_语法/17_interface.md)）。
- 没有变参：占位符个数由 `Sprintf`/`Sprintf2`/`Sprintf3` 决定。

```nsr
struct Item {
    name string
    count i64
}

impl Item : fmt.Display {
    fn self toString() : string {
        r> fmt.Sprintf2("{}x{}", self.name, self.count)
    }
}

fn main() {
    val it := Item { name: "box", count: 3 }
    fmt.Println(it)                 // boxx3
    fmt.Println(fmt.ToString(it))
}
```

---

## io

| 函数 | 说明 |
|---|---|
| `io.Print(msg)` / `io.Println(msg)` | 输出字符串到 **stdout**（不换行 / 换行） |
| `io.Eprint(msg)` / `io.Eprintln(msg)` | 输出到 **stderr**（D314）：诊断、进度、错误必须走这里 |
| `io.ReadLine() : string` | 读取一行（不含换行符，EOF 返回空串） |
| `io.ReadInt() : i64` | 读取一个整数 |
| `io.ReadFloat() : f64` | 读取一个浮点数 |
| `io.ReadAll() : string` | 读到 EOF 的全部输入 |
| `io.BufReader.NewReader(f)` | 缓冲读取器：`Read(n)` / `ReadLine()` / `ReadAll()` |
| `io.BufWriter.NewWriter(f)` | 缓冲写入器：`Write(s)` / `Push(s)` / `Flush()`（drop 自动 flush） |
| `io.ReadFull(f, n) : (string, bool)` | 精确读 n 字节；短读 `ok=false`，不把短读当成功 |
| `io.WriteAll(f, data) : bool` | 短写重试直到全部写入 |
| `io.Copy(dst, src) : i64` | 64KB 分块复制文件到 EOF，返回写入字节数 |

```nsr
val line := io.ReadLine()
val all := io.ReadAll()
```

### 文件流 `io.File`

`io.File` 是**引用计数**的运行时文件句柄（`[refs][FILE*]`），底层使用 libc
stdio；作用域结束自动 `drop`（引用 -1），显式 `Close()` 也安全可重复。
跨任务传递写 `.clone()`。

| API | 说明 |
|---|---|
| `io.File.Open(path) : File` | 只读二进制（`rb`）；失败 `Valid()==false` |
| `io.File.Create(path) : File` | 创建/截断（`wb`） |
| `io.File.Append(path) : File` | 追加（`ab`） |
| `io.File.OpenMode(path, mode) : File` | 显式 C 模式（`r+b` 等） |
| `File.Valid() : bool` | 句柄有效 |
| `File.Read(max) : string` | 最多 `max` 字节；EOF/错误返回空串 |
| `File.ReadLine() : string` | 读一行（去掉行尾 CR/LF） |
| `File.Write(data) : i64` | 返回实际写入字节数 |
| `File.Seek(offset, whence) : bool` | `whence`：0=起点 1=当前 2=末尾 |
| `File.Tell() : i64` / `Flush() : bool` | 偏移 / 刷新 |
| `File.Eof() : bool` / `Error() : bool` | 状态 |
| `File.Close()` / `drop` | 释放一个引用（幂等） |

```nsr
val mut f := io.File.Create("out.txt")
f.Write("hello\n")
f.Flush()
val mut r := io.File.Open("out.txt")
fmt.Println(r.ReadLine())
```

---

## os

### 文件

| 函数 | 说明 |
|---|---|
| `os.ReadFile(path) : string` | 读整个文件（失败返回空串） |
| `os.WriteFile(path, content) : bool` | 覆盖写入 |
| `os.AppendFile(path, content) : bool` | 追加 |
| `os.FileExists(path) : bool` | 路径是否存在（文件或目录） |
| `os.IsFile(path) : bool` | 是否普通文件（存在且不是目录） |
| `os.FileSize(path) : i64` | 字节数（失败 -1） |
| `os.FileModTimeMs(path) : i64` | 最后修改时间毫秒（秒级精度；失败 -1） |
| `os.FileMode(path) : i64` | 权限位（POSIX rwx；Windows 目录 0755、文件 0644/0444；失败 -1） |
| `os.Stat(path) : FileInfo` | 统一元信息：`exists/isDir/isFile/size/modTimeMs/mode`（目录 size=-1） |
| `os.RemoveFile(path) : bool` | 删除文件 |
| `os.CopyFile(from, to) : bool` | 复制（覆盖目标） |
| `os.RenameFile(from, to) : bool` | 重命名/移动 |

### 目录

| 函数 | 说明 |
|---|---|
| `os.IsDir(path) : bool` | 是否目录 |
| `os.Mkdir(path) : bool` | 创建目录（已存在视为成功） |
| `os.MkdirAll(path) : bool` | 逐级创建 |
| `os.RemoveDir(path) : bool` | 删除**空**目录 |
| `os.RemoveAll(path) : bool` | 递归删除文件或目录（路径不存在也视为成功） |
| `os.ListDir(path) : []string` | 目录条目（不含 `.`/`..`，不可读返回空数组） |

### 路径与环境

| 函数 | 说明 |
|---|---|
| `os.PathJoin(a, b) : string` | 拼接路径（必要时补 `/`） |
| `os.PathBase(path) : string` | 最后一段（`a/b/c.txt` → `c.txt`） |
| `os.PathDir(path) : string` | 所在目录（`a/b/c.txt` → `a/b`） |
| `os.PathExt(path) : string` | 扩展名（含点） |
| `os.IsAbs(path) : bool` | 是否绝对路径（/、 或盘符） |
| `os.Clean(path) : string` | 词法规范化（折叠分隔符/`.`/`..`，绝对路径不越根） |
| `os.Abs(path) : string` | 绝对路径（相对路径拼当前目录后 Clean） |
| `os.CurrentDir() : string` | 当前工作目录 |
| `os.Getenv(name) : string` | 环境变量（不存在返回空串） |
| `os.Setenv(name, value) : bool` | 设置环境变量 |

### 进程

| 函数 | 说明 |
|---|---|
| `os.ArgCount() : i64` | 参数个数（含程序名） |
| `os.Arg(i) : string` | 第 i 个参数（越界返回空串） |
| `os.Argv() : []string` | 完整参数数组（含程序名），配合 `std/flag` |
| `os.Exit(code)` | 结束进程 |
| `os.StartProcess(cmd) : Process` | 启动子进程（shell 语义；stdin/stdout/stderr 管道） |
| `os.StartProcessArgv(exe, args) : Process` | 不经 shell 启动（argv 数组，args 不含 argv[0]） |
| `Process.Write(data) : i64` / `CloseStdin()` | 写子进程 stdin（**挂起**，需 `!`）/ 关闭 |
| `Process.Read(max)` / `ReadErr(max) : string` | 读 stdout / stderr（**挂起**，需 `!`；空串 EOF） |
| `Process.Wait() : i64` / `Kill()` / `Free()` | 退出码 / 强杀 / 释放 |

管道读写是挂起 I/O（交给 I/O 线程池，任务不占住 worker），调用需写 `!`。
仍应先循环读 stdout/stderr 再 `Wait`，否则子进程写满管道会死锁。
`Process` 不提供 `clone`，跨任务使用需调用方自行同步。

```nsr
fn main() {
    val dir := "__data"
    os.MkdirAll(dir)
    os.WriteFile(os.PathJoin(dir, "log.txt"), "hello\n")
    fmt.Println(os.ReadFile(os.PathJoin(dir, "log.txt")))
    os.RemoveFile(os.PathJoin(dir, "log.txt"))
    os.RemoveDir(dir)
}
```

---

## url

| 函数 | 说明 |
|---|---|
| `url.QueryEscape(s) : string` | form 编码：空格 `+`，其余非保留字节 `%XX` |
| `url.QueryUnescape(s) : (string, bool)` | 解码 `+` / `%XX`；非法转义 `ok=false` |
| `url.PathEscape(s) : string` | 路径段编码：空格 `%20`，`+` 原样保留 |
| `url.PathUnescape(s) : (string, bool)` | 解码 `%XX`；`+` 原样保留 |

按原始字节处理，不校验 UTF-8（与 Go 一致）。

## mime

| 函数 | 说明 |
|---|---|
| `mime.TypeByExt(ext) : string` | 扩展名 → Content-Type；未知返回空串；大小写/前导点不敏感 |
| `mime.Extension(kind) : string` | Content-Type → 规范扩展名；忽略 `charset` 参数 |

`http.ServeFile` / `ServeFileTLS` 已改用 `mime.TypeByExt`，覆盖 html/css/js/json/svg/图片/音视频/字体/压缩包等 38 类。

---

## strlib

| 函数 | 说明 |
|---|---|
| `strlib.Len(s) : i64` | 字节长度 |
| `strlib.At(s, i) : string` | 第 i 个字节（单字符字符串） |
| `strlib.ByteAt(s, i) : i64` | 第 i 个字节的值（0–255；越界 panic） |
| `strlib.SubStr(s, start, len) : string` | 子串 |
| `strlib.Index(s, sub) : i64` | 首次出现位置（未找到 -1） |
| `strlib.LastIndex` / `IndexByte` / `LastIndexByte` | 反向查找 / 字节查找 |
| `strlib.Compare(a, b) : i64` | -1 / 0 / 1 |
| `strlib.Equal(a, b) : bool` | 相等 |
| `strlib.Contains(s, sub) : bool` | 包含 |
| `strlib.StartsWith(s, prefix)` / `EndsWith(s, suffix) : bool` | 前后缀 |
| `strlib.ToLower(s)` / `ToUpper(s) : string` | 大小写（**仅 ASCII**：非 ASCII 字节原样保留，`"café"` → `"CAFé"`；全量 Unicode 大小写映射不做） |
| `strlib.Trim(s) : string` | 去除首尾 Unicode 空白（含全角空格/NBSP/U+2000–200A 等） |
| `strlib.TrimSpace(s) : string` | 去首尾空白（等价 `Trim`） |
| `strlib.TrimLeft(s, cutset)` / `TrimRight(s, cutset) : string` | 去开头/末尾属于 `cutset` 的字节 |
| `strlib.ContainsAny(s, chars) : bool` | 是否含 `chars` 中任意字节 |
| `strlib.TrimPrefix` / `TrimSuffix` | 去前缀/后缀 |
| `strlib.NewBuilder() : Builder` | **增量拼接**（D310）。`Push(s)` 追加、`Build()` / `BuildSep(sep)` 拼成串、`Len()` / `Size()` / `Reset()` |
| `strlib.Split(s, sep) : []string` | 切分（`sep` 为空按字节；保留空片段） |
| `strlib.SplitN(s, sep, n) : []string` | 最多切 `n` 段 |
| `strlib.SplitAfter(s, sep)` / `SplitAfterN(s, sep, n)` | 分隔符保留在子串末尾（可限段数） |
| `strlib.Join(arr, sep) : string` | 连接 |
| `strlib.Replace(s, old, new) : string` | 全部替换 |
| `strlib.ReplaceFirst(s, old, new) : string` | 只替换首个 |
| `strlib.ReplaceAll(s, old, new) : string` | 全部替换（等价 `Replace`） |
| `strlib.ToInt(s) : i64` | 严格整串解析（非法 0） |
| `strlib.ToFloat(s) : f64` | 严格整串解析（非法 0） |
| `strlib.RuneCount` / `RuneAt` / `FromRune` | UTF-8 码点级操作 |
| `strlib.SplitRunes(s) : []string` | 按码点切分（非法字节按单字节保留） |
| `strlib.CountRune` / `IndexRune` / `ContainsRune` | 码点计数/首次字节下标/包含 |
| `strlib.ReverseRunes(s) : string` | 按码点反转 |
| `strlib.TrimLeftSpace` / `TrimRightSpace` | 去开头/末尾 Unicode 空白 |

> **字符串拼接的复杂度陷阱（D310）**：`s = s + x` 每次都分配并拷贝整个前缀，
> 循环里是 **O(n²)**——10 万次拼接实测 **81 秒**。同一工作量用
> `strlib.Builder`（内部 `[]string` + 一次 `Join`）是 **15ms**，差 5400 倍。
> 任何「循环里不断追加」的场景（代码生成、序列化、日志）都应该用 Builder：

```nsr
val mut sb := strlib.NewBuilder()
for i < n
{
    sb.Push("define i64 @f")
    sb.Push(fmt.ToString(i))
    sb.Push("(i64 %a) {\n")
}
val text := sb.Build()
```

用例 `stdlib/23_string_builder`。

---

## math

| 函数 | 说明 |
|---|---|
| `math.Abs(x) : i64` | 绝对值 |
| `math.Min(a, b)` / `math.Max(a, b) : i64` | 最小/最大 |
| `math.Pow(base, exp) : f64` | 幂 |
| `math.Sqrt(x) : f64` | 平方根 |
| `math.Floor(x)` / `math.Ceil(x)` / `math.Round(x) : f64` | 取整 |
| `math.Trunc(x) : f64` | 向零取整 |
| `math.Clamp(x, lo, hi) : f64` | 限制到 `[lo, hi]` |
| `math.NaN()` / `math.Inf(sign) : f64` | 构造 NaN / 无穷 |
| `math.IsNaN(x)` / `math.IsInf(x) : bool` | NaN / 无穷判定 |

---

## sort

| 函数 | 说明 |
|---|---|
| `sort.Ints(arr) : []i64` | 整数升序（原地） |
| `sort.Floats(arr) : []f64` | 浮点升序 |
| `sort.Strings(arr) : []string` | 字符串升序 |
| `sort.By(arr, less) : []T` | 泛型：`less(a, b)` 为真表示 `a` 在前 |
| `sort.SearchInts(arr, target) : i64` | 有序 `[]i64` 的 lower bound（首个 `>= target`；无则 `len`） |
| `sort.SearchT<T>(arr, x, cmp) : i64` | 泛型 lower bound：`cmp(a, b) < 0` 表示 `a` 在前 |

```nsr
val mut scores := []i64{3, 1, 2}
val sorted := sort.Ints(scores)          // scores 已转移，继续用 sorted

val words := []string{"bbb", "a", "cc"}
val byLen := sort.By(words, fn(a string, b string) : bool { r> a.len() < b.len() })
```

> 排序是变更型调用：实参变量所有权转移（见本章开头的约定）。

> **排序的复杂度约定**：`Ints` / `Floats` / `Strings` / `By` 全部是
> **O(n log n) 最坏情况**（introsort：三路快排 + 堆排序兜底），**不是**插入排序。
> 不需要任何前提条件（不要求近有序输入），也不要指望它在大数组上有
> 插入排序的「近有序 O(n)」特性——那条路只在长度 ≤ 12 的子区间内走。
>
> 规模增长比用于防止「复杂度退化」回归：用例 `stdlib/93_sort_scaling` 把同一
> 算法在 `n` 与 `4n` 上各跑一次，断言耗时比 < 4×log(4n)/log(n) 的量级上限；
> 若哪天有人把实现改回 O(n²)，这条断言会在 CI 直接失败。

```nsr
// 规模增长比断言：n 与 4n 的耗时比必须远小于 16（O(n²) 才会是 16）
fn scalingRatio(a []i64, b []i64) : f64
{
    val t1 := time.NowUs()
    val x := sort.Ints(a)
    val t2 := time.NowUs()
    val y := sort.Ints(b)
    val t3 := time.NowUs()
    // 两档共享 sink，防止结果被优化掉
    gSortSink = gSortSink + x.len() + y.len()
    val d1 := t2 - t1
    val d2 := t3 - t2
    if d1 <= 0
    {
        r> 0.0
    }
    r> f64(d2) / f64(d1)
}
```

---

## slices

| 函数 | 说明 |
|---|---|
| `slices.Contains(arr, x) : bool` | 包含（`[]i64`） |
| `slices.Index(arr, x) : i64` | 位置（未找到 -1） |
| `slices.Min(arr)` / `slices.Max(arr)` / `slices.Sum(arr) : i64` | 极值/求和。**`Min`/`Max` 要求非空**——空数组运行时 panic（与 `arr.pop()` 空数组一致）；`Sum([])` 返回 `0`（空和是良定义的） |
| `slices.Reverse(arr) : []i64` | 反转（`[]i64`） |
| `slices.Equal(a, b) : bool` | 逐元素相等 |
| `slices.Fill(arr, x)` | 全部填充 |
| `slices.Range(start, end) : []i64` | `[start, end)` 序列 |
| `slices.ReverseT<T>(arr) : []T` | 泛型反转 |
| `slices.ContainsT<T>(arr, x)` / `IndexT<T>` / `EqualT<T>` | 泛型版本 |
| `slices.CloneT<T>(arr) : []T` | 独立副本（借用 `arr`，不转移） |
| `slices.DeleteT<T>(arr, i) : []T` | 删除下标 i 的新数组（借用 `arr`；越界返回副本） |
| `slices.InsertT<T>(arr, i, x) : []T` | 在 i 插入 x 的新数组（借用 `arr`；i ∈ [0,len]） |

---

## collections

`[]i64` 专用版本：`ForEach`、`MapInt`、`FilterInt`、`ReduceInt`、`SomeInt`、
`EveryInt`、`ContainsInt`、`IndexOfInt`、`SumInt`。

泛型版本（任意元素类型）：

| 函数 | 说明 |
|---|---|
| `collections.Map<T, U>(arr, f) : []U` | 逐元素映射 |
| `collections.Filter<T>(arr, f) : []T` | 过滤 |
| `collections.Reduce<T, U>(arr, f, init) : U` | 归并（`f(acc, x)`） |
| `collections.ForEachT<T>(arr, f)` | 逐元素执行 |
| `collections.Some<T>(arr, f) : bool` | 存在满足 |
| `collections.Every<T>(arr, f) : bool` | 全部满足 |
| `collections.Contains<T>(arr, x) : bool` | 包含（元素需支持 `==`） |
| `collections.IndexOf<T>(arr, x) : i64` | 位置 |

```nsr
val nums := []i64{1, 2, 3}
val doubled := collections.Map(nums, fn(x i64) : i64 { r> x * 2 })
fmt.Println(collections.Reduce(doubled, fn(a i64, b i64) : i64 { r> a + b }, 0)) // 12
```

---

## time

| 函数 | 说明 |
|---|---|
| `time.NowMs() : i64` | 系统运行时长毫秒（单调；**不是** Unix epoch） |
| `time.UnixMs() : i64` | Unix epoch 墙钟毫秒（用于日历格式化） |
| `time.NowUs() : i64` | 微秒单调时钟 |
| `time.Sleep(ms)` | 休眠 |
| `time.Since(t0)` / `SinceMs(t0)` | 耗时（微秒 / 毫秒） |
| `time.Civil(ms)` | UTC 拆分 `(年, 月, 日, 时, 分, 秒)` |
| `time.FormatDate(ms)` | `YYYY-MM-DD`（UTC） |
| `time.FormatClock(ms)` | `HH:MM:SS`（UTC） |
| `time.Format(ms)` | `YYYY-MM-DD HH:MM:SS`（UTC） |
| `time.FormatRFC3339(ms)` | `YYYY-MM-DDTHH:MM:SSZ`（UTC） |
| `time.ParseDate("YYYY-MM-DD") : (i64, bool)` | 解析为 UTC 零点毫秒；非法/不存在的日期 `ok=false` |
| `time.ParseDateTime("YYYY-MM-DD HH:MM:SS") : (i64, bool)` | 解析 UTC 日期时间 |
| `time.ParseRFC3339("...") : (i64, bool)` | 解析 RFC3339：`Z` 或 `±HH:MM` 偏移 |
| `time.LocalOffsetMinutes() : i64` | 系统当前时区偏移（分钟，东为正；含夏令时） |
| `time.CivilInZone(ms, off)` | 按固定偏移拆分 `(年,月,日,时,分,秒)` |
| `time.FormatInZone(ms, off)` | `YYYY-MM-DD HH:MM:SS±HH:MM` |
| `time.FormatRFC3339InZone(ms, off)` | 带偏移的 RFC3339 |

`ParseDate` 与 `Civil`/`Format` 互为逆运算；公历换算使用 Howard Hinnant 的 400 年周期算法，负时间戳（1969 及更早）
按 UTC 正确回退；UTC 格式化不做本地时区转换。时区支持是**固定偏移**（调用方传入分钟数，或取系统当前偏移），不依赖 tzdata，也不处理历史时区规则。

`NowMs`/`NowUs` 是单调计时器（系统运行时长），不能当日期用；取当前日历时间请用
`time.UnixMs()` 再交给 `Civil`/`Format`/`FormatInZone`。`LocalOffsetMinutes()` 东为正
（UTC+8 返回 `480`），取不到时返回 0。

**IANA 时区**：`LoadZone("Asia/Shanghai")` 读取系统 zoneinfo（TZif v1/v2/v3/v4），
`ParseZone(data)` 直接解析字节；`z.OffsetAt(ms)` 返回该时刻偏移（分钟），
`FormatZone(ms, z)` / `FormatRFC3339Zone(ms, z)` 格式化。Windows 不自带 zoneinfo，
需设置 `NSOAR_TZDIR`/`TZDIR` 指向 zoneinfo 目录；偏移精确到分钟。


---

## log

分级日志写 **stderr**，带本地时间戳：

| 函数 | 说明 |
|---|---|
| `log.SetLevel(level)` / `Level()` | 级别：`LevelDebug`/`LevelInfo`/`LevelWarn`/`LevelError` |
| `log.Debug(msg)` / `Info` / `Warn` / `Error` | 低于当前级别的调用直接丢弃 |

## rand

纯 Nsoar 的 xorshift64* 伪随机数；**非密码学安全**。

| 函数 | 说明 |
|---|---|
| `rand.Rng.New(seed) : Rng` | 独立实例（可复现实验/并发） |
| `r.Int()` / `r.Intn(n)` | `[0, 2^63)` / `[0, n)` |
| `r.Float()` / `r.Bool()` | `[0,1)` / 布尔 |
| `rand.Seed(s)` / `rand.Int()` / `Intn` / `Float` / `Bool` | 包级默认实例（全局写入由编译器隐藏锁保护） |

## flag

命令行参数解析（纯 Nsoar，无反射）：

| 函数 | 说明 |
|---|---|
| `flag.Parse(argv) : Args` | 支持 `--k=v`、`--k v`、`-k v`、布尔开关 `--verbose`、`--` 终止符 |
| `a.Get(name)` / `a.Has(name)` | 字符串值 / 是否存在 |
| `a.Int(name, def)` / `a.Bool(name)` | 类型化读取（解析失败回落默认值） |
| `a.Pos(i)` / `a.PosCount()` | 位置参数 |

布尔开关若后面紧跟位置参数，请写成 `--verbose=true`（或把开关放在末尾），
否则 `-v value` 会按“开关带值”解释。

---

## sync

| 类型 | 构造 | 方法 |
|---|---|---|
| `Mutex` | `sync.Mutex.New()` | `Lock()` / `Unlock()` / `Free()` |
| `Semaphore` | `sync.Semaphore.New(n)` | `Acquire()` / `Release()` / `ReleaseAll()` |
| `Atomic` | `sync.Atomic.New(n)` | `Load()` / `Store(v)` / `Swap(v)` / `Cas(old, new)` / `FetchAdd(v)` / `Add(v)` |
| `WaitGroup` | `sync.WaitGroup.New()` | `Add(n)` / `Done()` / `Wait()` / `Count()` |
| `Once` | `sync.Once.New()` | `Do(fn())` |

句柄类型需要显式释放（`Free()`），或在作用域结束由 `drop` 自动释放；跨任务
传递需要 `.clone()`（详见 [../04_并发/README.md](../04_并发/README.md)）。

---

---

## testing

用户项目单元测试（配合 `nsoar test --unit <目录>`）：

| 函数 | 说明 |
|---|---|
| `testing.Begin(name)` / `Pass(name)` / `Fail(name)` | 由生成的入口调用，打印 `=== RUN` / `--- PASS|FAIL` |
| `testing.Finish() : i64` | 汇总并返回退出码（0 全过 / 1 有失败） |
| `testing.True(name, cond)` | 断言条件 |
| `testing.EqInt(name, got, want)` / `EqStr` / `NeInt` | 比较断言（失败打印期望与实际） |
| `testing.Contains(name, haystack, needle)` | 子串断言 |

测试函数签名固定为 `fn TestXxx() : bool`，写在 `*_test.nsr` 中；详见
`08_工具链/README.md §1.15`。测试文件只能调用导出（大写）符号。

## net

| API | 说明 |
|---|---|
| `net.Listen(port) : Listener` | 监听端口 |
| `net.Connect(host, port) : Conn` | 建立连接 |
| `Listener.Accept() : Conn` | 接受连接 |
| `Listener.Port() : i64` / `Close()` | 端口 / 关闭 |
| `Conn.Read(max) : string` | 最多读 `max` 字节 |
| `Conn.Write(data) : i64` / `WriteLine(data) : i64` | 写 |
| `Conn.SetReadTimeout(ms)` / `SetWriteTimeout(ms)` / `TimedOut()` | 超时 |
| `Conn.Valid() : bool` / `Close()` | 状态 / 关闭 |
| `net.ListenUDP(port) : Udp` | 绑定 UDP 端口（0 = 内核分配） |
| `net.ListenUDPOn(host, port) : Udp` | 绑定指定 IPv4 本地地址 |
| `Udp.SetBroadcast(on) : bool` | 开启/关闭 SO_BROADCAST |
| `Udp.SendTo(host, port, data) : i64` | 发送数据报（挂起；返回字节数，<0 失败） |
| `Udp.ReadFrom(max) : (string, bool)` | 接收数据报；`ok=false` 为超时/错误 |
| `Udp.PeerAddr()` / `PeerPort()` | 最近数据报对端 IPv4 / 端口 |
| `Udp.SetReadTimeout(ms)` / `TimedOut()` / `Port()` | 超时 / 端口 |

`Conn` / `Listener` / `Udp` 是带析构的句柄：作用域结束自动关闭；跨任务传递需 `.clone()`。

协议边界：`net` 提供 TCP 与 UDP（IPv4；`recvfrom` 在 I/O 线程池阻塞，
带超时用 `select`；支持指定本地地址绑定与 SO_BROADCAST）；无 IPv6 UDP、
无 `recvfrom` 零长度数据报区分。TLS 见 `tls` 包。

---

## http

纯 Nsoar 的 HTTP/1.1 **客户端 + 服务端原语**，依赖 `net`、`tls`、`strlib`。

| API | 说明 |
|---|---|
| `http.Get(url) : (Response, string)` | GET；第二个返回值为错误串（空 = 成功） |
| `http.Post(url, body, contentType)` | POST |
| `http.Do(method, url, headers map[string]string, body)` | 任意方法/自定义首部 |
| `http.DoTimeout(..., timeoutMs)` | 同 Do，响应读超时（0 = 不超时） |
| `http.GetTimeout(url, timeoutMs)` | 带读超时的 GET |
| `http.PostTimeout(url, body, contentType, timeoutMs)` | 带读超时的 POST（http/https 均生效） |
| `http.DoInsecure(/*同上*/)` / `GetInsecure(url)` / `PostInsecure(...)` | https 跳过证书验证（自签/内网原型） |
| `http.ReadRequest(conn, maxBody) : (Request, bool)` | 服务端读取请求（头 + Content-Length 正文） |
| `http.WriteResponse(conn, resp)` | 服务端写响应（自动 Content-Length/Connection: close） |
| `http.NewResponse(status, body)` / `SetHeader(resp, k, v)` | 构造响应 / 设置首部 |
| `http.ServeFile(conn, path)` | 读文件并写出（扩展名 Content-Type；缺失 404） |
| `http.ReadRequestTLS(conn, maxBody)` / `WriteResponseTLS(conn, resp)` / `ServeFileTLS(conn, path)` | TLS 连接上的同一组服务端原语（HTTPS） |
| `http.ServerConn.New(c)` | 可复用连接：`ReadRequest` / `WriteResponse` / `KeepAlive` / `Close` |
| `http.ServerConn.NewTLS(c)` | 同上，用于已握手的 TLS 连接（HTTPS keep-alive） |
| `Response.Status() : i64` | 状态码（0 = 建立响应前失败） |
| `Response.OK() : bool` | 2xx |
| `Response.Reason()` / `Version()` | 原因短语 / 协议版本 |
| `Response.Header(name) : string` | 首部（大小写不敏感） |
| `Response.Body() : string` | 正文（已按 Content-Length/chunked 解码） |

调用含挂起 I/O，**必须写 `!`**：

```nsr
val resp, err := http.Get("http://127.0.0.1:8080/api/ping")!
if err == "" {
    fmt.Println(fmt.ToString(resp.Status()) + " " + resp.Body())
}
```

支持：`http://` URL（含 `host:port`、`[IPv6]:port`、路径与查询）、任意方法、
Content-Length 与 `Transfer-Encoding: chunked`、64MB 响应上限、`Connection: close`。
畸形状态行/状态码、非法或短于声明的 Content-Length、畸形 chunked 均返回错误，
不会静默产出错误 Response；`GetTimeout/PostTimeout/DoTimeout` 提供响应读超时，超时返回 `"读超时"`。
服务端提供 `ReadRequest/WriteResponse` 与 `ServerConn` 原语（纯 Nsoar）；处理函数由调用方自己写，
因此不提供 handler 回调式 Serve。`ServerConn` 支持 keep-alive 与 chunked 请求体；
单次 `ReadRequest` 支持 Content-Length 请求体。
支持 `http://` 与 `https://`（平台 TLS，`Get` 验证证书；自签用 `*Insecure` 变体）。
自动跟随最多 5 次重定向（301/302 + POST 与 303 改为 GET；307/308 保持方法与正文）。
连接复用：`http.DialKeepAlive(base, insecure)` 返回连接 id，
`http.KeepAliveGet/KeepAliveRoundTrip` 在同一 TCP/TLS 连接上串行复用；
`http.KeepAliveClose` 关闭。代理：`http://` 支持 absolute-form（环境变量
`HTTP_PROXY` 或 `DialKeepAliveVia` 显式传入）；HTTPS 代理需要 CONNECT（暂不支持）。
仍不支持：HTTP/2、代理认证、连接池/并发复用；跨域重定向会保留调用方首部。

---

## json

纯 Nsoar 的 JSON 解析与序列化。`Value` 是递归枚举：

```nsr
enum Value {
    Null
    Bool(b bool)
    Num(n f64)
    Int(i i64)
    Uint(u u64)
    Str(s string)
    Arr(items []Value)
    Obj(fields map[string]Value)
}
```

| API | 说明 |
|---|---|
| `json.Parse(text) : (Value, bool)` | 解析；失败返回 `(Value.Null, false)` |
| `json.Stringify(v) : string` | 紧凑 JSON（对象键顺序不保证） |
| `Value.AsInt() : (i64, bool)` | 取整数值（Int/Uint 在 i64 内；Num 须为整数值） |
| `Value.AsFloat() : (f64, bool)` / `Value.IsNumber() : bool` | 取浮点值 / 是否数字 |
| `json.AsInt(v)` / `AsFloat(v)` / `IsNumber(v)` | 包级别名，等价于上述方法 |
| `json.AsFloat(v) : (f64, bool)` | 取浮点值 |
| `json.IsNumber(v) : bool` | 是否 Num/Int/Uint |

支持对象/数组/字符串转义/`\uXXXX`（含 UTF-16 代理对→UTF-8）/数字/布尔/null；
拒绝尾随垃圾与畸形输入；对象重复键以后出现者为准。嵌套深度上限：解析 512 层、序列化 1024 层（超过解析返回 `false`，序列化输出 `null`）。整数按 `Int(i64)`/`Uint(u64)` 精确保留（>2^53 不丢精度）；
小数/指数为 `Num(f64)`，按最短往返输出；超出 u64 的整数退回 `f64`（任意精度请用字符串）。
NaN/Inf 输出 `null`。

```nsr
val v, ok := json.Parse("{\"n\": 42, \"xs\": [1, 2]}")
if ok {
    fmt.Println(json.Stringify(v))
}
```

---

## regexp

编译为 NFA 指令数组，纯 Nsoar 解释执行。

| API | 说明 |
|---|---|
| `regexp.Compile(pat) : ([]Inst, []CharClass, string)` | 编译；`err` 非空表示模式非法 |
| `regexp.MatchString(prog, classes, text) : bool` | 是否匹配任意子串 |
| `regexp.FindString(prog, classes, text) : (string, bool)` | 首个匹配（贪心最长） |
| `regexp.FindStringSubmatch(prog, classes, text) : []string` | 整体匹配 + 捕获组；未参与匹配的组为空串 |

支持：字面量、`.`、字符类、`* + ? {n,m}`、分组与捕获 `(...)`、非捕获 `(?:...)`、
选择 `|`、锚点 `^ $`、`(?m)`、`(?i)` 与行内标志组。
不支持：命名捕获 `(?P<name>...)`、`\p{...}`、lookahead（与 RE2 一致）。

---

## hash

| 函数 | 说明 |
|---|---|
| `hash.Sha256(data) : string` | 32 字节原始 SHA-256（二进制安全，可含 NUL） |
| `hash.Sha256Hex(data) : string` | `sha256:<64 位小写 hex>` |

## crypto

安全边界见 `docs/开发流程/加密与压缩安全边界.md`。

| 函数 | 说明 |
|---|---|
| `crypto.HmacSha256(key, msg) : string` | 32 字节 HMAC-SHA256（RFC 2104） |
| `crypto.HmacSha256Hex(key, msg) : string` | 小写 hex HMAC |
| `crypto.EqualConstantTime(a, b) : bool` | 恒定时间比较（MAC/标签） |
| `crypto.RandomBytes(n) : string` | OS CSPRNG（Windows RtlGenRandom / `/dev/urandom`） |
| `crypto.Available() : bool` | 本平台是否有 CSPRNG 后端 |
| `crypto.AesGcmEncrypt(key, nonce, aad, pt) : string !AesError` | AES-GCM（16/24/32 字节 key，12 字节 nonce）；返回 ct || tag(16) |
| `crypto.AesGcmDecrypt(key, nonce, aad, blob) : string !AesError` | 校验 tag；失败 `AuthFailed` |
| `crypto.AesGcmAvailable() : bool` | 平台后端（BCrypt / OpenSSL）是否可用 |
| `crypto.ChaCha20Poly1305Encrypt(key, nonce, aad, pt) : string !AesError` | RFC 8439；key 32、nonce 12；返回 ct || tag(16) |
| `crypto.ChaCha20Poly1305Decrypt(key, nonce, aad, blob) : string !AesError` | 校验 tag |
| `crypto.ChaCha20Poly1305Available() : bool` | 恒为 true：平台后端缺失时由纯 Nsoar 实现顶上（见下方 §ChaCha20 说明） |
| `crypto.ChaCha20Poly1305Backend() : bool` | 诊断用：当前是否走平台后端（false = 纯 Nsoar 路径），不参与安全判定 |
| `crypto.RsaPssSign(privPem, msg) : string !AesError` | RSA-PSS-SHA256（salt=32）；PEM 支持 PKCS#1 `RSA PRIVATE KEY` 与 PKCS#8 `PRIVATE KEY` |
| `crypto.RsaPssVerify(pubPem, msg, sig) : bool !AesError` | 公钥支持 SPKI `PUBLIC KEY`；`AesError.BadKey` 表示密钥非法 |
| `crypto.RsaPssAvailable() : bool` | 平台后端（BCrypt / OpenSSL）是否可用 |
| `crypto.EcdsaP256Sign(privPem, msg) : string !AesError` | ECDSA P-256 + SHA-256；返回 64 字节 P1363 `r||s`；PEM 支持 SEC1 `EC PRIVATE KEY` 与 PKCS#8 `PRIVATE KEY` |
| `crypto.EcdsaP256Verify(pubPem, msg, sig) : bool !AesError` | 公钥支持 SPKI `PUBLIC KEY`；签名必须为 64 字节 `r||s` |
| `crypto.EcdsaP256Available() : bool` | ECDSA P-256 后端是否可用 |

DER 解析在 Nsoar 完成，平台后端只接收原始分量/DER。Ed25519 尚未提供。
`std/rand` 是非安全 PRNG，不能用于密钥、nonce、令牌；TLS 仍由 `std/tls` 提供。

### ChaCha20-Poly1305 的纯 Nsoar 回落

平台后端（Windows BCrypt / macOS·iOS Security / POSIX OpenSSL EVP）可用时走后端；
**不可用时**由 `std/crypto` 内的纯 Nsoar 实现顶上——静态 musl 产物（Android NDK、
HarmonyOS、`linux-musl-*`）没有动态装载器，`dlopen libcrypto` 必然失败，
这条回落让 ChaCha20-Poly1305 在这些平台上依然可用，且输出与后端**逐字节一致**
（RFC 8439 向量双路径校验）。

两条路径共用同一 API 契约，因此 `ChaCha20Poly1305Available()` 恒为 `true`；
要判断当前走哪条用 `ChaCha20Poly1305Backend()`（仅诊断）。

为什么纯实现符合安全边界：ChaCha20 是纯 ARX、Poly1305 用 26 位分段 + 掩码选择，
都没有秘密相关的分支或查表，标签比较走 `EqualConstantTime`——与 HMAC-SHA256
同属「结构上无秘密分支」的算法，不涉及禁止的表驱动 AES。详情见
`docs/开发流程/加密与压缩安全边界.md` §2.3.2。

> AES-GCM / RSA-PSS / ECDSA 仍只有平台后端，静态 musl 上如实报告不可用。

## compress

| 函数 | 说明 |
|---|---|
| `compress.Compress(data) : string` | gzip 压缩（固定 Huffman + LZ77） |
| `compress.Decompress(data, maxBytes) : string !GzipError` | 解压；超过 `maxBytes` 返回 `GzipError.TooLarge`，校验 CRC32/ISIZE；错误：`BadHeader`/`BadData`/`TooLarge`/`Checksum` |

解压必须给输出上限（防压缩炸弹）。DEFLATE、CRC32、gzip 头尾与 zip
中央目录都是纯 Nsoar 实现（运行时只提供内存原语）。

### zip（只读）

| 函数 | 说明 |
|---|---|
| `compress.ZipCount(data) : i64 !ZipError` | 中央目录条目数（上限 10000） |
| `compress.ZipNameAt(data, i) : string !ZipError` | 第 i 个条目名 |
| `compress.ZipSafeName(name) : bool` | 拒绝 `..` 段、绝对路径、盘符、反斜杠 |
| `compress.ZipExtract(data, name, maxBytes) : string !ZipError` | 解压条目；名称不安全返回 `UnsafePath`，上限/CRC 校验 |

**流式解压**：`GzipReader.New(maxTotal)` + `Feed(chunk)` + `Read(max)` + `Finish()`；
内部是可恢复状态机，只保留 32KB 解压历史窗口与未消费输入。
`Err()`：0 正常、2 数据错误、3 超上限、4 CRC/ISIZE 失败。

`ZipEntries(data) : []ZipEntry !ZipError` 返回完整元数据（name/method/crc/
sizes/localOffset）；含堆字段的结构体数组已由 S8 唯一所有者证明支持。

**zip 写入**：`ZipCreate(files) : string`，`ZipFile { name, data }`；
自动选择 stored/deflate 并写中央目录。

**流式压缩**：`GzipWriter.New()` + `Write(chunk)` + `Finish() : string`，
每次 Write 产出非最终块，仅保留 32KB 历史窗口。

支持 Zip64（读取：EOCD locator、Zip64 EOCD、扩展字段）；
不支持加密条目。写入仍按 32 位尺寸（>4GB 需后续扩展）。

---

## hex

| 函数 | 说明 |
|---|---|
| `hex.Encode(data) : string` | 小写十六进制 |
| `hex.EncodeUpper(data) : string` | 大写十六进制 |
| `hex.Decode(s) : (string, bool)` | 解码为原始字节串；非法字符/奇数长度返回 `ok=false` |

`Decode` 按原始字节写入（`"fafb"` → 0xFA 0xFB），不是 UTF-8 码点编码。

---

## base64

RFC 4648 编解码（纯 Nsoar）。

| 函数 | 说明 |
|---|---|
| `base64.Encode(s) : string` | 标准字母表（`+/`），带 `=` 填充 |
| `base64.EncodeRaw(s) : string` | 标准字母表，不带填充 |
| `base64.EncodeURL(s) : string` | URL 安全字母表（`-_`），带填充 |
| `base64.EncodeURLRaw(s) : string` | URL 安全字母表，不带填充 |
| `base64.Decode(s) : (string, bool)` | 标准 + 填充；严格校验 |
| `base64.DecodeRaw(s) : (string, bool)` | 标准、无填充 |
| `base64.DecodeURL(s) : (string, bool)` | URL 安全 + 填充 |
| `base64.DecodeURLRaw(s) : (string, bool)` | URL 安全、无填充 |

解码严格：长度非法、字符非法、`=` 位置/数量错误、尾部非零比特
（非规范编码）都返回 `ok=false`。

```nsr
fmt.Println(base64.Encode("foobar"))       // Zm9vYmFy
val d, ok := base64.Decode("Zm9vYmFy")     // "foobar", true
```

---

## builtins

底层字符串/整数函数（一般直接用 `strlib` / `fmt`）：

`StringEq`、`StringCmp`、`StringAt`、`Substr`、`StringIndex`、`StringToInt`、
`IntToString`。

---

## tls

平台原生 TLS **客户端**：Windows 使用 SChannel（系统自带）；Linux/macOS
运行时 `dlopen` 加载 libssl/libcrypto（无需开发包头文件）。外部 `openssl`
命令不再是依赖（用例仍用它启动测试服务端）。

| API | 说明 |
|---|---|
| `tls.Available() : bool` | 当前平台是否具备 TLS 运行库 |
| `tls.Connect(host, port) : TLSConn` | 建立 TLS（host 用于 SNI）；验证链与主机名；挂起，需 `!` |
| `tls.ConnectInsecure(host, port) : TLSConn` | 同上但跳过证书验证（自签/内网） |
| `TLSConn.Valid() : bool` | 握手是否成功 |
| `TLSConn.Write(data) : i64` | 写明文（挂起，需 `!`）；返回字节数，-1 失败 |
| `TLSConn.Read(max) : string` | 读解密明文（挂起，需 `!`）；空串 = EOF/错误 |
| `TLSConn.LastError() : string` / `ReadErr(max)` | 最近一次失败原因（`ReadErr` 为兼容别名） |
| `TLSConn.SetReadTimeout(ms)` / `TimedOut()` | 读超时（0 = 不超时）/ 最近一次 Read 是否超时 |
| `tls.Listen(port, cert.pem, key.pem)` | /**POSIX** 服务端监听（Accept 需 `!`） |
| `tls.ListenPFX(port, cert.pfx, password)` | /**Windows** PKCS#12 服务端监听 |
| `TLSListener.Accept() : TLSConn` | 等待并完成服务端握手 |
| `TLSListener.Port()` / `Close()` / `drop` | 端口 / 关闭（幂等） |
| `TLSConn.Close()` / `Kill()` | 发送 close_notify 并关闭 / 立即关闭（均幂等） |

```nsr
val c := tls.Connect("example.com", 443)!
if c.Valid() {
    c.Write("GET / HTTP/1.0\r\nHost: example.com\r\nConnection: close\r\n\r\n")!
    val body := c.Read(65536)!
    c.Close()
} else {
    fmt.Println(c.LastError())
}
```

验证语义：`Connect` 使用系统信任根验证证书链，并在 Windows 上通过
`CERT_CHAIN_POLICY_SSL` 校验主机名（含 SAN/通配符）；失败返回
`Valid()==false`，原因见 `LastError`。自签证书必须使用 `ConnectInsecure`。

服务端：Windows 用 PKCS#12（`ListenPFX`），POSIX 用 PEM（`Listen`）；
`http.ServerConn.NewTLS` 支持 TLS keep-alive。Linux 需要系统安装
OpenSSL 运行库（`libssl.so.3` 等；老 glibc 可加 `NSOAR_CFLAGS=-ldl`）。

---

## 当前限制

- 没有变参：格式化与连接类函数用固定数量参数的变体（`Sprintf`/`Sprintf2`/`Sprintf3`）。
- `net` 提供 TCP 与 UDP 原型；`tls` 是平台原生客户端 + 服务端（Windows PKCS#12 / SChannel；POSIX PEM / OpenSSL），无 TLS 版 keep-alive `ServerConn`。
- **字节与码点两套 API**：`Len` / `At` / `SubStr` 按**字节**操作（下标是字节偏移）；
  UTF-8 码点级操作用 `RuneCount` / `RuneAt`（返回 `(码点, 下一字节位置)`）/
  `FromRune`（码点 → 字符串）。字符串本身不按码点切分，需要码点视图时显式用后者。
- `io` 提供标准流、引用计数 `io.File`，以及 `BufReader` / `BufWriter`（显式缓冲）。
- JSON 数字统一 `f64`；HTTP 客户端支持 https（平台 TLS，自签用 Insecure 变体）与自动重定向（≤5 次），不支持代理/连接复用/HTTP/2。
- 正则、哈希（`hash`/`hex`）、128 位大整数（`big`）、时间格式化、JSON、HTTP 均已提供。

## 符合性用例

`examples/test/conformance/stdlib/`：

| 用例 | 判定点 |
|---|---|
| `01_os_file_ops` | 目录创建/列举、文件读写、路径拼接、复制重命名、自清理 |
| `02_strlib_float` | `ToFloat` 整串解析与非法输入 |
| `03_collections_generic` | 泛型 Map/Filter/Reduce/IndexOf + `sort.By`（字符串与结构体） |
| `04_os_remove_all` | 递归删除多层目录、不存在路径的幂等成功 |
| `27_time_format` | UTC 公历换算、闰日、负时间戳、补零格式 |
| `28_json_parse_stringify` | 递归枚举往返、转义/Unicode/代理对、畸形输入拒绝 |
| `29_io_file_stream` | 文件流创建/写入/行读/定位/追加/重复关闭/自清理 |
| `30_http_client` | 进程内 TCP HTTP 服务端 + GET(Content-Length)/POST(chunked) |
| `31_base64` | RFC 4648 标准/URL 字母表、带/不带填充、严格错误拒绝 |
| `32_std_extra` | hex 大写字/二进制字节、sort 二分边界、slices Clone/Delete/Insert |
| `33_strlib_extra` | TrimSpace/Left/Right、ContainsAny、SplitAfter(N)、ReplaceAll |
| `34_time_parse` | ParseDate/DateTime/RFC3339 往返与非法日期拒绝 |
| `35_json_limits` | 嵌套深度上限、重复键覆盖、畸形输入拒绝 |
| `36_os_path` | Clean/IsAbs/Abs 路径规范化 |
| `37_math_float` | Trunc/Clamp/NaN/Inf 构造与判定 |
| `38_http_malformed` | 非法状态行/Content-Length/短正文/畸形 chunked 拒绝 |
| `39_strlib_rune` | UTF-8 码点切分/计数/查找/反转/左右空白 |
| `40_os_mtime` | FileModTimeMs 正数/缺失路径 -1、FileSize |
| `41_json_numbers` | 大整数/小数序列化精度 |
| `42_os_filetype` | IsFile/IsDir 文件与目录判定、缺失路径 |
| `43_os_stat` | Stat 统一元信息（文件/目录/缺失） |
| `44_json_float` | 浮点最短往返/指数形式 |
| `45_http_timeout` | GetTimeout 对不响应服务端快速返回错误 |
| `46_regexp_capture` | FindStringSubmatch 整体 + 捕获组、未参与组空串 |
| `47_http_server` | ReadRequest/WriteResponse：GET 路径、POST 正文、状态码 |
| `48_io_buf` | BufWriter/BufReader：缓冲写、ReadN/ReadLine/ReadAll/EOF |
| `49_http_serve_file` | ServeFile：Content-Type 与 404 |
| `50_http_keepalive` | ServerConn：keep-alive 双请求 + chunked 请求体 |
| `51_os_process` | StartProcess 读 stdout / 写 stdin / Wait 退出码 |
| `52_os_argv_mode` | StartProcessArgv 参数数组启动、FileMode/Stat.mode 一致 |
| `53_tls_bridge` | 平台原生 TLS：握手 + HTTPS 往返（自签，ConnectInsecure） |
| `56_tls_verify_reject` | Connect 默认验证拒绝自签证书，LastError 非空 |
| `57_http_https` | https:// 走平台 TLS；GetInsecure 成功、默认 Get 拒绝自签 |
| `58_tls_read_timeout` | TLS SetReadTimeout 快速返回空串并置 TimedOut |
| `59_http_redirect` | 302 + Location 自动跟随（≤5 次） |
| `60_tls_server_https` | tls.Listen/Accept 服务端握手 + ReadRequestTLS/WriteResponseTLS（外部 s_client 验对端） |
| `61_tls_keepalive` | ServerConn.NewTLS：一条 TLS 连接上两个 keep-alive 请求 |
| `62_io_readfull_copy` | ReadFull 短读检测、WriteAll、Copy 文件复制 |
| `63_url_encoding` | Query/Path 编解码、非法转义、非 ASCII 字节 |
| `64_mime` | TypeByExt/Extension：大小写、前导点、charset、未知类型 |
| `65_time_zone` | RFC3339 ±HH:MM 解析、格式化、LocalOffsetMinutes 范围 |
| `68_rand` | xorshift 可复现、Intn/Float、包级 Seed 重置 |
| `69_log` | 级别过滤（低于阈值不写 stderr） |
| `70_time_unix` | UnixMs 是 epoch 墙钟、本地偏移范围 |
| `71_flag` | `--k=v` / `--k v` / 布尔开关 / 位置参数 |
| `72_crypto_hmac` | RFC 4231 HMAC 向量、二进制安全 SHA-256、CSPRNG、常量时间比较 |
| `73_gzip` | 跨实现 gzip 解码、往返、解压上限、CRC 错误、二进制安全 |
| `74_zip` | 中央目录遍历、stored/deflate 条目、路径穿越拒绝、大小上限、CRC |
| `75_gzip_stream` | GzipReader 分块 Feed/Read、超上限与 CRC 错误 |
| `76_aes_gcm` | NIST AES-128/256-GCM 向量、解密、tag 篡改、非法 key/nonce、**空明文 + 非空 AAD**（OpenSSL EVP 的 AAD `outl` 复用缺陷回归） |
| `77_chacha20_poly1305` | RFC 8439 向量、解密、tag 篡改、非法 key |
| `92_chacha20_poly1305_pure` | 纯 Nsoar 回落路径：RFC 8439 向量、空明文/空 AAD/非 ASCII/跨块长明文/错 key/截断密文/篡改 tag（不带 skip_target，任何平台都跑） |
| `78_zip_entries` | ZipEntries 结构体数组、元数据、S8 出口释放证明 |
| `79_zip_write` | ZipCreate：local header、中央目录、EOCD、回读 |
| `80_gzip_writer` | GzipWriter 分块 Write/Finish、往返 |
| `81_timezone_tzif` | TZif v1 解析、偏移区间、格式化、TZDIR + LoadZone |
| `82_zip64` | Zip64 EOCD、扩展字段、条目元数据与解压 |
| `83_rsa_pss` | RSA-PSS 固定向量、PKCS#8/PKCS#1 私钥、SPKI 公钥、往返/篡改/非法密钥 |
| `84_ecdsa_p256` | ECDSA P-256 固定 P1363 签名、SEC1/PKCS#8 私钥、SPKI 公钥、往返/篡改 |
| `54_cross_pkg_method` | 主程序 `Conn` 与 `net.Conn` 同名时方法符号不冲突 |
| `55_os_process_concurrent` | 4 个并发任务各自读写子进程管道（挂起 I/O） |
| `93_sort_scaling` | 排序复杂度回归：同一算法在 `n` 与 `4n` 上各跑一次，断言耗时比远低于 O(n²) 的 16×（含 Ints/Floats/Strings/By/重复键的有序性校验） |
