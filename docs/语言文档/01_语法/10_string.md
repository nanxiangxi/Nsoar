# 字符串 `string`

## 1. 定位

- 字符串是**不可变的 UTF-8 字节序列**，写作 `string`。
- 字符串是**引用类型**（引用计数管理）：赋值、传参、返回都只是增加引用，
  **不转移所有权**，也不会让原变量失效。这一点与数组、Map、结构体不同
  （见 [08_array.md](08_array.md)、[09_map.md](09_map.md)）。
- 任何修改操作（拼接、大小写转换、替换等）都产生**新字符串**，原字符串不变。
- **零值即空串**：未初始化的 `string`、或结构体字面量里未提供的 `string` 字段，
  语义上等价于空串 `""`——与 `""` 比较相等、按空串参与排序比较。
  （实现上这些位置是 null 句柄，但 `==`/`<`/`>` 一律按内容比较，不暴露 null。
  D381 修复了此前「null 字符串与 `""` 比较判不等」的缺陷。）

```nsr
struct Rec { name string, id i64 }
val r Rec = Rec { id: 1 }     // name 未提供 → 零值
r.name == ""                  // true
"".len()                      // 0，r.name.len() 也是 0
```

```nsr
fn main()
{
    val greeting := "Hello"
    val copy := greeting        // 别名：不转移所有权
    val n := greeting.len()     // greeting 仍然可用
    fmt.Println(fmt.ToString(n))
}
```

## 2. 字面量

字符串字面量用**双引号**包围；只支持双引号，反引号原始字符串是编译错误。
单引号用于**字符字面量**（见下节），不能当字符串用：
`val s := 'x'` 得到的是 `u8`（值 120），不是字符串。

```nsr
fn main()
{
    val text := "line1\nline2\tTabbed"
    val quote := "She said: \"hi\""
    val path := "C:\\temp"
    fmt.Println(text)
    fmt.Println(quote)
    fmt.Println(path)
}
```

支持的转义序列：

| 转义 | 含义 |
|---|---|
| `\n` | 换行 |
| `\t` | 制表符 |
| `\r` | 回车 |
| `\0` | NUL 字节 |
| `\\` | 反斜杠 |
| `\"` | 双引号 |
| `\'` | 单引号 |

未定义的转义**保留反斜杠与原字符**，不会报错：

```nsr
fn main()
{
    val raw := "\q"     // 两个字符：反斜杠 + q
    fmt.Println(raw)
}
```

字面量内可以直接换行，换行是字符串内容的一部分：

```nsr
fn main()
{
    val s := "line1
line2"
    fmt.Println(s)      // 输出两行
}
```

> 不要在字符串中使用 `\0`：长度会把它计入，但打印与底层 C 字符串接口会在
> NUL 处截断，结果不一致。

### 2.1 字符字面量 `'a'`

单引号包围**恰好一个字符**，类型是 `u8`（即 `u8`，取值 0..255）：

```nsr
val c u8 = 'a'        // 97
val nl := '\n'          // 10
val q := '\''           // 39
val bs := '\\'          // 92
```

规则：

- 必须**恰好一个**码点；`'ab'` 与 `''` 都是编译错误。
- 转义集与字符串字面量相同：`\n` `\t` `\r` `\0` `\\` `\'` `\"`。
- 码点必须在 `0..255` 内（`u8` 是 `u8`）；超出是编译错误。
- 可与整数比较/运算（`c == 'Z'`、`c + 1`），参与时按 `u8` 的规则。

字符字面量存在的意义：写词法分析器、协议解析这类「逐字节处理」的代码时，
`case ';':` 远比 `case 59:` 可读。它**不是**字符串的另一种写法——
`'a'` 是数值，`"a"` 是字符串。

## 3. 拼接

用 `+` 拼接字符串，操作数**必须都是 `string`**，没有隐式类型转换：

```nsr
fn main()
{
    val name := "Nsoar"
    val version := "1.0"
    val info := name + " v" + version    // 链式拼接
    val empty := "" + info
    fmt.Println(info)
}
```

其他类型参与 `+` 都是编译错误：

```nsr
fn main()
{
    val bad := "count: " + 42   // 编译错误：算术运算 '+' 要求数值类型
}
```

