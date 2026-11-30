import NsoarVer.Tests.FnLIRTests
import NsoarVer.Backend.FnX64

namespace NsoarVer.Tests.FnX64

open NsoarVer.Core
open NsoarVer.CoreFn
open NsoarVer.Backend
open NsoarVer.Tests

/-! # B3 测试：B2 的 FnLIR → 带 call/ret/调用栈/帧的 x86-64 子集

`runFX`/`runFXModule` 与 `runFLModule` 一样用良基递归定义，内核 `decide`
无法归约，因此运行结果用 `#guard`（编译期执行求值器）校验；检查与定理
仍用 `decide`/定理证明。复用 `FnTests` 的模块验证编译后的 x86 子集与
Core 一致（同一返回值、同一堆、超时映射、不 err）。 -/

/-! ## 正例：单函数 add1(41) = 42 -/

#guard (match runFXModule 10 (compileFLModule (compileModule m1)) with
        | .ret v _ => v == 42
        | _ => false)

/-- 定理级：检查通过 ⇒ 编译后的 x86 子集不进入 err。 -/
example : runFXModule 10 (compileFLModule (compileModule m1)) ≠ .err :=
  (compileFL_safe (m := m1) (gas := 10) (by decide)).1

/-! ## 正例：函数间调用 f→g，结果 7 -/

#guard (match runFXModule 10 (compileFLModule (compileModule mMutual)) with
        | .ret v _ => v == 7
        | _ => false)

example : runFXModule 10 (compileFLModule (compileModule mMutual)) ≠ .err :=
  (compileFL_safe (m := mMutual) (gas := 10) (by decide)).1

/-! ## 正例：递归在燃料耗尽时 timeout（不是 err） -/

#guard (match runFXModule 10 (compileFLModule (compileModule mRec)) with
        | .timeout => true
        | _ => false)

example : runFXModule 10 (compileFLModule (compileModule mRec)) ≠ .err :=
  (compileFL_safe (m := mRec) (gas := 10) (by decide)).1

/-! ## 负例：检查器拒绝的模块 -/

example : checkModule mBadArity = false := by decide

example : ¬ (checkModule mBadArity = true) := by decide

/-! ## 返回值/堆对应（定理级） -/

/-- 对任意正常返回的 Core 结果，编译后的 x86 子集返回相同值、相同状态。 -/
example (s : State) (h : runModule 10 m1 = .ret 42 s) :
    runFXModule 10 (compileFLModule (compileModule m1)) = .ret 42 s :=
  ((compileFL_correct (m := m1) (gas := 10) (by decide)).1 42 s h).1

/-- 且出口堆为空（无泄漏）。 -/
example (s : State) (h : runModule 10 m1 = .ret 42 s) :
    ∀ a, s.heap.size a = none :=
  ((compileFL_correct (m := m1) (gas := 10) (by decide)).1 42 s h).2

/-- 超时映射：Core 超时 ⇒ 编译后的 x86 子集超时。 -/
example (h : runModule 10 mRec = .timeout) :
    runFXModule 10 (compileFLModule (compileModule mRec)) = .timeout :=
  (compileFL_correct (m := mRec) (gas := 10) (by decide)).2.1 h

end NsoarVer.Tests.FnX64
