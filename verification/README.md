# Nsoar 机械化验证（Lean 4）— M0

本目录是 Nsoar「编译通过 ⇒ 无悬垂/无泄漏」的**机械化证明工程**，目标是
最终覆盖全语言与全 Lean 后端。当前为 **M0 垂直切片**：已机器验证一个
带拥有型堆令牌的 Core 子集的检查器 soundness；编译器/后端 refinement 与
全语言覆盖在后续里程碑。

## 当前已验证内容（M0-core）

- `NsoarVer/Core/Syntax.lean`：Core 子集语法（标量/指针、表达式、语句、
  结构化分支；`while` 已在检查器/soundness 中支持，见下文 B4）。
- `NsoarVer/Core/Semantics.lean`：词寻址堆模型、小步/大步执行、错误与
  fuel（循环）语义。
- `NsoarVer/Core/Checker.lean`：线性所有权检查器（`live` 指针集合、
  alloc/free/load/store/if，禁止指针别名与未释放）。
- `NsoarVer/Core/WF.lean` + `Preserve.lean`：检查器状态与运行时状态的
  良构关系，以及 alloc/free/store/赋值的保持证明。
- `NsoarVer/Core/Soundness.lean` + `Theorems.lean`：
  - `check_sound`：`check p = true` ⇒ 从空堆出发的任何执行不进入 `err`，
    正常结束时堆中没有任何对象（无泄漏）。
  - `check_no_err` / `check_no_leak`：直接接口。
  - 公理审计：只依赖 Lean 标准公理 `propext`、`Quot.sound`；
    **无 `sorry/admit`、无 `native_decide`**。
- `NsoarVer/Tests/CoreTests.lean`：正例（alloc/store/free、分支）与负例
  （泄漏、UAF、双重释放）；均通过 kernel 检查。

## 构建

需要 WSL Ubuntu（Windows 侧只调用 WSL）。Lean 4.19 工具链在
`verification/工具链/`（通过镜像下载，未安装到系统）。

```bash
wsl.exe -d Ubuntu-24.04 -- bash -c 'bash /mnt/e/Nsoar/verification/scripts/check.sh'
```

`scripts/check.sh` 执行：禁止 sorry/admit、`lake build`、公理审计、
正/负例构建。当前输出：

```
'NsoarVer.Core.check_sound' depends on axioms: [propext, Quot.sound]
OK: M0 Lean 门禁通过
```

## 尚未完成（下一里程碑）

1. **编译器/refinement**：Core → LIR/Asm 的语义保持（当前只有检查器
   soundness，没有生成代码）。
2. **真实 x86-64/ARM64 后端**：形式化 ISA 语义、指令选择、寄存器分配、
   栈帧布局、目标汇编发射。
3. **全语言覆盖**：字符串 ARC、容器、结构体/枚举/泛型、闭包、region/
   arena、错误元组、通道/任务/Shared/全局锁、状态机。
4. **前端 refinement**：Go 前端 elaboration 证书或 Lean 前端。
5. **运行时契约**：`.nsr` 运行时、C/平台桩、分配器、汇编器/链接器 TCB
   账本收敛。
6. **循环**：Core 检查器/soundness 已支持 `while`（保守循环不变式，B4）；
   **FnLIR 与 x86 子集（FnX64）已把 `while` 降为真正的循环节点并证明 fuel
   对齐，B4b 去掉了这两条链上的 `noWhile` 前提**；栈机/LIR（M0.5/M0.6b 的
   `AProg`/`X64` 验证链）仍只覆盖无循环子集（`noWhile` 前提，显式收紧）。

## 重要声明

M0 不是生产交付，也不宣称端到端。它验证了「检查器接受 ⇒ Core 语义安全/
无泄漏」这一核心定理的机械化路径，并建立了 Lean 工程、TCB 审计与 CI
门禁。LLVM/运行时目前不在认证流水线中；认证流水线尚未接入生产构建。

详细设计与里程碑见 `docs/开发流程/形式化验证/`。

## M0.5-core（2026-11-28，已加入）

在 M0-core 之上完成了 **Core → 栈式 LIR 的编译与 refinement 证明**：

- `NsoarVer/Backend/Asm.lean`：结构化栈机（push/pop/add/load/alloc/free/
  store/ifZero），显式操作数栈与堆。
