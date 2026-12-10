# MAL 落地状态与迁移计划（审计 2026-11-20）

> 本文是对 `架构设计-内存抽象层MAL.md`（2026-11-17 定案）的**逐条落地审计**。
> 结论先行（2026-11-23）：**MAL 的语义层已全部落地**——句柄编码、region
> mark/release/transfer（含 §9.5 尾段证明）、编译期析构段/ARC、静态边界、
> 区间包含证明、P5 返回来源摘要、P2b 值/句柄表示收敛、P6 push 句柄稳定。
> 剩余项仅为**不影响语义正确性的性能扩展**（更激进聚类、对象级 transfer
> 优化、活块物理搬移），见文末小结。

## 1. 审计方法与证据口径

- 每条决策都在代码里找**可观测证据**（指令类型、运行时原语、编译器 pass）；
- 「已实现」= 有对应机制且被测试覆盖；「部分」= 有等价能力但形态不同；
  「未实现」= 代码中不存在该机制；
- 文档与实现冲突时，**不改 `docs/语言文档`**，记入 §4「规范冲突待定」。

## 2. 逐条状态

| MAL 条目 | 状态 | 证据 / 说明 |
|---|---|---|
| §3.1 `region.create()` | **已实现（隐式）** | 每个词法作用域在 `ScopeBegin{RegionID>0}` 时由 `nsoar_region_mark` 建立 region 分量；语言不暴露显式 region 句柄 |
| §3.2 `region.alloc(size,align)` | **已实现（隐式）** | `arr.new`/`struct.new`/`nsoar_arena_alloc(_handle)` 在当前 region 分配；无通用 region 值（语言不暴露） |
| §3.3 `region.deref(h)` | **已实现（隐式）** | `nsoar_handle_to_ptr` / `nsoar_array_data_h` / `_from_cell` 是唯一解引用入口；用户代码不可见 |
| §3.4 `region.mark/release` | **已实现（S3）** | `nsoar_region_mark(regionID)→marker`（mark 前水位）/ `nsoar_region_release(marker)`（回退到该点，幂等）；marker 存具名变量 → 状态机帧槽，跨挂起点有效 |
| §3.5 `region.transfer` | **已实现（S4 + P5 + §9.5 证明）** | `nsoar_region_transfer(marker)`：继承函数返回、`try_scope` 产出容器时移交尾段（不回收、不涨水位）；返回是否需要移交由 P5 摘要派生；尾段/无洞由 `VerifyTailTransfers` 静态证明。跨 region 只读与区间包含证明由 S6 落地 |
| §3.6 `region.compact` | **已实现（当前物理模型）** | 编译器安全点提示 + `nsoar_region_compact`：释放该 region 的 spare 空闲块缓存。当前 malloc-per-block 模型下活块搬移不改变句柄（slot 是块内偏移）且无碎片收益，故不做活块搬移 |
| §3.7.1 后端配置常量 | **已实现** | `--region-direct` / `REGION_DIRECT`、句柄有效性证书 |
| §3.7.2 间接块表 | **已实现** | 运行时 chunk 表管理块；句柄 slot 是 region 内偏移，压实/块表更新不改句柄，编译器无需感知 |
| §3.7.3 direct_load | **已实现（形态：`ArrDerefInst` + 不透明数据指针）** | 只读数组/Map 形参入口解析一次 → 循环内直接指针算术；无独立字面指令，语义等价 |
| §3.7.4 区间静止三义务 | **已实现（数组）** | `hoistDirectLoads` 检查无 push/reserve/重绑定 + 无挂起 + 不逃逸 |
| §3.8 跨 region 只读 | **已实现（S6-2/S6-3，默认开启）** | 函数内区间包含证明 + 借用视图零拷贝（`ElideProvenViewClones` 默认执行；`NSOAR_REGION_ZEROCOPY=0` 回退）；跨 region 只写不创建可写句柄，拥有型槽位按包含证明直接存或 strict 编译错误 |
| §3.9 边界静态可证 | **已实现（S5，默认强制）** | 常量下标/切片边界 + 循环归纳变量/守卫/`assume(cond)`/填充长度/长度身份键 + **长度别名（`val n := xs.len()`，2026-12 新增）** + **偏移上界（`for i + C < len` 体内 `xs[i+k]`，`k <= C`，2026-12 新增）**；证不出 = 编译错误（`build.go` 门禁）；**上界不蕴含下界**——归纳变量非负单独证（`indexNonNegative`，负起点拒绝）；标准库作为 TCB 保留运行期检查 |
| §4.1 句柄操作禁令 | **已实现** | 无句柄算术；`handle_to_ptr` 只在运行时 |
| §4.2/6.3.3 句柄 64 位 | **已实现** | `(tag:32, slot:32)` |
| §5.1 三项证明 | **已实现（S6 + P5 + strict）** | 句柄有效性证书、尾段 transfer（§9.5 证明）、函数内/跨函数返回来源与参数存储摘要；持久化 Store 必须通过区间包含（strict 默认，失败编译错误）。失败路径均为编译错误，无运行时检查 |
| §5.2 region 聚类 | **已实现（保守分组 + 规范允许回退）** | S6-4a 分析 + S6-4b 簇级 mark/rewind：按 last-use 划分连续 LIFO 簇，引用/逃逸/多块/未知类型一律合并回父簇；分析失败按规范回退「作用域一个 region」。更激进的多簇分组是实现调优，不影响语义完整性 |
| §5.3/§9.7 析构段 | **已完成（S2 + P2b + slot 断言，2026-11-23）** | 编译期按 release 点生成析构段（DropInst），运行时解释器与登记表已删除，`assertNoDescDispatch()` 为硬不变量；本体归 region 不 free。析构段以 `ValDeclInst.DeclOrder` 为注册序，injector 按**逆序**展开；`VerifyScopeDropPlan`/`VerifyInjectedDrops` 断言 slot 已声明、无重复、严格逆序（双放拒绝），构建默认强制。闭包边界只登记闭包体内 slot。设计见 `设计-析构段slot断言与逆序.md` |
| §6.1 单一判据 | **已实现（S1 + P2b-1/P2b-2a/P2b-2b/P2b-2c）** | 判据唯一实现是 `core.IsRegionOwner`，同时驱动所有权与布局。所有者结构体/枚举默认 64 位句柄（`NSOAR_STRUCT_HANDLES=0` 回退）；纯值结构体字段/数组元素/Map 值/非逃逸局部变量槽默认内联（`NSOAR_VALUE_INLINE=0` 回退），含 string/fn ARC 字段的 retain/release；参数/返回保持借用本体指针 + 返回深克隆，值语义不变 |
| §6.1.1 特殊类型内联字 | **已实现** | string/Chan/Shared 内联字，RC 协议管理 |
| §6.2 string 定位 | **已实现** | ARC 内容块不在 region |
| §6.3.1 容器元素=句柄 | **已实现（P2b-1/P2b-2a/P2b-2b/P2b-2c）** | 数组元素存句柄/值；区域所有者结构体元素为 64 位句柄，扩容不改句柄；纯值结构体作为结构体字段/数组元素/Map 值/非逃逸局部变量槽均按本体字节内联，`push/pop/remove/slice/values/clone` 走同一内联宽度与 ARC 感知复制 |
| §6.3.2 跨 region 引用规则 | **已实现（S6 + P5）** | 跨 region 只读视图 + 区间包含证明；不可证持久化 strict 编译错误；返回来源摘要区分 Fresh/Param/Static/Unknown，参数存储约束跨函数传播；未知值保守（不误证） |
| §6.4 布局编译期算 | **已实现** | 字段偏移/槽宽/elemSize 全在编译期 |
| §6.4 desc 彻底删除 | **已完成（D1–D4）** | 语义层只产出 `core.DropType` DAG；NIR 描述实参统一 `ConstDesc`；lower 直接消费结构树（递归类型以指针共享表达）；desc 字符串生成、`parseDescRoot`/`descCursor` 的 NIR 解析入口、`NodeMarker/BorrowVariableState/GlobalInfo` 的 `DropDesc/DropTable` 字段全部删除。普通/ASan conformance 1366/1366、`nsoar std`、`go test ./...` 全绿 |
| §7.1 原语→物理映射 | **已实现（当前模型）** | mark/release/transfer/compact/alloc/deref 均有运行时映射：mark 栈 + slot 水位、transfer 只裁 mark 栈、compact 释放 spare；append-only 保证 O(1) |
| §7.3 运行时五不变量 | **已实现（当前物理模型）** | 1 句柄 release 前可 deref（含扩容不改句柄）；2 显式 `.move()`/移交后源句柄由编译器判定失效；3 direct_load 区间不做活块搬移（当前模型本就不搬活块）；4 release 是 mark 栈/水位 O(1)；5 析构段按注册逆序且只执行一次（编译期 slot 断言） |
| §8 `desc` 删除 | **已完成（D1–D4）** | 编译期唯一表示是结构化 DAG；lower 内部仅为递归片段生成函数名所需的 `@N` 片段串（不进入 NIR、不解析用户描述）|
| §8 `AllocKind` 删除 | **已完成** | 枚举/字段/`MarkAlloc` API 全部删除；分配位置统一读 `Ownership`（栈/本函数 region/被调方 region/堆/共享/借用），字面量候选由 `LocalAlloc` 保留 |
| §8 `AllocRef` 删除 | **已完成** | 合并为 `Ownership == OwnInCalleeRegion`：值本体在被调方 arena 帧（区域继承返回/`!>`/`try_scope`/用户 `.clone()` 结果）。翻译器/注入器/liveness 全部改读 Ownership；`sourceIsAllocRef` 更名 `sourceIsCalleeRegion` |
| §8 `Arena bool` 删除 | **已完成** | `ArrNew`/`ArrPush`/`ArrReserve`/`StructNew`/`ScopeBegin` 改为 `RegionID`（>0=arena，0=静态/堆）；所有 pass/lower/codegen 随之切换 |
| §8 `IsMoveTypeRec` 合并 | **已完成** | 兼容别名已删除，调用点直接 `IsRegionOwner`；翻译层 `isMoveStructNIR` 只查语义预计算表 + 形状例外 |
| §8 `fnInherit` → transfer | **已完成（P5，2026-11-22）** | 语义层逐函数 `ReturnSummary`（Static/Fresh/Param(i)/Unknown）固定点分析；`IsFuncInherited` 由摘要派生（Fresh/Unknown → transfer），删除 `fnInherit/genericInherit` 与 AST 扫描；`InheritedFuncs`/注入 inherits 参数删除，NIR 只读 `Function.Inherited`。调用结果深度与晋升判定同样查摘要。方案见 `设计-P5返回transfer摘要.md` |
| §8 `promoteArenaArg/emitArenaClone` 删除 | **已收敛（保留为值语义复制实现）** | 持久化 Store 由 strict + 包含证明取代；call-arg 复制仅用于 `EffectEscape`（被调方可能修改/存储，按值语义必须复制），只读参数已跳过；boundary 是 §9.4 透明拷贝回退；mut-arg 的 arena 数组经 P2a 自识别不再晋升。两者不再是「保守兜底」，而是值语义/§9.4 的实现，故保留 |
| §8 `borrowHostIsReadOnly` 删除 | **已完成（语义）** | 更名 `valueHostNeverMutated`，仅用于**内联值类型**副本省略（宿主只读 + 视图不写/不逃逸）；对象视图改用借用登记 + 破坏性改写扫描，不再依赖该启发式 |
| §8 `tryInsertLastUseHarvest` 删除 | **已完成（合并）** | inject 阶段的独立 pass 已删除；帧级收割合并进 `nir/opt`（`InsertFrameRewinds`），语义归属经 `ValDeclInst.RegionBody/RegionBodySticky` 元数据传递。探针程序 NIR/LLVM 与旧 pass 逐字节一致；默认常开，不随簇开关关闭 |
| §9.1 借用视图=句柄 | **已实现（V1–V5b + 线性核心 L2）** | 对象视图统一走 BorrowView；宿主破坏性改写/视图逃逸/整体 move 不再报错，编译器自动物化副本；for-in 宿主改写走迭代集合快照；`ValueNoClone` 仅用于内联值类型只读副本省略。用户不需要 `.clone()`。设计见 `类型系统/设计-线性核心与隐式借用.md` |
| §9.2 持久化 + 区间包含证明 | **已落地（S6 + P2a/P3/P4）** | `NSOAR_PERSIST` 默认 strict：拥有型 Store 必须通过区间包含证明，否则编译错误；`report` 列清单、`0` 回退。conformance 1366/1366（普通+ASan）与 `nsoar std` 均在 strict 下通过；视图赋值按 §9.1 迁移为显式 `.clone()` |
| §9.3 失效=编译错误 | **已实现（作用域 + move/transfer 检查）** | move 后使用、显式 `.move()` 后源复用、借用视图逃逸/宿主破坏性改写均为编译错误；region 释放后的对象不可达（词法作用域 + 尾段移交证明）；无运行时失效检查 |
| §9.4 通道发送推导移交/拷贝 | **已实现（规范允许的保守推导）** | 裸 `send`/`select send` 的移动类型实参：编译器未证明「尾段 + 无别名 + 非 direct_load」→ 按规范回退透明深拷贝、源仍可用；显式 `.move()` 走零拷贝移交（源失效）。编译器从不做不安全的自动移交；自动尾段 O(1) 移交属后续性能优化（需跨任务 region 固定协议） |
| §9.5 无洞/尾段移交 | **已完成（S4 + 静态证明，2026-11-23）** | 运行时 transfer/release 只做尾段裁剪；新增 `niropt.VerifyTailTransfers` 对 NIR3 做 mark 栈数据流证明：marker 必须来自作用域 mark、仍在栈上、LIFO 裁剪、返回时栈空；证明失败 = 编译错误（`NSOAR_TAIL_VERIFY=0` 仅调试回滚）。对象级非尾段移交不存在（编译器只发射段级 transfer；跨宿主非尾段按 §9.2 包含证明/严格报错）。设计见 `设计-9.5无洞与尾段移交.md` |
| §9.6 依赖树/时间戳 | **已实现（S6 + P5 + strict）** | 函数内 `(Born,Dies)` 区间表 + 包含证明；跨函数 `ReturnSummary`（P5）与参数存储约束摘要（固定点）；调用点生成 `call.store` 边并回溯实参 origin；持久化 strict 失败 = 编译错误。时间戳/依赖边纯编译期，运行时零状态 |
| §9.7 析构段 | **已实现（S2 + slot 断言/逆序）** | 同 §5.3：编译期生成 drop/clone；slot 注册序逆序执行并有编译期结构断言 |
| §9.8 快速寻址 | **已实现（同 §3.7）** | `REGION_DIRECT` 编译期常量 + 间接块表 + `ArrDerefInst` 不透明指针；无运行时协商/分支 |
| §9.9 全局=静态 region | **已实现** | 全局容器在静态 region |
| §9.10 压实策略 | **已实现（当前物理模型）** | 显式提示才触发；安全点外的提示由编译器不插入；direct_load 区间跳过；静态 region 不压实；运行时释放 spare 空闲块，活块/块表/mark 槽不动 |

