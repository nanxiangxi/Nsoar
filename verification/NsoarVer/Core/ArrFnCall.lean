import NsoarVer.Core.ArrFnSoundness

/-!
# B6b：数组层的函数调用（第一阶段：标量参数/标量返回）

本层把 B6 的自包含数组层接入函数调用：

- 函数只有**标量参数**；返回可以是标量，或（第二阶段）静态长度 0 的
  拥有型数组；数组只作为函数内部资源出现；
- 被调函数在**独立的新堆**上运行（`initA`），因此调用方数组/对象不会
  被被调看见或释放；标量返回后调用方堆完全不变；空数组返回在调用方堆
  新分配一个空数组（不共享被调堆）；
- 函数检查从空所有权状态开始，出口要求对象/数组/借用全为空——即函数
  内部申请的数组必须在内部释放；
- `call` 在调用方只写一个标量，因此不改变调用方的所有权状态。

这是 B6b 的第一阶段。owned 数组参数/数组返回（跨函数所有权转移）与
后端 lowering 是后续阶段；本层**不**宣称 M1-B 或 M1 完成。
-/

namespace NsoarVer.CoreArr

open NsoarVer.Core

/-! ## 指令与函数 -/

/-- 数组层的函数指令：基指令复用 B6，`call` 只返回标量。 -/
inductive ACInstr where
  | base (i : AInstr)
  | call (f : Nat) (args : List Nat) (x : Nat)

/-- 函数：标量参数、标量结果变量。`result` 在函数体结束时从环境读取。 -/
structure AFun where
  name : Nat
  params : List Nat
  result : Nat
  retArray : Bool := false
  body : List ACInstr

structure AModuleC where
  funs : List AFun
  main : List ACInstr
  mainResult : Nat

def lookupFunC : List AFun → Nat → Option AFun
  | [], _ => none
  | g :: gs, f => if g.name = f then some g else lookupFunC gs f

theorem lookupFunC_mem {funs : List AFun} {f : Nat} {fn : AFun}
    (h : lookupFunC funs f = some fn) : fn ∈ funs := by
  induction funs with
  | nil => simp [lookupFunC] at h
  | cons g gs ih =>
      simp only [lookupFunC] at h
      by_cases hg : g.name = f
      · simp [hg] at h
        subst h
        exact List.mem_cons_self
      · simp [hg] at h
        exact List.mem_cons_of_mem g (ih h)

/-- 按位置绑定形参；未绑定的名字默认 0。 -/
def lookupParam : List Nat → List Nat → Nat → Option Nat
  | [], _, _ => none
  | p :: ps, v :: vs, y => if y = p then some v else lookupParam ps vs y
  | _ :: ps, [], y => lookupParam ps [] y

def bindParams (ps vs : List Nat) : Nat → Nat :=
  fun y => (lookupParam ps vs y).getD 0

/-! ## 大步语义 -/

/-- 顺序执行的结果：正常走完 / 错误 / 超时。函数返回值由外层读取。 -/
inductive POutcome where
  | ok (s : AState)
  | err
  | timeout

/-- 大步执行：`gas` 约束调用深度；每次调用消耗 1。被调函数在新堆
    `initA` 上运行，只把标量结果写回调用方环境。 -/
def runProgAC (gas : Nat) (m : AModuleC) (s : AState) : List ACInstr → POutcome
  | [] => .ok s
  | .base i :: rest =>
      match stepA s i with
      | none => .err
      | some s1 => runProgAC gas m s1 rest
  | .call f args x :: rest =>
      if gas = 0 then .timeout
      else
        match lookupFunC m.funs f with
        | none => .err
        | some fn =>
            if args.length ≠ fn.params.length then .err
            else
              let calleeState : AState :=
                { initA with env := bindParams fn.params (args.map s.env) }
              match runProgAC (gas - 1) m calleeState fn.body with
              | .ok sc =>
                  let s1 := if fn.retArray then s.allocArrTo x 0
                            else s.setVar x (sc.env fn.result)
                  runProgAC gas m s1 rest
              | .err => .err
              | .timeout => .timeout
termination_by prog => (gas, sizeOf prog)

/-- 函数体执行：正常走完时读取结果变量。 -/
def runBodyAC (gas : Nat) (m : AModuleC) (fn : AFun) (s : AState) : POutcome :=
  runProgAC gas m s fn.body

