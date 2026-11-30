import NsoarVer.Core.FnBaseSoundness

namespace NsoarVer.CoreFn

open NsoarVer.Core

/-! ## 检查器方程（便于分情形推理） -/

@[simp] theorem checkFBody_nil (m : Module) (st : CState) : checkFBody m st [] = none := rfl

@[simp] theorem checkFBody_ret_single (m : Module) (st : CState) (e : Expr) :
    checkFBody m st [.ret e] = checkFInstr m st (.ret e) := rfl

@[simp] theorem checkFBody_ret_cons (m : Module) (st : CState) (e : Expr) (i : FInstr)
    (rest : List FInstr) : checkFBody m st (.ret e :: i :: rest) = none := rfl

@[simp] theorem checkFInstr_base (m : Module) (st : CState) (i : Instr) :
    checkFInstr m st (.base i) = checkInstr st i := rfl

@[simp] theorem checkFInstr_ret (m : Module) (st : CState) (e : Expr) :
    checkFInstr m st (.ret e) = (if checkExpr st e = some .i64 then some st else none) := rfl

@[simp] theorem checkFInstr_call (m : Module) (st : CState) (f : Nat) (args : List Expr) (x : Nat) :
    checkFInstr m st (.call f args x) =
      (if has st.live x then none
       else match lookupFun m.funs f with
            | none => none
            | some fn =>
                if args.length ≠ fn.params.length then none
                else if args.all (fun e => checkExpr st e = some .i64) then
                  some { live := eraseVar st.live x, scal := addVar (eraseVar st.scal x) x }
                else none) := rfl

theorem checkFBody_cons_base (m : Module) (st : CState) (i : Instr) (rest : List FInstr) :
    checkFBody m st (.base i :: rest) =
      (match checkInstr st i with
       | none => none
       | some st1 => checkFBody m st1 rest) := rfl

theorem checkFBody_cons_call (m : Module) (st : CState) (f : Nat) (args : List Expr) (x : Nat)
    (rest : List FInstr) :
    checkFBody m st (.call f args x :: rest) =
      (match checkFInstr m st (.call f args x) with
       | none => none
       | some st1 => checkFBody m st1 rest) := rfl

/-! ## 提取辅助 -/

theorem lookupFun_mem {fs : List Fun} {f : Nat} {fn : Fun}
    (h : lookupFun fs f = some fn) : fn ∈ fs := by
  induction fs with
  | nil => simp [lookupFun] at h
  | cons g gs ih =>
      simp only [lookupFun] at h
      by_cases hg : g.name = f
      · rw [if_pos hg] at h
        have hgf : g = fn := by simpa using h
        subst hgf
        exact List.mem_cons_self
      · rw [if_neg hg] at h
        exact List.mem_cons_of_mem g (ih h)

theorem nodup_append_singleton {l : List Nat} {r : Nat} (h : l.Nodup) (hr : r ∉ l) :
    (l ++ [r]).Nodup := by
  induction l with
  | nil => simp
  | cons a as ih =>
      change (a :: (as ++ [r])).Nodup
      rw [List.nodup_cons] at h ⊢
      obtain ⟨ha, has⟩ := h
      have hra : r ∉ as := by
        intro hmem
        exact hr (List.mem_cons_of_mem a hmem)
      refine ⟨?_, ih has hra⟩
      intro hmem
      rw [List.mem_append] at hmem
      rcases hmem with hmem | hmem
      · exact ha hmem
      · rw [List.mem_singleton] at hmem
        subst hmem
        exact hr List.mem_cons_self

theorem checkFun_spec {m : Module} {fn : Fun} (h : checkFun m fn = true) :
    fn.params.Nodup ∧ fn.result ∉ fn.params ∧
      ∃ c', checkFBody m { live := [], scal := fn.params ++ [fn.result] } fn.body = some c' ∧
        c'.live = [] := by
  unfold checkFun at h
  simp only [Bool.and_eq_true, nodupB_eq_true] at h
  obtain ⟨⟨hnd, hres⟩, hbody⟩ := h
  have hres' : fn.result ∉ fn.params := by
    have hf : has fn.params fn.result = false := by simpa using hres
    exact has_eq_false.mp hf
  split at hbody
  · rename_i c' hc'
    exact ⟨hnd, hres', c', hc', by simpa [isNilB_eq_true] using hbody⟩
  · simp at hbody

