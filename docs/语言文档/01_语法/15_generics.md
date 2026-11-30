# 泛型 `<>`

## 1. 定位

泛型是**编译期类型参数化**：声明的类型参数在调用/实例化处被替换为具体类型，
编译器为每个具体类型组合生成独立的机器码（纯单态化），运行时没有额外开销。

- 声明和调用使用**同一套尖括号语法**：声明 `fn f<T>(…)`，调用 `f<i64>(…)`。
- 类型参数只能出现在泛型声明的作用域内（参数类型、返回类型、结构体字段类型、
  impl 方法签名）。
- 类型参数默认接受任意类型，也可以用 `: 接口名` 限定必须实现的接口
  （见 §2「类型参数约束」，D296）。

## 2. 泛型函数

```nsr
package main

import "fmt"

fn identity<T>(x T) : T
{
    r> x
}

fn main()
{
    val a := identity(42)          // 推断 T = i64
    val b := identity<string>("hi") // 显式指定 T = string
    fmt.Println(fmt.ToString(a))
    fmt.Println(b)
}
```

规则：

- 类型参数写在**函数名之后**：`fn name<T>(…)`。
- 多个类型参数用逗号分隔：`fn pair<A, B>(a A, b B) : string`。
- 类型参数可以用作参数类型、返回类型、以及函数体内的类型。
- 单字母大写类型参数（`T`、`A`、`B`、`K`、`V`、`E`）是命名规范中
  ≥3 字符规则的**豁免项**（见 [05_naming.md](05_naming.md)）。

### 类型参数约束（D296）

类型参数可以限定必须实现的接口（**V1 正式特性**，接口细节见
[17_interface.md](17_interface.md) §3）：

```nsr
interface Display
{
    fn toString(self) : string
}

fn describe<T: Display>(v T) : string    // T 必须实现 Display
{
    r> "got " + v.toString()             // 函数体内可直接调用约束方法
}

struct Box<T: fmt.Display>               // 泛型结构体同样可带约束
{
    v T
}

impl<T: fmt.Display> Box<T>              // 泛型 impl 的类型参数也带约束
{
    fn self show() : string
    {
        r> fmt.ToString(self.v)
    }
}
```

规则：

- 语法是 `<T: 接口名>`，接口可写包限定形式（`<T: fmt.Display>`）。
- 多个类型参数各自决定带不带约束：`<T: Display, U>` 合法。
- **约束在实例化处校验**：实参类型未实现约束接口即编译错误
  `类型 'X' 未实现约束接口 'Y'（类型参数 T）`。**即使函数体根本没用约束方法
  也会报**——约束是签名承诺，不是「用了才检查」。
- 内建类型（`i64`、`string` 等）天然满足 `fmt.Display`，不需要用户写 `impl`。
- 约束只限制「能传什么」，不改变单态化方式：仍然是每个具体类型一份机器码。
- **V1 不支持多重约束** `T: A + B`（编译期报错，见 `interface/14`）；需要多个
  能力时请把它们并进同一个接口。

用例：`generics/61`（函数约束正例）、`generics/62`（函数约束反例，函数体
不用方法也拒绝）、`generics/63`（泛型结构体 + 泛型 impl）、
`generics/64`（内建类型满足约束）、`interface/02`（包限定接口约束）。

## 3. 泛型结构体

```nsr
package main

import "fmt"

struct Pair<A, B>
{
    first  A
    second B
}

fn main()
{
    val p := Pair<i64, string> { first: 42, second: "hello" }
    val q Pair<i64, i64> = Pair { first: 1, second: 2 }
    fmt.Println(fmt.ToString(p.first))
    fmt.Println(q.second)
}
```

- 类型参数写在**结构体名之后**，字段类型可以使用类型参数。
- 实例化写 `Pair<i64, string>`；省略类型实参时由字段值推断（`Pair { … }`）。
- 也允许用**赋值目标的类型注解**提供类型实参：
  `val q Pair<i64, i64> = Pair { first: 1, second: 2 }`。

### 3.4 嵌套泛型类型实参（D304）

类型实参本身可以是泛型实例。实例化是**递归**的：内层先实例化，外层拿它的
规范名当实参。

