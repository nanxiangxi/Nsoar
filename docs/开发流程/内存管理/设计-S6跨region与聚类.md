# 设计：S6 跨 region 只读、区间包含证明、region 聚类与 compact

> 状态：S6-0 设计冻结（2026-11-21）
> 上游：`架构设计-内存抽象层MAL.md` §3.6/§3.8/§5.2/§9.2/§9.6/§9.10
> 进度：`MAL落地状态.md` §3；S1–S5 已落地，门禁默认强制。

## 1. 目标与范围

S6 在 Go 编译器上落地四件事：

1. **跨 region 只读**（MAL §3.8）：句柄所指对象与宿主不同 region 时，句柄是
   只读观察者，不能写、不能 transfer、不能作为所有权依据。
2. **区间包含证明**（MAL §9.2）：每个 region 有编译期 `(born, dies)`；句柄
   持久化到宿主 H 时证明 `R ⊇ H`，否则禁止该零拷贝持久化。
3. **region 聚类**（MAL §5.2）：按 last-use 把早死对象拆到独立 region；
   有可变引用关系强制合并；失败回退整作用域一个 region。
4. **compact**（MAL §3.6/§9.10）：编译器标记安全点并发射纯提示；运行时
   可以忽略，真实物理压实单列后续阶段。

**不在范围**：`src-nsoar` 自举源；跨 region 写/可变共享（只允许 `Shared<T>`）；
运行时 region 表；物理压实实现。

## 2. 三种 region 概念（不得混用）

| 概念 | 作用域 | 来源 | 用途 |
|---|---|---|---|
| 编译期 `RegionID` | **每函数内** 1..N（DFS 前序） | 翻译器 push/pop 词法作用域 | 区间比较、只读判定、聚类 |
| 编译期 `(Born, Dies)` | 每函数内单调计数 | 进入/退出作用域时 ++ | 包含关系 |
| 运行时 arena `tag` | 执行上下文（任务）或静态 region | `arenaAllocHandle` | 句柄高 32 位，物理寻址 |

不变量：

- 运行时 **零 region 状态**（MAL §9.6）：mark 槽不记录 `RegionID`，依赖边与
  区间全部编译期；`nsoar_region_mark` 的参数保持忽略。
- 编译器不得对句柄做算术，也不得把运行时 tag 与编译期 ID 比较（MAL §9.8）。
- `RegionID` 每函数重置，保证确定性与可比较；跨函数只通过摘要传播。

## 3. 作用域区间

对每个函数 F 构造作用域树：根 = 函数体；子 = if then/else、for 体、
for-in 体、match/switch 各 arm、select 各 arm、try_scope/scope 体、unsafe
块、显式嵌套块。闭包体/泛型特化体是独立函数。

括号编号：

```
enter(n): n.Born = ++bornClock
exit(n):  n.Dies = ++diesClock
```

性质：`A 包含 B ⟺ A.Born ≤ B.Born ∧ B.Dies ≤ A.Dies`；区间只嵌套或不相交。

| 形态 | 区间 |
|---|---|
| 作用域内 arena 分配 | `[scope.Born, scope.Dies]` |
| 循环体内分配 | 循环体作用域，每轮 mark/release 复用 |
| `try_scope` 产出容器 | 移交到外层：外层作用域区间 |
| 继承函数返回 | 调用点作用域区间（S4 transfer） |
| 函数根（fn 层） | `[1, fn.Dies]` |
| 静态 region（全局/非 arena 堆） | `[0, Ω]` |
| 断言/未知 | `⊥`，任何证明均不成立 |

控制流：

- **if/match/switch**：各分支独立作用域；分支值存到外层 = 跨 region 边，
  通常不包含 → 克隆（拥有型）或拒绝（显式零拷贝）。
- **循环**：体作用域每轮生死；体内对象存入循环外宿主 → 不包含。
- **提前返回/错误路径**：词法区间不变；释放时机由 S3/S4 的 `Pops`/transfer
  处理，不改变证明。
- **挂起**：词法作用域不结束，区间不变；marker 已在状态机帧槽（S3）。
- **闭包捕获/任务/spawn**：宿主视为静态 region；源必须静态或克隆（现状）。
- **静态 region**：包含一切有限区间；局部 region 永不包含静态宿主。

## 4. 对象 origin 分类

S6-1 在 NIR 函数上记录 `VarRegion map[string]int`：

- `> 0`：对象在本函数的该词法作用域分配（arena 数组/Map、继承函数返回到
  调用点、栈结构体按函数根区间保守处理）；
- `0`：静态 region（非 arena 容器/结构体走 `allocStatic*`；全局容器）；
- `-1`：未知（形参、无法追溯的调用结果）——**不参与任何证明**。