- `NsoarVer/Backend/Compile.lean`：Core 表达式/语句/程序到栈机的编译；
  检查器拒绝的 `while` 也拒绝编译。
- `NsoarVer/Proofs/Refinement.lean`：`runA_append`、
  `compileExpr_correct`（表达式求值与栈机执行对应）。
- `NsoarVer/Proofs/CompilerCorrectness.lean`：
  `compile_correct_all`（指令/程序的 ok 方向语义保持）。
- `NsoarVer/Proofs/EndToEnd.lean`：
  `check_compiles_all`、`no_timeout_all`、`compile_safe`：
  **`check p = true` ⇒ 存在编译结果 q，Core 与栈机都正常结束，
  栈机结束时堆为空**。
- `NsoarVer/Tests/CompilerTests.lean`：带分支的端到端用例。

审计：`compile_safe` 仅依赖 `propext, Quot.sound`；无 sorry。

**仍未完成**：真实 x86-64/ARM64 ISA 语义与文本汇编发射、调用约定、
寄存器分配、运行时/前端 refinement。栈机是 LIR，不是用户最终二进制。

## M0.6a：Lean 发射器 + 原生单 exe demo（2026-11-28）

- `NsoarVer/Backend/EmitX64.lean`：栈式 LIR → Linux x86-64 Intel 语法汇编文本；
- `Main.lean` + `lean_exe nsoarDemo`：Lean 原生可执行发射器；
- `scripts/demo.sh`：`lake build nsoarDemo` → 生成 `.s` → `clang -nostdlib
  -static` → 运行静态单 exe。

实测：demo 生成汇编、clang 静态链接、运行退出码 0。

**这是 M0.6a 原型，发射器不是已验证组件**：bump allocator、`free` 空操作、
仅 Linux x86-64、无输入解析。系统汇编器/链接器与发射器目前列入 TCB；
M0.6b 将形式化 x86-64 子集 ISA 并证明 LIR→ISA 的语义保持。

## M0.6b：x86-64 子集语义 + lowering 证明（2026-11-28）

- `NsoarVer/Backend/X64.lean`：`XReg`、`XI`（push/pop/add/mov/load/store/
  alloc/free 宏）、结构化 `XProg`、`xstep`/`xrun` 语义、`lowerAI`/`lowerProg`；
- `NsoarVer/Proofs/X64Refinement.lean`：
  - `lowerAI_correct`：每条栈机指令的 x86 序列保持栈/槽/堆；
  - `lowerProg_correct`：整个 AProg 的 lowering 保持语义；
  - `x64_safe`：`check p = true` ⇒ 存在 q，x86 子集机器正常结束且堆为空。
- `EmitX64.lean` 的 `emitAI` 现在**定义**为 `(lowerAI ai).emitFlat`：
  发射文本与形式化指令序列一致；`emitXI` 给出逐条 Intel 语法文本。
- 公理审计：`x64_safe` 仍只有 `propext, Quot.sound`。

**仍未形式化**：真实 `jz/jmp` 标签编码与汇编器、alloc/free 宏的 bump
allocator 实现、调用约定/寄存器分配、循环/全语言/运行时。这些是下一步
TCB 缩减目标。

## 全量路线

完整范围、工作分解、并行轨道与估算见
`docs/开发流程/形式化验证/04-全量路线与估算.md`：全 Lean + 全语言 +
运行时 + 多平台约 50–100 人月（4–8 人年），按 M1/M2/... 大批次执行；
不再以子集/demo 通过作为完成声明。

## M1-A 起步：函数/调用（2026-11-28）

- `NsoarVer/Core/Fn.lean`：多函数模块、标量参数/返回、`call`/`ret`、
  大步调用语义（gas 约束递归）、按函数检查器；
- `NsoarVer/Tests/FnTests.lean`：`add1(41)` 检查通过、运行 `some 42`；
- 设计：`docs/开发流程/形式化验证/05-M1-A函数与调用.md`。
- B1（标量函数调用 soundness）、B2（CoreFn→LIR）、B3（LIR→x86 子集
  call/ret）、B4（`while` 循环不变式）、B4b（FnLIR/FnX64 真正的 `while`
  lowering + fuel 对齐，去掉 `noWhile`）、B5（函数所有权契约 owned/borrowed
  参数与返回，独立层 `CoreOwn`）与 B5b（把 `CoreOwn` 接入 FnLIR，证明
  owned/borrowed 参数与返回的 LIR 语义保持；FX 层未覆盖）均已完成。见下节。

