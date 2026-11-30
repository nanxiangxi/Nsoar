# 枚举 `enum` 与 `match`

## 1. 定位

`enum` 是**有限选项选择器**：一个枚举值在任一时刻只能表示其中一个选项。

```nsr
enum Direction
{
    Up
    Down
    Left
    Right
}
```

合法值只有 `Direction.Up`、`Direction.Down`、`Direction.Left`、`Direction.Right`。
枚举不是整数常量：没有自动编号，也不允许与整数隐式互转。

## 2. 枚举定义

支持**多行模式**和**单行模式**两种布局。

**多行模式**（推荐的常规写法）：

```nsr
enum Color
{
    Red
    Green
    Blue
}
```

**单行模式**：

```nsr
enum Color { Red, Green, Blue }
```

规则：

| 规则 | 多行模式 | 单行模式 |
|---|---|---|
| `{` 位置 | `{` 后必须是换行 | `{` 与 `}` 在同一行 |
| 选项布局 | 每个选项独占一行 | 所有选项在同一行 |
| 选项分隔 | 换行分隔，**不能写 `,`** | **必须用 `,` 分隔** |
| `}` 位置 | `}` 必须独占一行 | 与 `{` 同行 |

通用约束：

- 枚举名必须是合法标识符，且**不能与同作用域内的其他类型重名**
  （结构体、其他枚举、类型别名、错误类型都算）。
- 同一枚举内选项**不能重复**。
- 枚举选项**至少 1 个**（`enum Empty { }` 是编译错误）。
- 单行模式不允许前导/尾随逗号；多行模式的选项之间不能写逗号。
- `enum` **只能定义在包级作用域**；函数或块内声明 enum 是编译错误。
- 选项名风格自由（推荐 PascalCase），不参与包级命名/可见性判定。

被判为非法的写法：

```nsr
enum Status
{
    Pending
    Pending      // 编译错误：枚举选项 'Pending' 重复
}

enum Status
{
    Pending,
    Done,        // 编译错误：多行枚举的选项之间不能用 ',' 分隔
}

enum Status { Pending Done }   // 编译错误：单行枚举的选项之间必须用 ',' 分隔

enum Empty { }                 // 编译错误：枚举至少需要 1 个选项

enum Color { Red
    Green }                    // 编译错误：'{' 后必须换行、'}' 必须独占一行
```

## 2.1 变体携带载荷

枚举变体可以携带**载荷字段**（D331），用于表达「种类有限、每种带不同数据」的
值——这是编译器 AST、语法树、结果类型等场景的基本需求。

```nsr
enum Shape
{
    Circle(radius i64)
    Rect(w i64, h i64)
    Empty
}
```

规则：

| 规则 | 说明 |
|---|---|
| 写法 | `变体名(字段名 类型, ...)`，与函数参数同形；类型用**空格**形式（`radius: i64` 是编译错误） |
| 字段分隔 | 单行用 `,`；不允许尾随逗号 |
| 多行 | `(` 后换行、每字段独占一行、**不写逗号**、`)` 独占一行（与通用块规则一致） |
| 空载荷 | `Variant()` 合法，等价于不写 `()` |
| 混用 | 同一枚举里可以既有带载荷变体、也有纯标签变体（如上面的 `Empty`） |
| 自身类型 | 载荷可以是枚举自己（`Node(l Tree, r Tree)`），允许递归 |
| 任意类型 | 载荷可以是标量、字符串、容器、结构体、`Task<T>`/`Chan<T>`、函数值（`F(f fn(i64) : i64)`，绑定后可直接调用） |
| 前向引用 | 载荷可以引用同一包中稍后声明的类型 |
| 字段重名 | 不同变体之间的载荷字段名可以相同（各自独立，互不影响） |

**构造**：带载荷变体必须写成调用形式，载荷无处安放时不能当值用。

```nsr
val a := Shape.Circle(3)        // 正确
val b := Shape.Rect(2, 4)       // 正确
val c := Shape.Empty            // 正确：纯标签变体
val d := Shape.Circle           // 编译错误：携带载荷，必须写成 'Shape.Circle(值, ...)'
val e := Shape.Circle()         // 编译错误：需要 1 个载荷字段，构造时给了 0 个
```

