# 设计：region 句柄持久化与「纯 region」迁移（§9.2 / §8 剩余项）

> 状态：设计冻结（2026-11-22）
> 上游：MAL §3、§5.2、§9.2、§9.3、§9.5、§9.6；S6 区间包含证明；
> §8 清理（`AllocKind`/`AllocRef`/desc/帧级收割已完成）
> 目标：删除 `promoteArenaArg` / `emitArenaClone`、`fnInherit`、数组 push
> 句柄回写，使句柄跨宿主持久化由**编译期区间包含证明**保证，而不是深拷贝兜底。

## 1. 当前模型（混合态）

| 机制 | 现状 |
|---|---|
| 数组/Map | `i64` 句柄 `(region_tag, slot)`，扩容不改句柄（身份单元） |
| 结构体 | `i8*` 裸指针（`nsoar_struct_new/arena`） |
| 释放 | 每值析构（DropInst，编译期生成 slot/struct/array/map drop） |
| region | 词法作用域 mark/release；继承函数返回走 `region.transfer` |
| 跨宿主存储 | **编译器自动深拷贝**（`promoteArenaArg`/`emitArenaClone`） |
| 函数返回归属 | `fnInherit` 启发式 + `OwnInCalleeRegion` |

自动深拷贝是当前正确性的兜底：container/field 拥有元素所有权，元素析构会
`free`；跨 region 直接存指针会在源 region 回滚后悬垂或双重释放。

## 2. 目标模型（严格按 MAL）

- **表示**（§6.1）：区域所有者（容器 / 含所有者的 struct）= 64 位句柄；
  纯值类型（标量、`string` 内联字、定长值数组、全值字段 struct）内联。
- **对象归 region 所有**：container/field 只存句柄，不拥有元素生命周期。
- **释放**（§5.3 / §7.1）：`release` = 逆序执行对象析构段（编译器生成的
  内联代码：string/Chan/Shared/用户 drop）+ O(1) 水位回退；**没有**
  per-object `free`/desc 解释；无资源对象不进析构段。
- **持久化 = 区间包含**：句柄 `h`（源 region `R`）存入宿主 `H` 合法
  ⟺ `R.Born ≤ H.Born ∧ H.Dies ≤ R.Dies`（§9.2）。证明失败 = 编译错误
  「对象生命周期短于宿主，请提前分配或显式 `.clone()`」。
- **transfer 代替继承**（§3.5）：函数返回 = 尾段移交；调用方按返回摘要
  接收；`fnInherit`/`retArenaDepth` 整套机制被替代。
- **无传统堆**（§2.1）：用户对象只走 region；仅 `string` ARC 内容块、
  `Shared<T>` 控制块、FFI pin 例外。
- **push 不改句柄**：零值数组在声明/边界处物化（或 push 接收句柄槽地址），
  扩容只改身份单元；编译器不再发射回写。

## 3. 阻塞分解（按依赖顺序实施）

### P1 返回/参数 region provenance（§9.6 完整化）

- 语义层：对每个函数建立符号化摘要
  - `Return ∈ {Param(i), Fresh, Static, Unknown}`
  - `Constraints: Param(i) → Param(j) | Global | Return`
  - 固定点沿调用图传播；递归/间接调用保持 Unknown（保守）。
- NIR 层：`regionproof.go` 的摘要已具备框架与长链收敛；继续补齐
  map/arr/struct get、错误元组、全局、Option/recv 的来源。
- 验收：`regionproof_test.go` + 新摘要测试；report 模式下 Unknown 比例下降；
  默认不改变生成代码。

### P2 结构表示与析构语义对齐 MAL §6.1 / §5.3 / §7.1

> **注意**：本阶段以 MAL 为唯一权威，不采用「保留 per-object free + 按 tag
> 跳过」的折中方案——那仍然是传统堆模型，与 §2.1「Nsoar 没有堆」冲突。

1. **结构表示**（§6.1）：
   - 区域所有者类型（`[]T` / `map` / 含所有者的 `struct`）统一 64 位句柄
     `(region_id:32, slot:32)`；
   - 纯值类型（标量 / `string` 内联字 / 定长值数组 / 全值字段 struct）
     **内联，不占句柄**；
   - 当前实现里「所有 struct 都是 `i8*` 指针」的混合态属于迁移期缺陷，
     本阶段按 §6.1 收敛（句柄化所有者、内联值类型）。
2. **析构段**（§5.3 / §7.1）：
   - `release(region, marker)` = 逆序执行 marker 之后的**对象析构段** →
     水位回退；析构段按对象 slot 记录，天然只执行一次；
   - 析构段由编译器直接生成内联代码（string release / Chan / Shared /
     用户 `impl drop`），不再有按值 `DropInst` 的拥有型释放路径；
   - 无资源的对象不进析构段，随水位回退。