### B1 进展：函数帧 WF（2026-11-28）

- `Core/FnWF.lean`：帧感知良构关系（live 地址 ≥ floor，调用方对象可在
  堆中），以及 `calleeEntry`/`setScalar`/`freeVar`/`storeHeap`/`setAlloc`
  的保持证明；
- 下一步：基指令 exec 的 FnWF 保持、`checkModule_sound`、负例测试。

### B1 进展：基指令 soundness

- `Core/FnBaseSoundness.lean`：`checkExpr_eval_fn`、`base_safe_all`、
  `exec_safe_fn`/`run_safe_fn`；FnWF 下基指令不 err 且保持 WF；
- 公理仅 `propext, Quot.sound`；下一步 `runBody` 调用 soundness。

### B1 完成：标量函数调用 soundness（2026-11-28）

- `Core/FnSoundness.lean`：`evalArgs_sound`、`base_low_all`（低堆保持）、
  `FnWF.callRestore`（调用方 WF 恢复）、`runBody_safe`（两级强归纳：
  gas/sizeOf prog）、`checkModule_sound`、`checkModule_ret_no_leak`；
- 检查器收紧：函数体必须以 `.ret` 结束，`params.Nodup`、`result ∉ params`，
  出口 live 为空；集合运算可计算以支持 `decide`；
- 定理：`checkModule m = true ⇒ runModule gas m ≠ .err`；正常返回时堆为空，
  返回值来自 `mainResult`；递归由燃料约束为 timeout（不是 err）；
- `Tests/FnTests.lean`：add1/互相调用/递归正例，错误实参、缺失函数、
  被调函数未通过检查、泄漏、空体/无返回/重复形参等负例；
  运行值用 `#guard`（`runBody` 是良基递归，内核 `decide` 不能归约）；
- 公理仅 `propext, Quot.sound`；`check.sh` 全绿；
- **仍未完成**：B2 CoreFn→LIR call/ret/frame 与 refinement、B3 x86 调用约定、
  递归终止性（当前只证不 err/timeout）、所有权参数/返回、while 不变式。

### B2 完成：CoreFn → 显式调用栈/帧 LIR（2026-11-28）

- `Backend/FnLIR.lean`：带**显式调用栈**的栈式 LIR：
  - `FLInstr.base/call/ret`、`FLFun { name, params, body }`、
    `FLProg { funs, main, mainResult }`；
  - `FLState { heap, cur : Frame, stack : List Frame }`：调用方帧显式压栈，
    不再依赖宿主递归栈；
  - `runFL` 与 `CoreFn.runBody` **相同的 gas 规则**（调用消耗 1，循环按
    Core `exec`）；`runFLModule` 从初始状态执行 `main`，用 `mainResult`
    槽取值；
  - `compileFInstr`/`compileFun`/`compileModule`：纯一一映射 + 函数表重排，
    无未证明优化；不改动 `Backend.Asm`/`Compile`/`X64`（M0.5/M0.6b 不受影响）。
- 证明（无 sorry，公理仅 `propext, Quot.sound`）：
  - `runFL_sim`（+ `runFL_sim_aux`）：两级强归纳（外层 gas、内层
    `sizeOf body`），`OutcomeMatch` 记录返回值/堆/当前帧/调用栈一致；
  - `runFLModule_ret`：`runModule gas m = .ret v s ⇒
    runFLModule gas (compileModule m) = .ret v s`（同值同堆）；
  - `runFLModule_timeout`：超时映射；`runFLModule_no_err`：永不为 `.err`；
  - `runFLModule_no_leak`：正常返回出口堆为空（无泄漏）；
  - `compileModule_correct` / `compileModule_safe`：把上述组合成 B2 主定理。
- `Tests/FnLIRTests.lean`：`runFLModule` 对 add1→42、互调→7、递归→timeout；
  错实参模块被拒绝；定理级返回值/堆对应与超时映射。