分配点不在每个指令上重复标注：宿主/来源都先归约到变量或容器基对象；
SSA 追溯不到的形态一律 `-1`。

## 5. 依赖边与包含证明

### 5.1 何时建边

| 位置 | 边 |
|---|---|
| `arr.push` / `arr[i]=v` / `m.set` / `obj.f=v` / 字面量元素 | 源 region → 容器/字段所在 region |
| `global_store` | 源 → 静态 |
| `return` | 源 → 调用方作用域（经函数摘要） |
| 普通调用实参 | 源 → 被调方摘要约束 |
| 闭包捕获 / spawn 实参 / 任务结果 / 通道发送 | 源 → 静态（现状为克隆/静态 region） |

标量、`string`（ARC）、`Chan`、`Shared<T>` 不产生 region 边。

### 5.2 判定

```
Proven   源 region 包含宿主 region（含同 region）
Refuted  明确不包含（宿主静态、宿主区间更宽）
Unknown  任一环节无法追溯（形参、未知调用、复杂控制流）
```

只有 `Proven` 才能支持零拷贝持久化；`Unknown` 与 `Refuted` 同等对待。

### 5.3 函数摘要

与 `computeParamEffects` 同构的轻量固定点（不做重量级效果系统）：

- 只回答：返回值来自哪个参数/新对象/静态；参数 i 是否可能被存入返回值/
  参数 j/全局；参数是否被写。
- 未知被调方 → 参数按逃逸、返回值 `Unknown`；递归不收敛 → `Closed=false`
  并保守。
- 调用点把实际实参 region 代入摘要约束，不满足即 `Refuted`。
- 第一阶段可先把所有形参视为 `Unknown`（更多克隆、绝不误证），摘要随后补。

## 6. 只读权限与失败策略

| 情形 | 权限 | 处理 |
|---|---|---|
| `Origin == Access` | 完整所有权 | 读/写/transfer/drop 均允许 |
| 跨 region 且 `Proven` | 只读观察者 | 允许零拷贝读；禁止写/transfer/作为所有权依据 |
| 跨 region 且 `!Proven` | 非法零拷贝 | 拥有型槽位：**深拷贝**（现状兜底）；显式/借用零拷贝：strict 下编译错误 |

**关键取舍**：深拷贝会消除跨 region 句柄，因此 §3.8/§9.2 的义务不触发；
S6 不把拥有型槽位改成“证不出就报错”，避免破坏现有值语义与用例。`strict`
模式只针对显式零拷贝路径，待稳定后再评估是否提升为默认。

禁止（无论证明结果）：

- 跨 region 写（`arr[i]=` / `m.set` / 字段赋值作用在跨 region 句柄上）；
- 跨 region transfer（现有 `region.transfer` 只改 mark，不接收句柄）；
- 把只读观察句柄登记为 drop/所有权依据。

## 7. region 聚类（S6-4）

1. 复用 `inject/liveness.go` 的 def-use/last-use 与 `frameliveness.go` 的
   块活跃性，求每个分配点的使用区间。
2. 并查集合并「存在可变引用关系」的对象（MAL §5.2 硬约束）。
3. 只允许满足以下条件的簇拆出独立 region：
   - 簇内分配在程序顺序上连续（append-only，不能重排）；
   - 簇区间彼此嵌套或不相交（与父作用域形成括号结构）；
   - 簇数量不超过内部阈值（默认 8/作用域）。
4. 任一条件不满足 → 合并回父簇；最终失败 → 整个作用域一个 region。
5. 簇边界复用 `nsoar_region_mark/release`（LIFO），不引入 region 表。
6. `directload` 看到簇内 release 必须保守放弃提升。

### 7.1 帧级收割合并（§8，2026-11-22 已完成）

原 `nir/inject/liveness.go` 的独立 pass 已删除，逻辑合并进 `nir/opt`：

- 语义层归属通过 `ValDeclInst.RegionBody / RegionBodySticky` 两个纯元数据位
  传递（`nirinject.MarkFrameRegions`，不插入任何指令）；
- `niropt.InsertFrameRewinds` 承载原 8 条保守规则（entry 直线代码、仅 fn 层、
  标量消费白名单、跨块/逃逸/字面量 region 一律放弃）；
- 与 `InsertClusterRewinds` 同属 region rewind 分析，但独立开关：帧级收割
  承载内存峰值正确性，不随 `NSOAR_REGION_CLUSTER=0` 关闭；
- 验证：探针程序的 NIR1/NIR2/NIR3/LLVM 与旧 pass **逐字节一致**；
  普通+ASan conformance 1366/1366。

## 8. compact（S6-5）

