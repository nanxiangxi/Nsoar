# defer（延迟调用）

`defer` 把一个调用**推迟到离开当前块时执行**。Nsoar 的 `defer` 是
**块作用域**语义（与 Zig 的 `defer` 一致），不是函数作用域。

## 1. 基本形式

```nsoar
fn main()
{
    defer fmt.Println("cleanup")
    fmt.Println("body")
}
```

输出：

```
body
cleanup
```

`defer` 后的表达式通常是**调用表达式**。实参（含方法接收者）在 **`defer`
语句处立即求值**并保存，真正执行在块结束时——因此之后修改变量不影响已保存的
实参值（见 §4）。

## 2. 执行时机：离开所在块

`defer` 注册到**所在的词法块**（函数体、`if`/`else` 块、循环体、`switch`
分支、`match` 分支、`scope` 块等）。离开该块时执行，包括所有退出路径：

- 块正常结束（顺序执行到块尾）；
- `break` / `continue` 离开循环体；
- `r>` 提前返回；
- 错误 `!E` 传播导致的退出；
- `try_scope` / `scope` 块结束。

执行顺序为 **LIFO**：同一块内最后注册的 `defer` 最先执行；嵌套块中**内层块
的 defer 先于外层块**执行。

```nsoar
fn f()
{
    defer fmt.Println("d1")
    if true
    {
        defer fmt.Println("d2")
        r>
    }
}
```

输出 `d2`、`d1`。

`defer` 在块内局部变量被自动释放（drop）**之前**执行，因此 defer 体可以安全
读取块内仍存活的变量。

## 3. 循环内使用

循环体是一个块，因此**循环体内每轮注册的 `defer` 在该轮迭代结束时各执行一次**。
这是 Nsoar 支持循环内 `defer` 的原因（无需运行时 defer 列表）：

```nsoar
fn main()
{
    for val mut i := 0, i < 3, i = i + 1
    {
        defer fmt.Println(fmt.ToString(i))
        fmt.Println("body")
    }
}
```

输出：

```
body
0
body
1
body
2
```

`continue` 与 `break` 同样会执行本轮/本块已经注册的 `defer`；未执行到
`defer` 语句的轮次不会注册，也就不会执行。

## 4. 早求值

实参与方法接收者在 `defer` 语句处求值：

```nsoar
fn main()
{
    val mut x := 1
    defer fmt.Println(fmt.ToString(x)) // 捕获 x 的值 1
    x = 2
    fmt.Println("body")
}
```

输出：

```
body
1
```

## 5. 限制

- **取消路径会执行 `defer`**（D255）：任务被取消时，编译器把挂起点处仍有效的
  `defer` 快照进取消清理链，运行时按 LIFO 逐个执行，再释放变量。
  用例 `esc/defer_on_cancel`（断言被取消任务的 `defer` 确实执行）。
- `defer` 后的非调用表达式在块结束时求值（少见用法；建议总是 defer 一个调用）。
- 独立的 `{ ... }` 裸块当前不构成新的变量作用域，其 `defer` 归属于外层块。

## 6. 符合性用例

`examples/test/conformance/defer/`（10/10）：

| 用例 | 判定点 |
|---|---|
| `01_block_scope` | `if` 块内 defer 在块结束执行 |
| `02_loop_each_iteration` | 循环体每轮执行一次 |
| `03_loop_lifo` | 同块多个 defer LIFO，逐轮执行 |
| `04_loop_continue` | `continue` 前执行本轮已注册 defer |
| `05_loop_break` | `break` 前执行本块 defer |
| `06_early_args` | 实参早求值 |
| `07_return_runs_all` | `r>` 按内层先执行所有已打开块 |
| `08_nested_blocks_order` | 内层块 defer 先于外层 |
| `09_loop_nested_block` | 循环 + 嵌套块的每轮顺序 |
| `10_forin_defer` | for-in 循环体每轮执行 |
