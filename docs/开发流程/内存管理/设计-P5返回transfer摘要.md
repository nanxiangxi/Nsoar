# 设计：P5 返回 provenance 摘要与区域移交统一

> 状态：**已实现**（2026-11-22；语义层 `return_summary.go` + 翻译层查询）
> 上游：MAL §3.5（transfer）、§9.5（尾段移交）、§9.6（跨函数摘要）
> 目标：用**单一份逐函数返回来源摘要**替代 `fnInherit` / `genericInherit`
> 启发式与 `retArenaDepth` 的 AST 猜测，使「是否需要 `region.transfer`」
> 与「调用方如何接收返回值」来自同一张表。

## 1. 现状与问题

| 机制 | 现状 |
|---|---|
| 语义层 `fnInherit`/`genericInherit` | 分析返回语句时置位；按函数**名字**做后缀/方法名匹配；泛型单态化时再补登记 |
| `analyzeFn` 末尾 | 若继承函数体内还有 `InLocalRegion` 变量 → 删除继承（字面量回退堆） |
| 翻译层 `isFuncInherited` 回调 | 同一判定被用于所有权标记（`OwnInCalleeRegion`）、`pendingArena`、成员初始化、返回深度 |
| `retArenaDepth`/`arenaExprDepth` | 独立 AST 启发式估算返回值所在作用域深度；`-2` 未知时走深克隆兜底 |
| NIR `Function.Inherited` | 翻译时按上面的布尔置位；注入阶段再传一份 `InheritedFuncs()` 名字集合（实际已无消费者） |

问题：
- 判定散落三处（语义布尔、翻译回调、NIR 布尔），同一函数可能出现不同结论；
- 只回答「是不是 arena」，无法回答「来自哪个参数」；参数转发的返回被当作
  Fresh，调用方多做一次拷贝/晋升；
- 名字后缀匹配脆弱（接收者变量名 vs 类型名、包限定、文件私有名）；
- `retArenaDepth` 与继承判定重复扫描 AST，且两者结论可能不一致。

## 2. 目标模型：返回来源摘要

每个函数一条摘要：

```text
ReturnSummary {
    Origin : Static | Fresh | Param(i) | Unknown
    Param  : i   （Origin == Param 时有效，i 含方法接收者）
}
```

含义：
- `Static`：返回值本体不在任何词法 region 内（标量、字符串、静态对象、堆闭包、
  全局、外部函数值）。
- `Fresh`：返回值是**本函数帧内新建**的 region 对象（字面量、局部容器派生的
  克隆、`try_scope` 容器块值、返回 `Fresh` 被调方的结果）。
- `Param(i)`：返回值来自第 i 个实参（直接返回参数，或参数字段/元素/切片视图）。
  调用方按该实参的来源接收，被调方**不需要**为它移交尾段。
- `Unknown`：无法静态证明。按 `Fresh` 保守处理（移交尾段、调用方按被调方
  region 接收），宁可泄漏不可悬垂。

### 2.1 函数体分析

按源码顺序维护 `变量名 → Origin`：

- 参数（含 `self`）→ `Param(i)`；
- `val x := e` / `x = e` → `origin(e)`；
- 循环/分支内的赋值与声明：分支各自在副本上分析，回到汇合点时按
  `merge` 合并（相同保留；含 `Fresh`/`Unknown` → `Unknown`；`Param(i)` 与
  `Param(j)` 不同 → `Unknown`；`Param` 与 `Static` → `Static`）。
- `r>` 值 → `origin(e)`；多条返回按 `merge` 合并。

### 2.2 表达式来源

| 表达式 | Origin |
|---|---|
| `StructLit` / `ArrayLit` / `MapLit` | Fresh |
| 标识符 | 变量表；未知标识符（全局/包常量）→ Static |
| `CallExpr` | 被调方摘要；`Param(i)` 时递归取第 i 个实参来源（方法调用含接收者作为实参 0） |
| `ErrorHandlerExpr` | 内层表达式；带 handler 时与 handler 块值 merge |
| `try_scope` 容器块值 | Fresh（值并入外层帧） |
| 字段访问 / 下标 / 切片 | 根对象来源（视图） |
| 闭包字面量 | Static（堆对象） |
| `CastExpr` / `PrefixExpr` / `YieldExpr` / `AssignExpr` | 操作数/右值来源 |
| 字面量常量 | Static |
| 其他 | Unknown |

### 2.3 固定点