实参类型必须与载荷字段类型一致，错误会指明变体与字段。

**解构**：只有 `match` 模式可以绑定载荷，其他位置不提供解构语法。

```nsr
fn area(s Shape) : i64
{
    r> match s
    {
        Shape.Circle(r) => r * r * 3
        Shape.Rect(w, h) => w * h
        Shape.Empty => 0
    }
}
```

- 绑定变量是分支体作用域内的**只读局部变量**，类型即对应载荷字段的类型，
  分支结束时按常规规则释放（字符串/容器/结构体会自动回收）。
- 绑定个数必须与变体声明的载荷字段数一致；**不用**的槽写 `_` 占位。
- 纯标签变体**不能**写绑定实参（`Shape.Empty(x)` 是编译错误）。
- 只写变体名（`Shape.Circle => ...`）也合法，表示不绑定任何载荷。
- 穷尽性按**变体名**判断，与 `{}` 里绑定哪些字段无关。

```nsr
match t
{
    Token.Kw(_) => { ... }        // 只关心种类，忽略载荷
    Token.Num(v) => { ... }       // 绑定载荷
}
```

**表示与语义**：

- 不含载荷字段的枚举仍是**纯标签值**，零额外开销。
- **只要有一个变体带载荷，整个枚举**按「标签 + 载荷槽」的句柄值表示
  （与 `Option<T>` 相同的内存模型），因此同一枚举不会出现两种表示。
- **本体大小按最大变体分配**：`(1 + 最大变体的字段数) × 8` 字节。
  各变体共用这段空间——这是 Rust enum 的做法，避免按"所有变体字段的并集"
  分配造成巨大浪费（56 变体 / 166 字段的 AST 枚举实测相差约 28 倍）。

  ```nsr
  enum Node
  {
      Ident(name string)                 // 1 个字段
      Binary(l Node, op string, r Node)  // 3 个字段 ← 最大
  }
  // 每个 Node 本体 = (1 + 3) × 8 = 32 字节，三种变体大小一致
  ```

  字段在变体内按**位置**共享偏移（第 i 个字段恒在 `(1+i)×8`），
  所以释放/克隆时必须先读 tag 才知道当前变体真正占用哪些槽。
- 载荷随枚举值一起移动/克隆/释放；存入容器、作为返回值、跨函数传递都安全。
- **带载荷枚举是移动类型**（与结构体、容器一致）：赋值、传参、作为载荷
  都会转移所有权，源变量此后不可使用。纯标签枚举是标量，按值复制。
- 载荷实参若是区域上的局部值（如数组字面量、局部 `val mut` 数组），
  构造时自动晋升为独立句柄副本，保证枚举值的析构安全。
- `==` / `!=`：**纯标签枚举**按值比较（合法）；**带载荷枚举**是编译错误
  （本体是句柄对象，`==` 只会比较句柄，语义上毫无意义）——用 `match` 逐变体判定。

**典型用法**：表达「封闭的异构集合」——种类固定、各带不同数据、需要穷尽处理。
这是编译器诊断、AST 节点、消息/事件等场景的核心需求：

```nsr
enum Diag
{
    Syntax(file string, line i64, msg string)
    TypeMismatch(expect string, got string)
    Note(msg string)
}

impl Diag
{
    fn self render() : string
    {
        r> match self
        {
            Diag.Syntax(f, l, m) => f + ":" + fmt.ToString(l) + ": " + m
            Diag.TypeMismatch(e, g) => "期望 " + e + "，得到 " + g
            Diag.Note(m) => "提示: " + m
        }
    }
}

val mut ds []Diag = []
ds.push(Diag.Syntax("a.nsr", 12, "缺少 '}'"))
for i < ds.len()
{
    fmt.Println(ds[i].render())    // 从容器取出后可直接调方法
}
```

与「接口 + 泛型约束」的分工见 [17_interface.md](17_interface.md)：接口回答
「不关心是什么类型，只要它有这个方法」（种类开放）；带载荷枚举回答
「我知道就这几种，每种带不同数据」（种类封闭、可穷尽分派）。

## 2.2 泛型枚举（D380）

