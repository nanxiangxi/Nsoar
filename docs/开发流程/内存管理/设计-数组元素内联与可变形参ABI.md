# 架构设计：数组元素内联存储 + 可变数组形参身份单元 ABI

> 目标：关掉 `trees` 相对 Rust 的 1.41x 差距，并让所有「可变数组形参」
> 的数据结构代码回到与 Rust `Vec<T>` 同级的开销。
> 状态：**设计定稿 + 第 1 步已落地（2026-11-19）**。遵守 `设计铁律.md`。
> 第 1 步实测：trees 953 → **695 ms**（build 汇编 537 → 453 行），
> `nsoar test` 与 `--asan` 均 1328/1328，`go test ./...` 全绿。
> 与 MAL 的关系：都是 MAL §3.2（扩容不改句柄）+ §3.7.4（`direct_load`
> 三形态）的落地，不新增运行时概念。

---

## 〇、架构合规检查（先回答「符合整体架构吗」）

| 规范条目 | 本设计如何满足 |
|---|---|
| MAL §3.2「扩容不改句柄」 | 设计 A 的物理参数锚定在**身份单元**上（单元地址恒定），而不是会随扩容变化的数据指针 |
| MAL §3.7.3/§3.7.4「区间静止的证明义务」 | 设计 B 的别名安全**就是**这条义务在数组缓冲区上的应用：证得出 → 零拷贝，证不出 → 逐次复制（原文「证不出来 → 逐次 deref，正确性优先」） |
| MAL §9.8「编译器从不拿物理地址」 | 设计 A 的 cell 是运行时不透明令牌，编译器只搬运；解引用走运行时原语 `nsoar_array_data_from_cell`，不自行 `load [cell]`、不硬编码块表/chunk 布局 |
| 既有 `(ptr, len)` ABI（`句柄编码实施设计.md` §3.1.1） | 设计 A 是同一「静态保真物理参数 + 递归直传零解析」模式，从只读形参扩展到可变形参；复用同一组排除条件与调用点规则 |
| 设计铁律：编译期优先 / 热路径零运行时 | A 把解析从「每访问一次」降到「每调用一次」；B 用**静态证明**决定是否拷贝，不以运行时拷贝掩盖「证不出来」 |
| 设计铁律：逻辑唯一 | 不新建第二套证明机制——复用 `collectLoopBody` / `bodyMutatesArrayIdentity` / `blockInvalidatesArray` / `blocksHasSuspend`，结论传递方式与 `BoundsProven`/`HoistArrLoad` 一致 |

**一处必须显式声明的架构判断**：设计 B 让编译器决定**数组元素的物理步长**
（stride = `sizeof(T)`）。这不违反 §9.8——MAL 的「物理布局专属运行时」
指的是 **region / chunk / slot 那一层**（句柄编码、块表、压实）；
元素步长一直由编译器决定（现有 `SlotBytes` → 运行时 `elemSize` 参数），
运行时 `array.nsr` 本来就是按 `elemSize` 参数化写的。B 只是把 stride
从「恒 8」改成「按类型计算」。

---

## 一、实测定位：问题只在 `build`

`trees`（深度 4..20，约 3400 万节点）内部计时拆分：

| 阶段 | 耗时 | 每节点 | 说明 |
|---|---|---|---|
| `build`（建树） | **768 ms（81%）** | 22 ns | `mut []Node` 形参 + `push` |
| `total`（遍历） | 118 ms（12%） | 3.5 ns | **已经用上 `(dp, len)` ABI** |
| 其余 | ~70 ms | — | `main`/arena 收尾/RSS |

`total` 的 NIR 已经是：

```nir
define i64 @total(i8* %nodes__dp, i64 %nodes__ln, i64 %node, i64 %depth)
  %v1471 = arr.get %v1469, %v1470      ; %v1469 = val_ref %nodes__dp
  %v1473 = struct.get %v1471, item
```

即 MAL §3.7.4 第三形态已落地，**不需要改**。全部差距集中在 `build`：

