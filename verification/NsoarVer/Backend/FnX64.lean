import NsoarVer.Backend.FnLIR
import NsoarVer.Proofs.X64Refinement
import NsoarVer.Proofs.EndToEnd
import NsoarVer.Core.FnSoundness

namespace NsoarVer.Backend

open NsoarVer.Core
open NsoarVer.CoreFn

/-! # B3：带 call/ret/调用栈的 x86-64 子集

本文件把 B2 的栈式 LIR `FLProg` lowering 到**带显式调用栈/帧**的
x86-64 子集 `FXProg`：

* `FXCode.block q rest`：一段已验证的 x86 子集程序 `q`（由 Core 表达式/
  基指令经 `compileInstr` + `lowerProg` 得到），执行后继续 `rest`；
* `FXCode.call f argc dst rest`：从操作数栈弹出 `argc` 个实参，按位置
  绑定到新帧，压入调用方帧（显式返回地址/局部槽/操作数栈），执行被调
  函数体，返回后弹栈并把返回值写入 `dst`；
* `FXCode.ret`：从操作数栈顶取返回值并返回给调用方；
* `FXCode.trap`：不可达的检查失败路径（检查通过的模块不会生成）。

ABI 形式化采用**统一栈传递参数**的简化 SysV 子集：实参按值放在操作数
栈上，被调函数按位置读取；返回值经操作数栈 / `ret` 传回调用方。这避免
了寄存器分配证明，同时保留真实的 `call`/`ret`、帧链与调用栈结构。
TCB 账本把“真实寄存器 ABI 的寄存器分配”列为后续项。

`FXState` 显式包含 `regs`、操作数栈 `stack`、当前帧槽 `slots`、调用方帧
链 `frames` 与 `heap`。`runFX` 的调用 gas 规则与 `runFL` 完全一致：
`call` 消耗 1，循环由 `exec` 消耗。

本文件不改动 `Backend.X64` / `Proofs.X64Refinement`，M0.6b 的
`lowerAI_correct`/`lowerProg_correct`/`x64_safe` 不受影响。
-/

/-! ## 状态与语法 -/

/-- 调用方帧：保存调用点处的局部槽、操作数栈与返回值目标槽。 -/
structure FXFrame where
  slots : Nat → Nat
  stack : List Nat
  dst : Nat

/-- x86 子集机器状态：寄存器、操作数栈内存、当前帧槽、调用栈/帧链、堆。 -/
structure FXState where
  regs : XReg → Nat
  stack : List Nat
  slots : Nat → Nat
  frames : List FXFrame
  heap : Heap

def FXState.toState (st : FXState) : State :=
  { heap := st.heap, env := st.slots }

def FXState.toXState (st : FXState) : XState :=
  { regs := st.regs, stack := st.stack, slots := st.slots, heap := st.heap }

def FXState.withX (st : FXState) (x : XState) : FXState :=
  { regs := x.regs, stack := x.stack, slots := x.slots, frames := st.frames, heap := x.heap }

@[simp] theorem FXState.withX_toXState (st : FXState) (x : XState) :
    (st.withX x).toXState = x := by
  cases st; cases x; rfl

/-- x86 子集代码（结构化）。

`block q rest` 是已验证的宏块；`ifZero t e` 与 `XProg.ifZero` 同义（从
操作数栈弹出条件，0 走 `e`）；`wloop cond body rest` 是结构化循环节点：
`cond` 在循环头求值，非零则执行 `body`（其正常结束由末尾的
`fallThroughCode` 产生 `.ret 0` 信号），然后以递减的燃料继续循环；条件为
0 时以**原始燃料**继续 `rest`（与 Core `exec`/`run` 的燃料规则一致）。 -/
inductive FXCode where
  | nil
  | block (q : XProg) (rest : FXCode)
  | ifZero (t e : FXCode)
  | call (f : Nat) (argc : Nat) (dst : Nat) (rest : FXCode)
  | wloop (cond : Expr) (body : FXCode) (rest : FXCode)
  | wloopBody (cond : Expr) (body : FXCode)
  | ret
  | trap

/-- `FXCode` 的语法权重，用于 `runFX` 的良基递归度量。关键：`wloopBody`
    严格轻于对应的 `wloop`（`wloop` 多计入 `rest`），从而 `.wloop → .wloopBody`
    在相同 fuel 下也严格下降。 -/
def FXCode.w : FXCode → Nat
  | .nil => 0
  | .block _ r => 1 + r.w
  | .ifZero t e => 1 + t.w + e.w
  | .call _ _ _ r => 1 + r.w
  | .wloop _ b r => 2 + b.w + r.w
  | .wloopBody _ b => 1 + b.w
  | .ret => 0
  | .trap => 0

structure FXFun where
  name : Nat
  params : List Nat
  body : FXCode

structure FXProg where
  funs : List FXFun
  main : FXCode
  mainResult : Nat

def lookupFXFun : List FXFun → Nat → Option FXFun
  | [], _ => none
  | g :: gs, f => if g.name = f then some g else lookupFXFun gs f

/-- 从操作数栈顶弹出 `n` 个值（返回值按栈顶优先列出）。 -/
def popN : Nat → List Nat → Option (List Nat × List Nat)
  | 0, l => some ([], l)
  | _n + 1, [] => none
  | n + 1, v :: vs =>
      match popN n vs with
      | some (ws, rest) => some (v :: ws, rest)
      | none => none

theorem popN_length_append (l σ : List Nat) :
    popN l.length (l ++ σ) = some (l, σ) := by
  induction l with
  | nil => simp [popN]
  | cons v vs ih =>
      simp [popN, ih]

/-! ## 执行语义 -/

inductive FXOutcome where
  | ret (v : Nat) (s : FXState)
  | err
  | timeout
  /-- 结构化循环体的内部“正常结束”信号；不会逃逸到模块结果。 -/
  | done (s : FXState)

/-- x86 子集执行。gas 规则与 `runFL` 一致：`call` 消耗 1；`wloopBody` 每次
    迭代消耗 1，`wloop` 节点在循环正常退出后用节点入口处的**原始 fuel**
    继续 `rest`（与 Core `exec`/`run` 一致）。

    `wloop cond body rest` 语义上等价于“先把内部循环 `wloopBody cond body`
    跑到正常结束，再以原始 fuel 跑 `rest`”。内部节点用 `done` 结果把出口
    状态交回，从而保持 `runFX` 自递归（无需互递归，便于复用 `simp [runFX]`）。 -/