3. **无传统堆**（§2.1）：用户对象只走 region；仅 `string` ARC 内容块、
   `Shared<T>` 控制块、FFI pin 例外。
4. 验收：ASan 全绿；同一程序的同 region 存储 / 跨 region 包含两条路径
   输出一致；`NSOAR_PERSIST=report` 清单归零。

### P2a 包含证明驱动的自动晋升消除（已落地，2026-11-22）

在完整的 P2（表示收敛 + 析构段）之前，先落地**安全子集**：

- 翻译器给自动晋升克隆记录源 region（`CallInst.PromoteSrcRegion`）：
  - 内联继承调用 → 当前词法作用域 region；
  - `arenaDescs` 变量 → 声明作用域 region；
  - 索引/字段视图 → 保持未知（由 S6-3 视图分析负责）。
- 新 pass `niropt.ElideContainedPromotions`：
  - 只处理「克隆结果恰好被一条 `push/set/map.set/字段赋值` 直接消费」；
  - 宿主 region 由 `ArrNew/StructNew.RegionID` / 变量 `VarRegion` /
    `ArrGet/StructGet/MapGet` 链求得；
  - `RegionContains(plan, src, host)` 成立 → 把存储实参换回原值并删除克隆。
  - 其余形态（多消费者、绑定变量后再存、跨边界、来源是视图/参数）保守保留。
- 结果：`nsoar std` 的 20 处自动晋升 → **sync 13 处直接消除**；big/regexp
  7 处按 §9.1 语义改为显式 `.clone()`；`NSOAR_PERSIST=strict nsoar std`
  已通过（remaining=0）。
- 严格模式全量 conformance 清单：1366 中 34 个用例存在剩余自动晋升
  （store 形态复杂/参数来源/跨包），作为后续 P3 迁移清单。
- 四门禁全绿（普通/ASan 1366、std、go test）。

### P2b 结构表示与析构段（P2b-1 已落地，2026-11-22）

见上方正文；P2a 不改变表示与析构语义，只消除**已证明包含**的深拷贝。

#### P2b-1 区域所有者结构体/枚举句柄化（已完成，默认开启）

- `nir.Module.OwnerStructs`（语义层 `RegionOwnerNIRTable`）与
  `StructHandles` 开关贯通 translator/lower/codegen；布局判据与所有权
  判据同源（MAL §6.1）。
- 分配：`struct.new` 仍由运行时在 region 分配数据块，compiler 边界立即
  `nsoar_ptr_to_handle`；字段访问/传参/返回/容器槽全部只看到 64 位句柄。
- 访问：`StructGet/Set`、元素/字段取址对句柄先 `nsoar_handle_to_ptr`
  （数组仍走 `array_data_h`）；Map 读写、数组元素、Option、错误元组、
  泛型实例、tagged 枚举均已对齐。
- 析构/克隆：`DropType.Handle` 贯通描述 DAG；structdrop/enumdrop/
  userdrop/slotdrop/slotclone/structclone/enumclone/frag* 均按句柄或指针
  两种 ABI 生成；`serialize` 用 `H` 前缀区分，递归片段表保持表示。
- 例外：内建 `Option_*` 与 `__tuple_*` 保持运行时专用指针布局（不占句柄）。
- 开关：默认开启；`NSOAR_STRUCT_HANDLES=0` 回退指针表示（std/runtime
  必须同开关重建）。rollback 模式 memory/combo 子集全绿。
- 验收：普通/ASan conformance **1366/1366**（默认句柄模式）、`nsoar std`、
  `go test ./...` 全绿；trees 基准与指针模式差异在噪声内（719ms vs 703ms）。

#### P2b-2a 值结构体**字段内联**（已完成，默认开启，2026-11-22）

- `nir.Module.ValueInline/ValueSizes`：翻译层按字段索引递归计算内联大小
  （标量 8/16、string/fn ARC 指针 8、嵌套同层值结构体递归；数组/Map/
  固定数组/所有者/用户 drop|clone 类型不内联）。
- 布局：父结构体字段偏移与 `StructNew` 本体大小统一走内联大小；
  `core.DropType.Inline/Size` 贯通描述 DAG（`I<size>:` 标记，递归片段
  对值结构体完整展开，不用 `R` 引用——值结构体不能递归）。
- 写入：`StructSet` 内联字段降级为 `inlinecopy_<hash>(dst, src)`，
  string/fn 字段 retain、嵌套值结构体递归；零值写入走 memzero。
