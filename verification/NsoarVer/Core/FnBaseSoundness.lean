import NsoarVer.Core.FnWF

namespace NsoarVer.CoreFn

open NsoarVer.Core

/-- 执行结果的安全性：ok 时 WF 保持；err 不可能；timeout 允许。 -/
def SafeFn (floor : Nat) (c : CState) : Outcome → Prop
  | .ok s => FnWF floor c s
  | .err => False
  | .timeout => True

theorem SafeFn.not_err {floor : Nat} {c : CState} {o : Outcome} (h : SafeFn floor c o) : o ≠ .err := by
  cases o <;> simp [SafeFn] at h ⊢

/-- 检查通过的表达式在 FnWF 下必定求值成功且不改堆/环境。 -/
theorem checkExpr_eval_fn {floor : Nat} {c : CState} {s : State} {e : Expr} {t : Ty}
    (h : checkExpr c e = some t) (hw : FnWF floor c s) :
    ∃ v, eval s e = some (v, s) := by
  induction e generalizing t with
  | const n => exact ⟨n, rfl⟩
  | var x => exact ⟨s.env x, rfl⟩
  | add a b iha ihb =>
      simp only [checkExpr] at h
      split at h
      · rename_i hc
        have hc' := hc
        simp only [Bool.and_eq_true, decide_eq_true_eq] at hc'
        obtain ⟨va, hva⟩ := iha hc'.1
        obtain ⟨vb, hvb⟩ := ihb hc'.2
        exact ⟨va + vb, by simp [eval, hva, hvb]⟩
      · simp at h
  | load p ih =>
      simp only [checkExpr] at h
      split at h
      · rename_i hc
        have hp : checkExpr c p = some .ptr := by simpa using hc
        cases p with
        | var x =>
            have hx : x ∈ c.live := mem_live_of_ty_ptr hp
            obtain ⟨n, hn, hpos⟩ := hw.live_alloc x hx
            exact ⟨s.heap.mem (s.env x), by simp [eval, hn, hpos]⟩
        | const n => simp [checkExpr] at hp
        | add a b => simp [checkExpr] at hp
        | load q => simp [checkExpr] at hp
        | alloc n => simp [checkExpr] at hp
      · simp at h
  | alloc n ih => simp [checkExpr] at h


/-- 循环的 FnWF soundness 核心（与 `while_safe_aux` 同构，WF 换成 FnWF）。 -/
theorem while_safe_fn_aux {floor : Nat} {c : CState} {cond : Expr} {body : Program}
    (hcond : ∀ (s : State), FnWF floor c s → ∃ v, eval s cond = some (v, s))
    (hbody : ∀ (gas : Nat) (s : State), FnWF floor c s → SafeFn floor c (run gas s body)) :
    ∀ (gas : Nat) (s : State), FnWF floor c s → SafeFn floor c (exec gas s (.while cond body)) := by
  intro gas
  induction gas using Nat.strongRecOn with
  | _ gas ih =>
    intro s hw
    by_cases hg : gas = 0
    · subst hg
      rw [exec_while_eq]
      simp [SafeFn]
    · obtain ⟨v, hv⟩ := hcond s hw
      rw [exec_while_eq]
      rw [if_neg hg]
      simp only [hv]
      cases v with
      | zero => exact hw
      | succ v =>
          have hrun := hbody (gas - 1) s hw
          cases hr : run (gas - 1) s body with
          | ok s2 =>
              have hw2 : FnWF floor c s2 := by simpa [hr] using hrun
              simp only [hr]
              exact ih (gas - 1) (by omega) s2 hw2
          | err =>
              simp only [hr, SafeFn] at hrun ⊢
          | timeout =>
              simp only [hr, SafeFn]


/-- 以语法尺寸为秩的强归纳：同时证明 exec/run 的检查器 soundness。
    用强归纳而非 mutual termination_by，避免递归证明项的终止检查。 -/