def runFX (gas : Nat) (p : FXProg) : FXState → FXCode → FXOutcome
  | _, .nil => .err
  | _, .trap => .err
  | st, .ret =>
      match st.stack with
      | v :: tl => .ret v { st with stack := tl }
      | [] => .err
  | st, .block q rest =>
      match xrun q st.toXState with
      | .ok x => runFX gas p (st.withX x) rest
      | .err => .err
  | st, .ifZero t e =>
      match st.stack with
      | c :: tl =>
          if c = 0 then runFX gas p { st with stack := tl } e
          else runFX gas p { st with stack := tl } t
      | [] => .err
  | st, .wloop cond body rest =>
      match runFX gas p st (.wloopBody cond body) with
      | .done st' => runFX gas p st' rest
      | .ret v st' => .ret v st'
      | .err => .err
      | .timeout => .timeout
  | st, .wloopBody cond body =>
      if gas = 0 then .timeout
      else
        match eval st.toState cond with
        | none => .err
        | some (v, s1) =>
            let st1 : FXState := { st with heap := s1.heap, slots := s1.env }
            if v = 0 then .done st1
            else
              match runFX (gas - 1) p st1 body with
              | .ret 0 st2 => runFX (gas - 1) p st2 (.wloopBody cond body)
              | .ret _ _ => .err
              | .done _ => .err
              | .err => .err
              | .timeout => .timeout
  | st, .call f argc dst rest =>
      if gas = 0 then .timeout
      else
        match popN argc st.stack with
        | none => .err
        | some (popped, stack') =>
            match lookupFXFun p.funs f with
            | none => .err
            | some fn =>
                match argc == fn.params.length with
                | false => .err
                | true =>
                  let vals := popped.reverse
                  let caller : FXFrame :=
                    { slots := st.slots, stack := stack', dst := dst }
                  let callee : FXState :=
                    { regs := st.regs, stack := [], slots := bindParams fn.params vals,
                      frames := caller :: st.frames, heap := st.heap }
                  match runFX (gas - 1) p callee fn.body with
                  | .ret v st2 =>
                      match st2.frames with
                      | caller' :: saved =>
                          let st3 : FXState :=
                            { regs := st2.regs, stack := caller'.stack,
                              slots := fun y => if y = caller'.dst then v else caller'.slots y,
                              frames := saved, heap := st2.heap }
                          runFX gas p st3 rest
                      | [] => .err
                  | .done _ => .err
                  | .err => .err
                  | .timeout => .timeout
termination_by _ code => (gas, code.w)
decreasing_by
  all_goals (simp_wf; simp only [FXCode.w]; omega)

/-- 模块入口：空堆、全 0 槽/操作数栈、空调用栈、全 0 寄存器。 -/
def initialFXState : FXState :=
  { regs := fun _ => 0,
    stack := [],
    slots := initialState.env,
    frames := [],
    heap := initialState.heap }

/-- 模块执行：与 `runFLModule` 一致，正常返回时取 `mainResult` 槽的值。 -/
def runFXModule (gas : Nat) (p : FXProg) : FOutcome :=
  match runFX gas p initialFXState p.main with
  | .ret _ st => .ret (st.toState.env p.mainResult) st.toState
  | .done _ => .err
  | .err => .err
  | .timeout => .timeout

/-! ## 从 LIR 编译 -/

/-- 实参列表的求值程序：左到右求值，值依次压栈。 -/
def argsProg : List Expr → AProg
  | [] => .nil
  | e :: es => (compileExpr e).append (argsProg es)

/-- 循环体正常结束的信号：压入 `0` 并 `ret`，于是循环体代码的 `runFX`
    以 `.ret 0` 表示“返回循环头”。 -/
def fallThroughCode : FXCode :=
  .block (lowerProg (compileExpr (.const 0))) .ret

/-- Core 程序 → x86 子集代码，正常结束时执行延续 `k`。与 `compileFLBody`
    不同，这里直接处理 `ite`/`while` 的结构化目标节点，因此可覆盖任意嵌套
    循环；原子指令仍复用已验证的 `compileInstr` 宏块。 -/
def compileBodyCode : Program → FXCode → FXCode
  | [], k => k
  | .while cond body :: rest, k =>
      .wloop cond (compileBodyCode body fallThroughCode) (compileBodyCode rest k)
  | .ite cond t e :: rest, k =>
      .block (lowerProg (compileExpr cond))
        (.ifZero (compileBodyCode t (compileBodyCode rest k))
          (compileBodyCode e (compileBodyCode rest k)))
  | i :: rest, k =>
      match compileInstr i with
      | some q => .block (lowerProg q) (compileBodyCode rest k)
      | none => .trap
termination_by p _ => sizeOf p

/-- LIR 函数体 → x86 子集代码。`base` 复用 `compileBodyCode` 的指令编译
    （含结构化 `while`/`ite` 节点）。 -/
def compileFLBody : List FLInstr → FXCode
  | [] => .trap
  | .ret e :: _ => .block (lowerProg (compileExpr e)) .ret
  | .base i :: rest => compileBodyCode [i] (compileFLBody rest)
  | .call f args x :: rest =>
      .block (lowerProg (argsProg args)) (.call f args.length x (compileFLBody rest))

def compileFXFun (fn : FLFun) : FXFun :=
  { name := fn.name, params := fn.params, body := compileFLBody fn.body }

/-- LIR 模块 → x86 子集模块。 -/
def compileFLModule (p : FLProg) : FXProg :=
  { funs := p.funs.map compileFXFun,
    main := compileFLBody p.main.body,
    mainResult := p.mainResult }

@[simp] theorem compileFXFun_name (fn : FLFun) : (compileFXFun fn).name = fn.name := rfl
@[simp] theorem compileFXFun_params (fn : FLFun) : (compileFXFun fn).params = fn.params := rfl
@[simp] theorem compileFXFun_body (fn : FLFun) : (compileFXFun fn).body = compileFLBody fn.body := rfl

@[simp] theorem compileFLModule_main (p : FLProg) :
    (compileFLModule p).main = compileFLBody p.main.body := rfl
@[simp] theorem compileFLModule_mainResult (p : FLProg) :
    (compileFLModule p).mainResult = p.mainResult := rfl

theorem lookupFXFun_map_compileFXFun (fs : List FLFun) (f : Nat) :
    lookupFXFun (fs.map compileFXFun) f = (lookupFLFun fs f).map compileFXFun := by
  induction fs with
  | nil => rfl
  | cons g gs ih =>
      simp only [List.map, lookupFXFun, lookupFLFun, compileFXFun]
      by_cases hg : g.name = f
      · simp [compileFXFun, hg]
      · simp [hg, ih]

theorem lookupFXFun_compileFLModule_compileModule (m : Module) (f : Nat) :
    lookupFXFun (compileFLModule (compileModule m)).funs f =
      (lookupFun m.funs f).map (fun fn => compileFXFun (compileFun fn)) := by
  unfold compileFLModule
  rw [lookupFXFun_map_compileFXFun, lookupFLFun_compileModule]
  simp [Option.map_map, Function.comp_def]

/-! ## 通用 lowering 引理：栈底额外前缀保持

`lowerProg_correct` 从空操作数栈出发。B3 的 `block` 在调用方操作数栈
（可能非空）上执行，因此需要一个“逻辑栈下方还有 `σ`”的变体。 -/

structure ARelP (σ : List Nat) (a : AState) (x : XState) : Prop where
  stack : x.stack = a.stack ++ σ
  slots : x.slots = a.env
  heap : x.heap = a.heap

/-- 单条栈机指令在“逻辑栈下方多出 `σ`”时仍成功并保持该前缀。 -/
theorem astep_prefix (ai : AI) (a a' : AState) (σ : List Nat)
    (h : astep ai a = .ok a') :
    astep ai { a with stack := a.stack ++ σ } = .ok { a' with stack := a'.stack ++ σ } := by
  cases ai with
  | pushConst n =>
      simp only [astep] at h
      cases h
      simp [astep, List.cons_append]
  | pushVar v =>
      simp only [astep] at h
      cases h
      simp [astep, List.cons_append]
  | popVar v =>
      cases hs : a.stack with
      | nil => simp [astep, hs] at h
      | cons top tl =>
          simp only [astep, hs] at h
          cases h
          simp [astep, List.cons_append]
  | add =>
      cases hs : a.stack with
      | nil => simp [astep, hs] at h
      | cons b rest =>
          cases hr : rest with
          | nil => simp [astep, hs, hr] at h
          | cons aa tl =>
              simp only [astep, hs, hr] at h
              cases h
              simp [astep, List.cons_append]
  | load =>
      cases hs : a.stack with
      | nil => simp [astep, hs] at h
      | cons p tl =>
          cases hsz : a.heap.size p with
          | none => simp [astep, hs, hsz] at h
          | some n =>
              by_cases hpos : n > 0
              · simp only [astep, hs, hsz, hpos] at h
                cases h
                simp [astep, hsz, hpos, List.cons_append]
              · simp [astep, hs, hsz, hpos] at h
  | alloc =>
      cases hs : a.stack with
      | nil => simp [astep, hs] at h
      | cons sz tl =>
          simp only [astep, hs] at h
          cases h
          simp [astep, List.cons_append]
  | free =>
      cases hs : a.stack with
      | nil => simp [astep, hs] at h
      | cons p tl =>
          cases hsz : a.heap.size p with
          | none => simp [astep, hs, hsz] at h
          | some n =>
              simp only [astep, hs, hsz] at h
              cases h
              simp [astep, hsz, List.cons_append]
  | store =>
      cases hs : a.stack with
      | nil => simp [astep, hs] at h
      | cons v rest =>
          cases hr : rest with
          | nil => simp [astep, hs, hr] at h
          | cons p tl =>
              cases hsz : a.heap.size p with
              | none => simp [astep, hs, hr, hsz] at h
              | some n =>
                  by_cases hpos : n > 0
                  · simp only [astep, hs, hr, hsz, hpos] at h
                    cases h
                    simp [astep, hsz, hpos, List.cons_append]
                  · simp [astep, hs, hr, hsz, hpos] at h

/-- 程序级前缀保持。 -/
theorem runA_prefix (p : AProg) :
    ∀ (a a' : AState) (σ : List Nat),
      runA p a = .ok a' →
      runA p { a with stack := a.stack ++ σ } = .ok { a' with stack := a'.stack ++ σ } := by
  induction p with
  | nil =>
      intro a a' σ h
      simp [runA] at h
      cases h
      simp [runA]
  | seq i rest ih =>
      intro a a' σ h
      simp only [runA] at h ⊢
      cases hstep : astep i a with
      | err => simp [hstep] at h
      | ok a1 =>
          simp only [hstep] at h
          rw [astep_prefix i a a1 σ hstep]
          exact ih a1 a' σ h
  | ifZero t e iht ihe =>
      intro a a' σ h
      cases hs : a.stack with
      | nil => simp [runA, hs] at h
      | cons c tl =>
          by_cases hc : c = 0
          · simpa [runA, hs, hc, List.cons_append] using
              ihe { a with stack := tl } a' σ (by simpa [runA, hs, hc] using h)
          · simpa [runA, hs, hc, List.cons_append] using
              iht { a with stack := tl } a' σ (by simpa [runA, hs, hc] using h)

theorem lowerAI_ok_prefix (ai : AI) :
    ∀ (a : AState) (x : XState) (σ : List Nat) (a' : AState),
      x.stack = a.stack ++ σ → x.slots = a.env → x.heap = a.heap →
      astep ai a = .ok a' →
      ∃ x', xrun (lowerAI ai) x = .ok x' ∧ x'.stack = a'.stack ++ σ ∧
        x'.slots = a'.env ∧ x'.heap = a'.heap := by
  intro a x σ a' hst hsl hhp hstep
  have hstepP := astep_prefix ai a a' σ hstep
  have hrel : ARel { a with stack := a.stack ++ σ } x :=
    ⟨by simpa using hst, hsl, hhp⟩
  have hx := lowerAI_correct ai { a with stack := a.stack ++ σ } x hrel
  rw [hstepP] at hx
  obtain ⟨x', hxrun, hxrel⟩ := hx
  exact ⟨x', hxrun, hxrel.stack, hxrel.slots, hxrel.heap⟩

theorem lowerProg_ok_prefix (p : AProg) :
    ∀ (a : AState) (x : XState) (σ : List Nat) (a' : AState),
      x.stack = a.stack ++ σ → x.slots = a.env → x.heap = a.heap →
      runA p a = .ok a' →
      ∃ x', xrun (lowerProg p) x = .ok x' ∧ x'.stack = a'.stack ++ σ ∧
        x'.slots = a'.env ∧ x'.heap = a'.heap := by
  intro a x σ a' hst hsl hhp hrun
  have hrunP := runA_prefix p a a' σ hrun
  have hrel : ARel { a with stack := a.stack ++ σ } x :=
    ⟨by simpa using hst, hsl, hhp⟩
  have hx := lowerProg_correct p { a with stack := a.stack ++ σ } x hrel
  rw [hrunP] at hx
  obtain ⟨x', hxrun, hxrel⟩ := hx
  exact ⟨x', hxrun, hxrel.stack, hxrel.slots, hxrel.heap⟩
/-! ## 实参求值 lowering -/

theorem runA_argsProg (args : List Expr) :
    ∀ (a : AState) (s : State) (vals : List Nat) (s' : State),
      a.env = s.env → a.heap = s.heap →
      evalArgs args s = some (vals, s') →
      runA (argsProg args) a =
        .ok { a with heap := s'.heap, stack := vals.reverse ++ a.stack } := by
  induction args with
  | nil =>
      intro a s vals s' henv hheap h
      simp [evalArgs] at h
      obtain ⟨rfl, rfl⟩ := h
      cases a with
      | mk stack env heap =>
          simp [argsProg, runA]
          simpa using hheap
  | cons e es ih =>
      intro a s vals s' henv hheap h
      simp only [evalArgs] at h
      cases he : eval s e with
      | none => simp [he] at h
      | some p =>
          rcases p with ⟨v, s1⟩
          simp only [he] at h
          cases hes : evalArgs es s1 with
          | none => simp [hes] at h
          | some q =>
              rcases q with ⟨vs, s2⟩
              simp only [hes] at h
              simp only [Option.some.injEq] at h
              injection h with h1 h2
              subst vals
              subst s'
              have henv1 : s1.env = s.env := eval_env he
              have hce := compileExpr_correct e s a v s1 henv hheap he
              have ha1env : ({ a with heap := s1.heap, stack := v :: a.stack } : AState).env = s1.env := by
                simp [henv, henv1]
              have ha1heap : ({ a with heap := s1.heap, stack := v :: a.stack } : AState).heap = s1.heap := rfl
              have hrest := ih { a with heap := s1.heap, stack := v :: a.stack } s1 vs s2
                ha1env ha1heap hes
              simp only [argsProg]
              rw [runA_append]
              simp only [hce]
              rw [hrest]
              simp [List.reverse_cons, List.append_assoc]



/-! ## 模拟关系 -/

/-- 调用栈对应：FX 帧链的局部槽与 LIR 调用方帧的环境逐一一致。 -/
def FramesMatch : List FXFrame → List Frame → Prop
  | [], [] => True
  | f :: fs, g :: gs => f.slots = g.env ∧ FramesMatch fs gs
  | _, _ => False

/-- FL 结果与 FX 结果的对应：返回值、堆、当前帧槽、操作数栈与帧链一致。 -/
def FXMatch (initFrames : List FXFrame) (σ : List Nat) :
    FLOutcome → FXOutcome → Prop
  | .ret v stF, .ret v' stX =>
      v = v' ∧ stX.heap = stF.heap ∧ stX.slots = stF.cur.env ∧
        stX.stack = σ ∧ stX.frames = initFrames
  | .err, .err => True
  | .timeout, .timeout => True
  | _, _ => False

theorem FXMatch.err {fs : List FXFrame} {σ : List Nat} {b : FXOutcome}
    (h : FXMatch fs σ .err b) : b = .err := by
  cases b <;> simp [FXMatch] at h ⊢

theorem FXMatch.timeout {fs : List FXFrame} {σ : List Nat} {b : FXOutcome}
    (h : FXMatch fs σ .timeout b) : b = .timeout := by
  cases b <;> simp [FXMatch] at h ⊢

theorem FXMatch.ret {fs : List FXFrame} {σ : List Nat} {v : Nat} {stF : FLState}
    {b : FXOutcome} (h : FXMatch fs σ (.ret v stF) b) :
    ∃ stX, b = .ret v stX ∧ stX.heap = stF.heap ∧ stX.slots = stF.cur.env ∧
      stX.stack = σ ∧ stX.frames = fs := by
  cases b with
  | ret v' stX =>
      simp only [FXMatch] at h
      obtain ⟨hv, hh, hs, hst, hf⟩ := h
      subst hv
      exact ⟨stX, rfl, hh, hs, hst, hf⟩
  | err => simp [FXMatch] at h
  | timeout => simp [FXMatch] at h
  | done => simp [FXMatch] at h

/-- 表达式 lowering 在额外栈前缀下成功。 -/
theorem xrun_compileExpr_prefix (e : Expr) (s s1 : State) (v : Nat) (σ : List Nat)
    (stX : FXState) (hev : eval s e = some (v, s1))
    (hheap : stX.heap = s.heap) (hslots : stX.slots = s.env) (hstack : stX.stack = σ) :
    ∃ x', xrun (lowerProg (compileExpr e)) stX.toXState = .ok x' ∧
      x'.heap = s1.heap ∧ x'.slots = s1.env ∧ x'.stack = v :: σ := by
  have hrunA := compileExpr_correct e s (AState.ofState s) v s1 rfl rfl hev
  have hst : stX.toXState.stack = (AState.ofState s).stack ++ σ := by
    simpa [FXState.toXState, AState.ofState] using hstack
  have hsl : stX.toXState.slots = (AState.ofState s).env := by
    simpa [FXState.toXState, AState.ofState] using hslots
  have hhp : stX.toXState.heap = (AState.ofState s).heap := by
    simpa [FXState.toXState, AState.ofState] using hheap
  obtain ⟨x', hxrun, hxst, hxsl, hxhp⟩ :=
    lowerProg_ok_prefix (compileExpr e) (AState.ofState s) stX.toXState σ
      { heap := s1.heap, stack := [v], env := s.env } hst hsl hhp hrunA
  refine ⟨x', hxrun, hxhp, ?_, ?_⟩
  · rw [hxsl]
    exact (eval_env hev).symm
  · simpa using hxst

/-- 基指令 lowering：检查通过的 Core 指令在额外栈前缀下保持语义。 -/
theorem xrun_compileInstr_prefix (i : Instr) (q : AProg) (gas : Nat) (s s' : State)
    (σ : List Nat) (stX : FXState) (hq : compileInstr i = some q)
    (hexec : exec gas s i = .ok s')
    (hheap : stX.heap = s.heap) (hslots : stX.slots = s.env) (hstack : stX.stack = σ) :
    ∃ x', xrun (lowerProg q) stX.toXState = .ok x' ∧
      x'.heap = s'.heap ∧ x'.slots = s'.env ∧ x'.stack = σ := by
  have hrunA := (compile_correct_all (sizeOf i)).1 i q (Nat.le_refl _) hq gas s s' hexec
  have hst : stX.toXState.stack = (AState.ofState s).stack ++ σ := by
    simpa [FXState.toXState, AState.ofState] using hstack
  have hsl : stX.toXState.slots = (AState.ofState s).env := by
    simpa [FXState.toXState, AState.ofState] using hslots
  have hhp : stX.toXState.heap = (AState.ofState s).heap := by
    simpa [FXState.toXState, AState.ofState] using hheap
  obtain ⟨x', hxrun, hxst, hxsl, hxhp⟩ :=
    lowerProg_ok_prefix q (AState.ofState s) stX.toXState σ (AState.ofState s')
      hst hsl hhp hrunA
  refine ⟨x', hxrun, hxhp, ?_, ?_⟩
  · simpa [AState.ofState] using hxsl
  · simpa [AState.ofState] using hxst

/-- 实参列表 lowering：值按 `vals.reverse` 留在栈顶（栈顶优先）。 -/
theorem xrun_argsProg_prefix (args : List Expr) (s : State) (vals : List Nat) (s' : State)
    (σ : List Nat) (stX : FXState) (hargs : evalArgs args s = some (vals, s'))
    (hheap : stX.heap = s.heap) (hslots : stX.slots = s.env) (hstack : stX.stack = σ) :
    ∃ x', xrun (lowerProg (argsProg args)) stX.toXState = .ok x' ∧
      x'.heap = s'.heap ∧ x'.slots = s.env ∧ x'.stack = vals.reverse ++ σ := by
  have hrunA := runA_argsProg args (AState.ofState s) s vals s' rfl rfl hargs
  have hst : stX.toXState.stack = (AState.ofState s).stack ++ σ := by
    simpa [FXState.toXState, AState.ofState] using hstack
  have hsl : stX.toXState.slots = (AState.ofState s).env := by
    simpa [FXState.toXState, AState.ofState] using hslots
  have hhp : stX.toXState.heap = (AState.ofState s).heap := by
    simpa [FXState.toXState, AState.ofState] using hheap
  obtain ⟨x', hxrun, hxst, hxsl, hxhp⟩ :=
    lowerProg_ok_prefix (argsProg args) (AState.ofState s) stX.toXState σ
      { heap := s'.heap, stack := vals.reverse ++ (AState.ofState s).stack, env := s.env }
      hst hsl hhp hrunA
  refine ⟨x', hxrun, hxhp, ?_, ?_⟩
  · simpa [AState.ofState] using hxsl
  · simpa [AState.ofState] using hxst

/-- 帧链在返回时原样保持（推断用：`runFX` 只看当前帧之上压/弹）。 -/
theorem framesMatch_cons {f : FXFrame} {fs : List FXFrame} {g : Frame} {gs : List Frame}
    (h1 : f.slots = g.env) (h2 : FramesMatch fs gs) : FramesMatch (f :: fs) (g :: gs) := by
  simp [FramesMatch, h1, h2]


/-! ## B4b：`while`/`ite` 结构化 lowering 的语义保持 -/

/-- 由堆/槽一致推出 `FXState.toState = s`。 -/
theorem fxState_toState_eq (stX : FXState) (s : State)
    (hheap : stX.heap = s.heap) (hslots : stX.slots = s.env) :
    stX.toState = s := by
  cases stX with
  | mk regs stack slots frames heap =>
    cases s with
    | mk h e =>
      simp only [FXState.toState] at hheap hslots ⊢
      rw [hheap, hslots]

/-- `{ stX with heap := s.heap, slots := s.env } = stX`（当字段已相等）。 -/
theorem fxState_update_self (stX : FXState) (s : State)
    (hheap : stX.heap = s.heap) (hslots : stX.slots = s.env) :
    ({ stX with heap := s.heap, slots := s.env } : FXState) = stX := by
  cases stX with
  | mk regs stack slots frames heap =>
    cases s with
    | mk h e =>
      simp only at hheap hslots
      subst hheap; subst hslots; rfl

/-- `run` 在 cons 上的单步展开。 -/
theorem run_cons_eq (gas : Nat) (s : State) (i : Instr) (rest : Program) :
    run gas s (i :: rest) =
      (match exec gas s i with
       | .ok s1 => run gas s1 rest
       | .err => .err
       | .timeout => .timeout) := by
  simp only [run]
  rfl

/-- `runFX` 在 `wloop` 上的单步展开。 -/
theorem runFX_wloop (gas : Nat) (P : FXProg) (st : FXState) (cond : Expr)
    (body rest : FXCode) :
    runFX gas P st (.wloop cond body rest) =
      (match runFX gas P st (.wloopBody cond body) with
       | .done st' => runFX gas P st' rest
       | .ret v st' => .ret v st'
       | .err => .err
       | .timeout => .timeout) := by
  rw [runFX]

/-- `runFX` 在 `wloopBody` 上的单步展开。 -/
theorem runFX_wloopBody (gas : Nat) (P : FXProg) (st : FXState) (cond : Expr)
    (body : FXCode) :
    runFX gas P st (.wloopBody cond body) =
      (if gas = 0 then .timeout else
        match eval st.toState cond with
        | none => .err
        | some (v, s1) =>
            let st1 : FXState := { st with heap := s1.heap, slots := s1.env }
            if v = 0 then .done st1
            else
              match runFX (gas - 1) P st1 body with
              | .ret 0 st2 => runFX (gas - 1) P st2 (.wloopBody cond body)
              | .ret _ _ => .err
              | .done _ => .err
              | .err => .err
              | .timeout => .timeout) := by
  rw [runFX]

/-- `fallThroughCode`（压入 `0` 后 `ret`）总是返回 `.ret 0`，并保持堆/槽/
    操作数栈前缀/帧链（寄存器无关紧要）。 -/
theorem runFX_fallThrough (gas : Nat) (P : FXProg) (stX : FXState) (σ : List Nat)
    (hstack : stX.stack = σ) :
    ∃ stX', runFX gas P stX fallThroughCode = .ret 0 stX' ∧
      stX'.heap = stX.heap ∧ stX'.slots = stX.slots ∧ stX'.stack = σ ∧
      stX'.frames = stX.frames := by
  have hev : eval stX.toState (Expr.const 0) = some (0, stX.toState) := rfl
  obtain ⟨x', hxrun, hxheap, hxslots, hxstack⟩ :=
    xrun_compileExpr_prefix (Expr.const 0) stX.toState stX.toState 0 σ stX hev rfl rfl hstack
  unfold fallThroughCode
  rw [runFX]
  rw [hxrun]
  simp only [runFX]
  have hwx : stX.withX x' = { regs := x'.regs, stack := x'.stack, slots := x'.slots,
                              frames := stX.frames, heap := x'.heap } := rfl
  rw [hwx]
  rw [show x'.stack = 0 :: σ from hxstack]
  refine ⟨{ regs := x'.regs, stack := σ, slots := x'.slots, frames := stX.frames,
            heap := x'.heap }, rfl, ?_, ?_, rfl, rfl⟩
  · rw [hxheap]; rfl
  · rw [hxslots]; rfl

/-- `compileBodyCode` 在 `while` 上的展开。 -/
@[simp] theorem compileBodyCode_while (cond : Expr) (body rest : Program) (k : FXCode) :
    compileBodyCode (.while cond body :: rest) k =
      .wloop cond (compileBodyCode body fallThroughCode) (compileBodyCode rest k) := by
  rw [compileBodyCode]

/-- `compileBodyCode` 在 `ite` 上的展开。 -/
@[simp] theorem compileBodyCode_ite (cond : Expr) (t e rest : Program) (k : FXCode) :
    compileBodyCode (.ite cond t e :: rest) k =
      .block (lowerProg (compileExpr cond))
        (.ifZero (compileBodyCode t (compileBodyCode rest k))
          (compileBodyCode e (compileBodyCode rest k))) := by
  rw [compileBodyCode]

/-- 从 `checkProgram` 的 cons 规则拆出头部指令的检查结果。 -/
theorem checkProgram_cons_spec {c c' : CState} {i : Instr} {rest : Program}
    (h : checkProgram c (i :: rest) = some c') :
    ∃ c1, checkInstr c i = some c1 ∧ checkProgram c1 rest = some c' := by
  simp only [checkProgram] at h
  cases hci : checkInstr c i with
  | none => simp [hci] at h
  | some c1 => exact ⟨c1, rfl, by simpa [hci] using h⟩

/-- 从 `checkInstr` 的 `while` 规则拆出前提。 -/
theorem checkInstr_while_spec {c c1 : CState} {cond : Expr} {body : Program}
    (h : checkInstr c (.while cond body) = some c1) :
    checkExpr c cond = some .i64 ∧ checkProgram c body = some c ∧ c1 = c := by
  simp only [checkInstr] at h
  by_cases hTy : checkExpr c cond = some .i64
  · rw [if_pos hTy] at h
    cases hb : checkProgram c body with
    | none => simp [hb] at h
    | some st1 =>
        simp only [hb] at h
        by_cases heq : st1 = c
        · rw [if_pos heq] at h
          simp only [Option.some.injEq] at h
          exact ⟨hTy, by simp [heq], h.symm⟩
        · rw [if_neg heq] at h; simp at h
  · rw [if_neg hTy] at h; simp at h

/-- 从 `checkInstr` 的 `ite` 规则拆出前提。 -/
theorem checkInstr_ite_spec {c c1 : CState} {cond : Expr} {t e : Program}
    (h : checkInstr c (.ite cond t e) = some c1) :
    checkExpr c cond = some .i64 ∧
      ∃ st1 st2, checkProgram c t = some st1 ∧ checkProgram c e = some st2 ∧
        st1 = st2 ∧ c1 = st1 := by
  simp only [checkInstr] at h
  by_cases hTy : checkExpr c cond = some .i64
  · rw [if_pos hTy] at h
    cases h1 : checkProgram c t with
    | none => simp [h1] at h
    | some st1 =>
        cases h2 : checkProgram c e with
        | none => simp [h1, h2] at h
        | some st2 =>
            simp [h1, h2] at h
            obtain ⟨hEq, hcEq⟩ := h
            exact ⟨hTy, st1, st2, rfl, rfl, hEq, hcEq.symm⟩
  · rw [if_neg hTy] at h; simp at h

/-- 程序 `prog` 的编译结果在延续 `k` 处与 Core 结果对应。 -/
def RMatch (P : FXProg) (k : FXCode) (gas : Nat) (stX : FXState) (σ : List Nat)
    (prog : Program) : Outcome → Prop
  | .ok s' =>
      ∃ stX', runFX gas P stX (compileBodyCode prog k) = runFX gas P stX' k ∧
        stX'.heap = s'.heap ∧ stX'.slots = s'.env ∧ stX'.stack = σ ∧
        stX'.frames = stX.frames
  | .err => runFX gas P stX (compileBodyCode prog k) = .err
  | .timeout => runFX gas P stX (compileBodyCode prog k) = .timeout

/-- 循环体节点 `wloopBody` 的结果与一次 `while` 的 Core `exec` 对应。 -/
def SMatch (P : FXProg) (cond : Expr) (body : Program) (gas : Nat) (stX : FXState)
    (σ : List Nat) : Outcome → Prop
  | .ok s' =>
      ∃ stX', runFX gas P stX (.wloopBody cond (compileBodyCode body fallThroughCode)) =
          .done stX' ∧
        stX'.heap = s'.heap ∧ stX'.slots = s'.env ∧ stX'.stack = σ ∧
        stX'.frames = stX.frames
  | .err => runFX gas P stX (.wloopBody cond (compileBodyCode body fallThroughCode)) = .err
  | .timeout => runFX gas P stX (.wloopBody cond (compileBodyCode body fallThroughCode)) = .timeout

/-- R 模式的统一量化（程序 `sizeOf ≤ N`）。 -/
def RSch (P : FXProg) (N : Nat) : Prop :=
  ∀ (prog : Program) (k : FXCode) (gas : Nat) (floor : Nat) (c : CState)
    (s : State) (c' : CState) (stX : FXState) (σ : List Nat) (o : Outcome),
    sizeOf prog ≤ N → checkProgram c prog = some c' → FnWF floor c s →
    stX.heap = s.heap → stX.slots = s.env → stX.stack = σ →
    run gas s prog = o → RMatch P k gas stX σ prog o

/-- S 模式的统一量化（循环体 `sizeOf < N`）。 -/
def SSch (P : FXProg) (N : Nat) : Prop :=
  ∀ (cond : Expr) (body : Program) (gas : Nat) (floor : Nat) (c : CState)
    (s : State) (stX : FXState) (σ : List Nat) (o : Outcome),
    sizeOf body < N → checkExpr c cond = some .i64 → checkProgram c body = some c →
    FnWF floor c s → stX.heap = s.heap → stX.slots = s.env → stX.stack = σ →
    exec gas s (.while cond body) = o → SMatch P cond body gas stX σ o

set_option maxHeartbeats 2000000 in
/-- S：循环体节点 `wloopBody` 精确复现一次 `while` 的 Core `exec`（对 fuel 强归纳；
    循环体内部用更小尺寸的 R）。 -/
theorem s_sim (P : FXProg) (N : Nat) (ihR : ∀ M, M < N → RSch P M) : SSch P N := by
  intro cond body gas
  induction gas using Nat.strongRecOn with
  | _ gas ihGas =>
    intro floor c s stX σ o hbodyLt hcond hbody hw hheap hslots hstack hexec
    have hst : stX.toState = s := fxState_toState_eq stX s hheap hslots
    obtain ⟨v, hv⟩ := checkExpr_eval_fn hcond hw
    by_cases hg0 : gas = 0
    · subst hg0
      have hex : exec 0 s (.while cond body) = .timeout := by
        rw [exec_while_eq]; simp
      rw [hex] at hexec
      rw [← hexec]
      simp only [SMatch.eq_def]
      rw [runFX_wloopBody, if_pos rfl]
    · rw [exec_while_eq, if_neg hg0] at hexec
      cases v with
      | zero =>
          rw [hv] at hexec
          simp only [] at hexec
          have ho : o = .ok s := hexec.symm
          rw [ho]
          simp only [SMatch.eq_def]
          rw [runFX_wloopBody, if_neg hg0, hst, hv]
          simp only []
          refine ⟨{ stX with heap := s.heap, slots := s.env }, rfl, rfl, rfl, hstack, rfl⟩
      | succ v' =>
          rw [hv] at hexec
          simp only [] at hexec
          simp only [SMatch.eq_def]
          rw [runFX_wloopBody, if_neg hg0, hst, hv]
          simp only [Nat.succ_ne_zero, ↓reduceIte]
          rw [fxState_update_self stX s hheap hslots]
          cases hrunB : run (gas - 1) s body with
          | ok s2 =>
              obtain ⟨stX2, hB, hh2, hsl2, hst2, hfr2⟩ := by
                simpa only [RMatch] using
                  ihR (sizeOf body) hbodyLt body fallThroughCode (gas - 1) floor c s c
                    stX σ (.ok s2) (Nat.le_refl _) hbody hw hheap hslots hstack hrunB
              obtain ⟨stX2', hFT, h2h, h2s, h2st, h2fr⟩ :=
                runFX_fallThrough (gas - 1) P stX2 σ hst2
              simp only [hB, hFT]
              rw [show stX.frames = stX2'.frames from by rw [← hfr2, ← h2fr]]
              have hw2 : FnWF floor c s2 := by
                have hs := run_safe_fn floor (gas - 1) c s body c hbody hw
                rw [hrunB] at hs; exact hs
              simp only [hrunB] at hexec
              cases o with
              | ok s' =>
                  exact ihGas (gas - 1) (by omega) floor c s2 stX2' σ (.ok s')
                    hbodyLt hcond hbody hw2 (by rw [h2h, hh2]) (by rw [h2s, hsl2])
                    h2st hexec
              | err =>
                  exact ihGas (gas - 1) (by omega) floor c s2 stX2' σ .err
                    hbodyLt hcond hbody hw2 (by rw [h2h, hh2]) (by rw [h2s, hsl2])
                    h2st hexec
              | timeout =>
                  exact ihGas (gas - 1) (by omega) floor c s2 stX2' σ .timeout
                    hbodyLt hcond hbody hw2 (by rw [h2h, hh2]) (by rw [h2s, hsl2])
                    h2st hexec
          | err =>
              have hRb := ihR (sizeOf body) hbodyLt body fallThroughCode (gas - 1)
                floor c s c stX σ .err (Nat.le_refl _) hbody hw hheap hslots hstack hrunB
              simp only [RMatch] at hRb
              simp only [hRb]
              simp only [hrunB] at hexec
              simp only [← hexec]
          | timeout =>
              have hRb := ihR (sizeOf body) hbodyLt body fallThroughCode (gas - 1)
                floor c s c stX σ .timeout (Nat.le_refl _) hbody hw hheap hslots hstack hrunB
              simp only [RMatch] at hRb
              simp only [hRb]
              simp only [hrunB] at hexec
              simp only [← hexec]


set_option maxHeartbeats 4000000 in
/-- R：任意 Core 程序 `prog` 的编译结果在延续 `k` 处精确复现 Core `run`
    （对 `sizeOf prog` 强归纳；原子指令用无循环宏块，`ite` 用 `ifZero`，
    `while` 用 `wloop`/`wloopBody` 并调用同尺寸的 S）。 -/
theorem r_sim (P : FXProg) (N : Nat) (ihR : ∀ M, M < N → RSch P M)
    (hS : SSch P N) : RSch P N := by
  intro prog k gas floor c s c' stX σ o hsize hc hw hheap hslots hstack hrun
  cases prog with
  | nil =>
      have ho : o = .ok s := by
        rw [← hrun]; rw [run]
      rw [ho]
      simp only [RMatch.eq_def]
      rw [compileBodyCode]
      exact ⟨stX, rfl, hheap, hslots, hstack, rfl⟩
  | cons i rest =>
      obtain ⟨c1, hci, hcrest⟩ := checkProgram_cons_spec hc
      rw [run_cons_eq] at hrun
      have hrestLt : sizeOf rest < N := by
        have h : sizeOf rest < sizeOf (i :: rest) := by simp +arith
        omega
      cases i with
      | skip =>
          have hnw : noWhileI (.skip) = true := rfl
          obtain ⟨q, hq⟩ := (check_compiles_all (sizeOf (Instr.skip))).1 c (.skip) c1
            (Nat.le_refl _) hnw hci
          have hne1 : exec gas s (.skip) ≠ .err :=
            SafeFn.not_err (exec_safe_fn floor gas c s (.skip) c1 hci hw)
          have hne2 : exec gas s (.skip) ≠ .timeout :=
            (no_timeout_all (sizeOf (Instr.skip))).1 c (.skip) c1 (Nat.le_refl _) hnw hci gas s
          obtain ⟨s', hexecOk⟩ := outcome_ok_of_ne_err_ne_timeout hne1 hne2
          have hw1 : FnWF floor c1 s' := by
            simpa [hexecOk] using exec_safe_fn floor gas c s (.skip) c1 hci hw
          obtain ⟨x', hxrun, hxheap, hxslots, hxstack⟩ :=
            xrun_compileInstr_prefix (.skip) q gas s s' σ stX hq hexecOk hheap hslots hstack
          have hcbc : compileBodyCode (.skip :: rest) k =
              .block (lowerProg q) (compileBodyCode rest k) := by
            simp [compileBodyCode, hq]
          simp only [hexecOk] at hrun
          simp only [RMatch.eq_def]
          rw [hcbc, runFX]
          simp only [hxrun]
          cases o with
          | ok s'' =>
              exact (ihR (sizeOf rest) hrestLt) rest k gas floor c1 s' c' (stX.withX x')
                σ (.ok s'') (Nat.le_refl _) hcrest hw1 (by simpa [FXState.withX] using hxheap)
                (by simpa [FXState.withX] using hxslots) (by simpa [FXState.withX] using hxstack) hrun
          | err =>
              exact (ihR (sizeOf rest) hrestLt) rest k gas floor c1 s' c' (stX.withX x')
                σ .err (Nat.le_refl _) hcrest hw1 (by simpa [FXState.withX] using hxheap)
                (by simpa [FXState.withX] using hxslots) (by simpa [FXState.withX] using hxstack) hrun
          | timeout =>
              exact (ihR (sizeOf rest) hrestLt) rest k gas floor c1 s' c' (stX.withX x')
                σ .timeout (Nat.le_refl _) hcrest hw1 (by simpa [FXState.withX] using hxheap)
                (by simpa [FXState.withX] using hxslots) (by simpa [FXState.withX] using hxstack) hrun
      | set v e =>
          have hnw : noWhileI (.set v e) = true := rfl
          obtain ⟨q, hq⟩ := (check_compiles_all (sizeOf (Instr.set v e))).1 c (.set v e) c1
            (Nat.le_refl _) hnw hci
          have hne1 : exec gas s (.set v e) ≠ .err :=
            SafeFn.not_err (exec_safe_fn floor gas c s (.set v e) c1 hci hw)
          have hne2 : exec gas s (.set v e) ≠ .timeout :=
            (no_timeout_all (sizeOf (Instr.set v e))).1 c (.set v e) c1 (Nat.le_refl _) hnw hci gas s
          obtain ⟨s', hexecOk⟩ := outcome_ok_of_ne_err_ne_timeout hne1 hne2
          have hw1 : FnWF floor c1 s' := by
            simpa [hexecOk] using exec_safe_fn floor gas c s (.set v e) c1 hci hw
          obtain ⟨x', hxrun, hxheap, hxslots, hxstack⟩ :=
            xrun_compileInstr_prefix (.set v e) q gas s s' σ stX hq hexecOk hheap hslots hstack
          have hcbc : compileBodyCode (.set v e :: rest) k =
              .block (lowerProg q) (compileBodyCode rest k) := by
            simp [compileBodyCode, hq]
          simp only [hexecOk] at hrun
          simp only [RMatch.eq_def]
          rw [hcbc, runFX]
          simp only [hxrun]
          cases o with
          | ok s'' =>
              exact (ihR (sizeOf rest) hrestLt) rest k gas floor c1 s' c' (stX.withX x')
                σ (.ok s'') (Nat.le_refl _) hcrest hw1 (by simpa [FXState.withX] using hxheap)
                (by simpa [FXState.withX] using hxslots) (by simpa [FXState.withX] using hxstack) hrun
          | err =>
              exact (ihR (sizeOf rest) hrestLt) rest k gas floor c1 s' c' (stX.withX x')
                σ .err (Nat.le_refl _) hcrest hw1 (by simpa [FXState.withX] using hxheap)
                (by simpa [FXState.withX] using hxslots) (by simpa [FXState.withX] using hxstack) hrun
          | timeout =>
              exact (ihR (sizeOf rest) hrestLt) rest k gas floor c1 s' c' (stX.withX x')
                σ .timeout (Nat.le_refl _) hcrest hw1 (by simpa [FXState.withX] using hxheap)
                (by simpa [FXState.withX] using hxslots) (by simpa [FXState.withX] using hxstack) hrun
      | free e =>
          have hnw : noWhileI (.free e) = true := rfl
          obtain ⟨q, hq⟩ := (check_compiles_all (sizeOf (Instr.free e))).1 c (.free e) c1
            (Nat.le_refl _) hnw hci
          have hne1 : exec gas s (.free e) ≠ .err :=
            SafeFn.not_err (exec_safe_fn floor gas c s (.free e) c1 hci hw)
          have hne2 : exec gas s (.free e) ≠ .timeout :=
            (no_timeout_all (sizeOf (Instr.free e))).1 c (.free e) c1 (Nat.le_refl _) hnw hci gas s
          obtain ⟨s', hexecOk⟩ := outcome_ok_of_ne_err_ne_timeout hne1 hne2
          have hw1 : FnWF floor c1 s' := by
            simpa [hexecOk] using exec_safe_fn floor gas c s (.free e) c1 hci hw
          obtain ⟨x', hxrun, hxheap, hxslots, hxstack⟩ :=
            xrun_compileInstr_prefix (.free e) q gas s s' σ stX hq hexecOk hheap hslots hstack
          have hcbc : compileBodyCode (.free e :: rest) k =
              .block (lowerProg q) (compileBodyCode rest k) := by
            simp [compileBodyCode, hq]
          simp only [hexecOk] at hrun
          simp only [RMatch.eq_def]
          rw [hcbc, runFX]
          simp only [hxrun]
          cases o with
          | ok s'' =>
              exact (ihR (sizeOf rest) hrestLt) rest k gas floor c1 s' c' (stX.withX x')
                σ (.ok s'') (Nat.le_refl _) hcrest hw1 (by simpa [FXState.withX] using hxheap)
                (by simpa [FXState.withX] using hxslots) (by simpa [FXState.withX] using hxstack) hrun
          | err =>
              exact (ihR (sizeOf rest) hrestLt) rest k gas floor c1 s' c' (stX.withX x')
                σ .err (Nat.le_refl _) hcrest hw1 (by simpa [FXState.withX] using hxheap)
                (by simpa [FXState.withX] using hxslots) (by simpa [FXState.withX] using hxstack) hrun
          | timeout =>
              exact (ihR (sizeOf rest) hrestLt) rest k gas floor c1 s' c' (stX.withX x')
                σ .timeout (Nat.le_refl _) hcrest hw1 (by simpa [FXState.withX] using hxheap)
                (by simpa [FXState.withX] using hxslots) (by simpa [FXState.withX] using hxstack) hrun
      | store p v =>
          have hnw : noWhileI (.store p v) = true := rfl
          obtain ⟨q, hq⟩ := (check_compiles_all (sizeOf (Instr.store p v))).1 c (.store p v) c1
            (Nat.le_refl _) hnw hci
          have hne1 : exec gas s (.store p v) ≠ .err :=
            SafeFn.not_err (exec_safe_fn floor gas c s (.store p v) c1 hci hw)
          have hne2 : exec gas s (.store p v) ≠ .timeout :=
            (no_timeout_all (sizeOf (Instr.store p v))).1 c (.store p v) c1 (Nat.le_refl _) hnw hci gas s
          obtain ⟨s', hexecOk⟩ := outcome_ok_of_ne_err_ne_timeout hne1 hne2
          have hw1 : FnWF floor c1 s' := by
            simpa [hexecOk] using exec_safe_fn floor gas c s (.store p v) c1 hci hw
          obtain ⟨x', hxrun, hxheap, hxslots, hxstack⟩ :=
            xrun_compileInstr_prefix (.store p v) q gas s s' σ stX hq hexecOk hheap hslots hstack
          have hcbc : compileBodyCode (.store p v :: rest) k =
              .block (lowerProg q) (compileBodyCode rest k) := by
            simp [compileBodyCode, hq]
          simp only [hexecOk] at hrun
          simp only [RMatch.eq_def]
          rw [hcbc, runFX]
          simp only [hxrun]
          cases o with
          | ok s'' =>
              exact (ihR (sizeOf rest) hrestLt) rest k gas floor c1 s' c' (stX.withX x')
                σ (.ok s'') (Nat.le_refl _) hcrest hw1 (by simpa [FXState.withX] using hxheap)
                (by simpa [FXState.withX] using hxslots) (by simpa [FXState.withX] using hxstack) hrun
          | err =>
              exact (ihR (sizeOf rest) hrestLt) rest k gas floor c1 s' c' (stX.withX x')
                σ .err (Nat.le_refl _) hcrest hw1 (by simpa [FXState.withX] using hxheap)
                (by simpa [FXState.withX] using hxslots) (by simpa [FXState.withX] using hxstack) hrun
          | timeout =>
              exact (ihR (sizeOf rest) hrestLt) rest k gas floor c1 s' c' (stX.withX x')
                σ .timeout (Nat.le_refl _) hcrest hw1 (by simpa [FXState.withX] using hxheap)
                (by simpa [FXState.withX] using hxslots) (by simpa [FXState.withX] using hxstack) hrun
      | ite cond t e =>
          obtain ⟨hcond, st1, st2, ht, he, hEq, hc1⟩ := checkInstr_ite_spec hci
          obtain ⟨v, hv⟩ := checkExpr_eval_fn hcond hw
          have htLt : sizeOf t < N := by
            have h : sizeOf t < sizeOf (Instr.ite cond t e :: rest) := by simp +arith
            omega
          have heLt : sizeOf e < N := by
            have h : sizeOf e < sizeOf (Instr.ite cond t e :: rest) := by simp +arith
            omega
          have hcrest_e : checkProgram st2 rest = some c' := by
            rw [← hEq, ← hc1]; exact hcrest
          have hcrest_t : checkProgram st1 rest = some c' := by
            rw [← hc1]; exact hcrest
          simp only [RMatch.eq_def]
          rw [compileBodyCode_ite]
          rw [runFX]
          obtain ⟨xc, hxcrun, xcheap, xcslots, xcstack⟩ :=
            xrun_compileExpr_prefix cond s s v σ stX hv hheap hslots hstack
          simp only [hxcrun]
          rw [runFX]
          rw [show (stX.withX xc).stack = v :: σ from by simpa [FXState.withX] using xcstack]
          cases v with
          | zero =>
              simp only [↓reduceIte]
              have hexecIte : exec gas s (.ite cond t e) = run gas s e := by
                rw [exec]; simp only [hv]
              simp only [hexecIte] at hrun
              cases hre : run gas s e with
              | ok se =>
                  obtain ⟨stXe, hE, eheap, eslots, estack, eframes⟩ := by
                    simpa only [RMatch] using
                      (ihR (sizeOf e) heLt) e (compileBodyCode rest k) gas floor c s st2
                        { stX.withX xc with stack := σ } σ
                        (.ok se) (Nat.le_refl _) he hw (by simpa [FXState.withX] using xcheap)
                        (by simpa [FXState.withX] using xcslots) (by rfl) hre
                  simp only [hre] at hrun
                  rw [hE]
                  simp only [FXState.withX] at eframes
                  rw [← eframes]
                  have hw_se : FnWF floor st2 se := by
                    have hs := run_safe_fn floor gas c s e st2 he hw
                    rw [hre] at hs; exact hs
                  cases o with
                  | ok s'' =>
                      exact (ihR (sizeOf rest) hrestLt) rest k gas floor st2 se c' stXe σ (.ok s'')
                        (Nat.le_refl _) hcrest_e hw_se eheap eslots estack hrun
                  | err =>
                      exact (ihR (sizeOf rest) hrestLt) rest k gas floor st2 se c' stXe σ .err
                        (Nat.le_refl _) hcrest_e hw_se eheap eslots estack hrun
                  | timeout =>
                      exact (ihR (sizeOf rest) hrestLt) rest k gas floor st2 se c' stXe σ .timeout
                        (Nat.le_refl _) hcrest_e hw_se eheap eslots estack hrun
              | err =>
                  have hE : runFX gas P { stX.withX xc with stack := σ }
                      (compileBodyCode e (compileBodyCode rest k)) = .err := by
                    have := (ihR (sizeOf e) heLt) e (compileBodyCode rest k) gas floor c s st2
                      { stX.withX xc with stack := σ } σ .err (Nat.le_refl _) he hw
                      (by simpa [FXState.withX] using xcheap) (by simpa [FXState.withX] using xcslots)
                      (by rfl) hre
                    simpa only [RMatch] using this
                  simp only [hE]
                  simp only [hre] at hrun
                  simp only [← hrun]
              | timeout =>
                  have hE : runFX gas P { stX.withX xc with stack := σ }
                      (compileBodyCode e (compileBodyCode rest k)) = .timeout := by
                    have := (ihR (sizeOf e) heLt) e (compileBodyCode rest k) gas floor c s st2
                      { stX.withX xc with stack := σ } σ .timeout (Nat.le_refl _) he hw
                      (by simpa [FXState.withX] using xcheap) (by simpa [FXState.withX] using xcslots)
                      (by rfl) hre
                    simpa only [RMatch] using this
                  simp only [hE]
                  simp only [hre] at hrun
                  simp only [← hrun]
          | succ v' =>
              simp only [Nat.succ_ne_zero, ↓reduceIte]
              have hexecIte : exec gas s (.ite cond t e) = run gas s t := by
                rw [exec]; simp only [hv, Nat.succ_ne_zero]
              simp only [hexecIte] at hrun
              cases hrt : run gas s t with
              | ok st' =>
                  obtain ⟨stXt, hT, theap, tslots, tstack, tframes⟩ := by
                    simpa only [RMatch] using
                      (ihR (sizeOf t) htLt) t (compileBodyCode rest k) gas floor c s st1
                        { stX.withX xc with stack := σ } σ
                        (.ok st') (Nat.le_refl _) ht hw (by simpa [FXState.withX] using xcheap)
                        (by simpa [FXState.withX] using xcslots) (by rfl) hrt
                  simp only [hrt] at hrun
                  rw [hT]
                  simp only [FXState.withX] at tframes
                  rw [← tframes]
                  have hw_st : FnWF floor st1 st' := by
                    have hs := run_safe_fn floor gas c s t st1 ht hw
                    rw [hrt] at hs; exact hs
                  cases o with
                  | ok s'' =>
                      exact (ihR (sizeOf rest) hrestLt) rest k gas floor st1 st' c' stXt σ (.ok s'')
                        (Nat.le_refl _) hcrest_t hw_st theap tslots tstack hrun
                  | err =>
                      exact (ihR (sizeOf rest) hrestLt) rest k gas floor st1 st' c' stXt σ .err
                        (Nat.le_refl _) hcrest_t hw_st theap tslots tstack hrun
                  | timeout =>
                      exact (ihR (sizeOf rest) hrestLt) rest k gas floor st1 st' c' stXt σ .timeout
                        (Nat.le_refl _) hcrest_t hw_st theap tslots tstack hrun
              | err =>
                  have hT : runFX gas P { stX.withX xc with stack := σ }
                      (compileBodyCode t (compileBodyCode rest k)) = .err := by
                    have := (ihR (sizeOf t) htLt) t (compileBodyCode rest k) gas floor c s st1
                      { stX.withX xc with stack := σ } σ .err (Nat.le_refl _) ht hw
                      (by simpa [FXState.withX] using xcheap) (by simpa [FXState.withX] using xcslots)
                      (by rfl) hrt
                    simpa only [RMatch] using this
                  simp only [hT]
                  simp only [hrt] at hrun
                  simp only [← hrun]
              | timeout =>
                  have hT : runFX gas P { stX.withX xc with stack := σ }
                      (compileBodyCode t (compileBodyCode rest k)) = .timeout := by
                    have := (ihR (sizeOf t) htLt) t (compileBodyCode rest k) gas floor c s st1
                      { stX.withX xc with stack := σ } σ .timeout (Nat.le_refl _) ht hw
                      (by simpa [FXState.withX] using xcheap) (by simpa [FXState.withX] using xcslots)
                      (by rfl) hrt
                    simpa only [RMatch] using this
                  simp only [hT]
                  simp only [hrt] at hrun
                  simp only [← hrun]
      | «while» cond body =>
          obtain ⟨hcond, hbody, hc1⟩ := checkInstr_while_spec hci
          have hbodyLt : sizeOf body < N := by
            have h : sizeOf body < sizeOf (Instr.while cond body :: rest) := by simp +arith
            omega
          have hcrest' : checkProgram c rest = some c' := by
            rw [← hc1]; exact hcrest
          simp only [RMatch.eq_def]
          rw [compileBodyCode_while]
          rw [runFX]
          cases hexecW : exec gas s (.while cond body) with
          | ok s1 =>
              obtain ⟨st1, hWB, h1heap, h1slots, h1stack, h1frames⟩ := by
                simpa only [SMatch] using
                  hS cond body gas floor c s stX σ (.ok s1) hbodyLt hcond hbody hw hheap hslots
                    hstack hexecW
              simp only [hexecW] at hrun
              simp only [hWB]
              rw [show stX.frames = st1.frames from by rw [← h1frames]]
              have hw1 : FnWF floor c s1 := by
                have hs := exec_safe_fn floor gas c s (.while cond body) c1 hci hw
                rw [hexecW] at hs
                simpa [hc1] using hs
              cases o with
              | ok s'' =>
                  exact (ihR (sizeOf rest) hrestLt) rest k gas floor c s1 c' st1 σ (.ok s'')
                    (Nat.le_refl _) hcrest' hw1 h1heap h1slots h1stack hrun
              | err =>
                  exact (ihR (sizeOf rest) hrestLt) rest k gas floor c s1 c' st1 σ .err
                    (Nat.le_refl _) hcrest' hw1 h1heap h1slots h1stack hrun
              | timeout =>
                  exact (ihR (sizeOf rest) hrestLt) rest k gas floor c s1 c' st1 σ .timeout
                    (Nat.le_refl _) hcrest' hw1 h1heap h1slots h1stack hrun
          | err =>
              have hE : runFX gas P stX (.wloopBody cond (compileBodyCode body fallThroughCode)) = .err := by
                have hsm := hS cond body gas floor c s stX σ .err hbodyLt hcond hbody hw hheap
                  hslots hstack hexecW
                simpa only [SMatch] using hsm
              simp only [hE]
              simp only [hexecW] at hrun
              simp only [← hrun]
          | timeout =>
              have hE : runFX gas P stX (.wloopBody cond (compileBodyCode body fallThroughCode)) = .timeout := by
                have hsm := hS cond body gas floor c s stX σ .timeout hbodyLt hcond hbody hw hheap
                  hslots hstack hexecW
                simpa only [SMatch] using hsm
              simp only [hE]
              simp only [hexecW] at hrun
              simp only [← hrun]

/-- 由 `s_sim`/`r_sim` 的相互依赖，用对边界的强归纳得出两者对所有 `N` 成立。
    这是 B4b 的核心：`R`（任意程序，含 `while`/`ite`）与 `S`（循环体）。
    `RSch`/`SSch` 用 `sizeOf` 作秩，`s_sim` 用更小的 `R`、`r_sim` 用同尺寸的
    `S`，强归纳一次给出两者。 -/
theorem body_sim_all (P : FXProg) : ∀ N, RSch P N ∧ SSch P N := by
  intro N
  induction N using Nat.strongRecOn with
  | _ N ih =>
    have ihR : ∀ M, M < N → RSch P M := fun M h => (ih M h).1
    exact ⟨r_sim P N ihR (s_sim P N ihR), s_sim P N ihR⟩

/-- 内层：以函数体语法尺寸为秩的强归纳，FX 复现 FL。 -/
theorem runFX_sim_aux (m : Module) (hmod : checkModule m = true) (gas : Nat)
    (ihGas : ∀ gas' : Nat, gas' < gas →
      ∀ (floor : Nat) (c : CState) (s : State) (body : List FInstr) (c' : CState),
        checkFBody m c body = some c' → FnWF floor c s →
        ∀ (stF : FLState) (stX : FXState) (σ : List Nat),
          stF.toState = s → stX.heap = stF.heap → stX.slots = stF.cur.env →
          stX.stack = σ → FramesMatch stX.frames stF.stack →
          FXMatch stX.frames σ
            (runFL gas' (compileModule m) stF (body.map compileFInstr))
            (runFX gas' (compileFLModule (compileModule m)) stX
              (compileFLBody (body.map compileFInstr)))) :
    ∀ (n : Nat) (floor : Nat) (c : CState) (s : State) (body : List FInstr) (c' : CState),
      sizeOf body ≤ n → checkFBody m c body = some c' →
      FnWF floor c s →
      ∀ (stF : FLState) (stX : FXState) (σ : List Nat),
        stF.toState = s → stX.heap = stF.heap → stX.slots = stF.cur.env →
        stX.stack = σ → FramesMatch stX.frames stF.stack →
        FXMatch stX.frames σ
          (runFL gas (compileModule m) stF (body.map compileFInstr))
          (runFX gas (compileFLModule (compileModule m)) stX
            (compileFLBody (body.map compileFInstr))) := by
  intro n
  induction n using Nat.strongRecOn with
  | _ n ih =>
    intro floor c s body c' hsize hc hw stF stX σ hstate hheap hslots hstack hframes
    have hfuns : ∀ fn ∈ m.funs, checkFun m fn = true := (checkModule_spec hmod).1
    have hwS : FnWF floor c stF.toState := by simpa [hstate] using hw
    cases body with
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
            have hcc : c = c' := Option.some.inj hc
            subst c'
            obtain ⟨v, hv⟩ := checkExpr_eval_fn hty hwS
            have hx := xrun_compileExpr_prefix e stF.toState stF.toState v σ stX hv
              hheap hslots hstack
            obtain ⟨x1, hxrun, hxheap, hxslots, hxstack⟩ := hx
            have hrunFL : runFL gas (compileModule m) stF (FLInstr.ret e :: [])
                = .ret v stF := by
              simp only [runFL, hv]
              cases stF with
              | mk heap cur stack =>
                cases cur with
                | mk env => rfl
            have hrunFX : runFX gas (compileFLModule (compileModule m)) stX
                (compileFLBody (FLInstr.ret e :: ([] : List FLInstr)))
                = .ret v { stX.withX x1 with stack := σ } := by
              simp [compileFLBody, runFX, hxrun, FXState.withX, hxstack]
            have hmap : List.map compileFInstr [FInstr.ret e] = [FLInstr.ret e] := rfl
            rw [hmap, hrunFL, hrunFX]
            refine ⟨rfl, ?_, ?_, rfl, rfl⟩
            · simpa [FXState.withX, FLState.toState] using hxheap
            · simpa [FXState.withX, FLState.toState] using hxslots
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
            have hlt : sizeOf rest < sizeOf (FInstr.base i :: rest) := by simp +arith
            omega
          have hmap : List.map compileFInstr (FInstr.base i :: rest)
              = (FLInstr.base i :: rest.map compileFInstr) := rfl
          have hcprog : checkProgram c [i] = some c1 := by simp [checkProgram, hci]
          have hrunEq : run gas stF.toState [i] = exec gas stF.toState i := by
            cases hex : exec gas stF.toState i with
            | ok s1 => simp [run, hex]
            | err => simp [run, hex]
            | timeout => simp [run, hex]
          cases hexec : exec gas stF.toState i with
          | ok s1 =>
            obtain ⟨stX1, hFX, hh1, hsl1, hst1, hfr1⟩ := by
              simpa only [RMatch] using
                (body_sim_all (compileFLModule (compileModule m)) (sizeOf [i])).1
                  [i] (compileFLBody (rest.map compileFInstr)) gas floor c stF.toState c1 stX σ
                  (.ok s1) (Nat.le_refl _) hcprog hwS
                  (by simpa [FLState.toState] using hheap)
                  (by simpa [FLState.toState] using hslots) hstack (by rw [hrunEq, hexec])
            let st1FL : FLState := { heap := s1.heap, cur := { env := s1.env }, stack := stF.stack }
            have hrunFL : runFL gas (compileModule m) stF
                (FLInstr.base i :: rest.map compileFInstr)
                = runFL gas (compileModule m) st1FL (rest.map compileFInstr) := by
              simp [runFL, hexec, st1FL]
            have hrunFX : runFX gas (compileFLModule (compileModule m)) stX
                (compileFLBody (FLInstr.base i :: rest.map compileFInstr))
                = runFX gas (compileFLModule (compileModule m)) stX1
                    (compileFLBody (rest.map compileFInstr)) := by
              rw [show compileFLBody (FLInstr.base i :: rest.map compileFInstr)
                    = compileBodyCode [i] (compileFLBody (rest.map compileFInstr)) from by
                  rw [compileFLBody]]
              exact hFX
            have hstate1 : st1FL.toState = s1 := by
              cases s1 with
              | mk heap' env' => simp [st1FL, FLState.toState]
            have hw1 : FnWF floor c1 s1 := by
              have hs := exec_safe_fn floor gas c stF.toState i c1 hci hwS
              rw [hexec] at hs; exact hs
            rw [hmap, hrunFL, hrunFX]
            rw [← hfr1]
            exact ih (sizeOf rest) hrestSize floor c1 s1 rest c' (Nat.le_refl _) hc hw1
              st1FL stX1 σ hstate1
              (by simpa [st1FL] using hh1)
              (by simpa [st1FL] using hsl1)
              hst1
              (by simpa [st1FL, hfr1] using hframes)
          | err =>
            have hFX : runFX gas (compileFLModule (compileModule m)) stX
                (compileBodyCode [i] (compileFLBody (rest.map compileFInstr))) = .err := by
              have := (body_sim_all (compileFLModule (compileModule m)) (sizeOf [i])).1
                [i] (compileFLBody (rest.map compileFInstr)) gas floor c stF.toState c1 stX σ
                .err (Nat.le_refl _) hcprog hwS
                (by simpa [FLState.toState] using hheap)
                (by simpa [FLState.toState] using hslots) hstack (by rw [hrunEq, hexec])
              simpa only [RMatch] using this
            have hrunFL : runFL gas (compileModule m) stF
                (FLInstr.base i :: rest.map compileFInstr) = .err := by
              simp [runFL, hexec]
            rw [hmap]
            rw [show compileFLBody (FLInstr.base i :: rest.map compileFInstr)
                  = compileBodyCode [i] (compileFLBody (rest.map compileFInstr)) from by
                rw [compileFLBody]]
            rw [hrunFL, hFX]
            simp [FXMatch]
          | timeout =>
            have hFX : runFX gas (compileFLModule (compileModule m)) stX
                (compileBodyCode [i] (compileFLBody (rest.map compileFInstr))) = .timeout := by
              have := (body_sim_all (compileFLModule (compileModule m)) (sizeOf [i])).1
                [i] (compileFLBody (rest.map compileFInstr)) gas floor c stF.toState c1 stX σ
                .timeout (Nat.le_refl _) hcprog hwS
                (by simpa [FLState.toState] using hheap)
                (by simpa [FLState.toState] using hslots) hstack (by rw [hrunEq, hexec])
              simpa only [RMatch] using this
            have hrunFL : runFL gas (compileModule m) stF
                (FLInstr.base i :: rest.map compileFInstr) = .timeout := by
              simp [runFL, hexec]
            rw [hmap]
            rw [show compileFLBody (FLInstr.base i :: rest.map compileFInstr)
                  = compileBodyCode [i] (compileFLBody (rest.map compileFInstr)) from by
                rw [compileFLBody]]
            rw [hrunFL, hFX]
            simp [FXMatch]
      | call f args x =>
        rw [checkFBody_cons_call] at hc
        cases hci : checkFInstr m c (.call f args x) with
        | none => rw [hci] at hc; simp at hc
        | some cNew =>
          simp only [hci] at hc
          obtain ⟨hxLive, fn, hlook, hlen, hall, hceq⟩ := checkFInstr_call_spec hci
          have hfn : checkFun m fn = true := hfuns fn (lookupFun_mem hlook)
          obtain ⟨hnd, hres, cCal', hcCal, hliveCal⟩ := checkFun_spec hfn
          have hrestSize : sizeOf rest < n := by
            have hlt : sizeOf rest < sizeOf (FInstr.call f args x :: rest) := by simp +arith
            omega
          obtain ⟨vals, hvals, hvlen⟩ := evalArgs_sound hall hwS
          have hvalLen : vals.length = fn.params.length := by rw [hvlen, hlen]
          have hxargs := xrun_argsProg_prefix args stF.toState vals stF.toState σ stX hvals
            hheap hslots hstack
          obtain ⟨x1, hxrun, hxheap, hxslots, hxstack⟩ := hxargs
          have hmap : List.map compileFInstr (FInstr.call f args x :: rest)
              = (FLInstr.call f args x :: rest.map compileFInstr) := rfl
          by_cases hg0 : gas = 0
          · have hrunFL : runFL gas (compileModule m) stF
                (FLInstr.call f args x :: rest.map compileFInstr) = .timeout := by
              simp [runFL, hg0]
            have hrunFX : runFX gas (compileFLModule (compileModule m)) stX
                (compileFLBody (FLInstr.call f args x :: rest.map compileFInstr)) = .timeout := by
              simp [compileFLBody, runFX, hxrun, hg0]
            rw [hmap, hrunFL, hrunFX]
            simp [FXMatch]
          · have hpos : 0 < gas := Nat.pos_of_ne_zero hg0
            let calleeFloor : Nat := stF.toState.heap.next
            let sc : State := { stF.toState with env := bindParams fn.params vals }
            let cCal : CState := { live := [], scal := fn.params ++ [fn.result] }
            have hnd' : (fn.params ++ [fn.result]).Nodup := nodup_append_singleton hnd hres
            have hfloorEq : calleeFloor = sc.heap.next := rfl
            have hheapLt : ∀ a nn, sc.heap.size a = some nn → a < sc.heap.next := by
              intro a nn hn
              simpa [sc] using hwS.heap_lt_next a nn hn
            have hwEntry : FnWF calleeFloor cCal sc :=
              FnWF.calleeEntry (s := sc) (params := fn.params ++ [fn.result])
                hnd' hfloorEq hheapLt
            let calleeFL : FLState :=
              { heap := stF.toState.heap, cur := { env := bindParams fn.params vals },
                stack := stF.cur :: stF.stack }
            let callerFX : FXFrame := { slots := x1.slots, stack := σ, dst := x }
            let calleeFX : FXState :=
              { regs := x1.regs, stack := [], slots := bindParams fn.params vals,
                frames := callerFX :: stX.frames, heap := x1.heap }
            have hlookFX : lookupFXFun (compileFLModule (compileModule m)).funs f =
                some (compileFXFun (compileFun fn)) := by
              rw [lookupFXFun_compileFLModule_compileModule, hlook]
              rfl
            have hpop : popN args.length x1.stack = some (vals.reverse, σ) := by
              rw [hxstack]
              have hlenrev : vals.reverse.length = args.length := by simp [hvlen]
              rw [← hlenrev]
              exact popN_length_append vals.reverse σ
            have hpop' : popN fn.params.length x1.stack
                = some (vals.reverse, σ) := by
              simpa [hlen] using hpop
            have hrunFL : runFL gas (compileModule m) stF
                (FLInstr.call f args x :: rest.map compileFInstr)
                = match runFL (gas - 1) (compileModule m) calleeFL
                          (fn.body.map compileFInstr) with
                  | .ret v st2 =>
                      match st2.stack with
                      | caller :: saved =>
                          runFL gas (compileModule m)
                            { heap := st2.heap,
                              cur := { env := fun y => if y = x then v else caller.env y },
                              stack := saved }
                            (rest.map compileFInstr)
                      | [] => .err
                  | .err => .err
                  | .timeout => .timeout := by
              simp [runFL, hg0, hvals, lookupFLFun_compileModule, hlook, hvalLen, calleeFL]
              rfl
            have hrunFX : runFX gas (compileFLModule (compileModule m)) stX
                (compileFLBody (FLInstr.call f args x :: rest.map compileFInstr))
                = match runFX (gas - 1) (compileFLModule (compileModule m)) calleeFX
                          (compileFLBody (fn.body.map compileFInstr)) with
                  | .ret v st2 =>
                      match st2.frames with
                      | caller' :: saved =>
                          runFX gas (compileFLModule (compileModule m))
                            { regs := st2.regs, stack := caller'.stack,
                              slots := fun y => if y = caller'.dst then v else caller'.slots y,
                              frames := saved, heap := st2.heap }
                            (compileFLBody (rest.map compileFInstr))
                      | [] => .err
                  | .done _ => .err
                  | .err => .err
                  | .timeout => .timeout := by
              simp [compileFLBody, runFX, hxrun, hg0, hpop', hlookFX, hlen,
                compileFun, calleeFX, callerFX, FXState.withX, List.reverse_reverse]
            have hcal := ihGas (gas - 1) (by omega) calleeFloor cCal sc fn.body cCal'
              hcCal hwEntry calleeFL calleeFX [] rfl
              (by simpa [calleeFX, calleeFL] using hxheap)
              rfl rfl
              (framesMatch_cons (f := callerFX) (g := stF.cur)
                (by simpa [callerFX, FLState.toState] using hxslots) hframes)
            rw [hmap, hrunFL, hrunFX]
            cases hcr : runFL (gas - 1) (compileModule m) calleeFL
                (fn.body.map compileFInstr) with
            | err =>
              rw [hcr] at hcal
              have hfxe := FXMatch.err hcal
              simp [hcr, hfxe, FXMatch]
            | timeout =>
              rw [hcr] at hcal
              have hfxto := FXMatch.timeout hcal
              simp [hcr, hfxto, FXMatch]
            | ret v0 s2 =>
              rw [hcr] at hcal
              obtain ⟨stX2, hfxret, hheap2, hslots2, hstack2, hframes2⟩ := FXMatch.ret hcal
              rw [hfxret]
              dsimp only
              let st3FL : FLState :=
                { heap := s2.heap,
                  cur := { env := fun y => if y = x then v0 else stF.cur.env y },
                  stack := stF.stack }
              let st3FX : FXState :=
                { regs := stX2.regs, stack := callerFX.stack,
                  slots := fun y => if y = callerFX.dst then v0 else callerFX.slots y,
                  frames := stX.frames, heap := stX2.heap }
              have hsimCal := runFL_sim m (gas - 1) calleeFL sc fn.body rfl rfl
              rw [hcr] at hsimCal
              cases hbodyCal : runBody (gas - 1) m sc fn.body with
              | err => rw [hbodyCal] at hsimCal; simp [OutcomeMatch] at hsimCal
              | timeout => rw [hbodyCal] at hsimCal; simp [OutcomeMatch] at hsimCal
              | ret vc sc2 =>
                rw [hbodyCal] at hsimCal
                obtain ⟨hvEq, hheapEq, henvEq, hstackEq⟩ := hsimCal
                have hw2c := (runBody_safe (gas - 1) m hmod calleeFloor cCal sc fn.body
                  cCal' hcCal hwEntry).2 vc sc2 hbodyCal
                obtain ⟨hw2core, hlowCalCore⟩ := hw2c
                have hstateS2 : s2.toState = sc2 := FLState.toState_eq hheapEq henvEq
                have hw2 : FnWF calleeFloor cCal' s2.toState := by
                  rwa [hstateS2]
                have hlow : ∀ a, a < calleeFloor → s2.heap.size a = stF.toState.heap.size a := by
                  intro a ha
                  have h1 := hlowCalCore a ha
                  rw [← hheapEq] at h1
                  simpa [sc] using h1
                have hw3 : FnWF floor cNew st3FL.toState := by
                  have hcr' := FnWF.callRestore (s := stF.toState) (s2 := s2.toState)
                    (c := c) (c' := cCal') (x := x) (v := v0)
                    hwS hxLive (by rfl) hw2 hliveCal hlow
                  rw [← hceq] at hcr'
                  simpa [st3FL, FLState.toState] using hcr'
                have hfl : (match s2.stack with
                    | caller :: saved =>
                        runFL gas (compileModule m)
                          { heap := s2.heap,
                            cur := { env := fun y => if y = x then v0 else caller.env y },
                            stack := saved }
                          (rest.map compileFInstr)
                    | [] => .err)
                    = runFL gas (compileModule m) st3FL (rest.map compileFInstr) := by
                  rw [hstackEq]
                have hfx : (match stX2.frames with
                    | caller' :: saved =>
                        runFX gas (compileFLModule (compileModule m))
                          { regs := stX2.regs, stack := caller'.stack,
                            slots := fun y => if y = caller'.dst then v0 else caller'.slots y,
                            frames := saved, heap := stX2.heap }
                          (compileFLBody (rest.map compileFInstr))
                    | [] => .err)
                    = runFX gas (compileFLModule (compileModule m)) st3FX
                        (compileFLBody (rest.map compileFInstr)) := by
                  rw [hframes2]
                rw [hfl, hfx]
                exact ih (sizeOf rest) hrestSize floor cNew st3FL.toState rest c'
                  (Nat.le_refl _) hc hw3 st3FL st3FX σ rfl
                  (by simpa [st3FX, st3FL] using hheap2)
                  (by funext y
                      simp [st3FX, st3FL, callerFX, FLState.toState, hxslots])
                  (by simp [st3FX, callerFX])
                  (by simpa [st3FX, st3FL] using hframes)

/-- 外层：对 gas 强归纳。 -/
theorem runFX_sim (m : Module) (hmod : checkModule m = true) (gas : Nat) :
    ∀ (floor : Nat) (c : CState) (s : State) (body : List FInstr) (c' : CState),
      checkFBody m c body = some c' → FnWF floor c s →
      ∀ (stF : FLState) (stX : FXState) (σ : List Nat),
        stF.toState = s → stX.heap = stF.heap → stX.slots = stF.cur.env →
        stX.stack = σ → FramesMatch stX.frames stF.stack →
        FXMatch stX.frames σ
          (runFL gas (compileModule m) stF (body.map compileFInstr))
          (runFX gas (compileFLModule (compileModule m)) stX
            (compileFLBody (body.map compileFInstr))) := by
  induction gas using Nat.strongRecOn with
  | _ gas ihGas =>
    intro floor c s body c' hc hw stF stX σ hstate hheap hslots hstack hframes
    exact runFX_sim_aux m hmod gas (fun gas' hlt => ihGas gas' hlt)
      (sizeOf body) floor c s body c' (Nat.le_refl _) hc hw stF stX σ
      hstate hheap hslots hstack hframes

/-- 初始状态下 `runFL` 与 `runFX` 的模拟关系（模块主函数体）。 -/
theorem runFX_sim_initial {m : Module} (hcheck : checkModule m = true) (gas : Nat) :
    FXMatch [] []
      (runFL gas (compileModule m) initialFLState (m.main.map compileFInstr))
      (runFX gas (compileFLModule (compileModule m)) initialFXState
        (compileFLBody (m.main.map compileFInstr))) := by
  obtain ⟨c', hc', _⟩ := (checkModule_spec hcheck).2
  exact runFX_sim m hcheck gas 0 CState.empty initialState m.main c' hc'
    FnWF.empty_init initialFLState initialFXState [] rfl rfl rfl rfl
    (by simp [initialFXState, initialFLState, FramesMatch])

/-! ## 模块级正确性 -/

theorem runFXModule_ret {m : Module} {gas : Nat} {v : Nat} {s : State}
    (hcheck : checkModule m = true)
    (hrun : runFLModule gas (compileModule m) = .ret v s) :
    runFXModule gas (compileFLModule (compileModule m)) = .ret v s := by
  unfold runFLModule at hrun
  cases hb : runFL gas (compileModule m) initialFLState (m.main.map compileFInstr) with
  | err => simp [hb] at hrun
  | timeout => simp [hb] at hrun
  | ret v0 st0 =>
      have hrun' : FOutcome.ret (st0.cur.env m.mainResult) st0.toState =
          FOutcome.ret v s := by simpa [hb] using hrun
      injection hrun' with hv hs
      subst v
      subst s
      have hsim := runFX_sim_initial hcheck gas
      rw [hb] at hsim
      obtain ⟨stX, hfx, hhX, hsX, _hstack, _hframes⟩ := FXMatch.ret hsim
      have hstX : stX.toState = st0.toState := by
        cases stX with
        | mk regs stack slots frames heap =>
          cases st0 with
          | mk heap0 cur0 stack0 =>
            cases cur0 with
            | mk env0 =>
              simp only [FXState.toState, FLState.toState] at hhX hsX ⊢
              rw [hhX, hsX]
      unfold runFXModule
      rw [compileFLModule_main, compileModule_main_body, hfx]
      show FOutcome.ret (stX.toState.env m.mainResult) stX.toState =
        FOutcome.ret (st0.cur.env m.mainResult) st0.toState
      rw [hstX]
      rfl

theorem runFXModule_timeout {m : Module} {gas : Nat}
    (hcheck : checkModule m = true)
    (hrun : runFLModule gas (compileModule m) = .timeout) :
    runFXModule gas (compileFLModule (compileModule m)) = .timeout := by
  unfold runFLModule at hrun
  cases hb : runFL gas (compileModule m) initialFLState (m.main.map compileFInstr) with
  | err => simp [hb] at hrun
  | ret v0 st0 => simp [hb] at hrun
  | timeout =>
      have hsim := runFX_sim_initial hcheck gas
      rw [hb] at hsim
      have hfx := FXMatch.timeout hsim
      unfold runFXModule
      rw [compileFLModule_main, compileModule_main_body, hfx]

theorem runFXModule_no_err {m : Module} {gas : Nat} (hcheck : checkModule m = true) :
    runFXModule gas (compileFLModule (compileModule m)) ≠ .err := by
  intro herr
  unfold runFXModule at herr
  cases hb : runFL gas (compileModule m) initialFLState (m.main.map compileFInstr) with
  | err =>
      exact runFLModule_no_err (gas := gas) hcheck (by unfold runFLModule; rw [compileModule_main_body]; simp [hb])
  | timeout =>
      have hsim := runFX_sim_initial hcheck gas
      rw [hb] at hsim
      have hfx := FXMatch.timeout hsim
      rw [compileFLModule_main, compileModule_main_body, hfx] at herr
      simp at herr
  | ret v0 st0 =>
      have hsim := runFX_sim_initial hcheck gas
      rw [hb] at hsim
      obtain ⟨stX, hfx, _hhX, _hsX, _hstack, _hframes⟩ := FXMatch.ret hsim
      rw [compileFLModule_main, compileModule_main_body, hfx] at herr
      simp at herr

theorem runFXModule_no_leak {m : Module} {gas : Nat} {v : Nat} {s : State}
    (hcheck : checkModule m = true)
    (hfx : runFXModule gas (compileFLModule (compileModule m)) = .ret v s) :
    ∀ a, s.heap.size a = none := by
  have hfl_ret : runFLModule gas (compileModule m) = .ret v s := by
    unfold runFXModule at hfx
    cases hb : runFL gas (compileModule m) initialFLState (m.main.map compileFInstr) with
    | err =>
        exact absurd (by unfold runFLModule; rw [compileModule_main_body]; simp [hb]) (runFLModule_no_err (gas := gas) hcheck)
    | timeout =>
        have hsim := runFX_sim_initial hcheck gas
        rw [hb] at hsim
        have hfxr := FXMatch.timeout hsim
        rw [compileFLModule_main, compileModule_main_body, hfxr] at hfx
        simp at hfx
    | ret v0 st0 =>
        have hsim := runFX_sim_initial hcheck gas
        rw [hb] at hsim
        obtain ⟨stX, hfxr, hhX, hsX, _hstack, _hframes⟩ := FXMatch.ret hsim
        rw [compileFLModule_main, compileModule_main_body, hfxr] at hfx
        simp only [FOutcome.ret.injEq] at hfx
        obtain ⟨hv, hs⟩ := hfx
        subst v
        subst s
        have hstX : stX.toState = st0.toState := by
          cases stX with
          | mk regs stack slots frames heap =>
            cases st0 with
            | mk heap0 cur0 stack0 =>
              cases cur0 with
              | mk env0 =>
                simp only [FXState.toState, FLState.toState] at hhX hsX ⊢
                rw [hhX, hsX]
        unfold runFLModule
        rw [compileModule_main_body, hb]
        show FOutcome.ret (st0.cur.env m.mainResult) st0.toState =
          FOutcome.ret (stX.toState.env m.mainResult) stX.toState
        rw [hstX]
        rfl
  exact runFLModule_no_leak hcheck hfl_ret

/-- **B3 主定理**：检查通过的模块，Core 正常返回 ⇒ x86 子集从初始状态返回
    相同值、相同堆，且出口堆为空（无泄漏）。超时映射单独给出；永不 err。
    相比 B3 初版已去掉 `noWhile` 假设：`while`/`ite` 经 `R`（`r_sim`）覆盖。 -/
theorem compileFL_correct {m : Module} {gas : Nat} (hcheck : checkModule m = true) :
    (∀ (v : Nat) (s : State), runModule gas m = .ret v s →
        runFXModule gas (compileFLModule (compileModule m)) = .ret v s ∧
          (∀ a, s.heap.size a = none)) ∧
      (runModule gas m = .timeout →
        runFXModule gas (compileFLModule (compileModule m)) = .timeout) ∧
      runFXModule gas (compileFLModule (compileModule m)) ≠ .err :=
  ⟨fun _ _ h => ⟨runFXModule_ret hcheck (runFLModule_ret h),
      (checkModule_ret_no_leak hcheck h).1⟩,
    fun h => runFXModule_timeout hcheck (runFLModule_timeout h),
    runFXModule_no_err hcheck⟩

/-- **B3 安全性**：检查通过 ⇒ x86 子集不 err；正常返回时堆为空（无泄漏）。 -/
theorem compileFL_safe {m : Module} {gas : Nat} (hcheck : checkModule m = true) :
    runFXModule gas (compileFLModule (compileModule m)) ≠ .err ∧
      (∀ (v : Nat) (s : State),
        runFXModule gas (compileFLModule (compileModule m)) = .ret v s →
          ∀ a, s.heap.size a = none) :=
  ⟨runFXModule_no_err hcheck, fun _ _ h => runFXModule_no_leak hcheck h⟩
end NsoarVer.Backend
