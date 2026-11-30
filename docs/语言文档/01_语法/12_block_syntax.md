# 块语法

## 1. 定位

Nsoar 用**换行**分隔语句，不需要分号。代码块和表达式块统一遵循两条布局规则：

- **单行写法**：所有元素写在同一行，用 `,` 分隔。
- **多行写法**：每个元素独占一行，**用换行分隔、不写逗号**；
  开括号 `{` / `(` 的右边必须换行，闭括号 `}` / `)` 必须独占一行。

同一块内不能混用两种写法。函数体、`if` / `else` / `for` 与各类表达式块
两种写法都支持；`struct` / `impl` 定义**强制多行**。

## 2. 块类型总览

| 类别 | 块 | 单行 | 多行 |
|---|---|---|---|
| 代码块 | 函数体 `{}` | ✅ 整块单行（含空体 `{}`） | ✅ |
| 代码块 | `if` / `else` / `for` `{}` | ✅ 整块单行 | ✅ |
| 代码块 | `struct` 定义 `{}` | ❌ 编译错误 | ✅ 强制 |
| 代码块 | `impl` 定义 `{}` | ❌ 编译错误 | ✅ 强制 |
| 表达式块 | 结构体实例化 `{}` | ✅ 逗号分隔 | ✅ 换行分隔 |
| 表达式块 | Map 字面量 `{}` | ✅ 逗号分隔 | ✅ 换行分隔 |
| 表达式块 | 数组字面量 `[]` | ✅ 逗号分隔 | ✅ 换行分隔 |
| 表达式块 | `val` 块声明 `()` | ✅ 逗号分隔 | ✅ 换行分隔 |
| 表达式块 | 批量 `import ()` | ✅ 逗号分隔 | ✅ 换行分隔 |
| 表达式块 | 函数参数 `()` | ✅ 逗号分隔 | ✅ 换行分隔 |
| 表达式块 | 函数调用实参 `()` | ✅ 逗号分隔 | ✅ 换行分隔 |
| 表达式块 | 函数返回类型 `()` | ✅ 逗号分隔 | ✅ 换行分隔 |

## 3. 函数体（单行或多行）

函数体与 `if` / `for` 一样支持两种写法。

整块单行——适合只有一条 `r>` 的极简函数（接口实现等场景）：

```nsr
fn double(x i64) : i64 { r> x * 2 }

fn noop() {}
```

整块多行——`{` 的右边必须换行，`}` 必须独占一行：

```nsr
fn add(a i64, b i64) : i64
{
    r> a + b
}

fn noop_multi()
{
}
```

规范只要求 `{` 的**右边**换行，因此 `{` 可以留在签名行末：

```nsr
fn add(a i64, b i64) : i64 {
    r> a + b
}
```

同一块内不能混用：`{` 后接语句、`}` 另起一行是编译错误：

```nsr
fn bad() : i64 { r> 1
}    // 编译错误：函数体的 '{' 后必须换行
```

## 4. `if` / `else` / `for`（单行或多行）

整块单行是允许的：

```nsr
package main
import "fmt"

fn main()
{
    val x := 1
    if x == 1 { fmt.Println("one") }
    else { fmt.Println("other") }

    for x < 2 { break }
}
```

多行写法要求 `{` 后换行、`}` 独占一行：

```nsr
package main
import "fmt"

fn main()
{
    val mut x := 0
    if x == 0
    {
        fmt.Println("zero")
    }
    else
    {
        fmt.Println("other")
    }

    for x < 2
    {
        fmt.Println(x)
        x = x + 1
    }
}
```

一个块不能「开头在 `{` 同一行、结尾接在最后一条语句后面」地混写：

```nsr
fn main()
{
    if true { fmt.Println("a")
        fmt.Println("b") }    // 编译错误：if 块的 '{' 后必须换行
}
```

- 单行块必须整块在同一行：`if c { do() }`。
- 多行块从 `{` 的下一行开始，`}` 单独占一行，否则报告
  `if 块的 '{' 后必须换行` / `if 块的 '}' 必须独占一行`
  （`else`、`for` 使用各自的名字）。
