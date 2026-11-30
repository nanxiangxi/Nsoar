import NsoarVer.Proofs.EndToEnd
import NsoarVer.Tests.CoreTests

namespace NsoarVer.Tests

open NsoarVer.Core
open NsoarVer.Backend

/-- 带分支的程序：检查通过，编译后语义与 Core 一致且无泄漏。 -/
def pIf : Program := [
  .set 0 (.alloc (.const 1)),
  .ite (.const 1)
    [.store (.var 0) (.const 7)]
    [.store (.var 0) (.const 8)],
  .free (.var 0)
]

example : check pIf = true := by decide

example : ∃ (q : AProg) (s' : State),
    compileProgram pIf = some q ∧
    run 10 (State.initial (fun _ => 0)) pIf = .ok s' ∧
    runA q (AState.ofState (State.initial (fun _ => 0))) = .ok (AState.ofState s') ∧
    (∀ a, s'.heap.size a = none) :=
  compile_safe pIf (by decide) (by decide) (fun _ => 0) 10

/-- 端到端编译安全性：pOk 的编译结果不会 err。 -/
example : ∃ (q : AProg) (s' : State),
    compileProgram pOk = some q ∧
    runA q (AState.ofState (State.initial (fun _ => 0))) = .ok (AState.ofState s') := by
  obtain ⟨q, s', hq, hrun, hcorr, _⟩ := compile_safe pOk (by decide) (by decide) (fun _ => 0) 10
  exact ⟨q, s', hq, hcorr⟩

end NsoarVer.Tests