theorem checkModule_spec {m : Module} (h : checkModule m = true) :
    (∀ fn ∈ m.funs, checkFun m fn = true) ∧
      ∃ c', checkFBody m CState.empty m.main = some c' ∧ c'.live = [] := by
  unfold checkModule at h
  simp only [Bool.and_eq_true, List.all_eq_true] at h
  obtain ⟨hfuns, hbody⟩ := h
  refine ⟨hfuns, ?_⟩
  split at hbody
  · rename_i c' hc'
    exact ⟨c', hc', by simpa [isNilB_eq_true] using hbody⟩
  · simp at hbody

/-- call 指令检查通过的全部契约。 -/
theorem checkFInstr_call_spec {m : Module} {c : CState} {f : Nat} {args : List Expr} {x : Nat}
    {cNew : CState} (h : checkFInstr m c (.call f args x) = some cNew) :
    x ∉ c.live ∧
      ∃ fn, lookupFun m.funs f = some fn ∧ args.length = fn.params.length ∧
        (∀ e ∈ args, checkExpr c e = some .i64) ∧
        cNew = { live := eraseVar c.live x, scal := addVar (eraseVar c.scal x) x } := by
  rw [checkFInstr_call] at h
  by_cases hlive : has c.live x
  · rw [if_pos hlive] at h
    simp at h
  · have hx : x ∉ c.live := by intro hm; exact hlive (has_eq_true.mpr hm)
    rw [if_neg hlive] at h
    cases hlook : lookupFun m.funs f with
    | none => rw [hlook] at h; simp at h
    | some fn =>
      simp only [hlook] at h
      by_cases hlen : args.length = fn.params.length
      · have hne : ¬ (args.length ≠ fn.params.length) := by intro hh; exact hh hlen
        rw [if_neg hne] at h
        by_cases hall : args.all (fun e => checkExpr c e = some .i64) = true
        · rw [if_pos hall] at h
          simp only [Option.some.injEq] at h
          refine ⟨hx, fn, rfl, hlen, ?_, h.symm⟩
          intro e he
          simpa using (List.all_eq_true.mp hall e he)
        · rw [if_neg hall] at h
          simp at h
      · have hne : args.length ≠ fn.params.length := hlen
        rw [if_pos hne] at h
        simp at h

/-! ## 实参求值 -/

/-- 检查通过的全部实参在 FnWF 下求值成功，且不改堆/环境。 -/
theorem evalArgs_sound {floor : Nat} {c : CState} {s : State} {args : List Expr}
    (h : ∀ e ∈ args, checkExpr c e = some .i64) (hw : FnWF floor c s) :
    ∃ vals, evalArgs args s = some (vals, s) ∧ vals.length = args.length := by
  induction args with
  | nil => exact ⟨[], rfl, rfl⟩
  | cons e es ih =>
      have he : checkExpr c e = some .i64 := h e List.mem_cons_self
      have hes : ∀ x ∈ es, checkExpr c x = some .i64 :=
        fun x hx => h x (List.mem_cons_of_mem e hx)
      obtain ⟨v, hv⟩ := checkExpr_eval_fn he hw
      obtain ⟨vals, hvals, hlen⟩ := ih hes
      refine ⟨v :: vals, ?_, ?_⟩
      · simp [evalArgs, hv, hvals]
      · simp [hlen]

/-! ## 堆低位保持：基指令 -/

/-- 循环的低位保持核心：条件不改堆；体在任意 fuel 下保持低位堆；
    每轮只可能影响 ≥ floor 的地址。对 fuel 强归纳。 -/
