import NsoarVer.Proofs.Refinement

namespace NsoarVer.Backend

open NsoarVer.Core

/-- 编译正确性（ok 方向）：若 Core 执行正常结束，栈机程序产生对应状态。
    用语法尺寸强归纳同时覆盖指令与程序（ite 会递归到子程序）。 -/
theorem compile_correct_all (n : Nat) :
    (∀ (i : Instr) (qi : AProg),
        sizeOf i ≤ n → compileInstr i = some qi →
        ∀ (gas : Nat) (s s' : State),
          exec gas s i = .ok s' →
          runA qi (AState.ofState s) = .ok (AState.ofState s')) ∧
    (∀ (p : Program) (qp : AProg),
        sizeOf p ≤ n → compileProgram p = some qp →
        ∀ (gas : Nat) (s s' : State),
          run gas s p = .ok s' →
          runA qp (AState.ofState s) = .ok (AState.ofState s')) := by
  induction n using Nat.strongRecOn with
  | _ n ih =>
    constructor
    · intro i qi hi hq gas s s' hexec
      cases i with
      | skip =>
          simp [compileInstr] at hq
          subst qi
          simp [exec] at hexec
          subst s'
          simp [runA]
      | set x e =>
          simp only [compileInstr] at hq
          cases hq
          simp only [exec] at hexec
          cases he : eval s e with
          | none => simp [he] at hexec
          | some pe =>
              rcases pe with ⟨v, s1⟩
              simp [he] at hexec
              cases hexec
              have hE := compileExpr_correct e s (AState.ofState s) v s1 rfl rfl he
              have henv1 : s1.env = s.env := eval_env he
              rw [runA_append]
              simp only [hE]
              simp [runA, astep, AState.ofState, State.setVar, henv1]
      | free e =>
          simp only [compileInstr] at hq
          cases hq
          simp only [exec] at hexec
          cases he : eval s e with
          | none => simp [he] at hexec
          | some pe =>
              rcases pe with ⟨a, s1⟩
              simp only [he] at hexec
              cases hsz : s1.heap.size a with
              | none => simp [hsz] at hexec
              | some m =>
                  simp [hsz] at hexec
                  cases hexec
                  have hE := compileExpr_correct e s (AState.ofState s) a s1 rfl rfl he
                  have henv1 : s1.env = s.env := eval_env he
                  rw [runA_append]
                  simp only [hE]
                  simp [runA, astep, hsz, AState.ofState, henv1]
      | store p v =>
          simp only [compileInstr] at hq
          cases hq
          simp only [exec] at hexec
          cases hp : eval s p with
          | none => simp [hp] at hexec
          | some pp =>
              rcases pp with ⟨a, s1⟩
              simp only [hp] at hexec
              cases hv : eval s1 v with
              | none => simp [hv] at hexec
              | some pv =>
                  rcases pv with ⟨bv, s2⟩
                  simp only [hp, hv] at hexec
                  cases hsz : s2.heap.size a with
                  | none => simp [hsz] at hexec
                  | some m =>
                      by_cases hpos : m > 0
                      · simp [hsz, hpos] at hexec
                        cases hexec
                        have hP := compileExpr_correct p s (AState.ofState s) a s1 rfl rfl hp
                        have hV := compileExpr_correct v s1
                          ({ AState.ofState s with heap := s1.heap, stack := a :: (AState.ofState s).stack })
                          bv s2 (by simp [AState.ofState]; exact (eval_env hp).symm) rfl hv
                        rw [runA_append]
                        simp only [hP]
                        rw [runA_append]
                        simp only [hV]
                        simp [runA, astep, hsz, hpos, AState.ofState, (eval_env hp), (eval_env hv)]
                      · simp [hsz, hpos] at hexec
      | ite cond t e =>
          simp only [compileInstr] at hq
          cases ht : compileProgram t with
          | none => simp [ht] at hq
          | some pt =>
              cases he : compileProgram e with
              | none => simp [he] at hq
              | some pe =>
                  simp [ht, he] at hq
                  cases hq
                  simp only [exec] at hexec
                  cases hc : eval s cond with
                  | none => simp [hc] at hexec
                  | some pc =>
                      rcases pc with ⟨v, s1⟩
                      simp only [hc] at hexec
                      have hC := compileExpr_correct cond s (AState.ofState s) v s1 rfl rfl hc
                      have hts : sizeOf t < n := by
                        have := hi
                        have hlt : sizeOf t < sizeOf (Instr.ite cond t e) := by simp +arith
                        omega
                      have hes : sizeOf e < n := by
                        have := hi
                        have hlt : sizeOf e < sizeOf (Instr.ite cond t e) := by simp +arith
                        omega
                      cases v with
                      | zero =>
                          simp [hc] at hexec
                          have hR := (ih (sizeOf e) hes).2 e pe (Nat.le_refl _) he gas s1 s' hexec
                          rw [runA_append]
                          simp only [hC]
                          have hcenv : s1.env = s.env := eval_env hc
                          simpa [runA, AState.ofState, hcenv] using hR
                      | succ v =>
                          simp [hc] at hexec
                          have hR := (ih (sizeOf t) hts).2 t pt (Nat.le_refl _) ht gas s1 s' hexec
                          rw [runA_append]
                          simp only [hC]
                          have hcenv : s1.env = s.env := eval_env hc
                          simpa [runA, AState.ofState, hcenv] using hR
      | «while» cond body =>
          simp [compileInstr] at hq
    · intro p qp hp hq gas s s' hexec
      cases p with
      | nil =>
          simp [compileProgram] at hq
          subst qp
          simp [run] at hexec
          subst s'
          simp [runA]
      | cons i rest =>
          simp only [compileProgram] at hq
          cases hi : compileInstr i with
          | none => simp [hi] at hq
          | some pi =>
              cases hr : compileProgram rest with
              | none => simp [hr] at hq
              | some pr =>
                  simp [hi, hr] at hq
                  cases hq
                  have hisz : sizeOf i < n := by
                    have hlt : sizeOf i < sizeOf (i :: rest) := by simp +arith
                    omega
                  have hrsz : sizeOf rest < n := by
                    have hlt : sizeOf rest < sizeOf (i :: rest) := by simp +arith
                    omega
                  simp only [run] at hexec
                  cases he : exec gas s i with
                  | err => simp [he] at hexec
                  | timeout => simp [he] at hexec
                  | ok s1 =>
                      simp [he] at hexec
                      have hI := (ih (sizeOf i) hisz).1 i pi (Nat.le_refl _) hi gas s s1 he
                      have hR := (ih (sizeOf rest) hrsz).2 rest pr (Nat.le_refl _) hr gas s1 s' hexec
                      rw [runA_append]
                      simp only [hI]
                      exact hR

end NsoarVer.Backend
