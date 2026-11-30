import NsoarVer.Backend.EmitX64
import NsoarVer.Proofs.X64Refinement
import NsoarVer.Tests.CoreTests

namespace NsoarVer.Tests

open NsoarVer.Core
open NsoarVer.Backend

/-- 检查通过 ⇒ 栈机与 x86 子集机器都正常结束，x86 堆为空。 -/
example : ∃ (q : AProg) (x' : XState),
    compileProgram pOk = some q ∧
    xrun (lowerProg q)
      (XState.ofAState (AState.ofState (State.initial (fun _ => 0)))) = .ok x' ∧
    (∀ a, x'.heap.size a = none) :=
  x64_safe pOk (by decide) (by decide) (fun _ => 0) 10

/-- 发射器文本与形式化 lowering 的逐条文本一致（定义即一致）。 -/
example : emitAI .add =
    (lowerAI .add).emitFlat := rfl

end NsoarVer.Tests