```nir
define i64 @build(i64* %nodes, i64 %depth)      ; LLVM 签名：句柄槽指针
  %v1440 = val_ref %nodes        ; load i64  ← 句柄
  %v1441 = arr.len %v1440        ; + handleToPtr（约 10 条）
  %v1443 = struct.new Node       ; ← arena bump（约 10–15 条）
  struct.set %v1443, left, -1    ; 3 条 store
  struct.set %v1443, right, -1
  struct.set %v1443, item, 1
  %v1446 = arr.push %v1442, %v1443   ; + handleToPtr（约 10 条）+ 存指针
  write %nodes, %v1446
```

每节点 22 ns ≈ 66 周期，两个来源：

1. **每次数组访问重跑一遍句柄解析**（`arr.len` + `arr.push` 各一次，
   约 20 条指令）；
2. **每个节点一次 `nsoar_struct_arena_nz`**（arena bump，约 10–15 条），
   而 Rust 的 `Vec<Node>` 元素**内联**，`push` 就是「写 3 个字 + len++」。

Rust 参考实现（`trees.rs`）：`Vec<Node>`，元素 24 字节内联；`total` 取
`&Vec<Node>`，字段访问是 `gep` + 一次 load。它没有每节点的分配，也没有
句柄解析。

---

## 二、设计 A：可变数组形参的身份单元 ABI

### A.1 现状

`mut []T` 形参的 ABI 是**指向调用方句柄槽的指针**（`i64*`，D309）：
函数体内每次用都得 `load 句柄 → handleToPtr → 数据指针`，约 10 条指令。

### A.2 目标 ABI

额外传一个**身份单元指针**（MAL §3.2：单元地址在数组生命周期内恒定，
扩容只改单元内容）：

```llvm
define i64 @build(i8* %nodes__cell, i64* %nodes, i64 %depth)
```

- `%nodes`：保留（push 慢路径扩用、nil 物化后的句柄回写）；
- `%nodes__cell`：`arrayCellH(句柄)`，即 `handleToPtr(句柄)`。
  它比「数据指针」更适合做参数，因为**扩容不改它**。

函数体内：

```llvm
%data = load i8*, i8* %nodes__cell     ; ← 1 条，替代 ~10 条解析
```

`arr.len` / `arr.get` / `arr.set` / `arr.push` 快路径全部改用 `%data`。
**push 之后不需要刷新 cell**（与本轮之前失败的 alloca 缓存尝试的关键
区别：单元地址不随扩容变，只有单元**内容**变）。

### A.2.1 架构对齐：这是已落地模式的延伸，不是新机制

**(1) 与既有 `(ptr, len)` ABI 同构。**
`句柄编码实施设计.md` §3.1.1 已经落地了「只读数组形参拆参」：
`walk(nodes)` → `walk(i8* %nodes__dp, i64 %nodes__ln)`，递归调用直接传
父帧的 `__dp`/`__ln`，**零解析**；实测 trees 1672 → 1063 ms。

设计 A 就是同一模式的另一半：

| | 只读形参（已落地） | 可变形参（本设计） |
|---|---|---|
| 拆出的物理参数 | 数据指针 `__dp` + 长度 `__ln` | **身份单元** `__cell` + 时长驻留的句柄槽 |
| 为什么是它 | 只读区间内数据指针不变 | 可变区间内**数据指针会随扩容变**，只有单元地址不变（MAL §3.2） |
| 递归直传 | `__dp`/`__ln` | `__cell` |
| 排除条件 | 被返回 / 有函数指针参数 / 实参非裸标识符 | 见 A.4 |

所以 A 不引入新的架构概念：**同一个「静态保真的物理参数」思想**，
只是可变数组必须锚定在身份单元而不是数据指针上。

**(2) `§9.8` 合规：「编译器从不拿物理地址」。**
本设计必须遵守的边界：

- cell 是**运行时不透明令牌**：由 `@nsoar_array_cell_h(i64)` 产生，
  编译器只做「传递」，不假设它的内部布局；
- **编译器不自行发射 `load [cell]`**，而是调用运行时原语
  `@nsoar_array_data_from_cell(i8*)`（`alwaysinline`，展开后就是一次
  load + 判空）。物理层解引用留在运行时源码里；
- 编译器仍然只看到「句柄」与「不透明单元」两种值，块表、chunk 大小、
  槽位编码一个都不出现在 codegen 里。

这与 `direct_load 仍以句柄为操作数、物理布局仍是运行时专属` 的措辞一致：
编译器拿到的是运行时给的**不透明地址**，不是自己算出来的物理地址。