/-- 模块入口：执行 `main`，返回结果变量值与最终状态。 -/
def runModuleAC (gas : Nat) (m : AModuleC) : Option (Nat × AState) :=
  match runProgAC gas m initA m.main with
  | .ok s => some (s.env m.mainResult, s)
  | .err => none
  | .timeout => none

def runValueAC (gas : Nat) (m : AModuleC) : Option Nat :=
  (runModuleAC gas m).map Prod.fst

/-! ## 检查器 -/

/-- 单条指令检查。`call` 要求结果变量可绑定且函数存在、实参个数匹配；
    调用方所有权状态不变（只写标量）。 -/
def checkInstrAC (m : AModuleC) (c : ACState) : ACInstr → Option ACState
  | .base i => checkInstrA c i
  | .call f args x =>
      if bindable c x then
        match lookupFunC m.funs f with
        | none => none
        | some fn =>
            if args.length = fn.params.length then
              some (if fn.retArray then c.addArray x else c.addScalar x)
            else none
      else none

def checkProgAC (m : AModuleC) (c : ACState) : List ACInstr → Option ACState
  | [] => some c
  | i :: rest =>
      match checkInstrAC m c i with
      | none => none
      | some c1 => checkProgAC m c1 rest

/-- 函数体检查：从空状态开始执行到函数体末尾，返回出口状态。 -/
def checkFunShape (m : AModuleC) (fn : AFun) : Option ACState :=
  checkProgAC m ACState.empty fn.body

/-- 函数出口检查：标量函数要求出口全空；数组返回函数要求结果是一个
    静态长度 0 的拥有型数组，且其它资源全空。 -/
