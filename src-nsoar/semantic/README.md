# 语义分析器（semantic）

## 1. 职责

对 AST 做类型检查、作用域分析、所有权与借用分析、并发效果分析，
输出**带类型的 AST** 与 **MemoryMarkers**（内存标记表，供 NIR 层注入 drop）。

本包是「编译器推导内存」的核心：Nsoar 无 GC、无手工 `free`，
值的归属、释放时机、跨边界合法性全部在这里判定。

## 2. 文件结构

文件与 Go 版 `src/semantic/` **逐一对应**（25 个 .nsr ↔ 25 个 .go）。

### 2.1 分析器主干

| 文件 | 职责 |
|---|---|
| `analyzer.nsr` | `Checker` 定义、`checkProgramArena` 主流程、声明收集入口、诊断与作用域基建 |
| `analyzer_stmt.nsr` | 语句分析（val/赋值/返回/impl/函数体）、内建 Option 用法、所有权登记 |
| `analyzer_expr.nsr` | 表达式分析（调用、字面量、闭包、挂起标记）、带载荷枚举检查 |
| `analyzer_control.nsr` | 控制流（if/for/switch/match/select/scope/spawn），含分支状态合并接线 |
| `analyzer_rules.nsr` | 规则检查（可变性、接收者、字段、命名、跨界修饰符）、extern 校验 |
| `analyzer_effect.nsr` | 挂起效果分析（`!` 的传播判定）与错误传播检查 |

### 2.2 所有权与内存

| 文件 | 职责 |
|---|---|
| `ownership_model.nsr` | **三层状态模型**：`OwnershipState` × `BorrowState` × `InitState` 与全部 `canXxx()` 判定 |
| `ownership_of.nsr` | **归属枚举** `Ownership`（Stack/Region/Heap/Shared/Borrowed） |
| `borrow_checker.nsr` | 借用检查器：move/borrow/作用域生命周期/循环内 move |
| `decl.nsr` | `Collector` 定义 + 声明收集（类型别名 → 结构体壳 → 其余声明 → 全局值） |
| `branch.nsr` | `analyzeBranchBegin`/`analyzeBranchEnd`/`finishBranches`：分支协议的**唯一**实现 |
| `markers.nsr` | `NodeMarker` / `MemoryMarkers`：按 arena 下标索引的内存标记存储 |

### 2.3 类型与符号

| 文件 | 职责 |
|---|---|
| `types.nsr` | 类型推断辅助（`ResolveTypeName` 包装、可赋值判定、字面量适配） |
| `symbols.nsr` | 符号表（嵌套作用域、包级短名覆盖、泛型类型参数绑定）+ 释放描述 |
| `generics.nsr` | 泛型单态化、类型实参推断、约束校验 + `Inferrer`（表达式类型推断） |
| `globals.nsr` | 全局值（常量求值、初始化顺序、跨包全局） |
| `packageload.nsr` | 导入包的符号装载 + 挂起扫描 |
| `enum_payload.nsr` | 带载荷枚举的布局与匹配绑定 |
| `option_builtin.nsr` | 内建 `Option<T>` 的构造器与类型 |
| `extern.nsr` | `extern` 声明校验 |
| `unsafe.nsr` | `unsafe` 块与裸指针操作校验 |

### 2.4 并发相关

| 文件 | 职责 |
|---|---|
| `spsc_detect.nsr` | 编译期 SPSC 判定（`chan.new` → `nsoar_chan_new_spsc`） |
| `chan_role.nsr` | 通道端点角色推导（Sender / Receiver / Both）、同包多文件与并发检查 |
| `lock_track.nsr` | 持锁跨挂起点检测 |
| `effect.nsr` | 参数效果分析（只读 / 逃逸 / `mut`） |

## 3. 主流程

编译主链（`driver/compiler.nsr`）走 **arena 单轨**：

```
Tokens
 │
 ├─ parser.ParseArena()          → Ast（nodes / roots / imports）
 ├─ CollectImportsArenaInto()    装载导入包符号
 ├─ CollectProjectArenaInto()    收集本项目声明
 │
 └─ checkProgramArena(nodes, roots)   第二遍：类型检查 + 所有权 + 并发效果
     └─ 输出 MemoryMarkers
```