需要数字转字符串时显式调用 `fmt.ToString` / `fmt.Sprintf`（见第 7 节）。

## 4. 比较

`==`、`!=`、`<`、`<=`、`>`、`>=` 都适用于字符串，按**字节序**做字典序比较。
两侧类型必须相同：

```nsr
fn main()
{
    val eq := "abc" == "abc"     // true
    val lt := "abc" < "abd"      // true
    val ge := "b" >= "a"         // true
    fmt.Println(fmt.ToString(eq))
    fmt.Println(fmt.ToString(lt))
    fmt.Println(fmt.ToString(ge))
}
```

```nsr
fn main()
{
    val bad := "a" == 1   // 编译错误：比较运算 '==' 要求相同类型
}
```

需要三向比较结果时用 `strlib.Compare`（返回 `-1` / `0` / `1`）。

## 5. 长度与访问

`s.len()` 返回**字节数**，不是 Unicode 字符数：

```nsr
fn main()
{
    val ascii := "hello"
    val cn := "中文"
    fmt.Println(fmt.ToString(ascii.len()))    // 5
    fmt.Println(fmt.ToString(cn.len()))       // 6（每个汉字 3 字节）
}
```

字符串**不支持下标访问和切片**，它们在语义分析阶段被拒绝：

```nsr
fn main()
{
    val s := "hello"
    val c := s[0]     // 编译错误：字符串不支持下标访问
}
```

```nsr
fn main()
{
    val s := "hello"
    val t := s[1:3]   // 编译错误：字符串不支持切片
}
```

```nsr
fn main()
{
    val mut s := "hello"
    s[0] = "H"        // 编译错误：字符串不可修改
}
```

需要按位置取字符时使用 `strlib.At` / `strlib.SubStr`。注意这两个函数同样以
**字节**为单位：对纯 ASCII 文本安全；对中文等非 ASCII 文本，按字节截取可能
得到非法 UTF-8 片段，应改为按整串匹配（`Contains` / `Index` / `Split`）。

边界行为：

- `strlib.At(s, i)`：`i < 0` 或 `i >= len` 时**运行时 panic**。
- `strlib.SubStr(s, start, len)`：`start < 0`、`len < 0`、`start > 长度` 时
  **运行时 panic**；`start + len` 超过末尾时截到末尾；`start == 长度` 返回空串。

## 6. 内置方法

字符串只有一个内置方法：

| 方法 | 返回 | 说明 |
|---|---|---|
| `s.len()` | `i64` | UTF-8 字节长度 |

其余操作都在标准库 `strlib` 中。

## 7. 标准库 `strlib`

`import "strlib"` 后可用：

| 函数 | 返回 | 说明 |
|---|---|---|
| `strlib.Len(s)` | `i64` | 字节长度（同 `s.len()`） |
| `strlib.At(s, i)` | `string` | 第 `i` 个字节构成的单字节字符串；越界 panic |
| `strlib.ByteAt(s, i)` | `i64` | 第 `i` 个字节的**值**（`0`–`255`）；越界 panic |
| `strlib.SubStr(s, start, len)` | `string` | 从 `start` 起取 `len` 个字节；参数非法 panic |
| `strlib.Index(s, sub)` | `i64` | `sub` 首次出现的字节位置；未找到返回 `-1` |
| `strlib.Compare(a, b)` | `i64` | `-1` / `0` / `1` |
| `strlib.Equal(a, b)` | `bool` | 内容相等（等价于 `==`） |
| `strlib.Contains(s, sub)` | `bool` | 是否包含子串 |
| `strlib.StartsWith(s, prefix)` | `bool` | 是否以 `prefix` 开头 |
| `strlib.EndsWith(s, suffix)` | `bool` | 是否以 `suffix` 结尾 |
| `strlib.ToLower(s)` | `string` | 转小写（仅 ASCII） |
| `strlib.ToUpper(s)` | `string` | 转大写（仅 ASCII） |
| `strlib.Trim(s)` | `string` | 去除首尾 Unicode 空白（空格、`\t`、`\n`、`\r`、`\v`、`\f`、全角空格 U+3000、NBSP U+00A0、U+1680、U+2000–200A、U+2028/2029/202F/205F、U+0085） |
| `strlib.Split(s, sep)` | `[]string` | 按 `sep` 分割；保留空片段；`sep` 为空按字节分割 |
| `strlib.Join(arr, sep)` | `string` | 用 `sep` 拼接字符串数组 |
| `strlib.Replace(s, old, new)` | `string` | 替换所有出现；`old` 为空返回原串副本 |
| `strlib.ReplaceFirst(s, old, new)` | `string` | 只替换首次出现；`old` 为空返回原串副本 |
| `strlib.ToInt(s)` | `i64` | **整串严格解析**：可带正负号且全为数字；非法或溢出返回 `0` |

