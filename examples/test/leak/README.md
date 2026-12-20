# 泄漏回归套件（S8）

每个 `.nsr` 是一个**最小泄漏探针**：在 ~1M 次循环里反复构造/传递/使用某类
拥有型值，然后打印一个结果。运行方式见 `run.sh`：在 **小内存上限**（默认
8MB）下运行，要求正常结束且输出非空。

## 为什么需要它

运行时的静态 region、作用域 arena、字符串 ARC、Map/闭包对象都是**自查分配
器**，ASan 无法跟踪。因此 ASan 全绿 ≠ 无泄漏。本套件用内存上限做兜底：
「每次迭代泄漏一份对象」会在几十万次迭代内把 RSS 推到上限，进程失败/无输出。

## 覆盖矩阵（值形态 × 所有权操作）

| 文件 | 覆盖点 |
|---|---|
| `enum_var` | 本地带载荷枚举变量（本体必须被 drop） |
| `enum_match` | `match` 消费枚举 + 字符串载荷 ARC |
| `enum_match_yield` | `match` 载荷绑定作为返回值（借用视图必须物化副本） |
| `struct_container_var` | 含数组字段的结构体变量（本体 + 字段） |
| `struct_string_arg` | 含 string 字段的结构体作为只读实参（栈本体） |
| `generic_struct_var` | 泛型结构体实例（区域所有者）局部变量 |
| `value_struct_arg` | 纯值结构体字面量作为只读实参（栈本体） |
| `value_struct_return` | 值结构体构造/返回/方法调用 |
| `value_struct_i128` | i128 值结构体（堆表示 + 内联描述的匹配） |
| `array_arg` | 数组字面量作为只读实参（调用后释放） |
| `array_string_arg` | 数组字面量含新建字符串（元素 ARC + 本体） |
| `array_temp_len` | 数组字面量作为 `.len()` 接收者 |
| `fixed_array_arg` | 定长数组字面量作为只读实参 |
| `map_var` | 本地 Map 变量 |
| `map_int_key_arg` | 整数键 Map 字面量作为只读实参（键种类不能误判为 string） |
| `forin_literal` | `for x in [..]` 的临时迭代源 |
| `field_move` | 部分字段 `.move()` 后宿主收尾（字段屏蔽 + 本体） |
| `closure_temp` | 闭包字面量作为高阶函数实参（借用后释放） |
| `string_temp_len` | 新建字符串作为 `.len()` 接收者 |

## 失败时怎么查

1. 用 `NSOAR_LEAK_PROOF_DETAIL=1 NSOAR_LEAK_PROOF=report` 构建，看 S8-A
   是否已经报出未闭合令牌；
2. `NSOAR_OWNERSHIP_VERIFY=report NSOAR_OWNERSHIP_DETAIL=1` 看 S7-R1–R4；
3. 用 `--log nir2` / `--log llvm` 看该循环体的分配与释放是否配对；
4. 修复后**先跑四项门禁**（conformance 普通 + ASan、`nsoar std`、go test/vet），
   再跑本套件。

补充（值结构体复制族）：

| 文件 | 覆盖点 |
|---|---|
| `value_struct_copy` | `val q := p`（按值复制到栈槽，不能深克隆堆本体） |
| `value_struct_assign` | `q = p`（赋值复制） |
| `value_struct_param` | `f(p)` 传给会修改参数的被调方（源被 move → 调用点释放堆本体） |
| `value_struct_param_literal` | `f(P{...})` 字面量实参（临时堆本体调用后释放） |
| `value_struct_return_param` | `fn ident(p P):P { r> p }`（返回值堆副本由调用方释放） |
| `value_struct_push` | 有界 push/remove（元素按字段 ARC 复制，不预克隆） |

补充（效果/析构边界）：