theorem while_low_aux {floor : Nat} {c : CState} {cond : Expr} {body : Program}
    (hcond : ∀ (s : State), FnWF floor c s → ∃ v, eval s cond = some (v, s))
    (hbodySafe : ∀ (gas : Nat) (s : State), FnWF floor c s → SafeFn floor c (run gas s body))
    (hbodyLow : ∀ (gas : Nat) (s : State), FnWF floor c s → ∀ (s1 : State),
        run gas s body = .ok s1 → ∀ a, a < floor → s1.heap.size a = s.heap.size a) :
    ∀ (gas : Nat) (s : State), FnWF floor c s → ∀ (s1 : State),
      exec gas s (.while cond body) = .ok s1 →
        ∀ a, a < floor → s1.heap.size a = s.heap.size a := by
  intro gas
  induction gas using Nat.strongRecOn with
  | _ gas ih =>
    intro s hw s1 hexec a ha
    by_cases hg : gas = 0
    · subst hg
      rw [exec_while_eq] at hexec
      simp at hexec
    · obtain ⟨v, hv⟩ := hcond s hw
      rw [exec_while_eq] at hexec
      rw [if_neg hg] at hexec
      simp only [hv] at hexec
      cases v with
      | zero =>
          simp only [Outcome.ok.injEq] at hexec
          subst hexec
          rfl
      | succ v =>
          cases hr : run (gas - 1) s body with
          | err => simp [hr] at hexec
          | timeout => simp [hr] at hexec
          | ok s2 =>
              simp only [hr] at hexec
              have hlow := hbodyLow (gas - 1) s hw s2 hr a ha
              have hw2 : FnWF floor c s2 := by
                simpa [hr] using hbodySafe (gas - 1) s hw
              exact (ih (gas - 1) (by omega) s2 hw2 s1 hexec a ha).trans hlow

/-- 基指令/程序只释放 `live` 变量（地址 ≥ floor）且只在 `heap.next`（≥ floor）
    分配，因此地址 `< floor` 的堆对象不变。 -/