**(3) 设计铁律：热路径零运行时。**
A 的所有收益都来自「解析次数从每访问一次降到每调用一次」，
没有任何新增运行时分支或簿记。

### A.3 调用点规则

| 实参来源 | 生成的实参 |
|---|---|
| 调用方自己的 `mut` 数组形参 | 直接传它的 `%<name>__cell`（**递归链零解析**） |
| 局部数组变量 | `%cell = call i8* @nsoar_array_cell_h(i64 %h)`（块内 CSE） |
| 常量/不可变实参 | 同「局部变量」 |
| 类型未知（泛型实例/接口） | 退化：不启用 cell，走旧 ABI |

**nil 处理**：句柄为 0 时没有单元。调用点负责物化：

```llvm
%h = load i64, i64* %slot
; 若 %h == 0：%h2 = call i64 @nsoar_array_arena_h(elemSize, 0)
;              store i64 %h2, i64* %slot ;  %h = %h2
%cell = call i8* @nsoar_array_cell_h(i64 %h)
```

- 这个分支只出现在**最外层调用点**（递归调用走「传自己的 cell」分支，
  已经被入口保证非空），所以每节点零成本。
- 语义影响：给一个「永远不会 push」的函数传 nil 数组会多分配一个空数组。
  可接受（空数组 = 一次 arena bump，且只发生在外层调用点）。
  **备选**：不物化，cell 传 null，被调方入口分叉出「slow 版本」——
  会造成函数体复制，不采用。

### A.4 适用条件（保守判定，证不出就不启用）

1. 形参是 `mut []T`（不是 `mut` 标量/结构体/Map）；
2. 函数体内**没有对该形参的整体重绑定**（`nodes = other`）——
   重绑定换句柄，cell 失效。检测：函数体内无 `WriteInst{Name: 形参}`，
   且 push 回写除外（push 的 phi 结果不算重绑定：已存在数组的 push
   返回原句柄，§3.2）。
3. 该函数不是状态机（`fn.IsStateMachine == false`）——挂起点会跨帧
   保存参数，先不覆盖。

### A.5 触代码点

| 位置 | 改动 |
|---|---|
| `src/nir/instructions.go` `Param` | 新增 `DirectCell bool` |
| `src/nir/gen/translator_fn.go` 形参翻译 | `mut []T` 且满足 A.4 → 标记 `DirectCell`，并插入 `%<name>__cell` 形参 |
| `src/nir/gen/translator_call.go` 调用点 | 按 A.3 表生成 cell 实参 |
| `src/codegen/codegen.go` 形参发射 | `DirectCell` 形参发射为独立 `i8*` 参数；`paramArrCell[name]` 登记 |
| `src/codegen/codegen.go` `emitArrayDataPtrFor` | 命中 `paramArrCell` 时发 `call i8* @nsoar_array_data_from_cell(i8* %cell)`（**已有框架**，本轮之前写过、已回退，可复用；必须走运行时原语，不自行 `load [cell]`） |
| `src/codegen/codegen.go` `emitArrPush` | 快路径用 `load %cell`；慢路径仍用 `arrH`；**删除** push 后的 cell 刷新 |

### A.6 预期收益

每节点省约 20 条指令（两次解析 → 两次 load）。`build` 768 ms →
**约 600 ms**（估算，需实测）。

### A.7 落地记录（2026-11-19）

实测 **trees 953 → 695 ms**（-27%），`build` 汇编 537 → 453 行。
A/B 对照（同机同轮）：`--no-cell-param` 950 ms vs 默认 695 ms。

关键实现点：

- **不新增运行时概念**：`nsoar_array_cell_h`（= `handleToPtr`）与
  `nsoar_array_data_from_cell`（判空 + 一次 load）都是既有的；新增的
  只有 `nsoar_array_cell_of_slot`（调用点用，含零值数组物化）。
- **semantics 等价性**：`arrayDataFromCell(cellOf(h)) ≡ arrayDataH(h)`，
  含 `h == 0`（空单元 → 空数据指针），所以不需要任何新的 nil 语义。
- **递归链零解析**：`build` 内两次递归调用都直接传 `%nodes__cell`
  （LLVM 槽直传），`nsoar_array_cell_of_slot` 只出现在最外层调用点
  （每棵树一次）。
