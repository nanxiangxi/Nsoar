import NsoarVer.Tests.FnTests
import NsoarVer.Backend.FnLIR

namespace NsoarVer.Tests.FnLIR

open NsoarVer.Core
open NsoarVer.CoreFn
open NsoarVer.Backend
open NsoarVer.Tests

/-! # B2 测试：CoreFn → 带调用栈/帧的 LIR

`runFLModule` 与 `runBody` 一样用良基递归定义，内核 `decide` 无法归约，
因此运行结果用 `#guard`（编译期执行求值器）校验；编译与检查仍用
`decide`/定理证明。这里复用 `FnTests` 的模块，验证编译后的 LIR 行为与
Core 一致。 -/

/-! ## 正例：单函数 add1(41) = 42 -/

/- 编译后的 LIR 从初始状态跑出同样的返回值 42。 -/
#guard (match runFLModule 10 (compileModule m1) with
        | .ret v _ => v == 42
        | _ => false)

/-- 定理级：检查通过 ⇒ 编译后的 LIR 不进入 err。 -/
example : runFLModule 10 (compileModule m1) ≠ .err :=
  (compileModule_safe (m := m1) (gas := 10) (by decide)).1

/-! ## 正例：函数间调用 f→g，结果 7 -/

#guard (match runFLModule 10 (compileModule mMutual) with
        | .ret v _ => v == 7
        | _ => false)

example : runFLModule 10 (compileModule mMutual) ≠ .err :=
  (compileModule_safe (m := mMutual) (gas := 10) (by decide)).1

/-! ## 正例：递归在燃料耗尽时 timeout（不是 err） -/

#guard (match runFLModule 10 (compileModule mRec) with
        | .timeout => true
        | _ => false)

example : runFLModule 10 (compileModule mRec) ≠ .err :=
  (compileModule_safe (m := mRec) (gas := 10) (by decide)).1

/-! ## 负例：检查器拒绝的模块

编译仍可进行（`compileModule` 是纯语法映射），但不再有安全保证；
对错误实参数目的模块，`checkModule` 为 `false`。 -/
example : checkModule mBadArity = false := by decide

/-- 对未通过检查的模块，`compileModule_safe` 的前提不成立。 -/
example : ¬ (checkModule mBadArity = true) := by decide

/-! ## 返回值/堆对应（定理级） -/

/-- 对任意正常返回的 Core 结果，编译后的 LIR 返回相同值、相同状态。 -/
example (s : State) (h : runModule 10 m1 = .ret 42 s) :
    runFLModule 10 (compileModule m1) = .ret 42 s :=
  ((compileModule_correct (m := m1) (gas := 10) (by decide)).1 42 s h).1

/-- 且出口堆为空（无泄漏）。 -/
example (s : State) (h : runModule 10 m1 = .ret 42 s) :
    ∀ a, s.heap.size a = none :=
  ((compileModule_correct (m := m1) (gas := 10) (by decide)).1 42 s h).2

/-- 超时映射：Core 超时 ⇒ LIR 超时。 -/
example (h : runModule 10 mRec = .timeout) :
    runFLModule 10 (compileModule mRec) = .timeout :=
  (compileModule_correct (m := mRec) (gas := 10) (by decide)).2.1 h

end NsoarVer.Tests.FnLIR
