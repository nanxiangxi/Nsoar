# 循环 `for`

`for` 是 Nsoar 唯一的循环关键字（没有 `while`）。

## 1. 四种形式

```nsr
// 条件循环
for index < 10
{
    // ...
}

// 无限循环
for
{
    // ...
}

// 三段式：init, condition, update（逗号分隔）
for val mut index := 0, index < 10, index = index + 1
{
    // ...
}

// 遍历（数组 / Map，遍历表达式可以是任意表达式）
for value in values
{
    // ...
}
for index, value in values
{
    // ...
}
```

## 2. 条件循环

```nsr
val mut count := 0
for count < 3
{
    count = count + 1
}
```

条件在每轮开始时求值，必须是 `bool`。
`break` / `continue` 只能出现在循环（`break` 也可出现在 switch）内。

## 3. 无限循环

```nsr
for
{
    // 必须能通过 break / r> / 返回错误等方式退出
}
```

## 4. 三段式

```nsr
for val mut index := 0, index < 10, index = index + 1
{
    fmt.Println(fmt.ToString(index))
}
```

- **三段必须齐全**：`init, condition, update`，缺任一段编译错误；
  两段式（省略 update）不是合法语法。
- 三段之间用**逗号**分隔。
- `init` **必须是 `val` 声明**；支持两种写法：
  - 推断：`val mut index := 0`
  - 显式类型：`val mut index i64 = 0`（必须用 `=`；`i64 := 0` 编译错误）
- `update` 在每轮循环体结束后执行，**执行 `continue` 后也会执行**。
- 条件循环写 `for condition { ... }`；无限循环写 `for { ... }`。

## 5. 遍历（for-in）

| 可迭代类型 | 单变量 | 双变量 |
|---|---|---|
| `[]T`（数组/切片） | 元素 `T` | `(下标 i64, 元素 T)` |
| `map[K]V` | 键 `K` | `(键 K, 值 V)` |
| `string`（D312） | 字节值 `i64`（0–255） | `(下标 i64, 字节值 i64)` |

```nsr
val names := ["alice", "bob"]
for name in names
{
    fmt.Println(name)
}
for index, name in names
{
    fmt.Println(fmt.ToString(index) + ":" + name)
}

val scores := {"alice": 90, "bob": 85}
for key, value in scores
{
    fmt.Println(key + "=" + fmt.ToString(value))
}
```

规则：

- 数组下标从 0 开始；数组双变量为 `(下标 i64, 元素 T)`。
- **字符串遍历按字节**（D312）：产出 0–255 的 `i64`，与 `strlib.ByteAt` 一致；
  不是 Unicode 码点。中文按 UTF-8 会得到多个字节值。
  ```nsr
  for c in "abc" { fmt.Println(fmt.ToString(c)) }   // 97 98 99
  ```
- Map 单变量为键 `K`，双变量为 `(键 K, 值 V)`。
- **Map 遍历顺序未指定**；不要依赖遍历顺序。
- 遍历表达式只求值一次，可以是函数调用、方法调用、字面量等。
- **范围快照 + 值实时**：
  - 数组长度、Map 键集合在循环开始时确定；循环中 `push`/新增键不会扩大本轮范围；
  - 数组元素与 Map 值在进入对应分支前读取；后续删除的键在该次迭代读到零值。
- 遍历变量是**不可变绑定**，且作用域仅限循环体；需要修改时另声明 `mut` 变量。
- 绑定变量可以用 `_` 表示忽略（与 `val` 解包一致）：
  `for _, v in xs` 只取元素、`for _ in xs` 只计数。`_` 不绑定名字，
  循环体内不可引用。

```nsr
for _, v in xs
{
    sum = sum + v        // 只关心元素
}
for _ in xs
{
    count = count + 1    // 只关心次数
}
```

## 6. `break` 与 `continue`

| 关键字 | 作用 |
|---|---|
| `break` | 结束最近一层的 `for`（或 switch） |
| `continue` | 跳过本轮剩余语句，进入下一轮 |

- 裸 `break`（不在循环/switch 内）→ 编译错误「break 只能出现在循环或 switch 内」。
- 裸 `continue`（不在循环内）→ 编译错误「continue 只能出现在循环内」。
- `break`/`continue` 只作用于最近一层循环；嵌套时内层不影响外层。

```nsr
for val mut index := 0, index < 6, index = index + 1
{
    if index == 2
    {
        continue
    }
    if index == 5
    {
        break
    }
    fmt.Println(fmt.ToString(index))
}
// 输出 0 1 3 4
```

## 7. 块格式

`for` 块支持单行与多行两种写法，不强制多行：

```nsr
for val mut index := 0, index < 3, index = index + 1 { fmt.Println(fmt.ToString(index)) }
```

多行写法推荐 `{` 后换行、`}` 独占一行：

```nsr
for val mut index := 0, index < 3, index = index + 1
{
    fmt.Println(fmt.ToString(index))
}
```

- `struct` / `impl` 定义强制多行；函数体与 `for` 一样，单行、多行都可以
  （见 [02_function.md](02_function.md)、[12_block_syntax.md](12_block_syntax.md)）。
- 单行写法建议只放一条语句。
- 多行写法要求 `{` 后换行、`}` 独占一行；否则报告
  `for 块的 '{' 后必须换行` / `for 块的 '}' 必须独占一行`。
  不能开头在 `{` 同行、结尾又跨到后续行地混写。
- 语句以换行分隔，**分号不是语法**；三段式头部写分号是编译错误。

符合性用例：`examples/test/conformance/for/`（41/41）。
