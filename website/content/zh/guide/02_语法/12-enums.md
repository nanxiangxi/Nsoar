---
title: 枚举
---

枚举是「只能取其中一项」的类型。

## 1. 定义

```nsr
enum Direction
{
    Up
    Down
    Left
    Right
}
```

取值写作 `Direction.Up`、`Direction.Down`……

- 枚举不是整数：没有自动编号，不能和 `i64` 互转。
- `enum` 只能写在文件顶层（不能写在函数或块里）；枚举名同样遵循导出性：首字母大写 → 其他包也能用，小写 → 仅本包/本文件可见（见 [值 · 导出性](01-values.html)）。选项至少一个、不能重复。
- 选项名的命名级别与枚举名一致（见 [值 · 导出性](01-values.html)）：全局导出枚举的选项为 PascalCase（`Color.Red`），本包共享的为 camelCase，本文件私有的为全小写（可含下划线）。
- 多行写法：`{` 后换行、`}` 独占一行、选项之间**不写逗号**。
- 也可以写单行：选项之间用逗号分隔：

```nsr
enum Color { Red, Green, Blue }
```

## 2. 带载荷的变体

变体可以携带数据：

```nsr
enum Shape
{
    Circle(radius i64)
    Rect(w i64, h i64)
    Empty
}
```

带载荷的变体必须写成调用形式来构造：

```nsr
val c := Shape.Circle(3)
val r := Shape.Rect(2, 4)
val e := Shape.Empty
```

## 3. `match`：穷尽分派

`match` 用来对枚举分派，必须覆盖全部变体（或用 `_` 兜底）：

```nsr
match d
{
    Direction.Up => { fmt.Println("up") }
    Direction.Down => { fmt.Println("down") }
    _ => { fmt.Println("sideways") }
}
```

带载荷的变体在 `match` 里可以绑定载荷的值：

```nsr
match s
{
    Shape.Circle(radius) => { fmt.Println(fmt.ToString(radius)) }
    Shape.Rect(w, h) => { fmt.Println(fmt.ToString(w * h)) }
    Shape.Empty => { }
}
```

- 绑定的个数要与变体的载荷字段数一致；不关心的位置写 `_`。
- 漏掉某个变体又没有 `_` 兜底 → 编译错误。
- `_` 最多一个，且必须放在最后。
- 每个分支独立作用域。

## 4. `match` 作为表达式

分支里用 `y>` 给出这个分支的值：

```nsr
val name := match c
{
    Color.Red => { y> "red" }
    Color.Green => { y> "green" }
    Color.Blue => { y> "blue" }
}
```

- 值位置必须覆盖全部变体（或用 `_` 兜底）；
- 每个分支顶层恰好一个 `y>`，所有分支的值类型要一致。

## 5. 枚举也可以有方法

```nsr
impl Direction
{
    fn self flip() : Direction
    {
        match self
        {
            Direction.Up => { r> Direction.Down }
            Direction.Down => { r> Direction.Up }
            Direction.Left => { r> Direction.Right }
            Direction.Right => { r> Direction.Left }
        }
    }
}
```

调用：`val d := Direction.Up; val e := d.flip()`。

下一章：[错误处理](13-errors.html)。