- 安全点：该 region 的句柄全部只在寄存器/栈槽、未持久化、不在
  `direct_load` 区间内；只对 context-local、长生命周期 region 插入。
- 编译器发 `CompactInst` → `nsoar_region_compact(regionID)` 纯提示
  （MAL §3.6：不调用也正确）。
- 静态 region 不插入；direct_load 区间跳过。
- **当前物理模型下的实现（S6-5b）**：块是独立 malloc 的，句柄 slot 是
  「块表下标 + 块内偏移」；搬移活块不改变句柄，也不产生碎片收益。因此
  运行时 compact 做唯一有意义的压实——**释放该 region 的 spare 空闲块
  缓存**。活块、块表、mark 槽一律不动，direct_load/句柄语义不受影响。
  连续 chunk 保留区 + 活块搬移需重写分配器，单列后续（当前无收益）。

## 9. 分期与开关

| 阶段 | 内容 | 行为变化 | 开关 |
|---|---|---|---|
| S6-1 ✅ | region 元数据（区间、VarRegion） | 无 | — |
| S6-2 ✅ | 区间包含证明（report-only，默认安静） | 无 | `NSOAR_REGION_PROOF=off|report|strict`；`..._DETAIL=1` 逐条 |
| S6-3 ✅ | 借用视图零拷贝（声明处视图） | 默认开启 | `NSOAR_REGION_ZEROCOPY=0|report`；默认 on |
| S6-4a ✅ | 聚类分析（report-only） | 无 | `NSOAR_REGION_CLUSTER=report`；`..._DETAIL=1` 逐条 |
| S6-4b ✅ | 簇级 rewind（保守子集） | 默认开启 | `NSOAR_REGION_CLUSTER=0|report`；默认 on |
| S6-5a ✅ | compact 安全点提示 | 默认开启 | `NSOAR_REGION_COMPACT=0|report`；默认 on |
| S6-5b ✅ | 运行时压实（释放 spare 空闲块；活块不搬移） | 仅在提示点 | 随 S6-5a 开关 |

实测（S6-4a 之后）：trees/matmul/strings/hashmap 与 memory/77 的 `splits=0`
（每个作用域 arena 分配变量大多只有 1 个），抽样 memory/esc 用例中仅
`memory/74` 出现 `splits=1`。因此 S6-4b 只对保守子集发射（单块、全部
arena 值都是未逃逸的 `[]标量`/`[]string` 继承返回），其余整函数回退。
S6-5b 在当前 malloc-per-block 模型下的等价实现是释放 spare 空闲块缓存；
活块搬移不改变句柄且无碎片收益，需连续 chunk 保留区才有意义，单列后续。

每阶段验收：conformance（普通 + ASan）、`nsoar std`、`go test ./...`；S6-3/4
另要求开关 0/1 输出逐行一致，并记录 trees/matmul/mandel 时间与峰值。
最终验收（2026-11-21）：默认与全开关两种模式 **1351/1351**（普通 + ASan），
`nsoar std`、`go test ./...` 全绿；基准 trees 625ms / matmul(64) 215us /
mandel 1640ms，默认与全开关同区间。

## 10. 与现有机制的关系

- `promoteArenaArg` / `promoteArenaArgForMut` / `emitArenaClone`：保留为拥有型
  槽位的正确性兜底；S6-3 只删除被证明安全的 `CloneView`。
- `BorrowViewNoClone` / `borrowHostIsReadOnly`：保留为证明失败时的保守启发式；
  证明为主、启发式为辅（逐步退化）。
- `handleproof.go`：继续负责“句柄有效性”；S6-2 新增“区间包含”，互不替代。
- `directload.go`：区间静止三义务保持不变；聚类 release 会让其保守放弃。
- 语义层 `AllocRef` / `fnInherit` / `AllocKind`：S6 不新增依赖；后续清理单列。

## 11. S6-2b：唯一所有者证明（2026-11-25，report-only）

§5/§9.2 的区间包含证明解决「句柄跨 region 持久化」；但 `OwnInCalleeRegion`
值在作用域结束时能否**单独释放字段**，还需要「唯一所有者」判据——字段可能
与其它活对象共享（实测：无条件释放会让自举 semdiff 在任一 std 导入上
100% 段错误：`handleToPtr` 解析到已归还的 arena 句柄）。

### 11.1 判据

`Proven`（该绑定是值的唯一所有者）当且仅当变量初值是**本次新建**的
拥有型对象：

