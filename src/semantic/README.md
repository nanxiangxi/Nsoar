# 语义分析器（semantic）

## 1. 职责

对 AST 做类型检查、作用域分析、所有权与借用分析、并发效果分析，
输出**带类型的 AST** 与 **MemoryMarkers**（内存标记表，供 NIR 层注入 drop）。

本包是「编译器推导内存」的核心：Nsoar 无 GC、无手工 `free`，
值的归属、释放时机、跨边界合法性全部在这里判定。

## 2. 文件结构

### 2.1 分析器主干

| 文件 | 职责 |
|---|---|
| `analyzer.go` | `Analyzer` 定义、`Analyze` 主流程、声明收集入口 |
| `analyzer_stmt.go` | 语句分析（val/赋值/返回/impl/函数体） |
| `analyzer_expr.go` | 表达式分析（调用、字面量、闭包、挂起标记） |
| `analyzer_control.go` | 控制流（if/for/switch/match/select/scope/spawn） |
| `analyzer_rules.go` | 规则检查（可变性、接收者、字段、命名、跨界修饰符） |
| `analyzer_effect.go` | 挂起效果分析（`!` 的传播判定） |

### 2.2 所有权与内存

| 文件 | 职责 |
|---|---|
| `ownership_model.go` | **三层状态模型**：`OwnershipState` × `BorrowState` × `InitState` 与全部 `canXxx()` 判定 |
| `ownership_of.go` | **归属枚举** `Ownership`（Stack/Region/Heap/Shared/Borrowed）与 `setOwnership` |
| `borrow_checker.go` | 借用检查器：move/borrow/作用域生命周期/循环内 move |
| `decl.go` | `declareVar` / `declareMutParam`：变量与形参的**唯一**登记入口 |
| `branch.go` | `analyzeBranch` / `finishBranches`：分支协议的**唯一**实现 |
| `markers.go` | `NodeMarker` / `MemoryMarkers`：按 NodeID 索引的内存标记存储 |

### 2.3 类型与符号

| 文件 | 职责 |
|---|---|
| `types.go` | 类型推断（`ResolveTypeName` / `InferExprType` / `InferCallType` …） |
| `symbols.go` | 符号表（嵌套作用域、包级短名覆盖、泛型类型参数绑定） |
| `generics.go` | 泛型单态化、类型实参推断、约束校验 |
| `globals.go` | 全局值（常量求值、初始化顺序、跨包全局） |
| `packageload.go` | 导入包的符号装载 |
| `enum_payload.go` | 带载荷枚举的布局与匹配绑定 |
| `option_builtin.go` | 内建 `Option<T>` 的构造器与类型 |
| `extern.go` | `extern` 声明校验 |
| `unsafe.go` | `unsafe` 块与裸指针操作校验 |

### 2.4 并发相关

| 文件 | 职责 |
|---|---|
| `spsc_detect.go` | 编译期 SPSC 判定（`chan.new` → `nsoar_chan_new_spsc`） |
| `chan_role.go` | 通道端点角色推导（Sender / Receiver / Both） |
| `lock_track.go` | 持锁跨挂起点检测 |
| `effect.go` | 参数效果分析（只读 / 逃逸 / `mut`） |

## 3. `Analyze` 主流程

```
AST
 │
 ├─ analyzeImport()            装载导入包符号（函数签名可能引用包内类型）
 ├─ collectDeclarations()      第一遍：类型别名 → 结构体壳 → 其余声明
 ├─ collectGlobalVals()        全局值预注册 + 常量求值
 ├─ finalizeGlobals()          初始化顺序
 ├─ computeParamEffects()      参数效果固定点迭代（只读/mut）
 │
 └─ analyzeProgram()           第二遍：类型检查 + 所有权 + 并发效果
     └─ 输出 MemoryMarkers
```

## 4. 所有权模型（三层状态）

一个变量的全部可操作性由三层**正交**状态推导（`ownership_model.go`）：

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
- 重新初始化整体重置三层（`newOwnedInfo()`），不逐字段赋值。

### 4.1 归属枚举（`ownership_of.go`）

`Ownership` 是「值由谁负责释放」的**权威来源**：

| 取值 | 含义 | 释放者 |
|---|---|---|
| `OwnNoResource` | 不持有堆资源（标量、句柄、借用视图） | — |
| `OwnOnStack` | 栈帧内 | 函数返回 |
| `OwnInRegion` | 作用域 arena | 作用域结束回滚 |
| `OwnOnHeap` | 独立堆所有权 | 持有者离开作用域 |
| `OwnRefCounted` | `Shared<T>` 引用计数 | 最后一个引用 |
| `OwnAsBorrow` | 借用视图（容器元素/字段/切片） | 宿主 |

`AllocKind` / `LocalAlloc` / `AllocRef` 是它的**派生视图**，
只能通过 `setOwnership()` 同步，其余代码不得直接写这三个字段。

### 4.2 借用检查器（`borrow_checker.go`）

`BorrowVariableState` 承载单个变量的完整状态：

```go
type BorrowVariableState struct {
    Name          string
    Info          OwnershipInfo   // 三层状态（权威）
    Borrows       []BorrowInfo    // 活跃借用明细（诊断用）
    MovePos       core.SourcePos  // 转移位置
    MoveReason    string          // 转移原因（如「Task 已被 wait() 消费」）
    DropPos       core.SourcePos  // 释放位置
    ScopeLevel    int             // 所在作用域层级
    EverMoved     bool            // 曾 move（即使重初始化也不能进 arena/栈）
    AllocNodeID   core.NodeID     // 声明节点（drop 标记挂在这里）
    DropKind      string          // 释放方式（core.Drop*）
    DropDesc      string          // 释放描述串（运行时深释放）
    DropTable     string          // 递归类型描述表（desc 中 @N 引用）
    DeclLoopDepth int             // 声明时的循环深度
    FieldCount    int             // 结构体字段总数（判断「全部移走」）
    HeapBody      bool            // 本体恒在堆（内建 Option<T>）
    FrameBody     bool            // 本体在任务帧内（chan.recv 的无分配路径）
}
```

