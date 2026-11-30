import NsoarVer.Backend.OwnLIR
import NsoarVer.Backend.FnX64
import NsoarVer.Proofs.Refinement
import NsoarVer.Proofs.CompilerCorrectness
import NsoarVer.Proofs.X64Refinement

/-!
# B5c：CoreOwn → FnX64（owned/borrowed 参数与返回的 x86-64 子集 ABI）

本文件把 B5b 的 CoreOwn → FnLIR 组合推到 FnX64，证明 owned/borrowed 参数与
返回在 x86-64 子集上的**语义保持**（同值、同堆的返回值；超时映射；检查通过
则不 `err`、不泄漏）。

## 为什么不直接对擦除后的模块复用 B3

B5b 的擦除 `eraseOModule` 删掉了所有权/模式信息，只保留形参**名字**。若把
`checkModule (eraseOModule m)` 当作 B3 的前提，会失败：`CoreFn.checkFun` 把
函数入口固定为 `{ live := [], scal := params ++ [result] }`，于是**指针形参落在
标量集合**，任何对它的 `free`/`store`/`load` 都会被 Core 检查器拒绝。
`checker_erasure_fails` 给出具体反例，说明「`checkModuleO m = true` ⇒
`checkModule (eraseOModule m) = true`」**不成立**（这是 B5c 的精确边界）。

因此本文件不依赖擦除后的 CoreFn 检查器，而是：

1. 证明**检查器无关**的核心程序 lowering 模拟 `r_simX`/`s_simX`：Core
   `run` 的任意结果（ok/err/timeout）都被 `compileBodyCode` 在 x86 子集上精确
   复现。它不需要任何检查器/`FnWF`，因为在 `err`/`timeout` 分支里两侧同步
   报错/超时即可（`RMatch` 正好把 `.err↔.err`、`.timeout↔.timeout` 视为成功）。
   这是对 B4b `r_sim`/`s_sim` 的**去检查器**版本，可复用其全部结构化 lowering
   引理（`compileBodyCode_ite/while`、`runFX_wloop/wloopBody`、`lowerProg_*`）。
2. 在 CoreOwn 层证明检查器无关的驱动 `runBodyO_FX`：`runBodyO` 与
   `runFX (compileFLModule (compileOModule m))` 逐指令对应（`OFXMatch`）。
   `call` 的实参 `evalCArgs` 天然**总是求值成功**，避免了 CoreFn 实参可能
   `err` 的 `gas = 0` 次序差异。
3. 组合出 `compileOFX_correct` / `compileOFX_safe`：正确性只用到 (2)（对**任何**
   `OModule` 成立）；安全性（不 `err`/不泄漏）来自 `checkModuleO` 与 B5 的
   `checkModuleO_sound` / `checkModuleO_ret_no_leak`。

## 覆盖边界

仍只覆盖 x86-64 **子集**（栈传参的简化 ABI，非真实寄存器调用约定），
递归只证不 `err/timeout`（不证终止）。B5c **不**等于 M1-A 完成，也**不**宣称
端到端认证。
-/

namespace NsoarVer.Backend

open NsoarVer.Core
open NsoarVer.CoreFn
open NsoarVer.CoreOwn

/-! ## 1. 边界：直接擦除后的 CoreFn 检查器不成立 -/

/-- 反例模块：唯一函数取一个 `ownedPtr` 形参，体内 `free` 它后返回标量 0。
    CoreOwn 检查器接受（owned 形参被恰好消费一次），但擦除后落入 `CoreFn`
    的标量形参集合，`free` 被 Core 检查器拒绝。 -/
def badOModule : OModule :=
  { funs :=
      [ { name := 1
          params := [{ name := 1, mode := .ownedPtr }]
          retMode := .scalar
          body := [.base (.free (.var 1)), .ret (.const 0)] } ]
    main := [.ret (.const 0)]
    mainResult := 0 }

/-- `checkModuleO` 接受反例（owned 形参被消费）。 -/
theorem badOModule_checks : checkModuleO badOModule = true := by decide

/-- 擦除后 `CoreFn.checkModule` 拒绝反例（指针形参在标量集合，不能 `free`）。 -/
theorem badOModule_erased_rejected : checkModule (eraseOModule badOModule) = false := by
  decide

/-- **边界定理**：不存在「`checkModuleO m = true` ⇒
    `checkModule (eraseOModule m) = true`」这样的通用检查器擦除。 -/
theorem checker_erasure_fails :
    ¬ (∀ m : OModule, checkModuleO m = true → checkModule (eraseOModule m) = true) := by
  intro h
  have h1 := h badOModule badOModule_checks
  rw [badOModule_erased_rejected] at h1
  exact Bool.noConfusion h1

/-! ## 2. 表达式求值失败 ⇒ 编译的 LIR 报错

下面证明 `compileExpr` 的**失败**方向：`eval` 返回 `none` 时，编译出的栈机
程序也 `err`。B2/M0.5 只证了 `ok` 方向（`compileExpr_correct`），这是去检查器
模拟处理 `err` 分支所必需的补片。 -/

/-- `compileExpr` 失败方向。 -/
theorem compileExpr_runA_none (e : Expr) :
    ∀ (s : State) (as : AState), as.env = s.env → as.heap = s.heap →
      eval s e = none → runA (compileExpr e) as = .err := by
  induction e with
  | «const» n =>
      intro s as he hh h
      simp [eval] at h
  | «var» x =>
      intro s as he hh h
      simp [eval] at h
  | «add» a b iha ihb =>
      intro s as he hh h
      simp only [eval] at h
      cases hva : eval s a with
      | none =>
          simp only [hva] at h
          have hA := iha s as he hh hva
          simp only [compileExpr]
          rw [runA_append]
          simp [hA]
      | some pa =>
          obtain ⟨va, s1⟩ := pa
          simp only [hva] at h
          cases hvb : eval s1 b with
          | none =>
              have hAs : ({ as with heap := s1.heap, stack := va :: as.stack } : AState).env
                  = s1.env := by simp [he, eval_env hva]
              have hHs : ({ as with heap := s1.heap, stack := va :: as.stack } : AState).heap
                  = s1.heap := rfl
              have hB := ihb s1 _ hAs hHs hvb
              have hA := compileExpr_correct a s as va s1 he hh hva
              simp only [compileExpr]
              simp only [runA_append, hA, hB]
          | some pb => simp [hvb] at h
  | «load» p ih =>
      intro s as he hh h
      simp only [eval] at h
      cases hp : eval s p with
      | none =>
          simp only [hp] at h
          have hP := ih s as he hh hp
          simp only [compileExpr]
          rw [runA_append]
          simp [hP]
      | some pa =>
          obtain ⟨a, s1⟩ := pa
          simp only [hp] at h
          cases hsz : s1.heap.size a with
          | none =>
              have hP := compileExpr_correct p s as a s1 he hh hp
              simp only [compileExpr]
              rw [runA_append]
              rw [hP]
              simp [runA, astep, hsz]
          | some m =>
              simp only [hsz] at h
              by_cases hpos : m > 0
              · rw [if_pos hpos] at h
                exact absurd h (by simp)
              · have hP := compileExpr_correct p s as a s1 he hh hp
                simp only [compileExpr]
                rw [runA_append]
                rw [hP]
                simp [runA, astep, hsz, hpos]
  | «alloc» n ih =>
      intro s as he hh h
      simp only [eval] at h
      cases hn : eval s n with
      | none =>
          simp only [hn] at h
          have hN := ih s as he hh hn
          simp only [compileExpr]
          rw [runA_append]
          simp [hN]
      | some pn => simp [hn] at h

/-- 表达式 `eval` 失败时，其 lowering 在任意栈前缀/一致状态下报错。 -/
theorem xrun_compileExpr_err (e : Expr) (s : State) (σ : List Nat) (stX : FXState)
    (hheap : stX.heap = s.heap) (hslots : stX.slots = s.env) (hstack : stX.stack = σ)
    (hev : eval s e = none) :
    xrun (lowerProg (compileExpr e)) stX.toXState = .err := by
  let a : AState := { stack := σ, env := s.env, heap := s.heap }
  have hrunA : runA (compileExpr e) a = .err :=
    compileExpr_runA_none e s a rfl rfl hev
  have hrel : ARel a stX.toXState :=
    ⟨by simp [a, FXState.toXState, hstack],
     by simp [a, FXState.toXState, hslots],
     by simp [a, FXState.toXState, hheap]⟩
  have hx := lowerProg_correct (compileExpr e) a stX.toXState hrel
  simpa only [hrunA] using hx

/-! ## 3. 检查器无关的核心 lowering 模拟

`r_simX`/`s_simX` 是 B4b `r_sim`/`s_sim` 的**去检查器**版本：不再携带
`checkProgram`/`FnWF`，`CState` 与分离地板全部删除。`RMatch`/`SMatch` 已把
两侧同步的 `err`/`timeout` 视为对应，因此无需检查器即可完成结构化归纳。
唯一的补片是表达式/原子指令失败方向的 lowering  faithfulness（上一节）。 -/

/-- 检查器无关的 R 量化：任意 Core 程序的结果都被 lowering 精确复现。 -/
def RSchX (P : FXProg) (N : Nat) : Prop :=
  ∀ (prog : Program) (k : FXCode) (gas : Nat) (s : State) (stX : FXState)
    (σ : List Nat) (o : Outcome),
    sizeOf prog ≤ N → stX.heap = s.heap → stX.slots = s.env → stX.stack = σ →
    run gas s prog = o → RMatch P k gas stX σ prog o

/-- 检查器无关的 S 量化（循环体）。 -/
def SSchX (P : FXProg) (N : Nat) : Prop :=
  ∀ (cond : Expr) (body : Program) (gas : Nat) (s : State) (stX : FXState)
    (σ : List Nat) (o : Outcome),
    sizeOf body < N → stX.heap = s.heap → stX.slots = s.env → stX.stack = σ →
    exec gas s (.while cond body) = o → SMatch P cond body gas stX σ o