theorem base_low_all (n : Nat) :
    (∀ (floor : Nat) (gas : Nat) (c : CState) (s : State) (i : Instr) (c' : CState)
        (s1 : State),
        sizeOf i ≤ n → checkInstr c i = some c' → FnWF floor c s →
          exec gas s i = .ok s1 → ∀ a, a < floor → s1.heap.size a = s.heap.size a) ∧
    (∀ (floor : Nat) (gas : Nat) (c : CState) (s : State) (p : Program) (c' : CState)
        (s1 : State),
        sizeOf p ≤ n → checkProgram c p = some c' → FnWF floor c s →
          run gas s p = .ok s1 → ∀ a, a < floor → s1.heap.size a = s.heap.size a) := by
  induction n using Nat.strongRecOn with
  | _ n ih =>
    constructor
    · intro floor gas c s i c' s1 hi hc hw hrun a ha
      have hnext : a < s.heap.next := by
        have hfle : floor ≤ s.heap.next := hw.floor_le_next
        omega
      have hane : a ≠ s.heap.next := Nat.ne_of_lt hnext
      cases i with
      | skip =>
          simp [checkInstr] at hc
          subst c'
          simp [exec] at hrun
          cases hrun
          rfl
      | set x e =>
          simp only [checkInstr] at hc
          by_cases hlive : has c.live x
          · simp [checkSet, hlive] at hc
          · have hx : x ∉ c.live := by intro hm; exact hlive (has_eq_true.mpr hm)
            cases e with
            | alloc sz =>
                simp [checkSet, hlive] at hc
                obtain ⟨⟨_hTy, hPos⟩, _hcEq⟩ := hc
                obtain ⟨k, _hk, heval⟩ := positiveConst_eval hPos s
                simp [exec, eval, heval] at hrun
                cases hrun
                simp [Heap.alloc_size, hane, State.setVar]
            | const k =>
                simp [checkSet, hlive] at hc
                obtain ⟨hTy, _hcEq⟩ := hc
                obtain ⟨v, hv⟩ := checkExpr_eval_fn hTy hw
                simp [exec, hv] at hrun
                cases hrun
                rfl
            | var y =>
                simp [checkSet, hlive] at hc
                obtain ⟨hTy, _hcEq⟩ := hc
                obtain ⟨v, hv⟩ := checkExpr_eval_fn hTy hw
                simp [exec, hv] at hrun
                cases hrun
                rfl
            | add a' b =>
                simp [checkSet, hlive] at hc
                obtain ⟨hTy, _hcEq⟩ := hc
                obtain ⟨v, hv⟩ := checkExpr_eval_fn hTy hw
                simp [exec, hv] at hrun
                cases hrun
                rfl
            | load p =>
                simp [checkSet, hlive] at hc
                obtain ⟨hTy, _hcEq⟩ := hc
                obtain ⟨v, hv⟩ := checkExpr_eval_fn hTy hw
                simp [exec, hv] at hrun
                cases hrun
                rfl
      | free e =>
          simp only [checkInstr] at hc
          cases e with
          | var x =>
              simp [checkFree] at hc
              obtain ⟨hx, _hcEq⟩ := hc
              obtain ⟨m, hm, _hpos⟩ := hw.live_alloc x hx
              have hge := hw.live_ge_floor x hx
              have hne : a ≠ s.env x := by omega
              simp [exec, eval, hm] at hrun
              cases hrun
              simp [Heap.free_size, hne]
          | const k => simp [checkFree] at hc
          | add a' b => simp [checkFree] at hc
          | load p => simp [checkFree] at hc
          | alloc sz => simp [checkFree] at hc
      | store p v =>
          simp only [checkInstr] at hc
          cases p with
          | var x =>
              simp [checkStore] at hc
              obtain ⟨⟨hx, hvTy⟩, _hcEq⟩ := hc
              obtain ⟨m, hm, hpos⟩ := hw.live_alloc x hx
              obtain ⟨bv, hv⟩ := checkExpr_eval_fn hvTy hw
              simp [exec, eval, hm, hv, hpos] at hrun
              cases hrun
              simp [Heap.store_size]
          | const k => simp [checkStore] at hc
          | add a' b => simp [checkStore] at hc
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
                    obtain ⟨v, hv⟩ := checkExpr_eval_fn hTy hw
                    have ht : sizeOf t < n := by
                      have : sizeOf t < sizeOf (Instr.ite cond t e) := by simp +arith
                      omega
                    have he : sizeOf e < n := by
                      have : sizeOf e < sizeOf (Instr.ite cond t e) := by simp +arith
                      omega
                    cases v with
                    | zero =>
                        simp [exec, hv] at hrun
                        exact (ih (sizeOf e) he).2 floor gas c s e st2 s1
                          (Nat.le_refl _) h2 hw hrun a ha
                    | succ v =>
                        simp [exec, hv] at hrun
                        exact (ih (sizeOf t) ht).2 floor gas c s t st1 s1
                          (Nat.le_refl _) h1 hw hrun a ha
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
                  have hc' : c' = c := by
                    simp only [Option.some.injEq] at hc
                    exact hc.symm
                  subst c'
                  have hb' : checkProgram c body = some c := by simpa [heq] using hb
                  have hbodySize : sizeOf body < n := by
                    have : sizeOf body < sizeOf (Instr.while cond body) := by simp +arith
                    omega
                  have hbodyLow : ∀ (gas : Nat) (s : State), FnWF floor c s → ∀ (s1 : State),
                      run gas s body = .ok s1 → ∀ a, a < floor →
                        s1.heap.size a = s.heap.size a := by
                    intro gas s hw s1 hr a' ha'
                    exact (ih (sizeOf body) hbodySize).2 floor gas c s body c s1 (Nat.le_refl _) hb' hw hr a' ha'
                  have hbodySafe : ∀ (gas : Nat) (s : State), FnWF floor c s →
                      SafeFn floor c (run gas s body) := by
                    intro gas s hw
                    exact run_safe_fn floor gas c s body c hb' hw
                  exact while_low_aux (floor := floor) (c := c) (cond := cond) (body := body)
                    (fun s hw => checkExpr_eval_fn hTy hw) hbodySafe hbodyLow gas s hw s1 hrun a ha
                · rw [if_neg heq] at hc
                  simp at hc
          · rw [if_neg hTy] at hc
            simp at hc
    · intro floor gas c s p c' s1 hp hc hw hrun a ha
      cases p with
      | nil =>
          simp [checkProgram] at hc
          subst c'
          simp [run] at hrun
          cases hrun
          rfl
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
              cases hexec : exec gas s i with
              | ok sM =>
                  have hlowi := (ih (sizeOf i) hi).1 floor gas c s i c1 sM
                    (Nat.le_refl _) hci hw hexec
                  have hwM : FnWF floor c1 sM := by
                    simpa [hexec] using (exec_safe_fn floor gas c s i c1 hci hw)
                  simp [run, hexec] at hrun
                  calc
                    s1.heap.size a = sM.heap.size a :=
                      (ih (sizeOf rest) hr).2 floor gas c1 sM rest c' s1
                        (Nat.le_refl _) hc hwM hrun a ha
                    _ = s.heap.size a := hlowi a ha
              | err =>
                  have : SafeFn floor c1 (.err) := by
                    simpa [hexec] using (exec_safe_fn floor gas c s i c1 hci hw)
                  simp [SafeFn] at this
              | timeout =>
                  simp [run, hexec] at hrun

/-- 单条基指令的低位保持。 -/
theorem exec_low_fn (floor : Nat) (gas : Nat) (c : CState) (s : State) (i : Instr) (c' : CState)
    (hci : checkInstr c i = some c') (hw : FnWF floor c s) (s1 : State)
    (hexec : exec gas s i = .ok s1) : ∀ a, a < floor → s1.heap.size a = s.heap.size a :=
  (base_low_all (sizeOf i)).1 floor gas c s i c' s1 (Nat.le_refl _) hci hw hexec

/-- 基程序的低位保持。 -/
theorem run_low_fn (floor : Nat) (gas : Nat) (c : CState) (s : State) (p : Program) (c' : CState)
    (hp : checkProgram c p = some c') (hw : FnWF floor c s) (s1 : State)
    (hrun : run gas s p = .ok s1) : ∀ a, a < floor → s1.heap.size a = s.heap.size a :=
  (base_low_all (sizeOf p)).2 floor gas c s p c' s1 (Nat.le_refl _) hp hw hrun

/-! ## 模块入口良构 -/

theorem FnWF.empty_init : FnWF 0 CState.empty initialState := by
  constructor <;> simp [CState.empty, initialState]

/-! ## 调用返回后恢复调用方 WF -/

/-- 被调函数返回后恢复调用方 WF。
    - 调用方 live 地址 < `calleeFloor`（调用前 `heap.next`），被调函数不动这些低位对象；
    - 被调函数出口 live 为空 ⇒ 地址 ≥ `calleeFloor` 的对象全部被释放；
    - 调用方环境在调用处恢复（`x := v` 写入标量）。
    得到调用指令检查后的状态 `{ live := eraseVar c.live x, scal := addVar ... }`。 -/
theorem FnWF.callRestore {callerFloor calleeFloor : Nat} {c : CState} {s : State}
    {c' : CState} {s2 : State}
    (hw : FnWF callerFloor c s) {x v : Nat} (hx : x ∉ c.live)
    (hceil : calleeFloor = s.heap.next)
    (hw2 : FnWF calleeFloor c' s2)
    (hlive2 : c'.live = [])
    (hlow : ∀ a, a < calleeFloor → s2.heap.size a = s.heap.size a) :
    FnWF callerFloor
      { live := eraseVar c.live x, scal := addVar (eraseVar c.scal x) x }
      { s2 with env := fun y => if y = x then v else s.env y } := by
  let s3 : State := { s2 with env := fun y => if y = x then v else s.env y }
  show FnWF callerFloor
      { live := eraseVar c.live x, scal := addVar (eraseVar c.scal x) x } s3
  constructor
  · exact nodup_eraseVar hw.live_nodup
  · exact nodup_addVar (nodup_eraseVar hw.scal_nodup)
  · intro y hy
    rw [mem_addVar] at hy
    rcases hy with rfl | hyOld
    · exact not_mem_eraseVar_self
    · rw [mem_eraseVar] at hyOld
      intro hyLive
      rw [mem_eraseVar] at hyLive
      exact hw.scal_not_live y hyOld.1 hyLive.1
  · intro y hy
    rw [mem_eraseVar] at hy
    obtain ⟨n, hn, hpos⟩ := hw.live_alloc y hy.1
    have hlt : s.env y < calleeFloor := by
      rw [hceil]; exact hw.live_lt_next y hy.1
    have hsame : s2.heap.size (s.env y) = s.heap.size (s.env y) := hlow (s.env y) hlt
    refine ⟨n, ?_, hpos⟩
    have hyne : y ≠ x := hy.2
    show s2.heap.size (if y = x then v else s.env y) = some n
    rw [if_neg hyne]
    exact hsame.trans hn
  · intro y z hy hz heq
    rw [mem_eraseVar] at hy hz
    apply hw.live_inj y z hy.1 hz.1
    have hyne : y ≠ x := hy.2
    have hzne : z ≠ x := hz.2
    have heq' : (if y = x then v else s.env y) = (if z = x then v else s.env z) := heq
    rw [if_neg hyne, if_neg hzne] at heq'
    exact heq'
  · intro y hy
    rw [mem_eraseVar] at hy
    show callerFloor ≤ (if y = x then v else s.env y)
    rw [if_neg hy.2]
    exact hw.live_ge_floor y hy.1
  · intro y hy
    rw [mem_eraseVar] at hy
    show (if y = x then v else s.env y) < s2.heap.next
    rw [if_neg hy.2]
    have hlt : s.env y < calleeFloor := by
      rw [hceil]; exact hw.live_lt_next y hy.1
    have hle : calleeFloor ≤ s2.heap.next := hw2.floor_le_next
    omega
  · intro a n hn
    show a < s2.heap.next
    exact hw2.heap_lt_next a n hn
  · show callerFloor ≤ s2.heap.next
    have h1 : callerFloor ≤ s.heap.next := hw.floor_le_next
    have h2 : calleeFloor ≤ s2.heap.next := hw2.floor_le_next
    omega
  · intro a n hge hn
    have hn2 : s2.heap.size a = some n := hn
    by_cases hcal : calleeFloor ≤ a
    · exfalso
      obtain ⟨y, hy, _⟩ := hw2.heap_high_owned a n hcal hn2
      rw [hlive2] at hy
      exact List.not_mem_nil hy
    · have halt : a < calleeFloor := by omega
      have hsame : s2.heap.size a = s.heap.size a := hlow a halt
      have hsOld : s.heap.size a = some n := by rw [← hsame]; exact hn2
      obtain ⟨y, hy, hyenv⟩ := hw.heap_high_owned a n hge hsOld
      have hyne : y ≠ x := by intro h; subst h; exact hx hy
      refine ⟨y, ?_, ?_⟩
      · rw [mem_eraseVar]; exact ⟨hy, hyne⟩
      · show (if y = x then v else s.env y) = a
        rw [if_neg hyne]
        exact hyenv

/-! ## 函数体大步语义的 soundness -/

/-- 函数体运行结果的安全性：不进入 `err`；正常返回时保持 FnWF，
    且地址 `< floor` 的堆对象不变（供调用方恢复 WF）。 -/
def BodyOk (gas : Nat) (m : Module) (floor : Nat) (c' : CState) (s : State)
    (prog : List FInstr) : Prop :=
  runBody gas m s prog ≠ .err ∧
    (∀ v s', runBody gas m s prog = .ret v s' → FnWF floor c' s' ∧
      ∀ a, a < floor → s'.heap.size a = s.heap.size a)

theorem runBody_safe_aux (gas : Nat)
    (ihGas : ∀ gas' : Nat, gas' < gas → ∀ (m : Module), checkModule m = true →
      ∀ (floor : Nat) (c : CState) (s : State) (prog : List FInstr) (c' : CState),
        checkFBody m c prog = some c' → FnWF floor c s →
        BodyOk gas' m floor c' s prog) :
    ∀ (m : Module), checkModule m = true →
    ∀ (n : Nat) (floor : Nat) (c : CState) (s : State) (prog : List FInstr) (c' : CState),
      sizeOf prog ≤ n → checkFBody m c prog = some c' → FnWF floor c s →
      BodyOk gas m floor c' s prog := by
  intro m hmod n
  have hfuns : ∀ fn ∈ m.funs, checkFun m fn = true := (checkModule_spec hmod).1
  induction n using Nat.strongRecOn with
  | _ n ih =>
    intro floor c s prog c' hsize hc hw
    cases prog with
    | nil => simp [checkFBody] at hc
    | cons instr rest =>
      cases instr with
      | ret e =>
        cases rest with
        | nil =>
          rw [checkFBody_ret_single] at hc
          simp only [checkFInstr_ret] at hc
          by_cases hty : checkExpr c e = some .i64
          · rw [if_pos hty] at hc
            have hcc : c = c' := by injection hc
            subst c'
            obtain ⟨v, hv⟩ := checkExpr_eval_fn hty hw
            have hrun : runBody gas m s [.ret e] = .ret v s := by simp [runBody, hv]
            refine ⟨?_, ?_⟩
            · rw [hrun]; simp
            · intro v' s' heq
              rw [hrun] at heq
              cases heq
              exact ⟨hw, fun a _ => rfl⟩
          · rw [if_neg hty] at hc
            simp at hc
        | cons j rest' =>
          rw [checkFBody_ret_cons] at hc
          simp at hc
      | base i =>
        rw [checkFBody_cons_base] at hc
        cases hci : checkInstr c i with
        | none => rw [hci] at hc; simp at hc
        | some c1 =>
          simp only [hci] at hc
          have hrestSize : sizeOf rest < n := by
            have : sizeOf rest < sizeOf (FInstr.base i :: rest) := by simp +arith
            omega
          cases hexec : exec gas s i with
          | ok s1 =>
            have hw1 : FnWF floor c1 s1 := by
              simpa [hexec] using (exec_safe_fn floor gas c s i c1 hci hw)
            have hlow1 := exec_low_fn floor gas c s i c1 hci hw s1 hexec
            have hbody := ih (sizeOf rest) hrestSize floor c1 s1 rest c'
              (Nat.le_refl _) hc hw1
            have hrun : runBody gas m s (.base i :: rest) = runBody gas m s1 rest := by
              simp [runBody, hexec]
            refine ⟨?_, ?_⟩
            · rw [hrun]; exact hbody.1
            · intro v s' heq
              rw [hrun] at heq
              obtain ⟨hwf, hlowR⟩ := hbody.2 v s' heq
              refine ⟨hwf, fun a ha => ?_⟩
              rw [hlowR a ha]
              exact hlow1 a ha
          | err =>
            exfalso
            have hs := exec_safe_fn floor gas c s i c1 hci hw
            rw [hexec] at hs
            exact hs
          | timeout =>
            have hrun : runBody gas m s (.base i :: rest) = .timeout := by
              simp [runBody, hexec]
            refine ⟨?_, ?_⟩
            · rw [hrun]; simp
            · intro v s' heq; rw [hrun] at heq; simp at heq
      | call f args x =>
        rw [checkFBody_cons_call] at hc
        cases hci : checkFInstr m c (.call f args x) with
        | none => rw [hci] at hc; simp at hc
        | some cNew =>
          simp only [hci] at hc
          obtain ⟨hx, fn, hlook, hlen, hall, hceq⟩ := checkFInstr_call_spec hci
          have hfn : checkFun m fn = true := hfuns fn (lookupFun_mem hlook)
          obtain ⟨hnd, hres, cCal', hcCal, hliveCal⟩ := checkFun_spec hfn
          have hrestSize : sizeOf rest < n := by
            have : sizeOf rest < sizeOf (FInstr.call f args x :: rest) := by simp +arith
            omega
          by_cases hg0 : gas = 0
          · have hrun : runBody gas m s (.call f args x :: rest) = .timeout := by
              simp [runBody, hg0]
            refine ⟨?_, ?_⟩
            · rw [hrun]; simp
            · intro v s' heq; rw [hrun] at heq; simp at heq
          · have hpos : 0 < gas := Nat.pos_of_ne_zero hg0
            obtain ⟨vals, hvals, hvlen⟩ := evalArgs_sound hall hw
            have hvalLen : vals.length = fn.params.length := by rw [hvlen, hlen]
            let calleeFloor : Nat := s.heap.next
            let sc : State := { s with env := bindParams fn.params vals }
            let cCal : CState := { live := [], scal := fn.params ++ [fn.result] }
            have hscHeap : sc.heap = s.heap := rfl
            have hnd' : (fn.params ++ [fn.result]).Nodup := nodup_append_singleton hnd hres
            have hfloorEq : calleeFloor = sc.heap.next := by simp [calleeFloor, sc]
            have hheapLt : ∀ a nn, sc.heap.size a = some nn → a < sc.heap.next := by
              intro a nn hn
              rw [hscHeap] at hn ⊢
              exact hw.heap_lt_next a nn hn
            have hwEntry : FnWF calleeFloor cCal sc :=
              FnWF.calleeEntry (s := sc) (params := fn.params ++ [fn.result])
                hnd' hfloorEq hheapLt
            have hcalSafe := ihGas (gas - 1) (by omega) m hmod calleeFloor cCal sc
              fn.body cCal' hcCal hwEntry
            cases hcr : runBody (gas - 1) m sc fn.body with
            | err =>
              exfalso
              have hne := hcalSafe.1
              rw [hcr] at hne
              exact hne rfl
            | timeout =>
              have hrun : runBody gas m s (.call f args x :: rest) = .timeout := by
                simp [runBody, hg0, hvals, hlook, hvalLen, sc, hcr]
              refine ⟨?_, ?_⟩
              · rw [hrun]; simp
              · intro v s' heq; rw [hrun] at heq; simp at heq
            | ret v s2 =>
              obtain ⟨hw2, hlowCal⟩ := hcalSafe.2 v s2 hcr
              have hceil : calleeFloor = s.heap.next := by simpa [sc] using hfloorEq
              have hlow : ∀ a, a < calleeFloor → s2.heap.size a = s.heap.size a := by
                intro a ha
                have := hlowCal a ha
                simpa [sc] using this
              let s3 : State := { s2 with env := fun y => if y = x then v else s.env y }
              have hw3 : FnWF floor cNew s3 := by
                rw [hceq]
                exact FnWF.callRestore (s := s) (s2 := s2) (c := c) (c' := cCal')
                  hw hx hceil hw2 hliveCal hlow
              have hbody := ih (sizeOf rest) hrestSize floor cNew s3 rest c'
                (Nat.le_refl _) hc hw3
              have hrun : runBody gas m s (.call f args x :: rest) = runBody gas m s3 rest := by
                simp [runBody, hg0, hvals, hlook, hvalLen, sc, s3, hcr]
              refine ⟨?_, ?_⟩
              · rw [hrun]; exact hbody.1
              · intro v' s' heq
                rw [hrun] at heq
                obtain ⟨hwf, hlowR⟩ := hbody.2 v' s' heq
                refine ⟨hwf, fun a ha => ?_⟩
                rw [hlowR a ha]
                have hfle : floor ≤ calleeFloor := by
                  rw [hceil]; exact hw.floor_le_next
                have halt : a < calleeFloor := by omega
                have hlowCal' : s2.heap.size a = s.heap.size a := by
                  have := hlowCal a halt
                  simpa [sc] using this
                simpa [s3] using hlowCal'

/-- 所有通过检查的函数体在任意燃料下都不 err；正常返回保持 FnWF 且不动低位堆。 -/
theorem runBody_safe (gas : Nat) :
    ∀ (m : Module), checkModule m = true →
    ∀ (floor : Nat) (c : CState) (s : State) (prog : List FInstr) (c' : CState),
      checkFBody m c prog = some c' → FnWF floor c s →
      BodyOk gas m floor c' s prog := by
  induction gas using Nat.strongRecOn with
  | _ gas ihGas =>
    intro m hmod floor c s prog c' hc hw
    exact runBody_safe_aux gas (fun gas' hlt => ihGas gas' hlt) m hmod
      (sizeOf prog) floor c s prog c' (Nat.le_refl _) hc hw

/-! ## 模块 soundness -/

theorem checkModule_sound {m : Module} {gas : Nat} (h : checkModule m = true) :
    runModule gas m ≠ .err := by
  obtain ⟨_, c', hc, _hlive⟩ := checkModule_spec h
  have hbody := runBody_safe gas m h 0 CState.empty initialState m.main c' hc
    FnWF.empty_init
  intro herr
  cases hrun : runBody gas m initialState m.main with
  | err => exact hbody.1 hrun
  | ret v s => simp [runModule, hrun] at herr
  | timeout => simp [runModule, hrun] at herr

/-- 主函数正常返回时：堆为空（无泄漏），且返回值是 `mainResult` 的最终值。 -/
theorem checkModule_ret_no_leak {m : Module} {gas : Nat} (h : checkModule m = true)
    {v : Nat} {s : State} (hrun : runModule gas m = .ret v s) :
    (∀ a, s.heap.size a = none) ∧ v = s.env m.mainResult := by
  obtain ⟨_, c', hc, hlive⟩ := checkModule_spec h
  have hbody := runBody_safe gas m h 0 CState.empty initialState m.main c' hc
    FnWF.empty_init
  cases hrunB : runBody gas m initialState m.main with
  | err => exact absurd hrunB hbody.1
  | timeout => simp [runModule, hrunB] at hrun
  | ret v0 s0 =>
    have hrm : runModule gas m = .ret (s0.env m.mainResult) s0 := by
      simp [runModule, hrunB]
    rw [hrm] at hrun
    cases hrun
    obtain ⟨hw, _hlow⟩ := hbody.2 v0 s hrunB
    refine ⟨?_, rfl⟩
    intro a
    cases hs : s.heap.size a with
    | none => rfl
    | some n =>
      exfalso
      obtain ⟨y, hy, _⟩ := hw.heap_high_owned a n (Nat.zero_le a) hs
      rw [hlive] at hy
      exact List.not_mem_nil hy

end NsoarVer.CoreFn