- **仍未完成**：B3（LIR→x86 call/ret/栈帧、调用约定、寄存器分配）、
  递归终止性、所有权参数/返回、while 不变式。**不**宣称 M1-A 完成。

### B3 完成：FnLIR → 带 call/ret/栈帧的 x86-64 子集（2026-11-28）

- `Backend/FnX64.lean`：在 B2 的 `FLProg` 之上增加**显式调用栈/帧**的
  x86 子集：
  - `FXFrame { slots, stack, dst }`（调用方返回槽/操作数栈/目标槽）、
    `FXState { regs, stack, slots, frames, heap }`；
  - `FXCode.block/call/ret/trap`：`block` 是已验证的 `lowerProg` 宏块
    （表达式/基指令复用 M0.5/M0.6b 的 `compileInstr`+`lowerProg`）；
    `call` 从操作数栈弹出实参、绑定到新帧、压入调用方帧并执行被调体，
    `ret` 从操作数栈顶返回；`trap` 为检查失败不可达路径；
  - `runFX` 与 `runFL` **相同的 gas 规则**（调用消耗 1，循环按 Core
    `exec`）；`runFXModule` 与 `runFLModule` 一样以 `mainResult` 槽取值。
- **ABI**：统一栈传参的简化 SysV 子集——实参按值在操作数栈上、被调按位置
  读取，返回值经操作数栈/`ret` 传回。避免了寄存器分配证明，但保留真实的
  `call`/`ret`、帧链与调用栈结构；真实寄存器 ABI（rdi/rsi/…/rax）尚未形式化。
- 证明（无 sorry，公理仅 `propext, Quot.sound`）：
  - `runFX_sim`（+ `runFX_sim_aux`）：以 gas 强归纳 + 函数体 `sizeOf`
    双秩，`FXMatch` 记录返回值/堆/当前槽/操作数栈/帧链一致；
  - `runFXModule_ret`：B2 正常返回 ⇒ 编译后 x86 子集同值同堆返回；
  - `runFXModule_timeout`：超时映射；`runFXModule_no_err`：永不为 `.err`；
  - `runFXModule_no_leak`：正常返回出口堆为空（无泄漏）；
  - `compileFL_correct` / `compileFL_safe`：把上述组合成 B3 主定理。
- `Tests/FnX64Tests.lean`：add1→42、互调→7、递归→timeout；错实参模块被
  拒绝；定理级返回值/堆对应与超时映射。
- **仍未完成**：真实寄存器调用约定/寄存器分配、递归终止性（只证不
  err/timeout）、所有权参数/返回、`while` 不变式。B3 完成不等于 M1-A
  完成，也**不**宣称端到端认证。

### B4 完成：`while` 循环不变式（2026-11-28）

- `Core/Checker.lean`：`while` 规则要求条件为 `i64`，且循环体检查后
  `CState` **原地保持**（`st' = st`）——保守循环不变式，只接受不改变所有权
  状态的循环体；分配新指针/释放存活指针/条件非标量均拒绝。
- `Core/Semantics.lean`：`exec_while_eq`（`while` 一步展开方程，规避
  `simp [exec]` 在良基递归分支的无限展开）。
- `Core/Soundness.lean`：`while_safe_aux`（gas 强归纳）+ `safe_all` 的
  `while` 分支；`Core/FnBaseSoundness.lean`、`Core/FnSoundness.lean` 同步
  增加 `while` 分支，`checkModule_sound` 覆盖含循环函数体。`check_sound`
  签名不变（`Safe` 允许 timeout）。
- **后端：无循环子集**（B4 时）：栈机/LIR/x86 子集把 `while` 编译为 `trap`，
  故后端定理加显式**无循环前提** `noWhile`/`noWhileModule`
  （`Core/Checker.lean`、`Core/Fn.lean`、`Proofs/EndToEnd.lean`、
  `Proofs/X64Refinement.lean`、`Backend/FnX64.lean`）。这是显式的假设
  收紧，不是放行未证明循环。**B4b 已去掉 FnLIR/FnX64 链上的该前提**（见
  下一节）；M0.5/M0.6b 的 `AProg`/`X64` 验证链仍保留 `noWhile`。