def checkFunExit (m : AModuleC) (fn : AFun) (c : ACState) : Bool :=
  if fn.retArray then
    has c.arrays fn.result &&
    (lenOf c.alen fn.result == 0) &&
    (let c' := { c with arrays := eraseVar c.arrays fn.result }
     nilB c'.owned && nilB c'.arrays && nilB (borrowVars c'.borrow))
  else
    nilB c.owned && nilB c.arrays && nilB (borrowVars c.borrow)

def checkFunAC (m : AModuleC) (fn : AFun) : Bool :=
  match checkFunShape m fn with
  | some c => checkFunExit m fn c
  | none => false

/-- 模块检查：所有函数通过，且 main 出口为空。 -/
def checkModuleAC (m : AModuleC) : Bool :=
  m.funs.all (fun fn => checkFunAC m fn) &&
  (match checkProgAC m ACState.empty m.main with
   | some c => nilB c.owned && nilB c.arrays && nilB (borrowVars c.borrow)
   | none => false)

/-- 从模块检查结果提取每个被查函数的出口状态。 -/
theorem checkModuleAC_hall {m : AModuleC} (h : checkModuleAC m = true) :
    ∀ f fn, lookupFunC m.funs f = some fn → ∃ c, checkFunShape m fn = some c := by
  intro f fn hlook
  have hmem : fn ∈ m.funs := lookupFunC_mem hlook
  simp only [checkModuleAC, Bool.and_eq_true] at h
  have hall : m.funs.all (fun fn => checkFunAC m fn) = true := h.1
  have hfn : checkFunAC m fn = true := (List.all_eq_true.mp hall) fn hmem
  unfold checkFunAC at hfn
  cases hshape : checkFunShape m fn with
  | none => simp [hshape] at hfn
  | some c => exact ⟨c, rfl⟩

theorem checkModuleAC_main {m : AModuleC} (h : checkModuleAC m = true) :
    ∃ c, checkProgAC m ACState.empty m.main = some c ∧
      nilB c.owned = true ∧ nilB c.arrays = true ∧ nilB (borrowVars c.borrow) = true := by
  simp only [checkModuleAC, Bool.and_eq_true] at h
  have hmain := h.2
  cases hc : checkProgAC m ACState.empty m.main with
  | none => simp [hc] at hmain
  | some c =>
      simp only [hc] at hmain
      have hh : (nilB c.owned && nilB c.arrays && nilB (borrowVars c.borrow)) = true := hmain
      simp only [Bool.and_eq_true] at hh
      exact ⟨c, rfl, hh.1.1, hh.1.2, hh.2⟩

/-- 空所有权状态下，环境如何都不影响良构（空堆）。 -/
theorem ArrWF.empty_any_env (env : Nat → Nat) :
    ArrWF ACState.empty { heap := initA.heap, env := env } := by
  constructor <;> simp [ACState.empty, initA, borrowVars, isElem, isRoot, arrElemsAt]

/-- 空所有权状态 + 出口全空 ⇒ 堆里没有对象/数组。 -/
theorem ArrWF.empty_heap {c : ACState} {s : AState}
    (hw : ArrWF c s) (ho : c.owned = []) (ha : c.arrays = []) :
    (∀ a v, s.heap.objs a = some v → False) ∧
    (∀ a o, s.heap.arrs a = some o → False) := by
  constructor
  · intro a v hv
    rcases hw.obj_cover a v hv with hroot | helem
    · rcases hroot with ⟨x, hx, _⟩ | ⟨y, hy, _⟩
      · rw [ho] at hx; simp at hx
      · rw [ha] at hy; simp at hy
    · rcases helem with ⟨y, hy, _⟩
      rw [ha] at hy; simp at hy
  · intro a o ho'
    obtain ⟨y, hy, _⟩ := hw.arr_cover a o ho'
    rw [ha] at hy; simp at hy

/-! ## 函数调用 soundness -/

/-- 检查器合法的数组层程序（含标量函数调用）不会进入 `err`；
    正常结束时保持 `ArrWF`。 -/

theorem runProgAC_safe (m : AModuleC)
    (hall : ∀ f fn, lookupFunC m.funs f = some fn → ∃ c, checkFunShape m fn = some c)
    (gas : Nat) :
    ∀ (prog : List ACInstr) (c : ACState) (s : AState) (c' : ACState),
      checkProgAC m c prog = some c' → ArrWF c s →
      (runProgAC gas m s prog ≠ .err) ∧
      (∀ s', runProgAC gas m s prog = .ok s' → ArrWF c' s') := by
  induction gas using Nat.strongRecOn with
  | ind gas ihGas =>
    intro prog
    induction prog with
    | nil =>
        intro c s c' hc hw
        simp [checkProgAC] at hc
        subst c'
        constructor
        · intro h; simp [runProgAC] at h
        · intro s' h; simp [runProgAC] at h; subst s'; exact hw
    | cons i rest ihRest =>
        intro c s c' hc hw
        cases i with
        | base i =>
            simp only [checkProgAC, checkInstrAC] at hc
            cases hci : checkInstrA c i with
            | none => simp [hci] at hc
            | some c1 =>
                simp [hci] at hc
                obtain ⟨s1, hstep, hw1⟩ := stepA_safe hci hw
                obtain ⟨hne, hok⟩ := ihRest c1 s1 c' hc hw1
                constructor
                · intro h
                  simp only [runProgAC, hstep] at h
                  exact hne h
                · intro s' h
                  simp only [runProgAC, hstep] at h
                  exact hok s' h
        | call f args x =>
            simp only [checkProgAC, checkInstrAC] at hc
            by_cases hb : bindable c x = true
            · simp only [hb, if_true] at hc
              cases hlook : lookupFunC m.funs f with
              | none => simp [hlook] at hc
              | some fn =>
                  simp [hlook] at hc
                  by_cases hlen : args.length = fn.params.length
                  · simp only [hlen, if_true] at hc
                    obtain ⟨c_fn, hshape⟩ := hall f fn hlook
                    have hbody : checkProgAC m ACState.empty fn.body = some c_fn := by
                      simpa [checkFunShape] using hshape
                    by_cases hg0 : gas = 0
                    · subst hg0
                      constructor
                      · intro h; simp [runProgAC] at h
                      · intro s' h; simp [runProgAC] at h
                    · have hlt : gas - 1 < gas := Nat.sub_one_lt (by omega)
                      let calleeState : AState :=
                        { heap := initA.heap, env := bindParams fn.params (args.map s.env) }
                      obtain ⟨hcallee_ne, hcallee_ok⟩ :=
                        ihGas (gas - 1) hlt fn.body ACState.empty calleeState c_fn hbody
                          (ArrWF.empty_any_env _)
                      have hc_rest : checkProgAC m
                          (if fn.retArray then c.addArray x else c.addScalar x) rest = some c' := by
                        simpa [hb, hlook, hlen] using hc
                      -- 调用表达式展开
                      have hcall_eq :
                          runProgAC gas m s (.call f args x :: rest) =
                            (if gas = 0 then POutcome.timeout else
                              if args.length ≠ fn.params.length then POutcome.err
                              else
                                match runProgAC (gas - 1) m calleeState fn.body with
                                | .ok sc =>
                                    runProgAC gas m
                                      (if fn.retArray then s.allocArrTo x 0
                                       else s.setVar x (sc.env fn.result)) rest
                                | .err => .err
                                | .timeout => .timeout) := by
                        simp only [runProgAC, calleeState, hlook]
                      constructor
                      · intro h
                        rw [hcall_eq] at h
                        simp [hg0, hlook, hlen] at h
                        cases hcallee : runProgAC (gas - 1) m calleeState fn.body with
                        | ok sc =>
                            simp [hcallee, hlen] at h
                            by_cases hra : fn.retArray = true
                            · simp [hra] at h
                              have hc1 : checkProgAC m (c.addArray x) rest = some c' := by
                                simpa [hra] using hc_rest
                              obtain ⟨hrest_ne, _⟩ :=
                                ihRest (c.addArray x) (s.allocArrTo x 0) c'
                                  hc1 (step_newArr hw hb)
                              exact hrest_ne h
                            · simp [hra] at h
                              have hc1 : checkProgAC m (c.addScalar x) rest = some c' := by
                                simpa [hra] using hc_rest
                              obtain ⟨hrest_ne, _⟩ :=
                                ihRest (c.addScalar x) (s.setVar x (sc.env fn.result)) c'
                                  hc1 (step_addScalar hw hb)
                              exact hrest_ne h
                        | err => exact hcallee_ne hcallee
                        | timeout => simp [hcallee] at h
                      · intro s' h
                        rw [hcall_eq] at h
                        simp [hg0, hlook, hlen] at h
                        cases hcallee : runProgAC (gas - 1) m calleeState fn.body with
                        | ok sc =>
                            simp [hcallee, hlen] at h
                            by_cases hra : fn.retArray = true
                            · simp [hra] at h
                              have hc1 : checkProgAC m (c.addArray x) rest = some c' := by
                                simpa [hra] using hc_rest
                              obtain ⟨_, hrest_ok⟩ :=
                                ihRest (c.addArray x) (s.allocArrTo x 0) c'
                                  hc1 (step_newArr hw hb)
                              exact hrest_ok s' h
                            · simp [hra] at h
                              have hc1 : checkProgAC m (c.addScalar x) rest = some c' := by
                                simpa [hra] using hc_rest
                              obtain ⟨_, hrest_ok⟩ :=
                                ihRest (c.addScalar x) (s.setVar x (sc.env fn.result)) c'
                                  hc1 (step_addScalar hw hb)
                              exact hrest_ok s' h
                        | err => simp [hcallee] at h
                        | timeout => simp [hcallee] at h
                  · simp [hlen] at hc
            · simp [hb] at hc

/-! ## 模块定理 -/

theorem checkModuleAC_sound {m : AModuleC} (h : checkModuleAC m = true) :
    ∀ gas, (runProgAC gas m initA m.main ≠ POutcome.err) ∧
      (∀ v s, runModuleAC gas m = some (v, s) →
        (∀ a w, s.heap.objs a = some w → False) ∧
        (∀ a o, s.heap.arrs a = some o → False)) := by
  intro gas
  obtain ⟨c, hmain, ho, ha, hb⟩ := checkModuleAC_main h
  have hall := checkModuleAC_hall h
  obtain ⟨hne, hok⟩ := runProgAC_safe m hall gas m.main ACState.empty initA c hmain ArrWF.initial
  cases hrun : runProgAC gas m initA m.main with
  | ok s0 =>
      constructor
      · simp [hrun]
      · intro v s hr
        simp only [runModuleAC, hrun] at hr
        injection hr with hpair
        injection hpair with hv hs
        subst hs
        have hw := hok s0 hrun
        have hown : c.owned = [] := nilB_eq_true.mp ho
        have harr : c.arrays = [] := nilB_eq_true.mp ha
        exact ArrWF.empty_heap hw hown harr
  | err =>
      exact absurd hrun hne
  | timeout =>
      constructor
      · simp [hrun]
      · intro v s hr
        simp [runModuleAC, hrun] at hr

end NsoarVer.CoreArr