枚举可以带**泛型类型参数**，载荷字段引用这些参数，用于表达「泛型变体类型」
——如 `Maybe<T>`、`Result<T, E>`、`Tree<T>`、泛型 AST：

```nsr
enum Maybe<T>
{
    None
    Some(v T)
}

enum Result<T, E>
{
    Ok(v T)
    Err(e E)
}

// 递归泛型枚举
enum Tree<T>
{
    Leaf(v T)
    Node(l Tree<T>, r Tree<T>)
}
```

### 2.2.1 构造与使用

泛型枚举的变体在**使用处**按具体类型实参单态化。构造时写显式类型实参，
或让编译器从上下文（类型注解 / 实参）推断：

```nsr
// 显式类型实参
val m := Maybe<i64>.Some(42)
val t := Tree<string>.Node(Tree<string>.Leaf("a"), Tree<string>.Leaf("b"))

// 上下文推断：从注解的 Maybe<i64> 推出 T=i64
val m2 Maybe<i64> = Maybe.Some(42)
```

`match`、载荷解构、方法调用与普通枚举完全一致：

```nsr
fn unwrap(m Maybe<i64>) : i64
{
    r> match m
    {
        Maybe.Some(v) => v
        Maybe.None => 0
    }
}
```

### 2.2.2 单态化语义

- 每个具体实参组合（`Maybe<i64>`、`Maybe<string>`、`Tree<i64>`）都是**独立的
  具体枚举类型**，各自有独立的布局（本体大小按该实例的最大变体字段槽数）
  与独立的释放/克隆描述串。
- 类型参数可出现在载荷字段类型中（含嵌套：`Node(l Tree<T>, r Tree<T>)`）。
- 类型参数可带约束（`enum Box<T: Display> { V(v T) }`），实例化时校验实参
  实现该接口（与泛型函数 / 泛型结构体同一机制）。
- 泛型枚举与泛型结构体一致：跨包可用；`impl` 块可对泛型枚举写方法
  （`impl<T> Maybe<T> { ... }`）。
- 与 `Option<T>` 的关系：`Option<T>` 是语言内建的、编译器特判的 `Maybe` 变体；
  用户泛型枚举提供同一能力且可自定义更多变体。

## 3. 访问选项

只能通过 `枚举名.选项名` 访问：

```nsr
val a Color = Color.Red     // 合法
val b Color = Red           // 编译错误：未定义的标识符 'Red'
```

选项名不进入外层命名空间，不同枚举可以拥有同名选项（`A.X` 与 `B.X` 互不相同）。

**跨包访问**：导入包中全局导出的枚举（PascalCase）写全限定名：

```nsr
import "example/colors"

val c colors.Color = colors.Color.Red
```

类型注解、函数参数/返回类型写 `colors.Color`，选项写
`colors.Color.Red`，`match` 模式与 `==` 比较同样使用全限定名。
「本包共享」与「本文件私有」枚举不能跨包使用（见命名与可见性）。

## 4. 枚举变量

```nsr
val dir Direction = Direction.Up   // 显式类型
val dir2 := Direction.Up           // 类型推导：Direction
```

类型检查规则：

- 枚举值必须属于对应的枚举类型：
  `val c Color = Direction.Up` → 编译错误（`'enum Direction'` 不能初始化为 `'enum Color'`）。
- **枚举类型之间互不兼容**，即使选项名相同。
- 枚举**不能隐式转成整数**，整数也不能隐式转成枚举：
  `val n i32 = dir`、`val d Direction = 2` 都是编译错误。
- 同一枚举类型可以直接用 `==` / `!=` 比较；不同枚举比较是编译错误：
  `if c == d` → `比较运算 '==' 要求相同类型`。

枚举可以作函数参数、返回值、结构体字段、数组元素与 Map 值。

**零值**：未初始化的枚举变量、结构体中的枚举字段，其值为枚举声明中的
**第一个选项**。若第一个选项携带载荷，其载荷字段取各类型的零值
（`0` / `false` / `""` / 空容器）。

## 5. `match`

`match` 是枚举的唯一匹配结构，**主体仅支持多行代码块**。