- `Tests/LoopTests.lean`：循环分配/写/释放、条件循环、体内改变存活集合
  被拒、条件非标量被拒、非终止循环 `timeout` 不 `err`；公理仅
  `propext, Quot.sound`；`check.sh` 全绿；Go `go test`/`go vet` 绿、生产
  代码零改动。详见 `docs/开发流程/形式化验证/05-M1-A函数与调用.md` §13。
- **仍未完成**：含 `while` 的 `AProg`/`X64`（M0.6b）链 lowering（FnLIR /
  FnX64 链已由 B4b 完成）、递归终止性、真实寄存器 ABI、真实运行时。B4 完成
  **不**等于 M1-A 完成。

### B4b 完成：FnLIR / FnX64 的 `while` lowering + fuel 对齐（2026-11-28）

把 `while` 从「后端只 trap」推进到**真正的循环节点 + 语义保持证明**，并
去掉 B2/B3 两条 Fn 链上的 `noWhile` 前提（`AProg`/`X64` 的 M0.5/M0.6b
链仍保留 `noWhile`，见上）。

- `Backend/FnLIR.lean`：`runFL` 的 `base` 步仍交给 Core `exec`，故 `while`
  语义**天然等于** Core（`runFL_sim` 不依赖无循环前提）。
- `Backend/FnX64.lean`：新增 `FXCode.wloop`/`wloopBody` 循环节点与其
  `runFX` 语义，`compileFLBody` 把 `while` 编成 `wloop`；证明用
  `RMatch`（任意 Core 程序，含 `while`/`ite`）与 `SMatch`（`while` 主体）
  两条互递归的「匹配」谓词：
  - `r_sim`：对 `sizeOf prog` 强归纳，原子指令用无循环宏块、`ite` 用
    `ifZero`、`while` 用 `wloopBody` 并调用**同尺寸**的 `s_sim`；
  - `s_sim`：对 `while` 主体用燃料强归纳 + 回退到 `r_sim`；
  - `body_sim_all (P) : ∀ N, RSch P N ∧ SSch P N`：用 `Nat.strongRecOn`
    一次给出二者（`ih` 同时提供 `r_sim`/`s_sim` 所需前提）。
- 去前提：`runFX_sim_aux` 的 `base i` 分支改用 `R([i], 续体)` 统一覆盖
  原子/`ite`/`while` 三种结果（ok/err/timeout）；`runFX_sim`、
  `runFX_sim_initial`、`runFXModule_*`、`compileFL_correct`、
  `compileFL_safe` 全部删去 `hcheckNW`/`hnw` 参数。`body_sim_all` 同时
  提供了 B2/B3 链所需的 `while` 覆盖。
- `Tests/WhileBackendTests.lean`：含 `while` 的**模块**在三层
  （`runModule` / `runFLModule` / `runFXModule`）结果一致——循环内写且
  循环外 alloc/store/free（返回 7）、条件循环 `ite` 体（返回 9）、非终止
  循环 `timeout`、函数体内含循环并由 `call` 调用（`timeout`）；检查用
  `decide`、运行结果用 `#guard`、定理用 `compileModule_correct` /
  `compileFL_correct` / `compileFL_safe`。无 `native_decide`。
- 公理审计新增 `s_sim`/`r_sim`/`body_sim_all`，均只依赖
  `propext, Quot.sound`；`check.sh` 全绿；Go `go test`/`go vet` 绿、生产
  代码零改动。详见 `docs/开发流程/形式化验证/05-M1-A函数与调用.md` §14。
- **仍未完成**：`AProg`/`X64`（M0.6b）链的 `while` lowering、递归终止性、
  真实寄存器 ABI、真实运行时。**B4b 完成不等于 M1-A 完成，也不宣称端到端。**

### B5 完成：函数所有权契约（owned/borrowed 参数与返回，2026-11-28）

在独立语义层 `NsoarVer.CoreOwn` 中把函数签名从「只有标量」扩展到**跨函数
边界的指针所有权契约**，并端到端证明检查器 soundness 与无泄漏。

- `Core/OwnFn.lean`：`PMode`（`ownedPtr`/`borrowPtr`/`scalar`）、`RMode`
  （`ownedPtr`/`scalar`）、`Param`/`CArg`/`OInstr`/`OFun`/`OModule`；语义
  `runBodyO`/`runModuleO`（沿用 Core 堆与 gas）。