> 小结（2026-11-23）：**MAL 的语义层已全部落地**——判据单一化、析构段去
> desc（运行时零解释，slot 逆序 + 编译期结构断言）、region mark/release/
> transfer（§9.5 尾段/无洞静态证明）、边界静态可证（门禁默认强制）、
> region 元数据 + 段级/跨函数区间包含证明、借用视图零拷贝（默认开启）、
> 区域聚类（分析 + 保守 rewind）、compact 提示与 spare 压实、P5 返回来源
> 摘要、P2b 表示收敛。**真正剩余的只是性能扩展项**：
> ① §5.2 更激进的 region 聚类（当前保守子集）；
> ② §9.4 对象级尾段 transfer 优化（当前透明深拷贝回退，语义已正确）；
> ③ §9.10 活块物理搬移（当前 malloc-per-block 模型下无收益，需更换物理
> 布局后单列）。
> 显式 `region.create/alloc/deref` 不由用户暴露，当前隐式作用域 arena 是
> 其唯一实现载体（§3.1–§3.3 已按「隐式」标记）。

## 3. 迁移阶段（按 MAL §11 的顺序，每阶段独立验收）

| 阶段 | 内容 | 验收门槛 | 风险 |
|---|---|---|---|
| S1 | 判据单一化：翻译层改为消费语义层预计算的「区域所有者」表；`allScalarFields` 更名并注明是不同谓词 | `go test` + conformance + 生成 IR 不劣化 | 中（泛型实例化边界） |
| S2 | 析构段：编译期为每个需析构的类型生成 `drop/clone` 函数；数组/结构体/Map 的释放改为直接调用，逐类替换 `desc` | 同上 + ASan + 与旧路径 A/B 一致 | 高（涉及所有权） |
| S3 | region 原语进 IR：`region.mark/release` 替换 ScopeBegin/End 的水位语义（先 1:1 映射，不改行为） | 同上 | 中 |
| S4 | transfer：返回值按尾段移交（**已落地**：继承函数 fn mark + transfer、try_scope 产出移交、删除 mustNotPush）；`fnInherit/AllocRef/promoteArenaArg` 仍保留（逃逸到外层容器需要 region 逃逸推断，归 S6） | 同上 + 返回/错误路径专项用例 | 高 |
| S5 | 静态边界：证不出 → 编译错误（规范已定，见 §4）——**阶段 1 已落地**：常量下标/常量切片边界可证越界 = 编译错误；动态下标的证明链（循环归纳变量 / 守卫 / 切片长度）为后续阶段 | 规范修订 + 用例迁移 | 高（语义变化） |
| S6 | 跨 region 只读 + 区间包含证明 + region 聚类 + compact。**S6-0/1/2/3/4a/4b/5a/5b 全部落地**：region 元数据、区间包含证明（report-only）、借用视图零拷贝（opt-in）、聚类分析+保守 rewind、compact 安全点提示 + spare 空闲块压实 | 同上 | 很高 |