- 读取：`StructGet` 内联字段返回字段地址（指向内联本体），按值复制由
  上层 clone/拷贝语义完成。Option/错误元组/tagged 枚举/闭包保持专用布局。
- 析构/克隆：父结构体的析构/克隆按 `fieldWidth` 递归；内联字段 string/fn
  逐个 release/retain；用户 `mut` 参数传入内联字段时通过临时 `T**` 槽
  保持既有 ABI。
- 开关默认开：`NSOAR_VALUE_INLINE=0` 回退（std/runtime 同开关重建）。
- 验收：conformance **1366/1366**（普通+ASan）、`nsoar std`、`go test`
  全绿；trees 基准无劣化。

#### P2b-2b 容器元素/值内联（已完成，默认开启，2026-11-22）

- 数组：元素类型可内联时，`arr.new/reserve/append` 的元素步长、`get/set`
  的槽宽度统一取 `Module.ElemStorageSize`；`push` 快路径临时槽按本体大小
  `mem_copy`，慢路径运行时按同一 elemSize 拷贝；`pop` 把元素字节复制到
  独立 region blob（所有权转移），`remove`/切片回调（slotclone）走内联
  字段级复制；数组析构按元素本体逐字段释放。
- Map：值槽宽取 `Module.TypeStorageSize`；`set/get/del/values/clone` 全部
  按内联宽度计算节点 `next` 偏移。新增运行时入口
  `nsoar_map_get_slot_s/_i`（命中返回值槽地址、未命中返回零值块），
  `map.values()` 快照按内联宽度克隆，Map 析构回调对内联值逐字段释放。
- 裸数组例外：闭包对象（`RawArr`）固定一字槽，不参与值内联。
- 修复的相邻语义缺口（由内联暴露）：
  - 空数组字面量的元素类型现在从声明位置（结构体字段/变量/容器）获取，
    避免 `[]` 以 8 字节步长分配后被按内联宽度 push；
  - 常量/全局数组物化补齐 `ElemType`；
  - 闭包捕获槽宽在闭包体翻译之前确定（含 i128 时整闭包 16 字节槽）。
- 验收：conformance **1370/1370**（普通+ASan，含新增
  `array/63_value_struct_inline_ops`、`map/56_value_struct_inline`、
  `fixed_array/23_value_struct_elements`）、`nsoar std`、`go test` 全绿。

#### P2b-2c 根位置槽内联（已完成，默认开启，2026-11-22）

- **局部变量槽本体直存**：语义层判定 `OwnOnStack`（非逃逸、未被闭包捕获、
  不进容器、不传可变/非只读参数）的纯值结构体，`ValDeclInst.InlineSlot`
  置位，代码生成按 `InlineSize` 分配 `i8` 帧槽并入口清零；`ValRef` 返回
  本体地址，初始化/赋值整块搬入，析构对槽内字段直接 release。
- **所有权与 ARC**：变量声明/赋值沿用翻译器的值语义判定（借用视图先深
  克隆、字面量/调用结果转移所有权），槽内字节承接字段所有权；重新赋值
  先调用生成的 `structdrop_<hash>` 释放旧字段，再搬入新值。
- **参数/返回 ABI 不变**：非 `mut` 纯值参数是**借用本体指针**（语义层禁止
  修改）；`mut` 参数保持 `T**` 槽 ABI，内联变量取址时物化临时指针槽；
  返回非新建结构体时沿用既有深克隆，因此不会把局部帧槽地址带出函数。
- 新增用例 `memory/123_root_inline_value_slot`（赋值值语义、循环重声明、
  返回局部值、参数复制、入容器副本、mut 字段写回）。
- 验收：conformance **1370/1370**（普通+ASan）、`nsoar std`、`go test`
  全绿。


### P3 持久化诊断：report → strict（工具已落地）

- 新开关 `NSOAR_PERSIST=report|strict`：
  - `report`：列出所有「源 region 不包含宿主」的自动晋升点（文件/行/原因）；
  - `strict`：改为编译错误，提示显式 `.clone()` 或把对象分配到更外层。
- 实现：`emitArenaClone` 发射的自动晋升克隆带 `CallInst.AutoPromote/PromotePos`
  （`promoteArenaArg` / `promoteArenaArgForMut` / 继承返回兜底三处置位）；
  构建期扫描并在 report 下列清单、strict 下报错。默认关闭、零代码影响。
- 首次清单：`nsoar std` 仅 20 处（big 2、regexp 5、sync 13），全部是
  **同一调用方帧内的 struct 字面量字段**（如 `Mutex { sem: Semaphore.New(1) }`）；
  这类位置在 P2 完成后可证明同 region 包含并直接存储。
