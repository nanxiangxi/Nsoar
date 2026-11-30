import NsoarVer.Core.Theorems
import NsoarVer.Proofs.CompilerCorrectness

namespace NsoarVer.Backend

open NsoarVer.Core

/-- 检查通过的无循环程序一定可以编译（后端只覆盖无 `while` 的子集）。 -/
theorem check_compiles_all (n : Nat) :
    (∀ (st : CState) (i : Instr) (st' : CState),
        sizeOf i ≤ n → noWhileI i = true → checkInstr st i = some st' →
        ∃ qi, compileInstr i = some qi) ∧
    (∀ (st : CState) (p : Program) (st' : CState),
        sizeOf p ≤ n → noWhile p = true → checkProgram st p = some st' →
        ∃ q, compileProgram p = some q) := by
  induction n using Nat.strongRecOn with
  | _ n ih =>
    constructor
    · intro st i st' hi hnw h
      cases i with
      | skip => exact ⟨.nil, by simp [compileInstr]⟩
      | set x e => exact ⟨(compileExpr e).append (.seq (.popVar x) .nil), by simp [compileInstr]⟩
      | free e => exact ⟨(compileExpr e).append (.seq .free .nil), by simp [compileInstr]⟩
      | store p v => exact ⟨(compileExpr p).append ((compileExpr v).append (.seq .store .nil)), by simp [compileInstr]⟩
      | ite cond t e =>
          simp only [noWhileI_ite, Bool.and_eq_true] at hnw
          obtain ⟨hnt, hne⟩ := hnw
          simp only [checkInstr] at h
          by_cases hTy : checkExpr st cond = some .i64
          · rw [if_pos hTy] at h
            cases h1 : checkProgram st t with
            | none => simp [h1] at h
            | some st1 =>
                cases h2 : checkProgram st e with
                | none => simp [h2] at h
                | some st2 =>
                    have hts : sizeOf t < n := by
                      have hlt : sizeOf t < sizeOf (Instr.ite cond t e) := by simp +arith
                      omega
                    have hes : sizeOf e < n := by
                      have hlt : sizeOf e < sizeOf (Instr.ite cond t e) := by simp +arith
                      omega
                    obtain ⟨qt, hqt⟩ := (ih (sizeOf t) hts).2 st t st1 (Nat.le_refl _) hnt h1
                    obtain ⟨qe, hqe⟩ := (ih (sizeOf e) hes).2 st e st2 (Nat.le_refl _) hne h2
                    exact ⟨(compileExpr cond).append (.ifZero qt qe), by simp [compileInstr, hqt, hqe]⟩
          · rw [if_neg hTy] at h
            simp at h
      | «while» cond body =>
          simp at hnw
    · intro st p st' hp hnw h
      cases p with
      | nil => exact ⟨.nil, by simp [compileProgram]⟩
      | cons i rest =>
          simp only [noWhile_cons, Bool.and_eq_true] at hnw
          obtain ⟨hnwi, hnwr⟩ := hnw
          simp only [checkProgram] at h
          cases hci : checkInstr st i with
          | none => simp [hci] at h
          | some st1 =>
              simp [hci] at h
              have hisz : sizeOf i < n := by
                have hlt : sizeOf i < sizeOf (i :: rest) := by simp +arith
                omega
              have hrsz : sizeOf rest < n := by
                have hlt : sizeOf rest < sizeOf (i :: rest) := by simp +arith
                omega
              obtain ⟨qi, hqi⟩ := (ih (sizeOf i) hisz).1 st i st1 (Nat.le_refl _) hnwi hci
              obtain ⟨qr, hqr⟩ := (ih (sizeOf rest) hrsz).2 st1 rest st' (Nat.le_refl _) hnwr h
              exact ⟨qi.append qr, by simp [compileProgram, hqi, hqr]⟩

/-- 检查通过的无循环程序不会 timeout（燃料只被 `while` 消耗）。 -/
theorem no_timeout_all (n : Nat) :
    (∀ (st : CState) (i : Instr) (st' : CState),
        sizeOf i ≤ n → noWhileI i = true → checkInstr st i = some st' →
        ∀ (gas : Nat) (s : State), exec gas s i ≠ .timeout) ∧
    (∀ (st : CState) (p : Program) (st' : CState),
        sizeOf p ≤ n → noWhile p = true → checkProgram st p = some st' →
        ∀ (gas : Nat) (s : State), run gas s p ≠ .timeout) := by
  induction n using Nat.strongRecOn with
  | _ n ih =>
    constructor
    · intro st i st' hi hnw h gas s
      cases i with
      | skip => simp [exec]
      | set x e =>
          intro htimeout
          simp only [exec] at htimeout
          cases he : eval s e with
          | none => simp [he] at htimeout
          | some p =>
              rcases p with ⟨v, s1⟩
              simp [he] at htimeout
      | free e =>
          intro htimeout
          simp only [exec] at htimeout
          cases he : eval s e with
          | none => simp [he] at htimeout
          | some p =>
              rcases p with ⟨a, s1⟩
              cases hsz : s1.heap.size a with
              | none => simp [he, hsz] at htimeout
              | some m => simp [he, hsz] at htimeout
      | store p v =>
          intro htimeout
          simp only [exec] at htimeout
          cases hp : eval s p with
          | none => simp [hp] at htimeout
          | some pp =>
              rcases pp with ⟨a, s1⟩
              cases hv : eval s1 v with
              | none => simp [hp, hv] at htimeout
              | some pv =>
                  rcases pv with ⟨bv, s2⟩
                  cases hsz : s2.heap.size a with
                  | none => simp [hp, hv, hsz] at htimeout
                  | some m =>
                      by_cases hpos : m > 0 <;> simp [hp, hv, hsz, hpos] at htimeout
      | ite cond t e =>
          simp only [noWhileI_ite, Bool.and_eq_true] at hnw
          obtain ⟨hnt, hne⟩ := hnw
          simp only [checkInstr] at h
          by_cases hTy : checkExpr st cond = some .i64
          · rw [if_pos hTy] at h
            cases h1 : checkProgram st t with
            | none => simp [h1] at h
            | some st1 =>
                cases h2 : checkProgram st e with
                | none => simp [h2] at h
                | some st2 =>
                    have hts : sizeOf t < n := by
                      have hlt : sizeOf t < sizeOf (Instr.ite cond t e) := by simp +arith
                      omega
                    have hes : sizeOf e < n := by
                      have hlt : sizeOf e < sizeOf (Instr.ite cond t e) := by simp +arith
                      omega
                    intro htimeout
                    simp only [exec] at htimeout
                    cases hc : eval s cond with
                    | none => simp [hc] at htimeout
                    | some pc =>
                        rcases pc with ⟨v, s1⟩
                        cases v with
                        | zero =>
                            simp [hc] at htimeout
                            exact (ih (sizeOf e) hes).2 st e st2 (Nat.le_refl _) hne h2 gas s1 htimeout
                        | succ v =>
                            simp [hc] at htimeout
                            exact (ih (sizeOf t) hts).2 st t st1 (Nat.le_refl _) hnt h1 gas s1 htimeout
          · rw [if_neg hTy] at h
            simp at h
      | «while» cond body =>
          simp at hnw
    · intro st p st' hp hnw h gas s
      cases p with
      | nil => simp [run]
      | cons i rest =>
          simp only [noWhile_cons, Bool.and_eq_true] at hnw
          obtain ⟨hnwi, hnwr⟩ := hnw
          simp only [checkProgram] at h
          cases hci : checkInstr st i with
          | none => simp [hci] at h
          | some st1 =>
              simp [hci] at h
              have hisz : sizeOf i < n := by
                have hlt : sizeOf i < sizeOf (i :: rest) := by simp +arith
                omega
              have hrsz : sizeOf rest < n := by
                have hlt : sizeOf rest < sizeOf (i :: rest) := by simp +arith
                omega
              intro htimeout
              simp only [run] at htimeout
              cases he : exec gas s i with
              | err => simp [he] at htimeout
              | timeout =>
                  exact (ih (sizeOf i) hisz).1 st i st1 (Nat.le_refl _) hnwi hci gas s he
              | ok s1' =>
                  simp [he] at htimeout
                  exact (ih (sizeOf rest) hrsz).2 st1 rest st' (Nat.le_refl _) hnwr h gas s1' htimeout

theorem outcome_ok_of_ne_err_ne_timeout {o : Outcome}
    (h1 : o ≠ .err) (h2 : o ≠ .timeout) : ∃ s, o = .ok s := by
  cases o with
  | ok s => exact ⟨s, rfl⟩
  | err => exact False.elim (h1 rfl)
  | timeout => exact False.elim (h2 rfl)

/-- 端到端（Core → 栈机）安全检查：
    若 `check p = true`，则存在编译结果 q，使栈机从初始状态正常结束，
    且结束时堆中无对象。 -/
theorem compile_safe (p : Program) (hcheck : check p = true)
    (hnw : noWhile p = true) (env : Nat → Nat) (gas : Nat) :
    ∃ (q : AProg) (s' : State),
      compileProgram p = some q ∧
      run gas (State.initial env) p = .ok s' ∧
      runA q (AState.ofState (State.initial env)) = .ok (AState.ofState s') ∧
      (∀ a, s'.heap.size a = none) := by
  have hcheck0 : check p = true := hcheck
  unfold check at hcheck
  split at hcheck
  · rename_i st hprog
    have hlive : st.live = [] := by simpa using hcheck
    obtain ⟨q, hq⟩ := (check_compiles_all (sizeOf p)).2 CState.empty p st (Nat.le_refl _) hnw hprog
    have hnoErr : run gas (State.initial env) p ≠ .err :=
      (check_sound p hcheck0 env gas).1
    have hnoTimeout : run gas (State.initial env) p ≠ .timeout :=
      (no_timeout_all (sizeOf p)).2 CState.empty p st (Nat.le_refl _) hnw hprog gas (State.initial env)
    obtain ⟨s', hrun⟩ := outcome_ok_of_ne_err_ne_timeout hnoErr hnoTimeout
    have hcorr := (compile_correct_all (sizeOf p)).2 p q (Nat.le_refl _) hq gas
      (State.initial env) s' hrun
    have hleak := (check_sound p hcheck0 env gas).2 s' hrun
    exact ⟨q, s', hq, hrun, hcorr, hleak⟩
  · simp at hcheck

end NsoarVer.Backend