Go 版是「两遍扫描 + 单一 AST」；自举因为 AST 是平坦数组，收集与检查
都按**索引只读遍历**，不需要重新解析第二份 AST。

## 4. 所有权模型（三层状态）

一个变量的全部可操作性由三层**正交**状态推导（`ownership_model.nsr`）：

| 层 | 取值 | 回答的问题 |
|---|---|---|
| `OwnershipState` | `OwnValid` / `OwnMoved` / `OwnDropped` / `OwnShared` | 值是否还存在、能否 move/drop |
| `BorrowState` | `BorrowFree` / `BorrowRead` / `BorrowWrite` | 当前是否允许读、写、再借用 |
| `InitState` | `InitValid` / `InitPartiallyMoved` | 整个值可用，还是部分字段已移走 |

**所有状态判断必须走 `canRead/canWrite/canMove/canDrop/canBorrowRead/canBorrowWrite`**，
不要直接比较枚举值——直接比较会漏掉另外两层的约束。

三层独立合并：
- 借用结束按「剩余借用」重算，不需要猜「回到哪个所有权状态」；
- 分支合流时所有权与初始化分别合并，借用层在汇合点必然为空；
- 重新初始化整体重置三层（`NewOwnedInfo()`），不逐字段赋值。

### 4.1 归属枚举（`ownership_of.nsr`）

`Ownership` 是「值由谁负责释放」的**权威来源**：

| 取值 | 含义 | 释放者 |
|---|---|---|
| `OwnNoResource` | 不持有堆资源（标量、句柄、借用视图） | — |
| `OwnOnStack` | 栈帧内 | 函数返回 |
| `OwnInRegion` | 作用域 arena | 作用域结束回滚 |
| `OwnOnHeap` | 独立堆所有权 | 持有者离开作用域 |
| `OwnRefCounted` | `Shared<T>` 引用计数 | 最后一个引用 |
| `OwnAsBorrow` | 借用视图（容器元素/字段/切片） | 宿主 |

`AllocKind` / `LocalAlloc` / `AllocRef` 是它的**派生视图**。

### 4.2 借用检查器（`borrow_checker.nsr`）

`VarState` 承载单个变量的完整状态（字段与 Go 的 `BorrowVariableState` 对应）：

```nsr
struct VarState {
    name        string
    state       OwnState        // 所有权层
    borrows     []BorrowInfo    // 活跃借用明细（诊断用）
    moveLine    i64             // 转移位置
    moveColumn  i64
    moveReason  string          // 转移原因（如「Task 已被 wait() 消费」）
    dropLine    i64             // 释放位置
    dropColumn  i64
    scopeLevel  i64             // 所在作用域层级
    everMoved   bool            // 曾 move（即使重初始化也不能进 arena/栈）
    allocNode   i64             // 声明节点的 arena 下标（drop 标记挂在这里）
    captured    bool            // 被闭包捕获（不自动释放）
}
```

检查规则：
- move 后不能使用；重新赋值恢复可用
- 借用期间不能 move / 重新赋值
- `BorrowWrite` 独占：不能有其他任何借用
- 循环内不能转移**循环外**声明的变量（第二轮会读到已释放内存）
- 字段级部分移动：`s.a.move()` 后 `s.b` 仍可用

## 5. 分支协议（`branch.nsr`）

if / switch / match / select **共用**一份实现。协议顺序本身有语义：

```
Snapshot → analyzeBranchBegin(EnterScope) → 分析体
→ analyzeBranchEnd(ExitScope → Snapshot) → Restore → Merge → PropagateEverMoved
```

顺序写错就是 bug：
- `Snapshot` 必须在 `EnterScope` 之前（基线不含分支内声明）；
- `ExitScope` 必须在产出分支终态快照之前（局部已出栈）；
- `Restore` 必须在分析另一分支之前（两条分支从同一基线出发）；
- `Merge` 必须在 `PropagateEverMoved` 之前（Merge 会重置未 move 分支的状态）。

**与 Go 的实现差异**：Go 的 `analyzeBranch(base, pos, exits, body func())`
用闭包参数把「分析分支体」包进去；Nsoar 没有闭包值/lambda，改为
`analyzeBranchBegin()` / `analyzeBranchEnd()` 两个方法，调用方在两者之间
写分支体分析。语义完全一致。