> **进展（2026-11-20）**：S2-A/B/B2/C/C2 与 S2-D（枚举部分）已落地——
> `lowerer.inlineDescRelease` 展开「纯惰性 / 字符串 / 栈结构体」；
> `descfunc.go` 按**节点序列化**去重生成 `arrdrop`（数组，含嵌套数组）、
> `structdrop`（结构体本体，自带判空，含嵌套结构体/数组字段）、
> `mapdrop`（Map 遍历回调，配合运行时 `nsoar_map_walk_h`）、
> `enumdrop`（带载荷枚举，按 tag 分派）。
> **S2-D2 用户析构 `D` 亦已落地**：语义层 `DroppersByID()` → `Module.DropperFuncs`
> → 解析器查表 → `userdrop_<hash>` 判空包装，结构体字段/数组元素/Map 值/顶层变量
> 四条路径均直调，不再回退 `nsoar_release_desc`。
> **递归类型 `@N` 成环已落地**：断言为 `'R'` 节点，`fragdrop_<hash>` 先占名后
> 生成、自递归/互递归直调；不可展开时生成 desc 兜底函数保证符号闭合。
> **S2-E1/E2 亦已落地**：Map/闭包作为字段（`nsoar_map_walk_h` + 生成回调）、
> 克隆全量编译期化（`structclone/enumclone/arrclone/mapclone/userclone/fragclone`，
> `nsoar_clone_desc` 调用点计数归零）；顺带修正用户 drop/clone 的登记名
> （主包 `Struct.method`、跨包 `pkg.Struct.method`）。
> **S2-E3 已落地（运行时去 desc）**：shared/chan/Map/切片/任务结果的
> desc 参数全部换成编译期生成的 `slotdrop/slotclone` 函数指针；codegen 的
> 取消清理改用 `DropFn`；运行时 `ndrop`/`nClone`/描述串解析器与用户
> drop/clone 登记表已删除。降级完成后 `assertNoDescDispatch()` 强制断言
> 模块内零 `nsoar_{drop,release,clone}_desc*` 调用（运行期零类型分派）。
> 全量 1343/1343（普通 + ASan）在该不变量下通过。
> 剩余：无（S2 完成）。
>
> **S1（判据单一化）已完成（2026-11-21）**：
> - 判据唯一实现仍是 `core.IsRegionOwner`；新增 `Analyzer.RegionOwnerNIRTable()`
>   在分析完成后对所有类型求值一次（键含短名、`pkg.短名`、带载荷枚举的
>   `<名>_tagged`）。
> - 翻译层经 `nirgen.WithRegionOwnerTable` 注入该表，`isMoveStructNIR` 只做
>   查表（另保留两条**形状**规则：泛型实例化名含 `<`、容器前缀），原先递归
>   推导字段的 `isMoveStructNIRIn` 已删除。表外名字按值类型处理（安全方向：
>   多一次深拷贝，不共享本体）。
> - `allScalarFields` 更名 `isScalarOnlyStruct`，注释明确它是与区域所有者
>   **不同的谓词**（全标量 vs 是否转移所有权）。
> - 验收：7 个代表性用例（值类型/移动结构体/泛型/跨包/通道/枚举）
>   新旧翻译器生成的 LLVM **逐字节一致**；全量 1343/1343（普通 + ASan）、
>   `nsoar std`、`go test ./...` 全绿。单测：`core/types_test.go`、
>   `semantic/region_owner_test.go`。
>
> **S3 已完成（2026-11-21，阶段 1 + 阶段 2）**：作用域水位语义改为 region 原语，
> marker 显式化。
> - 运行时 ABI：`nsoar_arena_push/pop` → **`nsoar_region_mark(regionID) → marker`**
>   与 **`nsoar_region_release(marker)`**。
>   - `marker` = mark **之前**的 mark-stack 水位；`release(marker)` 回退到该点
>     （`top > marker` 的 mark 全部弹出）；重复/过期 marker 是**幂等空操作**。
>   - `arenaRewind`（同层提前收割）改为显式 `regionRelease(depth-1)`。
> - **marker 具名化**：每个 arena 作用域在入栈时分配 `__nsoar_rmark_<n>` 具名
>   局部变量（ValDecl），`region.mark` 的结果由 codegen 存进该变量；
>   退出点用 `ValRef` 装载 marker 调 `region.release`。具名变量在状态机里
>   **映射到帧槽**，作用域跨挂起点依然有效（普通 alloca 会在 resume 新栈帧丢失）。
> - 退出点标记：`ScopeEndInst.MarkSlots` 与 `Pops` 同步回填（内→外；正常路径
>   退出走 `newScopeEnd` 助手，提前退出由 `closeScopePush` 追加）。injector
>   用**最外层** marker 一次回退；`Pops != len(MarkSlots)` 是编译期错误。
> - 验收：全量 1343/1343（普通 + ASan）、`nsoar std`、`go test ./...` 全绿；
>   状态机 IR 中 marker 为 `getelementptr %__frame` 帧槽（跨挂起点用例
>   `worker__resume` 已验证）；`int_loop` / `trees` 基准与改造前同噪声区间。
> - 下一步 **S4 transfer** 的前置条件（稳定 marker）已满足。
>
> **S4 已落地（2026-11-21）**：返回/作用域产出改为**尾段移交**。
> - 运行时不变量：`nsoar_region_transfer(marker)` —— 只把 mark 栈裁剪到
>   marker，**不回收块、不回退 slot 水位**；尾段交给外层区域所有者，
>   由外层作用域 release 统一回收（同上下文 O(1)，幂等）。
> - **继承函数现在也有自己的 fn mark**（强制 push），返回路径：
>     · `ScopeEndInst.NoRelease`：只执行 drops，不发射 `region.release`；
>     · 随后 `region.transfer(fn_marker)` 移交整段尾区，marks 一次裁剪。
>   - marker 存具名变量 → 状态机帧槽；探针 `build__resume`（挂起后返回数组）
>     已验证：mark 写帧槽、两个返回路径都 transfer。
> - **`mustNotPush` 全部删除**：返回与 `try_scope` 产出容器都不再靠「禁止
>   push」把整帧并入外层；改为 push + 退出时 transfer。深层作用域因此能按轮
>   回收临时对象（此前继承函数的浅层循环体不 push，临时对象要等调用方回收）。
> - 闭包边界（`fnMarkStack` 顶为 ""）没有自己的 fn mark，返回仍按
>   `retArenaDepth` 判定回卷范围——闭包体在调用方上下文中翻译，不能 transfer
>   外层标记。
> - 用例：新增 `esc/121_try_scope_yield_array`（try_scope 产出容器后离开作用域
>   仍可读）；全量 **1344/1344**（普通 + ASan）+ `nsoar std` + `go test` 全绿；
>   `trees` 基准与改造前同噪声区间（672–688ms）。
> - **保留项与理由**：`fnInherit`（决定返回字面量是否进 arena、哪些调用结果
>   需要逃逸晋升）、`AllocRef`/`promoteArenaArg`/`emitArenaClone`（值逃逸到
>   **外层**容器的生命周期问题——单个值的 transfer 需要对产生点做 region
>   逃逸推断，归 S6；当前保守深拷贝，正确但有额外成本）。
>
> **S5 阶段 1 已落地（2026-11-21）**：越界语义改为编译错误（MAL §3.9）。
> - 翻译层新增 S5 检查（`translator_slice.go`：`constIntValue` /
>   `staticArrayLen` / `checkArrayConstIndex` / `checkSliceConstBounds`）：
>     · 常量下标（含一元负号）越界 → 编译错误。长度来源：数组字面量、
>       **不可变 `val` 的字面量数组**（`Translator.arrayLens`，作用域内恒定）、
>       定长数组 `[N]T`；
>     · 负数常量下标 → 任何数组都编译错误；
>     · 常量切片边界（负 / `hi<lo` / 越过长度）→ 编译错误；
>     · `remove(常量)` 同样检查。
> - 规范修订：`08_array.md` §3/§5/§6/§11 与 §12 状态表改为「可证越界 =
>   编译错误；动态下标在 S5 完整化前为过渡期运行时检查」。
> - 用例迁移：`array/08/25/30/31/45` 与 `fixed_array/20` 改为 `.expect_error`
>   （目录名改为 `*_reject`）；`memory/24_panic_position` 在阶段 2 完成后
>   改为验证**编译期诊断**的文件:行定位（见下）。
> - 全量 **1344/1344**（普通 + ASan）、`nsoar std`、`go test ./...` 全绿。
> - **后续（S5 阶段 2）**：把 BCE 的证明能力接入为编译期门禁——循环归纳变量
>   （`for i < xs.len()`）、`if i < xs.len()` 守卫、切片长度（`hi-lo`）、
>   不可变/填充长度事实；std 与 bench 中动态下标的证明覆盖是阶段 2 的验收门槛。
>
> **S5 阶段 2 已落地（2026-11-21）**：静态边界门禁**默认强制**。
> - 新增证明能力（`nir/opt/bce.go` / `bceguards.go` / `bcelens.go`）：
>     · **数组表达式键**：`self.parts` 等字段容器的循环条件与访问归并为同一
>       身份；只读形参 direct ABI 的 `xs__dp`/`xs__ln` 归一成 `xs`；
>     · **显式守卫**（含支配关系）：`if i >= 0 { if i < xs.len() { xs[i] } }`
>       与 `if xs.len() > C`（常量下标）；
>     · **长度传播/切片长度**：字面量、`val` 复制、常量边界切片的 `hi-lo`；
>     · **直行 push 计数**（入口块顺序模拟，含 push 结果写回）；
>     · **闭包槽读**标记为可证；循环体内 pop/remove 会撤销循环事实；
>     · **长度身份键**（守卫/契约用）：全局变量按符号（`g:<符号>`）、
>       克隆与源同键、Map 值（`map:m["k"]`）、变量下标元素（`items[v:k]`）；
>       契约与访问之间若发生写回/`pop`/`remove`/同键 `map.set`/全局写回，
>       事实按失效点撤销（只允许同块、失效点之前使用）。
> - **编译期契约 `assume(cond)`**（规范 §3.1）：语义层标记、翻译器只发
>   `AssumeInst`，不生成任何运行期检查；条件为假是程序错误。泛型单态化
>   的假设标记并入主 marker 表，特化体同样生效。
> - **门禁默认强制**：`NSOAR_BOUNDS_STRICT=0` 可回滚为只检查不阻断；
>   `NSOAR_BOUNDS_REPORT=1` 逐条列出未证明访问。
> - **std 信任边界**：标准库是随编译器分发的 TCB（`Loader.IsStdlibSource`），
>   其内部访问不进入编译期门禁，保留运行期边界检查；运行时源由
>   `--allow-intrinsic` 豁免。用户代码与项目内部包一律强制。
> - 基准改造：`trees`、`primes`、`pdiag`、`matmul`、`brainfuck`、`linkedlist`、
>   `strings`、`probe/frevert` 改为守卫/可证写法；结果与改造前一致
>   （matmul 64 = 64651024640、primes 1000 = 168），性能同区间。
> - 验收：conformance **1346/1346**（普通 + ASan，门禁默认开启）、
>   `nsoar std`、`go test ./...` 全绿；`memory/24_panic_position` 与
>   `opt/02_bce_oob_still_panics` 迁移为**编译错误**用例。

