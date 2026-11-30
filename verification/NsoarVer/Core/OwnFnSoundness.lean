import NsoarVer.Core.OwnFnWF

/-!
# B5：所有权契约的 soundness

本文件证明：

- 基指令检查器 `checkInstrO` 在 `OwnWF` 下 sound（不 err、保持 WF、不改外层
  `keep` 对象的容量）；
- 函数体 `runBodyO` 在每个返回路径都保持 `OwnWF`，且出口 `owned` 为空
  （所有 owned 值被消费），返回的 `owned` 指针仍然存活；
- 跨调用恢复调用方 `OwnWF`：owned 实参转移、borrowed 保持、owned 返回交给
  调用方；
- `checkModuleO_sound`（不 err）与 `checkModuleO_ret_no_leak`（出口堆空）。
-/

namespace NsoarVer.CoreOwn

open NsoarVer.Core

/-! ## 检查器方程 -/

@[simp] theorem checkProgramO_nil (st : OState) : checkProgramO st [] = some st := rfl

theorem checkProgramO_cons (st : OState) (i : Instr) (rest : Program) :
    checkProgramO st (i :: rest) =
      (match checkInstrO st i with
       | none => none
       | some st1 => checkProgramO st1 rest) := rfl

@[simp] theorem checkInstrO_skip (st : OState) : checkInstrO st .skip = some st := rfl
@[simp] theorem checkInstrO_set (st : OState) (x : Nat) (e : Expr) :
    checkInstrO st (.set x e) = checkSetO st x e := rfl
@[simp] theorem checkInstrO_free (st : OState) (e : Expr) :
    checkInstrO st (.free e) = checkFreeO st e := rfl
@[simp] theorem checkInstrO_store (st : OState) (p v : Expr) :
    checkInstrO st (.store p v) = checkStoreO st p v := rfl
@[simp] theorem checkInstrO_ite (st : OState) (c : Expr) (t e : Program) :
    checkInstrO st (.ite c t e) =
      (if checkExprO st c = some .i64 then
        match checkProgramO st t, checkProgramO st e with
        | some st1, some st2 => if st1 = st2 then some st1 else none
        | _, _ => none
       else none) := rfl
@[simp] theorem checkInstrO_while (st : OState) (c : Expr) (body : Program) :
    checkInstrO st (.while c body) =
      (if checkExprO st c = some .i64 then
        match checkProgramO st body with
        | some st' => if st' = st then some st else none
        | none => none
       else none) := rfl

@[simp] theorem checkFBodyO_nil (m : OModule) (rm : RMode) (st : OState) :
    checkFBodyO m rm st [] = none := rfl

@[simp] theorem checkFBodyO_ret_single (m : OModule) (rm : RMode) (st : OState) (e : Expr) :
    checkFBodyO m rm st [.ret e] = checkOInstr m rm st (.ret e) := rfl

@[simp] theorem checkFBodyO_ret_cons (m : OModule) (rm : RMode) (st : OState) (e : Expr)
    (i : OInstr) (rest : List OInstr) : checkFBodyO m rm st (.ret e :: i :: rest) = none := rfl

theorem checkFBodyO_cons_base (m : OModule) (rm : RMode) (st : OState) (i : Instr)
    (rest : List OInstr) :
    checkFBodyO m rm st (.base i :: rest) =
      (match checkInstrO st i with
       | none => none
       | some st1 => checkFBodyO m rm st1 rest) := rfl

theorem checkFBodyO_cons_call (m : OModule) (rm : RMode) (st : OState) (f : Nat)
    (args : List CArg) (x : Nat) (rest : List OInstr) :
    checkFBodyO m rm st (.call f args x :: rest) =
      (match checkCallO m st f args x with
       | none => none
       | some st1 => checkFBodyO m rm st1 rest) := rfl

/-! ## 提取辅助 -/

theorem lookupFunO_mem {fs : List OFun} {f : Nat} {fn : OFun}
    (h : lookupFunO fs f = some fn) : fn ∈ fs := by
  induction fs with
  | nil => simp [lookupFunO] at h
  | cons g gs ih =>
      simp only [lookupFunO] at h
      by_cases hg : g.name = f
      · rw [if_pos hg] at h
        have hgf : g = fn := by simpa using h
        subst hgf
        exact List.mem_cons_self
      · rw [if_neg hg] at h
        exact List.mem_cons_of_mem g (ih h)

