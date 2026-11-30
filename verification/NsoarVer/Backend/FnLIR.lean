import NsoarVer.Core.FnSoundness

namespace NsoarVer.Backend

open NsoarVer.Core
open NsoarVer.CoreFn

/-! # B2：CoreFn → 带调用栈/帧的栈式 LIR

本文件把 `CoreFn.Module` 编译到一个**显式调用栈**的 LIR：

* `FLInstr.base i`：在当前帧的局部槽（`Frame.env`）上执行一条已检查的
  Core 基指令（堆分配/释放/写入、局部槽赋值、条件分支）；
* `FLInstr.call f args x`：在当前帧求值标量实参，压入调用方帧，
  在**新帧**中按位置绑定形参，执行被调函数体；返回后弹出调用方帧并
  把返回值写入当前帧的槽 `x`；
* `FLInstr.ret e`：在当前帧求值，返回给调用方（顶层即是模块返回值来源）。

`runFL` 用与 `CoreFn.runBody` **相同**的 gas 规则：调用消耗 1，循环按 Core
`exec` 规则。与 `runBody` 的唯一结构差别是：调用方环境保存在显式
`FLState.stack` 里，而不是依赖宿主语言的递归栈。

编译不做任何未证明的优化：`compileFInstr` 只做一一映射，`compileModule`
只重排函数表。B3 再把 `base` 降到 x86 子集。

本文件不改动 `Backend.Asm`/`Compile`/`X64`，因此 M0.5/M0.6b 的
`compile_safe`、`lowerAI_correct`、`x64_safe` 不受影响。
-/

/-! ## LIR 语法 -/

/-- 一帧：局部槽到值的映射（Core 的 `env` 在这里就是“寄存器/槽文件”）。 -/
structure Frame where
  env : Nat → Nat

/-- 栈式 LIR 指令。`base` 是当前帧上的局部槽/堆操作；`call`/`ret` 管理调用栈。 -/
inductive FLInstr where
  | base (i : Instr)
  | call (f : Nat) (args : List Expr) (dst : Nat)
  | ret (e : Expr)

/-- LIR 函数。`params` 按位置绑定到新帧槽；返回值由 `ret` 表达式决定。 -/
structure FLFun where
  name : Nat
  params : List Nat
  body : List FLInstr

/-- LIR 模块：函数表 + 主函数 + 主函数返回值所在的槽。 -/
structure FLProg where
  funs : List FLFun
  main : FLFun
  mainResult : Nat

/-- LIR 状态的显式调用栈。 -/
structure FLState where
  heap : Heap
  cur : Frame
  stack : List Frame

/-- LIR 结果。 -/
inductive FLOutcome where
  | ret (v : Nat) (s : FLState)
  | err
  | timeout

/-- 把 LIR 状态投影回 Core 状态（当前帧的槽文件就是 Core 环境）。 -/
def FLState.toState (st : FLState) : State :=
  { heap := st.heap, env := st.cur.env }

theorem FLState.toState_eq {st : FLState} {s : State}
    (hh : st.heap = s.heap) (he : st.cur.env = s.env) : st.toState = s := by
  cases st with
  | mk heap cur stack =>
  cases cur with
  | mk env =>
  cases s with
  | mk heap' env' =>
  simp only [FLState.toState] at hh he ⊢
  rw [hh, he]

def lookupFLFun : List FLFun → Nat → Option FLFun
  | [], _ => none
  | g :: gs, f => if g.name = f then some g else lookupFLFun gs f

