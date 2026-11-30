# Nsoar 自举编译器

用 Nsoar 重写编译器（对应 `src/` 的 Go 实现）。开发完成后直接替代 `src/`。

**当前状态（2026-11-23 复核）**：

| 层 | 状态 |
|---|---|
| `lexer` / `parser` / `core` | ✅ 已迁移；parser 使用 arena AST（见 `docs/开发流程/自举AST架构.md`） |
| `semantic` / `nir` / `codegen` | ✅ 代码已迁移（NIR 15 个文件与 `src/nir/gen/*.go` 一一对应） |
| **源码重建** | ❌ 当前 Go 编译器无法重建：源码停留在旧语言版本（7 处 `val mut val`、15 个关键字形参、枚举 `switch`、旧借用视图写法） |
| **逐用例 e2e** | ✅ 旧自举二进制仍可运行 `examples/test/e2e_selfhost.sh` |
| **自编译（selfcompile）** | ❌ 仍 rc=139（根因未定位） |

> 因此本目录**不能**按“已可直接替代 src/”理解：迁移代码在，但需要一次
> 按当前语言语义的源码迁移，且自编译段错误尚未修复。完整审计见
> `docs/开发流程/能力与落地审计-2026-11-23.md` §3。

## 目录

```
src-nsoar/
├── main.nsr              CLI 入口（nsoar 命令）
├── nsoar.mod             项目清单
├── cli/                  命令行（build/std/mod，选项解析）
├── driver/               编译驱动（源码 → lexer/parser/semantic/NIR/codegen）
├── lexer/                词法层（对应 src/lexer/）
│   ├── lexer.nsr         扫描器
│   └── token.nsr         Token 与关键字表
├── parser/               语法层（对应 src/parser/）
│   ├── parser.nsr        Pratt 解析器主干、Token 游标、诊断、Parse 入口
│   ├── parser_decl.nsr   声明解析（fn/struct/impl/interface/enum/type/import）
│   ├── parser_stmt.nsr   语句解析（val/if/for/switch/match/select/defer/unsafe）
│   ├── parser_expr.nsr   表达式解析（Pratt 前缀/中缀函数表）
│   ├── parser_expr2.nsr  表达式解析补充（字面量、复合表达式）
│   ├── parser_type.nsr   类型解析（泛型参数、联合类型、函数类型、裸指针）
│   ├── arena.nsr         arena AST：AstNode 扁平数组 + Ast（nodes/roots）
│   ├── flatten.nsr       ParseArena：递归 Node → arena 索引
│   └── astview.nsr       只读访问器（KindAt/SlotAt/KidsAt/NameAt…）
├── core/
│   └── types.nsr         统一类型系统（Kind / DataType / 判定 / 相等）
├── semantic/             语义层（collect / infer / check / effect / borrow）
│                         arena 与 enum 双轨，逐文件对照 src/semantic/
├── nir/                  NIR 层，文件与 Go 一一对应
│   ├── 数据层             builder / ir / inst / module / vrtypes / lower
│   └── translator*.nsr   翻译器，对应 src/nir/gen/translator_*.go
│                         （fn/val/control/expr/operator/types/slice/
│                          call/builtins/generic/match_select/enum/
│                          closure/memory）
├── codegen/              LLVM IR 文本发射（emit / emit_module/…）
└── tests/                与 Go 版对照的验证程序（lexer/parser/nir/semantic/codegen）
```

## AST 表示方案

Nsoar 没有「接口 + 类型断言」，改用**带载荷枚举**（D331/D337）：

```nsr
enum Node
{
    Program(pkg string, imports []Node, stmts []Node)
    Fn(name string, recvType string, ..., body Node, isIntrinsic bool)
    Ident(name string)
    Infix(left Node, op string, right Node)
    // ... 共 48 个变体
}
```

- 本体**按最大变体**分配（`(1 + 最大字段数) × 8` = 80 字节），
  不是所有变体字段的并集（那会是 1336 字节，实测慢 16 倍）。
- 分派用 `match`，穷尽性由编译器强制——新增节点类型时漏处理会编译报错。
- `KindOf(node)` 只读 tag（不绑定载荷），避免深拷贝整棵子树。

## 已完成的模块

### lexer/

扫描器：UTF-8 感知的 `readChar`/`peekChar`、空白与注释跳过、
完整 `nextToken` 分派、`Tokenize` 入口。与 Go 版**逐 token 字节一致**。

### parser/

- **Token 导航**：`nextToken`/`curIs`/`peekIs`/`expect`/`rejectSemicolon`
- **Pratt 表达式**：优先级表、前缀分派（字面量/标识符/分组/一元/关键字表达式）、
  中缀分派（二元/调用/索引/切片/成员/赋值/`!>`）