- 与函数体一样，规则只约束 `{` 的**右边**：条件可以留在 `{` 左侧
  （`if c {` 后换行分支体合法）；`else` 与 `}` 之间可以换行、空格或紧贴
  （`} else {`、`}else{`、换行 `else {` 均合法）。

## 5. `struct` / `impl` 定义（仅多行）

`struct` 定义只能多行，每个字段独占一行，字段之间**不写逗号**：

```nsr
struct Point
{
    x i64
    y i64
}
```

单行定义与字段逗号都是编译错误：

```nsr
struct Bad { x i64 }    // 编译错误：struct 定义的 '{' 后必须换行
```

```nsr
struct Bad
{
    x i64,    // 编译错误：struct 定义的字段之间不能用逗号分隔
    y i64
}
```

`impl` 块同样只能多行：

```nsr
struct Point
{
    x i64
    y i64
}

impl Point
{
    fn New(x i64, y i64) : Point
    {
        r> Point { x: x, y: y }
    }

    fn self sum() : i64
    {
        r> self.x + self.y
    }
}
```

注意区分：**定义** `struct Point { ... }` 仅多行；**实例化**
`Point { x: 1, y: 2 }` 属于表达式块，单行和多行都支持（见下一节）。

与其他代码块一致，`{` 可以留在名字同一行（`struct Point {` / `impl Point {`
后换行，`}` 独占一行），只要求 `{` 的右边换行。

## 6. 表达式块的通用规则

### 6.1 单行

元素在同一行，用 `,` 分隔。

```nsr
package main
import "fmt"

struct Point
{
    x i64
    y i64
}

fn main()
{
    val p := Point { x: 1, y: 2 }
    val m := {"a": 1, "b": 2}
    val a := [1, 2, 3]
    fmt.Println(fmt.ToString(p.x + m["a"] + a.len()))
}
```

### 6.2 多行

开括号右边换行，每个元素独占一行，不写逗号，闭括号独占一行：

```nsr
package main
import "fmt"

struct Point
{
    x i64
    y i64
}

fn main()
{
    val p := Point
    {
        x: 1
        y: 2
    }
    val m := {
        "a": 1
        "b": 2
    }
    val a := [
        1
        2
        3
    ]
    fmt.Println(fmt.ToString(p.x + m["b"] + a.len()))
}
```

多行块里写了逗号是编译错误：

```nsr
struct Point
{
    x i64
    y i64
}

fn main()
{
    val p := Point
    {
        x: 1,    // 编译错误：多行结构体字面量的字段之间不能用逗号分隔
        y: 2
    }
}
```

### 6.3 `val` 块声明

```nsr
package main
import "fmt"

fn main()
{
    val (a := 1, b := 2)
    val mut (
        c := 3
        d := 4
    )
    c = c + d
    fmt.Println(fmt.ToString(a + b + c))
}
```

### 6.4 批量 `import`

单行用逗号：

```nsr
package main
import ("fmt", "strlib")

fn main()
{
    fmt.Println(fmt.ToString(strlib.Len("abc")))
}
```

多行用换行、不写逗号：

```nsr
package main
import (
    "fmt"
    "strlib"
)

fn main()
{
    fmt.Println(fmt.ToString(strlib.Len("abc")))
}
```

多行里写逗号是编译错误：

```nsr
import (
    "fmt",    // 编译错误：多行导入列表的导入项之间不能用逗号分隔
    "strlib"
)
```

### 6.5 函数参数与返回类型

参数列表单行用逗号；多行时每个参数独占一行：

```nsr
package main
import "fmt"

fn add(
    a i64
    b i64
) : (
    i64
    i64
)
{
    r> a + b, a - b
}

fn main()
{
    val sum, diff := add(1, 2)
    fmt.Println(fmt.ToString(sum + diff))
}
```

返回类型括号形式至少包含 2 个类型；单个返回值直接写 `: i64`，
`: (i64)` 与 `: ()` 都是编译错误（见 [14_multi_return.md](14_multi_return.md) §2）。