/-- LIR 执行：显式帧栈 + 与 `CoreFn.runBody` 一致的 gas 规则。 -/
def runFL (gas : Nat) (p : FLProg) : FLState → List FLInstr → FLOutcome
  | _, [] => .err
  | st, .ret e :: _ =>
      match eval st.toState e with
      | none => .err
      | some (v, s1) => .ret v { st with heap := s1.heap, cur := { st.cur with env := s1.env } }
  | st, .base i :: rest =>
      match exec gas st.toState i with
      | .ok s1 => runFL gas p { st with heap := s1.heap, cur := { st.cur with env := s1.env } } rest
      | .err => .err
      | .timeout => .timeout
  | st, .call f args x :: rest =>
      if gas = 0 then .timeout
      else
        match evalArgs args st.toState with
        | none => .err
        | some (vals, s1) =>
            match lookupFLFun p.funs f with
            | none => .err
            | some fn =>
                if vals.length ≠ fn.params.length then .err
                else
                  let callee : FLState :=
                    { heap := s1.heap,
                      cur := { env := bindParams fn.params vals },
                      stack := st.cur :: st.stack }
                  match runFL (gas - 1) p callee fn.body with
                  | .ret v st2 =>
                      match st2.stack with
                      | caller :: saved =>
                          let st3 : FLState :=
                            { heap := st2.heap,
                              cur := { env := fun y => if y = x then v else caller.env y },
                              stack := saved }
                          runFL gas p st3 rest
                      | [] => .err
                  | .err => .err
                  | .timeout => .timeout
termination_by _ prog => (gas, sizeOf prog)

/-- 模块入口：空堆、全 0 槽、空调用栈。 -/
def initialFLState : FLState :=
  { heap := initialState.heap, cur := { env := initialState.env }, stack := [] }

/-- 模块执行：跑主函数体，正常返回时用 `mainResult` 槽的值作为模块结果。 -/
def runFLModule (gas : Nat) (p : FLProg) : FOutcome :=
  match runFL gas p initialFLState p.main.body with
  | .ret _ st => .ret (st.cur.env p.mainResult) st.toState
  | .err => .err
  | .timeout => .timeout

/-! ## 编译 -/

/-- CoreFn 指令到 LIR 指令的一一映射（不做优化）。 -/
def compileFInstr : FInstr → FLInstr
  | .base i => .base i
  | .call f args x => .call f args x
  | .ret e => .ret e

def compileFun (fn : Fun) : FLFun :=
  { name := fn.name, params := fn.params, body := fn.body.map compileFInstr }

/-- 整个模块编译：函数表逐一编译，main 也作为 LIR 函数。 -/
def compileModule (m : Module) : FLProg :=
  { funs := m.funs.map compileFun,
    main := { name := 0, params := [], body := m.main.map compileFInstr },
    mainResult := m.mainResult }

theorem lookupFLFun_map_compileFun (fs : List Fun) (f : Nat) :
    lookupFLFun (fs.map compileFun) f = (lookupFun fs f).map compileFun := by
  induction fs with
  | nil => rfl
  | cons g gs ih =>
      simp only [List.map, lookupFLFun, lookupFun, compileFun]
      by_cases hg : g.name = f
      · simp [compileFun, hg]
      · simp [hg, ih]

@[simp] theorem compileFun_name (fn : Fun) : (compileFun fn).name = fn.name := rfl
@[simp] theorem compileFun_params (fn : Fun) : (compileFun fn).params = fn.params := rfl
@[simp] theorem compileFun_body (fn : Fun) :
    (compileFun fn).body = fn.body.map compileFInstr := rfl

theorem lookupFLFun_compileModule (m : Module) (f : Nat) :
    lookupFLFun (compileModule m).funs f = (lookupFun m.funs f).map compileFun := by
  unfold compileModule
  exact lookupFLFun_map_compileFun m.funs f

@[simp] theorem compileModule_mainResult (m : Module) :
    (compileModule m).mainResult = m.mainResult := rfl

@[simp] theorem compileModule_main_body (m : Module) :
    (compileModule m).main.body = m.main.map compileFInstr := rfl

/-! ## 结果匹配关系 -/

/-- Core 大步结果与 LIR 结果的对应：返回值、堆、当前帧槽文件一致；
    LIR 的调用栈必须原样保留（供调用方弹出恢复）。 -/