> **S6-0 已完成（2026-11-21）**：设计冻结于
> `设计-S6跨region与聚类.md`。要点：编译期 RegionID 每函数 DFS 前序 +
> `(Born,Dies)` 括号区间；运行时零 region 状态（不扩 mark 槽）；对象 origin
> 归约为 `>0` 作用域 / `0` 静态 / `-1` 未知；只有 `Proven` 支持零拷贝只读，
> `Unknown/Refuted` 的拥有型槽位继续深拷贝，显式零拷贝路径在 strict 下报错。
> 分期 S6-1..S6-5 与开关见文档 §9。
>
> **S6-1 已落地（2026-11-21）**：翻译器按函数重置 region 编号，push/pop 记录
> `(Born,Dies)` 括号区间（单一时钟），`nir.Function` 新增 `RegionPlan` 与
> `VarRegion`（>0 作用域 / 0 静态 / -1 未知）；`try_scope` 回填 RegionID；
> 运行时 ABI 零变化。校验/包含判定在 `nir/opt/regionmeta.go`；构建期对所有
> 非空区间表做 O(n) 结构校验（非法表直接报内部错误），单测
> `regionmeta_test.go` 与翻译器级 `nir/gen/regionmeta_test.go`。
> 验收：conformance **1346/1346**（普通 + ASan）、`nsoar std`、`go test ./...` 全绿。
>
> **S6-2 已落地（2026-11-21，report-only）**：`nir/opt/regionproof.go`
> 对 push/set/map.set/field/global/return 建依赖边，判定
> `Proven/Refuted/Unknown`；内联标量元素/字段的 origin 跟随宿主容器，
> 句柄元素保守 Unknown。默认安静；`NSOAR_REGION_PROOF=report` 输出统计
> （`NSOAR_REGION_PROOF_DETAIL=1` 逐条）。不改变生成代码。
> 实测基准（trees/matmul/strings）NIR1 中 arena 克隆已为 0，剩余克隆集中在
> 借用视图/逃逸用例；S6-3 的可消除面较小，且依赖仍未定夺的 §9.1
> （借用视图零拷贝），**暂缓**。
> 验收：conformance **1346/1346**（普通 + ASan）、`nsoar std`、`go test ./...` 全绿。
>
> **S6-3 已落地（2026-11-21，opt-in）**：`nir/opt/viewclone.go`
> 识别声明处借用视图克隆（`val x := host[i]` / `host.field`），并用
> 区间包含 + 「绑定到最后使用之间宿主未被改写/未逃逸 + 变量不逃逸 +
> desc 不含嵌套容器」判定是否可零拷贝。`NSOAR_REGION_ZEROCOPY=report`
> 统计，`=1` 执行重写（ValDecl 直接绑定视图、删除克隆链、从
> ScopeEnd.Vars/CancelDrops 移除该变量）。**默认开启**（`=0` 回滚）；全量
> conformance 1349/1349、ASan 1349/1349。
> 新增用例 `memory/94_view_zero_copy_ok`、`95_view_copy_on_host_mutation`、
> `96_view_escape_copy`；单测 `viewclone_test.go`（含改写 pass）。
> 验收：默认与 `=1` 两种模式下 conformance **1349/1349**（普通 + ASan）、
> `nsoar std`、`go test ./...` 全绿；基准 trees 640ms / matmul(64) 213us /
> mandel 1656ms，与 S5 后同区间。
>
> **S6-4a 已落地（2026-11-21，report-only）**：`nir/opt/regioncluster.go`
> 按作用域求 arena 分配变量的 live 区间与重叠连通分量，统计可拆簇；
> `NSOAR_REGION_CLUSTER=report`（`..._DETAIL=1` 逐条），不改生成代码。
> 单测 `regioncluster_test.go`。
> **实测结论**：基准 trees/matmul/strings/hashmap 与 memory/77 的
> `splits=0`（每作用域 arena 变量大多仅 1 个）；抽样 memory/esc 用例中
> 仅 `memory/74` 出现 `splits=1`。当前分配策略下簇级拆分的收益面极小，
> 因此 **S6-4b 只对保守子集发射**（见下），避免为近零收益引入风险。
> 基准复核：trees result=37748736 / 640ms、matmul(64)=64651024640 / 213us，
> 与 S5 后同区间。
>
> **S6-4b 已落地（2026-11-21，opt-in）**：`InsertClusterRewinds`
> 只处理「单块、无挂起/取消/defer、根作用域所有 arena 值都是
> `[]标量`/`[]string` 的继承返回、且全部未逃逸」的函数；在生命周期
> 分量之间插入 `nsoar_arena_rewind`（pop+push 一层 mark）。
> 任一条件不满足（游离 arena 临时、未绑定的 region 返回值、任何逃逸）
> 整函数回退，不插入。**默认开启**（`NSOAR_REGION_CLUSTER=0` 回滚）。
> 用例 `memory/97_region_cluster_rewind`；单测
> `regioncluster_emit_test.go`。
>
> **S6-5a 已落地（2026-11-21）**：新增 `CompactInst` 与
> `nsoar_region_compact`（MAL §3.6 纯提示；运行时按安全点提示回收空闲块，见 S6-5b）。
> `InsertCompactHints` 只在单块、无挂起、无 direct_load 区间、且根 region
> 值全部死亡之后插入安全点提示；**默认开启**（`NSOAR_REGION_COMPACT=0` 回滚；`=report` 只统计）。
> 用例 `memory/98_region_compact_hint`；单测 `compact_test.go`。
> **S6-5b 已落地（2026-11-21，当前物理模型）**：运行时
> `nsoar_region_compact` 释放当前 region 的 spare 空闲块缓存（活块/块表/
> mark 槽不动）。当前 malloc-per-block 模型下，句柄 slot 是「块表下标 +
> 块内偏移」，活块搬移不改变句柄、也不产生碎片收益；连续 chunk 保留区
> 与活块搬移需重写分配器，单列后续（当前无收益）。
>
> **S6 验收（2026-11-21）**：默认（三个优化全部开启）与 `=0` 回滚两种模式
> 下 conformance **1366/1366**（普通 + ASan）；`nsoar std` 16 包 +
> 运行时；`go test ./...` 全绿；基准 trees 625ms / matmul(64) 215us /
> mandel 1640ms，两种模式同区间。