```nsr
struct Box<T>
{
    value T
}

struct Pair<A, B>
{
    first A
    second B
}

val b Box<Box<i64>> = Box<Box<i64>> { value: Box<i64> { value: 1 } }
val p Pair<Box<i64>, i64> = Pair<Box<i64>, i64> { first: Box<i64> { value: 1 }, second: 2 }
val c := identity<Box<i64>>(b)        // 泛型函数的显式类型实参同理
val d := Box<Box<Box<i64>>> { … }     // 任意深度
```

规则：

- 规范名保留尖括号：`Box<Box<i64>>`。两个实例身份不同
  （`Box<Box<i64>>` ≠ `Box<i64>`），字段/方法各自单态化。
- 多参数时按**顶层逗号**切分：`Pair<Box<i64>, i64>` 的两个实参是
  `Box<i64>` 与 `i64`（内层逗号不算分隔符）。
- `>>` / `>>>` 在词法层被合并成一个右移 token：内层只关闭自己那一层，
  余下的 `>` 留给外层依次消费。
- **内建并发泛型同样适用**：`Chan<Option<i64>>`、`Task<Option<i64>>`
  都可以用（`Chan` 的元素描述符与 `Task` 的结果类型按同样的递归规则生成）。
- **容器类型作类型实参也可用（D305）**：`Box<[]i64>`、`Box<[3]i64>`、
  `Box<map[string]i64>`、`Pair<[]i64, string>` 都能实例化。
  实现要点：特化函数名会拼进 LLVM 符号，而 NIR 类型名里的 `[]`、`*`、`<`、`,`
  在 LLVM 标识符里非法（`@identity_[]i64` 会直接报 "expected '(' in call"），
  因此后缀统一过 `mangleSymbol`：`[]i64` → `_LB__RB_i64`、`i8*` → `i8_P_`、
  `Box<i64>` → `Box_LT_i64_GT_`。**类型实参本身仍是源码规范名**
  （`Box<[]i64>`），只有符号名被修饰。

## 4. 泛型 `impl` 块

`impl` 块重复声明结构体的类型参数：

```nsr
package main

import "fmt"

struct Pair<A, B>
{
    first  A
    second B
}

impl<A, B> Pair<A, B>
{
    fn new(a A, b B) : Pair<A, B>
    {
        r> Pair<A, B> { first: a, second: b }
    }

    fn self get_first() : A
    {
        r> self.first
    }

    fn self get_second() : B
    {
        r> self.second
    }
}

fn main()
{
    val p := Pair<i64, string>.new(42, "hello")
    fmt.Println(fmt.ToString(p.get_first()))
    fmt.Println(p.get_second())
}
```

- 静态方法与实例方法都支持，`self` 的只读/可变规则与普通 impl 相同。
- 静态调用写 `Pair<i64, string>.new(…)`，类型实参由结构体实例决定。
- `impl` 目标类型（如 `Pair<A, B>`）中出现的结构体类型参数，必须在
  `impl<…>` 中声明：`impl<A> Pair<A, B>` 的 `B` 未声明，编译报错。
- 类型参数必须在 `impl` 类型或方法签名中被使用（与函数/结构体同一规则）。
- **V1 只支持全参数 impl**：`impl` 声明的类型参数数量必须与结构体模板一致，
  且目标类型按位置逐一对应，例如 `impl<X, Y> Pair<X, Y>`（允许重命名）。
  V1 明确禁止：
  - 部分特化：`impl<A> Pair<A, i64>`、`impl<A> Pair<A, A>`、
    `impl<A, B> Pair<B, A>` 均报错；
  - 具体化实例：`impl Pair<i64, string>` 报错（必须写类型参数）。
- 同一泛型结构体可以拆分为多个泛型 `impl` 块；不同方法全部生效。
- 同一方法名不能出现在多个泛型 `impl` 块中；重复定义直接报错，
  不依赖解析顺序或 impl 块先后。

## 5. 类型推断

调用处优先**自动推断**，只在推断失败时才需要显式指定（推断优先）。

