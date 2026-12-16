---
title: 闭包
---

Nsoar 的函数是一等值：具名函数、匿名函数、方法都可以赋给变量、作为实参传递、作为返回值、存入容器。匿名函数可以捕获外层作用域的变量（闭包）。函数值与闭包对象由引用计数（ARC）自动回收。

## 1. 函数值（函数类型）

```nsr
fn twice(x i64) : i64
{
    r> x * 2
}

fn apply(f fn(i64) : i64, x i64) : i64
{
    r> f(x)
}

fn main()
{
    val f := twice                 // 推断为 fn(i64) : i64
    val g fn(i64) : i64 = twice    // 显式标注
    fmt.Println(fmt.ToString(f(3)))          // 6
    fmt.Println(fmt.ToString(apply(twice, 4)))  // 8
}
```

- 函数类型写作 `fn(参数类型) : 返回类型`；无返回值时省略 `: 返回类型`。
- 具名函数可以直接赋给变量、作为实参、存入数组 / 结构体字段 / Map、作为返回值。
- 包限定函数同样可用：`val f := strlib.ToUpper`。
- 函数类型注解中的**参数类型只作可读性说明**：编译器按参数个数与返回类型匹配。
- 多返回值函数可以作为值：`fn(i64) : (i64, i64)`，调用处 `val a, b := f(x)` 解包。
- 函数值具有**复制语义**：`val b := a` 之后两者都可用、互不影响；底层以引用计数（ARC）管理，别名处 retain、作用域收尾 release、归零回收。
- 函数值调用是普通调用：即使作为语句、结果被丢弃也必须执行（不会被消除）。
- 函数值作为实参时按只读借用传递，不转移实参的所有权。

## 2. 匿名函数

不需要名字时使用匿名函数表达式：

```nsr
val inc := fn(x i64) : i64 { r> x + 1 }
```

匿名函数与具名函数一样是函数值：可以直接调用、作为实参、作为返回值、存入容器。

```nsr
fmt.Println(fmt.ToString(apply(fn(x i64) : i64 { r> x + 1 }, 5)))   // 6
```

## 3. 捕获（闭包）

匿名函数可以读取外层作用域中的变量，称为**捕获**；带捕获的匿名函数就是闭包：

```nsr
fn makeAdder(n i64) : fn(i64) : i64
{
    r> fn(x i64) : i64 { r> x + n }    // 捕获 n
}

fn main()
{
    val add10 := makeAdder(10)
    fmt.Println(fmt.ToString(add10(5)))   // 15
}
```

捕获规则：

- **捕获发生在闭包创建时**，取的是当时的值快照；之后修改原变量不影响闭包内的值：

```nsr
struct H
{
    x i64
}

fn main()
{
    val mut h := H { x: 1 }
    val f := fn() : i64
    {
        r> h.x
    }
    h.x = 2
    fmt.Println(fmt.ToString(f()))    // 1
}
```

- 捕获是**只读**的：闭包内不能修改捕获的值（赋值、调用可变方法、作为 `mut` 实参都是编译错误）：

```nsr
val mut count := 0
val bump := fn()
{
    count = count + 1      // 编译错误：闭包内不能修改捕获变量
}
```

- 闭包持有捕获值期间，原变量不能被整体重新赋值；被捕获的容器不能被突变（`push` / `pop` / `remove` / 元素赋值）——编译错误（闭包持有旧指针，突变会悬垂）。
- 闭包体内的 `for` / `if` / `match` 等控制流与普通函数一致；`for x in xs` 的 `xs` 同样属于捕获。
- 闭包捕获区域继承（arena）的值时，编译器自动深拷贝一份归闭包对象所有。
- 闭包对象是引用计数的：绑定、存入容器、返回等别名处 retain，最后一个引用释放时回收。

## 4. 方法值

```nsr
struct Counter
{
    n i64
}

impl Counter
{
    fn self get() : i64
    {
        r> self.n
    }

    fn self mut bump()
    {
        self.n = self.n + 1
    }
}

fn main()
{
    val mut c := Counter { n: 5 }
    val get := c.get
    fmt.Println(fmt.ToString(get()))    // 5
    val bump := c.bump
    bump()
    fmt.Println(fmt.ToString(c.get()))  // 6
}
```

- `obj.method` 作为值时会绑定接收者；只读方法与可变方法都可以取，可变方法值要求接收者是可变变量。
- `Type.staticMethod`（没有 `self` 的关联函数，如 `Point.New`）与具名函数等价，可以直接作为值。
- 实例方法不能用 `Type.instanceMethod` 取（没有接收者，编译错误）。
- 方法值只绑定接收者，不延长接收者的生命周期。

## 5. 使用位置

- 函数值可以存入数组、结构体字段、Map 值，并通过 `arr[i](...)` / `obj.field(...)` 调用。
- 从 Map 取出的函数值可以直接调用：`m.get("f")(6)`。
- 形参为函数类型的函数（高阶函数）本身也可以作为值：`val g := apply`。

## 6. 限制

| 特性 | 状态 |
|---|---|
| 泛型函数作为值 | 不支持（编译错误） |
| 带错误返回的函数作为值 | 不支持 |
| `main` 作为值 | 不支持 |
| 函数值用于全局变量 / 常量初始化 | 不支持（全局初始化要求编译期常量） |
| 嵌套命名函数 | 不支持（具名函数只能顶层声明） |
| 可能挂起的函数 / 含挂起点的闭包作为函数值 | 编译拒绝（挂起效果无法穿过函数指针边界） |

相关章节：[函数](../02_语法/05-functions.html)、[并发（ESC）](02-concurrency.html)、[内存管理](01-memory.html)。
