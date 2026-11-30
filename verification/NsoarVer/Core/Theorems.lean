import NsoarVer.Core.Soundness

namespace NsoarVer.Core

/-- 主安全检查定理（M0 垂直切片）：
    若 `check p = true`，则从空堆出发的任何执行都不会进入 `err`，
    且一旦正常结束，堆中不再存在任何对象（无泄漏）。 -/
theorem check_sound (p : Program) (hcheck : check p = true)
    (env : Nat → Nat) (gas : Nat) :
    run gas (State.initial env) p ≠ .err ∧
      (∀ s', run gas (State.initial env) p = .ok s' →
        ∀ a, s'.heap.size a = none) := by
  unfold check at hcheck
  split at hcheck
  · rename_i st hprog
    have hlive : st.live = [] := by
      simpa using hcheck
    have hsafe : Safe st (run gas (State.initial env) p) :=
      run_safe gas CState.empty (State.initial env) p st hprog (WF.empty env)
    constructor
    · intro hrun
      exact hsafe.not_err hrun
    · intro s' hrun a
      have hwf : WF st s' := by
        simpa [hrun] using hsafe
      have hempty : ¬ ∃ x, x ∈ st.live ∧ s'.env x = a := by
        rintro ⟨x, hx, _⟩
        rw [hlive] at hx
        simp at hx
      have hnone : ¬ ∃ n, s'.heap.size a = some n := by
        intro hsome
        exact hempty ((hwf.heap_image a).2 hsome)
      cases hsz : s'.heap.size a with
      | none => rfl
      | some n => exact False.elim (hnone ⟨n, hsz⟩)
  · simp at hcheck

/-- 由 `check_sound` 直接得到的无悬垂/无泄漏接口。 -/
theorem check_no_err (p : Program) (hcheck : check p = true)
    (env : Nat → Nat) (gas : Nat) :
    run gas (State.initial env) p ≠ .err :=
  (check_sound p hcheck env gas).1

theorem check_no_leak (p : Program) (hcheck : check p = true)
    (env : Nat → Nat) (gas : Nat) (s' : State)
    (hrun : run gas (State.initial env) p = .ok s') :
    ∀ a, s'.heap.size a = none :=
  (check_sound p hcheck env gas).2 s' hrun

end NsoarVer.Core