| 场景 | 写法 | 推断来源 |
|---|---|---|
| 函数调用 | `identity(42)` | 实参类型 |
| 函数调用（显式） | `identity<i64>(42)` | 显式类型实参优先 |
| 结构体字面量（显式） | `Box<i64> { value: 42 }` | 显式类型实参 |
| 结构体字面量（推断） | `Box { value: 42 }` | 字段值类型 |
| 赋值推断 | `val b Box<i64> = Box { … }` | 赋值目标注解 |

推断规则：

1. **参数推断**：从调用实参的类型推导类型参数。推断按形参类型模式**递归匹配**：
   `T`、`[]T`、`map[K]V`、`Pair<A, B>`、`Box<T>` 等位置都参与推断；
   结构体字面量的字段值按字段类型模式使用同一套规则。
2. **一致性检查**：同一类型参数在所有出现位置必须推断为**同一具体类型**
   （嵌套位置同样适用，如 `fn f<T>(a []T, b T)` 的 `f([1], "s")` 报冲突）。
3. **显式优先**：显式类型实参与实参推断冲突时以显式为准，并报告不一致。
4. **推断失败**：类型参数只出现在返回类型等无法从实参推断的位置时，
   编译器报错并提示显式指定。

推断失败的例子：

```nsoar
fn empty<T>() : []T
{
    r> []T {}
}

fn main()
{
    val xs := empty()   // 编译错误：无法推断类型参数 'T'，请显式指定
}
```

改为 `empty<i64>()` 即可。

## 6. 类型检查规则

| 规则 | 说明 | 诊断 |
|---|---|---|
| 类型参数必须被使用 | 声明后必须出现在参数/返回类型（结构体为字段类型；impl 为类型或方法签名）中 | `类型参数 'T' 未被使用` |
| 类型参数不能嵌套 | `fn foo<T<U>>(…)` 非法 | `类型参数不能嵌套` |
| 类型参数不能重名 | `fn foo<T, T>(…)` 非法 | `类型参数 'T' 重复定义` |
| 类型实参数量必须匹配 | `Box<i64, string>` 用于单参数 `Box` | `类型参数数量不匹配` |
| 泛型类型必须实例化 | `val b Box` / `Box` 作参数/返回/字段非法 | `泛型类型 'Box' 需要类型实参` |
| impl 须声明引用的类型参数 | `impl<A> Pair<A, B>` 的 `B` 未声明 | `类型参数 'B' 未在 impl 中声明` |
| impl 必须全参数 | 部分特化 `impl<A> Pair<A, i64>` / 具体化 `impl Pair<i64, string>` 非法 | `泛型 impl 的类型参数数量必须与结构体模板一致` / `V1 不支持具体化泛型 impl` |
| impl 方法不能重复 | 同名方法出现在多个泛型 impl 块 | `方法 'Pair.f' 重复定义` |
| 推断必须一致 | `add(1, "s")` 中 `T` 冲突 | `类型参数 'T' 的推断冲突` |
| 推断失败必须显式指定 | `empty()` | `无法推断类型参数` |

## 7. 单态化

编译器为每个具体类型组合生成独立代码，相同类型组合只生成一份：

```nsr
fn identity<T>(x T) : T
{
    r> x
}

fn main()
{
    val a := identity(42)      // 单态化生成 identity<i64>
    val b := identity("hello") // 单态化生成 identity<string>
}
```

- 优点：零运行时开销、可内联、类型安全。
- 代价：代码膨胀、编译时间与二进制体积随实例数量增加。
- 缓解：相同类型参数复用同一实例；链接阶段可依赖去重优化。

## 8. 与其他特性的交互

- **`val`**：泛型函数内部的局部变量类型由初始化表达式推断；
  `val y T = x` 这类以类型参数标注的局部变量在单态化后成为具体类型。
- **多返回值**：泛型函数可与多返回值组合，具体返回类型在单态化时确定。
- **错误处理**：泛型函数可声明错误标签，与普通函数规则一致；显式类型实参调用
  （如 `positive<i64>(…) !>`）按基础函数名解析错误组。
- **移动语义**：泛型结构体与普通结构体一样是移动类型，赋值/传参转移所有权。
- **容器返回值**：泛型函数返回 `[]T`、`map[K]V` 或结构体字面量时，
  编译器保证返回值所有权安全地交给调用方（含经其他函数转发的场景），
  调用方直接使用即可，不需要显式克隆。
