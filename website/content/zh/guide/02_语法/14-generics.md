---
title: 泛型
---

泛型是**编译期**把类型参数化：在调用或实例化处替换成具体类型，编译器为每个具体类型组合生成独立的机器码（单态化）——运行时没有额外开销。

## 1. 泛型函数

```nsr
fn identity<T>(x T) : T
{
    r> x
}

fn main()
{
    val a := identity(42)            // 推断 T = i64
    val b := identity<string>("hi")  // 显式指定 T = string
    fmt.Println(a)
    fmt.Println(b)
}
```

- 类型参数写在函数名后的 `<...>` 里；多个用逗号分隔：`fn pair<A, B>(a A, b B)`。
- 调用处通常不用写类型实参，编译器从实参推断；也可以显式指定：`identity<i64>(42)`。
- 推断不出来时（比如类型参数只出现在返回类型里）必须显式指定：

```nsr
fn empty<T>() : []T
{
    r> []T {}
}

val xs := empty<i64>()    // 不写 <i64> 会报「无法推断类型参数」
```

- 单字母大写类型参数（`T`、`A`、`B`……）是命名规则的豁免。

### 约束

类型参数可以限定必须实现某个接口（接口的写法见 [接口](15-interfaces.html)）：

```nsr
fn describe<T: fmt.Display>(v T) : string
{
    r> "got " + v.toString()
}
```

- 语法 `<T: 接口名>`；接口可写包限定名（`<T: fmt.Display>`）。
- 约束在**实例化时**检查：实参类型没实现该接口就编译错误——即使函数体里没有调用约束方法。
- 内置类型（`i64`、`string` 等）自动满足 `fmt.Display`。
- 多个类型参数可以各自决定带不带约束：`<T: Display, U>`；不支持多重约束 `T: A + B`。

## 2. 泛型结构体

```nsr
struct Pair<A, B>
{
    first A
    second B
}

fn main()
{
    val p := Pair<i64, string> { first: 42, second: "hello" }
    val q Pair<i64, i64> = Pair { first: 1, second: 2 }   // 从赋值目标推断
    fmt.Println(fmt.ToString(p.first) + " " + q.second)
}
```

- 类型参数写在结构体名之后，字段类型可以使用类型参数。
- 实例化写 `Pair<i64, string> { ... }`；也可以由字段值或赋值目标推断类型实参。
- 类型实参可以是泛型实例或容器：
  `Box<Box<i64>>`、`Pair<Box<i64>, i64>`、`Box<[]i64>`、`Box<map[string]i64>`。
  多个参数按**顶层**逗号切分（`Pair<Box<i64>, i64>` 的两个实参是 `Box<i64>` 和 `i64`）。
- 泛型结构体也可以带约束：`struct Box<T: fmt.Display> { value T }`。

## 3. 泛型 `impl`

```nsr
impl<A, B> Pair<A, B>
{
    fn new(a A, b B) : Pair<A, B>
    {
        r> Pair<A, B> { first: a, second: b }
    }

    fn self getFirst() : A
    {
        r> self.first
    }
}

fn main()
{
    val p := Pair<i64, string>.new(42, "hello")
    fmt.Println(fmt.ToString(p.getFirst()))
}
```

- `impl<...> 类型<...>` 要重复声明结构体的类型参数；`self` 的只读 / 可变规则和普通 impl 一样。
- 静态方法调用写 `Pair<i64, string>.new(...)`；实例方法照常 `p.getFirst()`。
- 只支持**全参数 impl**：`impl<A, B> Pair<A, B>` 可以（允许改名：`impl<X, Y> Pair<X, Y>`）；
  部分特化 `impl<A> Pair<A, i64>`、具体化 `impl Pair<i64, string>` 都不支持。
- 同一个泛型结构体可以写多个 `impl` 块；方法名不能重复。
- 泛型 `impl` 也可以带约束：`impl<T: fmt.Display> Box<T> { ... }`。

## 4. 类型推断

| 场景 | 写法 | 推断来源 |
|---|---|---|
| 函数调用 | `identity(42)` | 实参类型 |
| 显式指定 | `identity<i64>(42)` | 显式优先，冲突报错 |
| 结构体字面量 | `Box<i64> { value: 42 }` | 显式类型实参 |
| 结构体字面量（省略） | `Box { value: 42 }` | 字段值类型 |
| 赋值推断 | `val b Box<i64> = Box { value: 1 }` | 赋值目标注解 |

- 同一类型参数在多个位置出现时必须推断成同一具体类型，冲突即编译错误：
  `fn f<T>(a []T, b T)` 调 `f([1], "s")` 报冲突。
- 类型实参数量不匹配、类型参数未使用、重复定义、嵌套（`<T<U>>`）都是编译错误。

## 5. 小结

| 写法 | 含义 |
|---|---|
| `fn f<T>(x T) : T` | 泛型函数 |
| `f<i64>(42)` | 显式类型实参 |
| `struct Box<T> { ... }` | 泛型结构体 |
| `impl<A, B> Pair<A, B>` | 泛型 impl（全参数） |
| `fn f<T: 接口>(v T)` | 类型参数约束 |

下一章：[接口](15-interfaces.html)。
