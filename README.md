# Nsoar 编程语言

Nsoar 是一门编译时 GC 语言，语法像 Go 一样简单，底层像 Rust 一样精确。

## 设计哲学

- **语义明确**：适合团队协作开发
- **语法简单**：最少的关键字，最直觉的写法
- **值流驱动**：面向值的传递和转换
- **显式优于隐式**：不介意多写内容，追求程序员高效读懂
- **编译时 GC**：开发者零负担，编译器自动管理内存

## 项目结构

```
Nsoar/
├── src/                    # 编译器源码
│   ├── cli/                # 终端输出
│   ├── cmd/                # CLI 命令
│   ├── codegen/            # 代码生成器 (NIR → LLVM IR)
│   ├── core/               # 核心类型系统
│   ├── lexer/              # 词法分析器
│   ├── module/             # 模块系统
│   ├── nir/                # NIR 中间表示
│   ├── parser/             # 语法分析器
│   ├── runtime/            # 运行时
│   └── semantic/           # 语义分析器
├── docs/                   # 文档
│   ├── 语言设计/           # 语言规范（设计权威）
│   ├── 语言文档/           # 面向用户的语言文档
│   └── 开发流程/           # 开发规范与进度记录
├── Nsoar/                  # 最终生产内容（模拟用户安装后的目录：bin / lib / pkg）
└── examples/               # 测试、示例与基准（全部为 .nsr 代码）
    ├── test/conformance/   # 语法符合性用例（nsoar test 默认目录）
    ├── test/fixtures/      # 多文件/包级夹具
    ├── bench/              # 性能基准
    └── demo/               # 完整示例项目
```

## 编译流程

```
源代码 (.nsr)
    ↓
词法分析 (Lexer)        → Token 流
    ↓
语法分析 (Parser)       → AST
    ↓
语义分析 (Semantic)     → 类型检查 + 内存标记
    ↓
NIR 语义翻译 (gen)      → NIR1
    ↓
NIR 内存注入 (inject)   → NIR2
    ↓
NIR 优化 (opt)          → NIR3
    ↓
NIR 降级 (lower)        → Core NIR
    ↓
代码生成 (Codegen)      → LLVM IR
    ↓
链接 (clang)            → 可执行文件
```

## 快速开始

### 编译单个文件

```bash
cd src
go run main.go build ../examples/demo/todo/main.nsr
```

### 编译项目

```bash
cd myproject
nsoar build
```

### 初始化新项目

```bash
nsoar mod init myproject
```

## 语言示例

```nsr
package main

import "fmt"

// 函数声明
fn greet(name string) : string
{
    val msg := "Hello, " + name + "!"
    r> msg
}

// 结构体
struct User
{
    name string
    age  int
}

// 方法绑定
impl User
{
    fn new(name string, age int) : User
    {
        r> User { name: name, age: age }
    }

    fn self get_name() : string
    {
        r> self.name
    }
}

fn main()
{
    // 变量声明
    val greeting := greet("Nsoar")
    fmt.Println(greeting)

    // 结构体实例化
    val user := User.new("Alice", 25)
    val name := user.get_name()
    fmt.Println(name)

    // for 循环
    for val mut i := 0, i < 5, i = i + 1
    {
        fmt.Println("i")
    }
}
```

## 文档

### 语言设计
- [语言设计规范](docs/语言设计/README.md)
- [val 值声明](docs/语言设计/Lexical/val.md)
- [fn 函数](docs/语言设计/Lexical/function.md)
- [if/else](docs/语言设计/Lexical/if.md)
- [switch](docs/语言设计/Lexical/switch.md)
- [for 循环](docs/语言设计/Lexical/for.md)
- [struct/impl](docs/语言设计/Lexical/struct.md)
- [数组](docs/语言设计/Lexical/array.md)
- [Map](docs/语言设计/Lexical/map.md)
- [字符串](docs/语言设计/Lexical/string.md)
- [类型系统](docs/语言设计/Lexical/type_system.md)
- [运算符](docs/语言设计/Lexical/operators.md)

### 开发流程
- [AI 开发操作规范](docs/开发流程/AI开发操作规范.md)

### 形式化验证（Lean 4）
- [目标与定理](docs/开发流程/形式化验证/00-目标与定理.md)
- [全量路线与估算](docs/开发流程/形式化验证/04-全量路线与估算.md)
- [M1-A 函数与调用](docs/开发流程/形式化验证/05-M1-A函数与调用.md)
- [长任务执行计划](docs/开发流程/形式化验证/06-长任务执行计划.md)
- 当前进度：M0（Core/LIR/x86 子集）已证；**M1-A B1（标量函数调用
  soundness）已完成**（`checkModule m = true ⇒ runModule gas m ≠ err`，
  正常返回无泄漏；公理仅 propext/Quot.sound）。B2（CoreFn→LIR）
  与 B3（x86 call/ret）尚未开始，故未宣称端到端认证。

### 模块文档
- [词法分析器](src/lexer/README.md)
- [语法分析器](src/parser/README.md)
- [语义分析器](src/semantic/README.md)
- [NIR 中间表示](src/nir/README.md)
- [代码生成器](src/codegen/README.md)

## 关键字一览

| 关键字 | 用途 | 关键字 | 用途 |
|--------|------|--------|------|
| `val` | 不可变声明 | `mut` | 可变标记 |
| `fn` | 函数声明 | `struct` | 结构体 |
| `impl` | 方法绑定 | `interface` | 接口 |
| `type` | 类型别名 | `intrinsic` | 内置函数 |
| `if` | 条件 | `else` | 否则分支 |
| `switch` | 匹配 | `case` | 匹配分支 |
| `default` | 默认分支 | `for` | 循环 |
| `break` | 跳出循环 | `continue` | 跳过迭代 |
| `in` | 遍历关键字 | `r>` | 函数返回 |
| `y>` | 表达式产出 | `import` | 导入 |
| `package` | 包声明 | `nil` | 空值 |
| `true` | 真 | `false` | 假 |

## 当前状态

- ✅ 词法分析器 — 16 个测试
- ✅ 语法分析器 — 17 个测试
- ✅ 语义分析器 — 22 个测试
- ✅ NIR 中间表示 — 45 种指令
- ✅ 代码生成器 — LLVM IR 生成
- ✅ 运行时 — 字符串、数组、Map、结构体
- ✅ 标准库 — fmt 包

## 许可证

待定