## 6. 内存标记（`markers.nsr`）

`NodeMarker` 按 arena 下标关联 AST 节点，供 NIR 层注入 drop：

| 字段 | 用途 |
|---|---|
| `Ownership` / `OwnershipSet` | 归属（权威，见 §4.1） |
| `DropKind` / `DropDesc` / `DropTable` | 释放方式与描述串 |
| `NeedDrop` / `DropReason` / `DropPosLine` / `DropPosCol` | 是否释放、为何释放、在哪 |
| `IsMoved` / `MovePosLine` / `MovePosCol` | 所有权是否已转移 |
| `Captured` | 被闭包捕获（不自动释放） |
| `DropperFn` | 用户自定义析构（`impl` 中的 `fn drop`） |
| `PooledFree` | 内建 `Option<T>` 走池化释放 |
| `AutoSpsc` | 编译期可降级为 SPSC 通道 |
| `ChanReceiverOnly` | 该通道句柄只用于接收（不计发送端） |
| `BorrowViewNoClone` | 借用视图 + 宿主只读 → 跳过深克隆 |

## 7. 并发效果分析

| 能力 | 文件 | 说明 |
|---|---|---|
| 挂起效果传播 | `analyzer_effect.nsr` | `!` 调用 → 函数可能挂起；沿调用图传播 |
| 参数效果 | `effect.nsr` | 固定点迭代判定只读 / 逃逸 / `mut` |
| SPSC 判定 | `spsc_detect.nsr` | 编译期证明单发单收 → 免原子位置推进 |
| 端点角色 | `chan_role.nsr` | 只发送 / 只接收 / 双向（保守） |
| 持锁检测 | `lock_track.nsr` | 持锁跨挂起点 → 编译错误 |

设计依据见 [09_编译器 · 并发生命周期模型](../../docs/语言文档/09_编译器/08_并发生命周期模型.md)。

## 8. 公开 API

```nsr
// NewChecker 创建检查器（符号表按值转入，用完即弃）
fn NewChecker(st SymbolTable, file string, pkg string) : Checker

// checkProgramArena 主入口：按索引只读遍历 arena
fn self mut checkProgramArena(mut nodes []parser.AstNode, mut roots []i64)

// NewCollector 创建收集器
fn NewCollector(file string, pkg string) : Collector

// CollectImportsArenaInto / CollectProjectArenaInto 收集导入包 / 本项目声明
fn CollectImportsArenaInto(mut c Collector, mut ast parser.Ast)
fn CollectProjectArenaInto(mut c Collector, mut ast parser.Ast)

// 供翻译器消费的查询接口
fn self IsReadOnlyParam(funcName string, index i64) : bool
fn self IsMutParam(funcName string, index i64) : bool
fn self IsFuncInherited(funcName string) : bool
```

## 9. 测试覆盖

测试位于 `tests/semantic/`（独立 `package main`，因为 Nsoar 一个目录只能有一个包）：

| 文件 | 覆盖 |
|---|---|
| `check_test.nsr` | 声明、类型、作用域、所有权、控制流（24 个用例） |
| `collect_test.nsr` | 声明收集（struct / enum / fn / 全局 / 前向引用） |
| `infer_arena_test.nsr` | 类型推断（arena 版） |
| `effect_arena_test.nsr` | 参数效果分析 |
| `borrow_test.nsr` | 借用检查 |
| `check_call_arena_test.nsr` | 调用检查 |
| `check_conc_arena_test.nsr` | 并发检查 |
| `check_conc_call_arena_test.nsr` | 并发调用检查 |
| `check_decl_arena_test.nsr` | 声明检查 |
| `check_error_arena_test.nsr` | 错误组检查 |
| `check_lit_arena_test.nsr` | 字面量检查 |
| `check_op_arena_test.nsr` | 运算符检查 |
| `check_own_arena_test.nsr` | 所有权检查 |
| `check_unsafe_arena_test.nsr` | unsafe 检查 |
| `check_util_arena_test.nsr` | 类型工具函数 |
| `arena_collect_test.nsr` | enum 轨 vs arena 轨对照 |
| `symbols_test.nsr` | 符号表 |
| `desc_test.nsr` | 释放描述 |
| `typesutil_test.nsr` | 类型工具 |
| `effect_test.nsr` | 效果分析 |
| `infer_test.nsr` | 类型推断 |

