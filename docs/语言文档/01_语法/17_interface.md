# 接口

> 本章描述当前实现提供的**接口/约束**能力。早期设计稿中并无接口规范，
> 接口属于已实现的扩展；本章以当前编译器行为为准，后续规范变化时同步修订。

## 1. 定位

- **接口（interface）**声明一组方法签名，用于：
  1. 泛型类型参数的**约束**（`<T: fmt.Display>`）；
  2. 标准库的格式化协议（`fmt.Display`）。
- 接口是**编译期**机制：泛型按实例单态化，接口方法调用在实例化后按具体类型
  静态解析，没有虚表与运行时开销。
- **接口不是值类型**：不能写 `val x Drawable` / `fn f(x Drawable)`，
  也没有运行时多态。需要「一组不同类型放在一起统一处理」时，用
  **带载荷枚举**（[16_enum.md](16_enum.md) §2.1）——它表达的是**封闭**集合，
  种类固定且能穷尽 `match` 分派；接口表达的是**开放**约束，种类不限但只能
  在泛型里静态使用。

| 需求 | 用什么 |
|---|---|
| 泛型函数/结构体要求实参具备某方法 | 接口约束 `<T: Drawable>` |
| 一组异构值存进同一个容器、统一分派 | 带载荷枚举 + `match` |
| 运行时按类型动态调用（虚表） | 不支持（设计如此） |

```nsr
interface Drawable {
    fn draw(self) : string
}
```

规则：

| 规则 | 说明 |
|---|---|
| 包级声明 | `interface` 只能出现在包级作用域 |
| 方法列表 | 花括号内仅包含方法签名（`fn name(...) : 返回类型`），不能有函数体 |
| 命名 | 与类型一致：首字母大写（PascalCase）可跨包使用 |
| 包内唯一 | 同一包内接口名不能与结构体/枚举/别名重名 |
| 跨包 | 导入包的接口写 `包名.接口名`（也可用导入别名）；短名同样可用 |

## 2. 实现接口

用 `impl 类型 : 接口` 绑定实现，方法体由普通 `impl` 方法提供：

```nsr
package main

import "fmt"

struct Item {
    name string
    count i64
}

impl Item : fmt.Display {
    fn self toString() : string {
        r> fmt.Sprintf2("{}x{}", self.name, self.count)
    }
}
```

规则：

- 接口可写**包限定名**（`fmt.Display`），也可用导入短名（`Display`）。
- `impl` 必须实现接口声明的**全部方法**，缺一个即编译错误：
  `类型 'X' 未实现接口 'fmt.Display' 的方法 'toString'`。
- 接口名未定义时报 `接口 'X' 未定义`。
- 一个类型可以同时实现多个接口（写多个 `impl 类型 : 接口` 块）。

## 3. 泛型约束

约束的语法与规则在 [15_generics.md](15_generics.md) §2「类型参数约束」有完整
说明；本章只讲**接口侧**的语义。一句话：`<T: 接口名>` 限定实参必须实现该接口，
函数、泛型结构体、泛型 impl 都可用。

```nsr
fn describe<T: fmt.Display>(value T) : string {
    r> "value=" + value.toString()
}
```

- 约束在**单态化时**检查：实参类型未实现该接口时报
  `类型 'Item' 未实现约束接口 'fmt.Display'（类型参数 T）`。
- 约束支持包限定名（`fmt.Display`）与短名（`Display`）。
- 约束方法在泛型体内可直接调用：`value.toString()`。

## 4. 只读语义

- 接口方法接收者 `self` 默认**只读**（`fn self toString()`）；修改接收者需
  `fn self mut 方法名()`（与普通方法一致）。
- 把结构体传给 `fmt.Println` / `fmt.ToString` 或约束泛型函数**不转移所有权**：
  打印后变量仍可继续使用。
- 若方法把 `self` 整体返回或存入容器（接收者逃逸），调用点需要转移所有权；
  编译器按方法体做参数效果分析自动判定。

## 5. 与标准库的关系

- `fmt.Display` 是标准库定义的格式化接口：

```nsr
interface Display {
    fn toString(self) : string
}
```

- 内置类型（整数、浮点、`bool`、字符串）**自动实现** `Display`，用户类型需显式
  `impl` 才能交给 `fmt.Println` / `fmt.ToString` / `fmt.Sprintf*`。
- 未实现 `Display` 的结构体传给 `fmt.Println` 会得到编译错误而不是隐式输出。

## 6. 当前限制

- 接口只有**编译期约束**作用：不能把接口当作变量类型声明（`val x Drawable` /
  `fn f(x Drawable)`），也没有运行时多态/虚表。把接口名用作值/类型标注会被
  明确拒绝（`接口 'X' 不能作为值类型（当前不支持动态派发）`）。
- 接口不能继承其他接口（`interface X : Y` → `V1 不支持接口嵌入`），
  方法不能带默认实现（→ `接口方法只允许签名，不能有方法体`）。
- 一个类型只能实现一个接口（`impl T : A, B` → `V1 不支持一个类型实现多个接口`）。
- 约束只能写一个接口（`T: A + B` → `V1 不支持多重约束`）。
- `impl T : I` 会按**签名**校验实现方法（参数个数/参数类型/返回类型），不只看方法名；
  泛型 impl（`impl<T> Box<T> : I`）在实例化时按签名校验（类型参数替换后比对），
  并登记实现关系供泛型约束使用。

## 7. 符合性用例

`examples/test/conformance/interface/`：

| 用例 | 判定点 |
|---|---|
| `01_display_impl` | `impl Item : fmt.Display` 后 `Println`/`ToString` |
| `02_generic_constraint` | `<T: fmt.Display>` 约束 + 泛型体内调用约束方法 |
| `03_short_interface_name` | 导入后使用短接口名 `Decl`/`Display` |
| `04_missing_method_reject` | 缺少接口方法必须编译失败 |
| `05_print_no_move` | 打印/传参不转移所有权，可重复使用 |
| `06_signature_match` | 签名完全一致的实现通过 |
| `07_param_count_reject` | 参数个数与接口不符 → 拒绝 |
| `08_param_type_reject` | 参数类型与接口不符 → 拒绝 |
| `09_return_type_reject` | 返回类型与接口不符 → 拒绝 |
| `10_interface_value_reject` | 接口作值/参数类型 → 拒绝 |
| `11_interface_embed_reject` | 接口嵌入 `interface X : Y` → 拒绝 |
| `12_default_method_reject` | 接口方法带方法体 → 拒绝 |
| `13_multi_interface_impl_reject` | `impl T : A, B` → 拒绝 |
| `14_multi_constraint_reject` | 多重约束 `T: A + B` → 拒绝 |
| `15_generic_impl_signature` | 泛型 impl `impl<T> Box<T> : Display` 按签名实现、可打印 |
| `16_generic_impl_signature_reject` | 泛型 impl 返回类型与接口不符 → 拒绝 |