- **闭包**：泛型函数体内可用类型参数声明闭包返回类型并捕获类型参数值。

## 9. 当前限制

- ~~**类型约束**~~ ✅ **已是 V1 正式特性（D296）**：`<T: 接口名>`，函数、
  泛型结构体、泛型 impl 都支持，实例化处强制校验。规则见 §2「类型参数约束」。
  历史说明：本文档早期按旧规范写过「V1 不提供约束」，与 `17_interface.md` §3
  及实现冲突，2026-11-01 已按实现与接口规范统一为「支持」。
- **内置容器**：`Option<T>` **是内建泛型**（`chan.recv()` 的返回类型，可显式
  书写，构造器 `Option.Some(v)` / `Option.None`，见
  [../04_并发/README.md](../04_并发/README.md) §5）。规范中规划的 `Result<T>`、
  `Vec<T>`、`HashMap<K, V>` 作为标准库容器尚未内置；可按普通泛型结构体自行声明。
- ~~**嵌套泛型类型实参**~~ ✅ **已支持（D304）**：类型实参本身可以是泛型实例，
  内层先实例化，外层用它的规范名作实参。见 §3.4。
- ~~**数组/切片/Map 作类型实参**~~ ✅ **已支持（D305）**：`Box<[]i64>` 等可用，
  符号名经 `mangleSymbol` 修饰。见 §3.4。
- **高阶函数推断**：函数值形参 `f fn(T) : U` 的**返回类型参数**可推断
  （`collections.Map<T, U>`）；参数类型（`fn(T)` 的 T）不参与推断，需由其他
  形参（如 `[]T`）确定。函数值形参按只读借用，调用不转移实参所有权。
- **跨包泛型结构体 / 泛型 impl**：已支持。导入包中的泛型结构体与泛型 impl
  可用限定名实例化与调用（`lib.Box<i64>{ value: 7 }`、`lib.Box<i64>.new(...)`、
  `x.get()`、自定义 `drop`/`clone`），实例身份按「规范包名.短名」隔离，
  本包同名 `Box<T>` 与 `lib.Box<T>` 可并存；别名导入（`g.Box<i64>`）归一化到
  规范包名。泛型函数同样可跨包使用。
  （见 [../07_包与模块/README.md](../07_包与模块/README.md)）

## 10. 符合性用例

`examples/test/conformance/generics/`（60/60 通过）：