- `Core/OwnFnWF.lean`：`OwnWF keep c s`（owned 各持互异存活对象（不在
  `keep`）、borrow 只读指向 `keep`、所有存活非 `keep` 对象被 owned 覆盖、
  地址 `< heap.next`）；`releaseOwned`/`allocToKeep` 保持引理。
- `Core/OwnFnCheck.lean` + `OwnFnEntry`：静态检查器 `OState`（owned/borrow/
  scal 三类变量）、`checkCArg`/`checkCArgs`（owned 实参转移、borrow 保留、
  指针实参无别名）、`checkCallO`（结果按 `retMode` 入 owned/scal）、
  `checkRetO`（ownedPtr 返回需拥有值）、`checkFBodyO`（出口 owned 为空、
  borrow 不释放不转移）、`checkModuleO`。
- `Core/OwnFnArgs.lean`：实参求值/长度/堆保持。
- `Core/OwnFnSoundness.lean`：被调入口 `calleeEntryO` 与检查器 spec 引理。
- `Core/OwnFnCall.lean`：`callerRestoreOwned`/`callerRestoreScalar`（调用方
  WF 恢复：ownedPtr 返回值成为调用方 owned，scalar 入 scal，其余对象被
  被调方保持）、`runBodyO_safe`（gas×sizeOf 两级强归纳）、
  `checkModuleO_sound`（不 err/无双重释放）、`checkModuleO_ret_no_leak`
  （正常返回出口堆为空）。
- `Tests/OwnershipTests.lean`：4 组正例（分配后 owned 返回并释放、owned
  形参消费、borrow 只读调用方保留、owned 形参交还）+ 8 组负例（owned 未
  消费、释放 borrow、owned 收标量、owned 返回无常量、双重释放、owned 返回
  泄漏、同一 owned 别名、borrow 非法转移）；全部 `decide`，无 `native_decide`。
- 公理审计：`calleeEntryO`/`callerRestoreOwned`/`callerRestoreScalar`/
  `runBodyO_safe`/`checkModuleO_sound`/`checkModuleO_ret_no_leak` 均仅依赖
  `propext, Quot.sound`（`by_cases` 只用可判定命题，避免 `Classical.choice`）；
  `check.sh` 全绿；Go `go test`/`go vet` 绿、生产代码零改动。
- **覆盖边界（必须明示）**：`CoreOwn` 是独立语义层，**未**接入
  `CoreFn → FnLIR → FnX64` 编译链，因此 **owned/borrowed 参数的 LIR/x86-64
  ABI 未被证明**；跨后端所有权 ABI 列入后续。B5 完成**不**等于 M1-A 完成，
  也**不**宣称端到端认证。详见 `docs/开发流程/形式化验证/05-M1-A函数与调用.md`
  §15。


### B5b 完成：CoreOwn → FnLIR 的所有权 ABI（2026-11-28）

把 B5 的独立所有权层接入 B2 的栈式 LIR，证明 **owned/borrowed 参数与 owned
返回在 LIR 上语义保持**。

- `Backend/OwnLIR.lean`：
  - **擦除** `eraseOModule : OModule → CoreFn.Module`：`CArg.var x ↦ Expr.var x`、
    `CArg.alloc k ↦ Expr.alloc (.const k)`、`Param.name` 组成形参表；`PMode`/
    `RMode` 是静态契约，运行时删除；
  - **编译** `compileOModule m := compileModule (eraseOModule m) : FLProg`，
    复用 B2 的 `compileModule`/`runFL`/`runFLModule`；
  - **语义擦除** `runBodyO_erase`/`runModuleO_erase`：`runBodyO` 与擦除后的
    CoreFn `runBody` 完全一致（gas×`sizeOf` 两级强归纳；`evalCArgs` 与
    `evalArgs`、`lookupFunO` 与 `lookupFun` 的对应是显式引理）；
  - **主定理** `compileO_correct`：`checkModuleO m = true` 且
    `runModuleO gas m = .ret v s` ⇒ `runFLModule gas (compileOModule m) = .ret v s`
    （同值、同堆），出口堆为空；`timeout` 映射一致；永不 `err`；
  - **安全性** `compileO_safe`：检查通过 ⇒ LIR 不 `err`，正常返回堆空。