> 枚举**不能**作为 `switch` 的 subject（`switch` 只接受 `i64`/`f64`/`string`/`bool`）。
> 原因是两者职责不同：`match` 是枚举的穷尽分派（可绑定载荷、强制覆盖全部变体），
> `switch` 是简单值匹配。详见 [06_switch.md](06_switch.md) §1。

```nsr
val dir Direction = Direction.Up

match dir
{
    Direction.Up => { }
    Direction.Down => { }
    Direction.Left => { }
    Direction.Right => { }
}
```

布局规则：

- `match` 块的 `{` 后必须换行（不能写 `match dir { … }` 单行形式）。
- `match` 块的 `}` 必须独占一行。
- 每个分支写成 `模式 => { 代码块 }`；分支的代码块本身可以是单行 `{ }` 或多行。

### 5.1 穷尽检查

没有通配分支时，`match` 必须覆盖枚举的全部选项：

```nsr
enum Color { Red, Green, Blue }

match c
{
    Color.Red => { }
    Color.Green => { }
}
// 编译错误：match 未覆盖所有枚举选项：缺少 Color.Blue
```

### 5.2 通配分支 `_`

```nsr
match dir
{
    Direction.Up => { }
    _ => { }
}
```

- `_` 只能出现一次。
- `_` 必须放在最后。
- 只有 `_` 一个分支是合法的（覆盖全部选项）。
- 同一分支模式不能重复（`Color.Red` 写两次是编译错误）。
- 语句位置的 `match` 不产出值，分支中直接写 `y>` 是编译错误
  （值位置用法见 §5.6）。
- 分支块遵循通用块布局：单行整块，或多行时 `{` 后换行、`}` 独占一行。
- subject 必须是枚举类型；普通整数/字符串等不能作为 subject。

```nsr
match dir
{
    _ => { }
    Direction.Up => { }   // 编译错误：通配分支 _ 必须放在最后
}
```

### 5.3 模式必须属于被匹配的枚举

```nsr
enum Color { Red, Green }
enum Direction { Up, Down }

match c            // c 是 Color
{
    Direction.Up => { }   // 编译错误：模式类型不匹配
}
```

其他枚举的同名选项不能用来“顶替”覆盖，也不会让穷尽检查通过。

### 5.4 载荷绑定

带载荷的变体在模式里写实参列表来绑定载荷（详见 §2.1）：

```nsr
match shape
{
    Shape.Circle(r) => { }        // 绑定半径
    Shape.Rect(w, h) => { }       // 绑定两个字段
    Shape.Empty => { }            // 纯标签变体不写实参
}
```

- 绑定个数必须等于该变体的载荷字段数（用 `_` 跳过不需要的位置）。
- 纯标签变体写绑定实参是编译错误。
- 只写变体名表示不绑定，合法。
- 绑定变量在分支体内只读，分支结束时按常规规则释放。

### 5.5 分支作用域

每个分支的代码块有独立作用域，分支内声明的变量不会泄漏到 `match` 之后，
也不会与另一个分支同名变量冲突。

### 5.6 值位置的 `match` 表达式

`match` 也可以作为表达式，在值位置使用分支产出的值，规则与 `switch`
表达式一致：

```nsr
enum Color
{
    Red
    Green
    Blue
}

fn label(c Color) : string
{
    r> match c
    {
        Color.Red => { y> "red" }
        Color.Green => { y> "green" }
        Color.Blue => { y> "blue" }
    }
}

fn main()
{
    val c := Color.Green
    val name := match c
    {
        Color.Red => { y> "red" }
        Color.Green => { y> "green" }
        Color.Blue => { y> "blue" }
    }
    fmt.Println(name)    // green
}
```

- 值位置包括 `val` 初始化、赋值右侧、`r>` 返回值、调用实参、数组/Map
  元素等。
- 每个分支（含 `_` 通配分支）顶层**有且仅有一个 `y>`**，其值就是该分支
  的结果。
- `y>` 的值可以是分支代码块内声明的局部变量；类型按该分支作用域推断。
- 所有分支的 `y>` 值类型必须一致，且不能是 `void`。
- 穷尽检查不变：没有 `_` 时必须覆盖全部选项。
- 语句位置仍按 §5 的规则处理：分支中不允许 `y>`。
- `match` 表达式可以嵌套（例如分支的 `y>` 再写一个 `match`）。
- 函数体末尾直接写 `match` **不会**隐式返回；需要返回值时写 `r> match ...`
  或让分支块内用 `r>` 结束函数。

