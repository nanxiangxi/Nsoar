---
title: for
---

Nsoar 没有 `while`——循环都用 `for`。`for` 有四种写法。

## 1. 条件循环

```nsr
val mut i := 0
for i < 10
{
    i = i + 1
}
```

## 2. 无限循环

```nsr
for
{
    break
}
```

## 3. 三段式：`for init, condition, update`

```nsr
for val mut k := 0, k < 10, k = k + 1
{
    fmt.Println(fmt.ToString(k))
}
```

## 4. 遍历：`for-in`

```nsr
for v in items          // 值
{
    fmt.Println(v)
}

for idx, v in items     // 下标 + 值
{
    fmt.Println(fmt.ToString(idx) + " " + v)
}
```

`for-in` 可以遍历数组、Map、字符串（按字节）：

```nsr
for i, s in ["a", "b"]      // i: i64 下标，s: string
{
    fmt.Println(s)
}

for k, v in scores          // Map 是 (键, 值)
{
    fmt.Println(k + "=" + fmt.ToString(v))
}
```

## 5. `break` / `continue`

```nsr
for i < 10
{
    if i == 3 { break }
    if i % 2 == 0 { continue }
    fmt.Println(fmt.ToString(i))
}
```

- `break` 跳出循环；
- `continue` 跳过本轮，进入下一轮。

下一章：[switch](08-switch.html)。
