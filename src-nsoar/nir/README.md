# 自举 NIR 层（src-nsoar/nir）

用 Nsoar 重写 `src/nir`（Go 版），目标是**生成的 NIR 与 Go 版逐字节一致**。

**设计原则：完全照 Go。** 字段名、方法名、类型名、文件划分、包划分全部与 Go 一一对应。
Nsoar 的导出管理只比 Go 严格在**包级符号命名**（必须 PascalCase 才能跨包），
而 Go 的导出字段/方法本来就是 PascalCase —— 所以「Go 能做的，Nsoar 都能做」。

## 目录结构与 Go 一一对应

| 自举路径 | Go 源 | 包名 |
|---|---|---|
| `builder.nsr` | `src/nir/builder.go` | `nir` |
| `ir.nsr` | `src/nir/values.go` | `nir` |
| `inst.nsr` | `src/nir/instructions.go` | `nir` |
| `module.nsr` | `src/nir/module.go` | `nir` |
| `vrtypes.nsr` | `src/nir/vrtypes.go` + `mapkey.go` | `nir` |
| `framelayout.nsr` | `src/nir/framelayout.go` | `nir` |
| `frameliveness.nsr` | `src/nir/frameliveness.go` | `nir` |
| `gen/translator.nsr` | `src/nir/gen/translator.go` | `nirgen` |
| `gen/translator_fn.nsr` | `src/nir/gen/translator_fn.go` | `nirgen` |
| `gen/translator_val.nsr` | `src/nir/gen/translator_val.go` | `nirgen` |
| `gen/translator_control.nsr` | `src/nir/gen/translator_control.go` | `nirgen` |
| `gen/translator_expr.nsr` | `src/nir/gen/translator_expr.go` | `nirgen` |
| `gen/translator_operator.nsr` | `src/nir/gen/translator_operator.go` | `nirgen` |
| `gen/translator_types.nsr` | `src/nir/gen/translator_types.go` | `nirgen` |
| `gen/translator_slice.nsr` | `src/nir/gen/translator_slice.go` | `nirgen` |
| `gen/translator_call.nsr` | `src/nir/gen/translator_call.go` | `nirgen` |
| `gen/translator_builtins.nsr` | `src/nir/gen/translator_builtins.go` | `nirgen` |
| `gen/translator_generic.nsr` | `src/nir/gen/translator_generic.go` | `nirgen` |
| `gen/translator_match_select.nsr` | `src/nir/gen/translator_match_select.go` | `nirgen` |
| `gen/translator_enum.nsr` | `src/nir/gen/translator_enum.go` | `nirgen` |
| `gen/translator_closure.nsr` | `src/nir/gen/translator_closure.go` | `nirgen` |
| `gen/translator_memory.nsr` | `src/nir/gen/translator_memory.go` | `nirgen` |
| `gen/translator_globals.nsr` | `src/nir/gen/translator_globals.go` | `nirgen` |
| `gen/blocks.nsr` | （Go 的 `module.go` 块方法，见下） | `nirgen` |
| `lower/lowerer.nsr` | `src/nir/lower/lowerer.go` | `nirlower` |

### 待建（尚未移植，按 Go 文件 1:1 建）

| 待建路径 | Go 源 | 包名 |
|---|---|---|
| `gen/translator_unsafe.nsr` | `translator_unsafe.go` | `nirgen` |
| `gen/translator_option.nsr` | `translator_option.go` | `nirgen` |
| `gen/translator_package.nsr` | `translator_package.go` | `nirgen` |
| `gen/fixed_array.nsr` | `fixed_array.go` | `nirgen` |
| `gen/safepoint_analysis.nsr` | `safepoint_analysis.go` | `nirgen` |
| `opt/optimizer.nsr` | `opt/optimizer.go` | `niropt` |
| `opt/bce.nsr` | `opt/bce.go` | `niropt` |
| `opt/looplen.nsr` | `opt/looplen.go` | `niropt` |
| `opt/optimizer_fold.nsr` | `opt/optimizer_fold.go` | `niropt` |
| `opt/tailcall.nsr` | `opt/tailcall.go` | `niropt` |
| `state/transform.nsr` | `state/transform.go` | `state` |
| `inject/injector.nsr` | `inject/injector.go` | `nirinject` |
| `inject/liveness.nsr` | `inject/liveness.go` | `nirinject` |

## 命名规则（`docs/语言文档/01_语法/05_naming.md`）

| 级别 | 形态 | 可见范围 |
|---|---|---|
| 全局导出 | `PascalCase` | 任何导入该包的代码 |
| 本包共享 | `camelCase`（首字母小写+后续含大写） | 同包所有文件 |
| 本文件私有 | 全小写/下划线 | 声明所在文件 |

**关键**：§3 规定「**方法名、字段名不参与判定**（随所属类型的可见性）」。因此
`nir.Module` 是导出类型，它的字段（`Functions`/`Blocks`/`Instrs`…）无论大小写都跨包可用；
与 Go 完全一致地写成 PascalCase 即可。