- **push 后不刷新单元**：单元地址恒定（§3.2），这是与之前失败的
  「alloca 缓存」尝试的本质区别——那次缓存的是数据指针，扩容即失效。
- 回滚开关 `--no-cell-param`（`nirgen.WithCellParamDisabled`）已验证
  可把 ABI 退回旧形态（汇编回到 537 行）。

---

## 三、设计 B：POD 结构体内联存储

这是收益更大的一半，也是风险更大的一半。

### B.1 现状

`[]T` 的元素槽**恒为 8 字节**（`nir.SlotBytes`，`src/nir/vrtypes.go:201`），
结构体元素存的是「指向另一次分配的本体」的指针。所以：

- `push(Node{...})` = arena 分配 24 字节 + 存指针；
- `arr[i]` = 取指针槽 + 解引用到本体。

运行时 `array.nsr` 的 `arrayArenaH/pushH/get_h/set_h/remove_h` **已经
接受 elemSize / step 参数，是按任意步长写的**——不是运行时限制。

### B.2 目标

POD 结构体元素**内联**，stride = `sizeof(T)`（如 `Node` = 24）：

```llvm
; push
%data = load i8*, i8* %cell
%slot = gep i8, %data, %len * 24
store i64 -1, (%slot)      ; left
store i64 -1, (%slot+8)    ; right
store i64  1, (%slot+16)   ; item
%len1 = add %len, 1
store %len1, (%data-16)
```

每节点约 10 条，与 Rust 的 `Vec<Node>` 同级。

### B.3 POD 结构体判定（编译期，保守）

同时满足才内联：

1. 所有字段的 NIR 类型都在「标量集合」内：`i8..i64`、`u8..u64`、
   `f32/f64`、`bool`、无载荷枚举、以及**递归地是 POD 结构体**；
2. 没有 `string` / `[]T` / `map` / `chan` / `task` / `shared` / `ptr` 字段；
3. 释放描述串为空（`nirTypeToDropDesc(type) == ""` 或 `"i"`）——
   即不需要任何析构动作。

不满足 → 保持指针表示（**向后兼容，非 POD 路径一行不改**）。

`Node { left i64, right i64, item i64 }` 满足。

### B.4 需要改的点

| 位置 | 改动 |
|---|---|
| `src/nir/vrtypes.go:201` `SlotBytes` | **不动**（它是帧槽/结构体字段的宽度，改它会波及帧布局） |
| 新增 `nir.ElemStride(mod, t)` | `i128/u128`→16；POD 结构体→`module.StructSizes[t]`；其余→8 |
| `src/nir/module.go` | 新增 `StructSizes map[string]int64`，由翻译器按既有字段布局填充 |
| `src/codegen/codegen.go` 5 处 `nir.SlotBytes(inst.ElemType)` | 改 `ElemStride`（3052 push、3213 reserve、3241 pop、3265 remove、3378+ map 值槽） |
| `emitArrPush` | `ElemType` 为内联结构体时，按 `stride` 从本体指针**整块拷贝**进槽（当前实现只处理 `elemSize == 8` 与「两字」两个分支，需扩到任意 stride） |
| `emitArrSet` | 同上。注意 `emitSlotCopy`（`codegen.go:1827`）目前**只实现 8 / 16 两个分支**，需扩成任意 stride（按 8 字节字循环，或用 `memcpy`） |
| `emitArrPop` | 弹出的是**槽内本体**；所有权转给调用方 → 必须复制到稳定位置（栈或新分配），不能返回指向数组缓冲的指针 |
| `emitArrGet` 后续 | `arr[i]` 返回的是**指向数组缓冲内部**的指针；它的有效期只有「数组不扩容」那一段 |
| `src/nir/gen/translator*.go` 全部 `ElemType:` 赋值点 | 无需改（仍传类型名），stride 由 codegen 侧统一计算 |

### B.5 别名安全义务（本设计的核心风险）

今天「元素指针」可以随意存活，因为本体独立分配、数组扩容不搬动它。
内联之后，**扩容会让之前取出的元素指针悬垂**。

**架构定性：这不是新机制，而是 MAL §3.7.4「区间静止」在数组缓冲区上的
一次应用。** §3.7.4 的原文义务是：

