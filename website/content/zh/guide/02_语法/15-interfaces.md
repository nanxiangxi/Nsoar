---
title: 接口
---

接口声明**一组方法签名**。它的用途有两个：给泛型类型参数加约束（`<T: 接口>`），以及标准库的格式化协议 `fmt.Display`。

## 1. 声明

```nsr
interface Drawable
{
    fn draw(self) : string
}
```

- `interface` 只能写在文件顶层；花括号里只有方法签名（`fn 名字(参数) : 返回类型`），不能有方法体。
- 接口名和其他包级声明一样遵循导出性（首字母大写可跨包）；跨包写 `包名.接口名`（或导入别名）。
- 接口不能继承其他接口；接口方法不能带默认实现。
- **接口不是值类型**：不能写 `val x Drawable`、`fn f(x Drawable)`，也没有虚表或运行时多态。
- 接口是**编译期**机制：泛型单态化后按具体类型静态分派，零运行时开销。

## 2. 实现接口

用 `impl 类型 : 接口` 绑定实现，方法体写成普通 impl 方法：

```nsr
struct Item
{
    name string
    count i64
}

impl Item : fmt.Display
{
    fn self toString() : string
    {
        r> self.name
    }
}
```

- 必须实现接口声明的**全部方法**，且签名（参数个数 / 参数类型 / 返回类型）一致。
- 一个类型可以分多个 `impl 类型 : 接口` 块实现多个接口；但一个 impl 里列多个接口（`impl T : A, B`）不支持。
- 接口名未定义、实现缺方法都是编译错误。

## 3. 接口约束

在泛型声明里用 `<T: 接口名>` 限定实参必须实现该接口；泛型函数、泛型结构体、泛型 impl 都支持：

```nsr
interface Drawable
{
    fn draw(self) : string
}

fn render<T: Drawable>(x T) : string
{
    r> x.draw()
}
```

- 约束在**实例化时**检查：实参类型没实现该接口就编译错误（哪怕函数体没调用约束方法）。
- 约束方法在泛型体内可以直接调用：`x.draw()`。
- 接口可以写包限定名或导入别名：`<T: fmt.Display>`。
- 不支持多重约束 `<T: A + B>`；需要多个能力时把它们合并进同一个接口。
- 泛型本身的规则见 [泛型 · 约束](14-generics.html)。

## 4. 标准库：`fmt.Display`

`fmt.Display` 是标准库定义的格式化接口：

```nsr
interface Display
{
    fn toString(self) : string
}
```

- 内置类型（整数、浮点、`bool`、字符串）**自动实现** `Display`。
- 用户类型要实现 `Display` 才能交给 `fmt.ToString` / `fmt.Println` / `fmt.Sprintf*`；没实现就传是编译错误（不会隐式输出）。

```nsr
val it := Item { name: "pen", count: 2 }
fmt.Println(fmt.ToString(it))      // pen
```

## 5. 接口 vs 枚举

| 需求 | 用什么 |
|---|---|
| 泛型函数 / 结构体要求实参具备某方法 | 接口约束 `<T: Drawable>` |
| 一组不同类型放进同一容器、统一分派 | 带载荷枚举 + `match`（封闭集合） |
| 运行时按类型动态调用（虚表） | 不支持（设计如此） |

## 6. 小结

| 写法 | 含义 |
|---|---|
| `interface I { fn m(self) : T }` | 接口声明 |
| `impl 类型 : 接口` | 实现接口 |
| `fn f<T: 接口>(v T)` | 泛型约束（见 [泛型](14-generics.html)） |
| `fmt.Display` / `toString()` | 标准库格式化接口 |

下一章：[包与模块](16-packages.html)。