## 4. 规范冲突与已定决策

> 2026-11-20 语言设计已定夺前两项；实现分别落在 S5 与 S4/§9.4。

1. **越界语义（已定：编译错误）**
   - `docs/语言文档/01_语法/08_array.md` §3（第 54 行）原写「运行时 panic」，
     与同文件 §12、MAL §3.9 冲突；
   - **决策**：按 MAL §3.9 / §12 —— 编译器证明不了下标在界内就**编译错误**；
     需要改写规范 §3 与相关用例（`array/08` 等），并在 S5 实现。
   - **2026-11-21 阶段 1 已实现**：常量下标/常量切片边界可证越界 = 编译错误，
     规范与用例已迁移；动态下标的静态证明（阶段 2）落地前仍走运行时检查。
2. **通道发送语义（已定：自动移交/拷贝）**
   - **决策**：按 MAL §9.4 —— 尾段且无别名时 O(1) 移交，否则透明深拷贝、
     源仍可用；并修订语言规范与用例。
   - **2026-11-21 已实现（保守回退）**：裸 `send`/`select send` 的移动类型
     实参由语义层标记 → 翻译器深拷贝再发送，源变量保持可用；显式 `.move()`
     仍走零拷贝移交。语义层不再要求通道发送写 `.move/.clone/.share`；
     `esc/20` 迁移为隐式拷贝用例，新增 `esc/122`、`esc/123`。`spawn` 不变。