函数间递归：`origin(CallExpr)` 需要被调方摘要。用带 visiting 的惰性求值 +
模块级缓存；遇到递归环 → Unknown。缓存按函数名（优先 NIR 规范名，回退源码
短名后缀匹配，与既有 `fnAstForName` 一致）。分析结束（`Analyze` 返回前）
统一重算一次并应用 `HasRegionVars` 规则，避免分析顺序影响结果。

### 2.4 与区域变量的互斥（保留现有约束）

`Fresh` 且函数体内存在 `InLocalRegion` 变量 → 该函数的返回字面量不能并入
调用方帧（否则无关临时对象被一并延长）。摘要把这类函数降为 `Static`
（翻译器不再为返回字面量置 `pendingArena`，字面量回退堆分配）。

### 2.5 派生判定

```text
Transfers(name) = Origin ∈ {Fresh, Unknown}
IsFuncInherited(name) = Transfers(name)
```

`Param(i)`/`Static` 不需要 `region.transfer`；函数退出按普通 fn mark 回滚。
`Unknown` 保守移交。

## 3. 翻译层统一

- `Translator.isFuncInherited` 回调保留（签名不变），实现改为查摘要；
  所有权标记 `OwnInCalleeRegion`、`pendingArena`、成员初始化全部自然一致。
- `retArenaDepth` 不再扫描 AST 猜继承：
  - 返回表达式 `origin(e)`：`Fresh` → 当前作用域顶（`len(declScopes)-1`）；
    `Param` / `Static` → `-1`（不在本帧）；`Unknown` → `-2`；
  - 调用表达式：`Fresh`/`Unknown` → 当前顶；`Param(i)` → 实参 i 的
    `arenaExprDepth`；`Static` → `-1`；
  - 标识符仍用翻译期 `arenaValDepth` 表（记录绑定时的深度）。
- `arenaExprDepth` 保留为「本地值 → 深度」查询，但不再调用
  `isFuncInherited` 猜测；未知形态仍返回 `-2`。

## 4. NIR 侧收编

- `nir.Function.Inherited` 由翻译器按摘要置位，是 NIR 的唯一布尔。
- 删除 `nirinject.Inject` 的 `inherits map[string]bool` 参数与
  `inj.isInherited`（已无消费者）。
- 删除 `semantic.Analyzer.InheritedFuncs()` 与 build 管线中的传参。
- `framerewind` 继续只读 `fn.Inherited`。

## 5. 删除清单

- `Analyzer.fnInherit` / `genericInherit` 字段及所有写入/删除点；
- `blockReturnsArena` / `stmtReturnsArena` / `exprArenaOrigin` /
  `templateReturnsArena`（由摘要分析替代）；
- `InheritedFuncs()` 导出与 inject/ build 的 inherits 参数；
- `exprIsArenaDerived` 的 `CallExpr → IsFuncInherited` 分支改为查摘要
  （保留函数名/错误处理器/try_scope 分类）；
- `arenaExprDepth` 的 `callExprArenaDepth` 名字匹配分支。

## 6. 验收

1. 四门禁：普通/ASan conformance、`nsoar std`、`go test ./...`。
2. 新增用例：
   - 返回参数（容器/结构体）→ 调用方按参数来源接收，不额外晋升；
   - 参数转发链（A→B→C）返回数组，深度与所有权正确；
   - 返回字面量（Fresh）继续 `region.transfer`，调用方不 drop；
   - 函数体内有无关 arena 临时 → 返回字面量回退堆（与旧规则一致）。
3. `trees`/递归构建峰值不劣化；`NSOAR_PERSIST=report` 清单不增加。
4. 逐函数摘要与 NIR `regionproof` 摘要交叉检查：语义 Fresh ⇒ NIR 摘要不得
   为 `Static`（可加测试，不改生成代码）。

## 7. 落地结果（2026-11-22）

- `src/semantic/return_summary.go`：摘要类型、函数体变量来源跟踪、分支
  汇合、跨调用图惰性求值 + `finalizeReturnSummaries` 固化。
- `IsFuncInherited`/`ReturnOriginOf` 成为唯一查询入口；旧布尔表与 AST 扫描
  全部删除。标量/字符串/指针/通道/任务/函数值/纯标签枚举返回直接 Static。
- 翻译层 `callExprArenaDepth` 查摘要；无摘要的外部直接调用按 Static、
  动态方法/函数值调用保守 `-2`。
- `nirinject.Inject` 删除 inherits 参数（该判定已无消费者）。
- 用例：`memory/124_return_provenance`、`semantic/return_summary_test.go`。
- 验收：conformance **1371/1371**（普通 + ASan），`nsoar std`、`go test`
  全绿；trees 基准 625–641ms（旧基线 688ms）。