def OutcomeMatch (stack : List Frame) : FOutcome → FLOutcome → Prop
  | .ret v s, .ret v' st =>
      v = v' ∧ st.heap = s.heap ∧ st.cur.env = s.env ∧ st.stack = stack
  | .err, .err => True
  | .timeout, .timeout => True
  | _, _ => False

theorem OutcomeMatch.err {stack : List Frame} {b : FLOutcome}
    (h : OutcomeMatch stack .err b) : b = .err := by
  cases b with
  | err => rfl
  | ret v st => simp [OutcomeMatch] at h
  | timeout => simp [OutcomeMatch] at h

theorem OutcomeMatch.timeout {stack : List Frame} {b : FLOutcome}
    (h : OutcomeMatch stack .timeout b) : b = .timeout := by
  cases b with
  | err => simp [OutcomeMatch] at h
  | ret v st => simp [OutcomeMatch] at h
  | timeout => rfl

theorem OutcomeMatch.ret {stack : List Frame} {v : Nat} {s : State} {b : FLOutcome}
    (h : OutcomeMatch stack (.ret v s) b) :
    ∃ st, b = .ret v st ∧ st.heap = s.heap ∧ st.cur.env = s.env ∧ st.stack = stack := by
  cases b with
  | ret v' st =>
      simp only [OutcomeMatch] at h
      obtain ⟨hv, hh, he, hs⟩ := h
      subst v'
      exact ⟨st, rfl, hh, he, hs⟩
  | err => simp [OutcomeMatch] at h
  | timeout => simp [OutcomeMatch] at h

/-! ## 模拟：`runFL` 精确复现 `runBody` -/