- 先跑全量 conformance/std 得到迁移清单；逐个用例补 `.clone()` 或调整
  分配位置（与 §9.1 视图迁移同法）。
- 默认保持 report/兼容，测试套件迁移完成后切换 strict 默认。

### P4 持久化 strict 默认（已落地 2026-11-22）

- `NSOAR_PERSIST` 默认 = **strict**：未通过区间包含的拥有型 Store 直接
  编译错误，不再自动深拷贝；`report` 只列清单，`0`/`off` 回退自动晋升。
- P2a 的 `ElideContainedPromotions` 仍负责消除**已证明包含**的 Store 克隆；
  默认路径下 Store 自动晋升克隆只作为分析载体存在，未证明时构建失败，
  不会进入生成代码。
- 迁移：conformance 34 处 → 0；`nsoar std` strict remaining=0。涉及视图
  赋值的用例按 §9.1 改为显式 `.clone()`（值语义仍然成立）。
- 剩余：`promoteArenaArg` 仍服务 call-arg / boundary / mut-arg 三类
  （不是持久化），待 P5/§9.6 摘要与 §9.4 统一后再收编；`emitArenaClone`
  仍是值语义复制与跨边界复制的实现。

### P5 返回 transfer 统一，删除 fnInherit（已完成，2026-11-22）

- 语义层新增逐函数 `ReturnSummary`：`Static / Fresh / Param(i) / Unknown`，
  对函数体按源码顺序跟踪变量来源，跨调用图用访问栈 + 缓存求值，分析结束
  统一重算并应用「函数体内有本地 region 变量 → 返回字面量回退堆」规则。
- `IsFuncInherited` 由摘要派生：`Fresh/Unknown → region.transfer`；
  `Param/Static` 不移交。标量/字符串/指针/通道/任务/函数值/纯标签枚举的
  返回类型直接归为 Static（尾递归不会被多余的 transfer 破坏 tail call）。
- 删除：`fnInherit/genericInherit`、`blockReturnsArena/templateReturnsArena/
  exprArenaOrigin/fnBodyReturnsLiteral`、`InheritedFuncs()` 与
  `nirinject.Inject` 的 inherits 参数；NIR 只读 `Function.Inherited`。
- 翻译层 `callExprArenaDepth` 改为查摘要（`Param(i)` 沿实参来源取深度），
  不再按函数名/接收者类型后缀猜继承；返回路径 `retArenaDepth` 由此派生。
- 顺带修复：内联元素 push 的 clone 描述按句柄 ABI 选择 `_h` 入口；
  `nsoar_clone_desc` 的 string/闭包来源在编译期展开为 retain 克隆。
- 新增 `memory/124_return_provenance`、`semantic/return_summary_test.go`。
- 验收：conformance **1371/1371**（普通+ASan）、`nsoar std`、`go test`；
  trees 基准 625–641ms（基线 688ms，无劣化）。

### P6 push 句柄稳定化（已完成，2026-11-23）

- `eliminateStablePushWritebacks`：与 `proveArrayNonNull` 共用同一非空
  不动点，删除「变量已证明恒非 nil」的 `push` 后 `WriteInst` 回写。
- **句柄槽直写**：`ArrPushInst.Cell`（结构体字段 / 数组元素 / 全局槽地址）
  把零值数组首次 push 的新句柄由 codegen 慢路径直接写回槽，不再发射
  `StructSet/ArrSet/GlobalStore` 回写；局部变量仍保留显式回写以兼容批量
  追加 pass（非空时由上面的 pass 消除）。
- 零值数组语义由「cell 直写」覆盖，无需在每个声明/字段处物化空数组；
  Map 值没有稳定槽，仍走 `MapSet` 回写。

## 4. 安全不变量（每阶段硬门槛）

1. 任何改动不得产生「句柄指向已回滚 region」；证明失败必须编译错误。
2. 不允许用运行时检查/哨兵兜底（MAL §9.3）。
3. 四门禁：普通 conformance、ASan conformance、`nsoar std`、`go test ./...`。
4. 行为敏感阶段做 NIR1/NIR2/NIR3/LLVM 逐字节对比（旧 pass 与新 pass 等价）。
5. 基准：trees/matmul/int_loop 时间与峰值不劣化；无 Python 环境时用直接
   exe 计时 + NIR 对比替代。

## 5. 回退

- P1/P2/P3 全部为分析或开关控制；`NSOAR_PERSIST` 未开启时行为完全不变。
- P4/P5/P6 每个删除项单独提交，出现回归先恢复对应翻译路径再定位。