```nsr
import "strlib"

fn main()
{
    val s := "  Hello World  "
    fmt.Println(strlib.Trim(s))
    fmt.Println(strlib.Replace("a-b-a", "a", "x"))       // x-b-x
    fmt.Println(fmt.ToString(strlib.Index("hello", "ll")))  // 2
    fmt.Println(fmt.ToString(strlib.ToInt("42")))        // 42
    fmt.Println(fmt.ToString(strlib.ToInt("abc")))       // 0

    val parts := strlib.Split("a,b,,c", ",")
    fmt.Println(fmt.ToString(parts.len()))               // 4（保留空片段）
    fmt.Println(strlib.Join(parts, "|"))                 // a|b||c
}
```

`Split` 的每个片段都是独立字符串，可以在原字符串离开作用域后继续使用；
空分隔符按**字节**分割，对非 ASCII 文本会切出单字节片段（可能是非法 UTF-8）。

## 8. 格式化 `fmt`

`fmt.ToString` 把任意可显示类型转成字符串；`Sprintf` / `Sprintf2` / `Sprintf3`
分别接受 1 / 2 / 3 个参数，把格式串中的 `{}` 依次替换：

```nsr
fn main()
{
    val s := fmt.ToString(42) + " items"
    val a := fmt.Sprintf("Hello, {}", "Nsoar")
    val b := fmt.Sprintf2("{} + {} = 3", 1, 2)
    val c := fmt.Sprintf3("{} {} {}", 1, 2, 3)
    fmt.Println(s)
    fmt.Println(a)
    fmt.Println(b)
    fmt.Println(c)
}
```

- 参数个数由函数名决定（最多 3 个）；编译器**不校验**格式串中 `{}` 的数量。
- 可显示的数值类型覆盖全部整数与浮点宽度：`i64`、`i8/16/32/64`、`uint`、
  `u8/16/32/64`、`u8`、`u8`、`f64`、`f32`、`f64`，窄整数按
  自身位宽/符号转换后输出。
  占位符多于参数时，多余的 `{}` 原样保留；多于 3 个参数需先拼接。
- 所有参数都必须是可显示类型（`i64`、`f64`、`bool`、`string` 等）。

## 9. 所有权与生命周期

```nsr
fn main()
{
    val a := "x"
    val b := a          // 别名，不转移
    val c := "y" + b    // 正常读取 b
    fmt.Println(a + b + c)
}
```

- 字符串赋值、传参、返回都不产生移动错误；被赋值的变量继续可用。
- 字符串存入数组、Map、结构体时按引用计数 retain，容器释放时相应释放。
- 从容器取出的字符串是**借用视图**：容器存活期间读取安全；把视图返回、
  存入其他容器或全局变量时，编译器按 ARC 规则 retain，调用方可以安全使用。
  不要在容器已经释放后继续使用其视图。

## 10. 符合性用例

`examples/test/conformance/string/`（35/35）覆盖：

- 字面量/转义（`\n`、`\t`、`\r`、`\0`、`\\`、`\"`，未定义转义原样保留）、
  多行字面量、单引号/反引号拒绝；
- 拼接与类型限制、比较与类型限制、字节长度、Unicode 字节序；
- 下标/切片/下标赋值拒绝；
- `strlib` 全部函数，包括边界：`At` 越界 panic、`SubStr` 参数非法 panic 与尾截断、
  `ToInt` 严格整串与溢出、`Trim` Unicode 空白、空 `old` 替换、空分隔符按字节拆分、
  `Index` 空串边界；
- `fmt.ToString` / `Sprintf`、字符串别名与容器/返回所有权。
