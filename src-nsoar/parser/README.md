# 语法分析器 (Parser)

## 职责

将 Token 序列解析为 AST（抽象语法树），供语义分析器使用。

## 文件结构

```
parser/
├── ast.nsr           # AST 节点定义（Node 枚举 + 辅助类型）
├── parser.nsr        # Pratt 解析器主干、Token 游标、诊断
├── parser_decl.nsr   # 声明解析（fn/struct/impl/interface/enum/type/import）
├── parser_stmt.nsr   # 语句解析（val/if/for/switch/match/select/defer/unsafe）
├── parser_expr.nsr   # 表达式解析（Pratt 前缀/中缀函数表）
├── parser_expr2.nsr  # 表达式解析补充（字面量、复合表达式）
├── parser_type.nsr   # 类型解析（泛型参数、联合类型、函数类型、裸指针）
└── README.md

tests/parser/
└── parser_test.nsr   # 测试（18 个 + 13 个诊断计数用例）
```

> 与 Go 版 `src/parser/` 一一对应：`ast.go` → `ast.nsr`，`parser.go` → `parser.nsr`，
> `parser_decl.go` → `parser_decl.nsr`，`parser_stmt.go` → `parser_stmt.nsr`，
> `parser_expr.go` → `parser_expr.nsr`，`parser_expr2.go` → `parser_expr2.nsr`，
> `parser_type.go` → `parser_type.nsr`，`parser_test.go` → `tests/parser/parser_test.nsr`。
> 测试文件放在 `tests/` 下是因为 Nsoar 一个目录只能有一个包，`package main`
> 不能与 `package parser` 同目录——这是与 Go 唯一的目录差异，文件名保持一致。

### 自举特有的 arena 文件（Go 无对应）

Nsoar 没有「接口 + 类型断言」，AST 用**平坦数组 + i64 索引**（见
`docs/开发流程/自举AST架构.md`），因此多出三个文件：

```
parser/
├── arena.nsr     # AstNode 扁平数组 + Ast（nodes/roots/imports）
├── flatten.nsr   # ParseArena：递归 Node → arena 索引
└── astview.nsr   # 只读访问器（KindAt/SlotAt/KidsAt/NameAt…）
```

编译主链只走 `ParseArena`（`driver/compiler.nsr`）。`ast.nsr` 的 `Node`
枚举是 arena 的中间表示，`flatten.nsr` 把它展开成 `Ast` 后即被消费。

## 核心类型

### AST 节点层次

Go 版是 `Node` 接口 + 类型断言；自举是**带载荷枚举** + `match`（穷尽性由
编译器强制）。变体一一对应：

```
Node (enum)
├── Program / Package / Import
├── Val / Fn / Struct / Impl / Enum / TypeAlias / Interface / ErrorDecl
├── Block / ExprStmt / If / Match / Switch / Select / For
├── Return / Break / Continue / Defer / Unsafe
├── Ident / IntLit / FloatLit / StrLit / BoolLit / NilLit
├── Infix / Prefix / Cast
├── Call / Index / Slice
├── Array / MapLit2 / StructLit2
├── Closure / Yield / Spawn / Suspend / Scope
├── ErrorHandler / ErrorTag / BlockExpr2
└── Assign / Empty
```

### 辅助类型

| 类型 | 说明 |
|---|---|
| `Param` | 函数参数（含 `mut` 标记） |
| `Field` | 结构体字段定义（对应 Go `StructFieldDef`） |
| `Variant` | 枚举变体（可携带载荷，对应 Go `EnumVariantDecl`） |
| `MethodSig` | 接口方法签名 |
| `Case` / `SwitchCase` | match / switch 分支（对应 Go `MatchCase` / `CaseClause`） |
| `SelectArm` | select 分支（recv / send / default） |
| `AstNode` | arena 节点（字段并集 + 子索引 `a..e` + `kids`/`kids2`） |
| `Ast` | arena 根（`nodes` / `roots` / `imports` / `pkg`） |

### Parser 结构体

```nsr
struct Parser {
    tokens    []lexer.Token
    pos       i64
    cur       lexer.Token
    peek      lexer.Token
    prev      lexer.Token        // 布局校验回溯用（Go 用 prevToken）
    diags     Diags
    filePath  string
    // 自举特有：
    pendingImports []Node        // import ( ... ) 的待并入项
    noStructLit    bool
    matchShorthand bool
    blockDepth     i64
    pendingGT      i64           // 嵌套泛型 >> 的欠账计数
    tpConstraints  []string
    steps          i64           // 防死循环预算
    stepBudget     i64
    declPositions  []DeclPos     // 声明名 → 源码位置旁路表
    // 列表布局状态（对应 Go 各 parseXxx 里的 mode/sawComma/sameLine）
    lastListOpenLine       i64
    lastListCloseLine      i64
    lastListFirstElemLine  i64
    lastListMode           i64
    lastListPrevLine       i64
    firstCaseLine          i64
    newlineStops           i64
}
```