### 5.7 无块简写 `模式 => 表达式`

值位置的 `match` 分支可以省略代码块，直接写表达式：

```nsr
val name := match c
{
    Color.Red => "red"
    Color.Green => "green"
    Color.Blue => "blue"
}
```

`模式 => 表达式` 与 `模式 => { y> 表达式 }` 完全等价：

- **仅限值位置**（`val` 初始化、赋值右侧、`r>`、调用实参、数组/Map 元素等）。
  语句位置的 `match` 分支必须写代码块，写无块简写是编译错误。
- 表达式必须与 `=>` **写在同一行**；表达式本身可以跨行（例如右侧是嵌套
  `match` 或结构体字面量）。
- 分支之间**不能用逗号**分隔（与代码块分支一致）。
- 无块简写的右侧本身就是该分支的产出值，**不能再写 `y>`**
  （`Color.Red => y> 1` 是编译错误）。
- 类型一致性、穷尽检查、通配分支 `_` 的规则不变；无块与带块分支可以混用。
- 结构体字面量可直接作为表达式：`Color.Red => Point { x: 1, y: 2 }`。

```nsr
fn pick(c Color) : i64
{
    r> match c
    {
        Color.Red => 1
        Color.Green => {
            val k := 2
            y> k
        }
        _ => 0
    }
}
```

## 6. `match` 与函数

```nsr
fn move(dir Direction)
{
    match dir
    {
        Direction.Up => { }
        Direction.Down => { }
        Direction.Left => { }
        Direction.Right => { }
    }
}
```

`match` 可以出现在函数体内任意语句位置；分支块内的 `r>` 按所在函数返回类型检查。
值位置用法（`r> match ...`、`val x := match ...`）见 §5.6。

## 7. 完整示例

```nsr
package main

import "fmt"

enum Direction
{
    Up
    Down
    Left
    Right
}

fn describe(dir Direction)
{
    match dir
    {
        Direction.Up => { fmt.Println("up") }
        Direction.Down => { fmt.Println("down") }
        Direction.Left => { fmt.Println("left") }
        Direction.Right => { fmt.Println("right") }
    }
}

fn main()
{
    val dir := Direction.Left
    describe(dir)
}
```

## 8. 当前不支持

| 特性 | 状态 | 说明 |
|---|---|---|
| 携带数据的选项 | ✅ 支持 | 见 §2.1：`Circle(radius i64)` + `match` 绑定 `Shape.Circle(r)`（D331） |
| `error` 声明 / 错误枚举 | 不设计 | 错误是 `!T` 声明式：函数签名写 `!DBError`，错误值写 `DBError::ConnectionFailed`，编译器自动建全局错误索引表，没有 `error` 关键字。见 [03_错误处理/README.md](../03_错误处理/README.md) |
| 自动整数编号 / 隐式整数转换 | 不支持 | 枚举不退化为整数常量 |
| 字符串自动转换 | 不支持 | 需要文本时用 `match` 分支显式输出 |
| 枚举继承 / 动态枚举 | 不支持 | 枚举是编译期固定的选项集合 |
| 块级 enum | 不支持 | enum 只能定义在包级作用域 |

## 9. 符合性用例

`examples/test/conformance/enum/`（66/66）：