## 10. 依赖

```
semantic → core   (DataType, Pos, Drop 常量)
semantic → parser (AstNode, Ast, 只读访问器)
```

## 11. 设计约束（修改本包前必读）

1. **单一入口**：变量声明的全部影响走 `declareVar`，形参走 `declareParam`，
   分支协议走 `analyzeBranchBegin`/`analyzeBranchEnd`/`finishBranches`。
   不要在别处重复这些逻辑。
2. **状态判定走 `canXxx`**：不要直接比较 `Info.state`。
3. **归属只写一处**：不要在各转移点分别 switch 表达式类型。
4. **保守优先**：任何无法确定的情况（闭包、别名、动态类型）都按最保守
   方向处理——漏判只损失优化或检查，误判会破坏内存安全。
5. **arena 只读约定**：`mut nodes []parser.AstNode` 形参下读 `nodes[i].xxx`
   是只读视图，可重复读、不消费；违反会导致 use-after-move。

架构分工详见 [09_编译器 · 语义层架构](../../docs/语言文档/09_编译器/07_语义层架构.md)。

## 12. 与 Go 版的实现差异（语义等价）

以下差异全部是**语言能力决定的实现手段不同**，判定结果与 Go 版一致：

| 项 | Go | 自举 | 说明 |
|---|---|---|---|
| AST 表示 | 接口 + 类型断言 | 平坦数组 + i64 索引 | 语言能力差异，`docs/开发流程/自举AST架构.md` 权威规定 |
| 分支协议 | `analyzeBranch(base, pos, exits, body func())` 闭包参数 | `analyzeBranchBegin()` / `analyzeBranchEnd()` 两方法 | Nsoar 无闭包值/lambda；调用方在两者之间写分支体分析，`Snapshot → EnterScope → 分析 → ExitScope → Snapshot → Restore → Merge → PropagateEverMoved` 顺序完全一致 |
| SPSC 遍历 | `walkASTNodes` 用 `reflect` 反射遍历全部导出字段 | `spscWalkNodes` 按 `Kind` 递归 `a..e` / `kids` / `kids2` 槽位 | Nsoar 无反射；arena 槽位在 `flatten.nsr` 里固定，按 Kind 分派覆盖同一节点集合 |
| SPSC 函数体查找 | `a.fnAsts[fnName]`（`map[string]*fnEntry` 存 AST） | `fnArenaNames`/`fnArenaIdx` 平行数组存**节点下标**，需要时从当前 arena 读 | 自举不能保存 AST 副本（`decl.nsr:101` 记录过实测 use-after-free）；存下标避开了生命周期问题，读到的内容相同 |
| `Diagnostics` | `core.Diagnostics` 变参 `Error(pos, fmt, args...)` | 各层自有 `Diags`（parser/semantic/driver），单参数 `msg` | Nsoar 无变参（`已知限制总览.md`）；调用方拼好字符串再传入 |
| 推断器命名 | `Analyzer.inferExpr`（enum 版） | `Inferrer.inferExprArena`（arena 版） | 名称后缀不同，推断规则逐条对应 |

**已实现、与 Go 语义一致的能力**（无差距）：

- 三层所有权模型（`OwnershipState` × `BorrowState` × `InitState`）与全部 `canXxx` 判定
- 归属枚举 `Ownership` 六档（NoResource/OnStack/InRegion/OnHeap/RefCounted/AsBorrow）
- 分支协议：`if` / `switch` / `match` / `select` **全部**接入状态合并
- SPSC 编译期判定：四条判据全部实现（变量唯一使用点、两次 `clone` 作 spawn 实参、非循环内 spawn、目标函数形参只 send/recv/close）
- 持锁跨挂起点检测（含标准库豁免、加锁自身排除）
- 参数效果固定点迭代（只读 / 逃逸 / `mut`）
- 带载荷枚举、`Option<T>` 内建、`extern`、`unsafe` 校验