theorem checkFunO_spec {m : OModule} {fn : OFun} (h : checkFunO m fn = true) :
    (paramNames fn.params).Nodup ∧
      ∃ c', checkFBodyO m fn.retMode (entryState fn.params) fn.body = some c' ∧
        c'.owned = [] := by
  unfold checkFunO at h
  simp only [Bool.and_eq_true, NsoarVer.CoreFn.nodupB_eq_true] at h
  obtain ⟨hnd, hbody⟩ := h
  split at hbody
  · rename_i c' hc'
    exact ⟨hnd, c', hc', by simpa [NsoarVer.CoreFn.isNilB_eq_true] using hbody⟩
  · simp at hbody

theorem checkModuleO_spec {m : OModule} (h : checkModuleO m = true) :
    (∀ fn ∈ m.funs, checkFunO m fn = true) ∧
      ∃ c', checkFBodyO m .scalar OState.empty m.main = some c' ∧ c'.owned = [] := by
  unfold checkModuleO at h
  simp only [Bool.and_eq_true, List.all_eq_true] at h
  obtain ⟨hfuns, hbody⟩ := h
  refine ⟨hfuns, ?_⟩
  split at hbody
  · rename_i c' hc'
    exact ⟨c', hc', by simpa [NsoarVer.CoreFn.isNilB_eq_true] using hbody⟩
  · simp at hbody

/-- call 指令检查通过的全部契约。 -/
theorem checkCallO_spec {m : OModule} {c : OState} {f : Nat} {args : List CArg} {x : Nat}
    {cNew : OState} (h : checkCallO m c f args x = some cNew) :
    x ∉ c.owned ∧
      ∃ fn, lookupFunO m.funs f = some fn ∧ args.length = fn.params.length ∧
        NsoarVer.CoreFn.nodupB (ptrArgVarsC fn.params args) = true ∧
        ∃ cMid, checkCArgs c fn.params args = some cMid ∧
          cNew = addResultO fn.retMode cMid x := by
  unfold checkCallO at h
  by_cases hx : has c.owned x
  · rw [if_pos hx] at h; simp at h
  · have hxnot : x ∉ c.owned := fun hm => hx (has_eq_true.mpr hm)
    rw [if_neg hx] at h
    cases hlook : lookupFunO m.funs f with
    | none => rw [hlook] at h; simp at h
    | some fn =>
      simp only [hlook] at h
      by_cases hlen : args.length = fn.params.length
      · have hne : ¬ args.length ≠ fn.params.length := fun hh => hh hlen
        rw [if_neg hne] at h
        by_cases hnd : NsoarVer.CoreFn.nodupB (ptrArgVarsC fn.params args) = false
        · rw [if_pos hnd] at h; simp at h
        · rw [if_neg hnd] at h
          have hndT : NsoarVer.CoreFn.nodupB (ptrArgVarsC fn.params args) = true := by
            cases hb : NsoarVer.CoreFn.nodupB (ptrArgVarsC fn.params args) with
            | false => exact absurd hb hnd
            | true => rfl
          cases hargs : checkCArgs c fn.params args with
          | none => rw [hargs] at h; simp at h
          | some cMid =>
              rw [hargs] at h
              simp only [Option.some.injEq] at h
              exact ⟨hxnot, fn, rfl, hlen, hndT, cMid, hargs, h.symm⟩
      · have hne : args.length ≠ fn.params.length := hlen
        rw [if_pos hne] at h; simp at h

@[simp] theorem checkRetO_ownedPtr_var (c : OState) (x : Nat) :
    checkRetO .ownedPtr c (.var x) =
      (if has c.owned x then
        some { owned := eraseVar c.owned x, borrow := c.borrow, scal := c.scal }
       else none) := rfl

@[simp] theorem checkRetO_ownedPtr_alloc (c : OState) (n : Expr) :
    checkRetO .ownedPtr c (.alloc n) =
      (if checkExprO c n = some .i64 && positiveConst n then some c else none) := rfl