theorem base_safe_all (n : Nat) :
    (∀ (floor : Nat) (gas : Nat) (c : CState) (s : State) (i : Instr) (c' : CState),
        sizeOf i ≤ n → checkInstr c i = some c' → FnWF floor c s → SafeFn floor c' (exec gas s i)) ∧
    (∀ (floor : Nat) (gas : Nat) (c : CState) (s : State) (p : Program) (c' : CState),
        sizeOf p ≤ n → checkProgram c p = some c' → FnWF floor c s → SafeFn floor c' (run gas s p)) := by
  induction n using Nat.strongRecOn with
  | _ n ih =>
    constructor
    · intro floor gas c s i c' hi hc hw
      cases i with
      | skip =>
          simp [checkInstr] at hc
          subst c'
          simp [exec]
          exact hw
      | set x e =>
          simp only [checkInstr] at hc
          by_cases hlive : has c.live x
          · simp [checkSet, hlive] at hc
          · have hx : x ∉ c.live := by
              intro hm; exact hlive (has_eq_true.mpr hm)
            cases e with
            | alloc sz =>
                simp [checkSet, hlive] at hc
                obtain ⟨⟨_hTy, hPos⟩, hcEq⟩ := hc
                have hc' : c' = { live := addVar (eraseVar c.live x) x,
                                   scal := eraseVar c.scal x } := hcEq.symm
                subst c'
                obtain ⟨k, hk, heval⟩ := positiveConst_eval hPos s
                simp [exec, eval, heval]
                simpa [State.setVar, Heap.alloc] using
                  (FnWF.setAlloc (c := c) (s := s) hw hx hk)
            | const k =>
                simp [checkSet, hlive] at hc
                obtain ⟨hTy, hcEq⟩ := hc
                have hc' : c' = { live := eraseVar c.live x,
                                   scal := addVar (eraseVar c.scal x) x } := hcEq.symm
                subst c'
                obtain ⟨v, hv⟩ := checkExpr_eval_fn hTy hw
                simp [exec, hv]
                exact FnWF.setScalar (c := c) (s := s) hw hx
            | var y =>
                simp [checkSet, hlive] at hc
                obtain ⟨hTy, hcEq⟩ := hc
                have hc' : c' = { live := eraseVar c.live x,
                                   scal := addVar (eraseVar c.scal x) x } := hcEq.symm
                subst c'
                obtain ⟨v, hv⟩ := checkExpr_eval_fn hTy hw
                simp [exec, hv]
                exact FnWF.setScalar (c := c) (s := s) hw hx
            | add a b =>
                simp [checkSet, hlive] at hc
                obtain ⟨hTy, hcEq⟩ := hc
                have hc' : c' = { live := eraseVar c.live x,
                                   scal := addVar (eraseVar c.scal x) x } := hcEq.symm
                subst c'
                obtain ⟨v, hv⟩ := checkExpr_eval_fn hTy hw
                simp [exec, hv]
                exact FnWF.setScalar (c := c) (s := s) hw hx
            | load p =>
                simp [checkSet, hlive] at hc
                obtain ⟨hTy, hcEq⟩ := hc
                have hc' : c' = { live := eraseVar c.live x,
                                   scal := addVar (eraseVar c.scal x) x } := hcEq.symm
                subst c'
                obtain ⟨v, hv⟩ := checkExpr_eval_fn hTy hw
                simp [exec, hv]
                exact FnWF.setScalar (c := c) (s := s) hw hx
      | free e =>
          simp only [checkInstr] at hc
          cases e with
          | var x =>
              simp [checkFree] at hc
              obtain ⟨hx, hcEq⟩ := hc
              have hc' : c' = { live := eraseVar c.live x, scal := eraseVar c.scal x } :=
                hcEq.symm
              subst c'
              obtain ⟨m, hm, _hpos⟩ := hw.live_alloc x hx
              simp [exec, eval, hm]
              exact FnWF.freeVar (c := c) (s := s) hw hx
          | const k => simp [checkFree] at hc
          | add a b => simp [checkFree] at hc
          | load p => simp [checkFree] at hc
          | alloc sz => simp [checkFree] at hc
      | store p v =>
          simp only [checkInstr] at hc
          cases p with
          | var x =>
              simp [checkStore] at hc
              obtain ⟨⟨hx, hvTy⟩, hcEq⟩ := hc
              have hc' : c' = c := hcEq.symm
              subst c'
              obtain ⟨m, hm, hpos⟩ := hw.live_alloc x hx
              obtain ⟨bv, hv⟩ := checkExpr_eval_fn hvTy hw
              simp [exec, eval, hm, hv, hpos]
              exact FnWF.storeHeap (c := c) (s := s) hw
          | const k => simp [checkStore] at hc
          | add a b => simp [checkStore] at hc
          | load p => simp [checkStore] at hc
          | alloc sz => simp [checkStore] at hc
      | ite cond t e =>
          simp only [checkInstr] at hc
          by_cases hTy : checkExpr c cond = some .i64
          · rw [if_pos hTy] at hc
            cases h1 : checkProgram c t with
            | none => simp [h1] at hc
            | some st1 =>
                cases h2 : checkProgram c e with
                | none => simp [h2] at hc
                | some st2 =>
                    simp [h1, h2] at hc
                    obtain ⟨hEq, hcEq⟩ := hc
                    have hc' : c' = st1 := hcEq.symm
                    subst c'
                    obtain ⟨v, hv⟩ := checkExpr_eval_fn hTy hw
                    have ht : sizeOf t < n := by
                      have : sizeOf t < sizeOf (Instr.ite cond t e) := by simp +arith
                      omega
                    have he : sizeOf e < n := by
                      have : sizeOf e < sizeOf (Instr.ite cond t e) := by simp +arith
                      omega
                    cases v with
                    | zero =>
                        simp [exec, hv]
                        have hres := (ih (sizeOf e) he).2 floor gas c s e st2 (Nat.le_refl _) h2 hw
                        simpa [hEq] using hres
                    | succ v =>
                        simp [exec, hv]
                        exact (ih (sizeOf t) ht).2 floor gas c s t st1 (Nat.le_refl _) h1 hw
          · rw [if_neg hTy] at hc
            simp at hc
      | «while» cond body =>
          simp only [checkInstr] at hc
          by_cases hTy : checkExpr c cond = some .i64
          · rw [if_pos hTy] at hc
            cases hb : checkProgram c body with
            | none => simp [hb] at hc
            | some st1 =>
                simp only [hb] at hc
                by_cases heq : st1 = c
                · rw [if_pos heq] at hc
                  simp only [Option.some.injEq] at hc
                  have hc' : c' = c := hc.symm
                  subst c'
                  have hb' : checkProgram c body = some c := by simpa [heq] using hb
                  have hbodySize : sizeOf body < n := by
                    have : sizeOf body < sizeOf (Instr.while cond body) := by simp +arith
                    omega
                  have hbodySafe : ∀ (gas : Nat) (s : State), FnWF floor c s →
                      SafeFn floor c (run gas s body) := by
                    intro gas s hw
                    exact (ih (sizeOf body) hbodySize).2 floor gas c s body c (Nat.le_refl _) hb' hw
                  exact while_safe_fn_aux (floor := floor) (c := c) (cond := cond) (body := body)
                    (fun s hw => checkExpr_eval_fn hTy hw) hbodySafe gas s hw
                · rw [if_neg heq] at hc
                  simp at hc
          · rw [if_neg hTy] at hc
            simp at hc
    · intro floor gas c s p c' hp hc hw
      cases p with
      | nil =>
          simp [checkProgram] at hc
          subst c'
          simp [run]
          exact hw
      | cons i rest =>
          simp only [checkProgram] at hc
          cases hci : checkInstr c i with
          | none => simp [hci] at hc
          | some c1 =>
              simp [hci] at hc
              have hi : sizeOf i < n := by
                have : sizeOf i < sizeOf (i :: rest) := by simp +arith
                omega
              have hr : sizeOf rest < n := by
                have : sizeOf rest < sizeOf (i :: rest) := by simp +arith
                omega
              cases hExec : exec gas s i with
              | ok s1 =>
                  have hs1 : FnWF floor c1 s1 := by
                    simpa [hExec] using
                      (ih (sizeOf i) hi).1 floor gas c s i c1 (Nat.le_refl _) hci hw
                  simp [run, hExec]
                  exact (ih (sizeOf rest) hr).2 floor gas c1 s1 rest c' (Nat.le_refl _) hc hs1
              | err =>
                  have hbad : SafeFn floor c1 (.err) := by
                    simpa [hExec] using
                      (ih (sizeOf i) hi).1 floor gas c s i c1 (Nat.le_refl _) hci hw
                  simp [run, hExec, SafeFn] at hbad ⊢
              | timeout =>
                  simp [run, hExec, SafeFn]

/-- 单条语句的检查器 soundness。 -/
theorem exec_safe_fn (floor : Nat) (gas : Nat) (c : CState) (s : State) (i : Instr) (c' : CState)
    (hc : checkInstr c i = some c') (hw : FnWF floor c s) :
    SafeFn floor c' (exec gas s i) :=
  (base_safe_all (sizeOf i)).1 floor gas c s i c' (Nat.le_refl _) hc hw

/-- 顺序执行的检查器 soundness。 -/
theorem run_safe_fn (floor : Nat) (gas : Nat) (c : CState) (s : State) (p : Program) (c' : CState)
    (hc : checkProgram c p = some c') (hw : FnWF floor c s) :
    SafeFn floor c' (run gas s p) :=
  (base_safe_all (sizeOf p)).2 floor gas c s p c' (Nat.le_refl _) hc hw

end NsoarVer.CoreFn