检查规则：
- move 后不能使用；重新赋值恢复 `OwnValid`
- 借用期间不能 move / 重新赋值
- `BorrowWrite` 独占：不能有其他任何借用
- 循环内不能转移**循环外**声明的变量（第二轮会读到已释放内存）
- 字段级部分移动：`s.a.move()` 后 `s.b` 仍可用

## 5. 分支协议（`branch.go`）

if / switch / match / select **共用**一份实现。协议顺序本身有语义：

```
Snapshot → EnterScope → 分析体 → ExitScope → FinalizeBranchLocals
→ Snapshot → Restore → Merge → PropagateEverMoved
```

顺序写错就是 bug：
- `Snapshot` 必须在 `EnterScope` 之前（基线不含分支内声明）；
- `FinalizeBranchLocals` 必须在 `ExitScope` 之后（局部已出栈，但 drop 标记仍要定型）；
- `Restore` 必须在分析另一分支之前（两条分支从同一基线出发）；
- `Merge` 必须在 `PropagateEverMoved` 之前（Merge 会重置未 move 分支的 IsMoved）。

## 6. 内存标记（`markers.go`）

`NodeMarker` 按 NodeID 关联 AST 节点，供 NIR 层注入 drop：

| 字段 | 用途 |
|---|---|
| `Ownership` / `OwnershipSet` | 归属（权威，见 §4.1） |
| `DropKind` / `DropDesc` / `DropTable` | 释放方式与描述串 |
| `NeedDrop` / `DropReason` / `DropPos` | 是否释放、为何释放、在哪 |
| `IsMoved` / `MovePos` | 所有权是否已转移 |
| `Captured` | 被闭包捕获（不自动释放） |
| `DropperFn` | 用户自定义析构（`impl` 中的 `fn drop`） |
| `PooledFree` | 内建 `Option<T>` 走池化释放 |
| `AutoSpsc` | 编译期可降级为 SPSC 通道 |
| `ChanReceiverOnly` | 该通道句柄只用于接收（不计发送端） |

## 7. 并发效果分析

| 能力 | 文件 | 说明 |
|---|---|---|
| 挂起效果传播 | `analyzer_effect.go` | `!` 调用 → 函数可能挂起；沿调用图传播 |
| 参数效果 | `effect.go` | 固定点迭代判定只读 / 逃逸 / `mut` |
| SPSC 判定 | `spsc_detect.go` | 编译期证明单发单收 → 免原子位置推进 |
| 端点角色 | `chan_role.go` | 只发送 / 只接收 / 双向（保守） |
| 持锁检测 | `lock_track.go` | 持锁跨挂起点 → 编译错误 |

设计依据见 [09_编译器 · 并发生命周期模型](../../docs/语言文档/09_编译器/08_并发生命周期模型.md)。

## 8. 公开 API

```go
// NewAnalyzer 创建语义分析器
func NewAnalyzer(filePath string) *Analyzer

// Analyze 分析程序，返回（带类型的 AST，内存标记，诊断）
func (a *Analyzer) Analyze(program *parser.Program) (*parser.Program, *MemoryMarkers, *core.Diagnostics)

// 供翻译器消费的查询接口
func (a *Analyzer) IsReadOnlyParam(funcName string, index int) bool
func (a *Analyzer) IsMutParam(funcName string, index int) bool
func (a *Analyzer) IsFuncInherited(funcName string) bool
func (a *Analyzer) InheritedReturnTypes() map[string]*core.DropType
func (a *Analyzer) StructDroppersGet(structName string) string
func (a *Analyzer) StructClonersGet(structName string) string
func (a *Analyzer) GlobalEnv() *GlobalEnv
```

## 9. 测试覆盖

| 文件 | 测试数 | 覆盖 |
|---|---|---|
| `analyzer_test.go` | 24 | 声明、类型、作用域、所有权、控制流 |
| `closure_capture_test.go` | 9 | 闭包捕获的边界（遮蔽/嵌套/字段/可变方法/mut 实参） |
| `chan_role_test.go` | 4 | 通道端点角色推导 |
| `lock_track_test.go` | 3 | 持锁跨挂起点检测 |
| `effect_index_test.go` | 2 | 形参效果表的下标基准 |

## 10. 依赖

```
semantic → core   (Type, SourcePos, NodeID, Diagnostics)
semantic → parser (AST 节点)
```

## 11. 设计约束（修改本包前必读）

1. **单一入口**：变量声明的全部影响走 `declareVar`，形参走 `declareMutParam`，
   分支协议走 `analyzeBranch`/`finishBranches`。不要在别处重复这些逻辑。
2. **状态判定走 `canXxx`**：不要直接比较 `Info.State`。
3. **归属只写 `setOwnership`**：不要直接写 `AllocKind`/`LocalAlloc`/`AllocRef`。
4. **来源判定只写 `ownershipOfInit`**：新增「值来自哪里」的语法时改这一处，
   不要在各转移点分别 switch 表达式类型。
5. **保守优先**：任何无法确定的情况（闭包、别名、动态类型）都按最保守
   方向处理——漏判只损失优化或检查，误判会破坏内存安全。

架构分工详见 [09_编译器 · 语义层架构](../../docs/语言文档/09_编译器/07_语义层架构.md)。