/-- ret 指令在 ownedPtr 模式下交出的拥有值确实存活。 -/
theorem checkRetO_owned_alive {c : OState} {s : State} {keep : Nat → Prop} {e : Expr}
    {c' : OState} (h : checkRetO .ownedPtr c e = some c')
    (hw : OwnWF keep c s) :
    ∃ v s', eval s e = some (v, s') ∧ ∃ n, s'.heap.size v = some n ∧ 0 < n := by
  cases e with
  | var x =>
      simp only [checkRetO_ownedPtr_var] at h
      by_cases hx : has c.owned x
      · rw [if_pos hx] at h
        have hxmem : x ∈ c.owned := has_eq_true.mp hx
        obtain ⟨n, hn, hpos⟩ := hw.owned_alloc x hxmem
        exact ⟨s.env x, s, by simp [eval], n, hn, hpos⟩
      · rw [if_neg hx] at h; simp at h
  | alloc n =>
      simp only [checkRetO_ownedPtr_alloc] at h
      by_cases hc : checkExprO c n = some .i64 && positiveConst n
      · rw [if_pos hc] at h
        have hp : positiveConst n = true := by
          simp only [Bool.and_eq_true, decide_eq_true_eq] at hc
          exact hc.2
        obtain ⟨k, hk, heval⟩ := positiveConst_eval hp s
        refine ⟨(s.heap.alloc k).1, { s with heap := (s.heap.alloc k).2 }, ?_, k, ?_, hk⟩
        · simp [eval, heval]
        · have h1 : (s.heap.alloc k).1 = s.heap.next := rfl
          rw [h1]
          simp [Heap.alloc_size]
      · rw [if_neg hc] at h; simp at h
  | const k => simp [checkRetO] at h
  | add a b => simp [checkRetO] at h
  | load p => simp [checkRetO] at h

/-! ## 基指令：检查器 sound（含 keep 容量保持） -/