- `Tests/OwnershipBackendTests.lean`：6 组正例（owned 分配返回并由调用方释放、
  owned 形参消费、owned 形参交还、borrow 只读、标量调用、非终止循环超时）
  同时对照三层——`runModuleO` / `runFLModule (compileOModule ·)`（已证）/
  `runFXModule (compileFLModule (compileOModule ·))`（仅具体 `#guard` 求值）；
  负例沿用 B5 的 8 组 `checkModuleO = false`。无 `native_decide`。
- 公理审计：`runBodyO_erase`/`compileO_correct`/`compileO_safe` 等仅依赖
  `propext, Quot.sound`；`check.sh` 全绿（含新增测试）；Go `go test`/`go vet`
  绿、生产代码零改动。
- **覆盖边界（必须明示）**：B5b 只证到 **LIR**。`FnX64` 的 `runFX_sim` 把源层
  写死为 `Module`+`checkFBody`+`FnWF`，其结构化 lowering 证明依赖 CoreFn
  检查器；推广到 `OModule`+`checkFBodyO`+`OwnWF` 尚未完成，因此
  **x86-64 子集层的所有权 ABI 未被证明**（测试中的 FX 结果是具体求值，不是
  定理）。B5b **不**等于 M1-A 完成，也**不**宣称端到端认证。详见
  `docs/开发流程/形式化验证/05-M1-A函数与调用.md` §16。


### B5c 完成：CoreOwn → FnX64（x86-64 子集）的所有权 ABI（2026-11-28）

把 B5b 的 CoreOwn → FnLIR 组合推进到 FnX64，证明 **owned/borrowed 参数与
owned 返回在 x86-64 子集上语义保持**（同值、同堆的返回值；超时映射；
检查通过则不 `err`、不泄漏）。采用**擦除 + 组合**，不重做 `r_sim`/`s_sim`
的 O 版本。

- **checker 擦除不可行（精确边界）**：`checker_erasure_fails` 给出反例
  `badOModule`——`checkModuleO m = true` 但 `checkModule (eraseOModule m) = false`
  （`CoreFn.checkFun` 把指针形参并入标量集合，任何 `free/store/load` 被拒）。
  因此**不**把「擦除后 CoreFn 检查器通过」当作 B3 的前提；不依赖它的证明
  路径（无未证明放行）。
- `Backend/OwnFnX64.lean`：
  - **去检查器的核心 lowering 模拟** `r_simX`/`s_simX`/`bodyX_all`：Core
    `run` 的任意结果（ok/err/timeout）被 `compileBodyCode` 在 x86 子集精确
    复现，不需要检查器/`FnWF`（`RMatch` 把 `.err↔.err`、`.timeout↔.timeout`
    视为成功）；复用 B4b 的结构化 lowering 引理。
  - **CoreOwn 层检查器无关驱动** `runBodyO_FX`：`runBodyO` 与
    `runFX (compileFLModule (compileOModule m))` 逐指令对应（`OFXMatch`：
    返回值/堆/槽/操作数栈/帧链一致）。`call` 的实参 `evalCArgs` 对
    `var/alloc` **恒成功**，故两端在 `gas = 0` 处一致——这正是不走通用
    FL→FX 路线（那里实参可能 `err`，`compileFLBody` 先算实参、`runFL` 先
    判 `gas = 0`，导致 `gas = 0` 时 timeout/err 次序不同）的原因。
  - **主定理** `compileOFX_correct`：`checkModuleO m = true` 且
    `runModuleO gas m = .ret v s` ⇒
    `runFXModule gas (compileFLModule (compileOModule m)) = .ret v s`（同值同堆），
    出口堆为空；`timeout` 映射一致；永不 `err`。
  - **安全性** `compileOFX_safe`：检查通过 ⇒ x86 子集不 `err`，正常返回堆空。
- `Tests/OwnershipX64Tests.lean`：复用 B5b 的 6 组正例模块，在 **FX 层**给出
  定理级断言（`compileOFX_correct`/`compileOFX_safe`：同值同堆、不 `err`、
  出口堆空、超时映射）＋ `#guard` 具体求值；负例沿用 B5 的 8 组
  `checkModuleO = false`。无 `native_decide`。