| 文件 | 覆盖点 |
|---|---|
| `dropper_move.nsr` | 带用户析构结构体的 move 链（用户 drop 恰好一次 + 本体回收） |
| `match_value_struct.nsr` | match 表达式产出的值结构体（结果槽堆副本） |
| `generic_enum_arg.nsr` | 泛型枚举字面量作为只读实参（临时标签本体） |
| `recursive_field_move.nsr` | 递归 + 形参字段 `.move()`（`consume(c)` 里 `c.name.move()`）：形参被判逃逸 → 调用点克隆；源 arena 节点的字段资源必须释放（修复前 2000 轮漏 255872B + 双重释放 SEGV） |
| `assign_escape_clone.nsr` | 赋值点的区域继承值两条路径：① 右值区域继承调用克隆后必须释放**克隆源的字段**；② 覆盖写入丢弃的旧值（同是区域继承值）必须 `release_desc` 释放字段（soar `CssParseColor` 的 `parts = Fields(...)` 命中；修复前 20 万轮 8MB OOM） |
| `generic_inherited_fn.nsr` | 泛型特化名（`mk_i64`）不被 `IsFuncInherited` 识别 → 特化体按普通函数静态分配、调用方按 callee-region 不释放（soar 的 `Frame<M>` 命中，20k 帧 8MB→20MB） |
| `value_struct_clone_sites.nsr` | 内联值结构体三处多余的 `clone_desc`：数组元素读取、arena 方法返回值赋值、字段赋值（值结构体无 drop → 克隆本体永不回收；修复前 32MB 不够） |
| `inherited_local_struct_return.nsr` | 区域继承函数里的局部结构体字面量 / locally-called arena 值：`val mut s := S{...}; r> s` 被 clone 成静态堆本体但调用方不释放（30 万轮 32MB） |
| `inherited_container_field.nsr` | 区域继承返回的结构体的**容器字段本体**：`dropTypeNeedsRelease` 只判「堆内容」（string/Map/用户析构）→ `[]i64` 字段 NeedDrop=false、注入器整条跳过、扩容逃逸到静态 region 的数据段每轮泄漏（soar StyleTree 节点 ≥17 时 8.9KB/帧） |
| `try_scope_return_container.nsr` | `val a := try_scope { y> x }; r> a` 的返回摘要：结果槽初值是标量占位、真值由 `write` 定值，只沿 ValDecl.Init 回溯会判成 static → 调用方唯一所有者证明失败 → S7 误报泄漏（conformance memory/34） |
| `big_static_chunk_reclaim.nsr` | 静态 region **超大 chunk 归还**：逐级放大的像素类数组（512KB→2.6MB，每个 size class 只出现一次）释放后只挂进 size-class 空闲链 → 既不归还也不复用；且全局静态对象常驻（gStaticLive>0）让整区销毁永不触发。soar GUI 最大化 1920×1040 后恢复原尺寸常驻 31MB（基线 4MB）。修：`allocStatic` 对 >256KB 走独占 chunk（used==cap），`staticReleaseWholeChunk` 整块 `mem.free` 归还（chunk 表项置 nil、head 链摘除） |
| `inherited_temp_arg_release.nsr` | **区域继承调用的返回当内联临时实参**时要释放元素里的堆内容：`textlen(m.view())` 每帧漏全部 ARC 字符串元素（写 `val v := m.view()` 时由 marker 的 release_desc 释放）。`translator_call.go` 只读临时实参收集对「继承调用」此前一律跳过 → 每帧 ~47B，idle 也涨；修复后 40 万轮 5MB 平（修复前撞 8MB 上限） |
| `chan_option_array.nsr` | `chan.recv()!` 的 `Option<[]i64>`（**FrameBody** 本体，在任务帧 stackalloc、无池分配）里 `value` 数组的**本体**必须释放：`dropTypeNeedsRelease` 对纯标量元素数组返回 false → `NeedDrop=false` → 每轮 recv 的数据段没人释放（40 万轮 @8MB `arena 分配失败`）。修：FrameBody 分支同样 `|| dropTypeHasOwnedContainerIn`，并把该 DropType 的 `Pooled` 去掉（栈本体不能 `nsoar_option_free` → ASan bad-free） |