Go 用 `prefixFns`/`infixFns` 两张函数表做 Pratt 分派；Nsoar 的 map 键只能是
string（`09_map.md §1`），且函数值表在自举里不易管理所有权，因此改为
**按 token 类型 `switch` 分派**——能力等价，分派表集中在 `parsePrefix` /
`parseInfix`。

## 关键设计

### Pratt 解析

表达式解析使用经典 Pratt 解析器：

- **前缀**：处理字面量、标识符、前缀运算符、分组表达式
- **中缀**：处理二元运算符、函数调用、索引访问、成员访问
- **优先级表**：`Lowest(0)` → `precIndex(7)`，与 Go 的 13 级对应
  （`Lowest/Equals/LessGreater/Sum/Product/Prefix/precCall/precIndex`）

### 语句边界

Nsoar 使用换行作为语句分隔符（无分号）。解析器通过检查 `newlineAfter`
字段判断语句边界。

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

### 防死循环（自举特有）

解析器里 20+ 个循环，任何一处漏判「未推进」都会变成**无界 push 吃光内存**
（本项目已因此崩溃两次）。三层防护：

1. `genericArgsFollow` 向前扫描找闭合 `>`（不是只看下一个 token）；
2. `parseTypeArgs` 用「首实参 + 逗号续」的有界循环，缺 `>` 直接报错；
3. `nextToken` 的**步数预算** `tokens.len()*4 + 64`，超限强制 EOF。

另有 `noProgress` / `stuck` 辅助：列表循环里解析器未前进就报错并强制推进。

## 公开 API

```nsr
// ParseArena 解析并把结果展开成 arena（编译主链唯一入口）
fn ParseArena(tokens []lexer.Token, filePath string) : (Ast, Diags, []DeclPos)

// Parse 解析为 Node 树（arena 的中间表示，测试与对照工具用）
fn Parse(tokens []lexer.Token, filePath string) : (Node, Diags)

// ParseWithDecls 同 Parse，额外返回声明位置表
fn ParseWithDecls(tokens []lexer.Token, filePath string) : (Node, Diags, []DeclPos)

// ParseFull 一次性取出顶层语句与 import 列表（各自独立副本）
fn ParseFull(tokens []lexer.Token, filePath string) : ([]Node, []Node, Diags, []DeclPos)
```

## 测试覆盖

测试位于 `tests/parser/parser_test.nsr`（`package main`，导入 `nsoar/parser`）。
18 个测试与 Go `parser_test.go` 一一对应：

| 测试 | 场景 |
|------|------|
| `testParseValStmt` | val 声明 |
| `testParseMutStmt` | val mut 声明 |
| `testParseFnStmt` | 函数声明（带参数和返回类型） |
| `testParseIfStmt` | if 语句 |
| `testParseForStmt` | for 三段式循环 |
| `testParseSwitchStmt` | switch 语句 |
| `testParseStructStmt` | 结构体声明 |
| `testParseInterfaceStmt` | 接口声明 |
| `testParseTypeAlias` | 类型别名 |
| `testParseExpressionPrecedence` | 表达式优先级 |
| `testParseImportStmt` | import 语句 |
| `testParseImportWithAlias` | import 别名 |
| `testParseImplStmt` | impl 块（含接收者） |
| `testParseMultiReturn` | 多参数函数 |
| `testParseForInStmt` | for-in 遍历 |
| `testParseCallExpr` | 函数调用表达式 |
| `testParseIfExpression` | if 表达式（y>） |
| `testNodeIDGlobalUnique` | 节点标识不跨 arena 冲突 |

另有 `testDiagCases`：13 个诊断计数用例（11 个 0 诊断 + 2 个负例）。

## 依赖

```
parser → lexer (Token, TokenType)
```

Go 版依赖 `core`（`SourcePos` / `NodeID` / `Diagnostics`）；自举把这些
定义在 parser 内（`Pos` / `Diags`），不反向依赖 `core`。

## 与规范的一致性说明

以下常被误认为“限制”，实际是**规范明文规定**的设计决定，Go 与自举行为一致：

- **无三元表达式** `a ? b : c`：用 `if` 表达式（`y>`）替代（`03_if.md`）
- **无分号**：语句以换行分隔；`;` 是编译错误（`12_block_syntax.md`）
- **无 C 风格 `while`**：只有 `for`（三段式或 for-in，`04_for.md`）
- **多行块不写逗号**：列表元素在块式布局中按换行分隔（`12_block_syntax.md` §6.2）
- **尾随/前置逗号一律拒绝**（`12_block_syntax.md` §6.7 / D297）
- **无括号式元组解包** `val (x, y) := (1, 2)`：多值声明**只**用于函数返回值
  解包 `val a, b := f()`，纯字面量多值声明已移除（`01_val.md` §3）

