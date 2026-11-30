# 自举编译器 AST 架构（arena + 索引）

> 本文是自举（`src-nsoar/`）**AST 表示的权威架构文档**。
> 任何涉及 AST 的改动都必须先读本文，避免退回"递归 enum + 到处 `.clone()`"的旧路。

## 1. 为什么不是"照 Go 翻译"

Go 版编译器（`src/`）的语义层建立在**指针 + 共享可变 AST** 上：

| 机制 | Go 的做法 | 数量 |
|---|---|---|
| AST 节点 | `*parser.Expr` / `*parser.Stmt` 指针 | 58 个 struct |
| 解析次数 | **1 次**，semantic 与 codegen 共用同一 `*Program` | — |
| 语义期回填 AST | `call.MultiReturns = srcs`、`expr.TypeArgs = targs`、`stmt.ValueType = ...` | **13 处** |
| 节点身份记忆化 | `map[parser.Expr]bool`（`exprVisiting`）、`markedCall *CallExpr`、`multiRetAllowed *CallExpr` | 3 处 |
| 同一 AST 多趟遍历 | 常态（`analyzeExpr` 可对同一节点多次调用） | — |

而 Nsoar 的 `docs/语言文档/05_内存管理/README.md`（§2.3 值类型/句柄判据）的
核心约束是：

> **值类型无隐式共享的可变别名**：值内联、赋值即复制；含堆内容才用句柄。

自举早期用 `enum Node`（递归值类型）表示 AST，于是上述四个机制**全部无法直译**，
被迫用近似物绕开：

- AST 回填 → 另建平行表（`chanElemTypes` 等）
- 节点身份 → 按**名字**记忆化（`pendingRevoke`、`maySuspendCache`）
- 多趟遍历 → 到处 `.clone()`（**243 处**）
- 跨阶段共享 → **解析两次**（`stmtsA` 收集 / `stmtsB` 检查）

近似物互相不知情，导致"修一个规则坏另一个"的循环（64 条 ASan 修复记录即代价）。

**结论：不是"翻译得不够认真"，而是表示法与语言语义结构性不兼容。**

## 2. 选定方案：arena + 索引

### 2.1 核心思想

AST 不再是**递归值**，而是一个**平坦数组** + 用 `i64` 索引引用子节点。
这与项目里已有的 `SymbolTable` 设计完全同构（`semantic/symbols.nsr:196`）：

> 所有作用域都存在同一个数组里（`Scope.parent` 存**下标而不是嵌套结构**），
> 这样 Nsoar 的元素传递不需要递归持有，作用域表本身是一个平坦数组。

### 2.2 数据结构

```nsoar
// 一个 AST 节点。字段是**所有变体的并集**（kind 决定哪些有效）。
struct AstNode
{
    kind i64            // 节点种类（对应 parser.Kind）
    // 子节点索引（-1 = 无）。语义由 kind 决定：
    //   Infix: a=left, b=right       Call: a=callee
    //   If:    a=cond, b=body, c=alt  For:  a=init, b=cond, c=body
    a i64
    b i64
    c i64
    d i64
    // 标量/字符串载荷
    name string         // Ident/Struct/Enum/Import/TypeAlias/Cast 的名字或路径
    op string           // Infix/Prefix/Assign 的运算符
    // 子节点索引列表（变长，如 Block 的语句、Call 的实参、Array 的元素）
    kids []i64
    // 名字列表（如 Val 的 names、Fn 的 typeParams/retTypes）
    names []string
    // 标量载荷
    ival i64            // IntLit 的值 / 布尔标志位
    fval f64            // FloatLit
    sval string         // StrLit
    // 语义期回填（对应 Go 的 AST 字段回填，见 §1）
    multiReturns []string
    valueType string
    typeArgs []string
}

// 全部节点。只增不删；索引即身份。
struct Ast
{
    nodes []AstNode
}
```

### 2.3 关键规则（实测验证过的约束）