set_option maxHeartbeats 2000000 in
/-- S（去检查器）：`wloopBody` 精确复现一次 `while` 的 Core `exec`。 -/
theorem s_simX (P : FXProg) (N : Nat) (ihR : ∀ M, M < N → RSchX P M) : SSchX P N := by
  intro cond body gas
  induction gas using Nat.strongRecOn with
  | _ gas ihGas =>
    intro s stX σ o hbodyLt hheap hslots hstack hexec
    have hst : stX.toState = s := fxState_toState_eq stX s hheap hslots
    simp only [SMatch.eq_def]
    by_cases hg0 : gas = 0
    · subst hg0
      have hex : exec 0 s (.while cond body) = .timeout := by rw [exec_while_eq]; simp
      rw [hex] at hexec
      rw [← hexec]
      rw [runFX_wloopBody, if_pos rfl]
    · rw [exec_while_eq, if_neg hg0] at hexec
      rw [runFX_wloopBody, if_neg hg0]
      rw [hst]
      cases hev : eval s cond with
      | none =>
          simp only [hev] at hexec ⊢
          simp only [← hexec]
      | some p =>
          obtain ⟨v, s1⟩ := p
          simp only [hev] at hexec ⊢
          cases v with
          | zero =>
              simp only []
              have ho : o = .ok s1 := hexec.symm
              rw [ho]
              exact ⟨{ stX with heap := s1.heap, slots := s1.env }, rfl, rfl, rfl, hstack, rfl⟩
          | succ v' =>
              simp only [Nat.succ_ne_zero, ↓reduceIte] at hexec ⊢
              cases hrunB : run (gas - 1) s1 body with
              | ok s2 =>
                  obtain ⟨stX2, hB, hh2, hsl2, hst2, hfr2⟩ := by
                    simpa only [RMatch] using
                      ihR (sizeOf body) hbodyLt body fallThroughCode (gas - 1) s1
                        { stX with heap := s1.heap, slots := s1.env } σ (.ok s2)
                        (Nat.le_refl _) rfl rfl hstack hrunB
                  obtain ⟨stX2', hFT, h2h, h2s, h2st, h2fr⟩ :=
                    runFX_fallThrough (gas - 1) P stX2 σ hst2
                  simp only [hB, hFT]
                  rw [show stX.frames = stX2'.frames from by rw [← hfr2, ← h2fr]]
                  simp only [hrunB] at hexec
                  rw [← hexec]
                  exact ihGas (gas - 1) (by omega) s2 stX2' σ (exec (gas - 1) s2 (.while cond body))
                    hbodyLt (by rw [h2h, hh2]) (by rw [h2s, hsl2]) h2st rfl
              | err =>
                  have hRb := ihR (sizeOf body) hbodyLt body fallThroughCode (gas - 1) s1
                    { stX with heap := s1.heap, slots := s1.env } σ .err
                    (Nat.le_refl _) rfl rfl hstack hrunB
                  simp only [RMatch] at hRb
                  simp only [hRb]
                  simp only [hrunB] at hexec
                  simp only [← hexec]
              | timeout =>
                  have hRb := ihR (sizeOf body) hbodyLt body fallThroughCode (gas - 1) s1
                    { stX with heap := s1.heap, slots := s1.env } σ .timeout
                    (Nat.le_refl _) rfl rfl hstack hrunB
                  simp only [RMatch] at hRb
                  simp only [hRb]
                  simp only [hrunB] at hexec
                  simp only [← hexec]

/-! ### 原子指令的 `runA` 语义（ok/err 两个方向）

这些引理把 `exec` 的单个结果映射到编译后的栈机 `runA`：`skip`/`set`/`free`/`store`
的每个 `exec` 分支（含所有失败源）都有对应的 `runA` 结果。它们只依赖
`compileExpr_correct` / `compileExpr_runA_none`，不需要检查器。 -/

theorem runA_skip (a : AState) : runA AProg.nil a = .ok a := rfl

theorem runA_set_ok (x : Nat) (e : Expr) (a : AState) (s : State) (v : Nat) (s1 : State)
    (henv : a.env = s.env) (hheap : a.heap = s.heap) (hev : eval s e = some (v, s1)) :
    runA ((compileExpr e).append (.seq (.popVar x) .nil)) a =
      .ok { a with env := fun y => if y = x then v else s.env y, heap := s1.heap } := by
  rw [runA_append]
  rw [compileExpr_correct e s a v s1 henv hheap hev]
  simp only [runA, astep]
  rw [henv]

theorem runA_set_err (x : Nat) (e : Expr) (a : AState) (s : State)
    (henv : a.env = s.env) (hheap : a.heap = s.heap) (hev : eval s e = none) :
    runA ((compileExpr e).append (.seq (.popVar x) .nil)) a = .err := by
  rw [runA_append, compileExpr_runA_none e s a henv hheap hev]

theorem runA_free_err_none (e : Expr) (a : AState) (s : State)
    (henv : a.env = s.env) (hheap : a.heap = s.heap) (hev : eval s e = none) :
    runA ((compileExpr e).append (.seq .free .nil)) a = .err := by
  rw [runA_append, compileExpr_runA_none e s a henv hheap hev]

theorem runA_free_err_size (e : Expr) (a : AState) (s : State) (p : Nat) (s1 : State)
    (henv : a.env = s.env) (hheap : a.heap = s.heap) (hev : eval s e = some (p, s1))
    (hsz : s1.heap.size p = none) :
    runA ((compileExpr e).append (.seq .free .nil)) a = .err := by
  rw [runA_append, compileExpr_correct e s a p s1 henv hheap hev]
  simp only [runA, astep, hsz]

theorem runA_free_ok (e : Expr) (a : AState) (s : State) (p : Nat) (s1 : State) (n : Nat)
    (henv : a.env = s.env) (hheap : a.heap = s.heap) (hev : eval s e = some (p, s1))
    (hsz : s1.heap.size p = some n) :
    runA ((compileExpr e).append (.seq .free .nil)) a =
      .ok { a with heap := s1.heap.free p } := by
  rw [runA_append, compileExpr_correct e s a p s1 henv hheap hev]
  simp only [runA, astep, hsz]

theorem runA_store_err_p (p v : Expr) (a : AState) (s : State)
    (henv : a.env = s.env) (hheap : a.heap = s.heap) (hep : eval s p = none) :
    runA ((compileExpr p).append ((compileExpr v).append (.seq .store .nil))) a = .err := by
  rw [runA_append]
  simp only [compileExpr_runA_none p s a henv hheap hep]

theorem runA_store_err_v (p v : Expr) (a : AState) (s : State) (ap : Nat) (s1 : State)
    (henv : a.env = s.env) (hheap : a.heap = s.heap) (hep : eval s p = some (ap, s1))
    (hev : eval s1 v = none) :
    runA ((compileExpr p).append ((compileExpr v).append (.seq .store .nil))) a = .err := by
  rw [runA_append]
  simp only [compileExpr_correct p s a ap s1 henv hheap hep]
  rw [runA_append]
  have henv1 : s1.env = s.env := eval_env hep
  have ha1env : ({ a with heap := s1.heap, stack := ap :: a.stack } : AState).env = s1.env := by
    simp [henv, henv1]
  have ha1heap : ({ a with heap := s1.heap, stack := ap :: a.stack } : AState).heap = s1.heap := rfl
  simp only [compileExpr_runA_none v s1 _ ha1env ha1heap hev]

theorem runA_store_err_size (p v : Expr) (a : AState) (s : State) (ap : Nat) (s1 : State)
    (bv : Nat) (s2 : State)
    (henv : a.env = s.env) (hheap : a.heap = s.heap) (hep : eval s p = some (ap, s1))
    (hev : eval s1 v = some (bv, s2)) (hsz : s2.heap.size ap = none) :
    runA ((compileExpr p).append ((compileExpr v).append (.seq .store .nil))) a = .err := by
  rw [runA_append]
  simp only [compileExpr_correct p s a ap s1 henv hheap hep]
  rw [runA_append]
  have henv1 : s1.env = s.env := eval_env hep
  have ha1env : ({ a with heap := s1.heap, stack := ap :: a.stack } : AState).env = s1.env := by
    simp [henv, henv1]
  have ha1heap : ({ a with heap := s1.heap, stack := ap :: a.stack } : AState).heap = s1.heap := rfl
  rw [compileExpr_correct v s1 _ bv s2 ha1env ha1heap hev]
  simp only [runA, astep, hsz]

theorem runA_store_err_zero (p v : Expr) (a : AState) (s : State) (ap : Nat) (s1 : State)
    (bv : Nat) (s2 : State) (n : Nat)
    (henv : a.env = s.env) (hheap : a.heap = s.heap) (hep : eval s p = some (ap, s1))
    (hev : eval s1 v = some (bv, s2)) (hsz : s2.heap.size ap = some n) (hn0 : ¬ n > 0) :
    runA ((compileExpr p).append ((compileExpr v).append (.seq .store .nil))) a = .err := by
  rw [runA_append]
  simp only [compileExpr_correct p s a ap s1 henv hheap hep]
  rw [runA_append]
  have henv1 : s1.env = s.env := eval_env hep
  have ha1env : ({ a with heap := s1.heap, stack := ap :: a.stack } : AState).env = s1.env := by
    simp [henv, henv1]
  have ha1heap : ({ a with heap := s1.heap, stack := ap :: a.stack } : AState).heap = s1.heap := rfl
  rw [compileExpr_correct v s1 _ bv s2 ha1env ha1heap hev]
  simp only [runA, astep, hsz, if_neg hn0]

theorem runA_store_ok (p v : Expr) (a : AState) (s : State) (ap : Nat) (s1 : State)
    (bv : Nat) (s2 : State) (n : Nat)
    (henv : a.env = s.env) (hheap : a.heap = s.heap) (hep : eval s p = some (ap, s1))
    (hev : eval s1 v = some (bv, s2)) (hsz : s2.heap.size ap = some n) (hpos : n > 0) :
    runA ((compileExpr p).append ((compileExpr v).append (.seq .store .nil))) a =
      .ok { a with heap := s2.heap.store ap bv } := by
  rw [runA_append]
  simp only [compileExpr_correct p s a ap s1 henv hheap hep]
  rw [runA_append]
  have henv1 : s1.env = s.env := eval_env hep
  have ha1env : ({ a with heap := s1.heap, stack := ap :: a.stack } : AState).env = s1.env := by
    simp [henv, henv1]
  have ha1heap : ({ a with heap := s1.heap, stack := ap :: a.stack } : AState).heap = s1.heap := rfl
  rw [compileExpr_correct v s1 _ bv s2 ha1env ha1heap hev]
  simp only [runA, astep, hsz, if_pos hpos]

/-- `runA` 成功 ⇒ lowering 成功并保持堆/槽/栈。 -/
theorem xrun_of_runA_ok (q : AProg) (a : AState) (a' : AState) (s : State)
    (σ : List Nat) (stX : FXState)
    (haenv : a.env = s.env) (haheap : a.heap = s.heap) (hastack : a.stack = σ)
    (hheap : stX.heap = s.heap) (hslots : stX.slots = s.env) (hstack : stX.stack = σ)
    (hrun : runA q a = .ok a') :
    ∃ x', xrun (lowerProg q) stX.toXState = .ok x' ∧
      x'.heap = a'.heap ∧ x'.slots = a'.env ∧ x'.stack = a'.stack := by
  have hrel : ARel a stX.toXState :=
    ⟨by simp [FXState.toXState, hastack, hstack],
     by simp [FXState.toXState, haenv, hslots],
     by simp [FXState.toXState, haheap, hheap]⟩
  have hx := lowerProg_correct q a stX.toXState hrel
  rw [hrun] at hx
  obtain ⟨x', hxrun, hxrel⟩ := hx
  exact ⟨x', hxrun, hxrel.heap, hxrel.slots, hxrel.stack⟩

/-- `runA` 失败 ⇒ lowering 失败。 -/
theorem xrun_of_runA_err (q : AProg) (a : AState) (s : State) (σ : List Nat) (stX : FXState)
    (haenv : a.env = s.env) (haheap : a.heap = s.heap) (hastack : a.stack = σ)
    (hheap : stX.heap = s.heap) (hslots : stX.slots = s.env) (hstack : stX.stack = σ)
    (hrun : runA q a = .err) :
    xrun (lowerProg q) stX.toXState = .err := by
  have hrel : ARel a stX.toXState :=
    ⟨by simp [FXState.toXState, hastack, hstack],
     by simp [FXState.toXState, haenv, hslots],
     by simp [FXState.toXState, haheap, hheap]⟩
  have hx := lowerProg_correct q a stX.toXState hrel
  simpa only [hrun] using hx

set_option maxHeartbeats 4000000 in
/-- R（去检查器）：任意 Core 程序的编译结果在延续 `k` 处精确复现 Core `run`。
    原子指令用 `runA_*` 引理直接对应 `exec` 的每一条 ok/err 分支；`ite` 用
    `ifZero`（分支从 `eval` 后的状态 `s1` 起跑）；`while` 用 `wloopBody` 并
    调用同尺寸的 S。 -/
theorem r_simX (P : FXProg) (N : Nat) (ihR : ∀ M, M < N → RSchX P M)
    (hS : SSchX P N) : RSchX P N := by
  intro prog k gas s stX σ o hsize hheap hslots hstack hrun
  cases prog with
  | nil =>
      have ho : o = .ok s := by
        rw [← hrun]; rw [run]
      rw [ho]
      simp only [RMatch.eq_def]
      rw [compileBodyCode]
      exact ⟨stX, rfl, hheap, hslots, hstack, rfl⟩
  | cons i rest =>
      rw [run_cons_eq] at hrun
      have hrestLt : sizeOf rest < N := by
        have h : sizeOf rest < sizeOf (i :: rest) := by simp +arith
        omega
      cases i with
      | skip =>
          have hexec : exec gas s (.skip) = .ok s := by rw [exec]
          have hrunA : runA AProg.nil { stack := σ, env := s.env, heap := s.heap } =
              .ok { stack := σ, env := s.env, heap := s.heap } := rfl
          obtain ⟨x', hxrun, xheap, xslots, xstack⟩ :=
            xrun_of_runA_ok AProg.nil { stack := σ, env := s.env, heap := s.heap } _ s σ stX
              rfl rfl rfl hheap hslots hstack hrunA
          have hq : compileInstr (.skip) = some AProg.nil := by simp only [compileInstr]
          have hcbc : compileBodyCode (.skip :: rest) k =
              .block (lowerProg AProg.nil) (compileBodyCode rest k) := by
            simp [compileBodyCode, hq]
          simp only [hexec] at hrun
          simp only [RMatch.eq_def]
          rw [hcbc, runFX]
          simp only [hxrun]
          cases o with
          | ok s'' =>
              exact ihR (sizeOf rest) hrestLt rest k gas s (stX.withX x') σ (.ok s'')
                (Nat.le_refl _) (by simp [FXState.withX, xheap])
                (by simp [FXState.withX, xslots]) (by simp [FXState.withX, xstack]) hrun
          | err =>
              exact ihR (sizeOf rest) hrestLt rest k gas s (stX.withX x') σ .err
                (Nat.le_refl _) (by simp [FXState.withX, xheap])
                (by simp [FXState.withX, xslots]) (by simp [FXState.withX, xstack]) hrun
          | timeout =>
              exact ihR (sizeOf rest) hrestLt rest k gas s (stX.withX x') σ .timeout
                (Nat.le_refl _) (by simp [FXState.withX, xheap])
                (by simp [FXState.withX, xslots]) (by simp [FXState.withX, xstack]) hrun
      | set x e =>
          simp only [RMatch.eq_def]
          cases hev : eval s e with
          | none =>
              have hexec : exec gas s (.set x e) = .err := by rw [exec]; simp only [hev]
              have hrunA : runA ((compileExpr e).append (.seq (.popVar x) .nil))
                  { stack := σ, env := s.env, heap := s.heap } = .err :=
                runA_set_err x e _ s rfl rfl hev
              have hxerr := xrun_of_runA_err _ _ s σ stX rfl rfl rfl hheap hslots hstack hrunA
              have hq : compileInstr (.set x e) = some ((compileExpr e).append (.seq (.popVar x) .nil)) := by simp only [compileInstr]
              have hcbc : compileBodyCode (.set x e :: rest) k =
                  .block (lowerProg ((compileExpr e).append (.seq (.popVar x) .nil)))
                    (compileBodyCode rest k) := by simp [compileBodyCode, hq]
              rw [hcbc, runFX]
              simp only [hxerr]
              simp only [hexec] at hrun
              simp only [← hrun]
          | some pv =>
              obtain ⟨v, s1⟩ := pv
              have hexec : exec gas s (.set x e) = .ok (s1.setVar x v) := by
                rw [exec]; simp only [hev]
              have hrunA := runA_set_ok x e { stack := σ, env := s.env, heap := s.heap } s v s1 rfl rfl hev
              obtain ⟨x', hxrun, xheap, xslots, xstack⟩ :=
                xrun_of_runA_ok _ _ _ s σ stX rfl rfl rfl hheap hslots hstack hrunA
              have hq : compileInstr (.set x e) = some ((compileExpr e).append (.seq (.popVar x) .nil)) := by simp only [compileInstr]
              have hcbc : compileBodyCode (.set x e :: rest) k =
                  .block (lowerProg ((compileExpr e).append (.seq (.popVar x) .nil)))
                    (compileBodyCode rest k) := by simp [compileBodyCode, hq]
              rw [hcbc, runFX]
              simp only [hxrun]
              simp only [hexec] at hrun
              cases o with
              | ok s'' =>
                  exact ihR (sizeOf rest) hrestLt rest k gas (s1.setVar x v) (stX.withX x') σ (.ok s'')
                    (Nat.le_refl _)
                    (by simp [FXState.withX, xheap])
                    (by simp [FXState.withX, xslots, State.setVar, eval_env hev])
                    (by simp [FXState.withX, xstack]) hrun
              | err =>
                  exact ihR (sizeOf rest) hrestLt rest k gas (s1.setVar x v) (stX.withX x') σ .err
                    (Nat.le_refl _)
                    (by simp [FXState.withX, xheap])
                    (by simp [FXState.withX, xslots, State.setVar, eval_env hev])
                    (by simp [FXState.withX, xstack]) hrun
              | timeout =>
                  exact ihR (sizeOf rest) hrestLt rest k gas (s1.setVar x v) (stX.withX x') σ .timeout
                    (Nat.le_refl _)
                    (by simp [FXState.withX, xheap])
                    (by simp [FXState.withX, xslots, State.setVar, eval_env hev])
                    (by simp [FXState.withX, xstack]) hrun
      | free e =>
          simp only [RMatch.eq_def]
          cases hev : eval s e with
          | none =>
              have hexec : exec gas s (.free e) = .err := by rw [exec]; simp only [hev]
              have hrunA : runA ((compileExpr e).append (.seq .free .nil))
                  { stack := σ, env := s.env, heap := s.heap } = .err :=
                runA_free_err_none e _ s rfl rfl hev
              have hxerr := xrun_of_runA_err _ _ s σ stX rfl rfl rfl hheap hslots hstack hrunA
              have hq : compileInstr (.free e) = some ((compileExpr e).append (.seq .free .nil)) := by simp only [compileInstr]
              have hcbc : compileBodyCode (.free e :: rest) k =
                  .block (lowerProg ((compileExpr e).append (.seq .free .nil)))
                    (compileBodyCode rest k) := by simp [compileBodyCode, hq]
              rw [hcbc, runFX]
              simp only [hxerr]
              simp only [hexec] at hrun
              simp only [← hrun]
          | some pv =>
              obtain ⟨a, s1⟩ := pv
              cases hsz : s1.heap.size a with
              | none =>
                  have hexec : exec gas s (.free e) = .err := by rw [exec]; simp only [hev, hsz]
                  have hrunA : runA ((compileExpr e).append (.seq .free .nil))
                      { stack := σ, env := s.env, heap := s.heap } = .err :=
                    runA_free_err_size e _ s a s1 rfl rfl hev hsz
                  have hxerr := xrun_of_runA_err _ _ s σ stX rfl rfl rfl hheap hslots hstack hrunA
                  have hq : compileInstr (.free e) = some ((compileExpr e).append (.seq .free .nil)) := by simp only [compileInstr]
                  have hcbc : compileBodyCode (.free e :: rest) k =
                      .block (lowerProg ((compileExpr e).append (.seq .free .nil)))
                        (compileBodyCode rest k) := by simp [compileBodyCode, hq]
                  rw [hcbc, runFX]
                  simp only [hxerr]
                  simp only [hexec] at hrun
                  simp only [← hrun]
              | some n =>
                  have hexec : exec gas s (.free e) = .ok { s1 with heap := s1.heap.free a } := by
                    rw [exec]; simp only [hev, hsz]
                  have hrunA := runA_free_ok e { stack := σ, env := s.env, heap := s.heap } s a s1 n rfl rfl hev hsz
                  obtain ⟨x', hxrun, xheap, xslots, xstack⟩ :=
                    xrun_of_runA_ok _ _ _ s σ stX rfl rfl rfl hheap hslots hstack hrunA
                  have hq : compileInstr (.free e) = some ((compileExpr e).append (.seq .free .nil)) := by simp only [compileInstr]
                  have hcbc : compileBodyCode (.free e :: rest) k =
                      .block (lowerProg ((compileExpr e).append (.seq .free .nil)))
                        (compileBodyCode rest k) := by simp [compileBodyCode, hq]
                  rw [hcbc, runFX]
                  simp only [hxrun]
                  simp only [hexec] at hrun
                  cases o with
                  | ok s'' =>
                      exact ihR (sizeOf rest) hrestLt rest k gas
                        { s1 with heap := s1.heap.free a } (stX.withX x') σ (.ok s'')
                        (Nat.le_refl _) (by simp [FXState.withX, xheap])
                        (by simp [FXState.withX, xslots, eval_env hev])
                        (by simp [FXState.withX, xstack]) hrun
                  | err =>
                      exact ihR (sizeOf rest) hrestLt rest k gas
                        { s1 with heap := s1.heap.free a } (stX.withX x') σ .err
                        (Nat.le_refl _) (by simp [FXState.withX, xheap])
                        (by simp [FXState.withX, xslots, eval_env hev])
                        (by simp [FXState.withX, xstack]) hrun
                  | timeout =>
                      exact ihR (sizeOf rest) hrestLt rest k gas
                        { s1 with heap := s1.heap.free a } (stX.withX x') σ .timeout
                        (Nat.le_refl _) (by simp [FXState.withX, xheap])
                        (by simp [FXState.withX, xslots, eval_env hev])
                        (by simp [FXState.withX, xstack]) hrun
      | store p v =>
          simp only [RMatch.eq_def]
          cases hep : eval s p with
          | none =>
              have hexec : exec gas s (.store p v) = .err := by rw [exec]; simp only [hep]
              have hrunA : runA ((compileExpr p).append ((compileExpr v).append (.seq .store .nil)))
                  { stack := σ, env := s.env, heap := s.heap } = .err :=
                runA_store_err_p p v _ s rfl rfl hep
              have hxerr := xrun_of_runA_err _ _ s σ stX rfl rfl rfl hheap hslots hstack hrunA
              have hq : compileInstr (.store p v) =
                  some ((compileExpr p).append ((compileExpr v).append (.seq .store .nil))) := by simp only [compileInstr]
              have hcbc : compileBodyCode (.store p v :: rest) k =
                  .block (lowerProg ((compileExpr p).append ((compileExpr v).append (.seq .store .nil))))
                    (compileBodyCode rest k) := by simp [compileBodyCode, hq]
              rw [hcbc, runFX]
              simp only [hxerr]
              simp only [hexec] at hrun
              simp only [← hrun]
          | some pp =>
              obtain ⟨ap, s1⟩ := pp
              cases hev : eval s1 v with
              | none =>
                  have hexec : exec gas s (.store p v) = .err := by rw [exec]; simp only [hep, hev]
                  have hrunA : runA ((compileExpr p).append ((compileExpr v).append (.seq .store .nil)))
                      { stack := σ, env := s.env, heap := s.heap } = .err :=
                    runA_store_err_v p v _ s ap s1 rfl rfl hep hev
                  have hxerr := xrun_of_runA_err _ _ s σ stX rfl rfl rfl hheap hslots hstack hrunA
                  have hq : compileInstr (.store p v) =
                      some ((compileExpr p).append ((compileExpr v).append (.seq .store .nil))) := by simp only [compileInstr]
                  have hcbc : compileBodyCode (.store p v :: rest) k =
                      .block (lowerProg ((compileExpr p).append ((compileExpr v).append (.seq .store .nil))))
                        (compileBodyCode rest k) := by simp [compileBodyCode, hq]
                  rw [hcbc, runFX]
                  simp only [hxerr]
                  simp only [hexec] at hrun
                  simp only [← hrun]
              | some pv =>
                  obtain ⟨bv, s2⟩ := pv
                  cases hsz : s2.heap.size ap with
                  | none =>
                      have hexec : exec gas s (.store p v) = .err := by
                        rw [exec]; simp only [hep, hev, hsz]
                      have hrunA : runA ((compileExpr p).append ((compileExpr v).append (.seq .store .nil)))
                          { stack := σ, env := s.env, heap := s.heap } = .err :=
                        runA_store_err_size p v _ s ap s1 bv s2 rfl rfl hep hev hsz
                      have hxerr := xrun_of_runA_err _ _ s σ stX rfl rfl rfl hheap hslots hstack hrunA
                      have hq : compileInstr (.store p v) =
                          some ((compileExpr p).append ((compileExpr v).append (.seq .store .nil))) := by simp only [compileInstr]
                      have hcbc : compileBodyCode (.store p v :: rest) k =
                          .block (lowerProg ((compileExpr p).append ((compileExpr v).append (.seq .store .nil))))
                            (compileBodyCode rest k) := by simp [compileBodyCode, hq]
                      rw [hcbc, runFX]
                      simp only [hxerr]
                      simp only [hexec] at hrun
                      simp only [← hrun]
                  | some n =>
                      by_cases hpos : n > 0
                      · have hexec : exec gas s (.store p v) =
                            .ok { s2 with heap := s2.heap.store ap bv } := by
                          rw [exec]; simp only [hep, hev, hsz, if_pos hpos]
                        have hrunA := runA_store_ok p v { stack := σ, env := s.env, heap := s.heap }
                          s ap s1 bv s2 n rfl rfl hep hev hsz hpos
                        obtain ⟨x', hxrun, xheap, xslots, xstack⟩ :=
                          xrun_of_runA_ok _ _ _ s σ stX rfl rfl rfl hheap hslots hstack hrunA
                        have hq : compileInstr (.store p v) =
                            some ((compileExpr p).append ((compileExpr v).append (.seq .store .nil))) := by simp only [compileInstr]
                        have hcbc : compileBodyCode (.store p v :: rest) k =
                            .block (lowerProg ((compileExpr p).append ((compileExpr v).append (.seq .store .nil))))
                              (compileBodyCode rest k) := by simp [compileBodyCode, hq]
                        rw [hcbc, runFX]
                        simp only [hxrun]
                        simp only [hexec] at hrun
                        cases o with
                        | ok s'' =>
                            exact ihR (sizeOf rest) hrestLt rest k gas
                              { s2 with heap := s2.heap.store ap bv } (stX.withX x') σ (.ok s'')
                              (Nat.le_refl _) (by simp [FXState.withX, xheap])
                              (by simp [FXState.withX, xslots, eval_env hep, eval_env hev])
                              (by simp [FXState.withX, xstack]) hrun
                        | err =>
                            exact ihR (sizeOf rest) hrestLt rest k gas
                              { s2 with heap := s2.heap.store ap bv } (stX.withX x') σ .err
                              (Nat.le_refl _) (by simp [FXState.withX, xheap])
                              (by simp [FXState.withX, xslots, eval_env hep, eval_env hev])
                              (by simp [FXState.withX, xstack]) hrun
                        | timeout =>
                            exact ihR (sizeOf rest) hrestLt rest k gas
                              { s2 with heap := s2.heap.store ap bv } (stX.withX x') σ .timeout
                              (Nat.le_refl _) (by simp [FXState.withX, xheap])
                              (by simp [FXState.withX, xslots, eval_env hep, eval_env hev])
                              (by simp [FXState.withX, xstack]) hrun
                      · have hexec : exec gas s (.store p v) = .err := by
                          rw [exec]; simp only [hep, hev, hsz, if_neg hpos]
                        have hrunA : runA ((compileExpr p).append ((compileExpr v).append (.seq .store .nil)))
                            { stack := σ, env := s.env, heap := s.heap } = .err :=
                          runA_store_err_zero p v _ s ap s1 bv s2 n rfl rfl hep hev hsz hpos
                        have hxerr := xrun_of_runA_err _ _ s σ stX rfl rfl rfl hheap hslots hstack hrunA
                        have hq : compileInstr (.store p v) =
                            some ((compileExpr p).append ((compileExpr v).append (.seq .store .nil))) := by simp only [compileInstr]
                        have hcbc : compileBodyCode (.store p v :: rest) k =
                            .block (lowerProg ((compileExpr p).append ((compileExpr v).append (.seq .store .nil))))
                              (compileBodyCode rest k) := by simp [compileBodyCode, hq]
                        rw [hcbc, runFX]
                        simp only [hxerr]
                        simp only [hexec] at hrun
                        simp only [← hrun]
      | ite cond t e =>
          have htLt : sizeOf t < N := by
            have h : sizeOf t < sizeOf (Instr.ite cond t e :: rest) := by simp +arith
            omega
          have heLt : sizeOf e < N := by
            have h : sizeOf e < sizeOf (Instr.ite cond t e :: rest) := by simp +arith
            omega
          simp only [RMatch.eq_def]
          rw [compileBodyCode_ite]
          rw [runFX]
          cases hec : eval s cond with
          | none =>
              have hexec : exec gas s (.ite cond t e) = .err := by rw [exec]; simp only [hec]
              have hxerr := xrun_compileExpr_err cond s σ stX hheap hslots hstack hec
              simp only [hxerr]
              simp only [hexec] at hrun
              simp only [← hrun]
          | some pv =>
              obtain ⟨v, s1⟩ := pv
              obtain ⟨xc, hxcrun, xcheap, xcslots, xcstack⟩ :=
                xrun_compileExpr_prefix cond s s1 v σ stX hec hheap hslots hstack
              simp only [hxcrun]
              rw [runFX]
              rw [show (stX.withX xc).stack = v :: σ from by simpa [FXState.withX] using xcstack]
              cases v with
              | zero =>
                  simp only [↓reduceIte]
                  have hexecIte : exec gas s (.ite cond t e) = run gas s1 e := by
                    rw [exec]; simp only [hec]
                  simp only [hexecIte] at hrun
                  cases hre : run gas s1 e with
                  | ok se =>
                      obtain ⟨stXe, hE, eheap, eslots, estack, eframes⟩ := by
                        simpa only [RMatch] using
                          ihR (sizeOf e) heLt e (compileBodyCode rest k) gas s1
                            { stX.withX xc with stack := σ } σ (.ok se)
                            (Nat.le_refl _) (by simpa [FXState.withX] using xcheap)
                            (by simpa [FXState.withX] using xcslots) (by rfl) hre
                      simp only [hre] at hrun
                      rw [hE]
                      simp only [FXState.withX] at eframes
                      rw [← eframes]
                      exact ihR (sizeOf rest) hrestLt rest k gas se stXe σ o (Nat.le_refl _)
                        eheap eslots estack hrun
                  | err =>
                      have hE : runFX gas P { stX.withX xc with stack := σ }
                          (compileBodyCode e (compileBodyCode rest k)) = .err := by
                        have := ihR (sizeOf e) heLt e (compileBodyCode rest k) gas s1
                          { stX.withX xc with stack := σ } σ .err (Nat.le_refl _)
                          (by simpa [FXState.withX] using xcheap) (by simpa [FXState.withX] using xcslots)
                          (by rfl) hre
                        simpa only [RMatch] using this
                      simp only [hE]
                      simp only [hre] at hrun
                      simp only [← hrun]
                  | timeout =>
                      have hE : runFX gas P { stX.withX xc with stack := σ }
                          (compileBodyCode e (compileBodyCode rest k)) = .timeout := by
                        have := ihR (sizeOf e) heLt e (compileBodyCode rest k) gas s1
                          { stX.withX xc with stack := σ } σ .timeout (Nat.le_refl _)
                          (by simpa [FXState.withX] using xcheap) (by simpa [FXState.withX] using xcslots)
                          (by rfl) hre
                        simpa only [RMatch] using this
                      simp only [hE]
                      simp only [hre] at hrun
                      simp only [← hrun]
              | succ v' =>
                  simp only [Nat.succ_ne_zero, ↓reduceIte]
                  have hexecIte : exec gas s (.ite cond t e) = run gas s1 t := by
                    rw [exec]; simp only [hec, Nat.succ_ne_zero]
                  simp only [hexecIte] at hrun
                  cases hrt : run gas s1 t with
                  | ok st' =>
                      obtain ⟨stXt, hT, theap, tslots, tstack, tframes⟩ := by
                        simpa only [RMatch] using
                          ihR (sizeOf t) htLt t (compileBodyCode rest k) gas s1
                            { stX.withX xc with stack := σ } σ (.ok st')
                            (Nat.le_refl _) (by simpa [FXState.withX] using xcheap)
                            (by simpa [FXState.withX] using xcslots) (by rfl) hrt
                      simp only [hrt] at hrun
                      rw [hT]
                      simp only [FXState.withX] at tframes
                      rw [← tframes]
                      exact ihR (sizeOf rest) hrestLt rest k gas st' stXt σ o (Nat.le_refl _)
                        theap tslots tstack hrun
                  | err =>
                      have hT : runFX gas P { stX.withX xc with stack := σ }
                          (compileBodyCode t (compileBodyCode rest k)) = .err := by
                        have := ihR (sizeOf t) htLt t (compileBodyCode rest k) gas s1
                          { stX.withX xc with stack := σ } σ .err (Nat.le_refl _)
                          (by simpa [FXState.withX] using xcheap) (by simpa [FXState.withX] using xcslots)
                          (by rfl) hrt
                        simpa only [RMatch] using this
                      simp only [hT]
                      simp only [hrt] at hrun
                      simp only [← hrun]
                  | timeout =>
                      have hT : runFX gas P { stX.withX xc with stack := σ }
                          (compileBodyCode t (compileBodyCode rest k)) = .timeout := by
                        have := ihR (sizeOf t) htLt t (compileBodyCode rest k) gas s1
                          { stX.withX xc with stack := σ } σ .timeout (Nat.le_refl _)
                          (by simpa [FXState.withX] using xcheap) (by simpa [FXState.withX] using xcslots)
                          (by rfl) hrt
                        simpa only [RMatch] using this
                      simp only [hT]
                      simp only [hrt] at hrun
                      simp only [← hrun]
      | «while» cond body =>
          have hbodyLt : sizeOf body < N := by
            have h : sizeOf body < sizeOf (Instr.while cond body :: rest) := by simp +arith
            omega
          simp only [RMatch.eq_def]
          rw [compileBodyCode_while]
          rw [runFX]
          cases hexecW : exec gas s (.while cond body) with
          | ok s1 =>
              obtain ⟨st1, hWB, h1heap, h1slots, h1stack, h1frames⟩ := by
                simpa only [SMatch] using
                  hS cond body gas s stX σ (.ok s1) hbodyLt hheap hslots hstack hexecW
              simp only [hexecW] at hrun
              simp only [hWB]
              rw [show stX.frames = st1.frames from by rw [← h1frames]]
              exact ihR (sizeOf rest) hrestLt rest k gas s1 st1 σ o (Nat.le_refl _)
                h1heap h1slots h1stack hrun
          | err =>
              have hE : runFX gas P stX (.wloopBody cond (compileBodyCode body fallThroughCode)) = .err := by
                have hsm := hS cond body gas s stX σ .err hbodyLt hheap hslots hstack hexecW
                simpa only [SMatch] using hsm
              simp only [hE]
              simp only [hexecW] at hrun
              simp only [← hrun]
          | timeout =>
              have hE : runFX gas P stX (.wloopBody cond (compileBodyCode body fallThroughCode)) = .timeout := by
                have hsm := hS cond body gas s stX σ .timeout hbodyLt hheap hslots hstack hexecW
                simpa only [SMatch] using hsm
              simp only [hE]
              simp only [hexecW] at hrun
              simp only [← hrun]

/-- 由 `s_simX`/`r_simX` 的相互依赖，用对边界的强归纳得出两者对所有 `N` 成立
    （检查器无关版本）。 -/
theorem bodyX_all (P : FXProg) : ∀ N, RSchX P N ∧ SSchX P N := by
  intro N
  induction N using Nat.strongRecOn with
  | _ N ih =>
    have ihR : ∀ M, M < N → RSchX P M := fun M h => (ih M h).1
    exact ⟨r_simX P N ihR (s_simX P N ihR), s_simX P N ihR⟩

/-! ## 5. CoreOwn → FnX64 的检查器无关驱动

`r_simX`/`bodyX_all` 已把任意 Core 程序被 `compileBodyCode` 精确复现。本节把它
抬到 **CoreOwn** 层：对 `runBodyO` 的每条指令（`base`/`call`/`ret`）在
`compileFLModule (compileOModule m)` 上给出 `OFXMatch`。

为什么在 CoreOwn 层而不是 FnLIR 层驱动？因为 `compileFLBody` 把 `call` 编译成
`block (argsProg args) (call ...)`：x86 侧**先求值实参**再进入 `call` 节点的
`gas = 0` 超时分支，而 `runFL`/`runBody` 的 `call` 是**先判 `gas = 0`** 再求值
实参。若实参求值可能失败，就会在 `gas = 0` 时出现 `timeout`（FL）与 `err`
（FX）的次序差异——B3 靠检查器保证实参必成功才规避。CoreOwn 的实参是 `CArg`
（仅 `var`/`alloc`），`evalCArgs` **总是求值成功**，两侧次序一致；因此在本层
做驱动既正确又无需检查器。 -/

/-- `evalArgs` 结果的长度等于实参表长度。 -/
theorem evalArgs_length (args : List Expr) :
    ∀ (s : State) (vals : List Nat) (s' : State),
      evalArgs args s = some (vals, s') → vals.length = args.length := by
  induction args with
  | nil =>
      intro s vals s' h
      simp only [evalArgs, Option.some.injEq] at h
      obtain ⟨rfl, rfl⟩ := h
      rfl
  | cons e es ih =>
      intro s vals s' h
      simp only [evalArgs] at h
      cases he : eval s e with
      | none => simp [he] at h
      | some p =>
          obtain ⟨v, s1⟩ := p
          simp only [he] at h
          cases hes : evalArgs es s1 with
          | none => simp [hes] at h
          | some q =>
              obtain ⟨vs, s2⟩ := q
              have hlen : vs.length = es.length := ih s1 vs s2 hes
              simp only [hes, Option.some.injEq] at h
              obtain ⟨rfl, rfl⟩ := h
              simp only [List.length_cons]
              omega

/-- `evalCArgs` 对任意实参表都求值成功（`CArg` 只有 `var`/`alloc`）。 -/
theorem evalCArgs_some (args : List CArg) (s : State) :
    ∃ vals s', evalCArgs args s = some (vals, s') := by
  induction args generalizing s with
  | nil => exact ⟨[], s, rfl⟩
  | cons a as ih =>
      cases a with
      | var x =>
          obtain ⟨vals, s', h⟩ := ih s
          exact ⟨s.env x :: vals, s', by simp [evalCArgs, evalCArg, h]⟩
      | alloc k =>
          obtain ⟨vals, s', h⟩ := ih { s with heap := (s.heap.alloc k).2 }
          exact ⟨(s.heap.alloc k).1 :: vals, s', by simp [evalCArgs, evalCArg, h]⟩

/-! ### 编译函数的函数表 / 形参 / 函数体对应 -/

/-- `compileOModule` 编译后的函数表恰是把每个 `OFun` 经 `eraseOFun` 再
    `compileFun`、`compileFXFun` 得到。 -/
theorem compileO_funs (m : OModule) :
    (compileFLModule (compileOModule m)).funs =
      m.funs.map (fun fn => compileFXFun (compileFun (eraseOFun fn))) := by
  simp only [compileFLModule, compileOModule, compileModule, eraseOModule,
    List.map_map, Function.comp_def]

/-- 对上述函数表的查找与 `lookupFunO` 的对应。 -/
theorem lookupFXFun_map_of (fs : List OFun) (f : Nat) :
    lookupFXFun (fs.map (fun fn => compileFXFun (compileFun (eraseOFun fn)))) f =
      (lookupFunO fs f).map (fun fn => compileFXFun (compileFun (eraseOFun fn))) := by
  induction fs with
  | nil => rfl
  | cons g gs ih =>
      simp only [List.map, lookupFXFun, lookupFunO, compileFXFun_name, compileFun_name,
        eraseOFun_name]
      by_cases hg : g.name = f
      · rw [if_pos hg, if_pos hg]; rfl
      · rw [if_neg hg, if_neg hg]; exact ih

/-- 编译后函数表的查找：`lookupFunO` 的镜像。 -/
theorem lookupFXFun_compileO (m : OModule) (f : Nat) :
    lookupFXFun (compileFLModule (compileOModule m)).funs f =
      (lookupFunO m.funs f).map (fun fn => compileFXFun (compileFun (eraseOFun fn))) := by
  rw [compileO_funs]
  exact lookupFXFun_map_of m.funs f

/-- 编译后函数的形参表 = 原 `OFun` 的形参名字表。 -/
theorem compileFXFun_compileO_params (fn : OFun) :
    (compileFXFun (compileFun (eraseOFun fn))).params = paramNames fn.params := by
  simp [compileFXFun, compileFun, eraseOFun]

/-- 编译后函数的函数体 = 原 `OFun` 函数体逐个 `compileOInstr` 后交给
    `compileFLBody`。 -/
theorem compileFXFun_compileO_body (fn : OFun) :
    (compileFXFun (compileFun (eraseOFun fn))).body =
      compileFLBody (fn.body.map compileOInstr) := by
  show compileFLBody ((fn.body.map eraseOInstr).map compileFInstr) =
      compileFLBody (fn.body.map compileOInstr)
  have hAB : (fn.body.map eraseOInstr).map compileFInstr =
      fn.body.map compileOInstr := by
    simp only [List.map_map]
    rfl
  rw [hAB]

/-- 模块主函数体编译后的代码。 -/
theorem compileO_main_body (m : OModule) :
    (compileFLModule (compileOModule m)).main =
      compileFLBody (m.main.map compileOInstr) := by
  show compileFLBody ((m.main.map eraseOInstr).map compileFInstr) =
      compileFLBody (m.main.map compileOInstr)
  have hAB : (m.main.map eraseOInstr).map compileFInstr =
      m.main.map compileOInstr := by
    simp only [List.map_map]
    rfl
  rw [hAB]

/-! ### 结果匹配关系 -/

/-- CoreOwn 大步结果（`FOutcome`）与 x86 子集结果的对应：返回值、堆、槽文件、
    操作数栈与帧链一致。 -/
def OFXMatch (initFrames : List FXFrame) (σ : List Nat) : FOutcome → FXOutcome → Prop
  | .ret v s, .ret v' stX =>
      v = v' ∧ stX.heap = s.heap ∧ stX.slots = s.env ∧ stX.stack = σ ∧
        stX.frames = initFrames
  | .err, .err => True
  | .timeout, .timeout => True
  | _, _ => False

theorem OFXMatch.err {fs : List FXFrame} {σ : List Nat} {b : FXOutcome}
    (h : OFXMatch fs σ .err b) : b = .err := by
  cases b <;> simp [OFXMatch] at h ⊢

theorem OFXMatch.timeout {fs : List FXFrame} {σ : List Nat} {b : FXOutcome}
    (h : OFXMatch fs σ .timeout b) : b = .timeout := by
  cases b <;> simp [OFXMatch] at h ⊢

theorem OFXMatch.ret {fs : List FXFrame} {σ : List Nat} {v : Nat} {s : State}
    {b : FXOutcome} (h : OFXMatch fs σ (.ret v s) b) :
    ∃ stX, b = .ret v stX ∧ stX.heap = s.heap ∧ stX.slots = s.env ∧
      stX.stack = σ ∧ stX.frames = fs := by
  cases b with
  | ret v' stX =>
      simp only [OFXMatch] at h
      obtain ⟨hv, hh, hs, hst, hf⟩ := h
      subst hv
      exact ⟨stX, rfl, hh, hs, hst, hf⟩
  | err => simp [OFXMatch] at h
  | timeout => simp [OFXMatch] at h
  | done => simp [OFXMatch] at h

/-! ### `compileFLBody` 对 `compileOInstr` 的归约引理 -/

@[simp] theorem compileOInstr_ret (e : Expr) : compileOInstr (.ret e) = .ret e := rfl
@[simp] theorem compileOInstr_base (i : Instr) : compileOInstr (.base i) = .base i := rfl
@[simp] theorem compileOInstr_call (f : Nat) (args : List CArg) (x : Nat) :
    compileOInstr (.call f args x) = .call f (args.map cArgToExpr) x := rfl

theorem compileFLBody_map_ret (e : Expr) (rest : List OInstr) :
    compileFLBody ((OInstr.ret e :: rest).map compileOInstr) =
      .block (lowerProg (compileExpr e)) .ret := by
  simp [List.map, compileFLBody]

theorem compileFLBody_map_base (i : Instr) (rest : List OInstr) :
    compileFLBody ((OInstr.base i :: rest).map compileOInstr) =
      compileBodyCode [i] (compileFLBody (rest.map compileOInstr)) := by
  simp [List.map, compileFLBody]

theorem compileFLBody_map_call (f : Nat) (args : List CArg) (x : Nat) (rest : List OInstr) :
    compileFLBody ((OInstr.call f args x :: rest).map compileOInstr) =
      .block (lowerProg (argsProg (args.map cArgToExpr)))
        (.call f (args.map cArgToExpr).length x (compileFLBody (rest.map compileOInstr))) := by
  simp [List.map, compileFLBody]

/-! ### 驱动：`runBodyO` 被 `runFX` 的编译代码精确复现 -/

set_option maxHeartbeats 4000000 in
/-- 内层：以函数体语法尺寸为秩的强归纳；跨调用用 `ihGas`（燃料递减）。 -/
theorem runBodyO_FX_aux (m : OModule) (gas : Nat)
    (ihGas : ∀ gas' : Nat, gas' < gas →
      ∀ (body : List OInstr) (s : State) (stX : FXState) (σ : List Nat),
        stX.heap = s.heap → stX.slots = s.env → stX.stack = σ →
        OFXMatch stX.frames σ
          (runBodyO gas' m s body)
          (runFX gas' (compileFLModule (compileOModule m)) stX
            (compileFLBody (body.map compileOInstr)))) :
    ∀ (n : Nat) (body : List OInstr) (s : State) (stX : FXState) (σ : List Nat),
      sizeOf body ≤ n → stX.heap = s.heap → stX.slots = s.env → stX.stack = σ →
      OFXMatch stX.frames σ
        (runBodyO gas m s body)
        (runFX gas (compileFLModule (compileOModule m)) stX
          (compileFLBody (body.map compileOInstr))) := by
  intro n
  induction n using Nat.strongRecOn with
  | _ n ih =>
    intro body s stX σ hsize hheap hslots hstack
    cases body with
    | nil => simp [runBodyO, compileFLBody, runFX, OFXMatch]
    | cons i rest =>
      cases i with
      | ret e =>
        rw [compileFLBody_map_ret]
        cases hev : eval s e with
        | none =>
            have hxerr := xrun_compileExpr_err e s σ stX hheap hslots hstack hev
            have hrunFL : runBodyO gas m s (OInstr.ret e :: rest) = .err := by
              simp [runBodyO, hev]
            have hrunFX : runFX gas (compileFLModule (compileOModule m)) stX
                (.block (lowerProg (compileExpr e)) .ret) = .err := by
              simp [runFX, hxerr]
            rw [hrunFL, hrunFX]; simp [OFXMatch]
        | some pv =>
            obtain ⟨v, s1⟩ := pv
            obtain ⟨x1, hx1, x1heap, x1slots, x1stack⟩ :=
              xrun_compileExpr_prefix e s s1 v σ stX hev hheap hslots hstack
            have hrunFL : runBodyO gas m s (OInstr.ret e :: rest) = .ret v s1 := by
              simp [runBodyO, hev]
            have hrunFX : runFX gas (compileFLModule (compileOModule m)) stX
                (.block (lowerProg (compileExpr e)) .ret) =
                .ret v { stX.withX x1 with stack := σ } := by
              simp [runFX, hx1, FXState.withX, x1stack]
            rw [hrunFL, hrunFX]
            refine ⟨rfl, ?_, ?_, ?_, ?_⟩
            · simp [FXState.withX, x1heap]
            · simp [FXState.withX, x1slots]
            · simp [FXState.withX]
            · simp [FXState.withX]
      | base i =>
        rw [compileFLBody_map_base]
        have hrestSize : sizeOf rest < n := by
          have hlt : sizeOf rest < sizeOf (OInstr.base i :: rest) := by simp +arith
          omega
        have hrunEq : run gas s [i] = exec gas s i := by
          cases hex : exec gas s i <;> simp [run, hex]
        cases hexec : exec gas s i with
        | ok s1 =>
            obtain ⟨stX1, hFX, hh1, hsl1, hst1, hfr1⟩ := by
              simpa only [RMatch] using
                (bodyX_all (compileFLModule (compileOModule m)) (sizeOf [i])).1
                  [i] (compileFLBody (rest.map compileOInstr)) gas s stX σ (.ok s1)
                  (Nat.le_refl _) hheap hslots hstack (by rw [hrunEq, hexec])
            have hrunFL : runBodyO gas m s (OInstr.base i :: rest) =
                runBodyO gas m s1 rest := by simp [runBodyO, hexec]
            have hrunFX : runFX gas (compileFLModule (compileOModule m)) stX
                (compileBodyCode [i] (compileFLBody (rest.map compileOInstr))) =
                runFX gas (compileFLModule (compileOModule m)) stX1
                  (compileFLBody (rest.map compileOInstr)) := hFX
            rw [hrunFL, hrunFX, ← hfr1]
            exact ih (sizeOf rest) hrestSize rest s1 stX1 σ (Nat.le_refl _)
              hh1 hsl1 hst1
        | err =>
            have hFX : runFX gas (compileFLModule (compileOModule m)) stX
                (compileBodyCode [i] (compileFLBody (rest.map compileOInstr))) = .err := by
              have h := (bodyX_all (compileFLModule (compileOModule m)) (sizeOf [i])).1
                [i] (compileFLBody (rest.map compileOInstr)) gas s stX σ .err
                (Nat.le_refl _) hheap hslots hstack (by rw [hrunEq, hexec])
              simpa only [RMatch] using h
            have hrunFL : runBodyO gas m s (OInstr.base i :: rest) = .err := by
              simp [runBodyO, hexec]
            rw [hrunFL, hFX]; simp [OFXMatch]
        | timeout =>
            have hFX : runFX gas (compileFLModule (compileOModule m)) stX
                (compileBodyCode [i] (compileFLBody (rest.map compileOInstr))) = .timeout := by
              have h := (bodyX_all (compileFLModule (compileOModule m)) (sizeOf [i])).1
                [i] (compileFLBody (rest.map compileOInstr)) gas s stX σ .timeout
                (Nat.le_refl _) hheap hslots hstack (by rw [hrunEq, hexec])
              simpa only [RMatch] using h
            have hrunFL : runBodyO gas m s (OInstr.base i :: rest) = .timeout := by
              simp [runBodyO, hexec]
            rw [hrunFL, hFX]; simp [OFXMatch]
      | call f args x =>
        rw [compileFLBody_map_call]
        obtain ⟨vals, s1, hcargs⟩ := evalCArgs_some args s
        have hargs : evalArgs (args.map cArgToExpr) s = some (vals, s1) := by
          rw [← evalCArgs_map_cArgToExpr]; exact hcargs
        have hvalslen : vals.length = (args.map cArgToExpr).length :=
          evalArgs_length _ _ _ _ hargs
        by_cases hg0 : gas = 0
        · obtain ⟨x1, hx1, x1heap, x1slots, x1stack⟩ :=
            xrun_argsProg_prefix (args.map cArgToExpr) s vals s1 σ stX hargs hheap hslots hstack
          have hrunFL : runBodyO gas m s (OInstr.call f args x :: rest) = .timeout := by
            simp [runBodyO, hg0]
          have hrunFX : runFX gas (compileFLModule (compileOModule m)) stX
              (.block (lowerProg (argsProg (args.map cArgToExpr)))
                (.call f (args.map cArgToExpr).length x (compileFLBody (rest.map compileOInstr)))) = .timeout := by
            simp [runFX, hx1, hg0]
          rw [hrunFL, hrunFX]; simp [OFXMatch]
        · have hpos : 0 < gas := Nat.pos_of_ne_zero hg0
          obtain ⟨x1, hx1, x1heap, x1slots, x1stack⟩ :=
            xrun_argsProg_prefix (args.map cArgToExpr) s vals s1 σ stX hargs hheap hslots hstack
          have hpop : popN (args.map cArgToExpr).length (stX.withX x1).stack =
              some (vals.reverse, σ) := by
            rw [show (stX.withX x1).stack = x1.stack from rfl, x1stack]
            have hlenrev : vals.reverse.length = (args.map cArgToExpr).length := by
              simp [hvalslen]
            rw [← hlenrev]
            exact popN_length_append vals.reverse σ
          have hblock : runFX gas (compileFLModule (compileOModule m)) stX
              (.block (lowerProg (argsProg (args.map cArgToExpr)))
                (.call f (args.map cArgToExpr).length x (compileFLBody (rest.map compileOInstr)))) =
              runFX gas (compileFLModule (compileOModule m)) (stX.withX x1)
                (.call f (args.map cArgToExpr).length x (compileFLBody (rest.map compileOInstr))) := by
            simp [runFX, hx1]
          rw [hblock]
          cases hlook : lookupFunO m.funs f with
          | none =>
              have hlookFX : lookupFXFun (compileFLModule (compileOModule m)).funs f = none := by
                rw [lookupFXFun_compileO, hlook]; rfl
              have hrunFL : runBodyO gas m s (OInstr.call f args x :: rest) = .err := by
                simp [runBodyO, hg0, hcargs, hlook]
              have hrunFX : runFX gas (compileFLModule (compileOModule m)) (stX.withX x1)
                  (.call f (args.map cArgToExpr).length x (compileFLBody (rest.map compileOInstr))) = .err := by
                simp only [runFX]
                rw [if_neg hg0, hpop]
                simp [hlookFX]
              rw [hrunFL, hrunFX]; simp [OFXMatch]
          | some fn =>
              have hlookFX : lookupFXFun (compileFLModule (compileOModule m)).funs f =
                  some (compileFXFun (compileFun (eraseOFun fn))) := by
                rw [lookupFXFun_compileO, hlook]; rfl
              have hparamsFX : (compileFXFun (compileFun (eraseOFun fn))).params =
                  paramNames fn.params := compileFXFun_compileO_params fn
              have hbodyFX : (compileFXFun (compileFun (eraseOFun fn))).body =
                  compileFLBody (fn.body.map compileOInstr) := compileFXFun_compileO_body fn
              by_cases hne : vals.length ≠ fn.params.length
              · have hneN : args.length ≠ (paramNames fn.params).length := by
                  intro h
                  apply hne
                  have h' : args.length = fn.params.length := by
                    rw [h, paramNames, List.length_map]
                  rw [hvalslen, List.length_map]
                  exact h'
                have hbeqN : (args.length == (paramNames fn.params).length) = false := by
                  cases hb : (args.length == (paramNames fn.params).length) with
                  | false => rfl
                  | true => rw [beq_iff_eq] at hb; exact absurd hb hneN
                have hrunFL : runBodyO gas m s (OInstr.call f args x :: rest) = .err := by
                  simp [runBodyO, hg0, hcargs, hlook, hne]
                have hrunFX : runFX gas (compileFLModule (compileOModule m)) (stX.withX x1)
                    (.call f (args.map cArgToExpr).length x (compileFLBody (rest.map compileOInstr))) = .err := by
                  simp only [runFX]
                  rw [if_neg hg0, hpop]
                  simp [hlookFX, hparamsFX, hbeqN]
                rw [hrunFL, hrunFX]; simp [OFXMatch]
              · have hlenEq : vals.length = fn.params.length := by simpa using hne
                have hlenArgsN : args.length = (paramNames fn.params).length := by
                  rw [show args.length = vals.length from by rw [hvalslen, List.length_map]]
                  rw [hlenEq, paramNames, List.length_map]
                have hbeqTrueN : (args.length == (paramNames fn.params).length) = true :=
                  beq_iff_eq.mpr hlenArgsN
                let calleeState : State :=
                  { s1 with env := NsoarVer.CoreFn.bindParams (paramNames fn.params) vals }
                let callerFX : FXFrame := { slots := x1.slots, stack := σ, dst := x }
                let calleeFX : FXState :=
                  { regs := x1.regs, stack := [],
                    slots := NsoarVer.CoreFn.bindParams (paramNames fn.params) vals,
                    frames := callerFX :: stX.frames, heap := x1.heap }
                have hrunFL : runBodyO gas m s (OInstr.call f args x :: rest)
                    = match runBodyO (gas - 1) m calleeState fn.body with
                      | .ret v s2 =>
                          runBodyO gas m { s2 with env := fun y => if y = x then v else s.env y } rest
                      | .err => .err
                      | .timeout => .timeout := by
                  simp [runBodyO, hg0, hcargs, hlook, hne, calleeState]
                  rfl
                have hrunFX : runFX gas (compileFLModule (compileOModule m)) (stX.withX x1)
                    (.call f (args.map cArgToExpr).length x (compileFLBody (rest.map compileOInstr)))
                    = match runFX (gas - 1) (compileFLModule (compileOModule m)) calleeFX
                        (compileFLBody (fn.body.map compileOInstr)) with
                      | .ret v s2 =>
                          match s2.frames with
                          | caller' :: saved =>
                              runFX gas (compileFLModule (compileOModule m))
                                { regs := s2.regs, stack := caller'.stack,
                                  slots := fun y => if y = caller'.dst then v else caller'.slots y,
                                  frames := saved, heap := s2.heap }
                                (compileFLBody (rest.map compileOInstr))
                          | [] => .err
                      | .done _ => .err
                      | .err => .err
                      | .timeout => .timeout := by
                  simp only [runFX]
                  rw [if_neg hg0, hpop]
                  simp [hlookFX, hparamsFX, hbodyFX, hbeqTrueN, calleeFX, callerFX,
                    FXState.withX, List.reverse_reverse]
                  rfl
                have hcal := ihGas (gas - 1) (by omega) fn.body calleeState calleeFX []
                  (by simpa [calleeFX, calleeState] using x1heap) rfl rfl
                rw [hrunFL, hrunFX]
                cases hcr : runBodyO (gas - 1) m calleeState fn.body with
                | err =>
                    rw [hcr] at hcal
                    have hfxe := OFXMatch.err hcal
                    simp [hcr, hfxe, OFXMatch]
                | timeout =>
                    rw [hcr] at hcal
                    have hfxto := OFXMatch.timeout hcal
                    simp [hcr, hfxto, OFXMatch]
                | ret v0 s2 =>
                    rw [hcr] at hcal
                    obtain ⟨stX2, hfxret, hheap2, hslots2, hstack2, hframes2⟩ := OFXMatch.ret hcal
                    rw [hfxret]
                    dsimp only
                    have hframes2' : stX2.frames = callerFX :: stX.frames := by
                      rw [hframes2]
                    rw [hframes2']
                    let st3FX : FXState :=
                      { regs := stX2.regs, stack := callerFX.stack,
                        slots := fun y => if y = callerFX.dst then v0 else callerFX.slots y,
                        frames := stX.frames, heap := stX2.heap }
                    have hrestSize : sizeOf rest < n := by
                      have hlt : sizeOf rest < sizeOf (OInstr.call f args x :: rest) := by
                        simp +arith
                      omega
                    exact ih (sizeOf rest) hrestSize rest
                      { s2 with env := fun y => if y = x then v0 else s.env y } st3FX σ
                      (Nat.le_refl _)
                      (by simpa [st3FX] using hheap2)
                      (by funext y; simp [st3FX, callerFX, x1slots])
                      (by simp [st3FX, callerFX])

/-- 外层：对 gas 强归纳，`runBodyO` 被编译后的 x86 子集代码精确复现。 -/
theorem runBodyO_FX (m : OModule) (gas : Nat) :
    ∀ (body : List OInstr) (s : State) (stX : FXState) (σ : List Nat),
      stX.heap = s.heap → stX.slots = s.env → stX.stack = σ →
      OFXMatch stX.frames σ
        (runBodyO gas m s body)
        (runFX gas (compileFLModule (compileOModule m)) stX
          (compileFLBody (body.map compileOInstr))) := by
  induction gas using Nat.strongRecOn with
  | _ gas ihGas =>
    intro body s stX σ hheap hslots hstack
    exact runBodyO_FX_aux m gas (fun gas' hlt => ihGas gas' hlt)
      (sizeOf body) body s stX σ (Nat.le_refl _) hheap hslots hstack

/-! ### 模块级正确性 -/

/-- 正常返回：CoreOwn 模块与编译后的 x86 子集同值、同堆。 -/
theorem runFXModule_ret_of_runBodyO {m : OModule} {gas : Nat} {v : Nat} {s : State}
    (hrun : runModuleO gas m = .ret v s) :
    runFXModule gas (compileFLModule (compileOModule m)) = .ret v s := by
  unfold runModuleO at hrun
  cases hb : runBodyO gas m initialStateO m.main with
  | err => simp [hb] at hrun
  | timeout => simp [hb] at hrun
  | ret v0 s0 =>
      have hrun' : FOutcome.ret (s0.env m.mainResult) s0 = FOutcome.ret v s := by
        simpa [hb] using hrun
      injection hrun' with hv hs
      subst v
      subst s
      have hsim := runBodyO_FX m gas m.main initialStateO initialFXState [] rfl rfl rfl
      rw [hb] at hsim
      obtain ⟨stX, hfx, hhX, hsX, _hstack, _hframes⟩ := OFXMatch.ret hsim
      have hstX : stX.toState = s0 := by
        cases stX with
        | mk regs stack slots frames heap =>
          cases s0 with
          | mk heap0 env0 =>
            simp only [FXState.toState] at hhX hsX ⊢
            rw [hhX, hsX]
      unfold runFXModule
      rw [compileO_main_body, hfx]
      show FOutcome.ret (stX.toState.env m.mainResult) stX.toState =
        FOutcome.ret (s0.env m.mainResult) s0
      rw [hstX]

/-- 超时映射：CoreOwn 超时 ⇒ x86 子集超时。 -/
theorem runFXModule_timeout_of_runBodyO {m : OModule} {gas : Nat}
    (hrun : runModuleO gas m = .timeout) :
    runFXModule gas (compileFLModule (compileOModule m)) = .timeout := by
  unfold runModuleO at hrun
  cases hb : runBodyO gas m initialStateO m.main with
  | err => simp [hb] at hrun
  | ret v0 s0 => simp [hb] at hrun
  | timeout =>
      have hsim := runBodyO_FX m gas m.main initialStateO initialFXState [] rfl rfl rfl
      rw [hb] at hsim
      have hfx := OFXMatch.timeout hsim
      unfold runFXModule
      rw [compileO_main_body, hfx]

/-- 检查通过的 CoreOwn 模块，编译后 x86 子集永不 `err`。 -/
theorem runFXModule_compileO_no_err {m : OModule} {gas : Nat}
    (hcheck : checkModuleO m = true) :
    runFXModule gas (compileFLModule (compileOModule m)) ≠ .err := by
  intro herr
  cases hrun : runModuleO gas m with
  | err => exact checkModuleO_sound hcheck hrun
  | ret v s =>
      have h := runFXModule_ret_of_runBodyO hrun
      rw [h] at herr
      simp at herr
  | timeout =>
      have h := runFXModule_timeout_of_runBodyO hrun
      rw [h] at herr
      simp at herr

/-- 编译后 x86 子集正常返回时堆为空（无泄漏）。 -/
theorem runFXModule_compileO_no_leak {m : OModule} {gas : Nat}
    (hcheck : checkModuleO m = true) {v : Nat} {s : State}
    (hfx : runFXModule gas (compileFLModule (compileOModule m)) = .ret v s) :
    ∀ a, s.heap.size a = none := by
  cases hrun : runModuleO gas m with
  | err => exact absurd hrun (checkModuleO_sound hcheck)
  | timeout =>
      have h := runFXModule_timeout_of_runBodyO hrun
      rw [h] at hfx
      simp at hfx
  | ret v' s' =>
      have h := runFXModule_ret_of_runBodyO hrun
      rw [h] at hfx
      injection hfx with hv hs
      subst v
      subst s
      exact (checkModuleO_ret_no_leak hcheck hrun).1

/-- **B5c 主定理（x86-64 子集）**：检查通过的 CoreOwn 模块，CoreOwn 正常返回
    ⇒ 编译后的 x86 子集返回相同值、相同堆，且出口堆为空；超时映射一致；
    永不 `err`。 -/
theorem compileOFX_correct {m : OModule} {gas : Nat} (hcheck : checkModuleO m = true) :
    (∀ (v : Nat) (s : State), runModuleO gas m = .ret v s →
        runFXModule gas (compileFLModule (compileOModule m)) = .ret v s ∧
          (∀ a, s.heap.size a = none)) ∧
      (runModuleO gas m = .timeout →
        runFXModule gas (compileFLModule (compileOModule m)) = .timeout) ∧
      runFXModule gas (compileFLModule (compileOModule m)) ≠ .err :=
  ⟨fun _ _ h => ⟨runFXModule_ret_of_runBodyO h, (checkModuleO_ret_no_leak hcheck h).1⟩,
   runFXModule_timeout_of_runBodyO,
   runFXModule_compileO_no_err hcheck⟩

/-- **B5c 安全性（x86-64 子集）**：检查通过 ⇒ x86 子集不 `err`；正常返回时堆为空。 -/
theorem compileOFX_safe {m : OModule} {gas : Nat} (hcheck : checkModuleO m = true) :
    runFXModule gas (compileFLModule (compileOModule m)) ≠ .err ∧
      (∀ (v : Nat) (s : State),
        runFXModule gas (compileFLModule (compileOModule m)) = .ret v s →
          ∀ a, s.heap.size a = none) :=
  ⟨runFXModule_compileO_no_err hcheck,
   fun _ _ h => runFXModule_compileO_no_leak hcheck h⟩

end NsoarVer.Backend
