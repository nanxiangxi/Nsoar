# 语法分析器 (Parser)

## 职责

将 Token 序列解析为 AST（抽象语法树），供语义分析器使用。

## 文件结构

```
parser/
├── ast.go            # AST 节点定义（语句/表达式/辅助类型）
├── parser.go         # Pratt 解析器主干、Token 游标、诊断
├── parser_decl.go    # 声明解析（fn/struct/impl/interface/enum/type/import）
├── parser_stmt.go    # 语句解析（val/if/for/switch/match/select/defer/unsafe）
├── parser_expr.go    # 表达式解析（Pratt 前缀/中缀函数表）
├── parser_expr2.go   # 表达式解析补充（字面量、复合表达式）
├── parser_type.go    # 类型解析（泛型参数、联合类型、函数类型、裸指针）
└── parser_test.go    # 测试（18 个）
```

## 核心类型

### AST 节点层次

```
Node (接口)
├── Stmt (语句接口)
│   ├── Program / PackageStmt / ImportStmt
│   ├── ValStmt                 # val / val mut / thread_local 声明
│   ├── FnStmt                  # 函数声明（含接收者、泛型参数、错误组）
│   ├── StructStmt              # 结构体声明
│   ├── ImplStmt                # impl 块（含接口实现）
│   ├── EnumStmt                # 枚举声明（含带载荷变体）
│   ├── InterfaceStmt           # 接口声明
│   ├── TypeAliasStmt           # 类型别名
│   ├── ErrorStmt               # 错误组声明
│   ├── IfStmt / SwitchStmt / MatchStmt / SelectStmt
│   ├── ForStmt                 # 三段式与 for-in
│   ├── ReturnStmt              # r> 语句
│   ├── BreakStmt / ContinueStmt
│   ├── DeferStmt               # defer
│   ├── UnsafeStmt              # unsafe 词法块
│   ├── BlockStmt / ExprStmt
│   └── (AssignExpr 在表达式侧)
└── Expr (表达式接口)
    ├── Identifier / IntLit / FloatLit / StringLit / BoolLit / NilLit
    ├── InfixExpr / PrefixExpr / CastExpr
    ├── CallExpr / IndexExpr / SliceExpr
    ├── ArrayLit / MapLit / StructLit
    ├── ClosureExpr             # 闭包
    ├── YieldExpr               # y> 块值
    ├── SpawnExpr               # spawn
    ├── SuspendExpr             # expr! 挂起标记
    ├── ScopeExpr               # scope / try_scope
    ├── ErrorHandlerExpr        # f() !> { ... }
    ├── ErrorTagExpr            # 错误值 组名::标签
    ├── BlockExpr / UnionTypeExpr
    └── AssignExpr
```

### 辅助类型

| 类型 | 说明 |
|---|---|
| `Receiver` | 方法接收者（`fn self` / `fn self mut`） |
| `Param` | 函数参数（含 `mut` 标记） |
| `TypeParam` | 泛型类型参数（含约束） |
| `StructFieldDef` | 结构体字段定义 |
| `EnumVariantDecl` | 枚举变体（可携带载荷） |
| `MethodSig` | 接口方法签名 |
| `CaseClause` / `MatchCase` | switch / match 分支 |
| `SelectArm` | select 分支（recv / send / default） |

### Parser 结构体

```go
type Parser struct {
    tokens    []lexer.Token
    pos       int
    curToken  lexer.Token
    peekToken lexer.Token
    diags     *core.Diagnostics
    idGen     *core.NodeIDGenerator
    filePath  string
    prefixFns map[lexer.TokenType]prefixFn  // 前缀解析函数表
    infixFns  map[lexer.TokenType]infixFn   // 中缀解析函数表
}
```

## 关键设计

### Pratt 解析

表达式解析使用经典 Pratt 解析器：

- **前缀函数**：处理字面量、标识符、前缀运算符、分组表达式
- **中缀函数**处理二元运算符、函数调用、索引访问、成员访问
- **优先级表**：从 LOWEST(1) 到 DOT_PREC(13)，共 13 级

### 语句边界

Nsoar 使用换行作为语句分隔符（无分号）。解析器通过检查 `NewlineAfter` 字段判断语句边界。

### 接收者解析

impl 块中的方法支持三种形式：

```nsr
// 括号形式
fn (self Type).method()

// 点号形式
fn self.method()

// 空格形式（推荐）
fn self method()
fn self mut method()
```

### for 循环

支持两种形式：

```nsr
// 标准三段式（逗号分隔）
for val mut i := 0, i < 10, i = i + 1
{
    // body
}

// for-in 遍历
for item in items
{
    // body
}
```

## 公开 API

```go
// Parse 将 Token 序列解析为 AST
func Parse(tokens []lexer.Token, filePath string) (*Program, *core.Diagnostics)
```

## 测试覆盖

| 测试 | 场景 |
|------|------|
| `TestParseValStmt` | val 声明 |
| `TestParseMutStmt` | val mut 声明 |
| `TestParseFnStmt` | 函数声明（带参数和返回类型） |
| `TestParseIfStmt` | if 语句 |
| `TestParseForStmt` | for 三段式循环 |
| `TestParseSwitchStmt` | switch 语句 |
| `TestParseStructStmt` | 结构体声明 |
| `TestParseInterfaceStmt` | 接口声明 |
| `TestParseTypeAlias` | 类型别名 |
| `TestParseExpressionPrecedence` | 表达式优先级 |
| `TestParseImportStmt` | import 语句 |
| `TestParseImportWithAlias` | import 别名 |
| `TestParseImplStmt` | impl 块（含接收者） |
| `TestParseMultiReturn` | 多参数函数 |
| `TestParseForInStmt` | for-in 遍历 |
| `TestParseCallExpr` | 函数调用表达式 |
| `TestParseIfExpression` | if 表达式（y>） |
| `TestNodeIDGlobalUnique` | 全局 NodeID 唯一性 |

## 依赖

```
parser → core (SourcePos, NodeID, Diagnostics)
parser → lexer (Token, TokenType)
```

## 已知限制

以下为**设计决定**（不是待实现项），详见 `docs/语言文档`：

- **无三元表达式** `a ? b : c`：用 `if` 表达式（`y>`）替代（`03_if.md`）
- **无分号**：语句以换行分隔；`;` 是编译错误（`12_block_syntax.md`）
- **无 C 风格 `while`**：只有 `for`（三段式或 for-in，`04_for.md`）
- **多行块不写逗号**：列表元素在块式布局中按换行分隔（`12_block_syntax.md` §6.2）
- **尾随逗号统一拒绝**（D297）

以下为**当前未实现**（可补）：

- `val (x, y) := (1, 2)` 括号式元组解包（现支持 `val a, b := f()` 多值解包）
