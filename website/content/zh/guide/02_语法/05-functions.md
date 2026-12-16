---
title: 函数
---

Nsoar 的一个设计思路：**语言本身几乎不提供内置函数**，要做事就导入包——连打印输出也必须先 `impt "fmt"`。

```nsr
package main

impt "fmt"

fn main()
{
    fmt.Println("Hello, Nsoar!")
}
```

函数统一用 `包名.函数名` 调用：打印用 `fmt.Println`，字符串操作用 `strlib`，文件与目录用 `os`……标准库、第三方包和用户自己的包都遵循同一套规则（见 [包与模块](16-packages.html)）。

## 1. 声明

```nsr
fn add(a i64, b i64) : i64
{
    r> a + b
}
```

- 形参格式：`名 类型`（空格分隔）。
- 返回类型写在 `:` 之后；**没有返回值就省略**（语言没有 `void` 类型）。
- 调用：`add(1, 2)`。

## 2. 返回：`r>` 与 `y>`

- **`r>`** 结束函数并返回（普通返回）。
- **`y>`** 是「产出值」：用于 `if`/`match` 表达式分支中产出该分支的值，
  不结束函数。

```nsr
fn classify(n i64) : string
{
    if n < 0
    {
        y> "negative"
    }
    else if n == 0
    {
        y> "zero"
    }
    else
    {
        y> "positive"
    }
}
```

声明了返回类型的函数，**所有执行路径都必须以 `r>` 返回**（编译器检查）。

## 3. 无返回值函数

```nsr
fn greet(name string)
{
    fmt.Println("Hi, " + name)
}
```

## 4. 多返回值

返回类型写进括号（至少两个），调用处用 `val a, b := f()` 一次性解包：

```nsr
fn swap(a i64, b i64) : (i64, i64)
{
    r> b, a
}

fn main()
{
    val x, y := swap(1, 2)   // x=2, y=1
    fmt.Println(fmt.ToString(x))
}
```

## 5. `defer`（延迟调用）

`defer` 把一个调用推迟到**离开当前块**时执行（块作用域，不是函数作用域）：

```nsr
fn main()
{
    defer fmt.Println("cleanup")
    fmt.Println("body")
}
```

输出 `body` 后输出 `cleanup`。实参在 `defer` 处立即求值；离开块时执行
（包括 `r>` 返回、`break`/`continue` 等所有退出路径）。

## 6. 约定

- 语句以换行分隔，不使用分号。
- 块语法：单行整块写在同一行（元素用 `,` 分隔）；多行则开括号**右侧必须换行**、闭括号**左侧必须换行**（闭括号独占一行），条目用换行分隔、不写逗号。详见 [书写规则](03-layout.html)。`struct` / `impl` 定义只能多行。
