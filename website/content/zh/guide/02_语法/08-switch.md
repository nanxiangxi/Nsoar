---
title: switch
---

`switch` 按值或条件选择分支，**不穿透**（每个 `case` 独立）。

## 1. 值匹配

```nsr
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

- subject 支持 `i64`、`f64`、`string`、`bool`。
- 一个 `case` 可以列多个值（逗号分隔）；从上到下匹配，只执行第一个命中的分支。
- `default` 可选，最多一个。

## 2. 条件匹配（省略 subject）

```nsr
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

没写 subject 时，每个 `case` 是一个 `bool` 条件。

## 3. `switch` 作为表达式

分支里用 `y>` 给出该分支的值：

```nsr
val result := switch code
{
    case 200:
    {
        y> "OK"
    }
    default:
    {
        y> "Unknown"
    }
}
```

值位置必须有 `default` 分支；每个分支顶层恰好一个 `y>`。

## 4. 分支体

- 每个 `case` 体是 `{}` 块，是独立的作用域。
- `break` 结束当前 `switch`（不影响外层循环）。

下一章：[数组](09-arrays.html)。