/-- 内层：以函数体语法尺寸为秩的强归纳（与 `runBody_safe_aux` 同构）。 -/
theorem runFL_sim_aux (m : Module) (gas : Nat)
    (ihGas : ∀ gas' : Nat, gas' < gas →
      ∀ (st : FLState) (s : State) (body : List FInstr),
        st.heap = s.heap → st.cur.env = s.env →
        OutcomeMatch st.stack (runBody gas' m s body)
          (runFL gas' (compileModule m) st (body.map compileFInstr))) :
    ∀ (n : Nat) (st : FLState) (s : State) (body : List FInstr),
      sizeOf body ≤ n → st.heap = s.heap → st.cur.env = s.env →
      OutcomeMatch st.stack (runBody gas m s body)
        (runFL gas (compileModule m) st (body.map compileFInstr)) := by
  intro n
  induction n using Nat.strongRecOn with
  | _ n ih =>
    intro st s body hsize hh henv
    have hstate : st.toState = s := FLState.toState_eq hh henv
    cases body with
    | nil => simp [runBody, runFL, OutcomeMatch]
    | cons i rest =>
      cases i with
      | ret e =>
        simp only [List.map, compileFInstr, runBody, runFL, hstate]
        cases hev : eval s e with
        | none => simp [hev, OutcomeMatch]
        | some p =>
            rcases p with ⟨v1, s1⟩
            simp only [hev]
            exact ⟨rfl, rfl, rfl, rfl⟩
      | base i =>
        simp only [List.map, compileFInstr, runBody, runFL, hstate]
        have hsize' : sizeOf rest < n := by
          have hlt : sizeOf rest < sizeOf (FInstr.base i :: rest) := by simp +arith
          omega
        cases hexec : exec gas s i with
        | ok s1 =>
            simp only [hexec]
            exact ih (sizeOf rest) hsize'
              { st with heap := s1.heap, cur := { st.cur with env := s1.env } } s1 rest
              (Nat.le_refl _) rfl rfl
        | err => simp [hexec, OutcomeMatch]
        | timeout => simp [hexec, OutcomeMatch]
      | call f args x =>
        simp only [List.map, compileFInstr, runBody, runFL, hstate]
        by_cases hg0 : gas = 0
        · simp [hg0, OutcomeMatch]
        · simp only [if_neg hg0]
          cases hargs : evalArgs args s with
          | none => simp [hargs, OutcomeMatch]
          | some p =>
            rcases p with ⟨vals, s1⟩
            simp only [hargs]
            rw [lookupFLFun_compileModule]
            cases hlook : lookupFun m.funs f with
            | none => simp [hlook, OutcomeMatch]
            | some fn =>
              simp only [hlook, Option.map_some', compileFun_params, compileFun_body]
              by_cases hne : vals.length ≠ fn.params.length
              · simp only [if_pos hne]
                simp [OutcomeMatch]
              · simp only [if_neg hne]
                let calleeState : State :=
                  { heap := s1.heap, env := bindParams fn.params vals }
                have hcal := ihGas (gas - 1) (by omega)
                  { heap := s1.heap, cur := { env := bindParams fn.params vals },
                    stack := st.cur :: st.stack } calleeState fn.body (by rfl) (by rfl)
                cases hcr : runBody (gas - 1) m calleeState fn.body with
                | err =>
                    rw [hcr] at hcal
                    have hflerr := OutcomeMatch.err hcal
                    simp only [hflerr]
                    simp [OutcomeMatch]
                | timeout =>
                    rw [hcr] at hcal
                    have hflto := OutcomeMatch.timeout hcal
                    simp only [hflto]
                    simp [OutcomeMatch]
                | ret v s2 =>
                    rw [hcr] at hcal
                    obtain ⟨st2, hfl, hh2, he2, hs2⟩ := OutcomeMatch.ret hcal
                    have hsc : st2.stack = st.cur :: st.stack := by
                      simpa using hs2
                    simp only [hfl]
                    rw [hsc]
                    simp only []
                    let s3 : State := { s2 with env := fun y => if y = x then v else s.env y }
                    let st3 : FLState :=
                      { heap := st2.heap,
                        cur := { env := fun y => if y = x then v else st.cur.env y },
                        stack := st.stack }
                    have hh3 : st3.heap = s3.heap := hh2
                    have he3 : st3.cur.env = s3.env := by
                      show (fun y => if y = x then v else st.cur.env y) =
                        (fun y => if y = x then v else s.env y)
                      rw [henv]
                    have hsize' : sizeOf rest < n := by
                      have hlt : sizeOf rest < sizeOf (FInstr.call f args x :: rest) := by
                        simp +arith
                      omega
                    exact ih (sizeOf rest) hsize' st3 s3 rest (Nat.le_refl _) hh3 he3

/-- 外层：对 gas 强归纳，`runFL` 逐步复现 `runBody`。 -/
theorem runFL_sim (m : Module) (gas : Nat) :
    ∀ (st : FLState) (s : State) (body : List FInstr),
      st.heap = s.heap → st.cur.env = s.env →
      OutcomeMatch st.stack (runBody gas m s body)
        (runFL gas (compileModule m) st (body.map compileFInstr)) := by
  induction gas using Nat.strongRecOn with
  | _ gas ihGas =>
    intro st s body hh henv
    exact runFL_sim_aux m gas (fun gas' hlt => ihGas gas' hlt)
      (sizeOf body) st s body (Nat.le_refl _) hh henv

/-! ## 模块级正确性 -/

theorem runFLModule_ret {m : Module} {gas : Nat} {v : Nat} {s : State}
    (hrun : runModule gas m = .ret v s) :
    runFLModule gas (compileModule m) = .ret v s := by
  unfold runModule at hrun
  cases hb : runBody gas m initialState m.main with
  | err => simp [hb] at hrun
  | timeout => simp [hb] at hrun
  | ret v0 s0 =>
      have hrun' : FOutcome.ret (s0.env m.mainResult) s0 = FOutcome.ret v s := by
        simpa [hb] using hrun
      injection hrun' with hv hs
      subst v
      subst s
      have hsim := runFL_sim m gas initialFLState initialState m.main rfl rfl
      rw [hb] at hsim
      obtain ⟨st2, hfl, hh2, he2, _⟩ := OutcomeMatch.ret hsim
      have hfl' : runFL gas (compileModule m) initialFLState (compileModule m).main.body =
          .ret v0 st2 := hfl
      unfold runFLModule
      rw [hfl']
      have henv2 : st2.cur.env m.mainResult = s0.env m.mainResult := by rw [he2]
      have hst2 : st2.toState = s0 := FLState.toState_eq hh2 he2
      show FOutcome.ret (st2.cur.env m.mainResult) st2.toState =
        FOutcome.ret (s0.env m.mainResult) s0
      rw [henv2, hst2]

theorem runFLModule_timeout {m : Module} {gas : Nat}
    (hrun : runModule gas m = .timeout) :
    runFLModule gas (compileModule m) = .timeout := by
  unfold runModule at hrun
  cases hb : runBody gas m initialState m.main with
  | err => simp [hb] at hrun
  | ret v0 s0 => simp [hb] at hrun
  | timeout =>
      have hsim := runFL_sim m gas initialFLState initialState m.main rfl rfl
      rw [hb] at hsim
      have hfl : runFL gas (compileModule m) initialFLState (m.main.map compileFInstr) =
          .timeout := OutcomeMatch.timeout hsim
      have hfl' : runFL gas (compileModule m) initialFLState (compileModule m).main.body =
          .timeout := hfl
      unfold runFLModule
      rw [hfl']

theorem runFLModule_no_err {m : Module} {gas : Nat} (hcheck : checkModule m = true) :
    runFLModule gas (compileModule m) ≠ .err := by
  intro herr
  cases hrun : runModule gas m with
  | err => exact checkModule_sound hcheck hrun
  | ret v s =>
      have hfl := runFLModule_ret hrun
      rw [hfl] at herr
      simp at herr
  | timeout =>
      have hfl := runFLModule_timeout hrun
      rw [hfl] at herr
      simp at herr

theorem runFLModule_no_leak {m : Module} {gas : Nat} (hcheck : checkModule m = true)
    {v : Nat} {s : State} (hfl : runFLModule gas (compileModule m) = .ret v s) :
    ∀ a, s.heap.size a = none := by
  cases hrun : runModule gas m with
  | err => exact absurd hrun (checkModule_sound hcheck)
  | ret v' s' =>
      have hfl' := runFLModule_ret hrun
      rw [hfl'] at hfl
      injection hfl with hv hs
      subst v
      subst s
      exact (checkModule_ret_no_leak hcheck hrun).1
  | timeout =>
      have hfl' := runFLModule_timeout hrun
      rw [hfl'] at hfl
      simp at hfl

/-- **B2 主定理**：检查通过的模块，Core 正常返回 ⇒ LIR 从初始状态返回相同值、
    相同堆，且出口堆为空（无泄漏）。超时映射单独给出；永不 err。 -/
theorem compileModule_correct {m : Module} {gas : Nat} (hcheck : checkModule m = true) :
    (∀ (v : Nat) (s : State), runModule gas m = .ret v s →
        runFLModule gas (compileModule m) = .ret v s ∧ (∀ a, s.heap.size a = none)) ∧
      (runModule gas m = .timeout → runFLModule gas (compileModule m) = .timeout) ∧
      runFLModule gas (compileModule m) ≠ .err :=
  ⟨fun _ _ h => ⟨runFLModule_ret h, (checkModule_ret_no_leak hcheck h).1⟩,
   runFLModule_timeout,
   runFLModule_no_err hcheck⟩

/-- **B2 安全性**：检查通过 ⇒ LIR 不 err；正常返回时堆为空（无泄漏）。 -/
theorem compileModule_safe {m : Module} {gas : Nat} (hcheck : checkModule m = true) :
    runFLModule gas (compileModule m) ≠ .err ∧
      (∀ (v : Nat) (s : State), runFLModule gas (compileModule m) = .ret v s →
        ∀ a, s.heap.size a = none) :=
  ⟨runFLModule_no_err hcheck, fun _ _ h => runFLModule_no_leak hcheck h⟩

end NsoarVer.Backend