3. **借用视图零拷贝（§9.1，已定：方案 A 全面句柄视图；2026-11-21）**
   - **决策**：按规范 §9.1 —— `arr[i]` / `m[k]` / `obj.field` 读取区域所有者
     对象返回**句柄**，绑定是借用（不拥有、不 drop）；同 region 可写穿透，
     跨 region 只读；禁止持久化（存容器/返回/逃逸），需要独立副本用 `.clone()`；
     全标量结构体等**内联值类型**仍按值复制。
   - 设计：`设计-借用视图句柄语义.md`（借用登记、宿主改写限制、迁移分期）。
   - 实现分期 V2–V5：声明处视图 → 写穿透权限 → 赋值/for-in → 删除旧启发式；
     每阶段同步修订 `05_内存管理`/`08_array`/`09_map` 与用例。
   - **2026-11-21 V2/V3 已实现**：区域所有者元素/字段的声明绑定改为借用句柄
     （免克隆、无 drop）；视图作为整体值逃逸报错；宿主破坏性改写
     （rebind/pop/remove/clear/同键 set/del/字段重赋值/未知调用）报错；
     `push`/读方法允许。V3 放开 `val mut` 视图 + 可变宿主的写穿透；
     集合变更方法仍禁止。新增 `memory/99`–`105`；全量 1360/1360。
     V4a/V4b 已实现；V5a 已实现（嵌套宿主按根变量登记、旧启发式更名并限定为值类型副本省略，且值类型副本被写/逃逸时强制复制）；V5b 与 §8 清理合并待后续。