| 规则 | 原因 |
|---|---|
| **`Ast` 必须作为 `mut` 形参贯穿传递**，不能只从 struct 字段读 | `match ast.nodes[i]`（struct 字段链）会消费节点；`mut nodes []Node` 形参下不会 |
| **索引 `i64` 是唯一身份** | 索引是 Copy 类型：可任意复制、比较、存储，无所有权问题 |
| **节点只读不消费** | `match nodes[i]` 在 `mut` 借用下是只读视图 |
| **回填直接写 `ast.nodes[i].xxx = v`** | 替代 Go 的 `call.MultiReturns = srcs` |
| **禁止再出现 `.clone()` 拷贝 AST** | 索引传递天然共享，克隆只用于真正的值语义需求 |

### 2.4 这样解决了什么

| Go 机制 | arena 下的等价物 |
|---|---|
| `call.MultiReturns = srcs` | `ast.nodes[i].multiReturns = srcs` |
| `markedCall != expr` | `markedCall != nodeIdx`（i64 比较） |
| `exprVisiting map[parser.Expr]bool` | `exprVisiting []i64`（索引用作键） |
| 同一 AST 多趟遍历 | 索引可重复传入，无消费 |
| 单次解析跨阶段共享 | 一份 `Ast` 传给所有阶段 |

## 3. 迁移策略（双轨，每步保持四项回归全绿）

**不要一次性替换**。`enum Node` 与 `Ast` 并存，逐模块迁移：

1. **新增** `parser/arena.nsr`：`AstNode` / `Ast` + 构造/访问辅助（`add` / `kindOf` / `child` / `kidsOf` / `nameOf` …）
2. **parser 双轨输出**：`ParseFull` 额外产出 `Ast`（与 `enum Node` 并存），调用方暂不变
3. **迁移 semantic**：`collect` → `check` → `infer` → `effect`，**每迁一个文件**跑一次
   `bash examples/test/semdiff.sh`（SAME/MORE/LESS 不得退化）+ ASan 门禁
4. **迁移 NIR**
5. **删除 `enum Node` 与全部 `.clone()` 补丁

### 3.1 已完成（D400）

- `src-nsoar/parser/arena.nsr`：`AstNode`（字段并集 + 子索引 `a..e` + `kids`/`kids2`
  + 名字/标量/标志位 + `line`/`col` + 非递归辅助结构 `params`/`fields`/`variants`/
  `methodSigs` + 已扁平化的 `cases`/`switchCases`/`selectArms`）、`Ast`
  （`nodes` + `imports` + `roots` + `pkg`）、`newNode` 自由函数、`Ast.add`。
- `src-nsoar/parser/flatten.nsr`：`ParseArena` + `flattenProgram` / `flattenNodes` /
  `flattenNode`（消费式展开，44 个变体全覆盖）。
- 已验证：`ParseArena` 对真实源码产出正确的索引结构（子节点索引恒小于父节点），
  ASan 下 0 错误。

**踩到的坑（必须记住）**：

| 坑 | 现象 | 正确做法 |
|---|---|---|
| `newNode` 写成 `Ast` 的方法 | 编译 10 分钟+ | **必须是自由函数**：方法的值接收者会整份拷贝 `Ast`（含全部 nodes）→ O(n²) |
| `flattenNode` 里 `n.clone()` | 深拷贝整棵递归子树 → O(n²) | 直接 `match n`（消费式正是所需） |
| `flattenNodes` 里 `list[i]` 取值 | 元素按值取出即深拷贝子树 | 用 `pop()` 从尾部取，或明确接受一次 `clone()` |

### 3.2 arena 转换器的 4 个内存缺陷（ASan 逐个抓出，已修）

这些都属「纯编译器推导内存 → 内存语义缺陷」，代价是 ASan 下 bad-free /
double-free / access-violation。**换任何 arena 代码都可能再踩，务必对照**：