| 用例 | 判定点 |
|---|---|
| `01_fn_infer_identity` | 实参推断 + 两种类型单态化 |
| `02_fn_explicit_type_arg` | 显式类型实参 |
| `03_fn_two_type_params` | 多类型参数按位置推断 |
| `04_fn_repeated_type_param` | 同一 `T` 多处出现需一致 |
| `05_struct_explicit_instantiation` | `Box<i64>` 实例化 |
| `06_struct_literal_infer` | 字面量字段值推断 |
| `07_struct_assignment_infer` | 赋值目标注解推断 |
| `08_struct_two_params` | 多类型参数结构体 |
| `09_impl_static_constructor` | 泛型 impl 静态构造 |
| `10_impl_instance_method` | 泛型 impl 实例方法返回 `A`/`B` |
| `11_inference_failure_reject` | 推断失败必须显式指定 |
| `12_struct_type_arg_arity_reject` | 结构体类型实参数量不匹配 |
| `13_fn_type_arg_arity_reject` | 函数类型实参数量不匹配 |
| `14_unused_type_param_reject` | 类型参数未使用 |
| `15_duplicate_type_param_reject` | 类型参数重复定义 |
| `16_inference_conflict_reject` | 同一类型参数推断冲突 |
| `17_nested_type_param_reject` | 类型参数不能嵌套 |
| `18_type_param_naming_single_letter` | 单字母类型参数命名豁免 |
| `19_generic_array_return` | 返回 `[]T`（`dup<i64>` / `dup<string>`） |
| `20_generic_array_return_relay` | 容器返回值经泛型函数转发仍安全 |
| `21_generic_impl_method_array_return` | 泛型 impl 实例方法返回 `[]T` |
| `22_generic_impl_static_array_return` | 泛型 impl 静态方法返回 `[]T` |
| `23_generic_map_param_infer` | 从 `map[string]T` 参数推断 |
| `24_generic_pair_param_infer` | 从 `Pair<A, B>` 参数推断 |
| `25_struct_literal_array_field_infer` | 字面量字段 `[]T` 推断 |
| `26_generic_body_explicit_type_arg` | 泛型体内显式 `identity<T>` |
| `27_generic_error_handler` | 泛型函数错误处理形态 |
| `28_generic_error_explicit_type_arg` | 显式类型实参 + 错误传播 |
| `29_unused_struct_type_param_reject` | 结构体类型参数未使用拒绝 |
| `30_unused_impl_type_param_reject` | impl 类型参数未使用拒绝 |
| `31_impl_undeclared_type_param_reject` | impl 目标中未声明类型参数拒绝 |
| `32_bare_generic_type_reject` | 裸泛型类型名拒绝 |
| `33_multi_instantiation_no_pollution` | 多实例共享函数体互不污染 |
| `34_generic_struct_move` | 泛型结构体移动语义 |
| `35_generic_mut_method` | 泛型 impl 可变方法 |
| `36_generic_field_arg_infer` | 泛型结构体字段参与推断 |
| `37_generic_nested_array_return` | 嵌套数组返回值 |
| `38_generic_closure_capture` | 泛型闭包捕获与返回类型 |
| `39_generic_recursive` | 泛型递归调用 |
| `40_explicit_conflict_reject` | 显式类型实参与实参不一致拒绝 |
| `41_nested_generic_arg` | `Pair<Box<i64>, i64>` 可用（顶层逗号切分，D304） |
| `42_nested_box_box` | `Box<Box<i64>>` 可用（`>>` 词法合并，D304） |
| `43_nested_call_explicit` | `identity<Box<i64>>(x)` 可用（D304） |
| `44_array_type_arg` | `Box<[]i64>` / `Box<[3]i64>` 可用（D305） |
| `67_map_type_arg` | `Box<map[string]i64>` / `Pair<[]i64,string>` 可用（D305） |
| `68_array_type_arg_call` | 数组实参的特化函数名符号安全（`identity<[]i64>`、`Box<[]i64>.get()`，D305） |
| `45_nested_template_field_allowed` | `struct Wrap<T> { inner Box<T> }` 允许 |
| `46_container_of_generic_allowed` | `[]Box<i64>` / `map[string]Box<i64>` 允许 |
| `65_nested_chan_option` | `Chan<Option<i64>>` 收发（D304） |
| `66_nested_deep` | `Box<Box<Box<i64>>>`（`>>>`）与 `Task<Option<i64>>`（D304） |
| `47_impl_partial_concrete_reject` | `impl<A> Pair<A, i64>` 拒绝 |
| `48_impl_partial_repeated_reject` | `impl<A> Pair<A, A>` 拒绝 |
| `49_impl_concrete_reject` | `impl Pair<i64, string>` 拒绝 |
| `50_impl_duplicate_method_reject` | 多个 impl 同名方法重复拒绝 |
| `51_impl_renamed_params_allowed` | `impl<X, Y> Pair<X, Y>` 允许 |
| `52_impl_position_mismatch_reject` | `impl<A, B> Pair<B, A>` 拒绝 |
| `53_multi_impl_blocks_allowed` | 多个 impl 块的不同方法全部生效 |
| `54_generic_readonly_param_borrow` | 泛型只读参数借用，调用后源仍可用 |
| `55_generic_mut_param_move_reject` | 泛型可变参数按移动，调用后源不可用 |
| `56_generic_struct_param_drop` | 泛型结构体可变参数由被调方析构一次 |
| `57_higher_order_map` | `Map<T, U>(arr []T, f fn(T) : U)`：闭包返回类型推断 U、参数只读借用 |
| `58_generic_extra_arg_reject` | 泛型调用实参个数与定义不符 → 拒绝 |
| `59_struct_constraint_ok` | `struct Wrap<T: Display>` 实参实现接口 → 通过 |
| `60_struct_constraint_reject` | 实参未实现结构体类型参数约束 → 拒绝 |
