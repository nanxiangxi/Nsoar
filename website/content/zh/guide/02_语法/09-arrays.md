---
title: 数组
---

数组是同一类型元素的有序集合，类型写作 `[]T`（`T` 是元素类型）。

## 1. 创建数组

```nsr
val nums := [1, 2, 3]              // []i64，元素类型自动推断
val names []string = ["a", "b"]    // 显式类型
val mat := [
    [1, 2]
    [3, 4]
]                                  // 多行写法：换行分隔、不写逗号
```

- 同一个数组里的元素类型必须一致。
- 多行写法遵守块语法：`[` 后换行、`]` 独占一行、元素之间不写逗号。
- 空数组要能确定元素类型：

```nsr
val e1 := []i64{}         // 空数组，元素是 i64
val e2 []i64 = []         // 显式类型
```

- 元素字面量按元素类型窄化：`val xs []i8 = [100, -100]` 合法，`[200]` 是编译错误。

## 2. 长度与下标

```nsr
val nums := [10, 20, 30]
val first := nums[0]        // 10
val n := nums.len()         // 3
```

- 下标从 0 开始，必须是整数。
- 下标越界是**编译错误**，不是运行时 panic——编译器要能证明 `0 <= i < nums.len()`。
  常见的可证写法：

```nsr
for i < nums.len()
{
    fmt.Println(fmt.ToString(nums[i]))
}

if i >= 0
{
    if i < nums.len()
    {
        fmt.Println(fmt.ToString(nums[i]))
    }
}
```

- 把长度存成变量也可以：`val n := nums.len()` 之后 `for i < n` 同样可证。

## 3. 修改数组

只有 `val mut` 的数组能修改：

```nsr
val mut xs := [1, 2, 3]
xs[0] = 10
xs.push(4)
```

```nsr
val fixed := [1, 2, 3]
// fixed[0] = 10       // 编译错误：不可变的值不能修改
// fixed.push(4)       // 编译错误
```

数组的内置方法：

| 方法 | 说明 |
|---|---|
| `xs.len()` | 元素个数 |
| `xs.cap()` | 当前容量（`cap >= len`） |
| `xs.push(v)` | 追加一个元素（满时自动扩容） |
| `xs.pop()` | 移除并返回最后一个元素（空数组 panic） |
| `xs.remove(i)` | 删除下标 `i` 的元素（后面的元素前移） |
| `xs.reserve(n)` | 预分配容量，保证 `cap >= n`（不改长度） |

## 4. 切片

```nsr
val src := [10, 20, 30, 40]
val part := src[1:3]      // [20, 30]
val head := src[:2]       // [10, 20]
```

- `a[lo:hi]` 取 `[lo, hi)` 区间，结果是**独立的新数组**（元素被复制）。
- 省略 `lo` 当作 0，省略 `hi` 当作 `len`；`src[:]` 是完整副本。
- 切片边界同样要能静态证明。

## 5. 遍历

```nsr
for v in nums          // 值
{
    fmt.Println(fmt.ToString(v))
}

for i, v in nums       // 下标 + 值
{
    fmt.Println(fmt.ToString(i) + ": " + fmt.ToString(v))
}
```

数组按下标顺序遍历；遍历变量是只读的。

## 6. 数组是移动类型

把数组赋给另一个名字会把所有权一起交过去：

```nsr
val a := [1, 2]
val b := a            // 所有权移动到 b
val n := a.len()      // 编译错误：a 的所有权已经被转移
```

需要独立副本时用切片：

```nsr
val b := a[0:a.len()]   // 逐元素复制
```

## 7. 定长数组 `[N]T`

长度写进类型，`N` 必须是正整数字面量：

```nsr
val buf [4]i64 = [1, 2, 3, 4]
val empty [2]string           // 零值：["", ""]
```

- 字面量的元素个数必须正好是 `N`。
- **值语义**：赋值、传参、返回都是复制，源变量仍然可用。
- 不能 `push` / `pop` / `remove`；`len()` 永远是 `N`。
- `[N]T` 与 `[]T` 是不同类型，不能互相赋值。

```nsr
val a [2]i64 = [1, 2]
val b [2]i64 = a      // 复制：a 仍可用
```

## 8. 数组不能直接比较

```nsr
if a == b { }    // 编译错误：数组不支持 == / !=
```

需要比较时自己写循环逐元素比较，或者封装进结构体提供 `equals` 方法。

下一章：[Map](10-maps.html)。