## 与 Go 的字段级差异（`Gen` vs `Translator`）

`Gen` 有 **146** 个字段，Go 的 `Translator` 有 **120** 个。逐名对比结果：

### 自举有、Go 没有（35 个实现细节）

| 类别 | 字段 | 为什么 |
|---|---|---|
| 值语义替代指针 | `curFn`、`curEmitBlock`、`scopeEnds` | Go 用 `*BasicBlock` 指针；自举用下标 + 回填记录表 |
| 单层 ifResult 快照 | `ifResultName`、`ifResultType`、`ifResultCtxName`、`ifResultCtxType` | Go 的 `ifResultStack` 是结构体栈；自举用平行数组 |
| 作用域双轨（旧） | `scopeNames`、`shadowSeq`、`fnDeclNames`、`arenaNeededStack`、`arenaPopPending`、`fnArenaNeeded` | 自举早期的遮蔽改名/arena 水位实现；逐步被 `declScopes` 取代 |
| 全局（旧） | `globalNames`、`globalNIRNames`、`globalSrcTypes`、`globalInits`、`globalIsMut` | Go 用 `globals *semantic.GlobalEnv`；自举用平行数组 |
| 枚举（旧） | `enumVariants`、`enumTags`、`typeArgBind` | 自举早期的枚举表；逐步被 `enumPayloadSlots` 等 Go 同名表取代 |
| 结构体（旧） | `structs`、`varStructs`、`methodBodies` | 自举早期的结构体表；逐步被 `structFields`/`structFieldIndices` 取代 |
| 闭包捕获（旧） | `capturePreload`、`cloCapOrder`、`cloCapTypes` | Go 用 `closureCaptures`；自举需按槽位顺序，故拆三表 |
| 其它 | `fnNames`、`curFnRetType` | 调用点解析 / match 值类型兜底 |

> 这些「旧」表在阶段 3–7 逐行照抄 Go 时会逐步迁移到 Go 的同名表上，
> 迁移完成后删除。现在保留是为了不破坏当前可编译状态。

### Go 有、自举没有（2 个）

| Go 字段 | 为什么自举没有 |
|---|---|
| `onSpecialize func(...)` | Go 由 `cmd/build` 注入，用于单态化后**补跑语义分析**。自举的语义层在 NIR 之前已完成全部分析，无需回调 |
| `pkgLoader *module.Loader` | 自举的包加载在 `semantic` 层完成（记忆 `nsoar_nir_file_architecture` 已注明该偏差） |

### `markers` 已补（阶段 3.5：语义层对齐）

`semantic/markers.nsr` 已按 Go 的 `src/semantic/markers.go` 实现：
`MemoryMarkers` + `NodeMarker`（27 个字段全量）+ `AllocKind`/`DropReason`/`BorrowKind` 常量。

| Go | 自举 | 差异 |
|---|---|---|
| `map[core.NodeID]*NodeMarker` | `ids []i64` + `markers []NodeMarker` 平行数组 | Nsoar 的 map 值是结构体副本（改不回写），故用平行数组 + `GetOrCreate` 返回下标 |
| `Get(id)` 返回 `*NodeMarker` | `Get(id)` 返回 `NodeMarker` 副本 | 调用方只读字段，语义等价；要改走 `Set`/`MarkXxx` |
| `t.markers.Get(name.GetID())` | `t.markerOf(varName)` → `GetByName(varName, funcName)` | 自举 arena 的 `ValStmt` 只存变量名字符串（无独立名字节点），改按名字查 |

语义层在 `Checker.defineLocalAt`（对应 Go 的 `declareVar`）登记
`MarkAllocWithName(nodeIdx, AllocHeap, name)`，并在 `checkReturnArena` 调
`recordReturnInherit`（对应 Go 的 `exprIsArenaDerived → fnInherit[name] = true`）。

**7 个回调字段的替代**（保留 Go 的原名，改成数据表）：

| Go（回调） | 自举（数据表 + 查询方法） |
|---|---|
| `isReadOnlyParam(funcName, index) bool` | `isReadOnlyParam map[string]bool` + `isReadOnlyParamOf(fn, i)` |
| `isMutParam(funcName, index) bool` | `isMutParam map[string]bool` + `isMutParamOf(fn, i)` |
| `isFuncInherited(funcName) bool` | `isFuncInherited map[string]bool` + `isFuncInheritedOf(fn)` |
| `structDropper(structName) string` | `structDropper map[string]string` + `structDropperOf(name)` |
| `structCloner(structName) string` | `structCloner map[string]string` + `structClonerOf(name)` |

## 块操作原语