- 公理审计：`runBodyO_FX`/`runFXModule_ret_of_runBodyO`/
  `runFXModule_timeout_of_runBodyO`/`runFXModule_compileO_no_err`/
  `runFXModule_compileO_no_leak`/`compileOFX_correct`/`compileOFX_safe` 均仅依赖
  `propext, Quot.sound`；`check.sh` 全绿；Go `go test`/`go vet` 绿、生产代码
  零改动。
- **覆盖边界（必须明示）**：仍只覆盖 x86-64 **子集**（栈传参的简化 ABI，
  **非**真实寄存器调用约定 rdi/rsi/…/rax），递归只证不 `err/timeout`
  （**不**证终止性）。B5c **不**等于 M1-A 完成，也**不**宣称端到端认证。
  详见 `docs/开发流程/形式化验证/05-M1-A函数与调用.md` §17。



## B6 进度：拥有型动态数组（Core 层）

- `Core/ArrFn.lean` / `ArrFnWF.lean` / `ArrFnPreserve.lean` / `ArrFnSteps.lean` / `ArrFnSoundness.lean`；
- `stepA_safe`、`runProgA_safe`、`checkModuleA_sound`（不 err、无泄漏；公理仅 propext/Quot.sound）；
- `Tests/ArrayTests.lean` 正/负例；
- 边界：自包含 Core 层，未接入 FnLIR/FnX64；元素仅 ptr；无函数/循环/字符串/Map。

## B6b 进展：数组层的函数调用（2026-11-28）

- `Core/ArrFnCall.lean`：在 B6 数组层上增加函数调用：
  - 函数参数与返回值均为标量；数组只作为函数**内部**资源申请/使用/释放；
  - 被调函数在独立的新堆 `initA` 上运行，因此调用方数组/对象不被被调看见，
    调用方堆在标量调用后完全不变；
  - 第二阶段加入 **空数组返回**：`AFun.retArray = true` 时，函数必须返回一个
    静态长度 0 的拥有型数组；调用方用 `c.addArray x` 接收，语义上在调用方堆
    新分配一个空数组（不共享被调堆）。非空数组返回当前被检查器拒绝。
- 定理：`runProgAC_safe`、`checkModuleAC_sound`（检查通过 ⇒ 正常返回的调用方
  堆无对象/数组泄漏；公理仅 `propext, Quot.sound`）。
- 测试 `Tests/ArrFnCallTests.lean`：标量函数、函数内数组、递归超时、空数组工厂、
  非空数组返回拒绝、泄漏/双重释放/结果变量冲突/缺函数/实参个数错误。
- **覆盖边界**：仍**没有** owned 数组参数、非空数组返回、数组函数后端
  lowering；数组函数体不含循环（循环留给 B6c）。**不**宣称 M1-B 或 M1 完成。

## B7 进展：字符串 ARC（2026-11-28）

- `Core/StrFn.lean` / `StrFnWF.lean` / `StrFnSteps.lean`：自包含字符串层：
  - 指令 `newStr`/`dupStr`（retain）/`releaseStr`（drop）/`cloneStr`（按值复制）/
    `concatStr`/`strEq`（内容比较）/`strIsEmpty`/`repeatStr`（按值重复）/`strLen`/`strGet`/`scalSet`；
  - 堆对象 `SObj { rc, bytes }`，`releaseStr` 在 rc 归零时回收；
  - 检查器按**逐引用**跟踪 `live` 变量：`dupStr` 新增一个 live 引用，
    `releaseStr` 消耗一个；出口 `live = []`，因此所有引用恰好释放一次；
  - `slen` 静态长度用于 `strGet` 无越界证明，`concatStr` 长度为两段之和。
- 定理：`stepS_safe`、`runProgS_safe`、`checkModuleS_sound`（检查通过 ⇒
  正常运行、出口堆无字符串对象；公理仅 `propext, Quot.sound`）。
- 测试 `Tests/StrTests.lean`：new/dup/len/get/concat/release 正例，clone 按值
  复制、strEq 相等/不等、strIsEmpty 空/非空、repeatStr 长度 n*len，泄漏、双重释放、释放后使用、
  覆盖 live 引用、越界、对已释放引用 retain/clone/eq/isEmpty 均被拒绝。
- **覆盖边界**：字符串层是自包含 Core 层；不含函数调用/结构体/Map/循环/
  后端 lowering；**不**宣称 M1-B 或 M1 完成。
