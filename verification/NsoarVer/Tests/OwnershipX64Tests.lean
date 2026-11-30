import NsoarVer.Backend.OwnFnX64
import NsoarVer.Tests.OwnershipBackendTests

namespace NsoarVer.Tests.OwnershipX64

open NsoarVer.Core
open NsoarVer.CoreOwn
open NsoarVer.Backend
open NsoarVer.Tests
open NsoarVer.Tests.OwnershipBackend

/-! # B5c 测试：CoreOwn → FnX64 的所有权 ABI

本文件在 B5b 的 6 组正例（模块定义复用 `Tests/OwnershipBackend`）之上，把
对照层推进到 **x86-64 子集**（`Backend/FnX64` 的 `runFXModule`）。与 B5b 不同，
此处 FX 层结论是**定理级**，由 B5c 的 `Backend/OwnFnX64` 提供：

* `runFXModule_ret_of_runBodyO`：`runModuleO` 正常返回 ⇒ 编译后的 x86 子集同值
  同堆返回；
* `runFXModule_timeout_of_runBodyO`：超时映射；
* `compileOFX_correct` / `compileOFX_safe`：上述组合（同值同堆、出口堆空、
  永不 `err`）。

驱动 `runBodyO_FX` 在 CoreOwn 层直接对 `runFX` 的编译代码做仿真，**不**依赖
CoreFn 检查器（`evalCArgs` 对 `var`/`alloc` 恒成功，故 gas=0 处两端一致），
因此 B5b 指出的「FX 层未覆盖」边界在 B5c 已闭合到 x86-64 子集层。

负例沿用 B5 的 8 组 `checkModuleO = false`（检查器在编译前即拒绝）。
运行结果用 `#guard`；检查器/定理用 `decide`/证明；全程无 `native_decide`。 -/

/-! ## 正例一：owned 分配 → owned 返回 → 调用方释放（返回值 0） -/

example : runFXModule 10 (compileFLModule (compileOModule mOAllocRet)) ≠ .err :=
  (compileOFX_safe (m := mOAllocRet) (gas := 10) (by decide)).1

example {s : State} (h : runModuleO 10 mOAllocRet = .ret 0 s) :
    runFXModule 10 (compileFLModule (compileOModule mOAllocRet)) = .ret 0 s :=
  ((compileOFX_correct (m := mOAllocRet) (gas := 10) (by decide)).1 0 s h).1

example {s : State} (h : runFXModule 10 (compileFLModule (compileOModule mOAllocRet))
    = .ret 0 s) : ∀ a, s.heap.size a = none :=
  (compileOFX_safe (m := mOAllocRet) (gas := 10) (by decide)).2 0 s h

/-! ## 正例二：owned 形参被消费（free），返回值 0 -/

example {s : State} (h : runModuleO 10 mOConsume = .ret 0 s) :
    runFXModule 10 (compileFLModule (compileOModule mOConsume)) = .ret 0 s :=
  ((compileOFX_correct (m := mOConsume) (gas := 10) (by decide)).1 0 s h).1

example : runFXModule 10 (compileFLModule (compileOModule mOConsume)) ≠ .err :=
  (compileOFX_safe (m := mOConsume) (gas := 10) (by decide)).1

/-! ## 正例三：owned 形参作为 owned 返回交回，调用方释放 -/

example {s : State} (h : runModuleO 10 mOIdOwned = .ret 0 s) :
    runFXModule 10 (compileFLModule (compileOModule mOIdOwned)) = .ret 0 s :=
  ((compileOFX_correct (m := mOIdOwned) (gas := 10) (by decide)).1 0 s h).1

example {s : State} (h : runModuleO 10 mOIdOwned = .ret 0 s) :
    ∀ a, s.heap.size a = none :=
  ((compileOFX_correct (m := mOIdOwned) (gas := 10) (by decide)).1 0 s h).2

/-! ## 正例四：borrowed 只读，调用方保留所有权并释放 -/

example {s : State} (h : runModuleO 10 mORead = .ret 0 s) :
    runFXModule 10 (compileFLModule (compileOModule mORead)) = .ret 0 s :=
  ((compileOFX_correct (m := mORead) (gas := 10) (by decide)).1 0 s h).1

example : runFXModule 10 (compileFLModule (compileOModule mORead)) ≠ .err :=
  (compileOFX_safe (m := mORead) (gas := 10) (by decide)).1

/-! ## 正例五：标量参数/返回（返回值 42） -/

#guard runValueO 10 mOAddOne == some 42

#guard (match runFXModule 10 (compileFLModule (compileOModule mOAddOne)) with
        | .ret v _ => v == 42
        | _ => false)

example {s : State} (h : runModuleO 10 mOAddOne = .ret 42 s) :
    runFXModule 10 (compileFLModule (compileOModule mOAddOne)) = .ret 42 s :=
  ((compileOFX_correct (m := mOAddOne) (gas := 10) (by decide)).1 42 s h).1

example {s : State} (h : runModuleO 10 mOAddOne = .ret 42 s) :
    ∀ a, s.heap.size a = none :=
  ((compileOFX_correct (m := mOAddOne) (gas := 10) (by decide)).1 42 s h).2

/-! ## 正例六：非终止循环 ⇒ 三层均 `timeout`（不是 `err`） -/

#guard (match runFXModule 10 (compileFLModule (compileOModule mOForever)) with
        | .timeout => true
        | _ => false)

/-- 定理级（FX）：CoreOwn 超时 ⇒ 编译后 x86 子集超时。 -/
example (h : runModuleO 10 mOForever = .timeout) :
    runFXModule 10 (compileFLModule (compileOModule mOForever)) = .timeout :=
  (compileOFX_correct (m := mOForever) (gas := 10) (by decide)).2.1 h

/-! ## 负例：沿用 B5 检查器负例（编译前即拒绝，故 FX 层不进入） -/

example : checkModuleO mLeakParam = false := by decide
example : checkModuleO mFreeBorrow = false := by decide
example : checkModuleO mMisarg = false := by decide
example : checkModuleO mBadRet = false := by decide
example : checkModuleO mDblFree = false := by decide
example : checkModuleO mLeakReturn = false := by decide
example : checkModuleO mAlias = false := by decide
example : checkModuleO mTransferBorrow = false := by decide

end NsoarVer.Tests.OwnershipX64