- 本函数内的字面量构造：`ArrNew` / `StructNew` / `MapNew`；
- 已知「分配 / 深克隆」运行时调用：`nsoar_clone_desc(_h)`、
  `nsoar_array_clone_new`、`nsoar_array_new(_h)`、`nsoar_array_arena_h`、
  `nsoar_map_new`、`nsoar_map_clone_h`、`nsoar_struct_new`、
  `nsoar_struct_arena(_nz)`、`nsoar_option_alloc`、`nsoar_option_clone`、
  `nsoar_closure_new`；
- 已知被调方**返回新建对象**的调用（§9.6 摘要 `Return == RegionSrcFresh`）。

以下一律 `Unknown`（**不释放**，保持泄漏方向）：同名遮蔽、绑定形参/外层变量、
未知被调方、不可追溯的分配点、绑定环。

依据：所有权规则要求把拥有型值存入另一拥有型宿主时必须**移动**（只读/可变
形参也不例外——实测把形参存进返回结构体会报「所有权已转移」），因此新建
返回值的内部容器由该返回值独占。

### 11.2 开关与默认

| 开关 | 作用 |
|---|---|
| `NSOAR_OWNER_PROOF=report\|strict` | 只报告；默认不计算（避免整模块摘要固定点开销） |
| `NSOAR_OWNER_PROOF_DETAIL=1` | 逐条输出判定与理由 |
| `NSOAR_INJECT_INCALLEE` 不设 | **默认 needs**：有独立堆资源就释放字段（2026-11-27 起，见 S8 设计 ⑬） |
| `NSOAR_INJECT_INCALLEE=proven` | 回滚：证明驱动的字段释放（S6-2b） |
| `NSOAR_INJECT_INCALLEE=off\|legacy` | 回滚：不释放区域继承值字段 |
| `NSOAR_INJECT_INCALLEE=all` | 调试用：仅容器本体需要时释放 |

默认路径：区域继承值有字符串/Map/容器字段即释放字段；`AnalyzeOwnerProof`
只在 `proven`/`report`/`strict` 时计算，默认构建不做整模块摘要固定点。

### 11.3 实测与限制

2026-11-25：semdiff 模块 `proven=732 / refuted=0 / unknown=3874`；小用例
（/tmp 级构造）在 `proven` 模式下 ASan 干净；但**自举 semdiff 在 `proven`
模式下仍崩溃**（std 导入 / `array/51_fill_rebind`）。说明「新建 ⇒ 独占」的
前提在当前自举源码上不成立（存在尚未暴露的共享），因此**不得默认开启**。

证明已细化（见 `设计-S7内存安全证明.md` §5）：静态 region 新分配与常量/全局
借用区分、所有权经调用往返（返回形参）、深克隆/分配构造函数直接视为新建、
借用视图不参与判定。conformance 的 `strict` 泄漏清单从 **34** 降到 **5**
（剩余：多返回值分量、try_scope 块值、一处借用视图标记）。

下一步：用 `proven` 模式 + `NSOAR_OWNER_PROOF_DETAIL` 二分定位具体的不安全
释放点，修掉共享后再评估提升默认；`strict` 届时改为对「要求释放但未证明」
直接编译错误（内存语义缺陷必须编译期报错）。

验收：`ownerproof_test.go`（9 例）+ 四项门禁（默认路径零行为变化）。

### 11.4 默认切换：字符串无条件、容器要求证明（2026-11-27）

11.3 的段错误根因在后续修复中已消除，因此重新做了 A/B：

1. **当前 arena 的数组/Map 释放改为 no-op**（`arrayFreeStorage` /
   `mapFreeStorage` 先比 tag、再判静态）：区域继承值的字段即使被只读视图
   别名，提前释放也只是把「随帧回滚」变成「稍后回滚」，句柄不会失效。
2. **跨包/多返回区域摘要补齐**（S8 设计 ⑦/⑩）：`json.Parse`、
   `regexp.Compile` 这类多返回函数不再被误判为「返回新对象」，字段释放
   的目标集合可静态判定。
3. **字符串 ARC 令牌建模**（S8 设计 ⑪/⑮）：字符串字段的独占性由 ARC
   计数保证，释放不会误杀别名。

默认 `NSOAR_INJECT_INCALLEE=needs` 现在按字段种类区分（见 S8 设计 ⑰）：

- 字符串字段（ARC）→ 直接释放；
- 数组/Map/用户析构字段 → 仍要求 S6-2b **唯一所有者证明**；证不出时
  注入器跳过释放，S7 strict 报错（**编译拒绝**，不静默泄漏）。

A/B 结果：conformance **1429/1429**（普通 + ASan）、`nsoar std` 18 包、
泄漏套件 **47/47@8MB**。`proven` 保留为整条回滚模式；`all` 仅调试。
S7 的 strict 复核只在**容器字段**证不出时出现编译拒绝——这是有意保留的
证明义务，不是漏释放。