| 用例 | 判定点 |
|---|---|
| `01_enum_define_multiline` | 多行定义 + `Color.Red` 访问 + 穷尽 match |
| `02_enum_define_singleline` | 单行定义（逗号分隔）+ 显式类型 |
| `03_duplicate_variant_reject` | 选项重复拒绝 |
| `04_multiline_comma_reject` | 多行枚举用逗号拒绝 |
| `05_singleline_missing_comma_reject` | 单行枚举缺逗号拒绝 |
| `06_empty_enum_reject` | 空枚举拒绝 |
| `07_layout_reject` | `{` 后换行、`}` 独占行 |
| `08_duplicate_type_name_reject` | 枚举名与结构体重名拒绝 |
| `09_cross_enum_assign_reject` | 跨枚举赋值拒绝 |
| `10_cross_enum_compare_reject` | 跨枚举比较拒绝 |
| `11_match_pattern_wrong_enum_reject` | 模式属于其他枚举拒绝 |
| `12_match_singleline_reject` | `match` 单行主体拒绝 |
| `13`–`33` | 零值首选项、未知选项拒绝、单行尾随逗号拒绝、局部 enum 拒绝、穷尽/空 match、纯通配、跨类型赋值/比较、容器与函数中的枚举、字段 subject、subject 只求值一次、重复模式、`y>` 拒绝、分支布局、非枚举 subject、通配重复/位置、小写选项允许、结构体零值字段 |
| `34`–`38` | 单行分支体、枚举转 i64 拒绝、同枚举 `==`/`!=`、分支 `r>` 返回 |
| `36_match_expression` | `val label := match ...` 值位置、分支 `y>` 产出字符串 |
| `39_match_expression_return` | `r> match ...` 返回枚举值，类型推断为枚举 |
| `40_match_expression_wildcard` | 通配分支也用 `y>` 产出值 |
| `41_match_expression_missing_yield_reject` | 值位置分支缺少 `y>` 拒绝 |
| `42_match_expression_type_mismatch_reject` | 分支 `y>` 类型不一致拒绝 |
| `43_match_nested_and_argument` | `match` 嵌套 + 作为调用实参 |
| `44_match_expression_in_literals` | `match` 作为数组元素、Map 值与结构体字段 |
| `45_match_expression_branch_local` | 分支 `y>` 产出分支内声明的局部变量 |
| `46_match_arrow_shorthand` | 无块简写：val / r> / 调用实参 / 通配 / 结构体字面量 / 与块分支混用 |
| `47_match_arrow_shorthand_statement_reject` | 语句位置无块简写拒绝 |
| `48_match_arrow_shorthand_type_mismatch_reject` | 简写产出值类型不一致拒绝 |
| `49_match_arrow_shorthand_layout_reject` | 简写换行与逗号拒绝 |
| `50_match_arrow_shorthand_nested_yield_reject` | 简写右侧再写 `y>` 拒绝 |
| `51_payload_basic` | 载荷构造 + 穷尽 match 绑定（含无载荷变体混用） |
| `52_payload_recursive` | 递归载荷 `Tree.Node(l Tree, r Tree)`：求值、深度、循环内构造释放 |
| `53_payload_string_container` | 字符串载荷 + 存进数组 + 跨函数 + 分支绑定后拼接（ASan 覆盖引用计数） |
| `54_payload_arity_reject` | 构造实参数量不符拒绝 |
| `55_payload_as_value_reject` | 带载荷变体当纯标签值用拒绝 |
| `56_payload_match_binding_reject` | 模式绑定个数与载荷字段数不符拒绝 |
| `57_payload_zero_value` | 零值 = 首变体 + 载荷零值（`val mut` 与结构体字段两条来源） |
| `58_enum_impl_method` | 枚举 `impl` 方法（返回 bool/string/枚举本身）+ 带载荷枚举方法与链式调用 |
| `59_payload_move_semantics` | 载荷是移动类型：嵌套构造转移所有权，循环内构造释放配对（ASan 覆盖 double-free） |
| `60_payload_arena_array` | 局部区域数组作载荷时晋升为句柄副本（ASan 覆盖 bad-free） |
| `61_payload_closed_dispatch` | 封闭异构集合：存容器、取出后调 `impl` 方法、`r> match` 字符串拼接 |
| `62_payload_fn_return` | 函数返回带载荷枚举后调 `impl` 方法 |
| `63_closure_capture` | 闭包捕获枚举 + 体内 `match` / `switch` / 方法调用 |
| `64_payload_eq_reject` | 带载荷枚举 `==` 拒绝（纯标签枚举仍可比较） |
| `65_payload_fn_value` | 载荷是函数值，`match` 绑定后直接调用 |
| `66_payload_multiline_layout` | 多行载荷写法 + 三变体本体大小一致 + 递归载荷 |

本章即枚举的权威规范；符合性用例见 `examples/test/conformance/enum/`（66/66）；
跨包带载荷枚举见 `package/27_crosspkg_payload_enum`。