多行参数列表写逗号是编译错误：

```nsr
fn add(a i64,
    b i64) : i64    // 编译错误：多行参数列表的参数之间不能用逗号分隔
{
    r> a + b
}
```

### 6.6 函数调用实参

```nsr
package main
import "fmt"

fn add(a i64, b i64) : i64
{
    r> a + b
}

fn main()
{
    val x := add(
        1
        2
    )
    fmt.Println(fmt.ToString(x))
}
```

多行实参写逗号是编译错误：

```nsr
fn add(a i64, b i64) : i64
{
    r> a + b
}

fn main()
{
    val x := add(1,    // 编译错误：调用实参不能混用单行（逗号）与多行（换行）分隔
        2)
}
```

### 6.7 尾随逗号：一律拒绝（D297）

**所有**用逗号分隔的元素列表都**不接受**尾随逗号，也不接受前置逗号：

```nsr
val v := add(1, 2,)          // ❌ 单行调用实参不能使用尾随逗号
val a := [1, 2, 3,]          // ❌ 单行数组字面量不能使用尾随逗号
val m := {"a": 1,}           // ❌ 单行 Map 字面量不能使用尾随逗号
val p := Point { x: 1, }     // ❌ 单行结构体字面量不能使用尾随逗号
val (a := 1,)                // ❌ val 块拒绝尾随逗号
fn f(a i64,)                 // ❌ 函数参数列表拒绝尾随逗号
```

立这条规则的目的是**一致性**：在此之前函数调用实参是唯一接受尾随逗号的
位置，同一份规范条文下出现了两种答案。统一为拒绝，与多行写法
（本就「不写逗号」）也自洽——不会出现「单行可以留尾、多行不能」的错觉。

用例：`block_syntax/59_call_trailing_comma_reject`。

## 7. 常见错误

| 写法 | 结果 |
|---|---|
| `fn f() { x := 1 }` | 合法（整块单行） |
| `fn f() { x := 1\n}` | 编译错误：`函数体的 '{' 后必须换行` |
| `fn f()\n{\n x := 1 }` | 编译错误：`函数体的 '}' 必须独占一行` |
| `if c { a()\n b() }` | 编译错误：`if 块的 '{' 后必须换行` |
| `if c {\n a() }` | 编译错误：`if 块的 '}' 必须独占一行` |
| `struct P { x i64 }` | 编译错误：`struct 定义的 '{' 后必须换行` |
| `struct P {\n x i64, y i64\n}` | 编译错误：`struct 定义的字段之间不能用逗号分隔` |
| `Point { x: 1,\n y: 2 }` | 编译错误：`结构体字面量不能混用单行（逗号）与多行（换行）分隔` |
| `f(\n 1,\n 2\n)` | 编译错误：`多行调用实参之间不能用逗号分隔` |

## 8. 实现状态

块语法规则已由编译器强制校验：

- 函数体单行与多行均可（含空体 `{}`），混用与多行布局错误会报错；
- `if` / `else` / `for` 单行与多行均可，多行布局错误会报错；
- `struct` / `impl` 定义仅多行，字段逗号与单行定义拒绝；
- 结构体实例化、Map、数组、`val` 块、`import`、参数、调用、返回类型
  均支持单行逗号与多行换行两种写法，混用与多行逗号均拒绝。
- 代码块只约束开括号的右边：`fn` / `if` / `for` / `struct` / `impl` 的
  `{` 都可以留在签名、条件或名字同一行；`else` 与 `}` 之间的换行/空格/紧贴
  三种写法均接受。
- 语句分隔使用换行，分号 `;` 是编译错误。
- 表达式块可嵌套（`[[1, 2], [3, 4]]`、`{"a": {"b": 1}}`、多行嵌套
  `{"row": [\n ... \n]}`），链式下标按嵌套元素类型读取；多行块内允许
  空行与注释。

符合性用例：`examples/test/conformance/block_syntax/`（57/57）。