Go 的 `BasicBlock.AddInst` / `SetTerminator` / `Function.NewBlock` 是 `nir` 包内方法。
自举把**实现**放在 `Module` 上（`AddInst`/`UnshiftInst`/`SetTerminator`/
`BlockTerminatorNone`/`NewBlockIn`，需要 `(fi, bi)` 定位，因为 `Module.Functions`
是值切片而非指针切片），`gen/blocks.nsr` 里保留 `Gen` 侧的同名薄封装
（`pushInst`/`unshiftInst`/`setTerminator`/`blockTerminatorNone`/`newBlock`），
让翻译层能写 `self.pushInst(fi, bi, x)` 对应 Go 的 `block.AddInst(x)`。

## 阶段 0 已修的渲染错误（决定 NIR 文本逐字节一致）

| 指令 | 修前（错） | 修后（与 Go 一致） |
|---|---|---|
| `Trunc` | `%v1 = trunc %v0` | `%v1 = trunc i32` （Go 打 `i.To`） |
| `SExt` | `%v1 = sext %v0` | `%v1 = sext i64` |
| `ZExt` | `%v1 = zext %v0` | `%v1 = zext i64` |
| `FPExt` | `%v1 = fpext %v0` | `%v1 = fpext double` |
| `FPTrunc` | `%v1 = fptrunc %v0` | `%v1 = fptrunc float` |
| `StateDispatch` | `start=bb.3` | `start=bb3`（Go 无点号） |

## 进度

| 阶段 | 状态 |
|---|---|
| 阶段 0：数据层 + 渲染层对齐 | ✅ 完成（修 6 处渲染错误，补 framelayout/frameliveness） |
| 阶段 1：目录拆分（nir / gen / lower） | ✅ 完成（package → nir/nirgen/nirlower） |
| 阶段 2：`Gen` 状态机 | ✅ 完成（39 → 146 字段，Go 120 个全覆盖） |
| 阶段 3：表达式与运算符 | ✅ 完成（`translator_operator` 10/10，`translator_types` 全量重写） |
| 阶段 4：变量/作用域/控制流 | 🚧 部分（`genCond`/`consumeMergeBlock`/`infer*ValueType` 已补；`declScopes` 栈未接） |
| 阶段 5：调用/内建/切片 | 🚧 部分（`inferCallReturnType`/`inferMethodCallName`/`fnValueType` 已补；`genCall` 主体仍是简化版） |
| 阶段 6：闭包/泛型/枚举/match | 🚧 部分（泛型推断/单态化/枚举构造已补；闭包 4/30 函数） |
| 阶段 7：内存/全局/unsafe/option/package | 🚧 部分（`cloneDescTableIn`/`enumDesc`/`promoteArenaArgForMut` 已补） |
| 阶段 8：opt / state / inject | ❌ 未开始 |

### 本轮（阶段 3）关键修复

`genInfix` 从 177 行的桩变成 828 行的完整实现：

| 缺陷 | 修复 |
|---|---|
| 操作符 7 个 → 19 个 | 补 `> <= >= && \|\| & \| ^ &^ << >>` |
| 包限定全局 `pkg.Name` | 原来当字段访问 |
| 枚举成员 `Color.Red` | 含带载荷枚举的标签结构体构造 |
| `&&`/`\|\|` 短路 | 值位置不走短路会触发除零 |
| 浮点混合提升 | `PI * 2` 生成 `fmul double %x, 2`（clang 拒绝） |
| 窄整型公共类型 + 窄除法截断 | `int8 + int8` 按 i64 算 |
| 字符串比较走运行时 | `icmp` 比指针地址 → `"abc"=="abc"` 恒 false |
| 无符号比较 | 补 `ult/ugt/ule/uge` |
| `Shared<T>` 自动解引用 | 原来缺失 |
| 字段类型/偏移精确解析 | 原来退化成 i64 → 非法 IR |

另修：`collectStruct` / `collectEnums` **从不填充** Go 的 `structFields`、
`structFieldIndices`、`enumPayloadSlots`、`enumVariantOrder`、`enumBodySlots`、
`enumFieldOffsets`、`enumDecls` —— 导致所有依赖这些表的逻辑全部落空。

## 尚未完成（后续阶段）

详见 `~/.claude/plans/nsoar-nir-go-parity.md`。核心缺口：

1. `genStmt` 缺 9 类语句（`DeferStmt`/`SelectStmt`/`SpawnExpr`/`SuspendExpr`/
   `UnsafeStmt`/`UnionTypeExpr`/`ErrorHandlerExpr`/`ScopeExpr`/`FnStmt`）。
2. `genExpr` 缺 8 类表达式（`IfStmt`/`SwitchStmt`/`ScopeExpr`/`SpawnExpr`/
   `SuspendExpr`/`ErrorHandlerExpr`/`ErrorTagExpr`/`BlockExpr`）。
3. 闭包 4 / 30 函数、内建 6 / 18 函数、全局 6 / 21 函数。
4. `opt/` `state/` `inject/` 三层完全未开始。
5. `declScopes` 作用域栈尚未接入（当前仍在用 `scopeNames`/`arenaNeededStack` 双轨）。
