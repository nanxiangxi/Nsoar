import Init.Guard
import NsoarVer.Core.Theorems

namespace NsoarVer.Tests.Loop

open NsoarVer.Core

/-! # B4：`while` 循环的检查器与 soundness 测试

检查器对 `while` 采用**保守循环不变式**：条件为标量，且循环体检查后
`CState` 原地保持（`checkProgram body = some st` 且 `st' = st`），因此
每轮迭代从同一存活集合/类型约定出发，出口状态就是入口状态。下面覆盖：

* 正例：`alloc / store / while(store) / free`，循环体不改存活集合，
  检查器接受；执行终止且出口堆为空；
* 正例：条件循环（`if` 体）同样被接受；
* 负例：循环体分配新指针或释放存活指针（改变存活集合）⇒ 拒绝；
* 非终止循环：条件恒非零，检查器接受，但燃料耗尽时 `timeout` 而非 `err`。
-/

/-! ## 正例一：循环内写入，循环外分配/释放 -/

/-- `a := alloc 1; mem[a] := 1; while (load a) { mem[a] := 0 }; free a`。
    循环体只写不改变存活集合 ⇒ 检查器按不变式接受；执行时第二轮读到 0 即退出。 -/
def pLoopAlloc : Program := [
  .set 0 (.alloc (.const 1)),
  .store (.var 0) (.const 1),
  .while (.load (.var 0)) [.store (.var 0) (.const 0)],
  .free (.var 0)
]

example : check pLoopAlloc = true := by decide

/-- 循环体不改变 `CState`：循环体检查后回到原状态（不变式的核心）。 -/
example :
    checkProgram { live := [0], scal := [] } [.store (.var 0) (.const 0)] =
      some { live := [0], scal := [] } := by decide

/- 执行确实终止，且退出时堆为空（无泄漏）。 -/
#guard (match run 10 (State.initial (fun _ => 0)) pLoopAlloc with
        | .ok s => (s.heap.size 0).isNone
        | _ => false)

/-- 定理级：任意 fuel 都不会进入 `err`。 -/
example : run 10 (State.initial (fun _ => 0)) pLoopAlloc ≠ .err :=
  (check_sound pLoopAlloc (by decide) (fun _ => 0) 10).1

/-- 定理级：正常退出时堆为空。 -/
example (s' : State) (h : run 10 (State.initial (fun _ => 0)) pLoopAlloc = .ok s') :
    ∀ a, s'.heap.size a = none :=
  (check_sound pLoopAlloc (by decide) (fun _ => 0) 10).2 s' h

/-! ## 正例二：条件循环（`if` 体） -/

/-- `while (load a) { if (load a) {store 0} else {store 0} }`：两分支状态一致，
    循环体检查后 `CState` 原地保持。 -/
def pLoopCond : Program := [
  .set 0 (.alloc (.const 1)),
  .store (.var 0) (.const 1),
  .while (.load (.var 0))
    [.ite (.load (.var 0)) [.store (.var 0) (.const 0)] [.store (.var 0) (.const 0)]],
  .free (.var 0)
]

example : check pLoopCond = true := by decide

#guard (match run 10 (State.initial (fun _ => 0)) pLoopCond with
        | .ok s => (s.heap.size 0).isNone
        | _ => false)

/-! ## 负例：循环体改变存活集合 ⇒ 拒绝 -/

/-- 循环体分配新指针，存活集合改变 ⇒ 检查器拒绝。 -/
def pLoopBadAlloc : Program := [
  .set 0 (.alloc (.const 1)),
  .while (.const 1) [.set 1 (.alloc (.const 1))],
  .free (.var 0)
]

example : check pLoopBadAlloc = false := by decide

/-- 循环体释放存活指针，存活集合改变 ⇒ 检查器拒绝。 -/
def pLoopBadFree : Program := [
  .set 0 (.alloc (.const 1)),
  .while (.const 1) [.free (.var 0)],
  .free (.var 0)
]

example : check pLoopBadFree = false := by decide

/-- 循环条件非标量（指针）⇒ 检查器拒绝。 -/
def pLoopBadCond : Program := [
  .set 0 (.alloc (.const 1)),
  .while (.var 0) [],
  .free (.var 0)
]

example : check pLoopBadCond = false := by decide

/-! ## 非终止：燃料耗尽为 `timeout`（不是 `err`） -/

/-- 条件恒非零、空循环体：检查器接受（体不改状态），但永不终止。 -/
def pLoopForever : Program := [
  .while (.const 1) []
]

example : check pLoopForever = true := by decide

/- 具体求值：燃料耗尽返回 `timeout`。 -/
#guard (match run 5 (State.initial (fun _ => 0)) pLoopForever with
        | .timeout => true
        | _ => false)

/-- 定理级：非终止循环也绝不进入 `err`（只会 `timeout`/`ok`）。 -/
example (gas : Nat) : run gas (State.initial (fun _ => 0)) pLoopForever ≠ .err :=
  (check_sound pLoopForever (by decide) (fun _ => 0) gas).1

end NsoarVer.Tests.Loop
