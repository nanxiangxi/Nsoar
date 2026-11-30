# 分支 `switch`

`switch` 按值或条件选择执行一个分支，**不支持穿透**（每个 case 独立）。

## 1. 值匹配

```nsr
val code := 404
switch code
{
    case 200:
    {
        fmt.Println("OK")
    }
    case 301, 302:
    {
        fmt.Println("Redirect")
    }
    default:
    {
        fmt.Println("Unknown")
    }
}
```

- subject 支持 `i64`（含窄整数，如 `u8`/`u8`）、`f64`、`string`、`bool`。
- **枚举不能作 `switch` 的 subject**：枚举的分派必须用 `match`
  （见 [16_enum.md](16_enum.md) §5），编译器报
  `switch 的匹配表达式类型不支持: 'enum X'`。这是两种结构的职责分工——
  `switch` 做简单值匹配，`match` 做枚举穷尽分派（可绑定载荷、强制覆盖全部变体）。
- subject 是**表达式**：标识符、字面量（含字符字面量 `';'`）、函数调用、
  算术/比较表达式、字段访问、索引都可用：

```nsr
switch f()          // 函数调用
switch a + 1        // 算术表达式
switch obj.field    // 字段访问
switch ';'          // 字符字面量
{
    case ';':
    {
        ...
    }
}
```

> subject 结尾的 `{` 恒为 switch 主体，不会被解析成结构体字面量。
- `case` 后是一个或多个**编译期常量表达式**，多个值用逗号分隔；任一命中即匹配。
- `case` 值必须与 subject 类型兼容：数值常量按 subject 类型检查范围/提升
  （例如 `i8` subject 的 `case 300` 是编译错误；`f64` subject 可用 `case 2`）。
- 从上到下匹配，只执行**第一个**匹配的分支，不执行后续 case。
- `default` 可选、**最多一个**；匹配优先级低于任何 case，与书写位置无关。

## 2. 条件匹配（无 subject）

省略 subject 时，每个 case 是一个布尔条件，按顺序取第一个为真的分支：

```nsr
val x := 5
switch
{
    case x > 0:
    {
        fmt.Println("positive")
    }
    case x < 0:
    {
        fmt.Println("negative")
    }
    default:
    {
        fmt.Println("zero")
    }
}
```

- 条件 case 必须是 `bool` 类型；这里不要求 case 是常量。
- 也可以显式写成 `switch true { ... }`，语义与省略 subject 相同。

## 3. switch 表达式

`switch` 可以作为表达式；分支内用 `y>` 产出该分支的值：

```nsr
val code := 404
val result := switch code
{
    case 200:
    {
        y> "OK"
    }
    case 404:
    {
        y> "Not Found"
    }
    default:
    {
        y> "Unknown"
    }
}
```

也可以直接作为返回值、赋值右侧或函数实参。

规则：

- 值位置**必须包含 `default` 分支**。
- 每个分支**顶层恰好一个** `y>`；类型必须严格一致；否则编译错误。
- `y>` 不终止执行；`r>` 结束整个函数。
- 语句位置使用 `switch` 时不需要 `y>`，分支中直接写 `y>` 是编译错误。

## 4. case 体与作用域

- **case 体必须使用 `{}`**（与 `select` / `match` 一致）。
- 每个 case 体是独立词法作用域；体内声明的变量在分支结束时释放。
- `break` 结束当前 `switch`；case 中 `break` 之后的语句不得执行。
  `switch` 内的 `break` 不影响外层循环；嵌套在 case 内 `if` 中的 `break`
  同样结束 switch。

## 5. 块格式

多行写法按通用块规则：

- `switch` 外层块与每个 case/default 体的 `{` 右侧不能有内容；
- `}` 左侧不能有内容（从行首开始）；
- 违反时报告 `switch 块的 '{' 后必须换行` / `switch 块的 '}' 必须独占一行`，
  case 体报告 `case 块的 '{' 后必须换行` / `case 块的 '}' 必须独占一行`。

整块单行写法允许，例如：

```nsr
switch 1 { case 1: { fmt.Println("a") } default: { fmt.Println("b") } }
```

## 6. 与 if-else 的选择

| 场景 | 推荐 |
|---|---|
| 单值/多值匹配 | `switch` |
| 条件匹配（多个布尔条件） | `switch` 或 `if-else` |
| 范围判断、复杂条件 | `if-else` |

符合性用例：`examples/test/conformance/switch/`（41/41）。