| 缺陷 | 触发形状 | 正确写法 |
|---|---|---|
| **match 臂绑定的数组是借用视图** | `Node.Select(sarms, ...)` 里 `work := sarms` 或 `sarms.clone()` 后 `pop()` | **按下标逐字段 clone**：`sarms[i].varName.clone()`，绝不整体转移/克隆该数组 |
| **`Node.clone()` 对数组字段是浅拷贝** | 克隆 `[]SelectArm`（元素含 Node）后再 pop | 同上：只克隆叶子字段 |
| **`KindOf(n Node)` 按值取参消费节点** | 判空后继续用该变量 → use-after-move | 用 `IsEmptyNode(mut n Node)`（只读借用，ast.nsr 里新增） |
| **空节点提前 `r> -1`** | `node` 已构造却未上交 → 双出口析构冲突 | 用 `isEmpty` 标志，match 结束后统一判，单一出口 |

### 3.3 列表顺序缺陷（会静默破坏按位对应语义）

`flattenNodes` 早期用 `pop()` 从**尾部**逐个取出，`out.push` 是正序追加，
于是箭出来的 kids/roots **整体倒序**。症状不是崩溃而是**语义错位**：
`f(a, b)` 变成 `f(b, a)`、`ast.roots[0]` 指向最后一个语句、match 分支体
配错 subject。

**正确做法：按下标 `for i < work.len()` 正序遍历**（`work` 仍是 `list.clone()`
出的独立数组，避开借用视图问题）。这条只在「列表元素之间按位置对应」
时才暴露——单元素列表完全看不出，靠 `infer` 对照测试才抓到。


**已确立的 arena 访问约定**（`parser/astview.nsr`）：
- 只读访问器全部是 `fn XxxAt(mut nodes []AstNode, i i64)`——`mut` 借用下
  `nodes[i].field` 是只读视图，可重复读、不消费。
- 回填（写）必须是 `fn SetXxx(mut ast Ast, ...)`——写要穿透到容器本体。
- 空节点用索引 `-1` 表示，`flattenNode` 返回 -1 时**不产生** arena 条目。

**

每步的验收标准（缺一不可）：

```bash
./Nsoar/bin/nsoar.exe test examples/test/conformance          # 1346/1346
./Nsoar/bin/nsoar.exe test --asan examples/test/conformance   # 1346/1346
./Nsoar/bin/nsoar.exe std                                     # 12 包
cd src && go test ./...                                       # 全绿
bash examples/test/semdiff.sh                                 # ASan 门禁 0 错误 + 逐行一致
bash examples/test/e2e_selfhost.sh                            # 误拒必须为 0
```

## 4. 与 Go 版的对应关系（迁移时照此对照）

迁移**语义逻辑本身**时仍以 Go 为权威（逐函数对照），只是**数据访问层**换成
arena 索引。对应关系：

| Go | arena |
|---|---|
| `stmt, ok := x.(*parser.ValStmt)` | `if ast.kindOf(i) == Kind.ValStmt` |
| `stmt.Names[j].Value` | `ast.nodes[i].names[j]` |
| `stmt.Values[j]`（`*Expr`） | `ast.nodes[i].kids[j]`（`i64`） |
| `call.Func` | `ast.nodes[i].a` |
| `call.Args[j]` | `ast.nodes[i].kids[j]` |
| `infix.Left` / `infix.Right` | `ast.nodes[i].a` / `ast.nodes[i].b` |
| `expr.GetPos()` | 需在 `AstNode` 增 `pos` 字段（见 §5） |

## 5. 已知待定项

- **位置信息**：Go 的节点自带 `GetPos()`；`AstNode` 需加 `line i64` / `col i64`
  字段（现在自举侧诊断行号常显示 0:0，根因就在这里）。
- **`Param` / `Field` / `Variant` / `Case` 等辅助结构**：可继续用 struct（它们
  不递归），或一并扁平化。**倾向保留 struct**——它们没有递归，没有所有权问题。
- **可选节点（`Node.Empty`）**：用索引 `-1` 表示，不需要专门的 Empty 变体。