- **语句**：val / return / if / for（三段式 + for-in）/ match / switch /
  break / continue / defer / unsafe / 表达式语句
- **声明**：import（含块）/ fn（含方法与泛型）/ struct / enum（含载荷）/
  impl / interface / type 别名 / error
- **块布局规则**：单行用逗号、多行用换行（与 `12_block_syntax.md` §6 一致）

验证：`tests/parser/parser_test.nsr` 对应 Go 版 18 个测试 + 13 个诊断计数用例（含 2 个负例）。

## 发现并修复的编译器缺陷

### D322–D327（lexer 阶段）
跨包 `impl` 的 `self.field` 推断、跨包 arena 逃逸、方法名后缀匹配、
字符字面量、引号语义、跨包泛型推断——详见 `docs/` 与记忆基线。

### D330 结构体部分字面量 + 零值容器（3 个内存安全缺陷）
字面量按「提供字段数」分配、`push` 到 nil 数组、arena 结构体不清零。

### D331 枚举变体携带载荷
自举 AST 的基础。`T` 描述符按 tag 分派释放/克隆。

### D332/D333 接口 vs 带载荷枚举 + 3 个缺陷
`r> match` 返回值推断、数组元素枚举方法、`[]Shape` 静默降级。

### D334 闭包捕获枚举等 4 个缺陷
捕获遍历漏 Match/Switch/Select、跨包载荷枚举、函数返回枚举后调方法、
带载荷枚举 `==` 按指针比较。

### D335/D336 已知限制复核
`switch` subject 只认单个字面量（改走通用 parseExpr）、
`for _, v in xs` 编译器 panic、枚举载荷是函数值。

### D337 枚举布局改为「按最大变体」
AST 场景 1336 → 80 字节/节点，构造 1.9s → 0.12s（16×）。

### D338 跨包同名结构体的 desc 表冲突（本轮）
`descIndex` 用裸类型名做 key → `parser.Case` 与用户 `Case` 共用 `@N` 索引
→ 释放错描述片段 → **释放了全局字符串字面量**（ASan bad-free）。
修复：`core.Type` 增 `Pkg` 字段，`descKeyOf` 用 `包名.类型名`。

## 已知限制（自举相关）

| 限制 | 影响 | 变通 |
|---|---|---|
| Map 键只能是 string | 编译器有 42 处 `map[int]X` | 数组 + 稀疏索引 |
| Map 缺键返回零值；enum 零值是首变体 | `Map[string]Enum` 必须先 `has()` | 显式判存在 |
| 顶层变量用 `val mut` | 没有 `var` | 已适配 |
| 多行调用不能混用逗号 | 多行用换行分隔 | 已适配 |
| `switch` 不支持枚举 subject | 枚举分派必须用 `match` | 已适配 |
| **跨包同名结构体**（如两处都叫 `Case`） | 短名解析串味，语义层报错 | 重命名 |
| 空数组字面量 `[]` 无法推断元素类型 | 需写 `[]T{}` | 已适配 |

## 对照验证（推荐先跑这个）

```bash
# 自举 parser 解析自身源码：应全部 0 诊断
nsoar build -o dist/parserdiff.exe tests/parserdiff/main.nsr
./dist/parserdiff.exe src-nsoar          # 全部 0

# 与 Go 版逐文件对照诊断数（需先构建 src/difftool）
(cd ../src && go build -o /tmp/difftool.exe ./difftool)
/tmp/difftool.exe examples/test/conformance > /tmp/go.txt
./dist/parserdiff.exe examples/test/conformance > /tmp/ns.txt
diff <(sort /tmp/go.txt) <(sort /tmp/ns.txt)
```

## 解析器防死循环（D339）

解析器的**任何**「解析到某终止符为止」的循环都必须有界，否则一个漏判
就是**无界 push 吃光内存**（本项目已因此崩溃两次）。三层防护：

1. `genericArgsFollow` 向前扫描找闭合 `>`（不是只看下一个 token）；
2. `parseTypeArgs` 用「首实参 + 逗号续」的有界循环，缺 `>` 直接报错；
3. `nextToken` 的**步数预算** `tokens.len()*4 + 64`，超限强制 EOF——
   最后一道闸，任何漏判都不会再吃内存。

另有 `noProgress` / `stuck` 辅助：列表循环里解析器未前进就报错并强制推进。

## 构建

```bash
cd src-nsoar
nsoar build -o dist/lexer_test.exe tests/lexer/lexer_test.nsr
nsoar build --asan -o dist/parser_test.exe tests/parser/parser_test.nsr
```