4. **S5 全量强制的表达机制（已定：编译期契约 `assume(cond)`；2026-11-21）**
   - 决策：采用选项 b。`assume(cond)` 是**编译期契约**——条件只供静态证明，
     不生成运行期检查；条件不成立是程序错误（UB）。规范见
     `docs/语言文档/01_语法/08_array.md` §3.1 与 `05_内存管理` §8。
   - 实现：语义层 `checkAssumeCall` 标记调用 → 翻译器发射 `AssumeInst`；
     证明器把条件拆成区间事实（变量上下界 / `len(arr) >= C`），
     只在**同块、失效点之前**有效（写回根/索引变量、`pop`/`remove`、
     同键 `map.set`、全局写回都会撤销事实）。
   - 门禁：默认强制（`NSOAR_BOUNDS_STRICT=0` 回滚）。
   - 标准库属于 TCB：std 内部访问保留运行期检查、不进入门禁
     （`Loader.IsStdlibSource`）；用户代码与项目内部包一律强制。
   - 用例语料：167 处显式契约 + 守卫改写；conformance 1346/1346 通过。

## 5. 本轮已在实现中落实的 MAL 相关点

- 句柄稳定（§3.2/§9.5 的 append-only）：批量追加的 prepare/commit 只改长度，
  不换句柄；