> 1. 区间内无对该 region 的 `alloc`（否则可能扩容搬移）；
> 2. 区间内无 safe point；
> 3. `direct_load` 不可逃逸。
> 证不出来 → 逐次 `deref`（正确性优先）。**这是纯静态检查，运行时零簿记。**

内联元素指针就是对该数组块的一次 `direct_load`：它的有效期 = 「该数组
下一次可能扩容的前一刻」。所以规则照抄 §3.7.4：

> 对每个产出了内联元素指针的 `arr.get`，求其**所有使用点**，
> 证明「[get, 最晚使用点] 区间内没有对同一数组的 push / reserve /
> remove / pop / 整体重绑定」。
> **证得出 → 零拷贝直接访问；证不出 → 复制一次（值语义恒成立，无需报错）。**

为什么是「证明优先、复制兜底」而不是「一律复制」：

| 方案 | 架构评价 |
|---|---|
| 一律复制 | **偏移**。§3.7.4 明确要求证不出来才退运行时；一律复制等于把编译期能解决的固定开销（每节点 24 字节拷贝）塞进热路径，违反「编译期优先」 |
| 证明优先 + 复制兜底 | **对齐**。与 `direct_load` / BCE 完全同构：marker 在 `nir/opt` 层算，`codegen` 层消费 |

复制永远保持值语义（`val n := xs[i]` 本来就是拷贝），所以「证不出」
退化为复制是**安全方向**，不构成内存语义缺陷，不需要编译期报错。

### B.5.1 复用既有分析，不另造一套

| 需要的能力 | 既有实现 |
|---|---|
| 枚举函数内基本块、循环体 | `nir/opt/bce.go` `collectLoopBody` / `blocksCoveredBy` |
| 「循环体内是否改写了该数组的身份」 | `nir/opt/directload.go` `bodyMutatesArrayIdentity` |
| 「某块是否让数组失效」 | `nir/opt/directload.go` `blockInvalidatesArray` |
| 「区间内是否有 safe point」 | `nir/opt/directload.go` `blocksHasSuspend` |
| 结论如何传给 codegen | 与 `ArrGetInst.BoundsProven` / `HoistArrLoad` 同一模式：opt 层置位，codegen 读取 |

新增的只有一条：**跨块的 def-use 区间** `[arr.get 所在块, 最晚使用块]`
（现有的分析都是「整个循环体」粒度，这里需要按 VR 的使用点收窄）。
若最晚使用点无法静态确定（存进容器、作返回值、传参与逃逸）→ 直接判
「证不出」，复制。

### B.5.2 落地形态

- `ArrGetInst` 新增 `InlineElem bool`（该 get 使用内联 stride）与
  `NeedCopy bool`（区间证明失败，必须拷贝）。
- opt 层：`proveInlineElemLifetime`，逐 `arr.get` 置位 `NeedCopy`。
- codegen：`NeedCopy` 为真时在 get 之后发射一次 stride 宽度的拷贝
  （复用 `emitSlotCopy` 扩展版），后续 `struct.get/set` 作用于副本；
  为假时直接用元素地址。
- 只读数组形参（走 `(dp, len)` 拆分 ABI）在函数体内**不可能**扩容 →
  该函数内所有内联元素 get 直接判定为可证（覆盖 `total`，零成本）。

**验收方法**：ASan 全量必须 0 失败。悬垂元素指针在 ASan 下是
`heap-use-after-free`，能直接抓到；另有专门的对抗用例要补
（`val n := xs[i]` 之后 `xs.push`，再读 `n`）。

### B.6 预期收益

每节点：省掉一次 arena bump（约 10–15 条）+ 一次指针 store；读侧少一次
间接 load，且 24 字节连续（缓存行更友好）。

`build` 768 ms → **约 420 ms**（估算）。叠加设计 A 之后，
`trees` 总量预计 954 ms → **约 500–600 ms**，即 0.75–0.9x Rust。

---

## 四、实施顺序

按「先小后大、每步可独立回滚」：