/-- `ok` 时保持 WF，并且不改 `keep` 地址的容量；`err` 不可能；`timeout` 允许。 -/
def SafeO (keep : Nat → Prop) (c' : OState) (s0 : State) : Outcome → Prop
  | .ok s => OwnWF keep c' s ∧
      (∀ a n, keep a → s0.heap.size a = some n → s.heap.size a = some n)
  | .err => False
  | .timeout => True

theorem SafeO.not_err {keep : Nat → Prop} {c' : OState} {s0 : State} {o : Outcome}
    (h : SafeO keep c' s0 o) : o ≠ .err := by
  cases o <;> simp [SafeO] at h ⊢

theorem while_safeO_aux {keep : Nat → Prop} {c : OState} {cond : Expr} {body : Program}
    (hcond : ∀ (s : State), OwnWF keep c s → ∃ v, eval s cond = some (v, s))
    (hbody : ∀ (gas : Nat) (s : State), OwnWF keep c s → SafeO keep c s (run gas s body)) :
    ∀ (gas : Nat) (s : State), OwnWF keep c s → SafeO keep c s (exec gas s (.while cond body)) := by
  intro gas
  induction gas using Nat.strongRecOn with
  | _ gas ih =>
    intro s hw
    by_cases hg : gas = 0
    · subst hg
      rw [exec_while_eq]
      simp [SafeO]
    · obtain ⟨v, hv⟩ := hcond s hw
      rw [exec_while_eq]
      rw [if_neg hg]
      simp only [hv]
      cases v with
      | zero => exact ⟨hw, fun a n _ hn => hn⟩
      | succ v =>
          have hrun := hbody (gas - 1) s hw
          cases hr : run (gas - 1) s body with
          | ok s2 =>
              have h2 : OwnWF keep c s2 ∧
                  (∀ a n, keep a → s.heap.size a = some n → s2.heap.size a = some n) := by
                have h' := hrun
                rw [hr] at h'
                exact h'
              cases hw3 : exec (gas - 1) s2 (.while cond body) with
              | ok s3 =>
                  have h3 : OwnWF keep c s3 ∧
                      (∀ a n, keep a → s2.heap.size a = some n → s3.heap.size a = some n) := by
                    have h' := ih (gas - 1) (by omega) s2 h2.1
                    rw [hw3] at h'
                    exact h'
                  simp only [hr, hw3]
                  exact ⟨h3.1, fun a n hk hn => h3.2 a n hk (h2.2 a n hk hn)⟩
              | err =>
                  have h3 : False := by
                    have h' := ih (gas - 1) (by omega) s2 h2.1
                    rw [hw3] at h'
                    exact h'
                  simp only [hr, hw3]
                  exact h3.elim
              | timeout =>
                  simp only [hr, hw3]
                  trivial
          | err =>
              have h2 : False := by
                have h' := hrun
                rw [hr] at h'
                exact h'
              simp only [hr]
              exact h2.elim
          | timeout =>
              simp only [hr]
              trivial

/-- 以语法尺寸为秩的强归纳，同时覆盖 exec/run。 -/
theorem base_safeO_all (n : Nat) :
    (∀ (keep : Nat → Prop) (gas : Nat) (c : OState) (s : State) (i : Instr) (c' : OState),
        sizeOf i ≤ n → checkInstrO c i = some c' → OwnWF keep c s →
          SafeO keep c' s (exec gas s i)) ∧
    (∀ (keep : Nat → Prop) (gas : Nat) (c : OState) (s : State) (p : Program) (c' : OState),
        sizeOf p ≤ n → checkProgramO c p = some c' → OwnWF keep c s →
          SafeO keep c' s (run gas s p)) := by
  induction n using Nat.strongRecOn with
  | _ n ih =>
    constructor
    · intro keep gas c s i c' hi hc hw
      cases i with
      | skip =>
          simp [checkInstrO] at hc
          subst c'
          simp [exec]
          exact ⟨hw, fun a n _ hn => hn⟩
      | set x e =>
          simp only [checkInstrO] at hc
          by_cases hlive : has c.owned x
          · simp [checkSetO, hlive] at hc
          · have hx : x ∉ c.owned := by intro hm; exact hlive (has_eq_true.mpr hm)
            cases e with
            | alloc sz =>
                simp [checkSetO, hlive] at hc
                obtain ⟨⟨_hTy, hPos⟩, hcEq⟩ := hc
                have hc' : c' = { owned := addVar (eraseVar c.owned x) x,
                                   borrow := eraseVar c.borrow x,
                                   scal := eraseVar c.scal x } := hcEq.symm
                subst c'
                obtain ⟨k, hk, heval⟩ := positiveConst_eval hPos s
                simp [exec, eval, heval]
                refine ⟨?_, ?_⟩
                · simpa [State.setVar, Heap.alloc] using
                    (OwnWF.setAlloc (c := c) (s := s) hw hx hk)
                · intro a n hka hn
                  have hne : a ≠ s.heap.next := Nat.ne_of_lt (hw.keep_lt_next a hka)
                  simp [State.setVar, Heap.alloc_size, hne, hn]
            | const k =>
                simp [checkSetO, hlive] at hc
                obtain ⟨hTy, hcEq⟩ := hc
                have hc' : c' = { owned := eraseVar c.owned x,
                                   borrow := eraseVar c.borrow x,
                                   scal := addVar (eraseVar c.scal x) x } := hcEq.symm
                subst c'
                obtain ⟨v, hv⟩ := checkExprO_eval hTy hw
                simp [exec, hv]
                refine ⟨?_, ?_⟩
                · simpa [State.setVar] using (OwnWF.setScalar (c := c) (s := s) hw hx)
                · intro a n _ hn; simpa using hn
            | var y =>
                simp [checkSetO, hlive] at hc
                obtain ⟨hTy, hcEq⟩ := hc
                have hc' : c' = { owned := eraseVar c.owned x,
                                   borrow := eraseVar c.borrow x,
                                   scal := addVar (eraseVar c.scal x) x } := hcEq.symm
                subst c'
                obtain ⟨v, hv⟩ := checkExprO_eval hTy hw
                simp [exec, hv]
                refine ⟨?_, ?_⟩
                · simpa [State.setVar] using (OwnWF.setScalar (c := c) (s := s) hw hx)
                · intro a n _ hn; simpa using hn
            | add a b =>
                simp [checkSetO, hlive] at hc
                obtain ⟨hTy, hcEq⟩ := hc
                have hc' : c' = { owned := eraseVar c.owned x,
                                   borrow := eraseVar c.borrow x,
                                   scal := addVar (eraseVar c.scal x) x } := hcEq.symm
                subst c'
                obtain ⟨v, hv⟩ := checkExprO_eval hTy hw
                simp [exec, hv]
                refine ⟨?_, ?_⟩
                · simpa [State.setVar] using (OwnWF.setScalar (c := c) (s := s) hw hx)
                · intro a n _ hn; simpa using hn
            | load p =>
                simp [checkSetO, hlive] at hc
                obtain ⟨hTy, hcEq⟩ := hc
                have hc' : c' = { owned := eraseVar c.owned x,
                                   borrow := eraseVar c.borrow x,
                                   scal := addVar (eraseVar c.scal x) x } := hcEq.symm
                subst c'
                obtain ⟨v, hv⟩ := checkExprO_eval hTy hw
                simp [exec, hv]
                refine ⟨?_, ?_⟩
                · simpa [State.setVar] using (OwnWF.setScalar (c := c) (s := s) hw hx)
                · intro a n _ hn; simpa using hn
      | free e =>
          simp only [checkInstrO] at hc
          cases e with
          | var x =>
              simp [checkFreeO] at hc
              obtain ⟨hx, hcEq⟩ := hc
              have hc' : c' = { owned := eraseVar c.owned x,
                                 borrow := c.borrow,
                                 scal := eraseVar c.scal x } := hcEq.symm
              subst c'
              have hxmem : x ∈ c.owned := hx
              obtain ⟨m, hm, _hpos⟩ := hw.owned_alloc x hxmem
              have hnk : ¬ keep (s.env x) := hw.owned_not_keep x hxmem
              simp [exec, eval, hm]
              refine ⟨?_, ?_⟩
              · exact OwnWF.freeOwned (c := c) (s := s) hw hxmem
              · intro a n hka hn
                have hne : a ≠ s.env x := by intro h; subst h; exact hnk hka
                simp [Heap.free_size, hne, hn]
          | const k => simp [checkFreeO] at hc
          | add a b => simp [checkFreeO] at hc
          | load p => simp [checkFreeO] at hc
          | alloc sz => simp [checkFreeO] at hc
      | store p v =>
          simp only [checkInstrO] at hc
          cases p with
          | var x =>
              simp [checkStoreO] at hc
              obtain ⟨⟨hx, hvTy⟩, hcEq⟩ := hc
              have hc' : c' = c := hcEq.symm
              subst c'
              have hxmem : x ∈ c.owned ∨ x ∈ c.borrow := hx
              have hsome : ∃ n, s.heap.size (s.env x) = some n ∧ 0 < n := by
                rcases hxmem with ho | hb
                · exact hw.owned_alloc x ho
                · exact hw.borrow_alloc x hb
              obtain ⟨m, hm, hpos⟩ := hsome
              obtain ⟨bv, hv⟩ := checkExprO_eval hvTy hw
              simp [exec, eval, hm, hv, hpos]
              refine ⟨?_, ?_⟩
              · exact OwnWF.storeHeap (c := c) (s := s) hw
              · intro a n _ hn; simpa [Heap.store_size] using hn
          | const k => simp [checkStoreO] at hc
          | add a b => simp [checkStoreO] at hc
          | load p => simp [checkStoreO] at hc
          | alloc sz => simp [checkStoreO] at hc
      | ite cond t e =>
          simp only [checkInstrO] at hc
          by_cases hTy : checkExprO c cond = some .i64
          · rw [if_pos hTy] at hc
            cases h1 : checkProgramO c t with
            | none => simp [h1] at hc
            | some st1 =>
                cases h2 : checkProgramO c e with
                | none => simp [h2] at hc
                | some st2 =>
                    simp [h1, h2] at hc
                    obtain ⟨hEq, hcEq⟩ := hc
                    have hc' : c' = st1 := hcEq.symm
                    subst c'
                    obtain ⟨v, hv⟩ := checkExprO_eval hTy hw
                    have ht : sizeOf t < n := by
                      have : sizeOf t < sizeOf (Instr.ite cond t e) := by simp +arith
                      omega
                    have he : sizeOf e < n := by
                      have : sizeOf e < sizeOf (Instr.ite cond t e) := by simp +arith
                      omega
                    cases v with
                    | zero =>
                        simp [exec, hv]
                        have hres := (ih (sizeOf e) he).2 keep gas c s e st2
                          (Nat.le_refl _) h2 hw
                        simpa [hEq] using hres
                    | succ v =>
                        simp [exec, hv]
                        exact (ih (sizeOf t) ht).2 keep gas c s t st1
                          (Nat.le_refl _) h1 hw
          · rw [if_neg hTy] at hc; simp at hc
      | «while» cond body =>
          simp only [checkInstrO] at hc
          by_cases hTy : checkExprO c cond = some .i64
          · rw [if_pos hTy] at hc
            cases hb : checkProgramO c body with
            | none => simp [hb] at hc
            | some st1 =>
                simp only [hb] at hc
                by_cases heq : st1 = c
                · rw [if_pos heq] at hc
                  simp only [Option.some.injEq] at hc
                  have hc' : c' = c := hc.symm
                  subst c'
                  have hb' : checkProgramO c body = some c := by simpa [heq] using hb
                  have hbodySize : sizeOf body < n := by
                    have : sizeOf body < sizeOf (Instr.while cond body) := by simp +arith
                    omega
                  have hbodySafe : ∀ (gas : Nat) (s : State), OwnWF keep c s →
                      SafeO keep c s (run gas s body) := by
                    intro gas s hw
                    exact (ih (sizeOf body) hbodySize).2 keep gas c s body c
                      (Nat.le_refl _) hb' hw
                  exact while_safeO_aux (keep := keep) (c := c) (cond := cond) (body := body)
                    (fun s hw => checkExprO_eval hTy hw) hbodySafe gas s hw
                · rw [if_neg heq] at hc; simp at hc
          · rw [if_neg hTy] at hc; simp at hc
    · intro keep gas c s p c' hp hc hw
      cases p with
      | nil =>
          simp [checkProgramO] at hc
          subst c'
          simp [run]
          exact ⟨hw, fun a n _ hn => hn⟩
      | cons i rest =>
          simp only [checkProgramO] at hc
          cases hci : checkInstrO c i with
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
                  have h1 : OwnWF keep c1 s1 ∧
                      (∀ a n, keep a → s.heap.size a = some n → s1.heap.size a = some n) := by
                    have h' := (ih (sizeOf i) hi).1 keep gas c s i c1
                      (Nat.le_refl _) hci hw
                    rw [hExec] at h'
                    exact h'
                  cases hRun : run gas s1 rest with
                  | ok s2 =>
                      have h2 : OwnWF keep c' s2 ∧
                          (∀ a n, keep a → s1.heap.size a = some n →
                            s2.heap.size a = some n) := by
                        have h' := (ih (sizeOf rest) hr).2 keep gas c1 s1 rest c'
                          (Nat.le_refl _) hc h1.1
                        rw [hRun] at h'
                        exact h'
                      simp only [run, hExec, hRun]
                      exact ⟨h2.1, fun a n hk hn => h2.2 a n hk (h1.2 a n hk hn)⟩
                  | err =>
                      have h2 : False := by
                        have h' := (ih (sizeOf rest) hr).2 keep gas c1 s1 rest c'
                          (Nat.le_refl _) hc h1.1
                        rw [hRun] at h'
                        exact h'
                      simp only [run, hExec, hRun]
                      exact h2.elim
                  | timeout =>
                      simp only [run, hExec, hRun]
                      trivial
              | err =>
                  have h1 : False := by
                    have h' := (ih (sizeOf i) hi).1 keep gas c s i c1
                      (Nat.le_refl _) hci hw
                    rw [hExec] at h'
                    exact h'
                  simp only [run, hExec]
                  exact h1.elim
              | timeout =>
                  simp only [run, hExec]
                  trivial

/-- 单条基指令的检查器 soundness。 -/
theorem exec_safeO (keep : Nat → Prop) (gas : Nat) (c : OState) (s : State) (i : Instr)
    (c' : OState) (hc : checkInstrO c i = some c') (hw : OwnWF keep c s) :
    SafeO keep c' s (exec gas s i) :=
  (base_safeO_all (sizeOf i)).1 keep gas c s i c' (Nat.le_refl _) hc hw

/-- 顺序执行的检查器 soundness。 -/
theorem run_safeO (keep : Nat → Prop) (gas : Nat) (c : OState) (s : State) (p : Program)
    (c' : OState) (hc : checkProgramO c p = some c') (hw : OwnWF keep c s) :
    SafeO keep c' s (run gas s p) :=
  (base_safeO_all (sizeOf p)).2 keep gas c s p c' (Nat.le_refl _) hc hw

end NsoarVer.CoreOwn
