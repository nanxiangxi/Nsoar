import NsoarVer.Core.Theorems

namespace NsoarVer.Tests

open NsoarVer.Core

/-- 正例：分配、写入、释放，出口无存活指针。 -/
def pOk : Program := [
  .set 0 (.alloc (.const 2)),
  .store (.var 0) (.const 42),
  .free (.var 0)
]

example : check pOk = true := by decide

/-- 负例：分配后不释放（泄漏）。 -/
def pLeak : Program := [
  .set 0 (.alloc (.const 1))
]

example : check pLeak = false := by decide

/-- 负例：释放后再写入（use-after-free）。 -/
def pUaf : Program := [
  .set 0 (.alloc (.const 1)),
  .free (.var 0),
  .store (.var 0) (.const 7)
]

example : check pUaf = false := by decide

/-- 负例：双重释放。 -/
def pDoubleFree : Program := [
  .set 0 (.alloc (.const 1)),
  .free (.var 0),
  .free (.var 0)
]

example : check pDoubleFree = false := by decide

/-- 正例：两个分支都释放，汇合状态一致。 -/
def pBranch : Program := [
  .set 0 (.alloc (.const 1)),
  .ite (.const 1) [.free (.var 0)] [.free (.var 0)]
]

example : check pBranch = true := by decide

/-- 由主定理得到的执行安全性（任何 fuel 都不会进入 err）。 -/
example : run 10 (State.initial (fun _ => 0)) pOk ≠ .err :=
  check_no_err pOk (by decide) (fun _ => 0) 10

/-- 主定理的无泄漏结论。 -/
example (s' : State) (h : run 10 (State.initial (fun _ => 0)) pOk = .ok s') :
    ∀ a, s'.heap.size a = none :=
  check_no_leak pOk (by decide) (fun _ => 0) 10 s' h

end NsoarVer.Tests