| 步 | 内容 | 回滚开关 | 完成判据 |
|---|---|---|---|
| 0 | 建立基线：`trees` 内部 build/total 计时、`nir2`/`ll` 快照 | — | 已有（本文第一节） |
| 1 | 设计 A（cell 形参 ABI） | `--no-cell-param` | ✅ **已完成**：trees 953→695ms、汇编 537→453、四项验收全绿 |
| 2 | 设计 B 的 stride 改造（**不含**字面量内联，只把 stride 改对） | `--no-inline-struct-elem` | 行为不变、全绿 |
| 3 | 设计 B 的 push/set 整块拷贝 + `struct.new` 栈化 | 同上 | trees build 明显下降；ASan 全绿 |
| 4 | 设计 B 的别名安全：`proveInlineElemLifetime`（§3.7.4 区间静止的数组版），证不出才复制 | 同上 | ASan 全绿；`vs` 对抗用例值语义不变；trees 不退步 |

### 4.1 第 1 步完成后的重新评估（2026-11-19）

第 1 步把 `build` 从 768ms 降到 ~530ms（`total` 148ms，trees 总 695ms），
**trees 相对 Rust 从 1.41x 降到 1.04x**。设计 B 原本针对的 801ms 差距
只剩约 16ms（2.3%）。

更关键的是：**其余基准没有一个使用 `[]Struct`**——
`linkedlist`/`brainfuck`/`primes` 全是 `[]i64`，`sha256` 是 `[]u32`。
所以设计 B 的收益面已经收缩到 trees 一个用例的 2%。

**结论：第 2–4 步暂缓**，保留本设计作为「需要内联结构体元素时」的
施工图。若日后 `[]Struct` 成为热路径（如自举编译器自身的 AST 数组），
再按本设计推进。

下一步的性能优先级改为（按当前差距排序）：
`sha256`（1.42x Rust）、`strings`（1.57x Go）、
`brainfuck`/`primes`/`linkedlist`（1.13–1.23x Rust）。
它们的共同开销候选是**每次数组访问的边界检查与 `.len()` 空指针分支**
（`emitArrayBoundsGuardOpt` 6–7 条、`emitHeaderLenInline` 5 条），
而不是元素步长。

**四项验收**（每一步都必须跑）：

1. `cd src && go build -o ../Nsoar/bin/nsoar.exe .`
2. `rm -rf /c/Users/22867/AppData/Local/nsoar/obj` 后重建（运行时是嵌入的）
3. `nsoar test` 1328/1328 且 `nsoar test --asan` 1328/1328
4. `go test ./...` 全绿

**回滚判据**（任一成立即整步回退，不留半成品）：

- 任一 conformance / ASan 失败；
- `trees` 变慢（用同一台机器、同一轮次交错测量，中位数）；
- 生成汇编行数不降反升（本会话此前两次尝试就是这么被判死并完整回退的）。

---

## 五、顺带发现（不在本设计范围内，但应记录）

`val n := xs[0]`（之后 `xs[0]` 被改写）在 NIR 里发射了**两次**
`nsoar_clone_desc`：

```nir
%v1433 = arr.get %v1432, 0
%v1434 = call i8* @nsoar_clone_desc(%v1433, ...)
%v1435 = call i8* @nsoar_clone_desc(%v1434, ...)   ; ← 重复克隆
%n = val_decl Node, %v1435
```

值语义正确，但每次多一次深克隆（多一次分配 + 拷贝）。属于独立缺陷，
建议单独立项修，不要混进本次 ABI 改动。

---

---

---

## 六、数组元素密集布局（2026-11-20，v2 完整设计）

### 6.1 动机（实测）

`sha256` 分阶段拆分显示哈希核心与 Rust 持平，差距在 1MB `[]u32` 的构造。
元素按机器字槽（8 字节）存放时，`[]u32` 白占一倍内存：填充写 8MB（应
4MB），消息扩展每块读 512B（应 256B）。C 对照（同 clang、同循环）：
`uint32` 存储 2.86s vs 8 字节存储 3.43s。

### 6.2 决策

数组元素按真实宽度密集存储；其余槽位（局部变量、结构体字段、帧槽、
闭包捕获、Map 值槽）仍按机器字槽（8 / i128 16）。

| 类型 | 元素宽度 |
|---|---|
| i8 / u8 | 1 |
| i16 / u16 | 2 |
| i32 / u32 / f32 | 4 |
| i64 / u64 / f64、指针/字符串/容器句柄、结构体、bool | 8 |
| i128 / u128 | 16 |