- §3.7.4 三义务：批量追加准入保证循环内无 alloc、无 safe point、指针不逃逸；
- §6.4 布局在编译期：元素宽度由类型算出并作为 `elemSize` 传给运行时；
  密集布局的 desc 宽度 token 沿用既有 `'w'` 约定（desc 迁移时需一并带走）；
- §9.8：编译器仍只拿运行时返回的不透明指针，不接触块表/`chunks_base`。

## 6. 不在本轮范围

「全量落地」是 **S1–S6 的多阶段重构**；S6 已落地（含 opt-in 优化与
compact 提示）。剩余是 §8 旧机制删除（desc 编译期格式、AllocKind、
fnInherit/AllocRef、promoteArenaArg 等）与 §9.1 借用视图默认零拷贝
（需语言设计确认）。任何一步都要求：先文档（设计/规范）、后代码；
每步跑全量 conformance（普通 + ASan）、`go test`、基准不劣化。

## 7. 运行时内核的区域记账不变量（2026-11-23 修复）

- **不变量**：`src/runtime/nsr/` 编译单元里的函数**不得发射隐式
  `ScopeBegin/ScopeEnd` 区域记账**。
- 原因 1：`nsoar_region_mark` 是隐式 fn mark 的实现者；若它自己也有
  fn mark，入口就调用自己 → 进程启动即无限递归/栈溢出。
- 原因 2：`arrayArenaH` 等函数把新对象返回给调用方；若函数返回时回卷
  自己的 mark，会把刚返回的对象一起释放。
- 实现：`nirgen.WithRuntimeKernel(true)`（仅 `compileEmbeddedRuntime`
  设置）→ `Translator.noImplicitRegions`。运行时内显式
  `region.mark/release/transfer` 调用仍照常工作；用户程序不受影响。
- **缓存键**：内嵌运行时的目标文件缓存现在包含编译器可执行文件身份
  （大小 + mtime）。此前只按运行时源码散列，编译器代码生成回归会被旧
  缓存目标文件长期掩盖（本缺陷因此潜伏到手动清缓存才暴露）。
- 验收：清空 `%LOCALAPPDATA%\nsoar\obj` 后重建运行时，
  conformance 1373/1373（普通 + ASan）、`nsoar std`、`go test ./...` 全绿。

## 8. scope 自由任务收尾的 UAF 修复（2026-11-23）

- 症状：`esc/101_chan_pingpong_strict` 等用例在全量并行跑时偶发 10s 超时；
  复现后抓栈发现一个 worker 在 `nsoar_plat_wait` 里 100% CPU 自旋，
  WaitOnAddress 的地址内容是**指针而不是锁字**。
- 根因：detached 任务完成时 `scopeDetachedDone` 先把 `pending` 原子减到 0，
  **之后**才去加 scope 锁并广播；收尾方看到 0 立即 `free(scope)`。若最后
  一个完成者尚未加锁，就会锁到已释放内存（空闲链表指针），`lockSlow`
  永远等不到 2 → 自旋/挂死。
- 修复（`sched_task.nsr` / `sched_scope.nsr` / `sched_misc.nsr`）：
  - 最后一次减计数改为 CAS `1 → -1`（「最终收尾中」）；收尾方等待条件
    从 `pending > 0` 改为 `pending != 0`，看到 -1 继续等；
  - 完成者在**同一把 scope 锁内**发布 `pending = 0` 并广播，收尾方拿到
    锁后才可能释放 scope（锁内串行化 + 广播在解锁前，收尾方醒后必须
    重新拿锁）；
  - `scopePendingInc` 改 CAS：绝不把 -1 自增成 0（否则收尾方误判完成）。
  - 非最后完成者仍是单次原子 CAS，无锁、无额外计数（风暴热路径不退化）。
- 验证：pingpong 用例连续 1000 次运行 0 失败（修复前约 1/300 悬挂）；
  全量 conformance 连续 3 轮 1373/1373；ASan 1373/1373；std、go test 全绿。

## 静态 region 回收（2026-11-24）

- §9.9 全局/逃逸容器：**已从“只增不减”升级为按所有权回收**。
- Map/Array/Option 的静态存储由编译期生成的 drop 在唯一所有者结束时释放，
  分配器用 size-class 空闲链复用（24B 头，句柄不变）。
- Map 的 del/grow、数组 push/reserve、Option value 析构/克隆均已配套。
- 验证：超大规模建删/扩容在 512MB 内通过，ASan 全量绿。
- 仍未做：归还 OS；O(1) release 的块链遍历（见 `当前实现.md §0.7`）；
  非容器 struct 本体的静态回收。

## 最终收尾（2026-11-24）

- release 严格 O(1)：pending 链延迟块回收，release 仅常数次写；trim 在下一次
  冷分配/arena 回收摊还执行。
- 静态 region 可归还 OS：live 归零且累计释放达阈值时销毁 region，chunk 回
  块缓存/OS；实测 5M Map 构造/析构后 RSS 419MB → 71MB。
- 极端 spawn/scope churn：所有等待者唤醒统一走 taskWake parked/wake_pending
  协议；1M spawn/10k scope 批次连续 25 次通过（512MB），ASan 通过。
- 非容器结构体本体：clone/用户 clone 统一静态分配，`free_body` 仅回收静态
  本体；栈/arena 回滚不变。