## 6. 未解决缺陷：自编译段错误（2026-11-12）

**症状**：`self_t.exe build src-nsoar/main.nsr`（自举编译器编译自身）段错误
（rc=139）。**逐用例 e2e 全部通过（1347/1347）**，只有「整个 `src-nsoar`
作为一个编译单元」这一场景崩。

**崩溃点**：`semantic/collect_decl_arena.nsr` 的
`t.push(core.NewStruct(name, fs))` —— `push` 克隆 `DataType` 时，
`runtime_nClone` 在 `__string_retain` 的 `-0x10(%v)` 引用计数递增处撞空指针。

**触发条件**：`parser/arena.nsr` 的 `AstNode`（36 字段）。单独编译
`AstCase` / `Ast` 都正常。

### 已排除的方向（都有实证，勿重复走）

| 假设 | 结论 | 证据 |
|---|---|---|
| desc 表生成有误 | **否定** | 用 `llvm-objdump` 解出 `.rdata` 描述串，`AstNode` 的 36 字段逐一核对、`a@N-` 引用片段全部指向正确（`params []Param` → `S3ssi` = `Param{name,typ,isMut}`） |
| 字段过多 / 递归过深 | **否定** | 独立程序构造 36 字段、39 层嵌套、`Never`、`[]struct`、空数组赋值，全部正常 |
| use-after-free | **否定** | 让 arena 改走独立 `malloc` 后，ASan **零 UAF 报告**，只有空指针读 |
| `fs` 数据损坏 | **否定** | 采集期逐字段 `sane()` 校验 + 逐字段 `clone()` 全部通过 |
| `Symbol.clone()` 字符串共享 | **否定** | 独立测试：`Symbol.name` 与 `typ[0].name` 同内容时 clone 后各自独立 |

### 关键观察

- `NewStruct` 产出的 `nb` 通过 `sane()`；崩溃发生在**之后的 `push`**
- **空结构体 push 不崩**，说明与 `nb` 内容相关
- 简化模型**一律无法复现**——只有真实 `src-nsoar` 编译流程能触发

这指向**符号表长生命周期状态 + arena 分配器交互**的深层问题
（`symbols.nsr` 里已记过同类现象：「x 的类型从 i64 变成 i8 这类错乱」）。

### 已加的防御

- `core/types.nsr` 的 `DataType.sane()`（**纯编译期**，零运行时开销）：
  校验 kind 合法、Struct 名非空、字段序号连续
- 采集期接到 `collectStructFieldsArena`，命中即报编译期错误
- 只能查一层，查不到深层损坏

### 下一步建议

把 `src-nsoar/parser` 单独抽成最小可编译项目，让崩溃范围从「整个编译器」
缩到「一个包」，再用二进制二分（`llvm-objdump` + 地址）定位写入点——
**不能再用源码插桩**，实测任何探针都会改变行为或引入新的崩溃。

### 门禁

`bash examples/test/selfcompile.sh <编译器>` 已固化该场景，当前预期 rc=139。
修好后应变为 rc=0。

### 2026-11-23 复核：源码已与语言演进脱节

- 用当前 Go 编译器重建 `src-nsoar/main.nsr` **已无法通过**，报的是真实
  语言错误而非编译器崩溃：
  - 7 处 `val mut val := …` 与 15 个关键字形参名（`val`/`scope`）——
    关键字已不能作标识符；
  - `core/types.nsr` 对枚举用 `switch`（规范现只允许 int/float/string/bool，
    枚举须 `match`）；
  - 借用视图写宿主/赋值未 `.clone()` 等旧语义写法。
- 旧自举二进制（2026-11-15）仍可跑逐用例 e2e，但自编译仍 rc=139。
- 因此顺序是：**先迁移源码到当前语言**（关键字、switch→match、视图语义），
  再攻 selfcompile 段错误；否则连「修复后的自举编译器」都无法重建。
- 详见 `docs/开发流程/能力与落地审计-2026-11-23.md` §3。

