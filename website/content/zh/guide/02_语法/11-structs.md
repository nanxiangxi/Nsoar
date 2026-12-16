---
title: 结构体
---

结构体把几个字段打包成一个值。

## 1. 定义

```nsr
struct Point
{
    x i64
    y i64
}
```

- `struct` 只能写在包级（不能写在函数里）；只能多行：`{` 后换行、`}` 独占一行。
- 每个字段一行，写法是 `名字 类型`；字段之间**不写逗号**。
- 字段类型可以是任意已定义的类型。

## 2. 实例化

```nsr
val p := Point { x: 3, y: 4 }
val q := Point { x: 1 }        // 没写的字段取零值：y = 0
```

多行写法用换行分隔、不写逗号：

```nsr
val p := Point
{
    x: 3
    y: 4
}
```

- 单行写法用逗号分隔（不能有尾随逗号），两种写法不能混用。
- 未知字段、重复字段、类型不符都是编译错误。

## 3. 访问与修改

```nsr
val mut p := Point { x: 3, y: 4 }
fmt.Println(fmt.ToString(p.x))   // 3
p.x = 10
```

- 读取字段不需要可变；`p.x = 10` 要求 `val mut`。

## 4. 方法：`impl`

```nsr
impl Point
{
    // 关联函数：没有 self，常用来构造
    fn New(x i64, y i64) : Point
    {
        r> Point { x: x, y: y }
    }

    // 只读方法：不能改 self
    fn self sum() : i64
    {
        r> self.x + self.y
    }

    // 可变方法：可以改 self 的字段
    fn self mut shift(dx i64)
    {
        self.x = self.x + dx
    }
}
```

- 方法写在 `impl 类型 { ... }` 里；`self` 是接收者。
- `fn self name(...)`：只读方法；`fn self mut name(...)`：可变方法（调用方要是 `val mut`）。
- `fn Name(...)`（没有 `self`）：关联函数，用 `Point.New(3, 4)` 调用。

```nsr
val mut p := Point.New(3, 4)
p.shift(1)
fmt.Println(fmt.ToString(p.sum()))    // 8
```

## 5. 值语义与移动

结构体的赋值是复制还是移动，由字段决定：

- 字段都是值类型（`i64`、`bool`、`string`、定长数组、值类型结构体）→ 赋值是**复制**。
- 含移动类型的字段（`[]T`、`map`、`Chan` 等）→ 赋值是**移动**。

```nsr
struct Box
{
    xs []i64
}

val a := Box { xs: [] }
val b := a       // a 的所有权已转移到 b
```

## 6. 嵌套结构体

```nsr
struct Inner
{
    n i64
}

struct Outer
{
    inner Inner
}
```

可以逐层读写：`o.inner.n = 1`。

## 7. 结构体不能直接比较

```nsr
if a == b { }     // 编译错误：结构体不支持 == / !=
```

需要比较时自己写方法：

```nsr
impl Point
{
    fn self equals(other Point) : bool
    {
        r> self.x == other.x && self.y == other.y
    }
}
```

下一章：[枚举](12-enums.html)。