唯一来源 `nir.ElemBytes(t)`。bool 保持 8（LLVM i1 的内存表示不做保证）。

### 6.3 v1 回退的教训（必须一次做全）

v1 只改了「数组分配的 elemSize」，漏了三处，导致真实缺陷：

1. **`desc` 描述串不带元素宽度**：clone/drop 按 `descSlotBytes` 计算元素
   步长，标量一律 8 → 克隆 `[]u32` 会读错。修复：数组元素描述加宽度
   后缀 `'i1'/'i2'/'i4'`（`'i'` 仍是 8，`'w'` 仍是 16），**两个生成器**
   （semantic `dropDescOf`、NIR `nirDescIn`）与运行时解析同步。
2. **Map 快照由运行时按 8 字节构造**：`m.keys()` / `m.values()` 的数组
   元素宽度必须由调用方传入（keySize / valSize），否则语言类型（[]u32）
   与物理布局不一致 → **静默读错**。
3. **切片按 8 字节步长复制**：`nsoar_array_slice_desc(_h)` 需要 elemSize
   参数；目标数组也按该宽度分配。

### 6.4 完整改动清单

- `nir.ElemBytes`（唯一宽度来源）。
- 数组相关调用点改传 `ElemBytes`：`arr.new/get/set`、`cell_of_slot`、
  `push/reserve/pop/remove/append`、slice、Map 快照。
- 临时槽仍取 `max(8, elemSize)`（`emitArrPush` / `lowerArrSet`），
  按 elemSize 字节拷入数组槽；`emitSlotCopy` 支持 1/2/4 字节。
- 运行时 `arrayFillH` 用宽度感知的 `storeElem`。
- 描述串宽度 token（见 6.3-1），`descLeafEnd` 精确推进叶子。
- Map keys/values 快照：`mapKeysInt(_h)` 增加 keySize；`mapValues*`
  用 ElemBytes(valType)。
- 切片：`arraySliceDesc(_h)` 增加 elemSize，按宽度复制/分配；'w' 走
  惰性整块复制。
- 优化 pass：填充合并、批量追加允许 1/2/4/8 元素。

### 6.5 验证

- 新用例 `array/58_narrow_element_layout`：u32/i16/f32/u8 的 push、填充、
  逐项读回、切片；Map 窄键/值快照。
- 既有 `array/49_narrow_push_memory_safety` 保持通过。
- 全量 `nsoar test`（普通 + ASan）、`go test ./...`。
- `sha256 1048576 8` 隔离 A/B：填充 1.35ms → ~0.75ms；总量 ~29.1ms
  （Rust 28.8-29.6ms，二者在噪声内持平）。

### 6.6 实现时顺带修复的三个既有缺陷

密集布局把「数组元素宽度」变成了真实契约，也暴露了三处此前从未被
窄类型路径触发的缺陷：

1. **`keys()` 的静态类型硬编码 `[]string`**（`semantic/types.go` 与
   `nir/gen/translator_builtins.go` 各一处）：`map[u32]u32` 的
   `.keys()` 被推断成 `[]string`，`i64(ks[i])` 直接类型错误；运行时
   其实返回整数数组。改为按 `KeyType` 返回 `[]K`。
2. **`mapKeyOperand` 缺窄整数扩展**（`codegen`）：Map 键槽是机器字，
   i8/i16/i32 键没有 sext 到 i64 → 生成的 IR 类型不匹配。按运行时既有
   约定（窄整数符号扩展）补齐；get/set 同规则，哈希与相等判定一致。
3. **`keys()/values()` 的快照描述硬编码 `"as"`**（`semantic/analyzer_expr.go`）：
   整数键快照会被按「字符串数组」释放 → 对整数值做 string release
   （非法地址）。改为按键/值类型的数组元素描述（`"ai"`/`"ai4"`/`"aw"` 等）。

### 6.7 实现状态

已按 6.4 清单完整落地，新增 `array/58_narrow_element_layout`
（u32/i16/f32/u8 的 push、填充、切片、Map 窄键/值快照、数组值深克隆）。
全量 `nsoar test` 1334/1334（普通 + ASan）、`go test ./...` 全绿。
